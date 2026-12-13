package frigate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sync"
	"time"
)

// The authorization generation survives restarts but changes on account
// recovery or a role change. A replacement administrator must sign in again.
func codexAccountKey(id, authVersion string) string {
	return digest([]string{"frigate-codex-account/v1", id, authVersion})
}

func personalCodexAdmin(st *State) bool {
	p := st.Principal
	return st.Access.Mode == "managed" && p.Scope == "admin" &&
		authorizedPerson(st, deploymentOf(st), p)
}

// Only an in-flight login belongs to the HTTP server. No login URL, account
// information or credential is persisted in the workspace or its receipts.
type codexAccounts struct {
	users     sync.Map   // account key -> *codexAccountState
	signingIn sync.Mutex // a single native loopback callback listener
}
type codexAccountState struct {
	sync.Mutex
	login *loginAttempt
	inUse int
}
type loginAttempt struct {
	cancel  chan struct{}
	done    chan struct{}
	stop    context.CancelFunc
	success bool // read after done
}

func (a *codexAccounts) user(key string) *codexAccountState {
	value, _ := a.users.LoadOrStore(key, &codexAccountState{})
	return value.(*codexAccountState)
}

// Multiple agents may use the same personal login at once. Account changes
// must never replace credentials underneath a running turn or model check.
func (d *Deployment) claimCodexAccount(key string) (func(), error) {
	if d == nil || d.codexAccounts == nil {
		return nil, invalid("credential_source_mismatch", "个人 ChatGPT 认证不可用")
	}
	u := d.codexAccounts.user(key)
	u.Lock()
	defer u.Unlock()
	if u.login != nil {
		select {
		case <-u.login.done:
		default:
			return nil, invalid("chatgpt_login_required", "请先完成 ChatGPT 授权")
		}
	}
	home, err := d.accountHome(key, false)
	if err != nil {
		return nil, invalid("credential_source_mismatch", "请核对个人 ChatGPT 认证目录和工作区权限")
	}
	if home == "" {
		return nil, invalid("chatgpt_login_required", "请先登录个人 ChatGPT 账号")
	}
	u.inUse++
	return func() {
		u.Lock()
		defer u.Unlock()
		u.inUse--
	}, nil
}

func (a *codexAccounts) shutdown() {
	a.users.Range(func(_, value any) bool {
		u := value.(*codexAccountState)
		u.Lock()
		if u.login != nil {
			u.login.stop()
			<-u.login.done
			u.login = nil
		}
		u.Unlock()
		return true
	})
}

type codexAccountView struct {
	Status            string      `json:"status"`
	AuthURL           string      `json:"auth_url,omitempty"`
	Message           string      `json:"message,omitempty"`
	Email             string      `json:"email,omitempty"`
	PlanType          string      `json:"plan_type,omitempty"`
	Limits            []quotaView `json:"limits,omitempty"`
	LimitsUnavailable bool        `json:"limits_unavailable,omitempty"`
}

type quotaView struct {
	ID        string       `json:"id"`
	Primary   *quotaWindow `json:"primary,omitempty"`
	Secondary *quotaWindow `json:"secondary,omitempty"`
}
type quotaWindow struct {
	Remaining int   `json:"remaining_percent"`
	Minutes   int   `json:"window_minutes,omitempty"`
	Reset     int64 `json:"resets_at,omitempty"`
}

type nativeWindow struct {
	UsedPercent        *int
	WindowDurationMins int
	ResetsAt           int64
}

func (v *nativeWindow) view() *quotaWindow {
	if v == nil || v.UsedPercent == nil || *v.UsedPercent < 0 {
		return nil
	}
	return &quotaWindow{Remaining: 100 - min(*v.UsedPercent, 100), Minutes: max(0, v.WindowDurationMins), Reset: max(int64(0), v.ResetsAt)}
}

type nativeLimit struct {
	LimitID            string
	Primary, Secondary *nativeWindow
}
type nativeLimits struct {
	RateLimits          nativeLimit
	RateLimitsByLimitID map[string]nativeLimit
}

