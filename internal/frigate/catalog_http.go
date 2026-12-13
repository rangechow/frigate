package frigate

import (
	"encoding/json"
	"net/url"
	"slices"
	"time"
)

type expected struct {
	Revision int    `json:"expected_revision"`
	Draft    int    `json:"expected_draft_revision"`
	Version  string `json:"version_id"`
}

func agentAPI(st *State, method string, p []string, q url.Values, raw json.RawMessage) (any, error) {
	if len(p) == 1 {
		switch method {
		case "GET":
			agents := things(st.Agents, func(a Agent) bool {
				v := agentView(st, a)
				return (q.Get("archived") == "true" || !a.Archived) &&
					(q.Get("status") == "" || q.Get("status") == v.Release) &&
					(q.Get("tag") == "" || slices.Contains(v.Identity.Tags, q.Get("tag"))) && match(q.Get("q"), v.Identity.Name, v.Identity.Description)
			}, func(a Agent) time.Time { return a.Created }, func(a Agent) string { return a.ID })
			views := make([]AgentView, 0, len(agents))
			for _, a := range agents {
				views = append(views, agentView(st, a))
			}
			return page(views, q, func(a AgentView) string { return a.ID }), nil
		case "POST":
			v, err := decode[struct {
				Spec Spec `json:"spec"`
			}](raw)
			if err != nil {
				return nil, err
			}
			return createAgent(st, v.Spec)
		}
	}
	a, ok := st.Agents[pathPart(p, 1)]
	if !ok {
		return nil, missing()
	}
	part := pathPart(p, 2)
	if method == "GET" {
		switch part {
		case "":
			return agentView(st, a), nil
		case "draft":
			return st.Drafts[a.ID], nil
		case "versions":
			if version := pathPart(p, 3); version != "" {
				v, ok := st.Versions[version]
				if !ok || v.AgentID != a.ID {
					return nil, missing()
				}
				return v, nil
			}
			all := things(st.Versions, func(v Version) bool { return v.AgentID == a.ID }, func(v Version) time.Time { return v.Published }, func(v Version) string { return v.ID })
			return page(all, q, func(v Version) string { return v.ID }), nil
		case "runs":
			return runPage(st, q, func(r Run) bool { return r.AgentID == a.ID && r.Purpose == "work" }), nil
		case "debug-sessions":
			d := things(st.Debug, func(v DebugSession) bool { return v.AgentID == a.ID && ownsDebug(st, v) }, func(v DebugSession) time.Time { return v.Created }, func(v DebugSession) string { return v.ID })
			return page(d, q, func(v DebugSession) string { return v.ID }), nil
		}
	}
	v, err := decode[expected](raw)
	if err != nil {
		return nil, err
	}
	if a.Archived && part != "restore" {
		return nil, conflict("agent_archived", "Agent 已归档")
	}
	// A team draft can still be moved off Codex after the workspace
	// selects a personal subscription. The replacement spec is checked
	// below. Preserve the original ownership of legacy private drafts.
	current := st.Drafts[a.ID].Spec
	if method != "PUT" || part != "draft" || st.Settings.Models[current.Model.Ref].AuthMode == "chatgpt" {
		if err := checkPersonalModel(st, current); err != nil {
			return nil, err
		}
	}
	switch {
	case method == "PUT" && part == "draft" && len(p) == 3:
		request, err := decode[struct {
			Spec Spec `json:"spec"`
		}](raw)
		if err != nil {
			return nil, err
		}
		d := st.Drafts[a.ID]
		if err := revision(d.Revision, v.Revision); err != nil {
			return nil, err
		}
		if err := checkSpec(st, request.Spec); err != nil {
			return nil, err
		}
		d = changeSpec(d, request.Spec)
		st.Drafts[a.ID] = d
		a.UpdatedBy = actorName(st)
		st.Agents[a.ID] = a
		return d, nil
	case method == "POST" && part == "draft" && pathPart(p, 3) == "from-version":
		old, ok := st.Versions[v.Version]
		if !ok || old.AgentID != a.ID {
			return nil, missing()
		}
		if err := checkPersonalModel(st, old.Spec); err != nil {
			return nil, err
		}
		d := st.Drafts[a.ID]
		if err := revision(d.Revision, v.Revision); err != nil {
			return nil, err
		}
		d = changeSpec(d, old.Spec)
		d.Base = old.ID
		st.Drafts[a.ID] = d
		a.UpdatedBy = actorName(st)
		st.Agents[a.ID] = a
		return d, nil
	case method == "POST" && part == "publish":
		return publish(st, a.ID, v.Draft)
	case method == "POST" && among(part, "archive", "restore"):
		if err := revision(a.Revision, v.Revision); err != nil {
			return nil, err
		}
		if err := archiveAgent(st, a, part == "archive"); err != nil {
			return nil, err
		}
		return agentView(st, st.Agents[a.ID]), nil
	case method == "POST" && part == "debug-sessions":
		d := st.Drafts[a.ID]
		if err := revision(d.Revision, v.Draft); err != nil {
			return nil, err
		}
		spec := d.Spec
		spec.Memory = ResourceBinding{}
		if err := validateEngine(st, spec.Execution); err != nil {
			return nil, err
		}
		session := DebugSession{OwnerID: st.Principal.ID, ID: id(), AgentID: a.ID, Revision: d.Revision, Spec: spec, Created: now()}
		if v2(st) {
			sel, err := selectionFor(st, Work{}, spec)
			if err != nil {
				return nil, err
			}
			session.Plan = &sel
		}
		st.Debug[session.ID] = session
		return session, nil
	}
	return nil, missing()
}

