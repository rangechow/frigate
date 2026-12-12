package frigate

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestScheduleHistoryMemory(t *testing.T) {
	checkScheduleHistory(t, NewMemoryStore())
}

func TestScheduleHistoryPostgres(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FRIGATE_TEST_DATABASE_URL to a disposable database")
	}
	db, err := OpenPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkScheduleHistory(t, db)
}

func checkScheduleHistory(t *testing.T, store Store) {
	ctx := context.Background()
	a, b := id(), id()
	start := time.Date(1996, 10, 5, 0, 0, 0, 0, time.UTC)
	later := start.Add(time.Hour)
	latest := later.Add(time.Hour)
	history := func(schedule, kind, status, record, cursor string) ScheduleHistoryPage {
		t.Helper()
		page, err := store.ScheduleHistory(ctx, schedule, kind, status, record, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	save := func(rows ...ScheduleRecord) error {
		return store.Update(ctx, func(st *State) error {
			st.ScheduleRecords = rows
			return nil
		})
	}
	// Out of order input and ties should paginate identically in either store.
	change := ScheduleRecord{ID: "e", ScheduleID: a, Kind: "change", Decided: start, Snapshot: &WorkSchedule{Name: "original"}}
	if err := save(
		ScheduleRecord{ScheduleID: a, Kind: "occurrence", Mode: "auto", ID: "c", ScheduledFor: &later, Decided: later, Outcome: "created"},
		ScheduleRecord{ScheduleID: a, Kind: "occurrence", Mode: "auto", ID: "a", ScheduledFor: &start, Decided: start, Outcome: "skipped"},
		ScheduleRecord{ScheduleID: a, Kind: "occurrence", Mode: "manual", ID: "b", ScheduledFor: &later, Decided: later, Outcome: "created"},
		ScheduleRecord{ScheduleID: a, Kind: "occurrence", Mode: "auto", ID: "d", ScheduledFor: &latest, Decided: latest, Outcome: "failed"},
		ScheduleRecord{ScheduleID: b, Kind: "occurrence", Mode: "auto", ID: "a", ScheduledFor: &start, Decided: start, Outcome: "missed"},
		change,
	); err != nil {
		t.Fatal(err)
	}
	change.Snapshot.Name = "modified"
	page := history(a, "occurrence", "", "", "")
	if len(page.Items) != 2 || page.Items[0].ID != "d" || page.Items[1].ID != "c" || page.NextCursor != "c" {
		t.Fatalf("first page %+v", page)
	}
	page = history(a, "occurrence", "", "", page.NextCursor)
	if len(page.Items) != 2 || page.Items[0].ID != "b" || page.Items[1].ID != "a" || page.NextCursor != "" {
		t.Fatalf("next page %+v", page)
	}
	if page = history(a, "occurrence", "created", "", ""); len(page.Items) != 2 || page.Items[0].ID != "c" || page.Items[1].ID != "b" {
		t.Fatalf("filtered %+v", page)
	}
	if page = history(a, "occurrence", "", "e", ""); len(page.Items) != 0 {
		t.Fatalf("exposed a change via an occurrence lookup %+v", page)
	}
	if page = history(b, "occurrence", "", "c", ""); len(page.Items) != 0 {
		t.Fatalf("exposed other schedule %+v", page)
	}
	if page = history(a, "occurrence", "", "b", ""); len(page.Items) != 1 || page.Items[0].Mode != "manual" {
		t.Fatalf("manual dispatch %+v", page)
	}
	if page = history(a, "change", "", "", ""); len(page.Items) != 1 || page.Items[0].Snapshot.Name != "original" {
		t.Fatalf("configuration was mutated %+v", page)
	}
	page.Items[0].Snapshot.Name = "mutated"

	// Different revisions and equivalent timestamps in different zones must
	// still share the same automatic key. Roll back even unrelated staged work.
	marker := id()
	same := later.In(time.FixedZone("offset", 8*3600))
	err := store.Update(ctx, func(st *State) error {
		st.Works[marker] = Work{ID: marker}
		st.event(marker, "uncommitted", nil)
		st.ScheduleRecords = []ScheduleRecord{
			{ID: "f", Kind: "change", ScheduleID: a, Decided: later},
			{ID: "g", Kind: "occurrence", ScheduleID: a, Mode: "auto", ScheduledFor: &same, Revision: 42, Decided: latest},
		}
		return nil
	})
	var p *problem
	if !errors.As(err, &p) || p.Code != "schedule_duplicate" {
		t.Fatalf("duplicate firing did not conflict: %v", err)
	}
	if err := store.View(ctx, func(st *State) error {
		if _, ok := st.Works[marker]; ok || len(st.ScheduleRecords) > 0 {
			t.Fatal("workspace or pending records survived a rollback")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if events, err := store.Events(ctx, marker, 0, 1); err != nil || len(events) != 0 {
		t.Fatalf("rollback events %v, err %v", events, err)
	}
	if err := save(
		ScheduleRecord{ScheduleID: b, Kind: "occurrence", Mode: "auto", ID: "m", ScheduledFor: &later, Decided: later},
		ScheduleRecord{ScheduleID: b, Kind: "occurrence", Mode: "auto", ID: "n", ScheduledFor: &later, Decided: later},
	); err == nil {
		t.Fatal("duplicate firing in the same batch committed")
	}
	if page = history(b, "occurrence", "", "", ""); len(page.Items) != 1 || page.Items[0].ID != "a" {
		t.Fatalf("partial commit %+v", page)
	}

	if err := store.PruneSchedules(ctx, later); err != nil {
		t.Fatal(err)
	}
	if page = history(a, "change", "", "", ""); len(page.Items) != 1 || page.Items[0].Snapshot.Name != "original" {
		t.Fatalf("configuration history changed %+v", page)
	}
	if page = history(a, "occurrence", "", "", "c"); len(page.Items) != 1 || page.Items[0].ID != "b" {
		t.Fatalf("pruned wrong rows %+v", page)
	}
	if page = history(b, "occurrence", "", "", ""); len(page.Items) != 0 {
		t.Fatalf("old rows not pruned %+v", page)
	}
}
