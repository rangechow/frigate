package frigate

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const schedulePath = "/api/work-schedules"

type scheduleResponse struct {
	Schedule   WorkSchedule   `json:"schedule"`
	Work       Work           `json:"work"`
	Occurrence ScheduleRecord `json:"occurrence"`
	scheduleBlocks
}

type scheduleFixture struct {
	*Server
	worker *Scheduler
	at     time.Time
	slot   time.Time
	team   Team
}

func newScheduleFixture(t *testing.T, store Store) *scheduleFixture {
	t.Helper()
	f := &scheduleFixture{Server: &Server{Store: store}, worker: &Scheduler{Store: store}, slot: time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)}
	f.at = f.slot.Add(-time.Minute)
	clock := func() time.Time { return f.at }
	f.Server.scheduleNow, f.worker.scheduleNow = clock, clock
	f.team = createHookTeam(t, f.Server, "reviewers")
	return f
}
func (f *scheduleFixture) draft(once bool) scheduleRequest {
	q := scheduleRequest{Name: "日报", Action: "create_work", Rule: ScheduleRule{Kind: "cron", Timezone: "Asia/Shanghai", Expression: "0 9 * * 1-5"},
		Template: &ScheduleTemplate{Title: "报告 {{scheduled_date}}", Description: "统计至 {{scheduled_at}}", AssigneeType: "team", AssigneeID: f.team.ID, Priority: "high"}}
	if once {
		q.Rule = ScheduleRule{Kind: "once", At: "2026-12-14T09:00:00+08:00", Timezone: "Asia/Shanghai"}
	}
	return q
}

