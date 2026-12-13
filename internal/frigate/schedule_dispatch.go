package frigate

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	scheduleBatch      = 16
	scheduleQueueLimit = 100
	onceGrace          = time.Hour
	repeatGrace        = 5 * time.Minute
)

func (s *Scheduler) scheduleTime() time.Time {
	if s.scheduleNow != nil {
		return s.scheduleNow().UTC()
	}
	return now()
}

func dueSchedule(s WorkSchedule, at time.Time) bool {
	return s.Status == "active" && s.Next != nil && !s.Next.After(at) && (s.RetryAt == nil || !s.RetryAt.After(at))
}

func hasDueSchedules(st *State, at time.Time) bool {
	if !st.ScheduleDisabled {
		for _, s := range st.Schedules {
			if dueSchedule(s, at) {
				return true
			}
		}
	}
	return false
}

// This transaction only queues requests. The normal claim loop runs after
// commit, so an ambiguous acknowledgement can never launch a second attempt.
func (s *Scheduler) dispatchSchedules(ctx context.Context) error {
	changed := false
	var attempted []ScheduleRecord
	err := s.Store.Update(ctx, func(st *State) error {
		at := s.scheduleTime()
		if !hasDueSchedules(st, at) {
			return nil
		}
		s.Deployment.Prepare(st)
		var due []WorkSchedule
		for _, item := range st.Schedules {
			if dueSchedule(item, at) {
				due = append(due, item)
			}
		}
		slices.SortFunc(due, func(a, b WorkSchedule) int {
			if c := a.Next.Compare(*b.Next); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		idx := indexSchedules(st)
		for _, item := range due[:min(len(due), scheduleBatch)] {
			current := st.Schedules[item.ID]
			if dueSchedule(current, at) {
				processSchedule(st, idx, current, at)
				changed = true
			}
		}
		attempted = st.ScheduleRecords
		return nil
	})
	if p, ok := err.(*problem); ok && p.Code == "schedule_duplicate" {
		err = s.reconcileScheduleSlots(ctx, attempted)
	}
	if err == nil && changed {
		s.Notify()
	}
	return err
}

// The normal cursor update and inserts commit together. If an inconsistent
// restore nevertheless left a cursor behind its log, isolate the affected
// plan after rollback so the rest of the batch can proceed on the next tick.
func (s *Scheduler) reconcileScheduleSlots(ctx context.Context, attempted []ScheduleRecord) error {
	var conflicts []ScheduleRecord
	for _, r := range attempted {
		if r.Mode != "auto" || r.ScheduledFor == nil {
			continue
		}
		found, err := s.Store.hasScheduleSlot(ctx, r.ScheduleID, *r.ScheduledFor)
		if err != nil {
			return err
		}
		if found {
			conflicts = append(conflicts, r)
		}
	}
	if len(conflicts) == 0 {
		return scheduleDuplicate()
	}
	return s.Store.Update(ctx, func(st *State) error {
		for _, r := range conflicts {
			item := st.Schedules[r.ScheduleID]
			if item.Status == "active" && item.Revision == r.Revision && item.Next != nil && !item.Next.After(*r.ScheduledFor) {
				item.Through = r.ScheduledFor
				transitionSchedule(st, item, "needs_attention", "计划时刻已有触发记录，请核对历史后再恢复", s.scheduleTime())
			}
		}
		return nil
	})
}

func scheduleOccurrence(s WorkSchedule, slot, at time.Time) ScheduleRecord {
	return ScheduleRecord{ID: id(), Kind: "occurrence", ScheduleID: s.ID, Revision: s.Revision, Mode: "auto", Timezone: s.Rule.Timezone, Actor: "scheduler", ScheduledFor: &slot, Decided: at, WorkID: s.WorkID}
}

func recordOccurrence(st *State, s *WorkSchedule, r ScheduleRecord) {
	if w, ok := st.Works[r.WorkID]; ok {
		r.Identifier = w.Identifier
	}
	switch r.Outcome {
	case "created":
		s.Totals.Created++
	case "followed_up":
		s.Totals.FollowedUp++
	case "failed":
		s.Totals.Failed++
	case "skipped":
		s.Totals.Skipped++
	case "missed":
		s.Totals.Missed++
	}
	if r.Mode == "auto" {
		s.Through = r.ScheduledFor
		if r.Outcome == "missed" {
			s.ConsecutiveMisses++
		} else {
			s.ConsecutiveMisses = 0
		}
	}
	s.Last = &r
	st.ScheduleRecords = append(st.ScheduleRecords, r)
	st.Schedules[s.ID] = *s
}

// Missed intervals can span years. Work backwards from the current clock
// instead of replaying every occurrence since shutdown.
func processSchedule(st *State, idx *scheduleIndex, s WorkSchedule, at time.Time) {
	cal, err := parseScheduleRule(s.Rule)
	if err != nil {
		transitionSchedule(st, s, "needs_attention", err.Error(), at)
		return
	}
	first := *s.Next
	slot := cal.previous(at)
	if slot.IsZero() || slot.Before(first) {
		transitionSchedule(st, s, "needs_attention", "时区或计划规则发生变化，请重新确认", at)
		return
	}
	grace := repeatGrace
	if s.Rule.Kind == "once" {
		grace = onceGrace
	}
	expired := at.Sub(slot) > grace
	if expired || slot.After(first) {
		last := slot
		if !expired {
			last = cal.previous(slot.Add(-time.Nanosecond))
		}
		missed := scheduleOccurrence(s, last, at)
		missed.Outcome, missed.Reason, missed.MissedFrom = "missed", "超出允许补发时间", &first
		missed.ReasonCode = "too_late"
		if s.RetryAt != nil {
			missed.Reason = "定时队列已满，超过补发时间"
			missed.ReasonCode = "queue_full"
		}
		recordOccurrence(st, &s, missed)
		s.Next = &slot
		s.RetryAt = nil
	}
	if !expired {
		r := scheduleOccurrence(s, slot, at)
		blocks := idx.blocks(st, s)
		switch {
		case blocks.reason() != "":
			r.Outcome, r.Reason = "skipped", blocks.reason()
			r.ReasonCode = "unfinished_work"
			if len(blocks.Runs) > 0 {
				r.ReasonCode = "active_run"
			}
			for _, w := range blocks.Works {
				r.BlockingWorks = append(r.BlockingWorks, w.ID)
			}
			for _, run := range blocks.Runs {
				r.BlockingRuns = append(r.BlockingRuns, run.ID)
			}
		case idx.queued >= scheduleQueueLimit:
			retry := at.Add(2 * time.Second)
			s.RetryAt = &retry
			s.Reason = "定时队列已满，等待重试"
			st.Schedules[s.ID] = s
			return
		default:
			if err := fireSchedule(st, idx, &s, cal, &r); err != nil {
				r.Outcome, r.Reason = "failed", err.Error()
				if p, ok := err.(*problem); ok {
					r.ReasonCode, r.Reason = p.Code, p.Message
				}
			}
		}
		recordOccurrence(st, &s, r)
	}
	s.RetryAt = nil
	if s.Last.Outcome == "failed" || s.Rule.Kind == "once" && s.Last.Outcome != "created" && s.Last.Outcome != "followed_up" {
		transitionSchedule(st, s, "needs_attention", s.Last.Reason, at)
		return
	}
	next := cal.next(slot)
	if next.IsZero() {
		transitionSchedule(st, s, "finished", "已处理最后一次计划", at)
		return
	}
	s.Next, s.Reason = &next, ""
	st.Schedules[s.ID] = s
}

func fireSchedule(st *State, idx *scheduleIndex, s *WorkSchedule, cal *scheduleCalendar, r *ScheduleRecord) error {
	principal, err := s.dispatchPrincipal(st, r.Mode == "manual")
	if err != nil {
		return err
	}
	saved := st.Principal
	st.Principal = principal
	defer func() { st.Principal = saved }()
	origin := ScheduleOrigin{ScheduleID: s.ID, Name: s.Name, OccurrenceID: r.ID, Mode: r.Mode, Timezone: s.Rule.Timezone,
		Action: s.Action, Revision: s.Revision, ScheduledFor: *r.ScheduledFor, DispatchedAt: r.Decided}
	local := origin.ScheduledFor.In(cal.location)
	var run Run
	if s.Action == "follow_up" {
		var t Target
		t, err = validateFollowUp(st, *s)
		if err != nil {
			return err
		}
		instruction, e := scheduleExpand(s.Instruction, local)
		if e != nil {
			return e
		}
		run, err = enqueueFollowUp(st, s, t, origin, instruction)
		if err != nil {
			return err
		}
		r.Outcome = "followed_up"
	} else {
		if s.Template == nil {
			return invalid("invalid_template", "缺少工作模板")
		}
		q, e := s.Template.write(local, false)
		if e != nil {
			return e
		}
		run, err = scheduledRoot(st, q, origin)
		if err != nil {
			return err
		}
		idx.sources[run.WorkID] = s.ID
		idx.unfinished[s.ID] = append(idx.unfinished[s.ID], run.WorkID)
		r.Outcome = "created"
	}
	idx.add(run)
	r.WorkID, r.RunID = run.WorkID, run.ID
	return nil
}

// A new root can never reuse prior work, bindings or runs. Stage only the
// affected maps, then merge after verifying the assignment really enqueued.
// A single bad template must not leave a numbered orphan or block its peers.
func scheduledRoot(st *State, q WorkWrite, origin ScheduleOrigin) (Run, error) {
	if st.Routing != nil && !v2(st) && st.Routing.Ref[1] == "" {
		return Run{}, invalid("launcher_missing", "未配置执行启动器")
	}
	stage := *st
	stage.Works = map[string]Work{}
	stage.Bindings = map[string]Binding{}
	stage.Activities = map[string]Activity{}
	stage.Runs = map[string]Run{}
	stage.Pins = map[string]map[string]Selection{}
	stage.Schedules = nil
	result, err := workWrite(&stage, "", q, nil, false)
	if err != nil {
		return Run{}, err
	}
	res := result.(map[string]any)
	w := res["entity"].(Work)
	targets := res["trigger_result"].([]Target)
	if len(targets) != 1 || targets[0].Outcome != "enqueued" || len(stage.Runs) != 1 {
		return Run{}, invalid("assignment_failed", "未能为定时工作创建执行")
	}
	run, ok := stage.Runs[targets[0].RunID]
	if !ok || run.Status != "queued" || run.WorkID != w.ID || run.Binding != w.Binding {
		return Run{}, invalid("assignment_failed", "未能核对首次执行")
	}
	w.Schedule, run.Schedule = &origin, &origin
	st.Number = stage.Number
	st.Works[w.ID], st.Runs[run.ID] = w, run
	maps.Copy(st.Activities, stage.Activities)
	maps.Copy(st.Bindings, stage.Bindings)
	maps.Copy(st.Pins, stage.Pins)
	activity(st, w.ID, run.TeamID, run.ID, "scheduled", "定时创建 · "+origin.Name)
	return run, nil
}
