package frigate

import (
	"slices"
	"strings"
	"time"
)

// A schedule stores stable identities, never an executable or credentials.
// Follow-ups additionally capture the authority of the original assignment.
type WorkSchedule struct {
	CodexGrant          *automationGrant  `json:"codex_grant,omitempty"`
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Action              string            `json:"action"`
	Status              string            `json:"state"`
	Rule                ScheduleRule      `json:"rule"`
	Overlap             string            `json:"overlap,omitempty"`
	Template            *ScheduleTemplate `json:"template,omitempty"`
	WorkID              string            `json:"work_id,omitempty"`
	Instruction         string            `json:"instruction,omitempty"`
	Target              *FollowUpTarget   `json:"target,omitempty"`
	AssigneeType        string            `json:"assignee_type"`
	AssigneeID          string            `json:"assignee_id"`
	Revision            int               `json:"revision"`
	Next                *time.Time        `json:"next_fire_at,omitempty"`
	Through             *time.Time        `json:"processed_through,omitempty"`
	RetryAt             *time.Time        `json:"retry_at,omitempty"`
	Last                *ScheduleRecord   `json:"last_occurrence,omitempty"`
	Reason              string            `json:"reason,omitempty"`
	Created             time.Time         `json:"created_at"`
	Updated             time.Time         `json:"updated_at"`
	CreatedBy           string            `json:"created_by"`
	UpdatedBy           string            `json:"updated_by"`
	Totals              scheduleTotals    `json:"totals"`
	ConsecutiveMisses   int               `json:"consecutive_misses,omitempty"`
	ConsecutiveFailures int               `json:"consecutive_failures,omitempty"`
}

type ScheduleTemplate struct {
	Title        string      `json:"title"`
	Description  string      `json:"description"`
	Acceptance   string      `json:"acceptance_criteria,omitempty"`
	Priority     string      `json:"priority"`
	AssigneeType string      `json:"assignee_type"`
	AssigneeID   string      `json:"assignee_id"`
	Inputs       []Reference `json:"inputs,omitempty"`
	Environment  string      `json:"environment_ref,omitempty"`
	Directory    string      `json:"directory,omitempty"`
}

type ScheduleOrigin struct {
	ScheduleID   string    `json:"schedule_id"`
	Name         string    `json:"name"`
	OccurrenceID string    `json:"occurrence_id"`
	Mode         string    `json:"mode"`
	Timezone     string    `json:"timezone"`
	Action       string    `json:"action"`
	Revision     int       `json:"revision"`
	ScheduledFor time.Time `json:"scheduled_for_utc"`
	DispatchedAt time.Time `json:"dispatched_at"`
}

// Only change records carry a snapshot. Occurrences retain the original
// dispatch decision; Run and Work status are projected when reading.
type ScheduleRecord struct {
	ActorName     string        `json:"actor_name,omitempty"`
	ID            string        `json:"id"`
	ScheduleID    string        `json:"schedule_id"`
	Kind          string        `json:"kind"`
	Mode          string        `json:"mode,omitempty"`
	Timezone      string        `json:"timezone,omitempty"`
	ReasonCode    string        `json:"reason_code,omitempty"`
	Revision      int           `json:"revision"`
	Actor         string        `json:"actor,omitempty"`
	ScheduledFor  *time.Time    `json:"scheduled_for_utc,omitempty"`
	MissedFrom    *time.Time    `json:"missed_from,omitempty"`
	Decided       time.Time     `json:"decided_at"`
	Outcome       string        `json:"outcome"`
	Reason        string        `json:"reason,omitempty"`
	WorkID        string        `json:"work_id,omitempty"`
	Identifier    string        `json:"identifier,omitempty"`
	RunID         string        `json:"run_id,omitempty"`
	BlockingWorks []string      `json:"blocking_work_ids,omitempty"`
	BlockingRuns  []string      `json:"blocking_run_ids,omitempty"`
	Snapshot      *WorkSchedule `json:"snapshot,omitempty"`
	WorkStatus    string        `json:"work_status,omitempty"`
	RunStatus     string        `json:"run_status,omitempty"`
	Started       *time.Time    `json:"started_at,omitempty"`
	RunReason     string        `json:"run_reason,omitempty"`
}