var quotaName = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,80}$`)

func (n nativeLimits) view() []quotaView {
	all := n.RateLimitsByLimitID
	if len(all) == 0 {
		id := n.RateLimits.LimitID
		if id == "" {
			id = "codex"
		}
		all = map[string]nativeLimit{id: n.RateLimits}
	}
	var ids []string
	for id := range all {
		if quotaName.MatchString(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var result []quotaView
	for _, id := range ids {
		v := all[id]
		primary, secondary := v.Primary.view(), v.Secondary.view()
		if primary != nil || secondary != nil {
			result = append(result, quotaView{ID: id, Primary: primary, Secondary: secondary})
		}
	}
	return result
}

func validLoginURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" ||
		!among(u.Host, "auth.openai.com", "chatgpt.com", "auth0.openai.com") {
		return false
	}
	q := u.Query()
	for _, name := range []string{"access_token", "refresh_token", "id_token", "code", "client_secret"} {
		if q.Has(name) {
			return false
		}
	}
	callback, err := url.Parse(q.Get("redirect_uri"))
	return err == nil && callback.Scheme == "http" && callback.User == nil &&
		among(callback.Hostname(), "localhost", "127.0.0.1", "::1") && callback.Port() != "" &&
		callback.Path == "/auth/callback" && q.Get("state") != ""
}

func (a *codexAccounts) start(d *Deployment, u *codexAccountState, home string) (codexAccountView, error) {
	var view codexAccountView
	if !a.signingIn.TryLock() {
		return view, conflict("login_pending", "已有登录正在进行，请稍后重试")
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
	startup := time.AfterFunc(15*time.Second, stop)
	var client *accountRPC
	defer func() {
		startup.Stop()
		if view.Status != "pending" {
			stop()
			if client != nil {
				client.close()
			}
			a.signingIn.Unlock()
		}
	}()
	var err error
	client, err = d.startAccountRPC(ctx, home)
	if err != nil {
		return view, errCodexAccount
	}
	account, err := client.read()
	if err != nil {
		return view, errCodexAccount
	}
	if account != nil {
		return view, conflict("already_signed_in", "已登录 ChatGPT，请先退出再切换账号")
	}
	var info struct{ Type, LoginID, AuthURL string }
	err = client.call("account/login/start", map[string]any{"type": "chatgpt", "useHostedLoginSuccessPage": true}, &info)
	if err != nil || info.Type != "chatgpt" || info.LoginID == "" || !validLoginURL(info.AuthURL) || !startup.Stop() {
		return view, errCodexAccount
	}
	attempt := &loginAttempt{done: make(chan struct{}), cancel: make(chan struct{}), stop: stop}
	u.login = attempt
	go func(loginID string) {
		defer close(attempt.done)
		defer a.signingIn.Unlock()
		defer stop()
		defer client.close()
		attempt.success = client.finishLogin(loginID, attempt.cancel)
	}(info.LoginID)
	view.Status, view.AuthURL = "pending", info.AuthURL
	return view, nil
}

func (s *Server) accountRequest(ctx context.Context, p Principal, action string) (codexAccountView, error) {
	d := s.Deployment
	key := codexAccountKey(p.ID, p.AuthVersion)
	u := d.codexAccounts.user(key)
	u.Lock()
	defer u.Unlock()
	view := codexAccountView{Status: "signed_out"}
	if u.inUse != 0 && (action == "login" || action == "logout") {
		return view, conflict("account_busy", "个人订阅正在执行任务或检查，请等待结束后再切换账号")
	}
	if login := u.login; login != nil {
		select {
		case <-login.done:
			u.login = nil
			if !login.success && action == "account" {
				return codexAccountView{Status: "failed", Message: "登录未完成或已超时，请重新登录。"}, nil
			}
		default:
			switch action {
			case "account":
				return codexAccountView{Status: "pending"}, nil
			case "cancel", "logout":
				close(login.cancel)
				select {
				case <-login.done:
				case <-time.After(2 * time.Second):
					login.stop()
					<-login.done
				}
				u.login = nil
			default:
				return view, conflict("login_pending", "请先完成或取消正在进行的登录")
			}
		}
	}
	home, err := d.accountHome(key, action == "login")
	if err != nil || home == "" {
		return view, err
	}
	if action == "login" || action == "logout" {
		if err = s.invalidateChatGPTChecks(ctx, p.ID); err != nil {
			return view, err
		}
	}
	if action == "login" {
		return d.codexAccounts.start(d, u, home)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, err := d.startAccountRPC(ctx, home)
	if err != nil {
		return view, errCodexAccount
	}
	defer client.close()
	if action == "logout" {
		if err = client.call("account/logout", nil, &struct{}{}); err != nil {
			return view, errCodexAccount
		}
	}
	account, err := client.read()
	if err != nil || action == "logout" && account != nil {
		return view, errCodexAccount
	}
	if account == nil {
		return view, nil
	}
	view.Status, view.Email, view.PlanType = "signed_in", account.Email, account.PlanType
	var usage nativeLimits
	if client.call("account/rateLimits/read", nil, &usage) == nil {
		view.Limits = usage.view()
	}
	view.LimitsUnavailable = len(view.Limits) == 0
	return view, nil
}

func (s *Server) codexAccountAPI(w http.ResponseWriter, r *http.Request, p Principal, path []string, raw json.RawMessage) {
	d := s.Deployment
	if d == nil || d.Protocol != 2 || d.codexBin == "" || d.codexAccounts == nil || !p.LoggedIn || !p.CanManage || p.Mode != "managed" ||
		!d.adminTransport(r) || !authorizedPerson(&State{Access: s.access.current}, d, p) {
		errorReply(w, forbidden())
		return
	}
	action := pathPart(path, 2)
	if len(path) != 3 || !(r.Method == "GET" && action == "account" || r.Method == "POST" && among(action, "login", "cancel", "logout")) {
		errorReply(w, missing())
		return
	}
	if r.Method == "POST" {
		if err := strictSetting(raw, &struct{}{}); err != nil {
			errorReply(w, err)
			return
		}
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	view, err := s.accountRequest(r.Context(), p, action)
	if err != nil {
		errorReply(w, err)
		return
	}
	reply(w, 200, view)
}
