package frigate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type Target struct {
	TargetScope
	Members   []MemberPreview `json:"members,omitempty"`
	pins      map[string]Selection
	route     string
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`
	VersionID string `json:"agent_version_id,omitempty"`
	VersionNo int    `json:"version_no,omitempty"`
	Context   string `json:"context_ref,omitempty"`
	Source    string `json:"source,omitempty"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	Warning   string `json:"warning,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	binding   Binding
	thread    string
}

type WorkWrite struct {
	Environment  *string      `json:"environment_ref"`
	Directory    *string      `json:"directory"`
	Title        *string      `json:"title"`
	Description  *string      `json:"description"`
	Acceptance   *string      `json:"acceptance_criteria"`
	Status       *string      `json:"status"`
	Priority     *string      `json:"priority"`
	AssigneeType *string      `json:"assignee_type"`
	AssigneeID   *string      `json:"assignee_id"`
	Parent       *string      `json:"parent_work_id"`
	Inputs       *[]Reference `json:"inputs"`
	Result       *string      `json:"result_comment_id"`
	Suppress     bool         `json:"suppress_run"`
	Revision     int          `json:"expected_revision"`
	Preview      string       `json:"preview_revision"`
	WorkID       string       `json:"work_id"`
}

func changeWork(st *State, w Work, q WorkWrite) (Work, error) {
	fields := []struct {
		from *string
		to   *string
	}{
		{q.Environment, &w.Environment}, {q.Directory, &w.Directory},
		{q.Title, &w.Title}, {q.Description, &w.Description}, {q.Acceptance, &w.Acceptance},
		{q.Status, &w.Status}, {q.Priority, &w.Priority}, {q.AssigneeID, &w.AssigneeID}, {q.AssigneeType, &w.AssigneeType}, {q.Parent, &w.Parent}, {q.Result, &w.Result},
	}
	for _, field := range fields {
		if field.from != nil {
			*field.to = *field.from
		}
	}
	if q.Inputs != nil {
		w.Inputs = *q.Inputs
	}
	if w.ID == "" && w.Parent != "" && q.Environment == nil {
		parent := st.Works[w.Parent]
		w.Environment = parent.Environment
		if q.Directory == nil {
			w.Directory = parent.Directory
		}
	}
	if w.ID != "" && q.Environment != nil && st.Works[w.ID].Environment != w.Environment && q.Directory == nil {
		w.Directory = ""
	}
	if w.ID == "" && w.Parent != "" && (w.Environment != st.Works[w.Parent].Environment || w.Directory != st.Works[w.Parent].Directory) {
		w.Independent = true
	}
	if norm(w.Title) == "" || len(w.Title) > 400 {
		return w, invalid("invalid_title", "请填写标题，长度不超过 400 字节")
	}
	if !among(w.Status, "backlog", "todo", "in_progress", "in_review", "done", "blocked", "cancelled") {
		return w, invalid("invalid_status_transition", "Work 状态无效")
	}
	if !among(w.Priority, "none", "low", "medium", "high", "urgent") {
		return w, invalid("invalid_priority", "优先级无效")
	}
	if w.AssigneeID == "" {
		w.AssigneeType = ""
	}
	if w.AssigneeID != "" {
		if w.AssigneeType == "agent" {
			if _, err := published(st, w.AssigneeID); err != nil {
				return w, err
			}
		} else if w.AssigneeType == "team" {
			if t, ok := st.Teams[w.AssigneeID]; !ok || t.Archived {
				return w, invalid("invalid_assignee", "Team 不存在或已归档")
			}
		} else {
			return w, invalid("invalid_assignee", "负责人必须是 Agent 或 Team")
		}
	}
	for p := w.Parent; p != ""; {
		parent, ok := st.Works[p]
		if !ok || p == w.ID {
			return w, invalid("invalid_parent", "父 Work 无效或包含循环关联")
		}
		p = parent.Parent
	}
	if w.Result != "" {
		if c, ok := st.Comments[w.Result]; !ok || c.WorkID != w.ID || c.Removed {
			return w, invalid("invalid_result", "结果评论不属于当前 Work")
		}
	}
	for _, v := range w.Inputs {
		if err := checkReference(v); err != nil {
			return w, err
		}
	}
	return w, nil
}
func checkReference(v Reference) error {
	if norm(v.Value) == "" || !among(v.Kind, "text", "link", "file", "directory", "report", "build", "commit", "test", "document") {
		return invalid("invalid_reference", "请选择有效类型并填写内容或引用")
	}
	return nil
}
func rootOf(st *State, w Work) string {
	for w.Parent != "" {
		p, ok := st.Works[w.Parent]
		if !ok {
			break
		}
		w = p
	}
	return w.ID
}
func nextBinding(st *State, w Work, typ, owner, kind string) (Binding, error) {
	b := Binding{Kind: kind, WorkID: w.ID, Scope: w.Binding, OwnerType: typ, OwnerID: owner, Versions: map[string]string{}}
	if typ == "team" {
		t, ok := st.Teams[owner]
		if !ok || t.Archived {
			return b, invalid("invalid_assignee", "Team 不可用")
		}
		b.Team = &t
		for _, m := range t.Members {
			v, err := published(st, m.AgentID)
			if err != nil {
				return b, err
			}
			b.Versions[m.AgentID] = v.ID
		}
	} else {
		v, err := published(st, owner)
		if err != nil {
			return b, err
		}
		b.Versions[owner] = v.ID
	}
	return b, nil
}
func ownerBinding(st *State, w Work) (Binding, error) {
	if b, ok := st.Bindings[w.Binding]; ok {
		return b, nil
	}
	if w.Parent != "" && w.AssigneeType == "agent" && !w.Independent {
		p := st.Works[w.Parent]
		b := st.Bindings[p.Binding]
		if b.Versions[w.AssigneeID] != "" {
			return Binding{WorkID: w.ID, Kind: "owner", Source: b.ID, Team: b.Team, OwnerType: "agent", OwnerID: w.AssigneeID, Versions: b.Versions}, nil
		}
	}
	return nextBinding(st, w, w.AssigneeType, w.AssigneeID, "owner")
}
func materialize(st *State, w *Work, b Binding) Binding {
	if b.ID != "" {
		return b
	}
	for _, old := range st.Bindings {
		if b.Kind != "owner" && old.Kind == b.Kind && old.Scope == b.Scope && old.WorkID == b.WorkID && old.OwnerID == b.OwnerID && old.OwnerType == b.OwnerType {
			return old
		}
	}
	b.ID = id()
	b.Created = now()
	st.Bindings[b.ID] = b
	if b.Kind == "owner" && w.ID == b.WorkID {
		w.Binding = b.ID
		st.Works[w.ID] = *w
	}
	return b
}
func target(st *State, b Binding, aid, source string) Target {
	v := st.Versions[b.Versions[aid]]
	context := b.ID
	if context == "" {
		context = strings.Join([]string{b.Kind, b.OwnerType, b.OwnerID, b.Scope}, ":")
	}
	return Target{AgentID: aid, AgentName: v.Spec.Identity.Name, VersionID: v.ID, VersionNo: v.Number,
		Source: source, Outcome: "enqueued", Context: context, binding: b}
}
func bindingTarget(st *State, b Binding, source string) Target {
	aid := b.OwnerID
	if b.OwnerType == "team" && b.Team != nil {
		aid = b.Team.Leader
	}
	return target(st, b, aid, source)
}
func assignmentTargets(st *State, prev, w Work, q WorkWrite) []Target {
	if q.Suppress {
		return noTarget("本次不启动")
	}
	if w.AssigneeID == "" {
		return noTarget("尚未分配负责人")
	}
	if w.Status == "backlog" {
		return noTarget("Work 在 Backlog 中")
	}
	if prev.ID != "" && prev.AssigneeID == w.AssigneeID && prev.AssigneeType == w.AssigneeType && prev.Environment == w.Environment && prev.Directory == w.Directory &&
		!(prev.Status == "backlog" && !closed(w)) {
		return noTarget("此更新不会启动执行")
	}
	b, err := ownerBinding(st, w)
	if err != nil {
		return []Target{{Outcome: "unavailable", Reason: err.Error()}}
	}
	t := bindingTarget(st, b, "assignment")
	pinTarget(st, w, &t)
	return []Target{t}
}

func preview(w Work, ts []Target) string {
	type entry struct {
		Agent, Version, Context, Source, Reason string
		VersionMap                              map[string]string
		TeamRevision                            int
		Resources                               string
	}
	targets := make([]entry, 0, len(ts))
	for _, t := range ts {
		teamRevision := 0
		if t.binding.Team != nil {
			teamRevision = t.binding.Team.Revision
		}
		targets = append(targets, entry{t.AgentID, t.VersionID, t.Context, t.Source, t.Reason, t.binding.Versions, teamRevision, digest([]any{t.pins, t.route, t.Outcome})})
	}
	raw, _ := json.Marshal([]any{w.ID, w.Revision, w.Epoch, targets})
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}
func ensurePreview(expected string, w Work, ts []Target) error {
	if expected != "" && expected != preview(w, ts) {
		return conflict("preview_changed", "执行目标或版本已变化，请重新确认")
	}
	return nil
}
func workWrite(st *State, key string, q WorkWrite, actor *Run, dry bool) (any, error) {
	prev := Work{}
	w := Work{Status: "todo", Priority: "none"}
	if key != "" {
		var ok bool
		prev, ok = st.Works[key]
		if !ok || prev.Archived {
			return nil, missing()
		}
		if !dry && actor == nil {
			if err := revision(prev.Revision, q.Revision); err != nil {
				return nil, err
			}
		}
		w = prev
	}
	w, err := changeWork(st, w, q)
	if err != nil {
		return nil, err
	}
	if actor != nil {
		if q.Environment != nil || q.Directory != nil || !canAgentWrite(st, *actor, prev, w) {
			return nil, forbidden()
		}
	}
	if prev.AssigneeID != w.AssigneeID || prev.AssigneeType != w.AssigneeType || prev.Environment != w.Environment || prev.Directory != w.Directory {
		w.Binding = ""
		if prev.ID != "" && prev.AssigneeID != "" && w.Parent != "" {
			w.Independent = true
		}
	}
	if prev.ID != "" && prev.Parent != w.Parent {
		return nil, invalid("parent_immutable", "父 Work 在创建后固定")
	}
	planned := assignmentTargets(st, prev, w, q)
	change, reason := followUpChange(prev, w)
	if dry || q.Preview != "" {
		rev := preview(prev, planned)
		var followUps []FollowUpRef
		if change != "" {
			followUps = affectedFollowUps(st, map[string]bool{w.ID: true}, change == "finished")
			if len(followUps) != 0 {
				rev = digest([]any{rev, followUps})
			}
		}
		if dry {
			reply := map[string]any{"preview_revision": rev, "targets": planned}
			if len(followUps) > 0 {
				reply["follow_ups"] = followUps
			}
			return reply, nil
		}
		if q.Preview != rev {
			return nil, conflict("preview_changed", "执行目标、版本或关联跟进已变化，请重新确认")
		}
	}
	for _, t := range planned {
		if t.Outcome == "unavailable" {
			return nil, invalid("resource_unresolved", t.Reason)
		}
	}
	if prev.ID == "" {
		st.Number++
		w.ID = id()
		w.Identifier = fmt.Sprintf("FRG-%d", st.Number)
		w.Created = now()
		planned = assignmentTargets(st, prev, w, q)
	}
	w.Revision++
	w.UpdatedBy = actorName(st)
	if actor != nil {
		w.UpdatedBy = st.Versions[actor.VersionID].Spec.Identity.Name
	}
	if prev.ID == "" {
		w.CreatedBy = w.UpdatedBy
	}
	w.Updated = now()
	st.Works[w.ID] = w
	if change != "" {
		interruptFollowUps(st, w.ID, change, reason)
		withdrawQueuedFollowUps(st, w.ID, reason)
	}
	activity(st, w.ID, "", "", "work_updated", w.Status)
	if prev.AssigneeID != w.AssigneeID || prev.AssigneeType != w.AssigneeType {
		activity(st, w.ID, "", "", "assignment", label(st, w.AssigneeType, w.AssigneeID))
	}
	if w.Parent != "" && prev.ID == "" {
		activity(st, w.Parent, "", "", "child_created", triggerDetail(w))
	}
	for i := range planned {
		if planned[i].Outcome == "enqueued" {
			enqueue(st, &w, &planned[i], "assignment", "", false)
		}
	}
	if !closed(prev) && closed(w) && w.Parent != "" {
		wakeParent(st, w)
	}
	return triggerResponse(st.Works[w.ID], planned), nil
}

func canAgentWrite(st *State, r Run, prev, next Work) bool {
	if r.Purpose != "work" || r.Observation == "unknown" || r.Status != "running" {
		return false
	}
	own := st.Works[r.WorkID]
	if own.ID == "" || r.Epoch != own.Epoch || own.Archived || closed(own) {
		return false
	}
	b := st.Bindings[r.Binding]
	if prev.ID == "" {
		return r.Leader && own.Binding == r.Binding && next.Parent == own.ID && next.AssigneeType == "agent" &&
			next.AssigneeID != r.AgentID && b.Versions[next.AssigneeID] != "" && !among(next.Status, "done", "cancelled")
	}
	if next.Status == "done" || next.Status == "cancelled" || next.AssigneeID != prev.AssigneeID || next.AssigneeType != prev.AssigneeType {
		return false
	}
	if prev.ID == r.WorkID {
		return prev.Binding == r.Binding && (prev.AssigneeID == r.AgentID || prev.AssigneeType == "team" && r.Leader)
	}
	return r.Leader && prev.Parent == r.WorkID && own.Binding == r.Binding && prev.Binding != "" &&
		st.Bindings[prev.Binding].Source == r.Binding
}
func wakeParent(st *State, child Work) {
	p, ok := st.Works[child.Parent]
	if !ok || closed(p) || p.Archived || p.Binding == "" {
		return
	}
	for _, w := range st.Works {
		if w.Parent == p.ID && !w.Archived && !closed(w) {
			return
		}
	}
	b := st.Bindings[p.Binding]
	// Closing a child runs under the closer's grant. Check it before
	// switching to the parent's historical execution identity.
	if !canUseBinding(st, b) {
		activity(st, p.ID, "", "", "wake_skipped", "个人模型仅允许所有者唤醒，请由本人重新派发")
		return
	}
	saved := st.Principal
	defer func() { st.Principal = saved }()
	if b.Actor != "" || st.Access.Mode != "" {
		principal := Principal{ID: b.Actor, Scope: b.AuthScope, AuthVersion: b.AuthVersion}
		if !canExecute(st, deploymentOf(st), principal) {
			activity(st, p.ID, "", "", "wake_skipped", "原执行授权已失效，请重新派发")
			return
		}
		st.Principal = principal
	}
	t := bindingTarget(st, b, "children_closed")
	if t.VersionID == "" {
		return
	}
	enqueue(st, &p, &t, "children_closed", "", false)
}
func enqueue(st *State, w *Work, t *Target, source, cid string, fresh bool) Run {
	pinTarget(st, *w, t)
	if t.Outcome != "enqueued" {
		return Run{}
	}
	auth := executionVersion(st)
	// A collaborator can dispatch the frozen version with a new identity.
	// Preserve the historical binding for old runs and conversation threads.
	if source == "manual" && t.binding.ID != "" && st.Access.Mode != "" &&
		(t.binding.Actor != st.Principal.ID || t.binding.AuthScope != st.Principal.Scope || t.binding.AuthVersion != auth) {
		t.binding.Scope = t.binding.ID
		t.binding.ID = ""
	}
	if t.binding.ID == "" {
		t.binding.Actor, t.binding.AuthScope, t.binding.AuthVersion = st.Principal.ID, st.Principal.Scope, auth
	}
	previous := w.Binding
	b := materialize(st, w, t.binding)
	if previous != w.Binding && source != followUpTrigger {
		interruptFollowUps(st, w.ID, "paused", "已提前派发给负责人，请重新确认跟进")
	}
	if t.pins != nil && st.Pins[b.ID] == nil {
		st.Pins[b.ID] = t.pins
	}
	v := st.Versions[t.VersionID]
	if v.ID == "" {
		t.Outcome = "unavailable"
		t.Reason = "执行版本不存在"
		return Run{}
	}
	t.Context = b.ID
	tr := Trigger{Type: source, Source: t.Source, CommentID: cid}
	if c, ok := st.Comments[cid]; ok {
		tr.SourceRunID = c.RunID
		tr.Revision = c.Revision
	}
	for _, r := range st.Runs {
		// A timed follow-up can be withdrawn on its own. Never merge in
		// either direction, but keep the same resumable conversation lane.
		if source != followUpTrigger && r.FollowUp == nil && !fresh && r.Actor == st.Principal.ID && r.AuthScope == st.Principal.Scope && r.AuthVersion == auth && r.Launcher == t.route && r.Status == "queued" && r.WorkID == w.ID && r.Binding == b.ID && r.AgentID == t.AgentID && r.Thread == t.thread && r.Epoch == w.Epoch && r.RetryOf == "" {
			if cid != "" && !slices.Contains(r.Covered, cid) {
				r.Covered = append(r.Covered, cid)
				r.CommentID = cid
				r.Triggers = append(r.Triggers, tr)
			} else if cid == "" && !slices.Contains(r.Triggers, tr) {
				r.Triggers = append(r.Triggers, tr)
			}
			st.Runs[r.ID] = r
			t.RunID = r.ID
			t.Outcome = "coalesced"
			return r
		}
	}
	r := Run{ID: id(), Purpose: "work", WorkID: w.ID, Epoch: w.Epoch, AgentID: v.AgentID, VersionID: v.ID, VersionNo: v.Number, Binding: b.ID,
		Thread: t.thread, Status: "queued", Trigger: source, CommentID: cid, Config: v.Spec, Attempt: 1, Created: now(), Fresh: fresh}
	if b.Team != nil {
		r.TeamID = b.Team.ID
		r.Leader = b.Team.Leader == v.AgentID && b.OwnerType == "team"
	}
	if cid != "" {
		r.Covered = []string{cid}
	}
	r.Triggers = []Trigger{tr}
	pin := st.Pins[b.ID][r.AgentID]
	if err := stampRun(st, &r, &pin); err != nil {
		t.Outcome, t.Reason = "unavailable", err.Error()
		return Run{}
	}
	st.Runs[r.ID] = r
	t.RunID = r.ID
	return r
}