type scheduleTotals struct {
	Created    int `json:"created"`
	FollowedUp int `json:"followed_up"`
	Missed     int `json:"missed"`
	Skipped    int `json:"skipped"`
	Failed     int `json:"failed"`
}

func scheduleActor(st *State) string {
	if st.Principal.ID != "" {
		return st.Principal.ID
	}
	return "scheduler"
}

func saveSchedule(st *State, s WorkSchedule, action string, at time.Time) {
	s.Revision++
	s.Updated, s.UpdatedBy = at, scheduleActor(st)
	s.RetryAt = nil
	st.Schedules[s.ID] = s
	snapshot := s
	snapshot.Last = nil
	snapshot.CodexGrant = nil
	st.ScheduleRecords = append(st.ScheduleRecords, ScheduleRecord{ID: id(), ScheduleID: s.ID, Kind: "change", Revision: s.Revision,
		Decided: at, Actor: s.UpdatedBy, ActorName: actorName(st), Timezone: s.Rule.Timezone, Outcome: action, Reason: s.Reason, Snapshot: &snapshot})
}

// Called only on a confirmed terminal transition. A retry belongs to
// the same occurrence, not a second failed scheduled dispatch.
func recordScheduleResult(st *State, r Run) {
	if r.Schedule == nil || r.RetryOf != "" {
		return
	}
	s, ok := st.Schedules[r.Schedule.ScheduleID]
	if !ok {
		return
	}
	if r.Status == "failed" {
		s.ConsecutiveFailures++
	} else {
		s.ConsecutiveFailures = 0
	}
	st.Schedules[s.ID] = s
}

func transitionSchedule(st *State, s WorkSchedule, status, reason string, at time.Time) {
	if among(s.Status, "finished", "archived") && status != "archived" {
		return
	}
	s.Status, s.Reason, s.Next = status, reason, nil
	label := map[string]string{"paused": "暂停", "archived": "归档", "finished": "结束", "needs_attention": "需处理"}
	saveSchedule(st, s, label[status], at)
}

func scheduleReferences(st *State, typ, owner string) []string {
	var refs []string
	for _, s := range st.Schedules {
		if s.Status == "active" && s.AssigneeType == typ && s.AssigneeID == owner {
			refs = append(refs, "定时任务 "+s.Name)
		}
	}
	slices.Sort(refs)
	return refs
}

func scheduleExpand(value string, at time.Time) (string, error) {
	out := strings.NewReplacer("{{scheduled_date}}", at.Format(time.DateOnly), "{{scheduled_at}}", at.Format(time.RFC3339)).Replace(value)
	if strings.Contains(out, "{{") {
		return "", invalid("unknown_variable", "仅支持 {{scheduled_date}} 和 {{scheduled_at}}")
	}
	return out, nil
}

func (t ScheduleTemplate) write(at time.Time, initial bool) (WorkWrite, error) {
	if norm(t.Title) == "" || norm(t.Description) == "" || norm(t.AssigneeID) == "" {
		return WorkWrite{}, invalid("invalid_template", "请填写标题、工作要求并选择负责人")
	}
	if t.Priority == "" {
		t.Priority = "none"
	}
	if !initial {
		for _, f := range []*string{&t.Title, &t.Description, &t.Acceptance} {
			v, err := scheduleExpand(*f, at)
			if err != nil {
				return WorkWrite{}, err
			}
			*f = v
		}
	}
	if len(t.Description)+len(t.Acceptance) > 64<<10 {
		return WorkWrite{}, invalid("invalid_template", "工作要求和验收标准合计限 64 KiB")
	}
	for _, v := range []string{t.Environment, t.Directory} {
		if strings.Contains(v, "{{") || strings.Contains(v, "}}") {
			return WorkWrite{}, invalid("invalid_template", "环境与目录不支持变量")
		}
	}
	return WorkWrite{Title: &t.Title, Description: &t.Description, Acceptance: &t.Acceptance, AssigneeType: &t.AssigneeType, AssigneeID: &t.AssigneeID,
		Priority: &t.Priority, Environment: &t.Environment, Directory: &t.Directory, Inputs: &t.Inputs, Suppress: initial}, nil
}

