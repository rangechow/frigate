package frigate

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type settingsClient struct {
	server  *Server
	session *http.Cookie
}

func (c settingsClient) call(t *testing.T, method, path, body string, status int, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://test.local/api/"+path, strings.NewReader(body))
	if c.session != nil {
		r.AddCookie(c.session)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	c.server.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: want %d got %d: %s", method, path, status, w.Code, w.Body.String())
	}
	return w
}
func settingsFixture(t *testing.T) settingsClient {
	t.Helper()
	t.Setenv("FRIGATE_CONCURRENCY", "4")
	t.Setenv("FRIGATE_MAX_TIMEOUT", "1000")
	t.Setenv("FRIGATE_ADMIN_PASSWORD", "fixture-admin")
	t.Setenv("FRIGATE_CREDENTIAL_DIR", filepath.Join(t.TempDir(), "vault"))
	t.Setenv("FRIGATE_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString([]byte("12345678123456781234567812345678")))
	t.Setenv("FRIGATE_CREDENTIAL_ENVS", "DEEPSEEK_API_KEY")
	t.Setenv("DEEPSEEK_API_KEY", "fixture-key-only")
	t.Setenv("FRIGATE_DSH_ROOTS", t.TempDir())
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "fixture")
	t.Setenv("FRIGATE_GATEWAY_TOKEN", strings.Repeat("x", 32))
	t.Setenv("FRIGATE_GATEWAY_USERS", `{"other":"user","alice":"resolver"}`)
	t.Setenv("FRIGATE_MODEL_ENDPOINTS", "https://api.deepseek.com,https://example.com")
	s := &Server{Store: NewMemoryStore(), Resources: []Resource{{Kind: "skills", Name: "QA", Ref: "qa", Version: "1"}}}
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	c := settingsClient{server: s}
	w := c.call(t, "POST", "auth/login", `{"password":"fixture-admin"}`, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("admin cookie missing protections")
	}
	c.session = cookies[0]
	return c
}
func TestSettingsAuthScopes(t *testing.T) {
	admin := settingsFixture(t)
	shared := settingsClient{server: admin.server}
	shared.call(t, "GET", "settings/runtime", "", 403, "X-Frigate-User", "alice")
	shared.call(t, "GET", "me", "", 403, "X-Frigate-Gateway-Token", "forged", "X-Frigate-User", "alice")
	shared.call(t, "POST", "auth/login", `{"password":"incorrect"}`, 401)
	shared.call(t, "POST", "runs/no-run/resolve", `{}`, 403)
	admin.call(t, "POST", "settings/runtime/check", `{}`, 403, "Origin", "https://foreign")
	me := as[Principal](t, shared.call(t, "GET", "me", "", 200, "X-Frigate-Gateway-Token", strings.Repeat("x", 32), "X-Frigate-User", "alice").Body.Bytes())
	if !me.CanResolve || me.Admin || me.CanApprove || me.CanManage {
		t.Fatalf("resolver received extra privileges: %+v", me)
	}
	headers := []string{"Idempotency-Key", "create-agent-1"}
	body := `{"spec":{"identity":{"name":"scope-test"}}}`
	a := as[AgentView](t, shared.call(t, "POST", "agents", body, 201, headers...).Body.Bytes())
	b := as[AgentView](t, admin.call(t, "POST", "agents", body, 201, headers...).Body.Bytes())
	if a.ID == b.ID {
		t.Fatal("different principals replayed same receipt")
	}
	if err := admin.server.Store.Update(context.Background(), func(st *State) error {
		st.Debug["private"] = DebugSession{ID: "private", OwnerID: "admin", AgentID: b.ID}
		st.Runs["private-run"] = Run{ID: "private-run", DebugID: "private", Purpose: "debug", Actor: "admin"}
		st.Runs["shared-run"] = Run{ID: "shared-run", Purpose: "work", Actor: "shared", Interactions: []Interaction{{ID: "ap", Kind: "approval"}, {ID: "q", Kind: "question"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	shared.call(t, "GET", "runs/private-run/events", "", 404)
	shared.call(t, "GET", "debug-sessions/private", "", 404)
	admin.call(t, "GET", "debug-sessions/private", "", 200)
	shared.call(t, "POST", "runs/shared-run/interactions/ap/answer", `{}`, 403)
	admin.call(t, "POST", "auth/logout", `{}`, 200)
	admin.call(t, "GET", "settings/runtime", "", 403)
}

func TestSettingsManagedCredentialRotation(t *testing.T) {
	admin := settingsFixture(t)
	s := admin.server
	path := "settings/credentials"
	create := `{"ref":"managed","purpose":"model","name":"Shared","source":"managed","endpoint":"https://api.deepseek.com"}`
	admin.call(t, "POST", path, strings.TrimSuffix(create, "}")+`,"value":"must-not-be-saved"}`, 422)
	admin.call(t, "POST", path, create, 201)
	path += "/managed"
	rotate := `{"expected_revision":1,"operation_id":"rotate-1","value":"secret-of-the-day"}`
	result := admin.call(t, "PUT", path+"/secret", rotate, 200, "Idempotency-Key", "check-bypass")
	if op := as[CredentialOperation](t, result.Body.Bytes()); op.Status != "completed" || op.Revision != 2 {
		t.Fatalf("unexpected rotation result %+v", op)
	}
	admin.call(t, "PUT", path+"/secret", rotate, 200)
	admin.call(t, "GET", path+"/operations/rotate-1", "", 200)
	admin.call(t, "POST", "settings/providers", `{"name":"DeepSeek","ref":"deepseek","endpoint":"https://example.com","credential_ref":"managed"}`, 422)
	admin.call(t, "POST", "settings/providers", `{"name":"DeepSeek","ref":"deepseek","endpoint":"https://api.deepseek.com","credential_ref":"managed"}`, 201)
	admin.call(t, "DELETE", path, `{"expected_revision":2}`, 409)
	verify := func(want string) {
		t.Helper()
		if err := s.Store.View(context.Background(), func(st *State) error {
			p := st.Settings.Providers["deepseek"]
			env, err := s.Deployment.CredentialEnv(st, p)
			if want == "" && err == nil {
				return fmt.Errorf("disabled key remained active")
			}
			if want != "" && (err != nil || env["DEEPSEEK_API_KEY"] != want || len(env) != 2) {
				return fmt.Errorf("runtime did not receive selected key")
			}
			state, _ := json.Marshal(st)
			hash := sha256.Sum256([]byte(rotate))
			for _, secret := range []string{"secret-of-the-day", "secret-next", "check-bypass", hex.EncodeToString(hash[:])} {
				if strings.Contains(string(state), secret) {
					return fmt.Errorf("secret or hash written to workspace")
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	verify("secret-of-the-day")
	admin.call(t, "PUT", path+"/secret", `{"expected_revision":1,"operation_id":"stale","value":"unused"}`, 409)
	admin.call(t, "PUT", path+"/secret", `{"expected_revision":2,"operation_id":"rotate-2","value":"secret-next"}`, 200)
	verify("secret-next")
	entries, err := os.ReadDir(s.Deployment.vaultDir)
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected encrypted generation count")
	}
	stored, err := os.ReadFile(filepath.Join(s.Deployment.vaultDir, entries[0].Name()))
	if err != nil || strings.Contains(string(stored), "secret-next") {
		t.Fatal("invalid vault storage")
	}
	admin.call(t, "POST", path+"/disable", `{"expected_revision":3}`, 201)
	verify("")
}

func TestSettingsExternalSourceAndCheck(t *testing.T) {
	admin := settingsFixture(t)
	shared := settingsClient{server: admin.server}
	bind := `{"ref":"external","name":"External","source":"environment","source_ref":"DEEPSEEK_API_KEY","purpose":"model","endpoint":"https://api.deepseek.com"}`
	admin.call(t, "POST", "settings/credentials", strings.Replace(bind, "DEEPSEEK_API_KEY", "FRIGATE_ADMIN_PASSWORD", 1), 422)
	admin.call(t, "POST", "settings/credentials", bind, 201)
	admin.call(t, "PUT", "settings/credentials/external/secret", `{"operation_id":"rotate","expected_revision":1,"value":"unused"}`, 403)
	admin.call(t, "POST", "settings/providers", `{"name":"DeepSeek","ref":"deepseek","endpoint":"https://api.deepseek.com","credential_ref":"external"}`, 201)
	admin.call(t, "POST", "settings/models", `{"name":"Chat","ref":"chat","provider_ref":"deepseek","model_id":"chat-test","options_schema":{"reasoning_effort":{"type":"string","enum":["medium","high"]}}}`, 201)
	root := admin.server.Deployment.Roots[0]
	environment := obj(t, map[string]any{"ref": "here", "name": "Local", "kind": "local", "root": root, "access": "read", "scope": "admin", "capacity": 1})
	admin.call(t, "POST", "settings/environments", strings.Replace(environment, root, filepath.Dir(root), 1), 422)
	admin.call(t, "POST", "settings/environments", environment, 201)
	admin.call(t, "PUT", "settings/runtime", `{"expected_revision":1,"profile_ref":"frigate","default_model_ref":"chat","default_environment_ref":"here","concurrency":5,"timeout_seconds":320}`, 422)
	admin.call(t, "PUT", "settings/runtime", `{"expected_revision":1,"profile_ref":"frigate","default_model_ref":"chat","default_environment_ref":"here","concurrency":2,"timeout_seconds":320}`, 200)
	catalog := shared.call(t, "GET", "agent-resources", "", 200).Body.String()
	for _, forbidden := range []string{"here", "fixture-key-only", "credential_ref", "api.deepseek.com", root} {
		if strings.Contains(catalog, forbidden) {
			t.Fatal("privileged details in ordinary catalog")
		}
	}
	if !strings.Contains(catalog, `"kind":"skill"`) || !strings.Contains(catalog, `"default":true`) {
		t.Fatalf("catalog missing imports/default: %s", catalog)
	}
	var calls atomic.Int32
	admin.server.RuntimeCheck = func(ctx context.Context, kind string, plan ExecutionPlan, env map[string]string) (map[string]any, error) {
		calls.Add(1)
		if err := admin.server.Store.View(ctx, func(st *State) error { return nil }); err != nil {
			return nil, err
		}
		if kind != "model" || env["DEEPSEEK_API_KEY"] != "fixture-key-only" || plan.Runtime.Model.ID != "chat-test" {
			return nil, fmt.Errorf("invalid invocation")
		}
		return map[string]any{"runtime_version": "v1.2.3", "message": "fixture-key-only", "capabilities": []any{"approval", "fixture-key-only"}}, nil
	}
	url := "settings/models/chat/check"
	admin.call(t, "POST", url, `{"prompt":"arbitrary input"}`, 422)
	check := as[checkReceipt](t, admin.call(t, "POST", url, `{}`, 202, "Idempotency-Key", "single").Body.Bytes())
	admin.call(t, "POST", url, `{}`, 202, "Idempotency-Key", "single")
	waitUntil := time.Now().Add(3 * time.Second)
	var c SettingCheck
	for time.Now().Before(waitUntil) {
		c = as[SettingCheck](t, admin.call(t, "GET", "settings/checks/"+check.ID, "", 200).Body.Bytes())
		if c.Status == "passed" {
			break
		}
		time.Sleep(time.Millisecond * 20)
	}
	if c.Status != "passed" || c.Versions["runtime"] != "v1.2.3" || strings.Contains(obj(t, c), "fixture-key-only") || calls.Load() != 1 {
		t.Fatalf("bad check: %+v", c)
	}
	admin.call(t, "POST", "settings/credentials/external/disable", `{"expected_revision":1}`, 201)
	changed := as[SettingCheck](t, admin.call(t, "GET", "settings/checks/"+check.ID, "", 200).Body.Bytes())
	if changed.Status != "stale" {
		t.Fatal("verification survived credentials revocation")
	}
}

type interruptedStore struct {
	Store
	remain int
}

func (s *interruptedStore) Update(ctx context.Context, f func(*State) error) error {
	s.remain--
	if s.remain == 0 {
		return fmt.Errorf("simulated write outage")
	}
	return s.Store.Update(ctx, f)
}
func TestSettingsCredentialReconciliationAndDelete(t *testing.T) {
	admin := settingsFixture(t)
	s := admin.server
	path := "settings/credentials"
	admin.call(t, "POST", path, `{"ref":"recover","purpose":"model","name":"Recovery","source":"managed","endpoint":"https://api.deepseek.com"}`, 201)
	path += "/recover"
	original := s.Store
	s.Store = &interruptedStore{Store: original, remain: 2}
	write := `{"operation_id":"interrupted","expected_revision":1,"value":"test-only-recovery"}`
	op := as[CredentialOperation](t, admin.call(t, "PUT", path+"/secret", write, 200).Body.Bytes())
	if op.Status != "unknown" {
		t.Fatal("database failure claimed success")
	}
	s.Store = original
	pending := as[CredentialOperation](t, admin.call(t, "PUT", path+"/secret", write, 200).Body.Bytes())
	if pending.Status != "pending" {
		t.Fatal("unexpected pending operation")
	}
	verified := as[CredentialOperation](t, admin.call(t, "GET", path+"/operations/interrupted", "", 200).Body.Bytes())
	if verified.Status != "completed" || verified.Revision != 2 {
		t.Fatalf("reconciliation failed %+v", verified)
	}
	if err := s.Store.View(context.Background(), func(st *State) error {
		c := st.Settings.Credentials["recover"]
		value, err := s.Deployment.readSecret(c, c.ActiveOperation)
		if err != nil || string(value) != "test-only-recovery" || c.PendingOperation != "" {
			return fmt.Errorf("write was not recovered")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "DELETE", path, `{"expected_revision":1}`, 409)
	admin.call(t, "DELETE", path, `{"expected_revision":2}`, 200)
	if files, err := os.ReadDir(s.Deployment.vaultDir); err != nil || len(files) != 0 {
		t.Fatal("credential vault retained deleted generation")
	}
	admin.call(t, "PUT", path+"/secret", write, 404)
}

func TestSettingsUnknownRunsAndCleanup(t *testing.T) {
	admin := settingsFixture(t)
	s := admin.server
	shared := settingsClient{server: s}
	if err := s.Store.Update(context.Background(), func(st *State) error {
		st.Debug["secret-debug"] = DebugSession{ID: "secret-debug", OwnerID: "gateway:other"}
		st.Runs["undetermined"] = Run{ID: "undetermined", DebugID: "secret-debug", Status: "running", Observation: "unknown", Purpose: "debug", Instance: "active", Message: "private-prompt", Session: "private-session"}
		st.Cleanup["key"] = CleanupJob{DebugID: "secret-debug", SessionID: "private-session", Attempts: 3, Status: "failed"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	shared.call(t, "GET", "settings/unknown-runs", "", 403)
	hdr := []string{"X-Frigate-Gateway-Token", strings.Repeat("x", 32), "X-Frigate-User", "alice"}
	shared.call(t, "GET", "settings/session-cleanup", "", 403, hdr...)
	list := shared.call(t, "GET", "settings/unknown-runs", "", 200, hdr...)
	if !strings.Contains(list.Body.String(), "undetermined") {
		t.Fatal("resolver could not find blocked slot")
	}
	shared.call(t, "GET", "runs/undetermined", "", 404, hdr...)
	shared.call(t, "POST", "runs/undetermined/resolve", `{"execution_instance":"stale","status":"cancelled","reason":"ack"}`, 409, hdr...)
	result := shared.call(t, "POST", "runs/undetermined/resolve", `{"execution_instance":"active","status":"cancelled","reason":"ack"}`, 201, hdr...)
	jobs := admin.call(t, "GET", "settings/session-cleanup", "", 200)
	for _, body := range []string{list.Body.String(), result.Body.String(), jobs.Body.String()} {
		if strings.Contains(body, "private-") || strings.Contains(body, "secret-debug") {
			t.Fatal("private debug data in recovery view")
		}
	}
	admin.call(t, "POST", "settings/session-cleanup/key/retry", `{}`, 201)
	admin.call(t, "POST", "settings/session-cleanup/key/retry", `{}`, 409)
}

func TestSettingsSharedPasswordAndReceiptIsolation(t *testing.T) {
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "")
	t.Setenv("FRIGATE_ADMIN_PASSWORD", "private-test")
	t.Setenv("FRIGATE_GATEWAY_TOKEN", "")
	t.Setenv("FRIGATE_GATEWAY_USERS", "")
	t.Setenv("FRIGATE_CREDENTIAL_DIR", "")
	t.Setenv("FRIGATE_CREDENTIAL_KEY", "")
	s := &Server{Store: NewMemoryStore(), Password: "shared-fixture"}
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	shared := settingsClient{server: s}
	auth := []string{"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:shared-fixture"))}
	shared.call(t, "GET", "me", "", 401)
	shared.call(t, "GET", "me", "", 200, auth...)
	shared.call(t, "GET", "settings/runtime", "", 403, auth...)
	login := shared.call(t, "POST", "auth/login", `{"password":"private-test"}`, 200, auth...)
	admin := settingsClient{server: s, session: login.Result().Cookies()[0]}
	admin.call(t, "GET", "settings/runtime", "", 200, auth...)
	agent := as[AgentView](t, shared.call(t, "POST", "agents", `{"spec":{"identity":{"name":"QA"}}}`, 201, auth...).Body.Bytes())
	key := append(auth, "Idempotency-Key", "first")
	path := "agents/" + agent.ID + "/debug-sessions"
	debug := as[DebugSession](t, shared.call(t, "POST", path, `{"expected_draft_revision":1}`, 201, key...).Body.Bytes())
	path = "debug-sessions/" + debug.ID
	run := as[Run](t, shared.call(t, "POST", path+"/messages", `{"content":"private-debug-text"}`, 201, key...).Body.Bytes())
	admin.call(t, "GET", path, "", 404, auth...)
	shared.call(t, "POST", "runs/"+run.ID+"/cancel", `{}`, 201, key...)
	shared.call(t, "DELETE", path, `{}`, 200, auth...)
	if err := s.Store.View(context.Background(), func(st *State) error {
		raw, _ := json.Marshal(st.Receipts)
		if strings.Contains(string(raw), "private-debug-text") || strings.Contains(string(raw), debug.ID) || strings.Contains(string(raw), run.ID) {
			return fmt.Errorf("debug receipt survived deletion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
