package frigate

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func followUpWork(t *testing.T, st *State) Work {
	t.Helper()
	st.Principal = principalFor("shared", "user")
	a, err := createAgent(st, Spec{Identity: Identity{Name: "Tester"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = publish(st, a.ID, 1); err != nil {
		t.Fatal(err)
	}
	title, kind := "Current work", "agent"
	res, err := workWrite(st, "", WorkWrite{Title: &title, AssigneeType: &kind, AssigneeID: &a.ID, Suppress: true}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return res.(map[string]any)["entity"].(Work)
}

func planFollowUp(t *testing.T, st *State, w Work, once bool) WorkSchedule {
	t.Helper()
	target, _, err := followUpTarget(st, w)
	if err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	rule := ScheduleRule{Kind: "cron", Timezone: "Asia/Shanghai", Expression: "0 9 * * *", EndDate: "2026-12-18"}
	if once {
		rule = ScheduleRule{Kind: "once", Timezone: "Asia/Shanghai", At: "2026-12-14T09:00:00+08:00"}
	}
	s := WorkSchedule{ID: id(), Name: "报价", Action: "follow_up", Status: "active", Rule: rule, Revision: 1, WorkID: w.ID, Instruction: "核对 {{scheduled_date}} 报价", Next: &date, Target: target}
	st.Schedules[s.ID] = s
	return s
}

func dueFollowUp(t *testing.T, st *State, s WorkSchedule) Run {
	t.Helper()
	processSchedule(st, indexSchedules(st), s, *s.Next)
	r := st.Schedules[s.ID].Last
	if r == nil || r.Outcome != "followed_up" || r.RunID == "" {
		t.Fatalf("missing scheduled run: %+v", r)
	}
	return st.Runs[r.RunID]
}

func TestFollowUpBindingAndPreview(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	leader := w.AssigneeID
	team := Team{ID: id(), Name: "供应商调研", Leader: leader, Members: []Member{{AgentID: leader}}}
	st.Teams[team.ID] = team
	w.AssigneeType, w.AssigneeID = "team", team.ID
	w.Webhook = &WebhookInput{TeamID: team.ID, Body: "untrusted", ReceiptID: id()}
	st.Works[w.ID] = w
	s := planFollowUp(t, st, w, false)
	if w.Binding != "" || len(st.Runs) != 0 || len(st.Bindings) != 0 {
		t.Fatal("preview froze a binding")
	}
	if _, err := writeComment(st, w, CommentWrite{Kind: "note", Content: "private note"}, nil, false); err != nil {
		t.Fatal(err)
	}
	rows := worksPage(st, url.Values{"source": {"webhook"}, "has_follow_up": {"true"}}, func(w Work) bool { return true }).(map[string]any)["items"].([]Work)
	if len(rows) != 1 || rows[0].Webhook == nil || rows[0].FollowUp == nil || rows[0].FollowUp.ID != s.ID || st.Works[w.ID].FollowUp != nil {
		t.Fatalf("wrong work projection: %+v", rows)
	}
	title := "Updated before the scheduled time"
	if _, err := workWrite(st, w.ID, WorkWrite{Title: &title, Revision: w.Revision}, nil, false); err != nil {
		t.Fatal(err)
	}
	first := dueFollowUp(t, st, st.Schedules[s.ID])
	in := makeInput(st, first)
	if in.Work.Title != title || len(in.Comments) != 0 || len(st.Comments) != 1 || in.Work.Webhook.Body != "untrusted" || !strings.Contains(in.Protocol, "untrusted") || in.Message != "核对 2026-12-14 报价" {
		t.Fatalf("follow-up input: %+v", in)
	}
	if first.Triggers[0].OccurrenceID != first.Schedule.OccurrenceID || first.Binding == "" || st.Schedules[s.ID].Target.Binding != first.Binding || first.Fresh || !first.Leader {
		t.Fatal("first binding not pinned")
	}
	first.Status = "completed"
	first.Session = "same-session"
	st.Runs[first.ID] = first
	d := st.Drafts[leader]
	d.Spec.Instructions = "new release"
	st.Drafts[leader] = d
	if _, err := publish(st, leader, d.Revision); err != nil {
		t.Fatal(err)
	}
	other, _ := createAgent(st, Spec{Identity: Identity{Name: "new leader"}})
	if _, err := publish(st, other.ID, 1); err != nil {
		t.Fatal(err)
	}
	team.Leader = other.ID
	team.Members = append(team.Members, Member{AgentID: other.ID})
	st.Teams[team.ID] = team
	next := dueFollowUp(t, st, st.Schedules[s.ID])
	in = makeInput(st, next)
	if next.AgentID != leader || next.VersionID != first.VersionID || in.Session != first.Session || next.Schedule.OccurrenceID == first.Schedule.OccurrenceID || in.Message != "核对 2026-12-15 报价" || len(st.Works) != 1 || len(st.Runs) != 2 {
		t.Fatal("version, occurrence, or session continuity lost")
	}
}

func TestFollowUpAndCreatingPlanHaveIndependentLifecycles(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	origin := WorkSchedule{ID: id(), Status: "active", Action: "create_work"}
	st.Schedules[origin.ID] = origin
	w.Schedule = &ScheduleOrigin{ScheduleID: origin.ID, Action: origin.Action}
	st.Works[w.ID] = w
	s := planFollowUp(t, st, w, true)
	if b := indexSchedules(st).blocks(st, origin); len(b.Runs) != 0 {
		t.Fatal("future follow-up blocked a new occurrence")
	}
	r := dueFollowUp(t, st, s)
	if b := indexSchedules(st).blocks(st, origin); len(b.Runs) != 1 || b.Runs[0].ID != r.ID {
		t.Fatal("queued follow-up did not count as an active run in source work tree")
	}
	if st.Schedules[s.ID].Status != "finished" || validateFollowUpRun(st, r) != nil {
		t.Fatal("last occurrence cannot be claimed")
	}
	done := "done"
	if _, err := workWrite(st, w.ID, WorkWrite{Revision: w.Revision, Status: &done}, nil, false); err != nil {
		t.Fatal(err)
	}
	if st.Schedules[origin.ID].Status != "active" || st.Schedules[s.ID].Status != "finished" || st.Runs[r.ID].Reason != "follow_up_invalidated" {
		t.Fatal("closing a Work changed the source plan or revived a completed follow-up")
	}
	rows := worksPage(st, url.Values{"source": {"scheduled"}, "schedule_id": {origin.ID}}, func(Work) bool { return true }).(map[string]any)["items"].([]Work)
	if len(rows) != 1 || rows[0].FollowUp != nil || rows[0].Schedule.ScheduleID != origin.ID {
		t.Fatal("follow-up altered source")
	}
}

func TestFollowUpFailedAssignmentLeavesNoBinding(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	s := planFollowUp(t, st, w, false)
	target, err := validateFollowUp(st, s)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a failure after enqueue creates the initial binding.
	delete(st.Versions, target.VersionID)
	if _, err := enqueueFollowUp(st, &s, target, ScheduleOrigin{}, "follow"); err == nil || len(st.Bindings) != 0 || len(st.Pins) != 0 || len(st.Runs) != 0 || st.Works[w.ID].Binding != "" {
		t.Fatal("partial first assignment committed")
	}
}

func TestFollowUpManualAssignmentAndAuthorization(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	s := planFollowUp(t, st, w, true)
	if _, err := writeComment(st, w, CommentWrite{Content: "start now"}, nil, false); err != nil {
		t.Fatal(err)
	}
	w = st.Works[w.ID]
	if st.Schedules[s.ID].Status != "paused" || w.Binding == "" || len(st.Runs) != 1 {
		t.Fatal("manual assignment did not pause first scheduled start")
	}
	if _, err := validateFollowUp(st, s); err == nil {
		t.Fatal("stale binding permitted")
	}
	original := st.Bindings[w.Binding]
	for _, actor := range []string{"admin", "gateway:someone", ""} {
		other := original
		other.Actor = actor
		st.Bindings[w.Binding] = other
		if _, _, err := followUpTarget(st, w); err == nil {
			t.Fatalf("unauthorized owner %q permitted", actor)
		}
		child := Work{ID: id(), Parent: w.ID, AssigneeID: w.AssigneeID, AssigneeType: "agent", Status: "todo"}
		if _, _, err := followUpTarget(st, child); err == nil {
			t.Fatalf("inherited unauthorized owner %q permitted", actor)
		}
	}
	delete(st.Bindings, w.Binding)
	if _, _, err := followUpTarget(st, w); err == nil {
		t.Fatal("missing binding silently replaced")
	}
}

func TestFollowUpNotMergedAndWithdrawnOnChange(t *testing.T) {
	for _, test := range []struct{ change, planned string }{
		{"done", "finished"}, {"cancelled", "finished"}, {"backlog", "paused"}, {"in_review", "paused"}, {"directory", "paused"}, {"reassign", "paused"},
	} {
		t.Run(test.change, func(t *testing.T) {
			st := newState()
			w := followUpWork(t, st)
			s := planFollowUp(t, st, w, false)
			r := dueFollowUp(t, st, s)
			w = st.Works[w.ID]
			comment, err := writeComment(st, w, CommentWrite{Content: "manual request"}, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			manual := comment.(map[string]any)["trigger_result"].([]Target)[0].RunID
			if manual == r.ID || manual == "" || len(st.Runs) != 2 {
				t.Fatal("comment merged into scheduled request")
			}
			q := WorkWrite{Revision: w.Revision, Suppress: true}
			switch test.change {
			case "directory":
				q.Directory = &test.change
			case "reassign":
				newOwner := followUpWork(t, st)
				q.AssigneeID = &newOwner.AssigneeID
			default:
				q.Status = &test.change
			}
			p, err := workWrite(st, w.ID, q, nil, true)
			if err != nil || len(p.(map[string]any)["follow_ups"].([]FollowUpRef)) != 1 {
				t.Fatalf("missing follow-up warning: %v", err)
			}
			if _, err := workWrite(st, w.ID, q, nil, false); err != nil {
				t.Fatal(err)
			}
			if st.Schedules[s.ID].Status != test.planned || st.Runs[manual].Status != "queued" || st.Runs[r.ID].Reason != "follow_up_invalidated" || st.Runs[r.ID].Status != "cancelled" {
				t.Fatal("wrong plan state, lost comment or stale follow-up")
			}
			todo := "todo"
			if _, err := workWrite(st, w.ID, WorkWrite{Status: &todo, Revision: st.Works[w.ID].Revision}, nil, false); err != nil {
				t.Fatal(err)
			}
			if _, err := retryRun(st, st.Runs[r.ID]); err == nil || st.Schedules[s.ID].Status != test.planned {
				t.Fatal("withdrawn request revived")
			}
		})
	}
}

func TestFollowUpSubtreePreviewAndStop(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	child := followUpWork(t, st)
	child.Parent = w.ID
	st.Works[child.ID] = child
	outside := planFollowUp(t, st, followUpWork(t, st), false)
	parentPlan := planFollowUp(t, st, w, false)
	inspect := func() map[string]any {
		result, err := cancelWorks(st, w, cancelWrite{Scope: "subtree", Dry: true})
		if err != nil {
			t.Fatal(err)
		}
		return result.(map[string]any)
	}
	old := inspect()
	childPlan := planFollowUp(t, st, child, true)
	stop := cancelWrite{Scope: "subtree", Preview: old["preview_revision"].(string), Revision: w.Revision}
	if _, err := cancelWorks(st, w, stop); err == nil {
		t.Fatal("stale preview accepted")
	}
	fresh := inspect()
	if len(fresh["runs"].([]Run)) != 0 || len(fresh["follow_ups"].([]FollowUpRef)) != 2 {
		t.Fatal("empty queue concealed future work")
	}
	stop.Preview = fresh["preview_revision"].(string)
	if _, err := cancelWorks(st, w, stop); err != nil {
		t.Fatal(err)
	}
	if st.Schedules[parentPlan.ID].Status != "paused" || st.Schedules[childPlan.ID].Status != "paused" || st.Schedules[outside.ID].Status != "active" {
		t.Fatal("unexpected cancellation scope")
	}
	w = st.Works[w.ID]
	stop.SetStatus = true
	stop.Preview = inspect()["preview_revision"].(string)
	stop.Revision = w.Revision
	if _, err := cancelWorks(st, w, stop); err != nil {
		t.Fatal(err)
	}
	if st.Schedules[parentPlan.ID].Status != "finished" || st.Schedules[childPlan.ID].Status != "finished" || st.Schedules[outside.ID].Status != "active" {
		t.Fatal("paused plan restored after close")
	}
}

func TestFollowUpBusyChildAndArchive(t *testing.T) {
	for _, once := range []bool{true, false} {
		st := newState()
		w := followUpWork(t, st)
		s := planFollowUp(t, st, w, once)
		child := followUpWork(t, st)
		child.Parent = w.ID
		st.Works[child.ID] = child
		st.Runs["unknown"] = Run{ID: "unknown", WorkID: child.ID, Status: "running", Observation: "unknown"}
		processSchedule(st, indexSchedules(st), s, *s.Next)
		got := st.Schedules[s.ID]
		if got.Last.Outcome != "skipped" || len(got.Last.BlockingRuns) != 1 || len(st.Runs) != 1 || (got.Status == "needs_attention") != once {
			t.Fatalf("unexpected busy handling: %+v", got)
		}
		for _, op := range []string{"archive", "restore"} {
			if _, err := workAPI(st, "POST", []string{"works", w.ID, op}, nil, []byte(obj(t, map[string]int{"expected_revision": st.Works[w.ID].Revision}))); err != nil {
				t.Fatal(err)
			}
		}
		if st.Schedules[s.ID].Status != "finished" {
			t.Fatal("archive/restore revived follow-up")
		}
	}
}

func TestFollowUpClaimRecovery(t *testing.T) {
	ctx := context.Background()
	db := NewMemoryStore()
	var r Run
	if err := db.Update(ctx, func(st *State) error {
		w := followUpWork(t, st)
		s := planFollowUp(t, st, w, true)
		r = dueFollowUp(t, st, s)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q := Scheduler{Store: lostWebhookCommit{db}}
	if err := q.step(ctx); err == nil {
		t.Fatal("expected missing commit acknowledgement")
	}
	q.Store = db
	if err := q.step(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.View(ctx, func(st *State) error {
		if len(st.Runs) != 1 || st.Runs[r.ID].Observation != "unknown" || !active(st.Runs[r.ID]) {
			t.Fatal("unconfirmed claim not tracked")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFollowUpBeforeClaimAndAfterStop(t *testing.T) {
	for _, invalid := range []bool{true, false} {
		server, q := v2Test(t)
		ctx := context.Background()
		var s WorkSchedule
		var r Run
		if err := server.Store.Update(ctx, func(st *State) error {
			q.Deployment.Prepare(st)
			w := followUpWork(t, st)
			s = planFollowUp(t, st, w, true)
			r = dueFollowUp(t, st, s)
			if invalid {
				env := st.Settings.Environments["dev"]
				env.Scope = "admin"
				st.Settings.Environments["dev"] = env
			} else {
				stopExecution(st, &r, st.Principal.ID)
				st.Runs[r.ID] = r
				next, err := retryRun(st, r)
				if err != nil {
					return err
				}
				if next.RetryOf != r.ID || next.Schedule.OccurrenceID != r.Schedule.OccurrenceID || next.FollowUp == nil {
					t.Fatal("retry lost occurrence")
				}
				r = next
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		q.scheduleNow = func() time.Time { return *s.Next }
		if err := q.step(ctx); err != nil {
			t.Fatal(err)
		}
		q.workers.Wait()
		if err := server.Store.View(ctx, func(st *State) error {
			claimed := st.Runs[r.ID]
			if invalid {
				if claimed.Dispatched != nil || claimed.Reason != "follow_up_invalidated" || claimed.Status != "cancelled" {
					t.Fatalf("revoked environment still dispatched: %+v", claimed)
				}
			} else if claimed.Status != "completed" || claimed.Plan.Task.Triggers[0].Content != "核对 2026-12-14 报价" {
				t.Fatal("stopping a single run made its explicit retry undeliverable")
			}
			if st.Schedules[s.ID].Status != "finished" {
				t.Fatal("terminal plan was reopened")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFollowUpStaleWorkPreview(t *testing.T) {
	st := newState()
	w := followUpWork(t, st)
	status := "in_review"
	input := WorkWrite{Status: &status, Revision: w.Revision}
	p, err := workWrite(st, w.ID, input, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	input.Preview = p.(map[string]any)["preview_revision"].(string)
	s := planFollowUp(t, st, w, false)
	if _, err = workWrite(st, w.ID, input, nil, false); err == nil || st.Schedules[s.ID].Status != "active" {
		t.Fatal("old status confirmation cancelled a newer schedule")
	}
}

func TestFollowUpLaunchers(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			var q *Scheduler
			var server *Server
			if protocol == "v2" {
				server, q = v2Test(t)
			} else {
				node, err := exec.LookPath("node")
				if err != nil {
					t.Skip("node is required")
				}
				fixture, err := filepath.Abs("../../scripts/test-executor.mjs")
				if err != nil {
					t.Fatal(err)
				}
				server = &Server{Store: NewMemoryStore()}
				q = &Scheduler{Store: server.Store, Executor: CommandExecutor{Command: node, Args: []string{fixture}}}
			}
			ctx := context.Background()
			var s WorkSchedule
			var session string
			stamp := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
			q.scheduleNow = func() time.Time { return stamp }
			if err := q.Store.Update(ctx, func(st *State) error {
				q.Deployment.Prepare(st)
				w := followUpWork(t, st)
				s = planFollowUp(t, st, w, false)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for n := range 2 {
				if err := q.step(ctx); err != nil {
					t.Fatal(err)
				}
				var runID string
				if err := q.Store.View(ctx, func(st *State) error {
					item := st.Schedules[s.ID].Last
					if item == nil || item.Outcome != "followed_up" {
						t.Fatalf("no follow-up: %+v", item)
					}
					runID = item.RunID
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := q.step(ctx); err != nil {
					t.Fatal(err)
				}
				q.workers.Wait()
				r := pollRun(t, server, runID, func(r Run) bool { return !active(r) || r.Observation == "unknown" })
				want := "核对 " + stamp.Format(time.DateOnly) + " 报价"
				if r.Status != "completed" || r.Actual != nil && r.Actual.Resumed != (n == 1) || r.Session == "" || n == 1 && r.Session != session || r.WorkID != s.WorkID {
					t.Fatalf("missing session or work: %+v", r)
				}
				if protocol == "v1" && (r.Input.Message != want || !strings.Contains(r.Result, want)) {
					t.Fatalf("v1 did not receive instruction: %v", r.Input)
				}
				if protocol == "v2" && (r.Actual == nil || len(r.Plan.Task.Triggers) != 1 || r.Plan.Task.Triggers[0].Content != want || !strings.Contains(r.Input.Protocol, "frigate_list_comments")) {
					t.Fatalf("v2 follow-up missing: %+v", r.Plan)
				}
				session = r.Session
				stamp = stamp.AddDate(0, 0, 1)
			}
		})
	}
}