func scheduleAssignment(st *State, t ScheduleTemplate, at time.Time, initial bool) (WorkWrite, Work, Target, error) {
	q, err := t.write(at, initial)
	if err != nil {
		return q, Work{}, Target{}, err
	}
	w, err := changeWork(st, Work{Status: "todo"}, q)
	if err != nil {
		return q, w, Target{}, err
	}
	// Even a suppressed quick creation must preview its future owner.
	targets := assignmentTargets(st, Work{}, w, WorkWrite{})
	if len(targets) != 1 || targets[0].Outcome != "enqueued" {
		reason := "执行目标不可用"
		if len(targets) == 1 {
			reason = targets[0].Reason
		}
		return q, w, Target{}, invalid("resource_unresolved", reason)
	}
	return q, w, targets[0], nil
}

func scheduleWorkSummary(w Work) Work {
	return Work{ID: w.ID, Title: w.Title, Identifier: w.Identifier, Status: w.Status, Archived: w.Archived,
		AssigneeID: w.AssigneeID, AssigneeType: w.AssigneeType, Revision: w.Revision}
}

// Build the activity index once per batch. The same run can block its
// originating schedule and a follow-up on any ancestor, regardless of actor.
type scheduleIndex struct {
	queued     int
	active     map[string][]string
	unfinished map[string][]string
	parents    map[string]string
	sources    map[string]string
}

func indexSchedules(st *State) *scheduleIndex {
	idx := &scheduleIndex{active: map[string][]string{}, unfinished: map[string][]string{}, parents: map[string]string{}, sources: map[string]string{}}
	for _, w := range st.Works {
		if w.Parent != "" {
			idx.parents[w.ID] = w.Parent
		}
		if w.Schedule != nil {
			idx.sources[w.ID] = w.Schedule.ScheduleID
			if !closed(w) {
				idx.unfinished[w.Schedule.ScheduleID] = append(idx.unfinished[w.Schedule.ScheduleID], w.ID)
			}
		}
	}
	for _, r := range st.Runs {
		if active(r) {
			idx.add(r)
		}
	}
	return idx
}

func (i *scheduleIndex) add(r Run) {
	if r.Status == "queued" && r.Schedule != nil && r.RetryOf == "" {
		i.queued++
	}
	for w := r.WorkID; w != ""; w = i.parents[w] {
		i.active[w] = append(i.active[w], r.ID)
		if sid := i.sources[w]; sid != "" {
			i.active[sid] = append(i.active[sid], r.ID)
		}
	}
}

type scheduleBlocks struct {
	Works []Work `json:"blockers,omitempty"`
	Runs  []Run  `json:"blocking_runs,omitempty"`
}

func (i *scheduleIndex) blocks(st *State, s WorkSchedule) scheduleBlocks {
	var b scheduleBlocks
	key := s.ID
	if s.Action == "follow_up" {
		key = s.WorkID
	}
	seen := map[string]bool{}
	addWork := func(wid string) {
		if !seen[wid] {
			seen[wid] = true
			b.Works = append(b.Works, scheduleWorkSummary(st.Works[wid]))
		}
	}
	for _, rid := range i.active[key] {
		r := st.Runs[rid]
		b.Runs = append(b.Runs, Run{ID: r.ID, WorkID: r.WorkID, Status: r.Status, Observation: r.Observation, AgentID: r.AgentID})
		addWork(r.WorkID)
	}
	if s.Overlap == "skip_unfinished" {
		for _, wid := range i.unfinished[key] {
			addWork(wid)
		}
	}
	slices.SortFunc(b.Works, func(a, c Work) int { return strings.Compare(a.Identifier, c.Identifier) })
	slices.SortFunc(b.Runs, func(a, c Run) int { return strings.Compare(a.ID, c.ID) })
	return b
}

func (b scheduleBlocks) reason() string {
	if len(b.Runs) > 0 {
		return "仍有活跃执行"
	}
	if len(b.Works) > 0 {
		return "前期工作尚未完成或取消"
	}
	return ""
}

func (s WorkSchedule) after(at time.Time) time.Time {
	if s.Through != nil && s.Through.After(at) {
		return *s.Through
	}
	return at
}
