package frigate

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	_ "github.com/lib/pq"
)

// State transitions and their evidence commit together. The pending slice is
// transaction-local and never becomes part of the workspace JSON.
type pendingEvent struct {
	run     string
	kind    string
	payload any
	created time.Time
}

func (s *State) event(run, kind string, payload any) {
	s.PendingEvents = append(s.PendingEvents, pendingEvent{run, kind, payload, now()})
}

// Store groups domain mutations in one transaction. v1 serializes the
// workspace aggregate, while the append-only transcript has its own table.
type Store interface {
	hasScheduleSlot(context.Context, string, time.Time) (bool, error)
	ScheduleHistory(ctx context.Context, scheduleID, kind, outcome, occurrenceID, cursor string, limit int) (ScheduleHistoryPage, error)
	PruneSchedules(context.Context, time.Time) error
	webhookRoute(key string) (hookRoute, bool)
	RecordWebhooks(context.Context, []HookRecord) error
	WebhookRecords(context.Context, string, string, string, int) (HookRecords, map[string]int64, error)
	PruneWebhooks(context.Context, time.Time) error
	View(context.Context, func(*State) error) error
	Update(context.Context, func(*State) error) error
	Append(context.Context, string, string, any) error
	Events(context.Context, string, int, int) ([]Event, error)
	DeleteEvents(context.Context, []string) error
}

type Postgres struct {
	db *sql.DB
	hookIndex
}

func OpenPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(12)
	_, err = db.ExecContext(ctx, `
  CREATE TABLE IF NOT EXISTS frigate_workspace (
   id text PRIMARY KEY, body jsonb NOT NULL
  );
  CREATE TABLE IF NOT EXISTS frigate_run_event (
   sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
   run_id text NOT NULL, kind text NOT NULL, payload jsonb NOT NULL,
   created_at timestamptz NOT NULL DEFAULT now()
  );
  CREATE INDEX IF NOT EXISTS frigate_run_event_read_idx ON frigate_run_event(run_id,sequence);
  INSERT INTO frigate_workspace(id,body) VALUES ('default','{}') ON CONFLICT DO NOTHING;
 `+webhookSchema+scheduleSchema)
	if err != nil {
		db.Close()
		return nil, err
	}
	p := &Postgres{db: db}
	if err := p.View(ctx, func(st *State) error {
		p.routes = buildHookRoutes(st)
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	return p, nil
}
func (p *Postgres) Close() error { return p.db.Close() }

// LockScheduler claims an advisory lock for the service lifetime. A second
// process must not reconcile the first process's still-owned executions.
func (p *Postgres) LockScheduler(ctx context.Context) (func(), error) {
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var held bool
	if err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(2086657828)").Scan(&held); err != nil || !held {
		conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("another Frigate scheduler is using this database")
	}
	return func() {
		end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(end, "SELECT pg_advisory_unlock(2086657828)")
		_ = conn.Close()
	}, nil
}

