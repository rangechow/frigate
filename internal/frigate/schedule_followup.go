package frigate

import (
	"slices"
	"strings"
	"time"
)

const followUpTrigger = "scheduled_follow_up"

// FollowUpRef is a projection for Work pages and stop previews. Never put the
// schedule draft, instruction or permissions in the Work sent to an executor.
type FollowUpRef struct {
	ID       string     `json:"id"`
	WorkID   string     `json:"work_id"`
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Revision int        `json:"revision"`
	Next     *time.Time `json:"next_fire_at,omitempty"`
	Timezone string     `json:"timezone"`
}

func followUpRef(s WorkSchedule) FollowUpRef {
	return FollowUpRef{ID: s.ID, WorkID: s.WorkID, Name: s.Name, State: s.Status, Revision: s.Revision, Next: s.Next, Timezone: s.Rule.Timezone}
}

func activeFollowUps(st *State) map[string]*FollowUpRef {
	refs := make(map[string]*FollowUpRef)
	for _, s := range st.Schedules {
		if s.Action == "follow_up" && s.Status == "active" {
			ref := followUpRef(s)
			refs[s.WorkID] = &ref
		}
	}
	return refs
}

func affectedFollowUps(st *State, scope map[string]bool, closing bool) []FollowUpRef {
	result := []FollowUpRef{}
	for _, s := range st.Schedules {
		if s.Action == "follow_up" && scope[s.WorkID] && (s.Status == "active" || closing && among(s.Status, "paused", "needs_attention")) {
			result = append(result, followUpRef(s))
		}
	}
	slices.SortFunc(result, func(a, b FollowUpRef) int { return strings.Compare(a.ID, b.ID) })
	return result
}

// The work revision changes when its text changes. Its binding may change
// without a revision bump. Keep the actual execution conditions separately.
type FollowUpTarget struct {
	AssigneeType string `json:"assignee_type"`
	AssigneeID   string `json:"assignee_id"`
	Binding      string `json:"binding_id,omitempty"`
	Source       string `json:"source_binding_id,omitempty"`
	Environment  string `json:"environment_ref,omitempty"`
	Directory    string `json:"directory,omitempty"`
	Epoch        int    `json:"execution_epoch"`
}

func followUpSnapshot(w Work, b Binding) *FollowUpTarget {
	return &FollowUpTarget{AssigneeType: w.AssigneeType, AssigneeID: w.AssigneeID, Binding: w.Binding, Source: b.Source, Environment: w.Environment, Directory: w.Directory, Epoch: w.Epoch}
}

// Resolves a first assignment without reserving a version. For a bound Work,
// failure to find its exact binding must never fall back to the newest release.
func followUpTarget(st *State, w Work) (*FollowUpTarget, Target, error) {
	if w.Archived || !among(w.Status, "todo", "in_progress", "blocked") || w.AssigneeID == "" || !among(w.AssigneeType, "agent", "team") {
		return nil, Target{}, invalid("follow_up_unavailable", "仅有负责人的待办、进行中或已阻塞工作可定时跟进")
	}
	if st.Principal.ID != "shared" || st.Principal.Scope != "user" {
		return nil, Target{}, forbidden()
	}
	if w.Binding != "" && st.Bindings[w.Binding].ID != w.Binding {
		return nil, Target{}, invalid("binding_missing", "原负责人绑定已失效，请先重新分配")
	}
	b, err := ownerBinding(st, w)
	if err != nil {
		return nil, Target{}, err
	}
	if b.WorkID != w.ID || b.Kind != "owner" || b.OwnerType != w.AssigneeType || b.OwnerID != w.AssigneeID {
		return nil, Target{}, invalid("binding_changed", "工作与负责人绑定不一致，请重新分配")
	}
	// Inherited versions and pins carry the original binding's authority.
	for _, key := range []string{b.ID, b.Source} {
		if key == "" {
			continue
		}
		bound := st.Bindings[key]
		shared := bound.Actor == "shared" && bound.AuthScope == "user" && bound.AuthVersion == executionVersion(st)
		if bound.ID != key || !shared && !automationOwnsBinding(st, bound) {
			return nil, Target{}, invalid("follow_up_identity", "当前执行绑定不可由普通共享身份继续，请由原操作者手动处理")
		}
		if v2(st) != (st.Pins[key] != nil) {
			return nil, Target{}, invalid("runtime_changed", "工作原有的执行协议或资源绑定已失效")
		}
	}
	if w.AssigneeType == "team" {
		team, ok := st.Teams[w.AssigneeID]
		if !ok || team.Archived || b.Team == nil || b.Team.ID != team.ID {
			return nil, Target{}, invalid("invalid_assignee", "团队不可用或缺少原团队配置")
		}
	}
	t := bindingTarget(st, b, followUpTrigger)
	agent, ok := st.Agents[t.AgentID]
	if !ok || agent.Archived || t.VersionID == "" || st.Versions[t.VersionID].AgentID != t.AgentID {
		return nil, Target{}, invalid("agent_archived", "负责人或原执行版本已不可用")
	}
	pinTarget(st, w, &t)
	if t.Outcome != "enqueued" {
		return nil, Target{}, invalid("resource_unresolved", t.Reason)
	}
	if !v2(st) {
		if st.Routing != nil && t.route == "" {
			return nil, Target{}, invalid("launcher_missing", "未配置 v1 启动器")
		}
		t.Warning = "使用 v1 启动器，请确认正式工作能读取 message 中的跟进要求。"
	}
	return followUpSnapshot(w, b), t, nil
}

