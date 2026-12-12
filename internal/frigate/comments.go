package frigate

import (
	"slices"
	"strings"
)

type CommentWrite struct {
	Content  string            `json:"content"`
	Parent   string            `json:"parent_comment_id"`
	Kind     string            `json:"comment_type"`
	Mentions []Mention         `json:"mentions"`
	Suppress []string          `json:"suppress_agent_ids"`
	Selected map[string]string `json:"selected_target_contexts"`
	Preview  string            `json:"preview_revision"`
	Revision int               `json:"expected_revision"`
	Delivery string            `json:"delivery"`
}

func threadOf(st *State, c Comment) string {
	for c.Parent != "" {
		p, ok := st.Comments[c.Parent]
		if !ok {
			break
		}
		c = p
	}
	return c.ID
}
func rolesForMention(st *State, w Work, context Binding, m Mention) (Binding, error) {
	if !among(m.Type, "team", "agent") || m.ID == "" {
		return Binding{}, invalid("invalid_mention", "提及目标无效")
	}
	if m.Type == "agent" && context.Versions[m.ID] != "" {
		return context, nil
	}
	if m.Type == "team" && context.OwnerType == "team" && context.OwnerID == m.ID {
		return context, nil
	}
	kind := "direct_mention"
	if m.Type == "team" {
		kind = "guest_team"
	}
	for _, b := range st.Bindings {
		if b.Kind == kind && b.WorkID == w.ID && b.Scope == w.Binding && b.OwnerID == m.ID && b.OwnerType == m.Type {
			return b, nil
		}
	}
	return nextBinding(st, w, m.Type, m.ID, kind)
}
func commentTargets(st *State, w Work, c Comment, actor *Run) []Target {
	if c.Kind == "note" || strings.HasPrefix(norm(c.Body), "/note ") || norm(c.Body) == "/note" {
		return noTarget("仅备注")
	}
	if actor != nil && (actor.Epoch != w.Epoch || closed(w) || w.Archived || actor.CancelRequested != nil) {
		return noTarget("历史回报")
	}
	owner, _ := ownerBinding(st, w)
	context := owner
	thread := ""
	reply := st.Comments[c.Parent]
	if reply.ID != "" {
		thread = threadOf(st, reply)
		if r, ok := st.Runs[reply.RunID]; ok {
			context = st.Bindings[r.Binding]
			thread = r.Thread
		}
	}
	if actor != nil {
		context = st.Bindings[actor.Binding]
		thread = actor.Thread
	}
	out := []Target{}
	if len(c.Mentions) > 0 {
		for _, m := range c.Mentions {
			if actor != nil && (!actor.Leader || m.Type != "agent" || context.Versions[m.ID] == "") {
				out = append(out, Target{AgentID: m.ID, Outcome: "unavailable", Reason: "当前执行不能委派到此目标"})
				continue
			}
			b, err := rolesForMention(st, w, context, m)
			if err != nil {
				out = append(out, Target{AgentID: m.ID, Outcome: "unavailable", Reason: err.Error()})
				continue
			}
			t := bindingTarget(st, b, "mention")
			if m.Type == "agent" {
				t = target(st, b, m.ID, "mention")
			}
			out = append(out, t)
		}
	} else if actor != nil {
		if !actor.Leader && context.Team != nil && context.OwnerType == "team" &&
			(context.Kind == "guest_team" || context.ID == w.Binding) {
			out = append(out, target(st, context, context.Team.Leader, "member_reply"))
		}
	} else if reply.ID != "" {
		if r, ok := st.Runs[reply.RunID]; ok {
			out = append(out, target(st, st.Bindings[r.Binding], r.AgentID, "reply"))
		} else {
			// Retain a participant when following up a human comment in an agent thread.
			var latest Run
			for _, r := range st.Runs {
				if r.WorkID == w.ID && r.Thread == thread && (latest.ID == "" || r.Created.After(latest.Created)) {
					latest = r
				}
			}
			if latest.ID != "" {
				out = append(out, target(st, st.Bindings[latest.Binding], latest.AgentID, "thread"))
			}
		}
	} else if w.AssigneeID != "" && owner.OwnerID != "" {
		out = append(out, bindingTarget(st, owner, "assignee"))
	}
	if len(out) == 0 {
		return noTarget("没有执行目标")
	}
	contexts := map[string]map[string]bool{}
	for _, t := range out {
		if contexts[t.AgentID] == nil {
			contexts[t.AgentID] = map[string]bool{}
		}
		if t.Outcome == "enqueued" {
			contexts[t.AgentID][t.Context] = true
		}
	}
	seen := map[string]bool{}
	results := []Target{}
	for _, t := range out {
		t.thread = thread
		if t.Outcome == "enqueued" {
			switch {
			case actor != nil && t.AgentID == actor.AgentID:
				t.Outcome = "suppressed"
				t.Reason = "Agent 不会唤醒自己"
			case slices.Contains(c.Suppress, t.AgentID):
				t.Outcome = "suppressed"
				t.Reason = "本次不启动"
			case len(contexts[t.AgentID]) > 1 && !contexts[t.AgentID][c.Selected[t.AgentID]]:
				t.Outcome = "needs_context"
				t.Reason = "请选择本次使用的团队角色"
			case len(contexts[t.AgentID]) > 1 && c.Selected[t.AgentID] != t.Context:
				continue
			case t.VersionID == "" || st.Agents[t.AgentID].Archived:
				t.Outcome = "unavailable"
				t.Reason = "Agent 或已绑定的版本不可用"
			}
		}
		key := t.AgentID + ":" + t.Context
		if !seen[key] {
			seen[key] = true
			pinTarget(st, w, &t)
			results = append(results, t)
		}
	}
	return results
}

