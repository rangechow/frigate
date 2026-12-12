package frigate

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Receipts are linked to Work asynchronously. Most tests explicitly drain the
// queue so they can exercise the gap between acceptance and dispatch.
type hookTestView struct {
	Config    map[string]any
	Path      string
	Secret    string
	CanManage bool `json:"can_manage"`
	Stats     map[string]int
	Blockers  []Work
	Records   HookRecords
}

func createHookTeam(t *testing.T, s *Server, name string) Team {
	t.Helper()
	a, _ := createPublished(t, s, name+" leader")
	return as[Team](t, request(t, s, "POST", "/api/teams", obj(t, Team{Name: name, Leader: a.ID}), 201, ""))
}

func hookAPIPath(team Team) string { return "/api/teams/" + team.ID + "/webhook" }

func readHook(t *testing.T, s *Server, team Team) hookTestView {
	t.Helper()
	return as[hookTestView](t, request(t, s, "GET", hookAPIPath(team), "", 200, ""))
}

func configureHook(t *testing.T, s *Server, team Team, changes map[string]any) hookTestView {
	t.Helper()
	config := readHook(t, s, team).Config
	config["enabled"], config["title"], config["description"] = true, "故障分析", "请分析日志"
	maps.Copy(config, changes)
	return as[hookTestView](t, request(t, s, "PUT", hookAPIPath(team), obj(t, config), 200, ""))
}

