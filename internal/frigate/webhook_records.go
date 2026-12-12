package frigate

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// HookRecord contains only delivery metadata. Dropped payloads and credentials
// never enter the log. An accepted delivery changes from pending to one of
// created/failed in the same transaction that removes it from the queue.
type HookRecord struct {
	TeamID     string    `json:"team_id"`
	ReceiptID  string    `json:"receipt_id"`
	Created    time.Time `json:"created_at"`
	Bytes      int       `json:"bytes"`
	Status     string    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	WorkID     string    `json:"work_id,omitempty"`
	Identifier string    `json:"identifier,omitempty"`
}

type HookRecords struct {
	Items      []HookRecord `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

func hookPage(items []HookRecord, limit int) HookRecords {
	out := HookRecords{Items: items}
	if len(items) > limit {
		out.Items = items[:limit]
		out.NextCursor = items[limit-1].ReceiptID
	}
	return out
}

const webhookSchema = `
  CREATE TABLE IF NOT EXISTS frigate_webhook_log (
    team_id text NOT NULL, receipt_id text NOT NULL, created_at timestamptz NOT NULL,
    bytes integer NOT NULL, status text NOT NULL,
    reason text, work_id text, identifier text,
    PRIMARY KEY (team_id,receipt_id)
  );
  CREATE INDEX IF NOT EXISTS frigate_webhook_page_idx
    ON frigate_webhook_log(team_id,created_at DESC,receipt_id DESC);
  CREATE INDEX IF NOT EXISTS frigate_webhook_expiry_idx
    ON frigate_webhook_log(created_at) WHERE status <> 'pending';
  CREATE TABLE IF NOT EXISTS frigate_webhook_counts (
    team_id text NOT NULL, status text NOT NULL, total bigint NOT NULL,
    PRIMARY KEY (team_id,status)
  );
`

// Apply only the rows actually changed, so a retried batch cannot inflate
// counters. Lock counters in the same order for ingestion and pruning.
const hookUpdateCounts = `
  INSERT INTO frigate_webhook_counts AS counts (team_id,status,total)
    SELECT team_id,status,sum(delta) FROM deltas GROUP BY team_id,status ORDER BY team_id,status
  ON CONFLICT (team_id,status) DO UPDATE SET total=counts.total+excluded.total`

// Both the workspace transaction and a standalone batch use one statement.
type hookWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func putWebhookRecords(ctx context.Context, db hookWriter, records []HookRecord) error {
	if len(records) == 0 {
		return nil
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
    WITH incoming AS (
      SELECT * FROM jsonb_populate_recordset(NULL::frigate_webhook_log, $1::jsonb)
    ), added AS (
      INSERT INTO frigate_webhook_log
        SELECT * FROM incoming WHERE status NOT IN ('created','failed')
        ON CONFLICT DO NOTHING RETURNING team_id,status
    ), finished AS (
      UPDATE frigate_webhook_log AS log
        SET status=i.status,reason=i.reason,work_id=i.work_id,identifier=i.identifier
        FROM incoming AS i
        WHERE i.status IN ('created','failed') AND log.status='pending'
          AND log.team_id=i.team_id AND log.receipt_id=i.receipt_id
        RETURNING log.team_id,log.status
    ), deltas(team_id,status,delta) AS (
      SELECT team_id,status,1 FROM added
      UNION ALL SELECT team_id,status,1 FROM finished
      UNION ALL SELECT team_id,'pending',-1 FROM finished
    )`+hookUpdateCounts, string(data))
	return err
}

func (p *Postgres) RecordWebhooks(ctx context.Context, records []HookRecord) error {
	return putWebhookRecords(ctx, p.db, records)
}

func (p *Postgres) WebhookRecords(ctx context.Context, teamID, cursor, receiptID string, limit int) (HookRecords, map[string]int64, error) {
	limit = min(200, max(1, limit))
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return HookRecords{}, nil, err
	}
	defer tx.Rollback()
	counts := map[string]int64{}
	rows, err := tx.QueryContext(ctx, "SELECT status,total FROM frigate_webhook_counts WHERE team_id=$1 AND total>0", teamID)
	if err != nil {
		return HookRecords{}, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var total int64
		if err := rows.Scan(&status, &total); err != nil {
			return HookRecords{}, nil, err
		}
		counts[status] = total
	}
	if err := rows.Err(); err != nil {
		return HookRecords{}, nil, err
	}

	query := `SELECT team_id,receipt_id,created_at,bytes,status,
		coalesce(reason,''),coalesce(work_id,''),coalesce(identifier,'')
		FROM frigate_webhook_log WHERE team_id=$1`
	args := []any{teamID, limit + 1}
	if receiptID != "" {
		query += " AND receipt_id=$3"
		args = append(args, receiptID)
	} else if cursor != "" {
		query += ` AND (created_at,receipt_id) < (
		  SELECT created_at,receipt_id FROM frigate_webhook_log WHERE team_id=$1 AND receipt_id=$3)`
		args = append(args, cursor)
	}
	query += " ORDER BY created_at DESC,receipt_id DESC LIMIT $2"
	rows, err = tx.QueryContext(ctx, query, args...)
	if err != nil {
		return HookRecords{}, nil, err
	}
	defer rows.Close()
	items := []HookRecord{}
	for rows.Next() {
		var r HookRecord
		if err := rows.Scan(&r.TeamID, &r.ReceiptID, &r.Created, &r.Bytes, &r.Status, &r.Reason, &r.WorkID, &r.Identifier); err != nil {
			return HookRecords{}, nil, err
		}
		items = append(items, r)
	}
	return hookPage(items, limit), counts, rows.Err()
}

