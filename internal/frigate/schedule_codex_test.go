package frigate

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The DSH leader has no subscription credential of its own. Its delegated
// grant must still cover the frozen Codex member of this Team.
func codexAutomationFixture(t *testing.T) (*Server, *State, Principal, Principal, Team) {
	t.Helper()
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	s, _ := v2Test(t)
	var st *State
	if err := s.Store.View(context.Background(), func(state *State) error { st = state; return nil }); err != nil {
		t.Fatal(err)
	}
	s.Deployment.Prepare(st)
	alice, bob := executionTestUser(st, "alice", "admin"), executionTestUser(st, "bob", "admin")
	alice.CanManage, bob.CanManage = true, true
	st.Principal = alice
	st.Settings.Codex = CodexSettings{AuthMode: "chatgpt", Revision: 1, OwnerID: alice.ID, OwnerVersion: alice.AuthVersion}
	team := Team{ID: id(), Name: "Mixed"}
	for _, engine := range []string{"dsh", "codex"} {
		a, err := createAgent(st, Spec{Identity: Identity{Name: engine}, Model: ResourceBinding{Ref: "chat"}, Execution: Execution{Engine: engine}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := publish(st, a.ID, 1); err != nil {
			t.Fatal(err)
		}
		team.Members = append(team.Members, Member{AgentID: a.ID})
	}
	team.Leader = team.Members[0].AgentID
	st.Teams[team.ID], st.Webhooks[team.ID] = team, newWebhook(team)
	return s, st, alice, bob, team
}

func TestCodexScheduleDelegation(t *testing.T) {
	s, st, alice, bob, team := codexAutomationFixture(t)
	f := scheduleFixture{team: team, slot: time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)}
	at := f.slot.Add(-time.Minute)
	s.scheduleNow = func() time.Time { return at }
	q := f.draft(false)
	q.Operation = "create"
	p, err := previewSchedule(st, q, WorkSchedule{}, at)
	if err != nil || !p.CodexSubscription || st.Principal != alice {
		t.Fatalf("missing subscription preview or caller changed: %v", err)
	}
	q.Preview = p.Revision
	result, err := s.scheduleAPI(st, "POST", []string{"work-schedules"}, nil, []byte(obj(t, q)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(obj(t, result), alice.AuthVersion) || strings.Contains(obj(t, st.ScheduleRecords), alice.AuthVersion) {
		t.Fatal("saved grant exposed")
	}
	item := st.Schedules[result.(map[string]any)["schedule"].(WorkSchedule).ID]
	st.Principal = bob
	for _, op := range []string{"create", "update", "resume", "run-now"} {
		draft, existing := q, item
		draft.Operation = op
		if op == "create" {
			existing = WorkSchedule{}
		} else if op == "resume" {
			existing.Status = "paused"
		}
		if _, err := previewSchedule(st, draft, existing, at); err == nil {
			t.Fatalf("other admin authorized %s", op)
		}
	}
	manual := scheduleOccurrence(item, at, at)
	manual.Mode = "manual"
	if err := fireSchedule(st, indexSchedules(st), &item, p.calendar, &manual); err == nil {
		t.Fatal("manual dispatch borrowed the owner's account")
	}
	st.Principal = alice
	if err := fireSchedule(st, indexSchedules(st), &item, p.calendar, &manual); err != nil {
		t.Fatal(err)
	}
	r := st.Runs[manual.RunID]
	c := st.Settings.Codex
	if r.AuthVersion != c.automationVersion() || !delegatedCodex(runPrincipal(r)) || r.Plan.Runtime.Engine != "dsh" ||
		st.Pins[r.Binding][team.Members[1].AgentID].Runtime.Model.AuthMode != "chatgpt" {
		t.Fatal("wrong shared identity or missing member pin")
	}
	st.Principal = bob
	if canRetryActor(st, r) {
		t.Fatal("another admin could retry a delegated run")
	}
	r.Status = "completed"
	st.Runs[r.ID] = r
	st.Principal = Principal{}
	processSchedule(st, indexSchedules(st), item, f.slot)
	latest := st.Schedules[item.ID]
	if latest.Last.Outcome != "created" || st.Runs[latest.Last.RunID].AuthVersion != c.automationVersion() {
		t.Fatalf("scheduled assignment failed: %+v", latest.Last)
	}
	u := st.Access.Accounts[alice.ID]
	u.Generation = id()
	st.Access.Accounts[alice.ID] = u
	if _, err := item.dispatchPrincipal(st, false); err == nil || canExecute(st, s.Deployment, runPrincipal(r)) {
		t.Fatal("expired grant survived a role change")
	}
}

func TestCodexScheduleInheritsOnlySavedTarget(t *testing.T) {
	_, st, alice, bob, team := codexAutomationFixture(t)
	c := st.Settings.Codex
	st.Settings.Codex = CodexSettings{AuthMode: "api_key", Revision: 2, Provider: "local"}
	f := scheduleFixture{team: team}
	q := f.draft(false)
	q.Operation = "create"
	draft := func(who Principal, q scheduleRequest) WorkSchedule {
		t.Helper()
		st.Principal = who
		p, err := previewSchedule(st, q, WorkSchedule{}, now())
		if err != nil {
			t.Fatal(err)
		}
		return p.schedule
	}
	approved, foreign := draft(alice, q), draft(bob, q)
	if p, err := foreign.dispatchPrincipal(st, false); err != nil || delegatedCodex(p) {
		t.Fatal("API-key automation requested a subscription")
	}
	template := *q.Template
	q.Template = &template
	q.Template.AssigneeType, q.Template.AssigneeID = "agent", team.Leader
	dsh := draft(alice, q)
	c.Revision = 3
	st.Settings.Codex = c
	if p, err := dsh.dispatchPrincipal(st, false); err != nil || delegatedCodex(p) {
		t.Fatal("DSH-only automation inherited Codex authorization")
	}
	dsh.Template.AssigneeType, dsh.Template.AssigneeID = "team", team.ID
	if _, err := dsh.dispatchPrincipal(st, false); err == nil {
		t.Fatal("unreviewed team change upgraded a DSH automation")
	}
	if _, err := foreign.dispatchPrincipal(st, false); err == nil {
		t.Fatal("another administrator's schedule used the subscription")
	}
	if p, err := approved.dispatchPrincipal(st, false); err != nil || !delegatedCodex(p) {
		t.Fatal("owner-saved Codex target did not inherit the active setting")
	}
}

func TestCodexFollowUpOnOwnerBinding(t *testing.T) {
	_, st, alice, bob, team := codexAutomationFixture(t)
	title, typ := "follow up", "team"
	v, err := workWrite(st, "", WorkWrite{Title: &title, AssigneeType: &typ, AssigneeID: &team.ID}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	w := v.(map[string]any)["entity"].(Work)
	r := st.Runs[v.(map[string]any)["trigger_result"].([]Target)[0].RunID]
	r.Status = "completed"
	st.Runs[r.ID] = r
	team.Members = team.Members[:1]
	st.Teams[team.ID] = team
	q := scheduleRequest{Name: "Review", Action: "follow_up", WorkID: w.ID, WorkRevision: w.Revision, Operation: "create",
		Instruction: "Review status", Rule: ScheduleRule{Kind: "once", Timezone: "UTC", At: "2026-12-15T11:00:00Z"}}
	at := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	st.Principal = bob
	if _, err := previewSchedule(st, q, WorkSchedule{}, at); err == nil {
		t.Fatal("current DSH-only team bypassed frozen Codex membership")
	}
	st.Principal = alice
	p, err := previewSchedule(st, q, WorkSchedule{}, at)
	if err != nil || !p.CodexSubscription {
		t.Fatalf("owner follow-up unavailable: %v", err)
	}
	item := p.schedule
	item.ID = id()
	st.Schedules[item.ID] = item
	follow := dueFollowUp(t, st, item)
	if follow.Binding != w.Binding || !delegatedCodex(runPrincipal(follow)) || validateFollowUpRun(st, follow) != nil {
		t.Fatal("follow-up lost the owner's binding or delegated authorization")
	}
	st.Settings.Codex.Revision++
	if validateFollowUpRun(st, follow) == nil {
		t.Fatal("stale queued follow-up survived reconfiguration")
	}
}

func TestCodexWebhookRequiresOwnerSecretAndAdmission(t *testing.T) {
	s, st, alice, bob, team := codexAutomationFixture(t)
	update := func(f func(*State)) {
		t.Helper()
		if err := s.Store.Update(context.Background(), func(x *State) error {
			f(x)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	c := st.Settings.Codex
	st.Settings.Codex = CodexSettings{AuthMode: "api_key", Revision: 2, Provider: "local"}
	update(func(x *State) { *x = *st })
	save := func(p Principal, rev int, secret bool, status int) hookTestView {
		t.Helper()
		raw := obj(t, map[string]any{"enabled": true, "require_secret": secret, "revision": rev, "title": "Test", "description": "Trigger", "keywords": []string{"match"}})
		w := httptest.NewRecorder()
		s.webhookAPI(w, httptest.NewRequest("PUT", hookAPIPath(team), nil), p, []string{"teams", team.ID, "webhook"}, []byte(raw))
		if w.Code != status || strings.Contains(w.Body.String(), p.AuthVersion) {
			t.Fatalf("unexpected webhook response %d", w.Code)
		}
		return as[hookTestView](t, w.Body.Bytes())
	}
	old := save(bob, 1, true, 200)
	checkHookReply(t, sendHook(s, old.Path, "match", old.Secret), 202, "accepted")
	c.Revision = 3
	update(func(x *State) { x.Settings.Codex = c })
	checkReady := func(who Principal, owner, ready bool) {
		t.Helper()
		w := httptest.NewRecorder()
		s.webhookAPI(w, httptest.NewRequest("GET", hookAPIPath(team), nil), who, []string{"teams", team.ID, "webhook"}, nil)
		view := as[map[string]any](t, w.Body.Bytes())
		if view["codex_subscription_required"] != true || view["codex_subscription_owner"] != owner || view["codex_subscription_ready"] != ready {
			t.Fatal("incorrect webhook authorization flags")
		}
	}
	checkReady(alice, true, false)
	checkReady(bob, false, false)
	checkHookReply(t, sendHook(s, old.Path, "match", old.Secret), 401, "unauthorized")
	save(bob, 2, true, 403)
	save(alice, 2, false, 422)
	current := save(alice, 2, true, 200)
	if current.Secret == "" || current.Secret == old.Secret {
		t.Fatal("old Bearer credential was reused")
	}
	checkReady(alice, true, true)
	checkHookReply(t, sendHook(s, current.Path, "other", current.Secret), 200, "filtered")
	checkHookReply(t, sendHook(s, current.Path, "match", old.Secret), 401, "unauthorized")
	checkHookReply(t, sendHook(s, current.Path, "match", ""), 401, "unauthorized")
	checkHookReply(t, sendHook(s, current.Path, "match", current.Secret), 202, "accepted")
	update(func(x *State) { x.Settings.Codex.Revision++ })
	checkHookReply(t, sendHook(s, current.Path, "match", current.Secret), 202, "accepted")
	save(alice, 3, true, 200)
	checkHookReply(t, sendHook(s, current.Path, "match", current.Secret), 202, "accepted")
	dispatchHooks(t, s)
	update(func(x *State) {
		if len(x.Works) != 1 || len(x.Runs) != 1 || len(x.HookQueue) != 0 {
			t.Fatal("stale or unsigned webhook was dispatched")
		}
		for _, r := range x.Runs {
			if !delegatedCodex(runPrincipal(r)) || x.Works[r.WorkID].Webhook.Grant != nil {
				t.Fatal("lost grant or exposed queue authorization to work input")
			}
		}
	})
}

func TestDelegatedCodexMemberAndApproval(t *testing.T) {
	s, st, alice, bob, team := codexAutomationFixture(t)
	alice.Mode, bob.Mode = "managed", "managed"
	alice.CanApprove, bob.CanApprove = true, true
	st.Principal = codexAutomation(st, alice.ID, alice.AuthVersion)
	title, typ := "automated work", "team"
	assignment, err := workWrite(st, "", WorkWrite{Title: &title, AssigneeType: &typ, AssigneeID: &team.ID}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	work := assignment.(map[string]any)["entity"].(Work)
	leader := st.Runs[assignment.(map[string]any)["trigger_result"].([]Target)[0].RunID]
	leader.Status = "running"
	st.Runs[leader.ID] = leader
	st.Principal = runPrincipal(leader)
	report, err := writeComment(st, work, CommentWrite{Content: "Delegate", Mentions: []Mention{{Type: "agent", ID: team.Members[1].AgentID}}}, &leader, false)
	if err != nil {
		t.Fatal(err)
	}
	member := st.Runs[report.(map[string]any)["trigger_result"].([]Target)[0].RunID]
	if member.Plan == nil || member.Plan.Runtime.Engine != "codex" || member.AuthScope != "user" || member.AuthVersion != leader.AuthVersion {
		t.Fatal("member lost the original delegated authorization")
	}
	env, err := s.Deployment.modelEnv(st.Settings, member.Plan.Runtime.Model, runPrincipal(member))
	if err != nil || env["FRIGATE_CODEX_ACCOUNT"] != codexAccountKey(alice.ID, alice.AuthVersion) || env["FRIGATE_MODEL_API_KEY"] != "" {
		t.Fatal("member did not use only the subscription owner's login")
	}
	if _, err := s.Deployment.modelEnv(st.Settings, member.Plan.Runtime.Model, principalFor("shared", "user")); err == nil {
		t.Fatal("ordinary automation acquired a personal login")
	}
	for _, run := range []Run{leader, member} {
		if !canSeeInteractions(alice, run) || canSeeInteractions(bob, run) || canSeeInteractions(st.Principal, run) {
			t.Fatal("automated approval was not limited to the owner")
		}
	}
	if len(affectedRuns(st, alice.ID)) != 2 || len(affectedRuns(st, bob.ID)) != 0 {
		t.Fatal("revoking the owner must cover delegated work only")
	}
	revokeRuns(st, alice.ID, "admin")
	for _, run := range []Run{leader, member} {
		if st.Runs[run.ID].Reason != authorizationRevoked {
			t.Fatal("subscription run survived revocation")
		}
	}
}
