package frigate

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
	Status  int    `json:"-"`
}

func (p *problem) Error() string          { return p.Code + ": " + p.Message }
func invalid(code, message string) error  { return &problem{Code: code, Message: message, Status: 422} }
func conflict(code, message string) error { return &problem{Code: code, Message: message, Status: 409} }
func missing() error                      { return &problem{Code: "not_found", Message: "记录不存在", Status: 404} }
func forbidden() error {
	return &problem{Code: "forbidden", Message: "没有权限执行此操作", Status: 403}
}
func revision(actual, expected int) error {
	if actual != expected {
		return conflict("revision_conflict", "记录已更新，请刷新后重试")
	}
	return nil
}
func checkSpec(st *State, s Spec) error {
	if err := safeSpec(s); err != nil {
		return err
	}
	if err := validateEngine(st, s.Execution); err != nil {
		return err
	}
	if err := checkPersonalModel(st, s); err != nil {
		return err
	}
	if norm(s.Identity.Name) == "" || len(s.Identity.Name) > 160 {
		return invalid("invalid_agent_name", "请填写 Agent 名称，长度不超过 160 字节")
	}
	if s.Execution.Concurrency < 0 || s.Execution.Concurrency > 20 || s.Execution.Timeout < 0 || s.Execution.Timeout > 86400 {
		return invalid("invalid_execution_limits", "执行并发或超时超出允许范围")
	}
	for _, group := range [][]ResourceBinding{s.Skills, s.MCP, s.Knowledge} {
		for _, r := range group {
			if norm(r.Ref) == "" {
				return invalid("invalid_resource", "资源引用不能为空")
			}
		}
	}
	return nil
}
func changeSpec(d Draft, s Spec) Draft { d.Spec = s; d.Revision++; d.Updated = now(); return d }

type AgentView struct {
	Agent
	Identity  Identity `json:"identity"`
	Release   string   `json:"release_status"`
	VersionNo int      `json:"version_no,omitempty"`
	Running   int      `json:"active_runs"`
}

