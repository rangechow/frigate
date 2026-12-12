package frigate

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func v2Test(t *testing.T) (*Server, *Scheduler) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node required")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	fixture, _ := filepath.Abs("../../scripts/test-v2.mjs")
	t.Setenv("FRIGATE_DSH_V2_LAUNCHER", node)
	t.Setenv("FRIGATE_DSH_V2_ARGS", obj(t, []string{fixture}))
	t.Setenv("FRIGATE_DSH_V2_ALLOW", "")
	t.Setenv("FRIGATE_ADMIN_PASSWORD", "local-test-only")
	t.Setenv("FRIGATE_DSH_ROOTS", root)
	t.Setenv("FRIGATE_CREDENTIAL_ENVS", "DSH_TEST_KEY")
	t.Setenv("DSH_TEST_KEY", "unique-test-only-provider-key")
	t.Setenv("FRIGATE_MODEL_ENDPOINTS", "https://local.invalid/v1")
	t.Setenv("FRIGATE_DSH_HOME", t.TempDir())
	s := &Server{Store: NewMemoryStore()}
	if err := s.ConfigureSettings(); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Update(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		a := &st.Settings
		a.Runtime.DefaultModel = "chat"
		a.Runtime.DefaultEnvironment = "dev"
		a.Credentials["key"] = CredentialSetting{Ref: "key", Enabled: true, Configured: true, Purpose: "model", Endpoint: "https://local.invalid/v1", Source: "environment", SourceRef: "DSH_TEST_KEY"}
		a.Providers["local"] = ProviderSetting{Ref: "local", Credential: "key", Endpoint: "https://local.invalid/v1", Enabled: true, Revision: 1}
		a.Models["chat"] = ModelSetting{Ref: "chat", ModelID: "demo", Provider: "local", Enabled: true, Revision: 1}
		a.Environments["dev"] = EnvironmentSetting{Ref: "dev", Kind: "local", Workspace: "local", Enabled: true, Root: root, Directory: root, Access: "write", Revision: 1, Capacity: 3}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	scheduler := &Scheduler{Store: s.Store, Capacity: 4}
	if err := scheduler.ConfigureRuntime(s); err != nil {
		t.Fatal(err)
	}
	return s, scheduler
}
func pollRun(t *testing.T, s *Server, rid string, ready func(Run) bool) Run {
	t.Helper()
	var r Run
	for i := 0; i < 300; i++ {
		if err := s.Store.View(context.Background(), func(st *State) error { r = st.Runs[rid]; return nil }); err != nil {
			t.Fatal(err)
		}
		if ready(r) {
			return r
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("no expected state for %s: %s %s %s", rid, r.Status, r.Observation, r.Error)
	return Run{}
}
func startTestScheduler(t *testing.T, s *Scheduler) {
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { defer close(finished); s.Loop(ctx) }()
	t.Cleanup(func() { cancel(); <-finished })
}
func TestV2Lifecycle(t *testing.T) {
	s, q := v2Test(t)
	a, _ := createPublished(t, s, "test")
	d := as[DebugSession](t, request(t, s, "POST", "/api/agents/"+a.ID+"/debug-sessions", `{"expected_draft_revision":1}`, 201, ""))
	path := "/api/debug-sessions/" + d.ID
	send := func(msg string) string {
		return as[Run](t, request(t, s, "POST", path+"/messages", obj(t, map[string]string{"content": msg}), 201, "")).ID
	}
	complete := func(r Run) bool { return r.Status == "completed" }
	startTestScheduler(t, q)
	first := pollRun(t, s, send("hello"), complete)
	if first.Accepted == nil || first.Started == nil || first.Actual == nil || first.Actual.Resumed || first.Protocol != 2 || first.Session == "" || first.Plan.Runtime.Model.BaseURL != "" {
		t.Fatalf("incomplete or private plan: %+v", first)
	}
	r := pollRun(t, s, send("question"), func(r Run) bool { return len(r.Interactions) > 0 })
	if r.Session != first.Session || !r.Actual.Resumed {
		t.Fatal("DSH session not resumed")
	}
	answer := "/api/runs/" + r.ID + "/interactions/" + r.Interactions[0].ID + "/answer"
	body := obj(t, map[string]any{"execution_instance": r.Instance, "answers": []map[string]any{{"id": "color", "selected": []string{"blue"}}}})
	request(t, s, "POST", answer, body, 201, "")
	if res := pollRun(t, s, r.ID, complete); res.Result != "blue" {
		t.Fatal("answer lost")
	}
	request(t, s, "POST", answer, body, 409, "")
	r = pollRun(t, s, send("hold"), func(r Run) bool { return r.Status == "running" })
	request(t, s, "POST", "/api/runs/"+r.ID+"/cancel", "{}", 201, "")
	pollRun(t, s, r.ID, func(r Run) bool { return r.Status == "cancelled" })
	r = pollRun(t, s, send("lost"), func(r Run) bool { return r.Observation == "unknown" })
	request(t, s, "POST", "/api/runs/"+r.ID+"/rerun", "{}", 409, "")
	events, _ := s.Store.Events(context.Background(), r.ID, 0, 100)
	if slices.ContainsFunc(events, func(e Event) bool { return e.Type == "terminal" }) {
		t.Fatal("transport loss emitted a terminal")
	}
	if err := q.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.View(context.Background(), func(st *State) error {
		b, _ := json.Marshal(st)
		if strings.Contains(string(b), os.Getenv("DSH_TEST_KEY")) {
			t.Fatal("secret persisted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestV2Delegation(t *testing.T) {
	s, q := v2Test(t)
	leader, _ := createPublished(t, s, "lead")
	member, _ := createPublished(t, s, "member")
	team := as[Team](t, request(t, s, "POST", "/api/teams", obj(t, Team{Name: "group", Leader: leader.ID, Members: []Member{{AgentID: member.ID}}}), 201, ""))
	payload := obj(t, map[string]any{"title": "QA", "assignee_type": "team", "assignee_id": team.ID})
	result := as[struct {
		Entity  Work
		Targets []Target `json:"trigger_result"`
	}](t, request(t, s, "POST", "/api/works", payload, 201, ""))
	if len(result.Targets[0].Members) != 2 {
		t.Fatal("missing member environment preview")
	}
	startTestScheduler(t, q)
	rid := result.Targets[0].RunID
	first := pollRun(t, s, rid, func(r Run) bool { return !active(r) })
	if first.Status != "completed" {
		t.Fatalf("leader: %+v", first)
	}
	for i := 0; i < 220; i++ {
		w := as[Work](t, request(t, s, "GET", "/api/works/"+result.Entity.ID, "", 200, ""))
		if w.Status == "in_review" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = s.Store.View(context.Background(), func(st *State) error {
		if len(st.Runs) != 3 || len(st.Artifacts) != 1 || st.Works[result.Entity.ID].Status != "in_review" {
			t.Fatalf("team failed: %s", obj(t, st.Runs))
		}
		for _, r := range st.Runs {
			if r.AgentID == leader.ID && r.ID != first.ID {
				if r.Session != first.Session || r.Plan.Task.Triggers[0].Source != "member_reply" || len(r.Input.Comments) != 0 {
					t.Fatal("unexpected turn input")
				}
			}
		}
		return nil
	})
}
func TestV2ResourceAndAuthBoundaries(t *testing.T) {
	s, _ := v2Test(t)
	a, _ := createPublished(t, s, "agent")
	base := map[string]any{"title": "test", "assignee_type": "agent", "assignee_id": a.ID, "environment_ref": "dev"}
	preview := as[struct {
		Revision string `json:"preview_revision"`
	}](t, request(t, s, "POST", "/api/works/preview-trigger", obj(t, base), 200, ""))
	_ = s.Store.Update(context.Background(), func(st *State) error {
		e := st.Settings.Environments["dev"]
		e.Revision++
		st.Settings.Environments[e.Ref] = e
		return nil
	})
	base["preview_revision"] = preview.Revision
	request(t, s, "POST", "/api/works", obj(t, base), 409, "")
	delete(base, "preview_revision")
	base["directory"] = "/other"
	request(t, s, "POST", "/api/works", obj(t, base), 422, "")
	request(t, s, "POST", "/api/agents", `{"spec":{"identity":{"name":"blocked"},"model":{"options":{"api_key":"forbidden"}}}}`, 422, "")
	r := httptest.NewRequest("GET", "/api/settings/runtime", nil)
	r.SetBasicAuth("admin", "wrong")
	out := httptest.NewRecorder()
	s.ServeHTTP(out, r)
	if out.Code != 403 {
		t.Fatal("Basic username granted administrative role")
	}
}

func TestV2PostgresRecovery(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FRIGATE_TEST_DATABASE_URL to a disposable database")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rid := id()
	if err = store.Update(ctx, func(st *State) error {
		st.event(rid, "terminal", "rolled back")
		return forbidden()
	}); err == nil {
		t.Fatal("expected rollback")
	}
	testServer, q := v2Test(t)
	var saved SettingsState
	if err = store.View(ctx, func(st *State) error { saved = st.Settings; return nil }); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Update(ctx, func(st *State) error { st.Settings = saved; return nil }); err != nil {
			t.Error(err)
		}
	}()
	if err = testServer.Store.View(ctx, func(test *State) error {
		return store.Update(ctx, func(st *State) error {
			st.Settings = test.Settings
			st.Runs[rid] = Run{ID: rid, Status: "running", Purpose: "debug", Protocol: 2, Instance: id(), Actor: "shared"}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	q.Store = store
	if err = q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var req Run
	if err = store.View(ctx, func(st *State) error { req = st.Runs[rid]; return nil }); err != nil {
		t.Fatal(err)
	}
	if req.Observation != "unknown" {
		t.Fatal("expected a pending outcome")
	}
	q.finish(req, Frame{Type: "completed", Text: "confirmed"}, nil)
	q.finish(req, Frame{Type: "cancelled"}, nil)
	next, err := OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err = next.View(ctx, func(st *State) error {
		run := st.Runs[rid]
		if run.Status != "completed" || run.Observation != "" || run.Result != "confirmed" || st.Settings.Models["chat"].Ref != "chat" {
			t.Fatal("missing state on reopen")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	events, err := next.Events(ctx, rid, 0, 10)
	if err != nil || len(events) != 2 || events[0].Type != "observation" || events[1].Type != "terminal" {
		t.Fatalf("unexpected events %+v %v", events, err)
	}
}

func TestV2IdempotentChildAndPermissions(t *testing.T) {
	s, _ := v2Test(t)
	a, _ := createPublished(t, s, "lead")
	b, _ := createPublished(t, s, "worker")
	team := as[Team](t, request(t, s, "POST", "/api/teams", obj(t, Team{Name: "squad", Leader: a.ID, Members: []Member{{AgentID: b.ID}}}), 201, ""))
	created := as[struct {
		Targets []Target `json:"trigger_result"`
	}](t, request(t, s, "POST", "/api/works", obj(t, map[string]any{"title": "parent", "assignee_id": team.ID, "assignee_type": "team", "environment_ref": "dev"}), 201, ""))
	if err := s.Store.Update(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		st.Principal = principalFor("shared", "user")
		original := st.Runs[created.Targets[0].RunID]
		original.Status = "running"
		st.Runs[original.ID] = original
		payload := map[string]any{"type": "create_child", "idempotency_key": "child", "work": map[string]any{"title": "child", "assignee_type": "agent", "assignee_id": b.ID}}
		op, _, err := applyTool(st, original, json.RawMessage(obj(t, payload)))
		if err != nil {
			return err
		}
		if w := st.Works[st.Operations[op].Object]; w.Environment != "dev" || w.Parent != original.WorkID {
			t.Fatal("child lost its environment")
		}
		original.Status = "failed"
		st.Runs[original.ID] = original
		retry, err := retryRun(st, original)
		if err != nil {
			return err
		}
		retry.Status = "running"
		st.Runs[retry.ID] = retry
		if _, _, err = applyTool(st, retry, json.RawMessage(obj(t, payload))); err == nil {
			t.Fatal("unconfirmed repeat")
		}
		payload["idempotency_key"] = "op-replay"
		payload["replay_of_operation_id"] = op
		if recovered, _, err := applyTool(st, retry, json.RawMessage(obj(t, payload))); err != nil || recovered != op || len(st.Works) != 2 {
			t.Fatalf("wrong child replay %s %v", recovered, err)
		}
		changed := payload["work"].(map[string]any)
		changed["title"] = "different"
		if _, _, err = applyTool(st, retry, json.RawMessage(obj(t, payload))); err == nil {
			t.Fatal("changed intent matched")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestV2ApprovalScope(t *testing.T) {
	x := Interaction{Kind: "question", Payload: json.RawMessage(`{"questions":[{"id":"q","intent":{"kind":"approval","approve":"Once","reject":"No","always":"Always"},"options":[{"label":"Once"},{"label":"No"},{"label":"Always"}]}]}`)}
	decide := func(scope, text string) error {
		return validateAnswers(principalFor("user", scope), x, Answer{Answers: []QuestionAnswer{{ID: "q", Selected: []string{text}}}})
	}
	if decide("user", "Once") == nil || decide("admin", "Always") == nil || decide("approver", "Once") != nil {
		t.Fatal("unexpected approval authority")
	}
}
func TestV2QueueIsolation(t *testing.T) {
	s, _ := v2Test(t)
	a, _ := createPublished(t, s, "agent")
	b, _ := createPublished(t, s, "agent-2")
	if err := s.Store.Update(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		st.Principal = principalFor("gateway:user1", "user")
		title, typ := "post", "agent"
		work, err := workWrite(st, "", WorkWrite{Title: &title, AssigneeType: &typ, AssigneeID: &a.ID}, nil, false)
		if err != nil {
			return err
		}
		w := work.(map[string]any)["entity"].(Work)
		first := work.(map[string]any)["trigger_result"].([]Target)[0].RunID
		for i, name := range []string{"user1", "user1", "user2"} {
			st.Principal = principalFor("gateway:"+name, "user")
			result, err := writeComment(st, w, CommentWrite{Content: name}, nil, false)
			if err != nil {
				return err
			}
			current := result.(map[string]any)["trigger_result"].([]Target)[0]
			if (i < 2) != (current.RunID == first) {
				t.Fatal("wrong merged trigger")
			}
		}
		r := st.Runs[first]
		if len(r.Triggers) != 3 {
			t.Fatal("initial assignment lost")
		}
		data := makeInput(st, r)
		finalizePlan(st, &r, &data)
		for _, tr := range r.Plan.Task.Triggers {
			if tr.Content == "user2" {
				t.Fatal("another user's task delivered")
			}
		}
		r2 := r
		r2.AgentID = b.ID
		r2.ID = id()
		if workspaceWait(st, r, []Run{r2}) == "" {
			t.Fatal("second writer allowed")
		}
		r.Plan.Environment.Access = "read"
		if workspaceWait(st, r, []Run{r2}) != "" {
			t.Fatal("two readers blocked")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestV2RollbackAndTimeout(t *testing.T) {
	s, q := v2Test(t)
	a, _ := createPublished(t, s, "timeout")
	session := as[DebugSession](t, request(t, s, "POST", "/api/agents/"+a.ID+"/debug-sessions", `{"expected_draft_revision":1}`, 201, ""))
	run := as[Run](t, request(t, s, "POST", "/api/debug-sessions/"+session.ID+"/messages", `{"content":"timeout"}`, 201, ""))
	restored := s.Deployment.Protocol
	s.Deployment.Protocol = 1
	ctx := context.Background()
	if err := q.step(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Update(ctx, func(st *State) error {
		current := st.Runs[run.ID]
		if current.Status != "queued" || current.WaitReason == "" {
			t.Fatal("rolled back task dispatched or lost")
		}
		current.Plan.Runtime.Timeout = 1
		st.Runs[run.ID] = current
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Deployment.Protocol = restored
	startTestScheduler(t, q)
	res := pollRun(t, s, run.ID, func(r Run) bool { return r.Observation == "unknown" })
	if res.CancelRequested == nil || res.CancelledBy != "timeout" {
		t.Fatal("timeout was not recorded")
	}
}
func TestV2Retention(t *testing.T) {
	q := Scheduler{LogRetention: 24 * time.Hour, DebugRetention: 24 * time.Hour}
	db := NewMemoryStore()
	ctx := context.Background()
	old := now().Add(-48 * time.Hour)
	for _, rid := range []string{"live", "done", "debug"} {
		_ = db.Append(ctx, rid, "text", rid)
	}
	if err := db.Update(ctx, func(st *State) error {
		st.Runs["live"] = Run{ID: "live", Purpose: "work", Status: "running", Observation: "unknown"}
		st.Runs["done"] = Run{ID: "done", Purpose: "work", Status: "completed", Ended: &old}
		st.Debug["debug"] = DebugSession{ID: "debug", Created: old}
		st.Runs["debug"] = Run{ID: "debug", Purpose: "debug", DebugID: "debug", Protocol: 2, Dispatched: &old, Status: "completed", Ended: &old}
		if !q.prune(st, now()) || len(st.Debug) != 0 || len(st.Cleanup) != 1 || len(st.Runs) != 2 || st.Runs["done"].TranscriptCleared == nil {
			t.Fatal("retention rules")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, rid := range []string{"live", "done", "debug"} {
		events, _ := db.Events(ctx, rid, 0, 100)
		if (len(events) > 0) != (rid == "live") {
			t.Fatal("wrong retained events", rid)
		}
	}
}
func TestV2OccupiedRootAndRetrySession(t *testing.T) {
	s, q := v2Test(t)
	a, _ := createPublished(t, s, "test")
	d := as[DebugSession](t, request(t, s, "POST", "/api/agents/"+a.ID+"/debug-sessions", `{"expected_draft_revision":1}`, 201, ""))
	r := as[Run](t, request(t, s, "POST", "/api/debug-sessions/"+d.ID+"/messages", `{"content":"hello"}`, 201, ""))
	ctx := context.Background()
	r.RetryOf = "old"
	r.Status = "running"
	r.Instance = "retry-instance"
	if err := s.Store.Update(ctx, func(st *State) error {
		env := st.Settings.Environments["dev"]
		st.Occupied[r.ID] = env
		other := env
		other.Ref = "other"
		st.Settings.Environments["other"] = other
		env.Root = "/different"
		st.Settings.Environments["dev"] = env
		another := r
		another.ID = "different"
		plan := *r.Plan
		plan.Environment.Ref = "other"
		another.Plan = &plan
		if workspaceWait(st, another, []Run{r}) == "" {
			t.Fatal("drifting roots allowed a concurrent writer")
		}
		st.Runs[r.ID] = r
		st.Sessions[sessionKey(r)] = SessionRecord{ID: "newer-conversation"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q.finish(r, Frame{Type: "completed", Session: "retry-branch"}, nil)
	_ = s.Store.View(ctx, func(st *State) error {
		if len(st.Occupied) != 0 || st.Sessions[sessionKey(r)].ID != "newer-conversation" {
			t.Fatal("retry replaced conversation")
		}
		return nil
	})
}

func TestRetryTerminalCommitWithoutDispatch(t *testing.T) {
	ctx := context.Background()
	db := NewMemoryStore()
	r := Run{ID: "test", Protocol: 2, Instance: id(), Purpose: "work", Status: "running"}
	if err := db.Update(ctx, func(st *State) error { st.Runs[r.ID] = r; return nil }); err != nil {
		t.Fatal(err)
	}
	s := Scheduler{Store: &interruptedStore{Store: db, remain: 1}}
	s.finish(r, Frame{Type: "completed", Text: "result"}, nil)
	if len(s.uncommitted) != 1 {
		t.Fatal("lost result")
	}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := db.Events(ctx, r.ID, 0, 10)
	if err != nil || len(events) != 1 || events[0].Type != "terminal" {
		t.Fatalf("expected one durable result: %+v", events)
	}
}
