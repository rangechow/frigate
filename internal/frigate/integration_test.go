package frigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func request(t *testing.T, s *Server, method, path, data string, want int, key string) json.RawMessage {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(data))
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	return w.Body.Bytes()
}
func as[T any](t *testing.T, b []byte) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func obj(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func createPublished(t *testing.T, s *Server, name string) (AgentView, Version) {
	t.Helper()
	a := as[AgentView](t, request(t, s, "POST", "/api/agents", obj(t, map[string]any{"spec": Spec{Identity: Identity{Name: name}}}), 201, ""))
	url := "/api/agents/" + a.ID + "/publish"
	v := as[Version](t, request(t, s, "POST", url, `{"expected_draft_revision":1}`, 201, "publish"))
	again := as[Version](t, request(t, s, "POST", url, `{"expected_draft_revision":1}`, 201, "publish"))
	if v.ID != again.ID || v.Number != 1 {
		t.Fatal("publication replay created new version")
	}
	return a, v
}
func buildFlow(t *testing.T, store Store) string {
	server := &Server{Store: store}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the executor fixture")
		return ""
	}
	fixture, err := filepath.Abs("../../scripts/test-executor.mjs")
	if err != nil {
		t.Fatal(err)
	}
	leader, lv := createPublished(t, server, "Leader")
	member, mv := createPublished(t, server, "Member")
	team := as[Team](t, request(t, server, "POST", "/api/teams", obj(t, Team{Name: "Team QA", Leader: leader.ID, Members: []Member{{AgentID: member.ID, Role: "研究和测试"}}}), 201, ""))
	if !memberOf(team, leader.ID) {
		t.Fatal("leader excluded from roster")
	}
	type response struct {
		Entity  Work
		Targets []Target `json:"trigger_result"`
	}
	body := obj(t, map[string]any{"title": "通用工作", "assignee_type": "team", "assignee_id": team.ID, "status": "todo"})
	p := as[struct {
		Revision string `json:"preview_revision"`
		Targets  []Target
	}](t, request(t, server, "POST", "/api/works/preview-trigger", body, 200, ""))
	if len(p.Targets) != 1 || p.Targets[0].VersionID != lv.ID {
		t.Fatalf("expected leader preview, got %+v", p.Targets)
	}
	payload := strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"preview_revision":%q}`, p.Revision)
	key := "make-team-work:" + id()
	result := as[response](t, request(t, server, "POST", "/api/works", payload, 201, key))
	replayed := as[response](t, request(t, server, "POST", "/api/works", payload, 201, key))
	w := result.Entity
	if w.ID == "" || replayed.Entity.ID != w.ID || result.Targets[0].AgentID != leader.ID {
		t.Fatal("assignment not idempotent")
	}
	path := "/api/works/" + w.ID
	old := as[Binding](t, request(t, server, "GET", path+"/execution-binding", "", 200, ""))
	if old.Versions[member.ID] != mv.ID {
		t.Fatal("member version not frozen before first use")
	}
	draft := as[Draft](t, request(t, server, "PUT", "/api/agents/"+member.ID+"/draft", obj(t, map[string]any{"expected_revision": 1, "spec": Spec{Identity: Identity{Name: "Member"}, Instructions: "新版"}}), 200, ""))
	newer := as[Version](t, request(t, server, "POST", "/api/agents/"+member.ID+"/publish", obj(t, map[string]int{"expected_draft_revision": draft.Revision}), 201, ""))
	if newer.Number != 2 {
		t.Fatal("second publish did not bump version")
	}
	note := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, server, "POST", path+"/comments", `{"content":"仅作记录","comment_type":"note"}`, 201, ""))
	if len(note.Targets) != 1 || note.Targets[0].Outcome != "suppressed" {
		t.Fatal("note triggered work")
	}
	parking := as[response](t, request(t, server, "POST", "/api/works", strings.ReplaceAll(body, "todo", "backlog"), 201, ""))
	if parking.Targets[0].RunID != "" {
		t.Fatal("backlog unexpectedly triggered")
	}
	ctx, cancel := context.WithCancel(context.Background())
	shutdown := make(chan struct{})
	worker := &Scheduler{Store: store, Executor: CommandExecutor{Command: node, Args: []string{fixture}}, Capacity: 3}
	go func() { defer close(shutdown); worker.Loop(ctx) }()
	defer func() { cancel(); <-shutdown }()
	deadline := time.Now().Add(8 * time.Second)
	var completed Work
	for time.Now().Before(deadline) {
		completed = as[Work](t, request(t, server, "GET", path, "", 200, ""))
		if completed.Status == "in_review" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	if completed.Status != "in_review" {
		t.Fatalf("team did not deliver: %s", request(t, server, "GET", path+"/runs", "", 200, ""))
	}
	runs := as[struct{ Items []Run }](t, request(t, server, "GET", path+"/runs", "", 200, "")).Items
	memberFound := false
	for _, r := range runs {
		if r.AgentID == member.ID {
			memberFound = true
			if r.VersionID != mv.ID {
				t.Fatal("queued work unexpectedly shifted version")
			}
		}
	}
	if !memberFound || len(runs) != 3 {
		t.Fatalf("expected leader/member/leader, got %d", len(runs))
	}
	accept := as[response](t, request(t, server, "PUT", path, obj(t, map[string]any{"status": "done", "expected_revision": completed.Revision}), 200, ""))
	if accept.Entity.Status != "done" {
		t.Fatal("human acceptance failed")
	}
	return w.ID
}
func TestTeamFlow(t *testing.T) { buildFlow(t, NewMemoryStore()) }
func TestPostgresFlow(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FRIGATE_TEST_DATABASE_URL to an empty test database")
	}
	db, err := OpenPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	workID := buildFlow(t, db)
	a, err := OpenPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.View(context.Background(), func(s *State) error {
		if w, ok := s.Works[workID]; !ok || w.Status != "done" || w.Binding == "" {
			return fmt.Errorf("completed work not durable")
		}
		if b := s.Bindings[s.Works[workID].Binding]; len(b.Versions) != 2 {
			return fmt.Errorf("frozen versions not durable")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHistoricalRetryAndStop(t *testing.T) {
	st := newState()
	a, _ := createAgent(st, Spec{Identity: Identity{Name: "Old"}})
	b, _ := createAgent(st, Spec{Identity: Identity{Name: "New"}})
	av, _ := publish(st, a.ID, 1)
	bv, _ := publish(st, b.ID, 1)
	title, typ := "Work", "agent"
	response, err := workWrite(st, "", WorkWrite{Title: &title, AssigneeType: &typ, AssigneeID: &a.ID}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	work := response.(map[string]any)["entity"].(Work)
	rid := response.(map[string]any)["trigger_result"].([]Target)[0].RunID
	r := st.Runs[rid]
	r.Status = "failed"
	st.Runs[rid] = r
	_, err = workWrite(st, work.ID, WorkWrite{AssigneeType: &typ, AssigneeID: &b.ID, Revision: work.Revision}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := retryRun(st, r)
	if err != nil {
		t.Fatal(err)
	}
	if retry.VersionID != av.ID || retry.AgentID != a.ID || st.Bindings[st.Works[work.ID].Binding].Versions[b.ID] != bv.ID {
		t.Fatal("incorrect historical binding")
	}
	stopped := retry
	requestStop(&stopped)
	if stopped.Status != "cancelled" || stopped.Ended == nil {
		t.Fatal("queued run not stopped")
	}
	running := retry
	running.Status = "running"
	running.Observation = "unknown"
	requestStop(&running)
	if running.Status != "running" || running.CancelRequested == nil {
		t.Fatal("unknown execution falsely completed")
	}
}

func TestTriggerPreviewAndThreadContinuity(t *testing.T) {
	server := &Server{Store: NewMemoryStore()}
	first, v1 := createPublished(t, server, "Original")
	second, _ := createPublished(t, server, "Replacement")
	body := obj(t, map[string]any{"title": "Preview", "assignee_type": "agent", "assignee_id": first.ID})
	p := as[struct {
		Revision string `json:"preview_revision"`
	}](t, request(t, server, "POST", "/api/works/preview-trigger", body, 200, ""))
	draft := as[Draft](t, request(t, server, "PUT", "/api/agents/"+first.ID+"/draft",
		obj(t, map[string]any{"expected_revision": 1, "spec": Spec{Identity: Identity{Name: "Original"}, Instructions: "change"}}), 200, ""))
	v2 := as[Version](t, request(t, server, "POST", "/api/agents/"+first.ID+"/publish",
		obj(t, map[string]int{"expected_draft_revision": draft.Revision}), 201, ""))
	stale := strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"preview_revision":%q}`, p.Revision)
	request(t, server, "POST", "/api/works", stale, 409, "")
	if v1.ID == v2.ID {
		t.Fatal("new draft did not publish")
	}
	init := as[struct {
		Entity  Work
		Targets []Target `json:"trigger_result"`
	}](t, request(t, server, "POST", "/api/works", body, 201, ""))
	w := init.Entity
	path := "/api/works/" + w.ID
	old := init.Targets[0]
	if old.VersionID != v2.ID {
		t.Fatal("dispatch did not use current version")
	}
	ctx := context.Background()
	err := server.Store.Update(ctx, func(st *State) error {
		r := st.Runs[old.RunID]
		r.Status = "running"
		st.Runs[r.ID] = r
		_, err := writeComment(st, w, CommentWrite{Content: "Original response"}, &r, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := as[struct{ Items []Comment }](t, request(t, server, "GET", path+"/comments", "", 200, "")).Items
	if len(rows) != 1 {
		t.Fatal("agent response missing or duplicated")
	}
	request(t, server, "PUT", path, obj(t, map[string]any{
		"assignee_type": "agent", "assignee_id": second.ID, "expected_revision": w.Revision, "suppress_run": true,
	}), 200, "")
	replyBody := obj(t, map[string]string{"content": "follow up", "parent_comment_id": rows[0].ID})
	replyPath := path + "/comments"
	pending := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, server, "POST", replyPath, replyBody, 201, ""))
	next := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, server, "POST", replyPath, replyBody, 201, ""))
	if pending.Targets[0].AgentID != first.ID || pending.Targets[0].VersionID != v2.ID ||
		pending.Targets[0].RunID != next.Targets[0].RunID || next.Targets[0].Outcome != "coalesced" {
		t.Fatalf("expected original agent version and one pending lane: %+v %+v", pending, next)
	}
	fallback := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, server, "POST", replyPath, `{"content":"new top-level request"}`, 201, ""))
	if fallback.Targets[0].AgentID != second.ID {
		t.Fatal("new top-level request did not use new assignee")
	}
}