func agentView(st *State, a Agent) AgentView {
	d := st.Drafts[a.ID]
	view := AgentView{Agent: a, Identity: d.Spec.Identity, Release: "unpublished"}
	if v, ok := st.Versions[a.Published]; ok {
		view.Identity = v.Spec.Identity
		view.VersionNo = v.Number
		view.Release = "published"
		if !reflect.DeepEqual(d.Spec, v.Spec) {
			view.Release = "has_draft"
		}
	}
	if a.Archived {
		view.Release = "archived"
	}
	for _, r := range st.Runs {
		if r.AgentID == a.ID && r.Purpose == "work" && active(r) {
			view.Running++
		}
	}
	return view
}
func published(st *State, aid string) (Version, error) {
	a, ok := st.Agents[aid]
	if !ok || a.Archived {
		return Version{}, invalid("agent_archived", "Agent 不存在或已归档")
	}
	v, ok := st.Versions[a.Published]
	if !ok {
		return Version{}, invalid("agent_not_published", "Agent 还没有正式版本")
	}
	return v, nil
}
func createAgent(st *State, s Spec) (AgentView, error) {
	if err := checkSpec(st, s); err != nil {
		return AgentView{}, err
	}
	t := now()
	a := Agent{ID: id(), Revision: 1, Created: t, CreatedBy: actorName(st), UpdatedBy: actorName(st)}
	st.Agents[a.ID] = a
	st.Drafts[a.ID] = Draft{AgentID: a.ID, Spec: s, Revision: 1, Updated: t}
	return agentView(st, a), nil
}
func publish(st *State, aid string, expected int) (Version, error) {
	a, ok := st.Agents[aid]
	if !ok {
		return Version{}, missing()
	}
	if a.Archived {
		return Version{}, conflict("agent_archived", "请恢复 Agent 后再发布")
	}
	d := st.Drafts[aid]
	if err := revision(d.Revision, expected); err != nil {
		return Version{}, err
	}
	if err := checkSpec(st, d.Spec); err != nil {
		return Version{}, err
	}
	if v2(st) {
		if _, err := selectionFor(st, Work{}, d.Spec); err != nil {
			return Version{}, err
		}
	}
	prev := st.Versions[a.Published]
	if prev.ID != "" && reflect.DeepEqual(prev.Spec, d.Spec) {
		return prev, nil
	}
	v := Version{ID: id(), AgentID: aid, PublishedBy: actorName(st), Number: prev.Number + 1, Schema: 1, Spec: d.Spec, Published: now()}
	st.Versions[v.ID] = v
	a.Published = v.ID
	a.UpdatedBy = actorName(st)
	a.Revision++
	d.Base = v.ID
	st.Agents[aid] = a
	st.Drafts[aid] = d
	return v, nil
}
func archiveAgent(st *State, a Agent, archive bool) error {
	if archive {
		refs := scheduleReferences(st, "agent", a.ID)
		for _, t := range st.Teams {
			if !t.Archived && memberOf(t, a.ID) {
				refs = append(refs, t.Name)
			}
		}
		for _, w := range st.Works {
			if w.Archived || closed(w) {
				continue
			}
			b := st.Bindings[w.Binding]
			if w.AssigneeType == "agent" && w.AssigneeID == a.ID || b.Versions[a.ID] != "" {
				refs = append(refs, w.Identifier)
			}
		}
		for _, r := range st.Runs {
			if r.AgentID == a.ID && active(r) {
				refs = append(refs, r.ID)
			}
		}
		if len(refs) > 0 {
			return &problem{Code: "agent_in_use", Message: "请先处理仍在使用此 Agent 的记录", Details: refs, Status: 409}
		}
	}
	a.Archived = archive
	a.UpdatedBy = actorName(st)
	a.Revision++
	st.Agents[a.ID] = a
	return nil
}
func memberOf(t Team, aid string) bool {
	return slices.ContainsFunc(t.Members, func(m Member) bool { return m.AgentID == aid })
}
func checkTeam(st *State, t *Team) error {
	t.Name = norm(t.Name)
	if t.Name == "" || len(t.Name) > 160 {
		return invalid("invalid_team_name", "请填写 Team 名称，长度不超过 160 字节")
	}
	if t.Leader == "" {
		return invalid("leader_required", "请选择队长")
	}
	if !memberOf(*t, t.Leader) {
		t.Members = append([]Member{{AgentID: t.Leader}}, t.Members...)
	}
	seen := map[string]bool{}
	for _, m := range t.Members {
		if seen[m.AgentID] {
			return invalid("duplicate_member", "Team 成员不能重复")
		}
		version, err := published(st, m.AgentID)
		if err != nil {
			return err
		}
		if err := checkPersonalModel(st, version.Spec); err != nil {
			return err
		}
		seen[m.AgentID] = true
	}
	return nil
}
func actorName(st *State) string {
	p := st.Principal
	if p.Name != "" {
		return p.Name
	}
	if p.ID == "shared" && st.Access.Mode != "" {
		return "自动化"
	}
	if u, ok := st.Access.Accounts[p.ID]; ok {
		return u.Name
	}
	if strings.HasPrefix(p.ID, "open:") {
		return "共享管理员"
	}
	if p.ID != "" {
		return p.ID
	}
	return "系统"
}
func activity(st *State, work, team, run, kind, detail string) {
	a := Activity{ID: id(), ActorName: actorName(st), WorkID: work, TeamID: team, RunID: run, Type: kind, Detail: detail, Created: now()}
	st.Activities[a.ID] = a
}
func decode[T any](raw json.RawMessage) (T, error) {
	var value T
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, invalid("invalid_json", "请求参数格式无效")
	}
	return value, nil
}
func merge[T any](old T, raw json.RawMessage) (T, error) {
	// Unmarshal into the existing value to preserve omitted fields.
	if err := json.Unmarshal(raw, &old); err != nil {
		return old, invalid("invalid_json", "请求参数格式无效")
	}
	return old, nil
}
func label(st *State, typ, key string) string {
	if typ == "team" {
		return st.Teams[key].Name
	}
	return agentView(st, st.Agents[key]).Identity.Name
}
func match(q string, values ...string) bool {
	return strings.Contains(strings.ToLower(strings.Join(values, " ")), strings.ToLower(q))
}
func noTarget(reason string) []Target { return []Target{{Outcome: "suppressed", Reason: reason}} }
func triggerResponse(entity any, targets []Target) map[string]any {
	return map[string]any{"entity": entity, "trigger_result": targets}
}
func triggerDetail(w Work) string { return fmt.Sprintf("%s · %s", w.Identifier, w.Title) }
