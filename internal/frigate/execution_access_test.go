package frigate

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func executionTestUser(st *State, name, role string) Principal {
	if st.Access.Accounts == nil {
		st.Access = AccessState{Mode: "managed", Generation: id(), Accounts: map[string]account{}}
	}
	u := newAccount("local", name, name, role)
	u.Hash = []byte("fixture")
	st.Access.Accounts[u.ID] = u
	return Principal{ID: u.ID, Scope: u.Role, AuthVersion: st.Access.version(u)}
}

func TestGrantRevocationAndReassignment(t *testing.T) {
	st := newState()
	work := followUpWork(t, st)
	alice := executionTestUser(st, "alice", "developer")
	bob := executionTestUser(st, "bob", "developer")
	st.Principal = alice
	path := []string{"works", work.ID, "rerun"}
	result, err := workAPI(st, "POST", path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	queued := result.(Run)
	if queued.AuthVersion != alice.AuthVersion || st.Bindings[queued.Binding].AuthVersion != alice.AuthVersion {
		t.Fatal("grant missing")
	}
	running := queued
	running.ID, running.Status, running.Instance = id(), "running", id()
	running.Interactions = []Interaction{{ID: "decision", Status: "pending", Kind: "approval"}}
	st.Answers[running.ID+":decision"] = Answer{Outcome: "allowed-once"}
	st.Runs[running.ID] = running
	uncertain := queued
	uncertain.ID, uncertain.Status, uncertain.Observation = id(), "running", "unknown"
	st.Runs[uncertain.ID] = uncertain
	foreign := queued
	foreign.ID, foreign.Actor, foreign.AuthVersion = id(), bob.ID, bob.AuthVersion
	st.Runs[foreign.ID] = foreign
	original := st.Works[work.ID]
	if rows := affectedRuns(st, alice.ID); len(rows) != 3 {
		t.Fatalf("incorrect impact list: %d", len(rows))
	}
	revokeRuns(st, alice.ID, bob.ID)
	if st.Runs[foreign.ID].CancelRequested != nil || st.Runs[queued.ID].Status != "cancelled" || st.Runs[queued.ID].Reason != authorizationRevoked {
		t.Fatal("incorrect revocation scope")
	}
	activeRun := st.Runs[running.ID]
	if activeRun.Status != "running" || activeRun.CancelRequested == nil || activeRun.Interactions[0].Status != "cancelled" || len(st.Answers) != 0 || st.Runs[uncertain.ID].Observation != "unknown" {
		t.Fatal("revocation lost evidence, approved an interaction or fabricated a terminal")
	}
	if _, err = applyAction(st, activeRun, json.RawMessage(`{"type":"comment","idempotency_key":"late","comment":{"content":"late"}}`)); err == nil {
		t.Fatal("late v1 action authorized")
	}
	if _, _, err = applyTool(st, activeRun, json.RawMessage(`{"type":"get_work"}`)); err == nil {
		t.Fatal("late v2 action authorized")
	}
	u := st.Access.Accounts[alice.ID]
	u.Generation = id()
	st.Access.Accounts[alice.ID] = u
	st.Principal.AuthVersion = st.Access.version(u)
	failed := queued
	failed.Status = "failed"
	if canRetryActor(st, failed) {
		t.Fatal("re-granting role revived old execution")
	}
	next := failed
	next.AuthVersion = st.Principal.AuthVersion
	if lane(next) == lane(failed) || sessionKey(next) == sessionKey(failed) {
		t.Fatal("session keys ignore grant version")
	}
	st.Principal = bob
	if _, err = retryRun(st, failed); err == nil {
		t.Fatal("cross-user retry succeeded")
	}
	child := Work{ID: id(), Parent: work.ID, Status: "done"}
	st.Works[child.ID] = child
	wakeParent(st, child)
	if len(st.Runs) != 4 {
		t.Fatal("parent resumed under stale grant")
	}
	previewPath := append(path, "preview-trigger")
	preview, err := workAPI(st, "POST", previewPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := preview.(map[string]any)["preview_revision"]
	if len(st.Runs) != 4 || key == "" {
		t.Fatal("preview mutated work or omitted revision")
	}
	if _, err = workAPI(st, "POST", path, nil, json.RawMessage(`{"preview_revision":"stale"}`)); err == nil {
		t.Fatal("stale preview accepted")
	}
	result, err = workAPI(st, "POST", path, nil, []byte(obj(t, map[string]any{"preview_revision": key})))
	if err != nil {
		t.Fatal(err)
	}
	fresh := result.(Run)
	if fresh.Actor != bob.ID || fresh.AuthVersion != bob.AuthVersion || !fresh.Fresh || fresh.VersionID != queued.VersionID || fresh.Binding == queued.Binding || st.Bindings[queued.Binding].Actor != alice.ID || st.Bindings[fresh.Binding].Actor != bob.ID {
		t.Fatal("redispatch overwrote original binding or inherited authority")
	}
	if w := st.Works[work.ID]; w.ID != original.ID || w.Status != original.Status || w.Binding != fresh.Binding {
		t.Fatal("unexpected Work changes")
	}
}

func TestAccessMigrationDistinguishesAutomatedAndManualRuns(t *testing.T) {
	st := newState()
	work := followUpWork(t, st)
	team := Team{ID: id(), Name: "team", Leader: work.AssigneeID, Members: []Member{{AgentID: work.AssigneeID}}}
	st.Teams[team.ID] = team
	st.HookQueue = []WebhookInput{{ReceiptID: id(), TeamID: team.ID, webhookTemplate: webhookTemplate{Title: "notification", Priority: "none"}}}
	if !dispatchWebhooks(st) || len(st.Runs) != 1 {
		t.Fatal("webhook not accepted")
	}
	var first Run
	for _, r := range st.Runs {
		first = r
	}
	first.Status = "running"
	st.Runs[first.ID] = first
	root := st.Works[first.WorkID]
	if _, err := writeComment(st, root, CommentWrite{Content: "manual request"}, nil, false); err != nil {
		t.Fatal(err)
	}
	// In the legacy system all three requests share the resource scope.
	scheduled := dueFollowUp(t, st, planFollowUp(t, st, work, true))
	rows := affectedRuns(st, "")
	if len(rows) != 1 || rows[0].Trigger != "comment" {
		t.Fatal("manual request mistaken for automation")
	}
	revokeRuns(st, "", "migration")
	st.Access = AccessState{Mode: "open", Generation: id()}
	for _, r := range []Run{first, scheduled} {
		saved := st.Runs[r.ID]
		if saved.CancelRequested != nil || !canExecute(st, nil, runPrincipal(saved)) || st.Bindings[r.Binding].AuthVersion != automationVersion {
			t.Fatal("lost automatic request")
		}
	}
	if st.Runs[rows[0].ID].Status != "cancelled" || canExecute(st, nil, runPrincipal(rows[0])) {
		t.Fatal("manual request survived migration")
	}
	if _, _, err := followUpTarget(st, root); err != nil {
		t.Fatal(err)
	}
	binding := st.Bindings[root.Binding]
	binding.AuthVersion = ""
	st.Bindings[binding.ID] = binding
	if _, _, err := followUpTarget(st, root); err == nil {
		t.Fatal("unknown legacy origin auto-resumed")
	}
	if count := len(affectedRuns(st, "")); count != 0 {
		t.Fatal("next switch would interrupt automation")
	}
}

func TestExecutionGrantBeforeClaim(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if err := store.Update(ctx, func(st *State) error {
		actor := executionTestUser(st, "lost", "developer")
		for _, protocol := range []int{1, 2} {
			r := Run{ID: id(), Purpose: "work", Protocol: protocol, Status: "queued", Actor: actor.ID, AuthScope: actor.Scope, AuthVersion: actor.AuthVersion}
			st.Runs[r.ID] = r
		}
		st.Access.Generation = id()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	scheduler := Scheduler{Store: store, Capacity: 1}
	if err := scheduler.step(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.View(ctx, func(st *State) error {
		for _, r := range st.Runs {
			if r.Status != "cancelled" || r.Dispatched != nil || r.Reason != authorizationRevoked {
				t.Fatal("stale execution claimed")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestV1ScopeChecksPersonalAndAutomaticGrants(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	admin := executionTestUser(st, "admin", "admin")
	developer := executionTestUser(st, "tester", "developer")
	st.Settings.Environments = map[string]EnvironmentSetting{"ops": {Scope: "admin"}}
	st.Resources = []Resource{{Kind: "skill", Ref: "private", Scope: "admin", Version: "1"}}
	spec := Spec{Skills: []ResourceBinding{{Ref: "private"}}}
	st.Principal = admin
	if err := stampRun(st, &Run{Config: spec, Purpose: "debug"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Principal{developer, principalFor("shared", "user")} {
		st.Principal = p
		if err := stampRun(st, &Run{Config: spec, Purpose: "debug"}, nil); err == nil {
			t.Fatal("admin skill leaked into v1 debug")
		}
		env := "ops"
		if _, err := workWrite(st, w.ID, WorkWrite{Environment: &env, Revision: w.Revision}, nil, false); err == nil {
			t.Fatal("admin environment leaked into v1 assignment")
		}
	}
}

func debugApprovalFixture(t *testing.T, role string) (*Server, *Scheduler, Principal, string) {
	t.Helper()
	server, scheduler := v2Test(t)
	// Existing accounts, not a deployment password, are sufficient to resolve
	// unknown executions when the new mode is enabled.
	server.Deployment.adminPassword = ""
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	var actor Principal
	var rid string
	err := server.Store.Update(ctx, func(st *State) error {
		executionTestUser(st, "admin", "admin")
		actor = executionTestUser(st, "tester", role)
		st.Principal = actor
		scheduler.Deployment.Prepare(st)
		w := followUpWork(t, st)
		st.Principal = actor
		result, err := agentAPI(st, "POST", []string{"agents", w.AssigneeID, "debug-sessions"}, nil, json.RawMessage(`{"expected_draft_revision":1}`))
		if err != nil {
			return err
		}
		result, err = debugAPI(st, "POST", []string{"debug-sessions", result.(DebugSession).ID, "messages"}, nil, json.RawMessage(`{"content":"approve"}`))
		if err != nil {
			return err
		}
		rid = result.(Run).ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = scheduler.step(ctx); err != nil {
		t.Fatal(err)
	}
	return server, scheduler, actor, rid
}

func TestDeveloperDebugDoesNotWaitForPrivateApproval(t *testing.T) {
	server, scheduler, _, rid := debugApprovalFixture(t, "developer")
	r := pollRun(t, server, rid, func(r Run) bool { return !active(r) })
	scheduler.workers.Wait()
	if r.Result != "rejected" || len(r.Interactions) != 1 || r.Interactions[0].DecidedBy != "system" {
		t.Fatal("developer debug should reject tool approval without opening private session")
	}
	question := Interaction{Kind: "question", Payload: json.RawMessage(`{"questions":[{"id":"a"}]}`)}
	if needsApproval(question) || !needsApproval(Interaction{Kind: "question", Payload: json.RawMessage(`{"questions":[{"id":"a","intent":{"kind":"approval"}}]}`)}) {
		t.Fatal("permission question misclassified")
	}
}

func TestV2RevocationDuringApproval(t *testing.T) {
	server, scheduler, actor, rid := debugApprovalFixture(t, "admin")
	ctx := context.Background()
	pollRun(t, server, rid, func(r Run) bool { return len(r.Interactions) == 1 })
	err := server.Store.Update(ctx, func(st *State) error {
		revokeRuns(st, actor.ID, "admin")
		st.Access.Generation = id()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = scheduler.step(ctx); err != nil {
		t.Fatal(err)
	}
	scheduler.workers.Wait()
	r := pollRun(t, server, rid, func(r Run) bool { return !active(r) || r.Observation == "unknown" })
	if r.Reason != authorizationRevoked || r.Interactions[0].Status != "cancelled" || r.Status == "completed" {
		t.Fatal("pending approval survived revocation")
	}
}

func TestExecutionAccessAutomationsAcrossModes(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			server, scheduler := v2Test(t)
			if protocol == "v1" {
				node, err := exec.LookPath("node")
				if err != nil {
					t.Skip("node required")
				}
				launcher, err := filepath.Abs("../../scripts/test-executor.mjs")
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("FRIGATE_DSH_LAUNCHER", node)
				server.Deployment.Protocol = 1
				scheduler.Executor = CommandExecutor{Command: node, Args: []string{launcher}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := server.Store.Update(ctx, func(st *State) error {
				admin := executionTestUser(st, "admin", "admin")
				scheduler.Deployment.Prepare(st)
				w := followUpWork(t, st)
				plan := planFollowUp(t, st, w, true)
				st.Principal = admin
				dueFollowUp(t, st, plan)
				team := Team{ID: id(), Name: "automation", Leader: w.AssigneeID, Members: []Member{{AgentID: w.AssigneeID}}}
				st.Teams[team.ID] = team
				st.HookQueue = []WebhookInput{{ReceiptID: id(), TeamID: team.ID, webhookTemplate: webhookTemplate{Title: "notification", Priority: "none"}}}
				revokeRuns(st, "", admin.ID)
				st.Access.Generation = id()
				st.Access.Mode = "open"
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := scheduler.step(ctx); err != nil {
					t.Fatal(err)
				}
				scheduler.workers.Wait()
			}
			if err := server.Store.View(ctx, func(st *State) error {
				if len(st.Runs) != 2 {
					t.Fatalf("expected two automated requests, got %d", len(st.Runs))
				}
				for _, r := range st.Runs {
					if r.Actor != "shared" || r.AuthScope != "user" || r.AuthVersion != automationVersion || r.Status != "completed" {
						t.Fatalf("wrong automation scope or blocked dispatch %s %s %s %s: %s", r.Actor, r.AuthScope, r.AuthVersion, r.Status, r.Error)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
