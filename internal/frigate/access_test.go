package frigate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type browserFixture struct {
	s       *Server
	cookies map[string]*http.Cookie
	gateway string
	version string
}

func testBrowser(s *Server) *browserFixture {
	return &browserFixture{s: s, cookies: map[string]*http.Cookie{}}
}

type fields = map[string]any

func (b *browserFixture) call(path string, data fields, key string) *httptest.ResponseRecorder {
	verb := "GET"
	if data != nil {
		verb = "POST"
	}
	payload, _ := json.Marshal(data)
	r := httptest.NewRequest(verb, "https://localhost/api/"+path, strings.NewReader(string(payload)))
	for _, cookie := range b.cookies {
		r.AddCookie(cookie)
	}
	if b.gateway != "" {
		r.Header.Set("X-Frigate-User", b.gateway)
		r.Header.Set("X-Frigate-Gateway-Token", b.s.Deployment.gatewayToken)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if b.version != "" {
		r.Header.Set("X-Frigate-Authorization-Version", b.version)
	}
	w := httptest.NewRecorder()
	b.s.ServeHTTP(w, r)
	for _, cookie := range w.Result().Cookies() {
		b.cookies[cookie.Name] = cookie
	}
	return w
}
func (b *browserFixture) ask(t *testing.T, path string, data fields, status int) fields {
	t.Helper()
	w := b.call(path, data, id())
	if w.Code != status {
		t.Fatalf("%s: want %d, got %d %s", path, status, w.Code, w.Body)
	}
	return as[fields](t, w.Body.Bytes())
}
func (b *browserFixture) me(t *testing.T) fields {
	t.Helper()
	p := b.ask(t, "me", nil, 200)
	b.version = p["auth_version"].(string)
	return p
}
func testAccessServer(t *testing.T, mode string) *Server {
	t.Helper()
	s := &Server{Deployment: &Deployment{Protocol: 1}, Store: NewMemoryStore()}
	if mode == "setup" {
		s.Deployment.adminPassword = "init-proof"
	}
	if err := s.InitializeAccess(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.CloseAccess)
	return s
}
func (b *browserFixture) modeRequest(t *testing.T, proof string, enable bool) fields {
	t.Helper()
	var preview fields
	if proof != "" && enable {
		preview = fields{"proof": proof}
	}
	v := b.ask(t, "access/preview", preview, 200)
	return fields{"proof": proof, "impact": v["impact"], "expected_revision": v["revision"], "enabled": enable, "username": "owner", "name": "Owner", "password": "owner-password"}
}
func (b *browserFixture) initialize(t *testing.T, proof string) {
	t.Helper()
	b.me(t)
	b.ask(t, "access/mode", b.modeRequest(t, proof, true), 200)
	if p := b.me(t); p["admin"] != true || p["mode"] != "managed" || p["logged_in"] != true {
		t.Fatal(p)
	}
}
func TestAccessInitializationAndSwitch(t *testing.T) {
	s := testAccessServer(t, "open")
	a, b := testBrowser(s), testBrowser(s)
	if p := a.me(t); p["mode"] != "open" || !p["admin"].(bool) || p["id"] == b.me(t)["id"] {
		t.Fatal(p)
	}
	b.ask(t, "people", nil, 403)
	a.ask(t, "access/preview", fields{"proof": "wrong"}, 401)
	file := s.access.codeFile
	body := a.modeRequest(t, s.access.setupCode, true)
	codes := make(chan int, 2)
	for _, v := range []*browserFixture{a, b} {
		go func(client *browserFixture) { codes <- client.call("access/mode", body, id()).Code }(v)
	}
	x, y := <-codes, <-codes
	if (x == 200) == (y == 200) {
		t.Fatalf("race: %v %v", x, y)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("setup file survived")
	}
	if !a.me(t)["admin"].(bool) {
		a, b = b, a
	}
	if b.me(t)["role"] != "viewer" || !a.me(t)["admin"].(bool) {
		t.Fatal("winner and guest not separated")
	}
	a.ask(t, "access/mode", a.modeRequest(t, "owner-password", false), 200)
	if a.me(t)["mode"] != "open" {
		t.Fatal("close failed")
	}
	a.ask(t, "people", nil, 403)
	again := a.modeRequest(t, "", true)
	again["password"] = "wrong"
	a.ask(t, "access/mode", again, 401)
	again["password"] = "owner-password"
	a.ask(t, "access/mode", again, 200)
	if a.me(t)["username"] != "owner" || len(s.access.current.Accounts) != 1 {
		t.Fatal("account replaced")
	}
	// Re-starting with the same store retains accounts but not browser sessions.
	next := &Server{Store: s.Store, Deployment: s.Deployment}
	if err := next.InitializeAccess(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	defer next.CloseAccess()
	a.s = next
	if p := a.me(t); p["mode"] != "managed" || p["role"] != "viewer" {
		t.Fatal(p)
	}
	a.ask(t, "auth/login", fields{"username": "owner", "password": "owner-password"}, 200)
	if a.me(t)["role"] != "admin" {
		t.Fatal("cannot log in after restart")
	}
}
func TestPeopleLifecycleAndRoles(t *testing.T) {
	s := testAccessServer(t, "setup")
	a, b, v := testBrowser(s), testBrowser(s), testBrowser(s)
	if v.me(t)["mode"] != "setup" {
		t.Fatal("unguarded setup")
	}
	v.ask(t, "agents", nil, 401)
	a.initialize(t, "init-proof")
	v.me(t)
	v.ask(t, "people", nil, 401)
	v.ask(t, "works", fields{"title": "no"}, 401)
	v.ask(t, "settings/credentials", nil, 401)
	v.ask(t, "auth/login", fields{"password": "init-proof"}, 401)
	person := fields{"source": "local", "username": "editor", "name": "Editor", "role": "developer", "expected_revision": a.me(t)["access_revision"]}
	res := a.call("people", person, "add")
	if res.Code != 200 {
		t.Fatal(res.Body)
	}
	created := as[fields](t, res.Body.Bytes())
	temp := created["temporary_password"].(string)
	target := created["person"].(fields)["id"].(string)
	dup := a.call("people", person, "add")
	if dup.Code != 200 || strings.Contains(dup.Body.String(), temp) {
		t.Fatal("bad duplicate receipt")
	}
	person["role"] = "admin"
	if w := a.call("people", person, "add"); w.Code != 409 {
		t.Fatal(w.Code)
	}
	a.ask(t, "people/"+a.me(t)["id"].(string)+"/disable", fields{"expected_revision": 1}, 422)
	login := fields{"username": "editor", "password": temp}
	if b.ask(t, "auth/login", login, 200)["must_change"] != true || b.me(t)["can_write"] == true {
		t.Fatal("temporary password gave access")
	}
	login["new_password"] = "personal-password"
	b.ask(t, "auth/login", login, 200)
	if me := b.me(t); me["role"] != "developer" || me["can_automate"] != true || me["can_control"] == true {
		t.Fatal(me)
	}
	v.ask(t, "auth/login", login, 401)
	b.ask(t, "people", nil, 403)
	b.ask(t, "work-schedules/control", fields{"enabled": false}, 403)
	b.ask(t, "settings/credentials", nil, 403)
	b.ask(t, "settings/summary", nil, 200)
	b.ask(t, "agents", fields{"spec": fields{"identity": fields{"name": "test"}}}, 201)
	action := func(act, role string) {
		t.Helper()
		u := s.access.current.Accounts[target]
		preview := a.ask(t, "access/preview?person_id="+target, nil, 200)
		payload := fields{"expected_revision": u.Revision, "impact": preview["impact"], "role": role, "proof": "owner-password"}
		a.ask(t, "people/"+target+"/"+act, payload, 200)
	}
	old := b.cookies[personCookie]
	action("edit", "viewer")
	b.ask(t, "agents", fields{}, 409)
	if b.me(t)["logged_in"] == true {
		t.Fatal("revoked cookie valid")
	}
	login = fields{"username": "editor", "password": "personal-password"}
	b.ask(t, "auth/login", login, 200)
	if b.me(t)["role"] != "viewer" {
		t.Fatal("unexpected role")
	}
	b.ask(t, "agents", fields{}, 403)
	if obj(t, b.ask(t, "agents", nil, 200)) != obj(t, v.ask(t, "agents", nil, 200)) {
		t.Fatal("viewer mismatch")
	}
	action("edit", "developer")
	b.cookies[personCookie] = old
	if b.me(t)["logged_in"] == true {
		t.Fatal("old grant revived")
	}
	b.ask(t, "auth/login", login, 200)
	action("logout", "")
	if b.me(t)["logged_in"] == true {
		t.Fatal("forced logout failed")
	}
	action("disable", "")
	b.ask(t, "auth/login", login, 401)
	action("restore", "viewer")
	b.ask(t, "auth/login", login, 401)
	if s.access.current.Accounts[target].Status != "pending" {
		t.Fatal("restored without reactivation")
	}
	for _, path := range []string{"people", "people/audit"} {
		data := obj(t, a.ask(t, path, nil, 200))
		for _, secret := range []string{temp, "personal-password", "owner-password", "$2a$", "init-proof"} {
			if strings.Contains(data, secret) {
				t.Fatal("secret in roster or audit")
			}
		}
	}
}
func TestAccessViewerProjections(t *testing.T) {
	s := testAccessServer(t, "setup")
	a, v := testBrowser(s), testBrowser(s)
	a.initialize(t, "init-proof")
	if err := s.Store.Update(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		st.Settings.Environments["dev"] = EnvironmentSetting{Ref: "dev", Name: "Demo", Directory: "/private/no", Root: "/private/no"}
		st.Settings.Providers["p"] = ProviderSetting{Ref: "p", Endpoint: "https://private.example.net", Credential: "hidden-value"}
		st.Drafts["x"] = Draft{Spec: Spec{Instructions: "可复制的提示词", Execution: Execution{Directory: "/private/no"}, Extensions: fields{"api_key": "hidden-value"}}}
		st.Agents["x"] = Agent{ID: "x"}
		st.Debug["private"] = DebugSession{ID: "private", OwnerID: "other"}
		st.Runs["private"] = Run{ID: "private", DebugID: "private", Purpose: "debug"}
		st.Runs["run"] = Run{ID: "run", Purpose: "work", WorkID: "work", Config: st.Drafts["x"].Spec, Session: "hidden-value", Actual: &Actual{Directory: "/private/no", Session: "hidden-value"}}
		st.Works["work"] = Work{ID: "work", Directory: "/private/no", Webhook: &WebhookInput{Body: "{\"password\":\"hidden-value\"}"}}
		st.Teams["team"] = Team{ID: "team"}
		st.Webhooks["team"] = webhookEndpoint{Key: "hidden-value", Config: webhookConfig{Keywords: []string{"demo"}}}
		st.Schedules["plan"] = WorkSchedule{ID: "plan", Instruction: "instruction", Template: &ScheduleTemplate{Directory: "/private/no"}}
		st.event("run", "text", fields{"content": "visible"})
		st.event("run", "tool", fields{"arguments": fields{"secret": "hidden-value", "path": "/private/no"}, "output": "Bearer hidden-value"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"agents/x/draft", "runs/run", "works/work/runs", "works/work", "runs/run/events?after_sequence=1", "runs/run/messages", "teams/team/webhook", "work-schedules/plan", "agent-resources", "settings/summary"} {
		got := obj(t, v.ask(t, path, nil, 200))
		for _, marker := range []string{"hidden-value", "/private/no", "private.example.net"} {
			if strings.Contains(got, marker) {
				t.Fatalf("%s leaked %s", path, marker)
			}
		}
		if path == "agents/x/draft" && !strings.Contains(got, "可复制的提示词") {
			t.Error("missing prompt")
		}
		if path == "work-schedules/plan" && !strings.Contains(got, "instruction") {
			t.Error("missing instructions")
		}
	}
	v.ask(t, "debug-sessions/private", nil, 404)
	v.ask(t, "runs/private", nil, 404)
	v.ask(t, "runs/private/events", nil, 404)
	v.ask(t, "teams/team/webhook/preview", fields{}, 401)
}
func TestAccessGatewayMigration(t *testing.T) {
	d := &Deployment{Protocol: 2, gatewayUsers: map[string]string{"boss": "admin", "staff": "approver", "oncall": "resolver", "writer": "user"}, gatewayToken: id()}
	s := &Server{Deployment: d, Store: NewMemoryStore()}
	if err := s.Store.Update(context.Background(), func(st *State) error { st.Works["legacy"] = Work{ID: "legacy"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.InitializeAccess(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	defer s.CloseAccess()
	boss, staff := testBrowser(s), testBrowser(s)
	boss.gateway = "boss"
	staff.gateway = "staff"
	if p := staff.me(t); p["mode"] != "legacy" || p["can_approve"] != true {
		t.Fatal(p)
	}
	staff.ask(t, "access/preview", fields{}, 401)
	boss.initialize(t, "gateway")
	if p := staff.me(t); p["role"] != "developer" || p["can_approve"] == true || p["can_resolve"] == true {
		t.Fatal(p)
	}
	staff.ask(t, "people", nil, 403)
	if p := boss.me(t); p["source"] != "gateway" {
		t.Fatal(p)
	}
}

// Simulate an ambiguous commit: the mutation was saved, but the connection
// failed before the application received confirmation.
type accessCommitLoss struct {
	Store
	failRead bool
}

func (l *accessCommitLoss) Update(c context.Context, fn func(*State) error) error {
	if err := l.Store.Update(c, fn); err != nil {
		return err
	}
	return context.DeadlineExceeded
}
func (l *accessCommitLoss) View(c context.Context, fn func(*State) error) error {
	if l.failRead {
		return context.DeadlineExceeded
	}
	return l.Store.View(c, fn)
}
func TestAccessAmbiguousCommitFailsClosed(t *testing.T) {
	for _, unavailable := range []bool{true, false} {
		s := testAccessServer(t, "open")
		a := testBrowser(s)
		a.me(t)
		req := a.modeRequest(t, s.access.setupCode, true)
		s.Store = &accessCommitLoss{s.Store, unavailable}
		a.ask(t, "access/mode", req, 500)
		if unavailable {
			a.ask(t, "me", nil, 503)
			a.ask(t, "agents", fields{}, 503)
		} else if a.me(t)["role"] != "viewer" {
			t.Error("ambiguous commit kept an open administrator")
		}
	}
}
func TestAccessOwnCommentsAndVersionBinding(t *testing.T) {
	s := testAccessServer(t, "setup")
	a := testBrowser(s)
	a.initialize(t, "init-proof")
	adminID := a.me(t)["id"]
	if err := s.Store.Update(context.Background(), func(st *State) error {
		st.Works["w"] = Work{ID: "w", Status: "backlog"}
		st.Comments["c"] = Comment{ID: "c", AuthorID: "other", AuthorType: "human", WorkID: "w", Revision: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.ask(t, "comments/c", fields{"expected_revision": 1}, 404)
	r := httptest.NewRequest("DELETE", "https://localhost/api/comments/c", strings.NewReader(`{"expected_revision":1}`))
	r.AddCookie(a.cookies[personCookie])
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cannot edit someone else's comment", w.Code)
	}
	c := a.ask(t, "works/w/comments", fields{"content": "note", "comment_type": "note"}, 201)["entity"].(fields)
	if c["author_id"] != adminID || c["author_name"] != "Owner" {
		t.Fatal("missing author")
	}
	a.version = "expired"
	a.ask(t, "people", fields{}, 409)
	a.me(t)
	a.ask(t, "auth/logout", fields{}, 200)
	if a.me(t)["role"] != "viewer" {
		t.Fatal("logout failed")
	}
}
func TestAccessPasswordRotationAndImpact(t *testing.T) {
	s := testAccessServer(t, "setup")
	a := testBrowser(s)
	a.initialize(t, "init-proof")
	q := fields{"username": "next", "name": "Next", "source": "local", "role": "developer", "expected_revision": a.me(t)["access_revision"]}
	res := a.ask(t, "people", q, 200)
	u := res["person"].(fields)
	target := u["id"].(string)
	base := "people/" + target + "/"
	preview := a.ask(t, "access/preview?person_id="+target, nil, 200)
	body := fields{"proof": "owner-password", "expected_revision": u["revision"], "impact": preview["impact"]}
	if err := s.Store.Update(context.Background(), func(st *State) error {
		st.Runs["q"] = Run{ID: "q", Status: "queued", Actor: target}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.ask(t, base+"reset", body, 409)
	body["impact"] = a.ask(t, "access/preview?person_id="+target, nil, 200)["impact"]
	fresh := a.ask(t, base+"reset", body, 200)["temporary_password"]
	b := testBrowser(s)
	b.ask(t, "auth/login", fields{"username": "next", "password": res["temporary_password"]}, 401)
	b.ask(t, "auth/login", fields{"username": "next", "password": fresh, "new_password": "fresh-password"}, 200)
	if !b.me(t)["can_write"].(bool) {
		t.Fatal("fresh credentials did not activate account")
	}
	if err := s.Store.View(context.Background(), func(st *State) error {
		if st.Runs["q"].Status != "cancelled" {
			t.Error("old authorization survived reset")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAccessCannotLoseProtectedMode(t *testing.T) {
	s := testAccessServer(t, "setup")
	a := testBrowser(s)
	a.initialize(t, "init-proof")
	if err := s.Store.Update(context.Background(), func(st *State) error {
		st.Access.Mode = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	next := &Server{Store: s.Store, Deployment: s.Deployment}
	if err := next.InitializeAccess(context.Background(), true); err == nil {
		t.Fatal("incomplete persisted access state was treated as a legacy installation")
	}
}
func TestViewerPreservesPublicLinksAndUsage(t *testing.T) {
	s := testAccessServer(t, "setup")
	w := httptest.NewRecorder()
	s.businessReply(w, Principal{Scope: "viewer"}, 200, fields{
		"content":      "Read https://example.org/report and /private/workspace",
		"input_tokens": 12, "max_tokens": 100, "session_id": "internal-session", "instance": "private-instance",
		"url": "https://example.org/hooks/very-secret-webhook-key"})
	body := w.Body.String()
	for _, want := range []string{"https://example.org/report", "input_tokens", "max_tokens"} {
		if !strings.Contains(body, want) {
			t.Error("missing", want)
		}
	}
	for _, secret := range []string{"internal-session", "private-instance", "very-secret-webhook-key", "/private/workspace"} {
		if strings.Contains(body, secret) {
			t.Error("leaked", secret)
		}
	}
}
