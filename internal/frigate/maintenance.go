package frigate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

func (s *Scheduler) retentionConfig() error {
	for name, target := range map[string]*time.Duration{
		"FRIGATE_LOG_RETENTION_DAYS":   &s.LogRetention,
		"FRIGATE_DEBUG_RETENTION_DAYS": &s.DebugRetention,
	} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 36500 {
			return fmt.Errorf("%s must be 0..36500", name)
		}
		*target = time.Duration(n) * 24 * time.Hour
	}
	return nil
}

// Both policies default to disabled. A waiting, executing or unconfirmed run
// must retain every piece of evidence until the operator has a final result.
func (s *Scheduler) prune(st *State, t time.Time) bool {
	changed := false
	protected := map[string]bool{}
	for key, r := range st.Runs {
		if r.Purpose == "debug" {
			if r.Ended == nil || active(r) || t.Sub(*r.Ended) < s.DebugRetention {
				protected[r.DebugID] = true
			}
			continue
		}
		if s.LogRetention > 0 && r.Ended != nil && !active(r) && r.TranscriptCleared == nil && t.Sub(*r.Ended) > s.LogRetention {
			st.PruneEvents = append(st.PruneEvents, key)
			r.TranscriptCleared = &t
			st.Runs[key] = r
			changed = true
		}
	}
	if s.DebugRetention > 0 {
		for key, d := range st.Debug {
			if !protected[key] && t.Sub(d.Created) > s.DebugRetention {
				if _, err := debugAPI(st, "DELETE", []string{"debug-sessions", key}, nil, nil); err == nil {
					changed = true
				}
			}
		}
	}
	return changed
}

func (s *Scheduler) recordTimeout(ctx context.Context, r Run) {
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return
	}
	op, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if s.Store.Update(op, func(st *State) error {
		cur := st.Runs[r.ID]
		if cur.Instance == r.Instance && active(cur) && cur.CancelRequested == nil {
			stopExecution(st, &cur, "timeout")
			st.Runs[r.ID] = cur
		}
		return nil
	}) == nil {
		s.Notify()
	}
}
