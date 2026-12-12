package frigate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

// TestScheduleLoad measures admission into the persistent queue independently
// of any model or worker. Opt in with FRIGATE_SCHEDULE_LOAD=1. If provided,
// FRIGATE_TEST_DATABASE_URL must point to a dedicated empty disposable DB.
func TestScheduleLoad(t *testing.T) {
	if os.Getenv("FRIGATE_SCHEDULE_LOAD") != "1" {
		t.Skip("set FRIGATE_SCHEDULE_LOAD=1 to benchmark scheduled dispatch")
	}
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	var db *sql.DB
	if dsn != "" {
		var err error
		db, err = sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var used bool
		if err := db.QueryRow(`SELECT EXISTS(SELECT FROM pg_catalog.pg_tables WHERE schemaname NOT IN ('pg_catalog','information_schema'))`).Scan(&used); err != nil {
			t.Fatal(err)
		}
		if used {
			t.Fatal("schedule load test requires a separate, empty disposable database")
		}
	}
	for _, days := range []int{0, 30} {
		t.Run(fmt.Sprintf("%dd", days), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			var store Store
			if db == nil {
				store = NewMemoryStore()
			} else {
				// No truncation or reuse: each sample gets a new schema.
				schema := "schedule_load_" + strings.ReplaceAll(id(), "-", "")
				if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+pq.QuoteIdentifier(schema)); err != nil {
					t.Fatal(err)
				}
				address := dsn + " search_path=" + schema
				if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
					u, err := url.Parse(dsn)
					if err != nil {
						t.Fatal(err)
					}
					q := u.Query()
					q.Set("search_path", schema)
					u.RawQuery = q.Encode()
					address = u.String()
				}
				pg, err := OpenPostgres(ctx, address)
				if err != nil {
					t.Fatal(err)
				}
				defer pg.Close()
				store = pg
			}
			checkScheduleLoad(t, ctx, store, days)
		})
	}
}

const loadPlanCount = 100

// Generate closed daily reports through the same path used for an actual
// dispatch. Include a binding, retained run input and occurrence for each.
func seedScheduleLoad(st *State, agentID string, slot time.Time, days int) error {
	rule := ScheduleRule{Kind: "cron", Timezone: "Asia/Shanghai", Expression: "0 9 * * *"}
	cal, err := parseScheduleRule(rule)
	if err != nil {
		return err
	}
	idx := indexSchedules(st)
	for i := 0; i < loadPlanCount; i++ {
		name := fmt.Sprintf("构建日报 %03d", i)
		item := WorkSchedule{ID: id(), Name: name, Action: "create_work", Status: "active", Overlap: "skip_active",
			AssigneeID: agentID, AssigneeType: "agent", Rule: rule, Next: &slot,
			Created: slot.AddDate(0, 0, -days).Add(-time.Hour),
			Template: &ScheduleTemplate{Title: name + " {{scheduled_date}}", Description: "汇总截至 {{scheduled_at}} 的构建结果。",
				AssigneeType: "agent", AssigneeID: agentID}}
		saveSchedule(st, item, "创建", item.Created)
		item = st.Schedules[item.ID]
		for d := days; d > 0; d-- {
			planned := slot.AddDate(0, 0, -d)
			rec := scheduleOccurrence(item, planned, planned)
			if err := fireSchedule(st, idx, &item, cal, &rec); err != nil {
				return err
			}
			recordOccurrence(st, &item, rec)
			w, r := st.Works[rec.WorkID], st.Runs[rec.RunID]
			end := planned.Add(time.Minute)
			w.Created, w.Updated = planned, planned
			snapshot := w
			r.Input = &RunInput{RunID: r.ID, Purpose: r.Purpose, AgentID: agentID, Work: &snapshot, Config: r.Config, Versions: st.Bindings[r.Binding].Versions}
			w.Status, w.Updated = "done", end
			r.Created, r.Started, r.Ended, r.Status = planned, &planned, &end, "completed"
			st.Works[w.ID], st.Runs[r.ID] = w, r
		}
	}
	return nil
}

// Measure from due instant until Store.Update commits, including lock waits.
// Avoid an extra read of the entire workspace between timed batches.
type scheduleLoadStore struct {
	Store
	start         time.Time
	latencies, tx []time.Duration
}

