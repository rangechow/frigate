package frigate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func accountFixture(t *testing.T, root string, store Store, bin string) (*Server, *browserFixture) {
	t.Helper()
	t.Setenv("FRIGATE_DSH_HOME", filepath.Join(root, "private"))
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "node")
	t.Setenv("FRIGATE_CODEX_BIN", bin)
	t.Setenv("FRIGATE_ADMIN_PASSWORD", "init-proof")
	t.Setenv("FRIGATE_DSH_ROOTS", "")
	t.Setenv("FRIGATE_DSH_PROFILES", "frigate")
	s := &Server{Store: store}
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	if err := s.InitializeAccess(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.CloseAccess)
	b := testBrowser(s)
	if b.me(t)["mode"] == "setup" {
		b.initialize(t, "init-proof")
	} else {
		b.ask(t, "auth/login", fields{"username": "owner", "password": "owner-password"}, 200)
		b.me(t)
	}
	return s, b
}

func fakeAccountBin(t *testing.T, root string) string {
	t.Helper()
	cli, err := os.ReadFile("../../runtime/test/chatgpt-cli.mjs")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "codex.mjs")
	if err := os.WriteFile(bin, cli, 0700); err != nil {
		t.Fatal(err)
	}
	return bin
}
func TestCodexAccountRestart(t *testing.T) {
	root := t.TempDir()
	bin := fakeAccountBin(t, root)
	store := NewMemoryStore()
	s, b := accountFixture(t, root, store, bin)
	const path = "settings/codex/"
	b.ask(t, path+"login", fields{"access_token": "forbidden"}, 422)
	r := b.call(path+"login", fields{}, "not-a-persistent-receipt")
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r.Body.String(), "auth_url") {
		t.Fatal("login did not start")
	}
	b.ask(t, path+"login", fields{}, 409)
	if err := os.WriteFile(filepath.Join(root, "login.txt"), []byte("allow"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		result := b.ask(t, path+"account", nil, 200)
		if result["status"] == "signed_in" {
			break
		}
		if result["status"] != "pending" || time.Now().After(deadline) {
			t.Fatal("login failed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.CloseAccess()
	// Reconstruct from the same serialized state used for persistence. The
	// new service must not depend on a browser session or in-memory account.
	state := string(store.state)
	for _, sensitive := range []string{"auth_url", "fixture@example.invalid", "fixture-secret-never-return", "oauth/authorize", "not-a-persistent-receipt"} {
		if strings.Contains(state, sensitive) {
			t.Fatal("private authentication data in stored state")
		}
	}
	next := NewMemoryStore()
	next.state = []byte(state)
	_, again := accountFixture(t, root, next, bin)
	status := again.ask(t, path+"account", nil, 200)
	if status["status"] != "signed_in" || status["plan_type"] != "plus" || status["limits"] == nil {
		t.Fatal("native sign-in did not survive restart")
	}
	if again.ask(t, path+"logout", fields{}, 200)["status"] != "signed_out" {
		t.Fatal("logout failed")
	}
	if again.ask(t, path+"account", nil, 200)["status"] != "signed_out" {
		t.Fatal("account retained after native logout")
	}
}

func TestCodexAccountBoundaries(t *testing.T) {
	root := t.TempDir()
	d := &Deployment{}
	key := codexAccountKey("local:one", "generation")
	if key == codexAccountKey("local:one", "other") || key == codexAccountKey("local:two", "generation") {
		t.Fatal("shared account namespace")
	}
	t.Setenv("FRIGATE_DSH_HOME", filepath.Join(root, "private"))
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	d.Roots = []string{canonical}
	if _, err := d.accountHome(key, true); err == nil {
		t.Fatal("allowed a credential directory inside a workspace")
	}
	d.Roots = nil
	if err := os.Symlink(root, filepath.Join(root, "private", "frigate-codex-accounts", key)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.accountHome(key, true); err == nil {
		t.Fatal("followed a credential symlink")
	}
	s := testAccessServer(t, "open")
	s.Deployment.Protocol = 2
	s.Deployment.codexBin = fakeAccountBin(t, root)
	b := testBrowser(s)
	b.me(t)
	b.ask(t, "settings/codex/account", nil, 403)
	b.ask(t, "settings/codex/login", fields{}, 403)
}

func TestAccountProjection(t *testing.T) {
	var limits nativeLimits
	if err := json.Unmarshal([]byte(`{"rateLimits":{"primary":{"usedPercent":103,"windowDurationMins":5,"resetsAt":1730947200},"secondary":{"usedPercent":0}}}`), &limits); err != nil {
		t.Fatal(err)
	}
	v := limits.view()
	if len(v) != 1 || v[0].Primary.Remaining != 0 || v[0].Secondary.Remaining != 100 || v[0].Primary.Reset != 1730947200 {
		t.Fatal("invalid quota")
	}
	base := "https://auth.openai.com/oauth/authorize?state=s&redirect_uri=http%3A%2F%2Flocalhost%3A1455%2Fauth%2Fcallback"
	if !validLoginURL(base) {
		t.Fatal("rejected native OAuth")
	}
	for _, bad := range []string{base + "#token", base + "&access_token=foo", strings.Replace(base, "localhost", "other.example", 1), strings.Replace(base, "auth.openai.com", "auth.openai.com.example", 1), strings.Replace(base, "https:", "http:", 1)} {
		if validLoginURL(bad) {
			t.Fatal("untrusted login URL")
		}
	}
}

// The opt-in probe only starts and cancels a fresh native OAuth flow. No
// browser is opened and neither the URL nor private account data is printed.
func TestNativeCodexLoginCancel(t *testing.T) {
	bin := os.Getenv("FRIGATE_TEST_CODEX_BIN")
	if bin == "" {
		t.Skip("set FRIGATE_TEST_CODEX_BIN for the isolated native OAuth probe")
	}
	_, b := accountFixture(t, t.TempDir(), NewMemoryStore(), bin)
	const path = "settings/codex/"
	result := b.call(path+"login", fields{}, id())
	if result.Code != 200 {
		t.Fatalf("native login did not start: HTTP %d", result.Code)
	}
	if b.ask(t, path+"cancel", fields{}, 200)["status"] != "signed_out" {
		t.Fatal("native cancel failed")
	}
}
