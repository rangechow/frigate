package frigate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Keep hashes, internal authorization generations and receipts out of Person.
// Person is the only record that may be returned by the roster API.
type Person struct {
	ID        string     `json:"id"`
	Username  string     `json:"username"`
	Name      string     `json:"name"`
	Role      string     `json:"role"`
	Source    string     `json:"source"`
	Status    string     `json:"status"`
	Revision  int        `json:"revision"`
	Created   time.Time  `json:"created_at"`
	LastLogin *time.Time `json:"last_login_at,omitempty"`
}
type account struct {
	Person
	Hash           []byte
	TempUntil      time.Time
	Generation     string
	SessionVersion string
}
type AccessState struct {
	Mode       string
	Revision   int
	Generation string
	Accounts   map[string]account
	Audit      []personAudit
	Receipts   map[string]accessReceipt
}
type accessReceipt struct {
	Hash     string
	PersonID string
}
type personAudit struct {
	ID         string    `json:"id"`
	Created    time.Time `json:"created_at"`
	Actor      string    `json:"actor"`
	ActorName  string    `json:"actor_name"`
	Target     string    `json:"target"`
	TargetName string    `json:"target_name"`
	Action     string    `json:"action"`
	Before     string    `json:"before"`
	After      string    `json:"after"`
	Result     string    `json:"result"`
	Request    string    `json:"request_id"`
}

func (a *AccessState) record(p Principal, target Person, action, before, after, result, request string) {
	a.Audit = append(a.Audit, personAudit{ID: id(), Created: now(), Actor: p.ID, ActorName: p.Name, Target: target.ID, TargetName: target.Name, Action: action, Before: before, After: after, Result: result, Request: request})
}
func (a *AccessState) local(username string) (account, bool) {
	for _, u := range a.Accounts {
		if u.Source == "local" && strings.EqualFold(u.Username, norm(username)) {
			return u, true
		}
	}
	return account{}, false
}
func validRole(v string) bool { return among(v, "viewer", "developer", "admin") }
func activeAccount(d *Deployment, u account) bool {
	if u.Status != "active" || !validRole(u.Role) {
		return false
	}
	switch u.Source {
	case "local":
		return len(u.Hash) > 0
	case "gateway":
		return d != nil && d.gatewayUsers[u.Username] != ""
	}
	return false
}
func hasActiveAdmin(st *State, d *Deployment) bool {
	for _, u := range st.Access.Accounts {
		if u.Role == "admin" && activeAccount(d, u) {
			return true
		}
	}
	return false
}
func (a *AccessState) version(u account) string {
	return digest([]string{a.Generation, u.ID, u.Generation})
}
func authorizedPerson(st *State, d *Deployment, p Principal) bool {
	a := &st.Access
	switch a.Mode {
	case "":
		return d.Reauthorize(p)
	case "open":
		return strings.HasPrefix(p.ID, "open:") && p.Scope == "admin" && p.AuthVersion == a.version(account{Person: Person{ID: p.ID}})
	case "managed":
		u, ok := a.Accounts[p.ID]
		return ok && activeAccount(d, u) && u.Role != "viewer" && p.Scope == u.Role && p.AuthVersion == a.version(u)
	}
	return false
}

// One running service owns the scheduler lock. Access changes take the write
// lock through commit and publication. Other requests take a read lock from
// authentication through the final business transaction, including vault IO.
type accessControl struct {
	sync.RWMutex
	current   AccessState
	sessions  map[[32]byte]loginSession
	setupCode string
	codeFile  string
	failures  map[string]loginLimit
	changed   chan struct{}
}
type loginSession struct {
	AccountID, Version, Generation string
	Expires                        time.Time
}

const personCookie = "frigate_person"
const browserCookie = "frigate_browser"

func (a AccessState) validMode() bool {
	if a.Revision < 1 || a.Generation == "" {
		return false
	}
	switch a.Mode {
	case "", "setup":
		return len(a.Accounts) == 0
	case "managed":
		return len(a.Accounts) > 0
	case "open":
		return true
	default:
		return false
	}
}

func emptyInstallation(st *State) bool {
	settings := st.Settings
	return st.Number == 0 && !st.ScheduleDisabled && st.ScheduleControlRevision == 0 &&
		len(st.Agents)+len(st.Teams)+len(st.Works)+len(st.Runs)+len(st.Schedules)+len(st.Debug)+len(st.Receipts) == 0 &&
		len(settings.Providers)+len(settings.Credentials)+len(settings.Models)+len(settings.Environments)+len(settings.Audit)+len(settings.Checks) == 0 &&
		settings.Runtime.Revision <= 1
}

