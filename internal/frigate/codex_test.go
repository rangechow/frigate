package frigate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const codexAgent = `{"spec":{"identity":{"name":"Codex"},"execution":{"engine":"codex"}}}`

func TestCodexRequiresOptInAndV2(t *testing.T) {
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "fixture")
	t.Setenv("FRIGATE_CODEX_BIN", "relative/codex")
	if err := (&Server{}).ConfigureSettings(); err == nil || !strings.Contains(err.Error(), "FRIGATE_CODEX_BIN") {
		t.Fatalf("relative Codex binary accepted: %v", err)
	}
	t.Setenv("FRIGATE_CODEX_BIN", "")
	s, _ := v2Test(t)
	request(t, s, "POST", "/api/agents", codexAgent, 422, "")
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "")
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	me := as[map[string]any](t, request(t, s, "GET", "/api/me", "", 200, ""))
	if me["codex_enabled"] != false {
		t.Fatal("Codex advertised without a v2 launcher")
	}
	request(t, s, "POST", "/api/agents", codexAgent, 422, "")
	for _, engine := range []string{"codex", "other"} {
		if err := v1RunScope(newState(), Run{AuthScope: "admin", Config: Spec{Execution: Execution{Engine: engine}}}); err == nil {
			t.Errorf("legacy launcher accepted %q", engine)
		}
	}
}