func (f *scheduleFixture) preview(t *testing.T, q scheduleRequest) schedulePreview {
	t.Helper()
	return as[schedulePreview](t, request(t, f.Server, "POST", schedulePath+"/preview-trigger", obj(t, q), 200, ""))
}
func (f *scheduleFixture) create(t *testing.T, q scheduleRequest) scheduleResponse {
	t.Helper()
	q.Preview = f.preview(t, q).Revision
	return as[scheduleResponse](t, request(t, f.Server, "POST", schedulePath, obj(t, q), 201, id()))
}
func (f *scheduleFixture) get(t *testing.T, key string) WorkSchedule {
	t.Helper()
	return as[scheduleResponse](t, request(t, f.Server, "GET", schedulePath+"/"+key, "", 200, "")).Schedule
}
func (f *scheduleFixture) fire(t *testing.T, at time.Time) {
	t.Helper()
	f.at = at
	if err := f.worker.dispatchSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func (f *scheduleFixture) mutate(t *testing.T, fn func(*State)) {
	t.Helper()
	if err := f.Store.Update(context.Background(), func(st *State) error { fn(st); return nil }); err != nil {
		t.Fatal(err)
	}
}
func (f *scheduleFixture) action(t *testing.T, s WorkSchedule, op string) scheduleResponse {
	t.Helper()
	payload := map[string]any{"expected_revision": s.Revision}
	if op == "resume" || op == "run-now" {
		payload["preview_revision"] = f.preview(t, scheduleRequest{Operation: op, ID: s.ID, Revision: s.Revision}).Revision
	}
	return as[scheduleResponse](t, request(t, f.Server, "POST", schedulePath+"/"+s.ID+"/"+op, obj(t, payload), 201, id()))
}

func TestScheduleOnceAndIdempotency(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	draft := f.draft(true)
	p := f.preview(t, draft)
	if len(p.Times) != 1 || !p.Times[0].Equal(f.slot) || p.First.Title != "报告 2026-12-14" || p.Targets[0].AgentID != f.team.Leader {
		t.Fatalf("preview %+v", p)
	}
	draft.Preview = p.Revision
	raw := obj(t, draft)
	key := id()
	saved := request(t, f.Server, "POST", schedulePath, raw, 201, key)
	if again := request(t, f.Server, "POST", schedulePath, raw, 201, key); string(again) != string(saved) {
		t.Fatal("replay differs")
	}
	s := as[scheduleResponse](t, saved).Schedule
	request(t, f.Server, "POST", schedulePath+"/", raw, 201, key)
	request(t, f.Server, "POST", schedulePath+"/preview-trigger/", raw, 200, "")
	request(t, f.Server, "POST", schedulePath, raw, 422, "")
	request(t, f.Server, "POST", schedulePath, strings.ReplaceAll(raw, "日报", "周报"), 409, key)
	request(t, f.Server, "POST", "/api/teams/"+f.team.ID+"/archive", obj(t, map[string]int{"expected_revision": f.team.Revision}), 409, "")
	f.fire(t, f.slot.Add(-time.Second))
	f.mutate(t, func(st *State) {
		if len(st.Schedules) != 1 || len(st.Works)+len(st.Runs)+st.Number != 0 {
			t.Fatal("early or duplicate work")
		}
	})
	at := f.slot.Add(3 * time.Minute)
	f.fire(t, at)
	f.fire(t, at.Add(time.Hour))
	f.mutate(t, func(st *State) {
		if len(st.Works) != 1 || len(st.Runs) != 1 || len(st.Bindings) != 1 || st.Number != 1 {
			t.Fatal("incorrect fan-out")
		}
		item := st.Schedules[s.ID]
		if item.Status != "finished" || item.Last.Outcome != "created" || item.Next != nil {
			t.Fatalf("bad terminal %+v", item)
		}
		w, r := st.Works[item.Last.WorkID], st.Runs[item.Last.RunID]
		if w.Description != "统计至 2026-12-14T09:00:00+08:00" || w.Status != "todo" || w.Priority != "high" || w.Schedule.OccurrenceID != item.Last.ID || !w.Schedule.DispatchedAt.Equal(at) || r.Status != "queued" || r.AgentID != f.team.Leader || r.Trigger != "assignment" || r.Actor != "shared" || r.AuthScope != "user" {
			t.Fatalf("wrong dispatch %+v %+v", w, r)
		}
	})
	log := as[ScheduleHistoryPage](t, request(t, f.Server, "GET", schedulePath+"/"+s.ID+"/occurrences", "", 200, ""))
	if len(log.Items) != 1 || log.Items[0].RunStatus != "queued" || log.Items[0].Identifier != "FRG-1" {
		t.Fatal(log)
	}
}

func TestSchedulePeriodicAndStrict(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	q := f.draft(false)
	p := f.preview(t, q)
	if p.WeekCount != 5 || len(p.Times) != 5 {
		t.Fatal(p)
	}
	s := f.create(t, q).Schedule
	var original string
	f.fire(t, f.slot)
	f.mutate(t, func(st *State) {
		first := st.Schedules[s.ID].Last
		original = first.WorkID
		r := st.Runs[first.RunID]
		r.Status = "completed"
		st.Runs[r.ID] = r
		w := st.Works[original]
		w.Status = "in_review"
		st.Works[w.ID] = w
		d := st.Drafts[f.team.Leader]
		d = changeSpec(d, Spec{Identity: Identity{Name: "Updated"}})
		st.Drafts[d.AgentID] = d
		if _, err := publish(st, d.AgentID, d.Revision); err != nil {
			t.Fatal(err)
		}
	})
	day := 24 * time.Hour
	f.fire(t, f.slot.Add(day))
	item := f.get(t, s.ID)
	if item.Last.WorkID == original || item.Totals.Created != 2 {
		t.Fatalf("did not create independent work %+v", item)
	}
	var child Run
	f.mutate(t, func(st *State) {
		if st.Runs[item.Last.RunID].VersionNo != 2 || st.Versions[st.Bindings[st.Works[original].Binding].Versions[f.team.Leader]].Number != 1 {
			t.Fatal("version drift")
		}
		r := st.Runs[item.Last.RunID]
		r.Status = "completed"
		st.Runs[r.ID] = r
		w := Work{ID: id(), Parent: item.Last.WorkID, Status: "cancelled"}
		st.Works[w.ID] = w
		child = Run{ID: id(), Status: "running", Observation: "unknown", WorkID: w.ID}
		st.Runs[child.ID] = child
	})
	f.fire(t, f.slot.Add(2*day))
	if got := f.get(t, s.ID); got.Last.Outcome != "skipped" || got.Last.BlockingRuns[0] != child.ID {
		t.Fatal(got)
	}
	f.mutate(t, func(st *State) {
		delete(st.Runs, child.ID)
		w := st.Works[original]
		w.Archived = true
		st.Works[original] = w
	})
	q.Operation, q.Revision, q.ID, q.Overlap = "update", s.Revision, s.ID, "skip_unfinished"
	proof := f.preview(t, q)
	if len(proof.Works) != 2 {
		t.Fatal("missing archived or pending blocker")
	}
	q.Preview = proof.Revision
	request(t, f.Server, "PUT", schedulePath+"/"+s.ID, obj(t, q), 200, id())
	request(t, f.Server, "PUT", schedulePath+"/"+s.ID, obj(t, q), 409, id())
	f.fire(t, f.slot.Add(3*day))
	if got := f.get(t, s.ID); got.Last.Outcome != "skipped" || len(got.Last.BlockingWorks) != 2 {
		t.Fatal(got)
	}
	f.mutate(t, func(st *State) {
		for k, w := range st.Works {
			w.Status = "done"
			st.Works[k] = w
		}
		st.Runs["unrelated"] = Run{ID: "unrelated", Status: "running", TeamID: f.team.ID}
	})
	f.fire(t, f.slot.Add(4*day))
	if got := f.get(t, s.ID); got.Totals.Created != 3 || got.Totals.Skipped != 2 || got.Next.Weekday() != time.Monday {
		t.Fatalf("Fri wrong: %+v", got)
	}
}

func TestScheduleQuickStartAndExclusiveFollowUp(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	draft := f.draft(true)
	draft.Initial, draft.Template = draft.Template, nil
	draft.Initial.Title = "报价"
	draft.Initial.Description = "先保存"
	draft.Action, draft.Instruction = "follow_up", "检查 {{scheduled_date}}"
	q := draft
	q.Preview = f.preview(t, draft).Revision
	q.Instruction = "篡改"
	request(t, f.Server, "POST", schedulePath, obj(t, q), 409, id())
	got := f.create(t, draft)
	w := got.Work
	if w.ID == "" || got.Schedule.WorkID != w.ID || w.Identifier != "FRG-1" || w.Status != "todo" {
		t.Fatal(got)
	}
	f.mutate(t, func(st *State) {
		if len(st.Runs)+len(st.Bindings) != 0 {
			t.Fatal("quick assignment started")
		}
	})
	request(t, f.Server, "PUT", "/api/works/"+w.ID, `{"description":"updated","expected_revision":1}`, 200, id())
	f.fire(t, f.slot)
	f.mutate(t, func(st *State) {
		s := st.Schedules[got.Schedule.ID]
		if len(st.Works) != 1 || len(st.Runs) != 1 || s.Last.Outcome != "followed_up" || s.Last.WorkID != w.ID {
			t.Fatal("wrong follow-up", s)
		}
		r := st.Runs[s.Last.RunID]
		if r.Triggers[0].Content != "检查 2026-12-14" || makeInput(st, r).Work.Description != "updated" {
			t.Fatal("stale context")
		}
	})
	follow := scheduleRequest{Action: "follow_up", Name: "跟进", Instruction: "更新原表", WorkID: w.ID, WorkRevision: 2, Rule: f.draft(false).Rule}
	request(t, f.Server, "POST", schedulePath+"/preview-trigger", obj(t, follow), 422, "")
	follow.Rule.EndDate = "2026-12-18"
	follow.Preview = f.preview(t, follow).Revision
	raw := obj(t, follow)
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r := httptest.NewRequest("POST", schedulePath, strings.NewReader(raw))
			r.Header.Set("Idempotency-Key", id())
			out := httptest.NewRecorder()
			f.ServeHTTP(out, r)
			results <- out.Code
		}()
	}
	a, b := <-results, <-results
	if a+b != 201+409 || a == b {
		t.Fatalf("simultaneous follow-ups: %d %d", a, b)
	}
}

