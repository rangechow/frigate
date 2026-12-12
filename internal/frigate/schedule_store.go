package frigate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/lib/pq"
)

type ScheduleHistoryPage struct {
	Items      []ScheduleRecord `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// Long-lived configuration changes and expiring decisions share the same
// append-only log, but the automatic firing key applies to decisions only.
const scheduleSchema = `
  CREATE TABLE IF NOT EXISTS frigate_schedule_occurrence (
    schedule_id text NOT NULL, id text NOT NULL,
    kind text NOT NULL, mode text,
    scheduled_for_utc timestamptz, decided_at timestamptz NOT NULL,
    body jsonb NOT NULL, PRIMARY KEY(schedule_id,id),
    CHECK (kind <> 'occurrence' OR mode <> 'auto' OR scheduled_for_utc IS NOT NULL)
  );
  CREATE UNIQUE INDEX IF NOT EXISTS frigate_schedule_once_idx
    ON frigate_schedule_occurrence(schedule_id,scheduled_for_utc)
    WHERE kind='occurrence' AND mode='auto';
  CREATE INDEX IF NOT EXISTS frigate_schedule_page_idx
    ON frigate_schedule_occurrence(schedule_id,kind,decided_at DESC,id DESC);
  CREATE INDEX IF NOT EXISTS frigate_schedule_expiry_idx
    ON frigate_schedule_occurrence(decided_at) WHERE kind='occurrence';
`

func scheduleDuplicate() error {
	return conflict("schedule_duplicate", "该计划的触发时刻或记录已存在")
}

func (p *Postgres) hasScheduleSlot(ctx context.Context, plan string, slot time.Time) (bool, error) {
	var found bool
	err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM frigate_schedule_occurrence WHERE schedule_id=$1 AND scheduled_for_utc=$2 AND kind='occurrence' AND mode='auto')`, plan, slot).Scan(&found)
	return found, err
}

func (m *MemoryStore) hasScheduleSlot(ctx context.Context, plan string, slot time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.schedules.keys[scheduleKey{schedule: plan, slot: slot.UTC()}], ctx.Err()
}