func writeComment(st *State, w Work, q CommentWrite, actor *Run, dry bool) (any, error) {
	if norm(q.Content) == "" || len(q.Content) > 128000 {
		return nil, invalid("invalid_comment", "评论不能为空或过长")
	}
	if q.Kind == "" {
		q.Kind = "comment"
	}
	if !among(q.Kind, "comment", "note") {
		return nil, invalid("invalid_comment_type", "评论类型无效")
	}
	if q.Parent != "" {
		p, ok := st.Comments[q.Parent]
		if !ok || p.WorkID != w.ID {
			return nil, invalid("invalid_thread", "回复对象不属于此 Work")
		}
	}
	c := Comment{ID: id(), WorkID: w.ID, Parent: q.Parent, Body: q.Content, Kind: q.Kind, Mentions: q.Mentions,
		Suppress: q.Suppress, Selected: q.Selected, Revision: 1, AuthorType: "human", Created: now()}
	if actor != nil {
		c.AuthorType = "agent"
		c.AuthorID = actor.AgentID
		c.RunID = actor.ID
	} else {
		c.AuthorID = st.Principal.ID
		c.AuthorName = actorName(st)
	}
	if q.Delivery == "none" {
		c.Kind = "note"
	}
	ts := commentTargets(st, w, c, actor)
	if dry {
		return map[string]any{"preview_revision": preview(w, ts), "targets": ts}, nil
	}
	if err := ensurePreview(q.Preview, w, ts); err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.Outcome == "needs_context" {
			return nil, conflict("context_required", "一个 Agent 有多个协作角色，请选择本次执行上下文")
		}
	}
	st.Comments[c.ID] = c
	for i := range ts {
		t := &ts[i]
		if t.Outcome != "enqueued" {
			continue
		}
		if t.thread == "" && actor == nil && t.Source == "mention" {
			t.thread = threadOf(st, c)
		}
		enqueue(st, &w, t, "comment", c.ID, false)
	}
	return triggerResponse(c, ts), nil
}
func reviseComment(st *State, c Comment, q CommentWrite, remove bool) (Comment, error) {
	if c.Removed {
		return c, missing()
	}
	if err := revision(c.Revision, q.Revision); err != nil {
		return c, err
	}
	if !remove {
		if norm(q.Content) == "" {
			return c, invalid("invalid_comment", "评论不能为空")
		}
		c.Body = q.Content
	}
	c.Removed = remove
	c.Revision++
	st.Comments[c.ID] = c
	if remove {
		for rid, r := range st.Runs {
			if r.Status != "queued" || !slices.Contains(r.Covered, c.ID) {
				continue
			}
			r.Covered = slices.DeleteFunc(r.Covered, func(x string) bool { return x == c.ID })
			r.Triggers = slices.DeleteFunc(r.Triggers, func(x Trigger) bool { return x.CommentID == c.ID })
			if len(r.Covered) > 0 {
				r.CommentID = r.Covered[len(r.Covered)-1]
			} else if r.Trigger == "comment" && len(r.Triggers) == 0 {
				stopExecution(st, &r, st.Principal.ID)
			}
			st.Runs[rid] = r
		}
	}
	return c, nil
}
