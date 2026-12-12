package frigate

import (
	"strings"
	"time"
)

// Counters reflect retained runs at a point in time. Never expose run IDs,
// wait-reason strings, interaction payloads or any other user-provided labels.
type runMetrics struct {
	Total              int      `json:"total"`
	Queued             int      `json:"queued"`
	Dispatched         int      `json:"dispatched"`
	Running            int      `json:"running"`
	Unknown            int      `json:"unknown"`
	Completed          int      `json:"completed"`
	Failed             int      `json:"failed"`
	Cancelled          int      `json:"cancelled"`
	Stopping           int      `json:"stopping"`
	TimeoutStops       int      `json:"timeout_stops"`
	Overdue            int      `json:"overdue"`
	WorkspaceWaiting   int      `json:"workspace_waiting"`
	EnvironmentWaiting int      `json:"environment_waiting"`
	StartupSamples     int      `json:"startup_samples"`
	AverageStartupMS   *float64 `json:"average_startup_ms"`
	ResumeAttempts     int      `json:"resume_attempts"`
	ResumeSucceeded    int      `json:"resume_succeeded"`
	PendingApprovals   int      `json:"pending_approvals"`
	PendingQuestions   int      `json:"pending_questions"`
}

type executionMetrics struct {
	runMetrics
	Schedules      scheduleMetrics        `json:"schedules"`
	AsOf           time.Time              `json:"as_of"`
	ByProtocol     map[string]*runMetrics `json:"by_protocol"`
	CleanupFailed  int                    `json:"cleanup_failed"`
	CleanupPending int                    `json:"cleanup_pending"`
}

func (m *runMetrics) add(r Run, at time.Time, maxTimeout int) {
	m.Total++
	// Unknown is an observation, but reporting it in an exclusive bucket
	// prevents an indeterminate execution from inflating the running count.
	state := r.Status
	if active(r) && r.Observation == "unknown" {
		state = "unknown"
	}
	switch state {
	case "queued":
		m.Queued++
		switch {
		case strings.HasPrefix(r.WaitReason, "工作区被占用"):
			m.WorkspaceWaiting++
		case r.WaitReason == "环境并发已满":
			m.EnvironmentWaiting++
		}
	case "dispatched":
		m.Dispatched++
	case "running":
		m.Running++
	case "unknown":
		m.Unknown++
	case "completed":
		m.Completed++
	case "failed":
		m.Failed++
	case "cancelled":
		m.Cancelled++
	}
	if among(r.Status, "failed", "cancelled") && (r.CancelledBy == "timeout" || among(r.Reason, "timeout", "execution_timeout")) {
		m.TimeoutStops++
	}
	if active(r) && r.Status != "queued" {
		if r.CancelRequested != nil {
			m.Stopping++
		}
		timeout := r.Config.Execution.Timeout
		if r.Plan != nil {
			timeout = r.Plan.Runtime.Timeout
		}
		if timeout <= 0 {
			timeout = 1800
		}
		if maxTimeout > 0 {
			timeout = min(timeout, maxTimeout)
		}
		if r.Dispatched != nil && !at.Before(r.Dispatched.Add(time.Duration(timeout)*time.Second)) {
			m.Overdue++
		}
	}
	if state == "running" && r.CancelRequested == nil {
		for _, x := range r.Interactions {
			if x.Status != "pending" || !x.Expires.After(at) {
				continue
			}
			switch x.Kind {
			case "approval":
				m.PendingApprovals++
			case "question":
				m.PendingQuestions++
			}
		}
	}
	if r.Started != nil && r.Dispatched != nil && !r.Started.Before(*r.Dispatched) {
		m.StartupSamples++
		if m.AverageStartupMS == nil {
			m.AverageStartupMS = new(float64)
		}
		ms := float64(r.Started.Sub(*r.Dispatched)) / float64(time.Millisecond)
		*m.AverageStartupMS += (ms - *m.AverageStartupMS) / float64(m.StartupSamples)
	}
	if r.Dispatched != nil && r.Plan != nil && r.Plan.Session.Mode == "resume" {
		m.ResumeAttempts++
		if r.Actual != nil && r.Actual.Resumed {
			m.ResumeSucceeded++
		}
	}
}

func collectMetrics(st *State, at time.Time, maxTimeout int) executionMetrics {
	m := executionMetrics{AsOf: at, ByProtocol: map[string]*runMetrics{"v1": {}, "v2": {}}}
	m.Schedules = collectScheduleMetrics(st, at)
	for _, r := range st.Runs {
		group := "v1" // pre-versioned launchers
		switch r.Protocol {
		case 0, 1:
		case 2:
			group = "v2"
		default:
			group = "other"
			if m.ByProtocol[group] == nil {
				m.ByProtocol[group] = &runMetrics{}
			}
		}
		m.add(r, at, maxTimeout)
		m.ByProtocol[group].add(r, at, maxTimeout)
	}
	for _, job := range st.Cleanup {
		if job.Status == "failed" {
			m.CleanupFailed++
		} else {
			m.CleanupPending++
		}
	}
	return m
}

type scheduleMetrics struct {
	scheduleTotals
	Active            int   `json:"active"`
	Due               int   `json:"due"`
	Queued            int   `json:"queued"`
	OldestDelay       int   `json:"oldest_delay_seconds"`
	DispatchSamples   int   `json:"dispatch_samples"`
	AverageDispatchMS int64 `json:"average_dispatch_ms"`
	StartSamples      int   `json:"start_samples"`
	AverageQueueMS    int64 `json:"average_queue_ms"`
}

func collectScheduleMetrics(st *State, at time.Time) scheduleMetrics {
	var m scheduleMetrics
	for _, item := range st.Schedules {
		t := item.Totals
		m.Created += t.Created
		m.FollowedUp += t.FollowedUp
		m.Skipped += t.Skipped
		m.Failed += t.Failed
		m.Missed += t.Missed
		if item.Status == "active" {
			m.Active++
			if !st.ScheduleDisabled && item.Next != nil && !item.Next.After(at) {
				m.Due++
				m.OldestDelay = max(m.OldestDelay, int(at.Sub(*item.Next).Seconds()))
			}
		}
	}
	for _, r := range st.Runs {
		origin := r.Schedule
		if origin == nil || r.RetryOf != "" {
			continue
		}
		if r.Status == "queued" {
			m.Queued++
		}
		if origin.Mode == "auto" {
			m.DispatchSamples++
			m.AverageDispatchMS += max(0, origin.DispatchedAt.Sub(origin.ScheduledFor).Milliseconds())
		}
		if r.Started != nil {
			m.StartSamples++
			m.AverageQueueMS += max(0, r.Started.Sub(origin.DispatchedAt).Milliseconds())
		}
	}
	m.AverageDispatchMS /= int64(max(m.DispatchSamples, 1))
	m.AverageQueueMS /= int64(max(m.StartSamples, 1))
	return m
}