func (s *Server) InitializeAccess(ctx context.Context, loopback bool) error {
	c, d := &s.access, s.Deployment
	if d == nil {
		return errors.New("configure settings before access")
	}
	c.Lock()
	defer c.Unlock()
	c.sessions = map[[32]byte]loginSession{}
	c.changed = make(chan struct{})
	c.failures = map[string]loginLimit{}
	var next AccessState
	err := s.Store.Update(ctx, func(st *State) error {
		a := &st.Access
		if a.Generation == "" {
			if a.Mode != "" || len(a.Accounts)+len(a.Audit)+len(a.Receipts) > 0 || a.Revision != 0 {
				return errors.New("missing access generation")
			}
			a.Generation = id()
			a.Revision = 1
			// Older workspaces retain the previous authentication policy until migration.
			if emptyInstallation(st) {
				a.Mode = "setup"
				if loopback && d.adminPassword == "" && len(d.gatewayUsers) == 0 && s.Password == "" && !d.tlsProxy {
					a.Mode = "open"
				}
			}
		}
		if !a.validMode() {
			return errors.New("invalid access state")
		}
		if a.Accounts == nil {
			a.Accounts = map[string]account{}
		}
		if a.Receipts == nil {
			a.Receipts = map[string]accessReceipt{}
		}
		for key, u := range a.Accounts {
			if key == "" || key != u.ID || !validRole(u.Role) || !among(u.Source, "local", "gateway") || !among(u.Status, "active", "pending", "disabled") || u.Generation == "" {
				return errors.New("invalid person record")
			}
			if u.Source == "gateway" && u.Status != "disabled" && d.gatewayUsers[u.Username] == "" {
				revokeRuns(st, key, "system")
				u.Status = "disabled"
				u.Generation = id()
				u.Revision++
				a.Accounts[key] = u
				a.Revision++
				a.record(Principal{ID: "system", Name: "系统"}, u.Person, "移出网关名单", "", "已停用", "成功", id())
			}
		}
		next = *a
		return nil
	})
	if err != nil {
		return err
	}
	c.current = next
	if len(next.Accounts) == 0 && d.adminPassword == "" && !hasGatewayAdmin(d) {
		c.setupCode = webhookToken()
		f, e := os.CreateTemp("", "frigate-setup-*")
		if e != nil {
			return fmt.Errorf("初始化码文件创建失败: %w", e)
		}
		c.codeFile = f.Name()
		_, e = fmt.Fprintln(f, c.setupCode)
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			s.clearSetupCode()
			return errors.New("无法保存一次性初始化码")
		}
		log.Printf("首次开启权限管理时，从本机私有文件读取初始化码: %s", f.Name())
	}
	return nil
}
func hasGatewayAdmin(d *Deployment) bool {
	for _, r := range d.gatewayUsers {
		if r == "admin" {
			return true
		}
	}
	return false
}
func (s *Server) clearSetupCode() {
	c := &s.access
	if c.codeFile != "" {
		_ = os.Remove(c.codeFile)
		c.codeFile = ""
	}
	c.setupCode = ""
}
func (s *Server) CloseAccess() {
	s.access.Lock()
	defer s.access.Unlock()
	if d := s.Deployment; d != nil && d.codexAccounts != nil {
		d.codexAccounts.shutdown()
	}
	s.clearSetupCode()
}
func (s *Server) accessPrincipal(w http.ResponseWriter, r *http.Request) (Principal, error) {
	a, d := &s.access.current, s.Deployment
	legacy, err := s.principal(r)
	if err != nil {
		return Principal{}, err
	}
	gateway := strings.HasPrefix(legacy.ID, "gateway:")
	if a.Mode != "" && !gateway && r.Header.Get("X-Frigate-User") != "" {
		return Principal{}, forbidden()
	}
	var p Principal
	if a.Mode == "unavailable" {
		return Principal{}, &problem{Status: 503, Code: "access_unavailable", Message: "无法确认工作台权限，请检查数据库连接并重启服务"}
	}
	switch a.Mode {
	case "":
		p = legacy
		p.Mode = "legacy"
		p.Source = "legacy"
		p.Name = "共享用户"
		p.LoggedIn = p.Admin || gateway
		if p.Admin {
			p.Name = "部署管理员"
		}
		if gateway {
			p.Source = "gateway"
			p.Username = strings.TrimPrefix(p.ID, "gateway:")
			p.Name = p.Username
		}
		p.CanAutomate = s.automationManager(p)
		p.CanControl = p.CanAutomate
		p.CanWrite = p.Scope != "viewer"
		p.AuthVersion = ""
	case "setup":
		p = principalFor("setup", "viewer")
		p.Source = "guest"
	case "open":
		// The browser secret is never used as a public principal ID.
		cookie, e := r.Cookie(browserCookie)
		if e != nil || len(cookie.Value) != 64 {
			cookie = &http.Cookie{Name: browserCookie, Value: webhookToken(), HttpOnly: true, Secure: d.secureRequest(r), Path: "/", SameSite: http.SameSiteStrictMode}
			http.SetCookie(w, cookie)
		}
		p = principalFor("open:"+digest([]string{a.Generation, cookie.Value}), "admin")
		p.Name = "共享管理员"
		p.Source = "open"
	case "managed":
		p = principalFor("visitor", "viewer")
		p.Name = "访客"
		p.Source = "guest"
		p.LoginEnabled = true
		var u account
		if gateway {
			u = a.Accounts[legacy.ID]
			if !activeAccount(d, u) {
				return Principal{}, forbidden()
			}
		} else if cookie, e := r.Cookie(personCookie); e == nil && d.adminTransport(r) {
			session, ok := s.access.sessions[sha256.Sum256([]byte(cookie.Value))]
			if ok && session.Expires.After(now()) && session.Generation == a.Generation {
				user := a.Accounts[session.AccountID]
				if activeAccount(d, user) && user.SessionVersion == session.Version {
					u = user
				}
			}
		}
		if u.ID != "" {
			p = principalFor(u.ID, u.Role)
			p.Source = u.Source
			p.Name = u.Name
			p.Username = u.Username
			p.LoggedIn = true
			p.LoginEnabled = !gateway
		}
	default:
		return Principal{}, forbidden()
	}
	if a.Mode != "" {
		p.Mode = a.Mode
		u := a.Accounts[p.ID]
		u.ID = p.ID
		p.AuthVersion = a.version(u)
		p.CanWrite = among(p.Scope, "developer", "admin")
		p.CanAutomate = p.CanWrite
		p.CanControl = p.Admin
	}
	p.Role = p.Scope
	p.Initialized = len(a.Accounts) > 0
	p.AccessRevision = a.Revision
	switch {
	case gateway:
		p.SetupMethod = "gateway"
		if p.Mode == "open" || p.Mode == "setup" {
			p.Username = strings.TrimPrefix(legacy.ID, "gateway:")
		}
	case d != nil && d.adminPassword != "":
		p.SetupMethod = "password"
	default:
		p.SetupMethod = "code"
	}
	return p, nil
}
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u account) {
	c := &s.access
	if old, err := r.Cookie(personCookie); err == nil {
		delete(c.sessions, sha256.Sum256([]byte(old.Value)))
	}
	cookie := &http.Cookie{Name: personCookie, MaxAge: -1, HttpOnly: true, Secure: s.Deployment.secureRequest(r), Path: "/", SameSite: http.SameSiteStrictMode}
	if u.ID != "" {
		cookie.Value = webhookToken()
		cookie.MaxAge = int(sessionDuration / time.Second)
		c.sessions[sha256.Sum256([]byte(cookie.Value))] = loginSession{u.ID, u.SessionVersion, c.current.Generation, now().Add(sessionDuration)}
	}
	http.SetCookie(w, cookie)
}
func hashPassword(password, shared string) ([]byte, error) {
	if len(password) < 8 || len(password) > 72 || norm(password) == "" || secureEqual(password, shared) {
		return nil, invalid("invalid_password", "密码需为 8 到 72 字节，且不能与入口共享密码相同")
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}
func passwordMatches(u account, pass string) bool {
	return len(pass) <= 72 && len(u.Hash) > 0 && bcrypt.CompareHashAndPassword(u.Hash, []byte(pass)) == nil
}
func invalidLogin() error {
	return &problem{Status: 401, Code: "invalid_login", Message: "身份验证失败，请检查账号、密码或初始化凭证"}
}
func (s *Server) RecoverAdmin(ctx context.Context, username string, out io.Writer) error {
	if _, ok := s.Store.(*Postgres); !ok {
		return errors.New("管理员恢复仅适用于持久化工作台")
	}
	if !validUsername(username) {
		return errors.New("请指定有效的管理员用户名")
	}
	password := webhookToken()[:32]
	hash, err := hashPassword(password, s.Password)
	if err != nil {
		return err
	}
	err = s.Store.Update(ctx, func(st *State) error {
		a := &st.Access
		if len(a.Accounts) == 0 {
			return errors.New("请先初始化管理员")
		}
		u, ok := a.local(username)
		if ok && u.Role != "admin" {
			return errors.New("不能通过恢复命令提升普通用户")
		}
		if !ok {
			for _, member := range a.Accounts {
				if member.Source == "local" && member.Role == "admin" {
					return errors.New("请指定已有本地管理员")
				}
			}
			u = newAccount("local", username, "应急管理员", "admin")
		}
		revokeRuns(st, u.ID, "recovery")
		u.Hash = hash
		u.Status = "pending"
		u.TempUntil = now().Add(24 * time.Hour)
		u.Generation = id()
		u.SessionVersion = id()
		u.Revision++
		a.Accounts[u.ID] = u
		a.Revision++
		a.record(Principal{ID: "recovery", Name: "部署者"}, u.Person, "恢复管理员", "", "待激活", "成功", id())
		return nil
	})
	if err == nil {
		_, err = fmt.Fprintf(out, "管理员 %s 的一次性临时密码（24 小时有效） %s\n", username, password)
	}
	return err
}