func teamAPI(st *State, method string, p []string, q url.Values, raw json.RawMessage) (any, error) {
	if len(p) == 1 {
		switch method {
		case "GET":
			items := things(st.Teams, func(t Team) bool {
				return (q.Get("archived") == "true" || !t.Archived) && match(q.Get("q"), t.Name, t.Description)
			}, func(t Team) time.Time { return t.Created }, func(t Team) string { return t.ID })
			return page(items, q, func(t Team) string { return t.ID }), nil
		case "POST":
			t, err := decode[Team](raw)
			if err != nil {
				return nil, err
			}
			if err = checkTeam(st, &t); err != nil {
				return nil, err
			}
			t.ID = id()
			t.CreatedBy = actorName(st)
			t.UpdatedBy = t.CreatedBy
			t.Revision = 1
			t.Created = now()
			t.Archived = false
			st.Teams[t.ID] = t
			st.Webhooks[t.ID] = newWebhook(t)
			return t, nil
		}
	}
	t, ok := st.Teams[pathPart(p, 1)]
	if !ok {
		return nil, missing()
	}
	part, sub := pathPart(p, 2), pathPart(p, 3)
	if method == "GET" {
		switch {
		case part == "":
			return t, nil
		case part == "members" && sub == "":
			return map[string]any{"items": t.Members}, nil
		case part == "members" && sub == "status":
			members := []map[string]any{}
			for _, m := range t.Members {
				activeWorks := []Work{}
				seen := map[string]bool{}
				for _, r := range st.Runs {
					if active(r) && r.AgentID == m.AgentID && r.WorkID != "" && !seen[r.WorkID] {
						activeWorks = append(activeWorks, st.Works[r.WorkID])
						seen[r.WorkID] = true
					}
				}
				members = append(members, map[string]any{"agent": agentView(st, st.Agents[m.AgentID]), "role_description": m.Role, "active_works": activeWorks})
			}
			return map[string]any{"items": members}, nil
		case part == "briefs":
			return map[string]any{"leader_agent_id": t.Leader, "instructions": t.Instructions, "members": t.Members}, nil
		case part == "activities":
			a := things(st.Activities, func(a Activity) bool { return a.TeamID == t.ID }, func(a Activity) time.Time { return a.Created }, func(a Activity) string { return a.ID })
			return page(a, q, func(a Activity) string { return a.ID }), nil
		}
	}
	e, err := decode[expected](raw)
	if err != nil {
		return nil, err
	}
	if err = revision(t.Revision, e.Revision); err != nil {
		return nil, err
	}
	switch {
	case method == "PUT" && part == "":
		n, err := merge(t, raw)
		if err != nil {
			return nil, err
		}
		n.ID, n.Created, n.Archived, n.Revision = t.ID, t.Created, t.Archived, t.Revision
		n.CreatedBy = t.CreatedBy
		t = n
	case method == "POST" && part == "members" && sub == "":
		m, err := decode[Member](raw)
		if err != nil {
			return nil, err
		}
		t.Members = append(t.Members, m)
	case method == "PATCH" && part == "members" && sub != "":
		v, err := decode[Member](raw)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(t.Members, func(m Member) bool { return m.AgentID == sub })
		if i < 0 {
			return nil, missing()
		}
		t.Members[i].Role = v.Role
	case method == "DELETE" && part == "members" && sub != "":
		if sub == t.Leader {
			return nil, conflict("leader_required", "请先更换队长")
		}
		t.Members = slices.DeleteFunc(t.Members, func(m Member) bool { return m.AgentID == sub })
	case method == "POST" && part == "archive":
		if refs := scheduleReferences(st, "team", t.ID); len(refs) > 0 {
			return nil, &problem{Code: "team_in_use", Message: "请先暂停或改派引用该 Team 的定时任务", Details: refs, Status: 409}
		}
		for _, w := range st.Works {
			if !w.Archived && !closed(w) && w.AssigneeType == "team" && w.AssigneeID == t.ID {
				return nil, conflict("team_in_use", "请先处理 Team 的未完成工作")
			}
		}
		t.Archived = true
	case method == "POST" && part == "restore":
		t.Archived = false
	default:
		return nil, missing()
	}
	if !t.Archived {
		if err := checkTeam(st, &t); err != nil {
			return nil, err
		}
	}
	t.Revision++
	t.UpdatedBy = actorName(st)
	st.Teams[t.ID] = t
	return t, nil
}
