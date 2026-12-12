package frigate

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

type personRequest struct {
	Username    string            `json:"username"`
	Name        string            `json:"name"`
	Role        string            `json:"role"`
	Source      string            `json:"source"`
	Proof       string            `json:"proof"`
	Password    string            `json:"password"`
	NewPassword string            `json:"new_password"`
	Revision    int               `json:"expected_revision"`
	Impact      string            `json:"impact"`
	Enabled     *bool             `json:"enabled"`
	Roles       map[string]string `json:"gateway_roles"`
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$`)

func validUsername(s string) bool { return usernamePattern.MatchString(s) }
func validName(s string) bool {
	return norm(s) != "" && len(s) <= 160 && !strings.ContainsAny(s, "\r\n\x00")
}
func newAccount(source, username, name, role string) account {
	u := account{Person: Person{ID: "local:" + id(), Username: username, Name: norm(name), Role: role, Source: source, Status: "active", Revision: 1, Created: now()}, Generation: id(), SessionVersion: id()}
	if source == "gateway" {
		u.ID = "gateway:" + username
	}
	return u
}
func verifyLocal(a *AccessState, q personRequest, shared string, adminOnly bool) (account, bool, error) {
	u, ok := a.local(q.Username)
	if !ok || u.Status == "disabled" || adminOnly && u.Role != "admin" || !passwordMatches(u, q.Password) {
		return account{}, false, invalidLogin()
	}
	if u.Status == "pending" {
		if !u.TempUntil.After(now()) {
			return account{}, false, invalidLogin()
		}
		if q.NewPassword == "" {
			return account{}, true, nil
		}
		if secureEqual(q.NewPassword, q.Password) {
			return account{}, false, invalid("password_reused", "请设置与临时密码不同的个人密码")
		}
		hash, err := hashPassword(q.NewPassword, shared)
		if err != nil {
			return account{}, false, err
		}
		u.Hash = hash
		u.Status = "active"
		u.SessionVersion = id()
		u.TempUntil = time.Time{}
		u.Revision++
		a.Revision++
	}
	t := now()
	u.LastLogin = &t
	a.Accounts[u.ID] = u
	return u, false, nil
}
func (s *Server) verifyAdmin(a *AccessState, p Principal, proof string) error {
	u := a.Accounts[p.ID]
	if !p.Admin || !activeAccount(s.Deployment, u) || u.Role != "admin" {
		return forbidden()
	}
	if u.Source == "gateway" && p.Source == "gateway" || u.Source == "local" && passwordMatches(u, proof) {
		return nil
	}
	return invalidLogin()
}
func (s *Server) verifySetup(p Principal, proof string) error {
	d := s.Deployment
	switch p.SetupMethod {
	case "gateway":
		if d.gatewayUsers[p.Username] == "admin" {
			return nil
		}
	case "password":
		if secureEqual(proof, d.adminPassword) {
			return nil
		}
	case "code":
		if secureEqual(proof, s.access.setupCode) {
			return nil
		}
	}
	return invalidLogin()
}

type gatewayEntry struct {
	Username string `json:"username"`
	Role     string `json:"role"`
	OldRole  string `json:"old_role"`
}

func (s *Server) availableGateway(a *AccessState) []gatewayEntry {
	list := []gatewayEntry{}
	for name, old := range s.Deployment.gatewayUsers {
		if _, ok := a.Accounts["gateway:"+name]; ok {
			continue
		}
		role := old
		if !validRole(role) {
			role = "developer"
		}
		list = append(list, gatewayEntry{name, role, old})
	}
	slices.SortFunc(list, func(a, b gatewayEntry) int { return strings.Compare(a.Username, b.Username) })
	return list
}

type impactRun struct {
	ID      string `json:"id"`
	WorkID  string `json:"work_id,omitempty"`
	Purpose string `json:"purpose"`
	Status  string `json:"status"`
}
type impactPreview struct {
	Revision    int            `json:"revision"`
	Impact      string         `json:"impact"`
	Runs        []impactRun    `json:"runs"`
	Automations []string       `json:"automations"`
	Gateway     []gatewayEntry `json:"gateway_users"`
}

func (s *Server) accessPreview(st *State, target string) impactPreview {
	v := impactPreview{Revision: st.Access.Revision, Runs: []impactRun{}, Automations: []string{}}
	if target == "" && len(st.Access.Accounts) == 0 {
		v.Gateway = s.availableGateway(&st.Access)
	}
	for _, r := range affectedRuns(st, target) {
		status := r.Status
		if r.Observation == "unknown" {
			status = "unknown"
		}
		v.Runs = append(v.Runs, impactRun{r.ID, r.WorkID, r.Purpose, status})
	}
	slices.SortFunc(v.Runs, func(a, b impactRun) int { return strings.Compare(a.ID, b.ID) })
	if target != "" {
		for _, plan := range st.Schedules {
			if plan.CreatedBy == target || plan.UpdatedBy == target {
				v.Automations = append(v.Automations, "定时任务 · "+plan.Name)
			}
		}
		for team, h := range st.Webhooks {
			if h.UpdaterID == target {
				v.Automations = append(v.Automations, "Webhook · "+st.Teams[team].Name)
			}
		}
		slices.Sort(v.Automations)
	}
	v.Impact = digest([]any{st.Access.Generation, target, v.Runs, v.Automations, v.Gateway})
	return v
}

func (s *Server) switchMode(st *State, p Principal, q personRequest, request string) (account, bool, error) {
	var operator account
	var failure error
	var change bool
	a := &st.Access
	if q.Enabled == nil || *q.Enabled == (a.Mode == "managed") {
		return operator, false, conflict("mode_changed", "访问模式已变化，请刷新")
	}
	if err := revision(a.Revision, q.Revision); err != nil {
		return operator, false, err
	}
	if !*q.Enabled {
		failure = s.verifyAdmin(a, p, q.Proof)
	} else if len(a.Accounts) == 0 {
		if err := s.verifySetup(p, q.Proof); err != nil {
			return operator, false, err
		}
		for _, entry := range s.availableGateway(a) {
			role := entry.Role
			if value, ok := q.Roles[entry.Username]; ok {
				if !validRole(value) {
					return operator, false, invalid("invalid_role", "角色无效")
				}
				role = value
			}
			u := newAccount("gateway", entry.Username, entry.Username, role)
			if p.SetupMethod == "gateway" && p.Username == entry.Username {
				if role != "admin" {
					return operator, false, invalid("first_admin", "首位管理员须保留管理员角色")
				}
				operator = u
			}
			a.Accounts[u.ID] = u
		}
		if p.SetupMethod != "gateway" {
			if !validUsername(q.Username) || !validName(q.Name) {
				return operator, false, invalid("invalid_person", "请填写有效的用户名和姓名")
			}
			operator = newAccount("local", q.Username, q.Name, "admin")
			operator.Hash, failure = hashPassword(q.Password, s.Password)
			a.Accounts[operator.ID] = operator
		}
	} else if p.SetupMethod == "gateway" {
		operator = a.Accounts["gateway:"+p.Username]
		if operator.Role != "admin" || !activeAccount(s.Deployment, operator) {
			failure = invalidLogin()
		}
	} else {
		operator, change, failure = verifyLocal(a, q, s.Password, true)
	}
	if failure != nil || change {
		return operator, change, failure
	}
	if !hasActiveAdmin(st, s.Deployment) {
		return operator, false, conflict("no_admin", "请先确认至少一名管理员可以登录")
	}
	actor := p
	if *q.Enabled {
		actor.ID = operator.ID
		actor.Name = operator.Name
		stamp := now()
		operator.LastLogin = &stamp
		a.Accounts[operator.ID] = operator
	}
	revokeRuns(st, "", actor.ID)
	prev := p.Mode
	action := "关闭权限管理"
	a.Mode = "open"
	if *q.Enabled {
		action = "开启权限管理"
		a.Mode = "managed"
		if !p.Initialized {
			for _, u := range a.Accounts {
				a.record(actor, u.Person, "初始化账号", "", u.Role, "成功", request)
			}
		}
	}
	a.Generation = id()
	a.Revision++
	a.record(actor, Person{ID: "workspace", Name: "工作台"}, action, prev, a.Mode, "成功", request)
	return operator, false, nil
}

var personActions = map[string]string{"create": "添加人员", "edit": "修改人员", "restore": "恢复账号", "disable": "停用账号", "logout": "强制退出", "reset": "签发临时密码"}

func (s *Server) changePerson(st *State, p Principal, target, action string, q personRequest, request string) (Person, string, error) {
	a := &st.Access
	var u account
	var secret string
	bad := func(err error) (Person, string, error) { return Person{}, "", err }
	if !p.Admin || a.Mode != "managed" {
		return bad(forbidden())
	}
	if personActions[action] == "" {
		return bad(missing())
	}
	if action == "create" {
		if err := revision(a.Revision, q.Revision); err != nil {
			return bad(err)
		}
		if !validName(q.Name) || !validRole(q.Role) || !among(q.Source, "local", "gateway") {
			return bad(invalid("invalid_person", "请填写姓名并选择角色和来源"))
		}
		if q.Source == "local" {
			if !validUsername(q.Username) {
				return bad(invalid("invalid_username", "用户名须以字母或数字开头，可含 . _ @ -，最多 64 个字符"))
			}
			if _, exists := a.local(q.Username); exists {
				return bad(conflict("duplicate_username", "本地用户名已存在"))
			}
		} else if s.Deployment.gatewayUsers[q.Username] == "" {
			return bad(invalid("invalid_gateway", "用户不在网关许可名单中"))
		}
		u = newAccount(q.Source, q.Username, q.Name, q.Role)
		if _, ok := a.Accounts[u.ID]; ok {
			return bad(conflict("duplicate_username", "账号已存在"))
		}
	} else {
		var exists bool
		u, exists = a.Accounts[target]
		if !exists {
			return bad(missing())
		}
		if target == p.ID {
			return bad(invalid("self_management", "请从个人资料管理自己的账号"))
		}
		if err := revision(u.Revision, q.Revision); err != nil {
			return bad(err)
		}
		if (u.Status == "disabled") != (action == "restore") {
			return bad(conflict("wrong_person_status", "账号状态已变化"))
		}
		u.Revision++
	}
	before := a.Accounts[u.ID]
	if action == "edit" || action == "restore" {
		if q.Role != "" {
			if !validRole(q.Role) {
				return bad(invalid("invalid_role", "角色无效"))
			}
			u.Role = q.Role
		}
		if q.Name != "" {
			if !validName(q.Name) {
				return bad(invalid("invalid_name", "姓名无效"))
			}
			u.Name = norm(q.Name)
		}
	}
	if action == "reset" || u.Role == "admin" || before.Role == "admin" && action == "disable" {
		if err := s.verifyAdmin(a, p, q.Proof); err != nil {
			return bad(err)
		}
	}
	if u.Source == "gateway" {
		if among(action, "reset", "logout") {
			return bad(invalid("managed_by_gateway", "请通过网关管理登录凭证"))
		}
		if action == "restore" {
			if s.Deployment.gatewayUsers[u.Username] == "" {
				return bad(invalid("invalid_gateway", "请先恢复网关入口许可"))
			}
			u.Status = "active"
		}
	} else if among(action, "create", "restore", "reset") {
		secret = webhookToken()[:24]
		hash, err := hashPassword(secret, s.Password)
		if err != nil {
			return bad(err)
		}
		u.Hash = hash
		u.Status = "pending"
		u.TempUntil = now().Add(24 * time.Hour)
	}
	if action == "disable" {
		u.Status = "disabled"
		u.Hash = nil
		u.TempUntil = time.Time{}
	}
	if action != "create" && (before.Role != u.Role || among(action, "disable", "reset", "restore")) {
		preview := s.accessPreview(st, u.ID)
		if q.Impact != preview.Impact && (q.Impact != "" || len(preview.Runs) > 0 || len(preview.Automations) > 0) {
			return bad(conflict("impact_changed", "影响范围已变化，请重新确认"))
		}
		revokeRuns(st, u.ID, p.ID)
		u.Generation = id()
		u.SessionVersion = id()
	}
	if action == "logout" {
		u.SessionVersion = id()
	}
	a.Accounts[u.ID] = u
	if !hasActiveAdmin(st, s.Deployment) {
		return bad(conflict("last_admin", "须保留至少一名可登录管理员"))
	}
	a.Revision++
	describe := func(v account) string {
		if v.ID == "" {
			return ""
		}
		return strings.Join([]string{v.Name, v.Role, v.Status}, " · ")
	}
	a.record(p, u.Person, personActions[action], describe(before), describe(u), "成功", request)
	return u.Person, secret, nil
}

func (s *Server) peopleRead(w http.ResponseWriter, r *http.Request, p Principal, path []string) error {
	a := &s.access.current
	if p.Mode != "managed" || !p.Admin {
		return forbidden()
	}
	switch strings.Join(path, "/") {
	case "people":
		rows := things(a.Accounts, func(u account) bool { return true }, func(u account) time.Time { return u.Created }, func(u account) string { return u.ID })
		users := make([]Person, len(rows))
		for i, u := range rows {
			users[i] = u.Person
		}
		reply(w, 200, page(users, r.URL.Query(), func(u Person) string { return u.ID }))
	case "people/gateway":
		reply(w, 200, map[string]any{"items": s.availableGateway(a)})
	case "people/audit":
		rows := slices.Clone(a.Audit)
		slices.Reverse(rows)
		reply(w, 200, page(rows, r.URL.Query(), func(v personAudit) string { return v.ID }))
	default:
		return missing()
	}
	return nil
}
func (s *Server) peopleError(w http.ResponseWriter, r *http.Request, p Principal, err error) {
	var e *problem
	if errors.As(err, &e) && e.Code == "invalid_login" {
		ip := requestIP(r).String()
		s.access.failures[ip] = loginLimit{s.access.failures[ip].count + 1, now().Add(time.Minute)}
	}
	errorReply(w, err)
}