// A duplicate must fail the entire workspace transaction, including any Work,
// Run, binding and cursor writes. Ignoring the insert would orphan new work.
func putScheduleRecords(ctx context.Context, tx *sql.Tx, records []ScheduleRecord) error {
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO frigate_schedule_occurrence
		    (schedule_id,id,kind,mode,scheduled_for_utc,decided_at,body)
		SELECT r->>'schedule_id',r->>'id',r->>'kind',r->>'mode',
		       (r->>'scheduled_for_utc')::timestamptz,(r->>'decided_at')::timestamptz,r
		FROM jsonb_array_elements($1::jsonb) AS entries(r)`, string(data))
	var pe *pq.Error
	if errors.As(err, &pe) && pe.Code == "23505" {
		return scheduleDuplicate()
	}
	return err
}

func schedulePage(items []ScheduleRecord, limit int) ScheduleHistoryPage {
	page := ScheduleHistoryPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = items[limit-1].ID
	}
	return page
}

func (p *Postgres) ScheduleHistory(ctx context.Context, scheduleID, kind, outcome, occurrenceID, cursor string, limit int) (ScheduleHistoryPage, error) {
	limit = min(200, max(1, limit))
	query := `SELECT body FROM frigate_schedule_occurrence
		WHERE schedule_id=$1 AND kind=$2 AND ($3='' OR body->>'outcome'=$3)`
	args := []any{scheduleID, kind, outcome, limit + 1}
	if occurrenceID != "" {
		query += " AND id=$5"
		args = append(args, occurrenceID)
	} else if cursor != "" {
		query += ` AND (decided_at,id)<(
			SELECT decided_at,id FROM frigate_schedule_occurrence
			WHERE schedule_id=$1 AND kind=$2 AND id=$5)`
		args = append(args, cursor)
	}
	query += " ORDER BY decided_at DESC,id DESC LIMIT $4"
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return ScheduleHistoryPage{}, err
	}
	defer rows.Close()
	items := []ScheduleRecord{}
	for rows.Next() {
		var data []byte
		var row ScheduleRecord
		if err := rows.Scan(&data); err != nil {
			return ScheduleHistoryPage{}, err
		}
		if err := json.Unmarshal(data, &row); err != nil {
			return ScheduleHistoryPage{}, err
		}
		items = append(items, row)
	}
	return schedulePage(items, limit), rows.Err()
}

func (p *Postgres) PruneSchedules(ctx context.Context, before time.Time) error {
	for {
		res, err := p.db.ExecContext(ctx, `
			DELETE FROM frigate_schedule_occurrence WHERE (schedule_id,id) IN (
				SELECT schedule_id,id FROM frigate_schedule_occurrence
				WHERE kind='occurrence' AND decided_at<$1 ORDER BY decided_at LIMIT 5000)`, before)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n < 5000 {
			return err
		}
	}
}

// Protected by the MemoryStore workspace mutex. Round-trip nested snapshots
// on writes and reads so neither caller can mutate historical configuration.
type scheduleLog struct {
	rows map[string][]*ScheduleRecord
	keys map[scheduleKey]bool
}

type scheduleKey struct {
	schedule, id string
	slot         time.Time
}

func scheduleKeys(r ScheduleRecord) []scheduleKey {
	keys := []scheduleKey{{schedule: r.ScheduleID, id: r.ID}}
	if r.Kind == "occurrence" && r.Mode == "auto" && r.ScheduledFor != nil {
		keys = append(keys, scheduleKey{schedule: r.ScheduleID, slot: r.ScheduledFor.UTC()})
	}
	return keys
}

func cloneScheduleRows(rows []ScheduleRecord) ([]ScheduleRecord, error) {
	if len(rows) == 0 {
		return []ScheduleRecord{}, nil
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	var result []ScheduleRecord
	err = json.Unmarshal(data, &result)
	return result, err
}

func (s *scheduleLog) prepare(rows []ScheduleRecord) ([]ScheduleRecord, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	pending := map[scheduleKey]bool{}
	for _, r := range rows {
		if r.Kind == "occurrence" && r.Mode == "auto" && r.ScheduledFor == nil {
			return nil, errors.New("automatic schedule record lacks scheduled time")
		}
		for _, key := range scheduleKeys(r) {
			if pending[key] || s.keys[key] {
				return nil, scheduleDuplicate()
			}
			pending[key] = true
		}
	}
	return cloneScheduleRows(rows)
}

func scheduleOrder(a, b *ScheduleRecord) int {
	if d := a.Decided.Compare(b.Decided); d != 0 {
		return d
	}
	return strings.Compare(a.ID, b.ID)
}

func (s *scheduleLog) commit(rows []ScheduleRecord) {
	if len(rows) == 0 {
		return
	}
	if s.rows == nil {
		s.rows = map[string][]*ScheduleRecord{}
		s.keys = map[scheduleKey]bool{}
	}
	for _, row := range rows {
		for _, key := range scheduleKeys(row) {
			s.keys[key] = true
		}
		bucket := s.rows[row.ScheduleID]
		pos, _ := slices.BinarySearchFunc(bucket, &row, scheduleOrder)
		s.rows[row.ScheduleID] = slices.Insert(bucket, pos, &row)
	}
}

func (m *MemoryStore) ScheduleHistory(ctx context.Context, scheduleID, kind, outcome, occurrenceID, cursor string, limit int) (ScheduleHistoryPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ScheduleHistoryPage{}, err
	}
	limit = min(200, max(1, limit))
	rows := m.schedules.rows[scheduleID]
	items := []ScheduleRecord{}
	for i := len(rows) - 1; i >= 0 && len(items) <= limit; i-- {
		row := rows[i]
		if row.Kind != kind {
			continue
		}
		if occurrenceID == "" && cursor != "" {
			if cursor == row.ID {
				cursor = ""
			}
			continue
		}
		if (occurrenceID == "" || row.ID == occurrenceID) && (outcome == "" || row.Outcome == outcome) {
			items = append(items, *row)
		}
	}
	items, err := cloneScheduleRows(items)
	return schedulePage(items, limit), err
}

func (m *MemoryStore) PruneSchedules(ctx context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for scheduleID, bucket := range m.schedules.rows {
		m.schedules.rows[scheduleID] = slices.DeleteFunc(bucket, func(row *ScheduleRecord) bool {
			if row.Kind != "occurrence" || !row.Decided.Before(before) {
				return false
			}
			for _, key := range scheduleKeys(*row) {
				delete(m.schedules.keys, key)
			}
			return true
		})
	}
	return nil
}
