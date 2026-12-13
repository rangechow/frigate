package frigate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const personalModelJSON = `{"name":"Private model","ref":"personal","auth_mode":"chatgpt","model_id":"test-model"}`

func personalModelFixture(t *testing.T) (*Server, *Scheduler, *State, Principal, Principal) {
	t.Helper()
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	s, q := v2Test(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FRIGATE_DSH_HOME", filepath.Join(root, "private"))
	var st *State
	if err := s.Store.View(context.Background(), func(state *State) error { st = state; return nil }); err != nil {
		t.Fatal(err)
	}
	alice, bob := executionTestUser(st, "alice", "admin"), executionTestUser(st, "bob", "admin")
	alice.CanManage, bob.CanManage = true, true
	st.Principal = alice
	s.Deployment.Prepare(st)
	st.Settings.Runtime.DefaultModel = ""
	result, err := s.settingsAPI(st, "POST", []string{"settings", "models"}, nil, []byte(personalModelJSON))
	if err != nil || st.Settings.Models["personal"].OwnerID != alice.ID || strings.Contains(obj(t, result), "owner_id") {
		t.Fatalf("wrong personal model owner or response: %v %+v", err, result)
	}
	return s, q, st, alice, bob
}

func personalSpec() Spec {
	return Spec{Identity: Identity{Name: "Codex"}, Model: ResourceBinding{Ref: "personal"}, Execution: Execution{Engine: "codex"}}
}

func TestPersonalModelOnlyOwner(t *testing.T) {
	s, _, st, alice, bob := personalModelFixture(t)
	d := s.Deployment
	agent, err := createAgent(st, personalSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publish(st, agent.ID, 1); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"expected_revision":1,"name":"New","ref":"personal","auth_mode":"api_key","model_id":"m","provider_ref":"local"}`,
		`{"expected_revision":1,"name":"New","ref":"personal","auth_mode":"chatgpt","model_id":"m","provider_ref":"local"}`,
		`{"expected_revision":1,"name":"New","ref":"personal","auth_mode":"chatgpt","model_id":"m","owner_id":"wrong"}`,
	} {
		if _, err := d.writeSetting(st, "models", "PUT", "personal", []byte(raw)); err == nil {
			t.Fatalf("accepted invalid model update %s", raw)
		}
	}
	if err := d.updateRuntime(st, []byte(`{"expected_revision":1,"profile_ref":"frigate","concurrency":1,"timeout_seconds":60,"default_model_ref":"personal"}`)); err == nil {
		t.Fatal("accepted personal system default")
	}
	if _, err := makeCheckPlan(st, "model", "personal", "dsh"); err == nil {
		t.Fatal("DSH accepted a ChatGPT model")
	}
	st.Settings.Runtime.DefaultModel = "personal"
	if _, err := modelFor(st, ResourceBinding{}, "codex"); err == nil {
		t.Fatal("personal model selected implicitly")
	}
	st.Settings.Runtime.DefaultModel = ""
	ownerRows := obj(t, s.resourcePage(st, nil))
	if !strings.Contains(ownerRows, `"auth_mode":"chatgpt"`) || strings.Contains(ownerRows, "owner_id") {
		t.Fatal(ownerRows)
	}
	pending, err := queueCheck(st, "model", "personal", []byte(`{"engine":"codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	checkID := pending.(checkReceipt).ID
	for _, test := range []struct {
		mode string
		p    Principal
	}{
		{"managed", bob}, {"managed", executionTestUser(st, "dev", "developer")}, {"managed", principalFor("shared", "user")},
		{"open", alice}, {"", alice}, {"setup", alice},
	} {
		st.Access.Mode, st.Principal = test.mode, test.p
		update := []byte(`{"expected_revision":1,"name":"New","ref":"personal","auth_mode":"chatgpt","model_id":"m"}`)
		if _, err := d.writeSetting(st, "models", "PUT", "personal", update); err == nil {
			t.Fatal("foreign model edited")
		}
		if _, err := createAgent(st, personalSpec()); err == nil {
			t.Fatal("foreign model selected")
		}
		if _, err := publish(st, agent.ID, 1); err == nil {
			t.Fatal("foreign model published")
		}
		if _, err := agentAPI(st, "POST", []string{"agents", agent.ID, "debug-sessions"}, nil, []byte(`{"expected_draft_revision":1}`)); err == nil {
			t.Fatal("foreign model used in debug")
		}
		if _, err := makeCheckPlan(st, "model", "personal", "codex"); err == nil {
			t.Fatal("foreign model checked")
		}
		if _, err := s.settingsAPI(st, "GET", []string{"settings", "checks", checkID}, nil, nil); err == nil {
			t.Fatal("private check disclosed")
		}
		if test.p.ID != bob.ID {
			if _, err := d.writeSetting(st, "models", "POST", "", []byte(strings.Replace(personalModelJSON, "personal", "extra", 1))); err == nil {
				t.Fatal("unauthorized creation")
			}
		}
		rows, _ := s.settingsAPI(st, "GET", []string{"settings", "models"}, nil, nil)
		audit, _ := s.settingsAPI(st, "GET", []string{"settings", "audit"}, nil, nil)
		for _, data := range []any{rows, audit, s.resourcePage(st, nil), settingsSummary(st)} {
			if strings.Contains(obj(t, data), `"personal"`) {
				t.Fatal("private model leaked in catalog")
			}
		}
	}
	st.Access.Mode, st.Principal = "managed", alice
	sel, err := selectionFor(st, Work{}, personalSpec())
	if err != nil {
		t.Fatal(err)
	}
	u := st.Access.Accounts[alice.ID]
	u.Generation = id()
	st.Access.Accounts[alice.ID] = u
	if _, err := selectionFor(st, Work{}, personalSpec()); err == nil {
		t.Fatal("stale account grant authorized")
	}
	st.Principal.AuthVersion = st.Access.version(u)
	if validatePin(st, sel, personalSpec()) == nil || projectCheck(st, st.Settings.Checks[checkID]).Status != "stale" {
		t.Fatal("a replaced login inherited the old account state")
	}
}

func TestPersonalModelTeamAuthorization(t *testing.T) {
	_, q, st, alice, bob := personalModelFixture(t)
	publishAgent := func(spec Spec) string {
		a, err := createAgent(st, spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = publish(st, a.ID, 1); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	member := publishAgent(personalSpec())
	leader := publishAgent(Spec{Identity: Identity{Name: "API leader"}, Model: ResourceBinding{Ref: "chat"}})
	team := Team{ID: id(), Name: "mixed", Leader: leader, Members: []Member{{AgentID: leader}, {AgentID: member}}}
	st.Teams[team.ID] = team
	title, typ := "mixed work", "team"
	wr := WorkWrite{Title: &title, AssigneeType: &typ, AssigneeID: &team.ID}
	for _, p := range []Principal{bob, principalFor("shared", "user")} {
		st.Principal = p
		if _, err := workWrite(st, "", wr, nil, false); err == nil || len(st.Runs) != 0 {
			t.Fatal("foreign team assignment accepted")
		}
	}
	st.Principal = alice
	data, err := workWrite(st, "", wr, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	w := data.(map[string]any)["entity"].(Work)
	r := st.Runs[data.(map[string]any)["trigger_result"].([]Target)[0].RunID]
	r.Status = "running"
	st.Runs[r.ID] = r
	// A delegation from the owner's own API-key leader is valid.
	report, err := writeComment(st, w, CommentWrite{Content: "delegate", Mentions: []Mention{{Type: "agent", ID: member}}}, &r, false)
	if err != nil {
		t.Fatal(err)
	}
	privateRun := st.Runs[report.(map[string]any)["trigger_result"].([]Target)[0].RunID]
	if privateRun.Plan == nil || privateRun.Plan.Runtime.Model.AuthMode != "chatgpt" || privateRun.Actor != alice.ID {
		t.Fatal("owner could not delegate")
	}
	second, err := writeComment(st, w, CommentWrite{Content: "follow up", Mentions: []Mention{{Type: "agent", ID: member}}}, &r, false)
	if err != nil || second.(map[string]any)["trigger_result"].([]Target)[0].Outcome != "coalesced" || len(st.Runs[privateRun.ID].Covered) != 2 {
		t.Fatal("owner could not coalesce a second delegation")
	}
	child := Work{ID: id(), Parent: w.ID, Status: "done"}
	st.Works[child.ID] = child
	for _, p := range []Principal{bob, principalFor("shared", "user")} {
		st.Principal = p
		original := len(st.Runs)
		for _, actor := range []*Run{nil, &r} {
			for _, target := range []string{leader, member} {
				result, err := writeComment(st, w, CommentWrite{Content: "foreign trigger", Mentions: []Mention{{Type: "agent", ID: target}}}, actor, false)
				if err != nil || result.(map[string]any)["trigger_result"].([]Target)[0].RunID != "" {
					t.Fatal("foreign trigger accepted")
				}
			}
		}
		if _, err := workAPI(st, "POST", []string{"works", w.ID, "rerun"}, nil, nil); err == nil {
			t.Fatal("foreign manual redispatch accepted")
		}
		privateRun.Status = "failed"
		if _, err := retryRun(st, privateRun); err == nil {
			t.Fatal("foreign retry accepted")
		}
		if _, err := interactionAPI(st, r, "GET", []string{"runs", r.ID, "interactions"}, nil); err == nil {
			t.Fatal("foreign interaction allowed")
		}
		wakeParent(st, child)
		if len(st.Runs) != original || st.Principal.ID != p.ID || len(st.Runs[privateRun.ID].Covered) != 2 {
			t.Fatal("foreign child closure or comment borrowed the parent grant")
		}
	}
	st.Principal = alice
	before := len(st.Runs)
	wakeParent(st, child)
	if len(st.Runs) != before+1 {
		t.Fatal("owner unable to resume parent")
	}
	u := st.Access.Accounts[alice.ID]
	u.Generation = id()
	st.Access.Accounts[alice.ID] = u
	if q.authorize(st, privateRun) == nil || q.authorize(st, r) == nil {
		t.Fatal("revoked generation still authorized at dispatch")
	}
	st.Principal = alice
	st.Principal.AuthVersion = st.Access.version(u)
	if canUseBinding(st, st.Bindings[w.Binding]) {
		t.Fatal("replacement account reused a mixed team's frozen grant")
	}
}

type revokedModelCheckStore struct{ Store }

func (s revokedModelCheckStore) View(ctx context.Context, read func(*State) error) error {
	// Simulate a revocation after a check was claimed, before its final
	// authorization. The earlier transaction saw an active administrator.
	return s.Store.View(ctx, func(st *State) error {
		st.Access.Mode = "open"
		return read(st)
	})
}

func TestPersonalModelCheckReauthorizes(t *testing.T) {
	s, _, st, alice, _ := personalModelFixture(t)
	receipt, err := queueCheck(st, "model", "personal", []byte(`{"engine":"codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Update(context.Background(), func(current *State) error { *current = *st; return nil }); err != nil {
		t.Fatal(err)
	}
	s.Store = revokedModelCheckStore{s.Store}
	s.RuntimeCheck = func(context.Context, string, ExecutionPlan, map[string]string) (map[string]any, error) {
		t.Fatal("launched a check after losing personal authorization")
		return nil, nil
	}
	s.runCheck(receipt.(checkReceipt).ID, alice)
}

func TestPersonalModelRuntimeIsolation(t *testing.T) {
	s, q, st, alice, _ := personalModelFixture(t)
	// A user-defined provider of the same name must never receive the login.
	st.Settings.Providers["openai"] = st.Settings.Providers["local"]
	check, err := makeCheckPlan(st, "model", "personal", "codex")
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.Deployment.modelEnv(st.Settings, check.Runtime.Model, alice)
	key := codexAccountKey(alice.ID, alice.AuthVersion)
	if err != nil || len(env) != 2 || env["FRIGATE_CODEX_ACCOUNT"] != key || env["FRIGATE_EXPECT_CREDENTIAL_SOURCE"] != "chatgpt" || check.Runtime.Model.BaseURL != "" {
		t.Fatal("incorrect ChatGPT model environment")
	}
	q.V2.Args = []string{"-e", `console.log(JSON.stringify({v:2,type:"ready",capabilities:["codex"]}))`}
	var failure *problem
	if _, err := q.check(context.Background(), "model", check, env); !errors.As(err, &failure) || failure.Code != "chatgpt_login_required" {
		t.Fatalf("unconfigured login reported as %v", err)
	}
	if _, err := s.Deployment.accountHome(key, true); err != nil {
		t.Fatal(err)
	}
	if _, err := q.check(context.Background(), "model", check, env); err == nil || err.Error() != "capability_unavailable" {
		t.Fatalf("old runtime accepted account mode: %v", err)
	}
	q.V2.Args = []string{"-e", `
const emit = x=>console.log(JSON.stringify({v:2,...x}))
emit({type:"ready",capabilities:["codex","codex_chatgpt"]})
require("node:readline").createInterface({input:process.stdin}).once("line",line=>{
 const {type,kind,request_id,run_id,execution_instance,plan}=JSON.parse(line)
 const account=process.env.FRIGATE_CODEX_ACCOUNT
 if (!process.env.FRIGATE_CODEX_BIN || process.env.FRIGATE_MODEL_API_KEY || process.env.DEEPSEEK_API_KEY) throw Error()
 if (kind==="cleanup" && !account) return emit({type:"check_result",request_id,ok:true,result:{clean:true}})
 const m=plan.runtime.model
 if (!/^[0-9a-f]{64}$/.test(account)||line.includes(account)||m.base_url||m.provider!=="openai"||m.auth_mode!=="chatgpt"||process.env.FRIGATE_EXPECT_CREDENTIAL_SOURCE!=="chatgpt") throw Error()
 if(type==="check") return emit({type:"check_result",request_id,ok:true,result:{engine:"codex",capabilities:["codex_chatgpt"]}})
 const frame=(seq,type,data={})=>emit({run_id,execution_instance,seq,type,...data})
 frame(1,"session",{session_id:"test-session",model:m.id,environment_ref:plan.environment.ref,directory:plan.environment.directory})
 frame(2,"accepted",{message_id:"msg"})
 frame(3,"started")
 frame(4,"completed",{text:account})
})`}
	cleanup := ExecutionPlan{Purpose: "debug"}
	cleanup.Runtime.cleanupChatGPT = true
	if _, err := q.check(context.Background(), "cleanup", cleanup, nil); err != nil {
		t.Fatalf("cleanup did not receive Codex executable: %v", err)
	}
	receipt, err := queueCheck(st, "model", "personal", []byte(`{"engine":"codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	a, err := createAgent(st, personalSpec())
	if err != nil {
		t.Fatal(err)
	}
	d, e := agentAPI(st, "POST", []string{"agents", a.ID, "debug-sessions"}, nil, []byte(`{"expected_draft_revision":1}`))
	if e != nil {
		t.Fatal(e)
	}
	data, e := debugAPI(st, "POST", []string{"debug-sessions", d.(DebugSession).ID, "messages"}, nil, []byte(`{"content":"hello"}`))
	if e != nil {
		t.Fatal(e)
	}
	rid := data.(Run).ID
	ctx := context.Background()
	if err := s.Store.Update(ctx, func(current *State) error { *current = *st; return nil }); err != nil {
		t.Fatal(err)
	}
	checkID := receipt.(checkReceipt).ID
	s.runCheck(checkID, alice)
	startTestScheduler(t, q)
	result := pollRun(t, s, rid, func(r Run) bool { return !active(r) })
	if result.Status != "completed" || result.Result != "[redacted]" {
		t.Fatalf("account isolation failed: %s %s", result.Status, result.Reason)
	}
	if err := s.Store.View(ctx, func(st *State) error {
		b, _ := json.Marshal(st)
		if strings.Contains(string(b), key) || st.Settings.Checks[checkID].Status != "passed" {
			t.Fatal("account data persisted or check failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestChatGPTCheckInvalidation(t *testing.T) {
	s, q, st, alice, bob := personalModelFixture(t)
	ctx := context.Background()
	st.Settings.Models["other"] = ModelSetting{Ref: "other", OwnerID: bob.ID, AuthMode: "chatgpt"}
	for _, status := range []string{"passed", "pending", "running", "failed"} {
		st.Settings.Checks[status] = SettingCheck{ID: status, Kind: "model", Ref: "personal", Engine: "codex", PrincipalID: alice.ID, Status: status}
	}
	st.Settings.Checks["other"] = SettingCheck{ID: "other", Kind: "model", Ref: "other", PrincipalID: bob.ID, Status: "passed"}
	st.Settings.Checks["api"] = SettingCheck{ID: "api", Kind: "model", Ref: "chat", PrincipalID: alice.ID, Status: "passed"}
	st.Settings.Checks["runtime"] = SettingCheck{ID: "runtime", Kind: "runtime", PrincipalID: alice.ID, Status: "passed"}
	st.Settings.Checks["environment"] = SettingCheck{ID: "environment", Kind: "environment", Ref: "personal", PrincipalID: alice.ID, Status: "passed"}
	st.Pins["team"] = map[string]Selection{"personal": {Runtime: PlanRuntime{Model: RuntimeModel{Ref: "personal", AuthMode: "chatgpt"}}}}
	st.Bindings["binding"] = Binding{ID: "binding", Source: "team"}
	for _, status := range []string{"queued", "dispatched", "running"} {
		st.Runs["mixed"] = Run{ID: "mixed", Actor: alice.ID, Status: status, Binding: "binding"}
		if err := s.Store.Update(ctx, func(current *State) error { *current = *st; return nil }); err != nil {
			t.Fatal(err)
		}
		var failure *problem
		if err := s.invalidateChatGPTChecks(ctx, alice.ID); !errors.As(err, &failure) || failure.Code != "account_busy" {
			t.Fatalf("allowed account switch during %s: %v", status, err)
		}
	}
	if err := s.Store.Update(ctx, func(st *State) error {
		if st.Settings.Checks["passed"].Status != "passed" {
			t.Fatal("rejected switch invalidated prior check")
		}
		delete(st.Runs, "mixed")
		st.Runs["other"] = Run{Actor: bob.ID, Status: "queued", Config: Spec{Model: ResourceBinding{Ref: "other"}}}
		st.Runs["api"] = Run{Actor: alice.ID, Status: "running", Config: Spec{Model: ResourceBinding{Ref: "chat"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.invalidateChatGPTChecks(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	s.RuntimeCheck = func(context.Context, string, ExecutionPlan, map[string]string) (map[string]any, error) {
		t.Fatal("invalidated pending check reached launcher")
		return nil, nil
	}
	s.runCheck("pending", alice)
	if err := s.Store.View(ctx, func(st *State) error {
		for id, c := range st.Settings.Checks {
			want := "passed"
			if among(id, "passed", "pending", "running", "failed") {
				want = "stale"
			}
			if c.Status != want {
				t.Errorf("check %s: got %s want %s", id, c.Status, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plan, err := makeCheckPlan(st, "model", "personal", "codex")
	if err != nil {
		t.Fatal(err)
	}
	plan.Runtime.checkID = "running"
	env, err := s.Deployment.modelEnv(st.Settings, plan.Runtime.Model, alice)
	if err != nil {
		t.Fatal(err)
	}
	key := env["FRIGATE_CODEX_ACCOUNT"]
	if _, err := s.Deployment.accountHome(key, true); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "launched")
	q.V2.Args = []string{"-e", `require("node:fs").writeFileSync(process.argv[1],"unexpected")`, marker}
	if _, err := q.check(ctx, "model", plan, env); err == nil {
		t.Fatal("claimed a stale model check")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("launched stale model probe")
	}
	if s.Deployment.codexAccounts.user(key).inUse != 0 {
		t.Fatal("account claim was not released")
	}
	q.Deployment = nil
	if _, err := q.check(ctx, "model", plan, env); err == nil {
		t.Fatal("launched with no deployment")
	}
}

func TestChatGPTCleanupHandshake(t *testing.T) {
	for _, tt := range []struct {
		name, engine, auth string
		legacy, success    bool
	}{
		{"personal", "codex", "chatgpt", false, true},
		{"personal-legacy", "codex", "chatgpt", true, false},
		{"api-legacy", "codex", "", true, true},
		{"dsh-legacy", "dsh", "", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, q, st, _, _ := personalModelFixture(t)
			sel := Selection{Runtime: PlanRuntime{Engine: tt.engine, Model: RuntimeModel{AuthMode: tt.auth}}}
			d := DebugSession{ID: id(), Plan: &sel}
			st.Debug[d.ID] = d
			stamp := now()
			r := Run{ID: id(), Purpose: "debug", Protocol: 2, DebugID: d.ID, Launcher: st.Routing.Ref[2], Status: "completed", Dispatched: &stamp, Plan: &ExecutionPlan{Selection: sel}}
			st.Runs[r.ID] = r
			if _, err := debugAPI(st, "DELETE", []string{"debug-sessions", d.ID}, nil, nil); err != nil {
				t.Fatal(err)
			}
			key := digest([]string{d.ID, r.Launcher})
			job, ok := st.Cleanup[key]
			if !ok || job.ChatGPT != (tt.auth == "chatgpt") {
				t.Fatalf("wrong cleanup type: %+v", job)
			}
			job.Attempts = 3
			ctx := context.Background()
			if err := s.Store.Update(ctx, func(current *State) error { *current = *st; return nil }); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(t.TempDir(), "received")
			caps := []string{"codex"}
			if !tt.legacy {
				caps = append(caps, "codex_chatgpt")
			}
			q.V2.Args = []string{"-e", `
console.log(JSON.stringify({v:2,type:"ready",capabilities:JSON.parse(process.argv[2])}))
process.stdin.once("data",data=>{
 const {kind,plan,request_id}=JSON.parse(String(data))
 const env=process.env
 require("node:fs").writeFileSync(process.argv[1],JSON.stringify(!!env.FRIGATE_CODEX_BIN))
 const ok=kind==="cleanup" && !env.FRIGATE_CODEX_ACCOUNT && !env.FRIGATE_MODEL_API_KEY && !plan.runtime.engine
 console.log(JSON.stringify({v:2,type:"check_result",request_id,ok,result:{clean:true}}))
})`, marker, obj(t, caps)}
			q.workers.Add(1)
			q.cleanSession(ctx, key, job)
			if err := s.Store.View(ctx, func(st *State) error {
				job, exists := st.Cleanup[key]
				if exists == tt.success || exists && job.Status != "failed" {
					t.Fatalf("unexpected cleanup state: %+v", job)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(marker)
			if tt.success && (err != nil || string(data) != obj(t, job.ChatGPT)) || !tt.success && !os.IsNotExist(err) {
				t.Fatalf("unexpected cleanup submission, Codex environment=%q error=%v", data, err)
			}
		})
	}
}