func TestScheduleControlAndManualReplay(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	s := f.create(t, f.draft(false)).Schedule
	op := scheduleRequest{Operation: "run-now", ID: s.ID, Revision: s.Revision}
	p := f.preview(t, op)
	payload := obj(t, map[string]any{"expected_revision": s.Revision, "preview_revision": p.Revision})
	f.at = f.at.Add(15 * time.Second)
	path := schedulePath + "/" + s.ID + "/run-now"
	key := id()
	first := as[scheduleResponse](t, request(t, f.Server, "POST", path, payload, 201, key))
	request(t, f.Server, "POST", path, payload, 201, key)
	request(t, f.Server, "POST", path, payload, 409, id())
	if !first.Schedule.Next.Equal(f.slot) || first.Occurrence.Mode != "manual" {
		t.Fatal(first)
	}
	f.fire(t, f.slot)
	got := f.get(t, s.ID)
	if got.Totals.Created != 1 || got.Last.Outcome != "skipped" {
		t.Fatal(got)
	}
	paused := f.action(t, got, "pause").Schedule
	f.fire(t, f.slot.Add(24*time.Hour))
	resumed := f.action(t, paused, "resume").Schedule
	if !resumed.Next.Equal(f.slot.Add(48 * time.Hour)) {
		t.Fatal(resumed)
	}
	request(t, f.Server, "POST", schedulePath+"/control", `{"enabled":false,"expected_revision":0}`, 201, id())
	request(t, f.Server, "POST", schedulePath+"/preview-trigger", obj(t, scheduleRequest{Operation: "run-now", ID: s.ID, Revision: resumed.Revision + 1}), 409, "")
	f.fire(t, f.slot.Add(48*time.Hour+time.Minute))
	request(t, f.Server, "POST", schedulePath+"/control", `{"enabled":true,"expected_revision":1}`, 201, id())
	got = f.get(t, s.ID)
	if !got.Next.Equal(f.slot.Add(72*time.Hour)) || got.Totals.Skipped != 1 {
		t.Fatal(got)
	}
	f.action(t, got, "archive")
	if f.get(t, s.ID).Status != "archived" {
		t.Fatal("expected archived plan")
	}
}