func validateFollowUp(st *State, s WorkSchedule) (Target, error) {
	w, ok := st.Works[s.WorkID]
	if !ok {
		return Target{}, missing()
	}
	current, t, err := followUpTarget(st, w)
	if err != nil {
		return Target{}, err
	}
	if s.Target == nil || *current != *s.Target {
		return Target{}, conflict("follow_up_changed", "工作负责人、执行绑定或停止范围已变化，请重新确认跟进")
	}
	return t, nil
}

func enqueueFollowUp(st *State, s *WorkSchedule, t Target, origin ScheduleOrigin, instruction string) (Run, error) {
	if norm(instruction) == "" {
		return Run{}, invalid("invalid_instruction", "请填写跟进要求")
	}
	w := st.Works[s.WorkID]
	before := w
	r := enqueue(st, &w, &t, followUpTrigger, "", false)
	if r.ID == "" || r.WorkID != s.WorkID || t.Outcome != "enqueued" {
		// enqueue can materialize a first binding before stamping its Run.
		// A failed occurrence must not affect the rest of a committed batch.
		if w.Binding != before.Binding {
			delete(st.Bindings, w.Binding)
			delete(st.Pins, w.Binding)
			st.Works[s.WorkID] = before
		}
		return Run{}, invalid("resource_unresolved", t.Reason)
	}
	// The first scheduled assignment may just have materialized its owner.
	// Store that exact snapshot on both future occurrences and this Run.
	s.Target = followUpSnapshot(w, st.Bindings[r.Binding])
	r.FollowUp = s.Target
	r.Schedule = &origin
	r.Triggers[0].OccurrenceID = origin.OccurrenceID
	r.Triggers[0].Content = instruction
	st.Runs[r.ID] = r
	activity(st, w.ID, r.TeamID, r.ID, followUpTrigger, "定时跟进 · "+s.Name)
	return r, nil
}

func followUpChange(before, after Work) (string, string) {
	if before.ID == "" {
		return "", ""
	}
	switch {
	case closed(after) && !closed(before):
		return "finished", "目标工作已完成或取消"
	case before.AssigneeID != after.AssigneeID || before.AssigneeType != after.AssigneeType || before.Directory != after.Directory || before.Environment != after.Environment:
		return "paused", "负责人或环境已变更，请重新确认跟进"
	case before.Status != after.Status && among(after.Status, "backlog", "in_review"):
		return "paused", "工作已移至待整理或待验收"
	}
	return "", ""
}

func interruptFollowUps(st *State, wid, status, reason string) {
	for _, s := range st.Schedules {
		if s.WorkID == wid && s.Action == "follow_up" && (s.Status == "active" || status == "finished" && among(s.Status, "paused", "needs_attention")) {
			transitionSchedule(st, s, status, reason, now())
		}
	}
}

func withdrawFollowUp(st *State, r Run, reason string) {
	stopExecution(st, &r, "scheduler")
	r.Reason, r.Error = "follow_up_invalidated", reason
	st.Runs[r.ID] = r
	activity(st, r.WorkID, r.TeamID, r.ID, "follow_up_withdrawn", reason)
}

func withdrawQueuedFollowUps(st *State, wid, reason string) {
	if len(st.Schedules) == 0 {
		return
	}
	for _, r := range st.Runs {
		if r.FollowUp != nil && r.WorkID == wid && r.Status == "queued" {
			withdrawFollowUp(st, r, reason)
		}
	}
}

// A queued occurrence outlives pause, edit, or completion of the plan. Check
// the original request's authorization, never the latest schedule template.
func validateFollowUpRun(st *State, r Run) error {
	if r.Actor != "shared" || r.AuthScope != "user" || r.Schedule == nil || r.Reason == "follow_up_invalidated" {
		return conflict("follow_up_invalidated", "原跟进已失效，请重新安排")
	}
	if len(r.Triggers) != 1 || r.Triggers[0].Type != followUpTrigger || norm(r.Triggers[0].Content) == "" {
		return invalid("invalid_instruction", "缺少原跟进指令，请重新安排")
	}
	saved := st.Principal
	defer func() { st.Principal = saved }()
	st.Principal = runPrincipal(r)
	t, err := validateFollowUp(st, WorkSchedule{WorkID: r.WorkID, Target: r.FollowUp})
	if err != nil {
		return err
	}
	if t.AgentID != r.AgentID || t.VersionID != r.VersionID || t.binding.ID != r.Binding || t.route != r.Launcher || v2(st) != (r.Protocol == 2) {
		return conflict("follow_up_invalidated", "原执行入口或绑定已失效，请重新安排")
	}
	if r.Protocol == 2 {
		if r.Plan == nil {
			return invalid("resource_unresolved", "跟进缺失执行计划")
		}
		return validatePin(st, r.Plan.Selection, r.Config)
	}
	return nil
}