func (p *Postgres) PruneWebhooks(ctx context.Context, before time.Time) error {
	// Commit small chunks so a backlog after downtime doesn't block ingestion.
	for {
		result, err := p.db.ExecContext(ctx, `
		  WITH deltas(team_id,status,delta) AS (
		    DELETE FROM frigate_webhook_log WHERE (team_id,receipt_id) IN (
		      SELECT team_id,receipt_id FROM frigate_webhook_log
		      WHERE created_at < $1 AND status <> 'pending'
		      ORDER BY created_at LIMIT 5000
		    ) RETURNING team_id,status,-1
		  )`+hookUpdateCounts, before)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
	}
}

// Demo storage has an independent lock so filtered deliveries never block
// workspace updates. Keep only a bounded history per team plus pending rows.
type hookLog struct {
	mu    sync.Mutex
	teams map[string]*hookHistory
}

type hookHistory struct {
	rows      []*HookRecord // ordered by creation time, newest at the end
	byReceipt map[string]*HookRecord
	counts    map[string]int64
}

func hookOrder(a, b *HookRecord) int {
	if c := a.Created.Compare(b.Created); c != 0 {
		return c
	}
	return strings.Compare(a.ReceiptID, b.ReceiptID)
}

func (h *hookHistory) decrement(status string) {
	h.counts[status]--
	if h.counts[status] == 0 {
		delete(h.counts, status)
	}
}

func (h *hookHistory) prune(before time.Time, maxRows int) {
	h.rows = slices.DeleteFunc(h.rows, func(r *HookRecord) bool {
		if r.Status == "pending" || (!r.Created.Before(before) && len(h.byReceipt) <= maxRows) {
			return false
		}
		h.decrement(r.Status)
		delete(h.byReceipt, r.ReceiptID)
		return true
	})
}

func (m *MemoryStore) RecordWebhooks(ctx context.Context, records []HookRecord) error {
	log := &m.hookLog
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if log.teams == nil {
		log.teams = map[string]*hookHistory{}
	}
	for _, r := range records {
		h := log.teams[r.TeamID]
		if h == nil {
			h = &hookHistory{byReceipt: map[string]*HookRecord{}, counts: map[string]int64{}}
			log.teams[r.TeamID] = h
		}
		old := h.byReceipt[r.ReceiptID]
		if r.Status == "created" || r.Status == "failed" {
			if old == nil || old.Status != "pending" {
				continue
			}
			h.decrement("pending")
			old.Status, old.Reason, old.WorkID, old.Identifier = r.Status, r.Reason, r.WorkID, r.Identifier
		} else {
			if old != nil {
				continue
			}
			pos, _ := slices.BinarySearchFunc(h.rows, &r, hookOrder)
			h.rows = slices.Insert(h.rows, pos, &r)
			h.byReceipt[r.ReceiptID] = &r
		}
		h.counts[r.Status]++
		if len(h.rows) > 100000 {
			h.prune(time.Time{}, 90000)
		}
	}
	return nil
}

func (m *MemoryStore) WebhookRecords(ctx context.Context, teamID, cursor, receiptID string, limit int) (HookRecords, map[string]int64, error) {
	log := &m.hookLog
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return HookRecords{}, nil, err
	}
	h := log.teams[teamID]
	if h == nil {
		return HookRecords{Items: []HookRecord{}}, map[string]int64{}, nil
	}
	limit = min(200, max(1, limit))
	items := []HookRecord{}
	if receiptID != "" {
		if row := h.byReceipt[receiptID]; row != nil {
			items = append(items, *row)
		}
	} else {
		end := len(h.rows)
		if cursor != "" {
			end = 0
			if row := h.byReceipt[cursor]; row != nil {
				end, _ = slices.BinarySearchFunc(h.rows, row, hookOrder)
			}
		}
		for i := end - 1; i >= 0 && len(items) <= limit; i-- {
			items = append(items, *h.rows[i])
		}
	}
	return hookPage(items, limit), maps.Clone(h.counts), nil
}

func (m *MemoryStore) PruneWebhooks(ctx context.Context, before time.Time) error {
	log := &m.hookLog
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, h := range log.teams {
		h.prune(before, len(h.rows))
	}
	return nil
}
