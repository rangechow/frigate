package frigate

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMetricsRunningAndHistorical(t *testing.T) {
	st := newState()
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	dispatched := at.Add(-20 * time.Second)
	fast := dispatched.Add(100 * time.Millisecond)
	slow := dispatched.Add(300 * time.Millisecond)
	invalid := dispatched.Add(-time.Millisecond)
	pending := Interaction{Kind: "approval", Status: "pending", Expires: at.Add(time.Minute)}
	question := pending
	question.Kind = "question"
	expired := question
	expired.Expires = at
	st.Runs = map[string]Run{
		"q1":        {Protocol: 2, Status: "queued", WaitReason: "工作区被占用 · not-a-label"},
		"q2":        {Protocol: 2, Status: "queued", WaitReason: "环境并发已满"},
		"q3":        {Protocol: 2, Status: "queued", WaitReason: "全局并发已满"},
		"v1":        {Status: "completed", Dispatched: &dispatched, Started: &fast},
		"v1-failed": {Protocol: 1, Status: "failed", Dispatched: &dispatched, Started: &invalid},
		"v2": {Protocol: 2, Status: "running", Dispatched: &dispatched, Started: &slow,
			Plan: &ExecutionPlan{Session: PlanSession{Mode: "resume"}}, Actual: &Actual{Resumed: true}, Interactions: []Interaction{pending, question, expired}},
		"resuming": {Protocol: 2, Status: "dispatched", Dispatched: &dispatched, Plan: &ExecutionPlan{Session: PlanSession{Mode: "resume"}}},
		"lost": {Protocol: 2, Status: "running", Observation: "unknown", Dispatched: &dispatched, CancelRequested: &at, CancelledBy: "timeout",
			Config: Spec{Execution: Execution{Timeout: 10}}, Interactions: []Interaction{pending}},
		"stopped": {Protocol: 2, Status: "cancelled", CancelledBy: "timeout", Interactions: []Interaction{question}},
	}
	st.Cleanup = map[string]CleanupJob{"a": {Status: "failed"}, "b": {Status: "pending"}}
	m := collectMetrics(st, at, 3600)
	if m.Total != 9 || m.Queued != 3 || m.Dispatched != 1 || m.Running != 1 || m.Unknown != 1 || m.Completed != 1 || m.Failed != 1 || m.Cancelled != 1 {
		t.Fatalf("wrong exclusive statuses: %+v", m)
	}
	if m.ByProtocol["v1"].Total != 2 || m.ByProtocol["v2"].Total != 7 || m.StartupSamples != 2 || m.AverageStartupMS == nil || *m.AverageStartupMS != 200 {
		t.Fatalf("wrong protocol/startup data %+v", m)
	}
	if m.WorkspaceWaiting != 1 || m.EnvironmentWaiting != 1 || m.Stopping != 1 || m.Overdue != 1 || m.TimeoutStops != 1 || m.ResumeAttempts != 2 || m.ResumeSucceeded != 1 {
		t.Fatalf("wrong lifecycle counters %+v", m)
	}
	if m.PendingApprovals != 1 || m.PendingQuestions != 1 || m.CleanupFailed != 1 || m.CleanupPending != 1 {
		t.Fatalf("wrong interaction counters %+v", m)
	}
}

func TestMetricsAdministratorProjection(t *testing.T) {
	admin := settingsFixture(t)
	shared := settingsClient{server: admin.server}
	shared.call(t, "GET", "settings/metrics", "", 403)
	shared.call(t, "GET", "settings/metrics", "", 403, "X-Frigate-Gateway-Token", strings.Repeat("x", 32), "X-Frigate-User", "alice")
	if err := admin.server.Store.Update(context.Background(), func(st *State) error {
		st.Runs["private-run"] = Run{ID: "private-run", Status: "queued", Protocol: 2, WaitReason: "工作区被占用 · private-host", Actor: "private-person", Message: "private-prompt"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response := admin.call(t, "GET", "settings/metrics", "", 200)
	if strings.Contains(response.Body.String(), "private-") {
		t.Fatal("raw run fields escaped metrics projection")
	}
	m := as[executionMetrics](t, response.Body.Bytes())
	if m.Total != 1 || m.WorkspaceWaiting != 1 || m.AverageStartupMS != nil || m.AsOf.IsZero() {
		t.Fatalf("unexpected snapshot %+v", m)
	}
}