func TestCodexDeploymentIsolation(t *testing.T) {
	s := &Server{}
	root, outside := t.TempDir(), t.TempDir()
	bin := filepath.Join(outside, "codex")
	local := filepath.Join(root, "local-codex")
	for _, path := range []string{bin, local} {
		if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) string {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	alias := link(root, filepath.Join(outside, "workspace"))
	t.Setenv("FRIGATE_DSH_ROOTS", alias)
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", "fixture")
	t.Setenv("FRIGATE_DSH_PROFILES", "other")
	t.Setenv("FRIGATE_CODEX_BIN", bin)
	if err := s.ConfigureSettings(); err == nil || !strings.Contains(err.Error(), "FRIGATE_DSH_PROFILES") {
		t.Fatalf("missing tool host profile accepted: %v", err)
	}
	t.Setenv("FRIGATE_DSH_PROFILES", "other,frigate")
	for _, unsafe := range []string{
		local,
		link(local, filepath.Join(outside, "into-workspace")),
		link(bin, filepath.Join(alias, "inside-workspace")),
		filepath.Join(alias, "not-installed", "codex"),
	} {
		t.Setenv("FRIGATE_CODEX_BIN", unsafe)
		if err := s.ConfigureSettings(); err == nil || !strings.Contains(err.Error(), "FRIGATE_DSH_ROOTS") {
			t.Fatalf("workspace path %s accepted: %v", unsafe, err)
		}
	}
	t.Setenv("FRIGATE_CODEX_BIN", link(bin, filepath.Join(outside, "safe-link")))
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(bin)
	if err != nil || s.Deployment.codexBin != real {
		t.Fatalf("launcher did not pin the resolved executable: %v", err)
	}
	if err := os.Rename(bin, bin+".old"); err != nil {
		t.Fatal(err)
	}
	link(local, bin)
	q := &Scheduler{Deployment: s.Deployment}
	if _, err := q.check(context.Background(), "runtime", ExecutionPlan{Selection: Selection{Runtime: PlanRuntime{Engine: "codex"}}}, nil); err == nil || err.Error() != "capability_unavailable" {
		t.Fatalf("binary moved into the workspace after startup: %v", err)
	}
}

func TestCodexSelectionAndPinning(t *testing.T) {
	const bin = "/opt/fixture/codex"
	t.Setenv("FRIGATE_CODEX_BIN", bin)
	t.Setenv("FRIGATE_CODEX_RELEASE", "initial")
	s, _ := v2Test(t)
	me := request(t, s, "GET", "/api/me", "", 200, "")
	if !strings.Contains(string(me), `"codex_enabled":true`) || strings.Contains(string(me), bin) {
		t.Fatalf("unexpected deployment metadata: %s", me)
	}
	catalog := request(t, s, "GET", "/api/agent-resources?kind=model", "", 200, "")
	if !strings.Contains(string(catalog), `"codex_supported":true`) || strings.Contains(string(catalog), "local.invalid") {
		t.Fatalf("invalid model compatibility: %s", catalog)
	}
	for _, replacement := range []string{`"engine":"unknown"`, `"engine":"codex","profile":"frigate"`} {
		request(t, s, "POST", "/api/agents", strings.Replace(codexAgent, `"engine":"codex"`, replacement, 1), 422, "")
	}

	agent := as[AgentView](t, request(t, s, "POST", "/api/agents", codexAgent, 201, ""))
	path := "/api/agents/" + agent.ID
	version := as[Version](t, request(t, s, "POST", path+"/publish", `{"expected_draft_revision":1}`, 201, ""))
	d := as[DebugSession](t, request(t, s, "POST", path+"/debug-sessions", `{"expected_draft_revision":1}`, 201, ""))
	if d.Plan == nil || d.Plan.Runtime.Engine != "codex" || d.Plan.Runtime.Profile != "" {
		t.Fatalf("unexpected Codex plan: %+v", d.Plan)
	}
	request(t, s, "PUT", path+"/draft", `{"expected_revision":1,"spec":{"identity":{"name":"DSH"},"execution":{"engine":"dsh"}}}`, 200, "")
	run := as[Run](t, request(t, s, "POST", "/api/debug-sessions/"+d.ID+"/messages", `{"content":"hello"}`, 201, ""))
	if run.Config.Execution.Engine != "codex" || run.Plan.Runtime.Engine != "codex" {
		t.Fatal("draft edits changed the debug session")
	}
	work := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, s, "POST", "/api/works", obj(t, map[string]string{"title": "bound", "assignee_type": "agent", "assignee_id": agent.ID}), 201, ""))
	if len(work.Targets) != 1 || work.Targets[0].Engine != "codex" || work.Targets[0].VersionID != version.ID {
		t.Fatalf("work did not pin the published engine: %+v", work.Targets)
	}

	var legacy Selection
	var dshCheck, codexCheck SettingCheck
	if err := s.Store.View(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		dshCheck = SettingCheck{Kind: "runtime", Status: "passed", ConfigRevision: checkVersion(st, "runtime", "", "")}
		codexCheck = SettingCheck{Kind: "runtime", Engine: "codex", Status: "passed", ConfigRevision: checkVersion(st, "runtime", "", "codex")}
		var err error
		legacy, err = selectionFor(st, Work{}, Spec{})
		if err != nil {
			return err
		}
		if strings.Contains(obj(t, legacy), `"engine"`) || legacy.Mapping != digest([]string{"local", "local", legacy.Environment.Directory, "", "https://local.invalid/v1", "key"}) {
			t.Fatalf("legacy DSH fingerprint changed: %+v", legacy)
		}
		if validatePin(st, *d.Plan, Spec{}) == nil || validatePin(st, legacy, d.Spec) == nil {
			t.Fatal("engine switch reused a pinned plan")
		}
		st.Principal = runPrincipal(run)
		run.Status = "failed"
		retry, err := retryRun(st, run)
		if err != nil || retry.Plan.Runtime.Engine != "codex" || retry.Plan.Session.Mode != "new" {
			t.Fatalf("Codex retry lost its plan: %+v %v", retry, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ binary, release string }{{bin, "updated"}, {bin + "-new", "initial"}} {
		t.Setenv("FRIGATE_CODEX_BIN", change.binary)
		t.Setenv("FRIGATE_CODEX_RELEASE", change.release)
		if err := s.ConfigureSettings(); err != nil {
			t.Fatal(err)
		}
		if err := s.Store.View(context.Background(), func(st *State) error {
			s.Deployment.Prepare(st)
			st.Principal = runPrincipal(run)
			if _, err := retryRun(st, run); err == nil || validatePin(st, *d.Plan, d.Spec) == nil {
				t.Fatal("deployment change reused a pinned Codex run")
			}
			if projectCheck(st, codexCheck).Status != "stale" || projectCheck(st, dshCheck).Status != "passed" {
				t.Fatal("changing Codex must invalidate only its own checks")
			}
			return validatePin(st, legacy, Spec{})
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexModelConstraints(t *testing.T) {
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	s, _ := v2Test(t)
	if err := s.Store.View(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		a := &st.Settings
		spec := Spec{Execution: Execution{Engine: "codex"}}
		cred, p := a.Credentials["key"], a.Providers["local"]
		for _, tc := range []struct{ source, endpoint string }{{"dsh", p.Endpoint}, {"environment", "https://api.deepseek.com"}, {"managed", "https://api.deepseek.com./v1"}} {
			cred.Source, cred.Endpoint = tc.source, tc.endpoint
			p.Endpoint = tc.endpoint
			a.Credentials["key"], a.Providers["local"] = cred, p
			if _, err := selectionFor(st, Work{}, spec); err == nil {
				t.Fatal("incompatible provider accepted")
			}
			if _, err := makeCheckPlan(st, "model", "chat", "codex"); err == nil {
				t.Fatal("incompatible model check allowed")
			}
		}
		cred.Source, cred.Endpoint = "managed", "https://local.invalid/v1"
		p.Endpoint = cred.Endpoint
		a.Credentials["key"], a.Providers["local"] = cred, p
		m := a.Models["chat"]
		m.OptionsSchema = map[string]OptionSchema{"reasoning_effort": {Type: "string", Enum: []string{"high", "unsupported"}}}
		a.Models["chat"] = m
		spec.Model.Options = map[string]any{"reasoning_effort": "unsupported"}
		if _, err := selectionFor(st, Work{}, spec); err == nil {
			t.Fatal("unsupported Codex reasoning effort accepted")
		}
		spec.Model.Options["reasoning_effort"] = "high"
		a.Environments["remote"] = EnvironmentSetting{Ref: "remote", Enabled: true, Kind: "remote", Workspace: "qa", Root: "/srv/qa", Cwd: a.Environments["dev"].Root, Access: "read"}
		sel, err := selectionFor(st, Work{Environment: "remote"}, spec)
		if err != nil {
			return err
		}
		sel.materialize(st)
		if sel.Environment.Workspace != "qa" || sel.Environment.Kind != "remote" || sel.Environment.Access != "read" || sel.Environment.Cwd == "" {
			t.Fatalf("lost remote binding: %+v", sel)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCodexV2Handshake(t *testing.T) {
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	for _, launcher := range []string{"current", "legacy"} {
		t.Run(launcher, func(t *testing.T) {
			s, q := v2Test(t)
			marker := filepath.Join(t.TempDir(), "plan-received")
			if launcher == "legacy" {
				q.V2.Args = []string{"-e", `
console.log(JSON.stringify({v:2,type:"ready",capabilities:["session"]}))
process.stdin.once("data",()=>require("node:fs").writeFileSync(process.argv[1],"unexpected plan"))`, marker}
			}
			a := as[AgentView](t, request(t, s, "POST", "/api/agents", codexAgent, 201, ""))
			d := as[DebugSession](t, request(t, s, "POST", "/api/agents/"+a.ID+"/debug-sessions", `{"expected_draft_revision":1}`, 201, ""))
			startTestScheduler(t, q)
			turn := func() Run {
				run := as[Run](t, request(t, s, "POST", "/api/debug-sessions/"+d.ID+"/messages", `{"content":"hello"}`, 201, ""))
				return pollRun(t, s, run.ID, func(r Run) bool { return !active(r) })
			}
			r := turn()
			if launcher == "legacy" {
				if r.Status != "failed" || r.Reason != "capability_unavailable" || r.Accepted != nil || r.Session != "" {
					t.Fatalf("legacy v2 launcher accepted Codex run: %+v", r)
				}
				if _, err := q.check(context.Background(), "runtime", ExecutionPlan{Selection: *d.Plan}, nil); err == nil || err.Error() != "capability_unavailable" {
					t.Fatalf("legacy launcher accepted Codex check: %v", err)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatal("submitted a plan before checking the capability")
				}
				return
			}
			next := turn()
			if r.Status != "completed" || r.Session == "" || next.Status != "completed" || next.Session != r.Session || next.Actual == nil || !next.Actual.Resumed {
				t.Fatalf("Codex session did not resume: %+v %+v", r, next)
			}
		})
	}
}

func TestCodexChecksByEngine(t *testing.T) {
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	s, q := v2Test(t)
	// A v2 fixture checks what crosses the process boundary. No Codex install
	// or external model is needed.
	q.V2.Args = []string{"-e", `
const emit = x=>console.log(JSON.stringify({v:2,...x}))
const configured = process.env.FRIGATE_CODEX_BIN === "/opt/fixture/codex"
emit({type:"ready", capabilities:configured ? ["codex"] : []})
require("node:readline").createInterface({input:process.stdin}).once("line", line=>{
  const {type,kind,request_id,plan}=JSON.parse(line)
  const {engine,profile,model}=plan.runtime
  if(kind==="runtime") return emit({type:"check_result",request_id,ok:true,result:{engine:"dsh"}})
  const ok=type==="check" && kind==="model" && (engine==="codex")===configured &&
    (configured ? !profile : profile==="frigate") && model.base_url==="https://local.invalid/v1" &&
    process.env.FRIGATE_MODEL_API_KEY==="unique-test-only-provider-key"
  emit({type:"check_result", request_id, ok, result:configured ?
    {codex_version:"0.124.1",capabilities:["codex","mcp","private"],engine} : {dsh_version:"0.2.2",engine}})
})`}
	env := map[string]string{}
	plan := ExecutionPlan{Selection: Selection{Runtime: PlanRuntime{Engine: "codex"}}}
	if _, err := q.check(context.Background(), "runtime", plan, env); err == nil || err.Error() != "protocol_mismatch" || len(env) != 0 {
		t.Fatalf("check accepted a different engine or modified the shared environment: %v", err)
	}
	admin := settingsClient{server: s}
	admin.session = admin.call(t, "POST", "auth/login", `{"password":"local-test-only"}`, 200).Result().Cookies()[0]
	const path = "settings/models/chat/check"
	admin.call(t, "POST", path, `{"engine":"other"}`, 422)
	for _, body := range []string{`{}`, `{"engine":"codex"}`} {
		admin.call(t, "POST", path, body, 202)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		page := as[struct {
			Items []ModelSetting `json:"items"`
		}](t, admin.call(t, "GET", "settings/models", "", 200).Body.Bytes())
		dsh, codex := page.Items[0].LastCheck, page.Items[0].CodexLastCheck
		if dsh == nil || codex == nil || dsh.CheckedAt == nil || codex.CheckedAt == nil {
			continue
		}
		if dsh.Status != "passed" || dsh.Versions["dsh"] != "0.2.2" || codex.Status != "passed" || codex.Engine != "codex" || codex.Versions["codex"] != "0.124.1" || !slices.Equal(codex.Capabilities, []string{"codex", "mcp"}) {
			t.Fatalf("wrong checks: DSH %+v Codex %+v", dsh, codex)
		}
		summary := admin.call(t, "GET", "settings/summary", "", 200).Body.String()
		if !strings.Contains(summary, `"codex_last_check":{"capabilities":["codex","mcp"]`) || strings.Contains(summary, os.Getenv("FRIGATE_CODEX_BIN")) {
			t.Fatalf("wrong public checks: %s", summary)
		}
		return
	}
	t.Fatal("checks did not finish")
}
