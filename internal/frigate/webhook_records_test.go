package frigate

import (
	"context"
	"errors"
	"maps"
	"os"
	"testing"
	"time"
)

func TestMemoryWebhookRecords(t *testing.T) {
	checkWebhookRecords(t, NewMemoryStore())
}

func TestPostgresWebhookRecords(t *testing.T) {
	dsn := os.Getenv("FRIGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set FRIGATE_TEST_DATABASE_URL to a disposable database")
	}
	pg, err := OpenPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	checkWebhookRecords(t, pg)
}

func checkWebhookRecords(t *testing.T, store Store) {
	ctx := context.Background()
	a, b := id(), id()
	// A fixed historic range keeps pruning independent of other test fixtures.
	start := time.Date(1996, 10, 5, 0, 0, 0, 0, time.UTC)
	before := start.Add(time.Minute)
	add := []HookRecord{
		{TeamID: a, ReceiptID: "a", Created: start, Status: "filtered", Bytes: 2},
		{TeamID: a, ReceiptID: "b", Created: start, Status: "pending", Bytes: 21},
		{TeamID: a, ReceiptID: "c", Created: start, Status: "pending", Bytes: 22},
		{TeamID: a, ReceiptID: "d", Created: start, Status: "pending", Bytes: 23},
		{TeamID: a, ReceiptID: "e", Created: before, Status: "cooldown", Bytes: 32},
		{TeamID: b, ReceiptID: "a", Created: before, Status: "unfinished_work"},
	}
	write := func(records []HookRecord) {
		t.Helper()
		if err := store.RecordWebhooks(ctx, records); err != nil {
			t.Fatal(err)
		}
	}
	get := func(team, cursor, receipt string, expected map[string]int64) HookRecords {
		t.Helper()
		page, counts, err := store.WebhookRecords(ctx, team, cursor, receipt, 2)
		if err != nil || !maps.Equal(counts, expected) {
			t.Fatalf("counts = %v, want %v, error %v", counts, expected, err)
		}
		return page
	}
	write(add)
	write(add)
	initial := map[string]int64{"filtered": 1, "pending": 3, "cooldown": 1}
	page := get(a, "", "", initial)
	if len(page.Items) != 2 || page.Items[0].ReceiptID != "e" || page.Items[1].ReceiptID != "d" || page.NextCursor == "" {
		t.Fatalf("first page = %+v", page)
	}
	page = get(a, page.NextCursor, "", initial)
	if len(page.Items) != 2 || page.Items[0].ReceiptID != "c" || page.Items[1].ReceiptID != "b" {
		t.Fatalf("next page = %+v", page)
	}
	finish := []HookRecord{
		{TeamID: a, ReceiptID: "b", Status: "created", WorkID: "w1", Identifier: "FRG-10"},
		{TeamID: a, ReceiptID: "c", Status: "failed", Reason: "not available"},
	}
	rollback := errors.New("abort")
	if err := store.Update(ctx, func(st *State) error {
		st.HookRecords = finish
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback = %v", err)
	}
	get(a, "", "", initial)
	if err := store.Update(ctx, func(st *State) error {
		st.HookRecords = finish
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	write(finish)
	want := map[string]int64{"filtered": 1, "pending": 1, "created": 1, "failed": 1, "cooldown": 1}
	page = get(a, "", "b", want)
	if len(page.Items) != 1 || page.Items[0].WorkID != "w1" || page.Items[0].Identifier != "FRG-10" || page.Items[0].Bytes != 21 || !page.Items[0].Created.Equal(start) {
		t.Fatalf("created = %+v", page)
	}
	if page = get(a, "", "c", want); len(page.Items) != 1 || page.Items[0].Reason != "not available" {
		t.Fatalf("failed = %+v", page)
	}
	if page = get(b, "", "c", map[string]int64{"unfinished_work": 1}); len(page.Items) != 0 {
		t.Fatal("receipt visible across teams")
	}
	if err := store.PruneWebhooks(ctx, before); err != nil {
		t.Fatal(err)
	}
	if page = get(a, "", "", map[string]int64{"pending": 1, "cooldown": 1}); len(page.Items) != 2 || page.NextCursor != "" {
		t.Fatalf("pruned = %+v", page)
	}
	get(b, "", "", map[string]int64{"unfinished_work": 1})
}