func sendHook(s *Server, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func checkHookReply(t *testing.T, w *httptest.ResponseRecorder, code int, result string) string {
	t.Helper()
	if w.Code != code {
		t.Fatalf("POST webhook: want %d, got %d %s", code, w.Code, w.Body)
	}
	v := as[map[string]string](t, w.Body.Bytes())
	if v["status"] == "ignored" {
		v["status"] = v["reason"]
	}
	if v["status"] != result || (code == 202) != (v["receipt_id"] != "") {
		t.Fatalf("want %s, got %s", result, w.Body)
	}
	return v["receipt_id"]
}

func dispatchHooks(t *testing.T, s *Server) {
	t.Helper()
	if err := s.Store.Update(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		dispatchWebhooks(st)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookAccessAndRotation(t *testing.T) {
	s := &Server{Store: NewMemoryStore()}
	a, b := createHookTeam(t, s, "A"), createHookTeam(t, s, "B")
	first := readHook(t, s, a)
	if !first.CanManage || !strings.HasPrefix(first.Path, "/hooks/") || first.Path == readHook(t, s, b).Path || first.Config["enabled"] == true {
		t.Fatal("expected distinct, initially disabled Team URLs")
	}
	checkHookReply(t, sendHook(s, first.Path, "test", ""), 404, "not_found")
	open := configureHook(t, s, a, nil)
	if open.Path != first.Path || open.Secret != "" {
		t.Fatal("enabling URL-only access unexpectedly changed credentials")
	}
	s.Password = "workbench"
	request(t, s, "GET", "/api/teams", "", 401, "")
	checkHookReply(t, sendHook(s, open.Path, "A", ""), 202, "accepted")
	s.Password = ""
	request(t, s, "PUT", hookAPIPath(a), obj(t, first.Config), 409, "")
	protected := configureHook(t, s, a, map[string]any{"require_secret": true})
	other := configureHook(t, s, b, map[string]any{"require_secret": true})
	if protected.Secret == "" || protected.Secret == other.Secret {
		t.Fatal("expected independent secrets")
	}
	for _, token := range []string{"", other.Secret} {
		checkHookReply(t, sendHook(s, protected.Path, "ignored", token), 401, "unauthorized")
	}
	checkHookReply(t, sendHook(s, protected.Path, "B", protected.Secret), 202, "accepted")
	rotated := configureHook(t, s, a, map[string]any{"rotate_secret": true})
	if rotated.Path != protected.Path || rotated.Secret == "" || rotated.Secret == protected.Secret {
		t.Fatal("secret rotation changed the URL or failed to issue a fresh secret")
	}
	checkHookReply(t, sendHook(s, rotated.Path, "ignored", protected.Secret), 401, "unauthorized")
	changed := configureHook(t, s, a, map[string]any{"rotate_key": true})
	checkHookReply(t, sendHook(s, rotated.Path, "ignored", rotated.Secret), 404, "not_found")
	checkHookReply(t, sendHook(s, changed.Path, "C", rotated.Secret), 202, "accepted")
	checkHookReply(t, sendHook(s, other.Path, "D", other.Secret), 202, "accepted")
	configureHook(t, s, a, map[string]any{"enabled": false})
	checkHookReply(t, sendHook(s, changed.Path, "ignored", rotated.Secret), 404, "not_found")
	dispatchHooks(t, s)
	if readHook(t, s, a).Stats["created"] != 3 || readHook(t, s, b).Stats["created"] != 1 {
		t.Fatal("requests went to the wrong Team, or rotation lost accepted work")
	}
	management := string(request(t, s, "GET", hookAPIPath(a), "", 200, ""))
	if strings.Contains(management, rotated.Secret) {
		t.Fatal("one-time Bearer secret visible after rotation")
	}
	for _, resource := range []string{"/api/teams", "/api/works", "/api/teams/" + a.ID + "/activities"} {
		payload := string(request(t, s, "GET", resource, "", 200, ""))
		if strings.Contains(payload, strings.TrimPrefix(changed.Path, "/hooks/")) || strings.Contains(payload, rotated.Secret) {
			t.Fatalf("credentials leaked into %s", resource)
		}
	}
}

func TestWebhookManagerScope(t *testing.T) {
	s := &Server{Store: NewMemoryStore()}
	team := createHookTeam(t, s, "Managed")
	hook := configureHook(t, s, team, map[string]any{"require_secret": true})
	s.Deployment = &Deployment{adminPassword: "admin-only"}
	shared := readHook(t, s, team)
	if shared.CanManage || shared.Path != "" || shared.Secret != "" {
		t.Fatal("shared caller can see webhook credentials")
	}
	request(t, s, "PUT", hookAPIPath(team), obj(t, hook.Config), 403, "")
	admin := settingsClient{server: s}
	admin.session = admin.call(t, "POST", "auth/login", `{"password":"admin-only"}`, 200).Result().Cookies()[0]
	manager := as[hookTestView](t, admin.call(t, "GET", strings.TrimPrefix(hookAPIPath(team), "/api/"), "", 200).Body.Bytes())
	if !manager.CanManage || manager.Path != hook.Path || manager.Secret != "" {
		t.Fatal("admin should see the stable URL but not the Bearer secret")
	}
}

func TestWebhookExistingTeamAndArchive(t *testing.T) {
	s := &Server{Store: NewMemoryStore()}
	team := createHookTeam(t, s, "Legacy")
	if err := s.Store.Update(context.Background(), func(st *State) error {
		delete(st.Webhooks, team.ID) // Workspace created before Webhook support.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q := &Scheduler{Store: s.Store}
	if err := q.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	hook := configureHook(t, s, team, nil)
	if err := q.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if readHook(t, s, team).Path != hook.Path {
		t.Fatal("startup rotated an existing URL")
	}
	request(t, s, "POST", "/api/teams/"+team.ID+"/archive", obj(t, map[string]int{"expected_revision": team.Revision}), 201, "")
	checkHookReply(t, sendHook(s, hook.Path, "archived", ""), 404, "not_found")
}

func TestWebhookV2Execution(t *testing.T) {
	s, scheduler := v2Test(t)
	team := createHookTeam(t, s, "V2")
	admin := settingsClient{server: s}
	admin.session = admin.call(t, "POST", "auth/login", `{"password":"local-test-only"}`, 200).Result().Cookies()[0]
	path := strings.TrimPrefix(hookAPIPath(team), "/api/")
	config := as[hookTestView](t, admin.call(t, "GET", path, "", 200).Body.Bytes()).Config
	config["enabled"], config["description"] = true, "Summarize logs"
	hook := as[hookTestView](t, admin.call(t, "PUT", path, obj(t, config), 200).Body.Bytes())
	checkHookReply(t, sendHook(s, hook.Path, "log content", ""), 202, "accepted")
	startTestScheduler(t, scheduler)
	var rid string
	for i := 0; i < 100 && rid == ""; i++ {
		if err := s.Store.View(context.Background(), func(st *State) error {
			for _, run := range st.Runs {
				if run.TeamID == team.ID && run.Leader {
					rid = run.ID
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if rid == "" {
			time.Sleep(30 * time.Millisecond)
		}
	}
	if rid == "" {
		t.Fatal("scheduler failed to dispatch the accepted Webhook")
	}
	r := pollRun(t, s, rid, func(r Run) bool { return !active(r) })
	if r.Status != "completed" || r.Protocol != 2 || r.AuthScope == "admin" ||
		r.Input == nil || r.Input.Work == nil || r.Input.Work.Webhook == nil || r.Input.Work.Webhook.Body != "log content" {
		t.Fatalf("invalid V2 dispatch: status=%s, scope=%s, error=%s", r.Status, r.AuthScope, r.Error)
	}
}

func TestWebhookWholeMessageAndSnapshot(t *testing.T) {
	s := &Server{Store: NewMemoryStore()}
	team := createHookTeam(t, s, "Logs")
	hook := configureHook(t, s, team, map[string]any{
		"keywords": []string{"ERROR", "超时", "a.b"}, "ignore_case": true, "priority": "high", "acceptance_criteria": "给出证据",
	})
	body := "[{\"message\":\"error\"}, {\"message\":\"超时\",\"team_id\":\"other\"}]\n"
	preview := as[struct {
		Matched  bool
		Keywords []string
	}](t, request(t, s, "POST", hookAPIPath(team)+"/preview", obj(t, map[string]any{"config": hook.Config, "body": body}), 200, ""))
	if !preview.Matched || len(preview.Keywords) != 2 || len(readHook(t, s, team).Records.Items) != 0 {
		t.Fatal("expected a side-effect free two-keyword preview")
	}
	dropped := "axb not a literal match"
	checkHookReply(t, sendHook(s, hook.Path, dropped, ""), 200, "filtered")
	checkHookReply(t, sendHook(s, hook.Path, "", ""), 400, "invalid_body")
	checkHookReply(t, sendHook(s, hook.Path, strings.Repeat("x", 256*1024+1), ""), 413, "payload_too_large")
	receipt := checkHookReply(t, sendHook(s, hook.Path, body, ""), 202, "accepted")
	xml := "<log>value=a.b</log>"
	checkHookReply(t, sendHook(s, hook.Path, xml, ""), 202, "accepted")
	configureHook(t, s, team, map[string]any{"title": "新版", "keywords": []string{}})
	binary := string([]byte{0xff, 0, 0xc7})
	checkHookReply(t, sendHook(s, hook.Path, binary, ""), 202, "accepted")
	dispatchHooks(t, s)
	view := readHook(t, s, team)
	if view.Stats["filtered"] != 1 || view.Stats["created"] != 3 || len(view.Records.Items) != 4 {
		t.Fatalf("unexpected delivery counts: %+v", view.Stats)
	}
	log := request(t, s, "GET", hookAPIPath(team), "", 200, "")
	if strings.Contains(string(log), dropped) || strings.Contains(string(log), "value=a.b") {
		t.Fatal("delivery history must contain metadata only")
	}
	filtered := as[hookTestView](t, request(t, s, "GET", hookAPIPath(team)+"?receipt_id="+receipt, "", 200, ""))
	if len(filtered.Records.Items) != 1 || filtered.Records.Items[0].ReceiptID != receipt || filtered.Records.Items[0].WorkID == "" {
		t.Fatal("receipt lookup failed")
	}
	path := "/api/works/" + filtered.Records.Items[0].WorkID
	w := as[Work](t, request(t, s, "GET", path, "", 200, ""))
	h := w.Webhook
	if h == nil || h.Body != body || h.Encoding != "utf-8" || h.TeamID != team.ID || h.ReceiptID != receipt ||
		h.Title != "故障分析" || h.Title != w.Title || w.Description != "请分析日志" || w.Priority != "high" ||
		w.Acceptance != "给出证据" || w.AssigneeID != team.ID || w.AssigneeType != "team" || len(h.Keywords) != 2 {
		t.Fatalf("did not retain the accepted message and template: %+v", w)
	}
	runs := as[struct{ Items []Run }](t, request(t, s, "GET", path+"/runs", "", 200, "")).Items
	if len(runs) != 1 || !runs[0].Leader || runs[0].AgentID != team.Leader || runs[0].AuthScope == "admin" {
		t.Fatal("delivery did not queue exactly one non-admin leader run")
	}
	request(t, s, "PUT", path, obj(t, map[string]any{"expected_revision": w.Revision, "title": "edited", "inputs": []Reference{}}), 200, "")
	edited := as[Work](t, request(t, s, "GET", path, "", 200, ""))
	if edited.Title != "edited" || obj(t, edited.Webhook) != obj(t, w.Webhook) {
		t.Fatal("editing Work changed the original delivery")
	}
	works := as[struct{ Items []Work }](t, request(t, s, "GET", "/api/works", "", 200, "")).Items
	encodings := map[string]string{}
	for _, item := range works {
		if item.Webhook != nil && item.Webhook.Body != "" {
			t.Fatal("full webhook input exposed in Work list")
		}
		detail := as[Work](t, request(t, s, "GET", "/api/works/"+item.ID, "", 200, ""))
		if detail.Webhook == nil {
			t.Fatal("missing Webhook input in Work detail")
		}
		encodings[detail.Webhook.Body] = detail.Webhook.Encoding
	}
	if len(works) != 3 || encodings[xml] != "utf-8" || encodings[base64.StdEncoding.EncodeToString([]byte(binary))] != "base64" {
		t.Fatal("whole XML/binary content was not retained")
	}
}

func TestWebhookConcurrentControls(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		block   bool
		want    int
		reason  string
	}{
		{0, false, 10, ""},
		{60, false, 1, "cooldown"},
		{0, true, 1, "unfinished_work"},
		{60, true, 1, "cooldown"},
	} {
		t.Run(fmt.Sprintf("seconds=%d,block=%t", tc.seconds, tc.block), func(t *testing.T) {
			s := &Server{Store: NewMemoryStore()}
			team := createHookTeam(t, s, "Concurrent")
			hook := configureHook(t, s, team, map[string]any{"cooldown_seconds": tc.seconds, "block_unfinished": tc.block})
			start := make(chan struct{})
			responses := make(chan *httptest.ResponseRecorder, 10)
			for range 10 {
				go func() {
					<-start
					responses <- sendHook(s, hook.Path, "same payload", "")
				}()
			}
			close(start)
			ids := map[string]bool{}
			for range 10 {
				w := <-responses
				if w.Code == 202 {
					ids[checkHookReply(t, w, 202, "accepted")] = true
				} else {
					checkHookReply(t, w, 200, tc.reason)
				}
			}
			if len(ids) != tc.want {
				t.Fatalf("accepted %d unique receipts, want %d", len(ids), tc.want)
			}
			dispatchHooks(t, s)
			view := readHook(t, s, team)
			if len(view.Records.Items) != 10 || view.Stats["created"] != tc.want || view.Stats[tc.reason] != 10-tc.want {
				t.Fatalf("unexpected counts: %+v", view.Stats)
			}
			works := as[struct{ Items []Work }](t, request(t, s, "GET", "/api/works", "", 200, "")).Items
			if len(works) != tc.want {
				t.Fatalf("got %d independent works, want %d", len(works), tc.want)
			}
		})
	}
}

func TestWebhookCooldownAndUnfinishedLifecycle(t *testing.T) {
	clock := now().Truncate(time.Second)
	s := &Server{Store: NewMemoryStore(), hookNow: func() time.Time { return clock }}
	team := createHookTeam(t, s, "Lifecycle")
	other := createHookTeam(t, s, "Independent")
	controls := map[string]any{"keywords": []string{"ERROR", "WARN"}, "cooldown_seconds": 60, "block_unfinished": true}
	hook, otherHook := configureHook(t, s, team, controls), configureHook(t, s, other, controls)
	// Ordinary work on this team must not occupy the webhook slot.
	request(t, s, "POST", "/api/works", obj(t, map[string]any{"title": "manual", "assignee_type": "team", "assignee_id": team.ID}), 201, "")
	checkHookReply(t, sendHook(s, hook.Path, "ok", ""), 200, "filtered")
	checkHookReply(t, sendHook(s, hook.Path, "ERROR", ""), 202, "accepted")
	checkHookReply(t, sendHook(s, otherHook.Path, "ERROR", ""), 202, "accepted")

	// Rebuild HTTP server state before dispatch. Dropped messages must neither
	// slide the cooldown nor replace the first message.
	s = &Server{Store: s.Store, hookNow: s.hookNow}
	clock = clock.Add(59 * time.Second)
	checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 200, "cooldown")
	clock = clock.Add(time.Second)
	checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 200, "unfinished_work")
	dispatchHooks(t, s)
	dispatchHooks(t, s)
	view := readHook(t, s, team)
	if view.Stats["created"] != 1 || len(view.Blockers) != 1 || view.Blockers[0].ID == "" {
		t.Fatalf("unexpected blockers after dispatch: %+v %+v", view.Stats, view.Blockers)
	}
	checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 200, "unfinished_work")
	path := "/api/works/" + view.Blockers[0].ID
	original := as[Work](t, request(t, s, "GET", path, "", 200, ""))
	if original.Webhook == nil || original.Webhook.Body != "ERROR" {
		t.Fatal("suppressed messages replaced or were appended to the first one")
	}
	if err := s.Store.Update(context.Background(), func(st *State) error {
		for key, run := range st.Runs {
			if run.WorkID == view.Blockers[0].ID {
				run.Status = "failed"
				st.Runs[key] = run
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 200, "unfinished_work")
	setStatus := func(status string) {
		t.Helper()
		w := as[Work](t, request(t, s, "GET", path, "", 200, ""))
		request(t, s, "PUT", path, obj(t, map[string]any{"status": status, "expected_revision": w.Revision}), 200, "")
	}
	for _, status := range []string{"blocked", "in_review", "backlog", "in_progress"} {
		setStatus(status)
		checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 200, "unfinished_work")
	}
	setStatus("done")
	checkHookReply(t, sendHook(s, hook.Path, "WARN", ""), 202, "accepted")
	dispatchHooks(t, s)
	second := readHook(t, s, team).Blockers
	if len(second) != 1 || second[0].ID == view.Blockers[0].ID {
		t.Fatal("wrong unfinished work after completion")
	}
	path = "/api/works/" + second[0].ID
	setStatus("cancelled")
	checkHookReply(t, sendHook(s, hook.Path, "ERROR", ""), 200, "cooldown")
	clock = clock.Add(60 * time.Second)
	checkHookReply(t, sendHook(s, hook.Path, "ERROR", ""), 202, "accepted")
}

func TestWebhookFailuresReleaseCapacity(t *testing.T) {
	store := NewMemoryStore()
	s := &Server{Store: store, hookQueueLimit: 1}
	a, b := createHookTeam(t, s, "A"), createHookTeam(t, s, "B")
	first := configureHook(t, s, a, map[string]any{"block_unfinished": true})
	second := configureHook(t, s, b, map[string]any{"cooldown_seconds": 60})
	s.Store = &interruptedStore{Store: store, remain: 1}
	checkHookReply(t, sendHook(s, second.Path, "outage", ""), 503, "unavailable")
	s.Store = store
	checkHookReply(t, sendHook(s, first.Path, "A", ""), 202, "accepted")
	checkHookReply(t, sendHook(s, second.Path, "B", ""), 429, "overloaded")
	// Simulate a leader becoming unavailable between acceptance and dispatch.
	toggleLeader := func(archived bool) {
		t.Helper()
		if err := store.Update(context.Background(), func(st *State) error {
			agent := st.Agents[a.Leader]
			agent.Archived = archived
			st.Agents[agent.ID] = agent
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	toggleLeader(true)
	dispatchHooks(t, s)
	toggleLeader(false)
	checkHookReply(t, sendHook(s, second.Path, "retry", ""), 202, "accepted")
	dispatchHooks(t, s)
	// A queued initial leader run still occupies the single available slot.
	checkHookReply(t, sendHook(s, first.Path, "waiting", ""), 429, "overloaded")
	s.hookQueueLimit = 2
	checkHookReply(t, sendHook(s, first.Path, "next", ""), 202, "accepted")
	dispatchHooks(t, s)
	one, two := readHook(t, s, a), readHook(t, s, b)
	if one.Stats["failed"] != 1 || one.Stats["created"] != 1 || two.Stats["created"] != 1 || two.Stats["overloaded"] != 1 || two.Stats["unavailable"] != 1 {
		t.Fatalf("unexpected delivery accounting: %+v / %+v", one.Stats, two.Stats)
	}
}

func TestWebhookPostgresRecovery(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FRIGATE_TEST_DATABASE_URL to a disposable database")
	}
	open := func() *Postgres {
		t.Helper()
		db, err := OpenPostgres(context.Background(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	s := &Server{Store: db}
	team := createHookTeam(t, s, "Durable")
	hook := configureHook(t, s, team, map[string]any{"cooldown_seconds": 60})
	receipt := checkHookReply(t, sendHook(s, hook.Path, "persist", ""), 202, "accepted")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	defer db.Close()
	s = &Server{Store: db}
	checkHookReply(t, sendHook(s, hook.Path, "new", ""), 200, "cooldown")
	dispatchHooks(t, s)
	dispatchHooks(t, s)
	v := readHook(t, s, team)
	if v.Path != hook.Path || v.Stats["created"] != 1 || v.Stats["cooldown"] != 1 || v.Stats["pending"] != 0 {
		t.Fatalf("unexpected recovery state: %+v", v.Stats)
	}
	for _, item := range v.Records.Items {
		if item.ReceiptID == receipt && item.WorkID != "" {
			return
		}
	}
	t.Fatal("original accepted receipt no longer linked to work")
}

// A network failure can occur after the database durably accepted the receipt.
type lostWebhookCommit struct{ Store }

func (s lostWebhookCommit) Update(ctx context.Context, change func(*State) error) error {
	if err := s.Store.Update(ctx, change); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestWebhookLostCommitReply(t *testing.T) {
	db := NewMemoryStore()
	s := &Server{Store: db}
	team := createHookTeam(t, s, "Commit")
	endpoint := configureHook(t, s, team, map[string]any{"cooldown_seconds": 60})
	s.Store = lostWebhookCommit{db}
	receipt := checkHookReply(t, sendHook(s, endpoint.Path, "first", ""), 202, "accepted")
	s.Store = db
	dispatchHooks(t, s)
	checkHookReply(t, sendHook(s, endpoint.Path, "second", ""), 200, "cooldown")
	v := readHook(t, s, team)
	if v.Stats["created"] != 1 || v.Stats["unavailable"] != 0 || v.Stats["cooldown"] != 1 {
		t.Fatalf("unexpected recovery for receipt %s: %+v", receipt, v.Stats)
	}
}

func TestWebhookValidationAndLiteralPreview(t *testing.T) {
	s := &Server{Store: NewMemoryStore()}
	team := createHookTeam(t, s, "Validation")
	path := hookAPIPath(team)
	config := readHook(t, s, team).Config
	for _, bad := range []map[string]any{
		{"cooldown_seconds": -1}, {"cooldown_seconds": 86401}, {"enabled": true, "description": " "},
		{"keywords": []string{"line\nbreak"}}, {"keywords": []string{strings.Repeat("a", 257)}},
		{"title": strings.Repeat("a", 401)}, {"priority": "unknown"},
	} {
		data := maps.Clone(config)
		maps.Copy(data, bad)
		request(t, s, "PUT", path, obj(t, data), 422, "")
	}
	raw := "A\x00B"
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	h := configureHook(t, s, team, map[string]any{"keywords": []string{"", encoded, encoded, "  "}})
	preview := as[struct {
		Matched  bool
		Keywords []string
	}](t, request(t, s, "POST", path+"/preview", obj(t, map[string]any{"config": h.Config, "body": raw}), 200, ""))
	if !preview.Matched || len(preview.Keywords) != 1 || preview.Keywords[0] != encoded {
		t.Fatal("binary preview did not use delivery encoding")
	}
	checkHookReply(t, sendHook(s, h.Path, raw, ""), 202, "accepted")
	request(t, s, "GET", h.Path, "", 405, "")
}