func (s *scheduleLoadStore) Update(ctx context.Context, fn func(*State) error) error {
	start := time.Now()
	count := 0
	err := s.Store.Update(ctx, func(st *State) error {
		if err := fn(st); err != nil {
			return err
		}
		for _, r := range st.ScheduleRecords {
			if r.Kind == "occurrence" && r.Outcome == "created" {
				count++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("no scheduled work committed after %d successful admissions", len(s.latencies))
	}
	s.tx = append(s.tx, time.Since(start))
	elapsed := time.Since(s.start)
	for range count {
		s.latencies = append(s.latencies, elapsed)
	}
	return nil
}

func checkScheduleLoad(t *testing.T, ctx context.Context, store Store, days int) {
	t.Helper()
	server := &Server{Store: store}
	owner, _ := createPublished(t, server, "测试组")
	slot := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	if err := store.Update(ctx, func(st *State) error { return seedScheduleLoad(st, owner.ID, slot, days) }); err != nil {
		t.Fatal(err)
	}

	// Start an ordinary assignment while the first batch holds the workspace
	// lock. It must not be counted against the scheduled-only queue limit.
	body := obj(t, map[string]string{"title": "普通派发", "assignee_type": "agent", "assignee_id": owner.ID})
	response := httptest.NewRecorder()
	ordinary := make(chan time.Duration, 1)
	measured := &scheduleLoadStore{Store: store, start: time.Now()}
	scheduler := &Scheduler{Store: measured, scheduleNow: func() time.Time {
		if len(measured.tx) == 0 {
			go func() {
				start := time.Now()
				req := httptest.NewRequest("POST", "/api/works", strings.NewReader(body)).WithContext(ctx)
				server.ServeHTTP(response, req)
				ordinary <- time.Since(start)
			}()
		}
		return slot.Add(time.Since(measured.start))
	}}
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for len(measured.latencies) < loadPlanCount {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
			if err := scheduler.dispatchSchedules(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	elapsed := measured.latencies
	p95, last := elapsed[94], elapsed[len(elapsed)-1]
	manualTime := <-ordinary
	if response.Code != 201 {
		t.Fatalf("ordinary work rejected (%d): %s", response.Code, response.Body)
	}
	manual := as[struct {
		Entity  Work
		Targets []Target `json:"trigger_result"`
	}](t, response.Body.Bytes())
	if manual.Entity.Schedule != nil || len(manual.Targets) != 1 || manual.Targets[0].Outcome != "enqueued" {
		t.Fatalf("ordinary work did not enqueue: %s", response.Body)
	}
	var bytes int
	latest := map[string]ScheduleRecord{}
	if err := store.View(ctx, func(st *State) error {
		data, err := json.Marshal(st)
		if err != nil {
			return err
		}
		bytes = len(data)
		want := (days+1)*loadPlanCount + 1
		if len(st.Works) != want || len(st.Runs) != want || len(st.Schedules) != loadPlanCount || st.Runs[manual.Targets[0].RunID].WorkID != manual.Entity.ID {
			return fmt.Errorf("inconsistent queue: works=%d runs=%d schedules=%d", len(st.Works), len(st.Runs), len(st.Schedules))
		}
		for sid, item := range st.Schedules {
			r := item.Last
			if r == nil || r.Outcome != "created" || r.ScheduledFor == nil || !r.ScheduledFor.Equal(slot) ||
				st.Runs[r.RunID].WorkID != r.WorkID || st.Runs[r.RunID].Status != "queued" || st.Works[r.WorkID].Schedule == nil || st.Works[r.WorkID].Schedule.ScheduleID != sid {
				return fmt.Errorf("invalid scheduled Work or Run for %s", sid)
			}
			latest[sid] = *r
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for sid, r := range latest {
		page, err := store.ScheduleHistory(ctx, sid, "occurrence", "", "", "", 1)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != r.ID {
			t.Fatalf("latest occurrence unavailable for %s: %v", sid, err)
		}
	}
	readable := time.Since(measured.start)
	t.Logf("store=%T history_days=%d prior_reports=%d due=%d enqueued=%d p95=%v last=%v all_queried=%v commits=%d max_tx=%v workspace_bytes=%d ordinary_POST=%v",
		store, days, days*loadPlanCount, loadPlanCount, len(elapsed), p95, last, readable, len(measured.tx), slices.Max(measured.tx), bytes, manualTime)
	if p95 > 10*time.Second || readable > 60*time.Second {
		t.Errorf("load target missed: p95=%v (target 10s), all queried=%v (target 60s)", p95, readable)
	}
}