func TestScheduleLateBoundaries(t *testing.T) {
	for _, tc := range []struct {
		once bool
		late time.Duration
		want string
	}{{true, time.Hour, "created"}, {true, time.Hour + time.Second, "missed"}, {false, 5 * time.Minute, "created"}, {false, 5*time.Minute + time.Second, "missed"}} {
		t.Run(fmt.Sprint(tc.once, tc.late), func(t *testing.T) {
			f := newScheduleFixture(t, NewMemoryStore())
			s := f.create(t, f.draft(tc.once)).Schedule
			slot := f.slot
			if !tc.once {
				slot = slot.Add(48 * time.Hour)
			}
			f.fire(t, slot.Add(tc.late))
			got := f.get(t, s.ID)
			if got.Last.Outcome != tc.want || !got.Last.ScheduledFor.Equal(slot) || (!tc.once && got.Totals.Missed != 1) || (tc.once && tc.want == "missed" && got.Status != "needs_attention") {
				t.Fatal(got)
			}
		})
	}
}

func TestSchedulePostgresRestart(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable postgres")
	}
	ctx := context.Background()
	open := func() *Postgres {
		db, err := OpenPostgres(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	f := newScheduleFixture(t, db)
	s := f.create(t, f.draft(true)).Schedule
	db.Close()
	db = open()
	f.Store, f.worker.Store = db, db
	f.fire(t, f.slot)
	db.Close()
	db = open()
	defer db.Close()
	f.Store, f.worker.Store = db, db
	f.fire(t, f.slot.Add(time.Minute))
	got := f.get(t, s.ID)
	log := as[ScheduleHistoryPage](t, request(t, f.Server, "GET", schedulePath+"/"+s.ID+"/occurrences", "", 200, ""))
	if got.Status != "finished" || len(log.Items) != 1 || got.Last.RunID != log.Items[0].RunID || log.Items[0].RunStatus != "queued" {
		t.Fatal(got, log)
	}
}

func TestScheduleBackpressureAndIsolation(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	s := f.create(t, f.draft(false)).Schedule
	f.mutate(t, func(st *State) {
		for i := 0; i < scheduleQueueLimit; i++ {
			key := id()
			st.Runs[key] = Run{ID: key, Status: "queued", WorkID: id(), Schedule: &ScheduleOrigin{ScheduleID: id()}}
		}
	})
	at := f.slot.Add(48 * time.Hour)
	f.fire(t, at)
	got := f.get(t, s.ID)
	if got.Totals.Missed != 1 || got.RetryAt == nil || !got.Next.Equal(at) || !got.Through.Equal(at.Add(-24*time.Hour)) {
		t.Fatal(got)
	}
	f.fire(t, at.Add(3*time.Second))
	f.mutate(t, func(st *State) { st.Runs = map[string]Run{} })
	f.fire(t, at.Add(6*time.Second))
	got = f.get(t, s.ID)
	if got.Totals.Created != 1 || got.Totals.Missed != 1 || got.RetryAt != nil || !got.Through.Equal(at) {
		t.Fatal(got)
	}
	// A revoked target must not block other schedules or consume a Work number.
	f = newScheduleFixture(t, NewMemoryStore())
	bad := f.create(t, f.draft(true)).Schedule
	f.team = createHookTeam(t, f.Server, "Other")
	ok := f.create(t, f.draft(true)).Schedule
	f.mutate(t, func(st *State) { delete(st.Teams, bad.AssigneeID) })
	f.fire(t, f.slot)
	if b := f.get(t, bad.ID); b.Status != "needs_attention" || b.Last.Outcome != "failed" {
		t.Fatal(b)
	}
	if a := f.get(t, ok.ID); a.Last.Identifier != "FRG-1" || a.Status != "finished" {
		t.Fatal(a)
	}
}

func TestSchedulePreviewCannotDrift(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	q := f.draft(false)
	q.Preview = f.preview(t, q).Revision
	f.at = f.slot
	request(t, f.Server, "POST", schedulePath, obj(t, q), 409, id())
	f.at = f.slot.Add(-time.Second)
	q.Template.Description = "changed"
	request(t, f.Server, "POST", schedulePath, obj(t, q), 409, id())
	q.Preview = f.preview(t, q).Revision
	f.mutate(t, func(st *State) {
		d := st.Drafts[f.team.Leader]
		d.Spec.Instructions = "新版"
		st.Drafts[d.AgentID] = changeSpec(d, d.Spec)
		if _, err := publish(st, d.AgentID, d.Revision+1); err != nil {
			t.Fatal(err)
		}
	})
	request(t, f.Server, "POST", schedulePath, obj(t, q), 409, id())
	request(t, f.Server, "POST", schedulePath+"/preview-trigger", strings.Replace(obj(t, q), `"title":`, `"suppress_run":true,"title":`, 1), 422, "")
	f.mutate(t, func(st *State) {
		if len(st.Schedules)+st.Number != 0 {
			t.Fatal("unconfirmed plan persisted")
		}
	})
}

func TestScheduleV2ManagedAccessAndRealDispatch(t *testing.T) {
	server, worker := v2Test(t)
	f := &scheduleFixture{Server: server, worker: worker, slot: time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)}
	f.at = f.slot.Add(-time.Minute)
	f.Server.scheduleNow = func() time.Time { return f.at }
	f.worker.scheduleNow = f.Server.scheduleNow
	f.team = createHookTeam(t, server, "Scheduled V2")
	admin := settingsClient{server: server}
	admin.session = admin.call(t, "POST", "auth/login", `{"password":"local-test-only"}`, 200).Result().Cookies()[0]
	q := f.draft(true)
	q.Template.Description = "private-template"
	request(t, server, "POST", schedulePath+"/preview-trigger", obj(t, q), 403, "")
	f.mutate(t, func(st *State) {
		e := st.Settings.Environments["dev"]
		e.Scope = "admin"
		st.Settings.Environments["dev"] = e
	})
	admin.call(t, "POST", "work-schedules/preview-trigger", obj(t, q), 422)
	f.mutate(t, func(st *State) {
		e := st.Settings.Environments["dev"]
		e.Scope = "all"
		st.Settings.Environments["dev"] = e
	})
	q.Preview = as[schedulePreview](t, admin.call(t, "POST", "work-schedules/preview-trigger", obj(t, q), 200).Body.Bytes()).Revision
	created := as[scheduleResponse](t, admin.call(t, "POST", "work-schedules", obj(t, q), 201, "Idempotency-Key", "private").Body.Bytes()).Schedule
	request(t, server, "POST", schedulePath, obj(t, q), 403, "private")
	for _, path := range []string{schedulePath, schedulePath + "/" + created.ID, schedulePath + "/" + created.ID + "/changes"} {
		if strings.Contains(string(request(t, server, "GET", path, "", 200, "")), "private-template") {
			t.Fatalf("private snapshot in %s", path)
		}
	}
	f.at = f.slot
	startTestScheduler(t, worker)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		s := f.get(t, created.ID)
		if s.Last != nil && s.Last.RunID != "" {
			r := pollRun(t, server, s.Last.RunID, func(r Run) bool { return !active(r) })
			if r.Protocol != 2 || r.Status != "completed" || r.Actor != "shared" || r.AuthScope != "user" || r.Input == nil || r.Input.Work.Schedule == nil || r.Input.Work.Schedule.ScheduleID != s.ID {
				t.Fatalf("unexpected scheduled v2 run: %+v", r)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("schedule did not reach normal execution queue")
}

func TestScheduleDuplicateSlotDoesNotStarveBatch(t *testing.T) {
	f := newScheduleFixture(t, NewMemoryStore())
	affected := f.create(t, f.draft(true)).Schedule
	unaffected := f.create(t, f.draft(true)).Schedule
	f.mutate(t, func(st *State) {
		duplicate := scheduleOccurrence(affected, f.slot, f.slot)
		duplicate.Outcome = "created"
		st.ScheduleRecords = append(st.ScheduleRecords, duplicate)
	})
	f.fire(t, f.slot)
	f.fire(t, f.slot.Add(time.Second))
	a, b := f.get(t, affected.ID), f.get(t, unaffected.ID)
	if a.Status != "needs_attention" || b.Status != "finished" || b.Last.Identifier != "FRG-1" {
		t.Fatal(a, b)
	}
}