func (p *Postgres) View(ctx context.Context, f func(*State) error) error {
	var data []byte
	if err := p.db.QueryRowContext(ctx, "SELECT body FROM frigate_workspace WHERE id='default'").Scan(&data); err != nil {
		return err
	}
	return readState(data, f)
}
func readState(data []byte, f func(*State) error) error {
	st := newState()
	if len(data) > 0 {
		if err := json.Unmarshal(data, st); err != nil {
			return err
		}
	}
	return f(st)
}
func (p *Postgres) Update(ctx context.Context, f func(*State) error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var data []byte
	if err = tx.QueryRowContext(ctx, "SELECT body FROM frigate_workspace WHERE id='default' FOR UPDATE").Scan(&data); err != nil {
		return err
	}
	var before, next []byte
	var events []pendingEvent
	var records []HookRecord
	var schedules []ScheduleRecord
	var routes map[string]hookRoute
	var purged []string
	err = readState(data, func(st *State) error {
		before, err = json.Marshal(st)
		if err != nil {
			return err
		}
		if err := f(st); err != nil {
			return err
		}
		next, err = json.Marshal(st)
		events = st.PendingEvents
		records = st.HookRecords
		schedules = st.ScheduleRecords
		routes = buildHookRoutes(st)
		purged = st.PruneEvents
		return err
	})
	if err != nil {
		return err
	}
	if !bytes.Equal(next, before) {
		if _, err = tx.ExecContext(ctx, "UPDATE frigate_workspace SET body=$1 WHERE id='default'", string(next)); err != nil {
			return err
		}
	}
	for _, rid := range purged {
		if _, e := tx.ExecContext(ctx, "DELETE FROM frigate_run_event WHERE run_id=$1", rid); e != nil {
			return e
		}
	}
	for _, event := range events {
		b, e := json.Marshal(event.payload)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO frigate_run_event(run_id,kind,payload,created_at) VALUES ($1,$2,$3,$4)", event.run, event.kind, b, event.created); e != nil {
			return e
		}
	}
	if len(records) > 0 {
		if err := putWebhookRecords(ctx, tx, records); err != nil {
			return err
		}
	}
	if len(schedules) > 0 {
		if err := putScheduleRecords(ctx, tx, schedules); err != nil {
			return err
		}
	}
	// Publish the route snapshot in the same order as workspace commits.
	p.hookIndex.mu.Lock()
	defer p.hookIndex.mu.Unlock()
	if err := tx.Commit(); err != nil {
		return err
	}
	p.routes = routes
	return nil
}
func (p *Postgres) Append(ctx context.Context, run, kind string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx, "INSERT INTO frigate_run_event(run_id,kind,payload) VALUES ($1,$2,$3)", run, kind, string(b))
	return err
}
func (p *Postgres) Events(ctx context.Context, run string, after, limit int) ([]Event, error) {
	rows, err := p.db.QueryContext(ctx, "SELECT sequence,kind,payload,created_at FROM frigate_run_event WHERE run_id=$1 AND sequence>$2 ORDER BY sequence LIMIT $3", run, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var b []byte
		if err := rows.Scan(&e.Sequence, &e.Type, &b, &e.Created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &e.Data); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func (p *Postgres) DeleteEvents(ctx context.Context, runs []string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, run := range runs {
		if _, err := tx.ExecContext(ctx, "DELETE FROM frigate_run_event WHERE run_id=$1", run); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MemoryStore is used by the deterministic integration tests and local demo.
type MemoryStore struct {
	hookIndex
	hookLog   hookLog
	schedules scheduleLog
	mu        sync.Mutex
	state     []byte
	events    map[string][]Event
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{events: map[string][]Event{}} }
func (m *MemoryStore) View(ctx context.Context, f func(*State) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return readState(m.state, f)
}
func (m *MemoryStore) Update(ctx context.Context, f func(*State) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return readState(m.state, func(s *State) error {
		if err := f(s); err != nil {
			return err
		}
		data, err := json.Marshal(s)
		if err == nil {
			pending, err := m.schedules.prepare(s.ScheduleRecords)
			if err != nil {
				return err
			}
			if len(s.HookRecords) > 0 {
				if err := m.RecordWebhooks(ctx, s.HookRecords); err != nil {
					return err
				}
			}
			m.schedules.commit(pending)
			m.state = data
			m.hookIndex.mu.Lock()
			m.routes = buildHookRoutes(s)
			m.hookIndex.mu.Unlock()
			for _, rid := range s.PruneEvents {
				delete(m.events, rid)
			}
			for _, e := range s.PendingEvents {
				m.events[e.run] = append(m.events[e.run], Event{Sequence: len(m.events[e.run]) + 1, Type: e.kind, Data: e.payload, Created: e.created})
			}
		}
		return err
	})
}
func (m *MemoryStore) Append(_ context.Context, run, kind string, data any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.events[run]) > 100000 {
		return errors.New("run event limit exceeded")
	}
	m.events[run] = append(m.events[run], Event{Sequence: len(m.events[run]) + 1, Type: kind, Data: data, Created: now()})
	return nil
}
func (m *MemoryStore) Events(_ context.Context, run string, after, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Event{}
	for _, e := range m.events[run] {
		if e.Sequence > after {
			out = append(out, e)
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (m *MemoryStore) DeleteEvents(_ context.Context, runs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, run := range runs {
		delete(m.events, run)
	}
	return nil
}
