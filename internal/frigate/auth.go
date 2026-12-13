package frigate

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const adminCookie = "frigate_admin"
const sessionDuration = 8 * time.Hour

type authSessions struct {
	mu       sync.Mutex
	sessions map[[32]byte]time.Time
	failures map[string]loginLimit
}
type loginLimit struct {
	count int
	until time.Time
}

func secureEqual(left, right string) bool {
	a, b := sha256.Sum256([]byte(left)), sha256.Sum256([]byte(right))
	return len(right) > 0 && subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func principalFor(user, scope string) Principal {
	admin := scope == "admin"
	return Principal{ID: user, Scope: scope, Admin: admin, CanManage: admin, CanApprove: admin || scope == "approver", CanResolve: admin || scope == "resolver"}
}

func (d *Deployment) HasResolver() bool {
	if d == nil {
		return false
	}
	if d.adminPassword != "" {
		return true
	}
	for _, scope := range d.gatewayUsers {
		if scope == "admin" || scope == "resolver" {
			return true
		}
	}
	return false
}

func (d *Deployment) Reauthorize(p Principal) bool {
	switch p.ID {
	case "", "shared":
		return p.Scope == "" || p.Scope == "user"
	case "admin":
		return d != nil && d.adminPassword != "" && p.Scope == "admin"
	default:
		return d != nil && strings.HasPrefix(p.ID, "gateway:") && p.Scope != "" && d.gatewayUsers[strings.TrimPrefix(p.ID, "gateway:")] == p.Scope
	}
}

func requestIP(r *http.Request) net.IP {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return net.ParseIP(host)
}

func (d *Deployment) secureRequest(r *http.Request) bool {
	return r.TLS != nil || (d != nil && d.tlsProxy && requestIP(r).IsLoopback() && r.Header.Get("X-Forwarded-Proto") == "https")
}

func (s *Server) principal(r *http.Request) (Principal, error) {
	d := s.Deployment
	shared := principalFor("shared", "user")
	if d == nil {
		return shared, nil
	}
	shared.LoginEnabled = d.adminPassword != ""
	// Only the deploying proxy knows the gateway token. Never treat Basic's
	// unverified username, X-Forwarded-User or client role headers as identity.
	if token := r.Header.Get("X-Frigate-Gateway-Token"); token != "" {
		name := r.Header.Get("X-Frigate-User")
		scope, ok := d.gatewayUsers[name]
		if !ok || !d.secureRequest(r) || !secureEqual(token, d.gatewayToken) {
			return Principal{}, forbidden()
		}
		return principalFor("gateway:"+name, scope), nil
	}
	if cookie, e := r.Cookie(adminCookie); e == nil && shared.LoginEnabled && d.adminTransport(r) {
		key := sha256.Sum256([]byte(cookie.Value))
		s.auth.mu.Lock()
		expires := s.auth.sessions[key]
		if !expires.After(now()) {
			delete(s.auth.sessions, key)
		}
		s.auth.mu.Unlock()
		if expires.After(now()) {
			p := principalFor("admin", "admin")
			p.LoginEnabled = true
			return p, nil
		}
	}
	return shared, nil
}

func (s *Server) authAPI(w http.ResponseWriter, r *http.Request, p Principal, path []string, raw json.RawMessage) {
	respond := func(p Principal) {
		protocol := 1
		if s.Deployment != nil {
			protocol = max(1, s.Deployment.Protocol)
		}
		reply(w, 200, struct {
			Principal
			Protocol     int  `json:"protocol"`
			CodexEnabled bool `json:"codex_enabled"`
		}{p, protocol, s.Deployment != nil && s.Deployment.codexBin != ""})
	}
	if path[0] == "me" && len(path) == 1 && r.Method == "GET" {
		respond(p)
		return
	}
	if path[0] != "auth" || len(path) != 2 || r.Method != "POST" || !among(path[1], "login", "logout") {
		errorReply(w, missing())
		return
	}
	d := s.Deployment
	if d == nil || !p.LoginEnabled || !d.adminTransport(r) {
		errorReply(w, forbidden())
		return
	}
	cookie := &http.Cookie{Name: adminCookie, Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: d.secureRequest(r), MaxAge: -1}
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	if old, e := r.Cookie(adminCookie); e == nil {
		delete(s.auth.sessions, sha256.Sum256([]byte(old.Value)))
	}
	if path[1] == "logout" {
		http.SetCookie(w, cookie)
		p = principalFor("shared", "user")
		p.LoginEnabled = true
		respond(p)
		return
	}
	if s.auth.failures == nil {
		s.auth.failures = make(map[string]loginLimit)
		s.auth.sessions = make(map[[32]byte]time.Time)
	}
	t := now()
	for k, entry := range s.auth.failures {
		if !entry.until.After(t) {
			delete(s.auth.failures, k)
		}
	}
	ip := requestIP(r).String()
	retry := s.auth.failures[ip]
	if retry.count >= 8 || len(s.auth.failures) >= 1024 {
		errorReply(w, &problem{Code: "too_many_attempts", Message: "尝试过多，请稍后再试", Status: 429})
		return
	}
	var login struct {
		Password string `json:"password"`
	}
	if json.Unmarshal(raw, &login) != nil || !secureEqual(login.Password, d.adminPassword) {
		s.auth.failures[ip] = loginLimit{retry.count + 1, t.Add(time.Minute)}
		errorReply(w, &problem{Code: "invalid_login", Message: "管理员密码无效", Status: 401})
		return
	}
	delete(s.auth.failures, ip)
	for k, expires := range s.auth.sessions {
		if !expires.After(t) {
			delete(s.auth.sessions, k)
		}
	}
	if len(s.auth.sessions) >= 128 {
		errorReply(w, conflict("session_limit", "活跃管理员会话过多"))
		return
	}
	cookie.Value = id() + id()
	cookie.MaxAge = int(sessionDuration / time.Second)
	s.auth.sessions[sha256.Sum256([]byte(cookie.Value))] = t.Add(sessionDuration)
	http.SetCookie(w, cookie)
	p = principalFor("admin", "admin")
	p.LoginEnabled = true
	respond(p)
}

func routeAllowed(p Principal, path []string, method string) bool {
	if p.Scope == "viewer" && method != "GET" {
		return false
	}
	if p.Mode == "managed" && path[0] == "work-schedules" && pathPart(path, 1) == "control" && !p.Admin {
		return false
	}
	if path[0] == "settings" && len(path) == 2 && method == "GET" && path[1] == "summary" {
		return p.Mode != "legacy" || p.Admin
	}
	if path[0] == "settings" {
		if len(path) == 2 && path[1] == "unknown-runs" && method == "GET" {
			return p.CanResolve
		}
		return p.CanManage
	}
	if path[0] == "runs" {
		if pathPart(path, 2) == "resolve" {
			return p.CanResolve && len(path) == 3 && method == "POST"
		}
	}
	return true
}

func canSeeInteractions(p Principal, run Run) bool {
	if delegatedCodex(runPrincipal(run)) {
		return p.Mode == "managed" && p.Scope == "admin" && strings.HasPrefix(run.AuthVersion, automationOwner(p.ID, p.AuthVersion))
	}
	if run.Plan != nil && run.Plan.Runtime.Model.AuthMode == "chatgpt" {
		return p.Mode == "managed" && p.Scope == "admin" && p.ID == run.Actor && p.AuthVersion == run.AuthVersion
	}
	return p.CanApprove || (run.Actor != "" && run.Actor == p.ID)
}

func canAccessInteractions(st *State, path []string, read bool) bool {
	if path[0] != "runs" || pathPart(path, 2) != "interactions" {
		return true
	}
	run := st.Runs[pathPart(path, 1)]
	if read || st.Principal.CanApprove || delegatedCodex(runPrincipal(run)) || run.Plan != nil && run.Plan.Runtime.Model.AuthMode == "chatgpt" {
		return canSeeInteractions(st.Principal, run)
	}
	for _, x := range run.Interactions {
		if x.ID == pathPart(path, 3) && x.Kind == "question" && run.Actor == st.Principal.ID {
			return true
		}
	}
	return false
}

// Validate object ownership before serving a cached receipt or transcript.
func allowedObject(st *State, path []string) bool {
	var debugID string
	switch path[0] {
	case "debug-sessions":
		debugID = pathPart(path, 1)
	case "runs":
		run := st.Runs[pathPart(path, 1)]
		if len(path) == 3 && path[2] == "resolve" && st.Principal.CanResolve {
			return true
		}
		if run.Purpose == "debug" {
			debugID = run.DebugID
		}
	}
	if debugID == "" {
		return true
	}
	d, ok := st.Debug[debugID]
	return ok && ownsDebug(st, d)
}

// Run lists and cancel responses expose the same information as a run detail.
// Project copies of run values without modifying stored interactions.
func projectInteractions(p Principal, data any) any {
	project := func(run Run) Run {
		if !canSeeInteractions(p, run) {
			run.Interactions = nil
		}
		return run
	}
	switch v := data.(type) {
	case Run:
		return project(v)
	case map[string]any:
		for _, key := range []string{"items", "runs"} {
			if rows, ok := v[key].([]Run); ok {
				for i := range rows {
					rows[i] = project(rows[i])
				}
			}
		}
	}
	return data
}

// A debug session can have receipts from the old unscoped namespace and from
// several endpoints (including interaction answers and historical retries).
// Erase those records in the transaction that deletes the session itself.
func forgetDebugReceipts(st *State, debugID string, runIDs []string) {
	ids := make(map[string]bool, len(runIDs))
	for _, runID := range runIDs {
		ids[runID] = true
	}
	for key, receipt := range st.Receipts {
		_, rest, found := strings.Cut(key, ":/api/")
		if !found {
			continue
		}
		path, _, _ := strings.Cut(rest, ":")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		switch pathPart(parts, 0) {
		case "debug-sessions":
			if pathPart(parts, 1) == debugID {
				delete(st.Receipts, key)
			}
		case "runs":
			if ids[pathPart(parts, 1)] {
				delete(st.Receipts, key)
			}
		case "agents":
			if pathPart(parts, 2) == "debug-sessions" {
				var created struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(receipt.Body, &created) == nil && created.ID == debugID {
					delete(st.Receipts, key)
				}
			}
		}
	}
}
