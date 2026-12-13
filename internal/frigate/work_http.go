package frigate

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
)

func worksPage(st *State, q url.Values, accept func(Work) bool) any {
	followUps := activeFollowUps(st)
	ws := things(st.Works, func(w Work) bool {
		origin := "manual"
		if w.Webhook != nil {
			origin = "webhook"
		} else if w.Schedule != nil {
			origin = "scheduled"
		}
		return accept(w) && (q.Get("archived") == "true" || !w.Archived) &&
			(q.Get("source") == "" || q.Get("source") == origin) &&
			(q.Get("schedule_id") == "" || w.Schedule != nil && q.Get("schedule_id") == w.Schedule.ScheduleID) &&
			(q.Get("has_follow_up") != "true" || followUps[w.ID] != nil) &&
			(q.Get("status") == "" || q.Get("status") == w.Status) &&
			(q.Get("priority") == "" || q.Get("priority") == w.Priority) &&
			(q.Get("assignee_id") == "" || q.Get("assignee_id") == w.AssigneeID) &&
			(!q.Has("parent_work_id") || q.Get("parent_work_id") == w.Parent) && match(q.Get("q"), w.Identifier, w.Title, w.Description)
	}, func(w Work) time.Time { return w.Updated }, func(w Work) string { return w.ID })
	// Work lists only need the origin marker. Keep large input snapshots on
	// the detail endpoint and in the actual execution context.
	for i, w := range ws {
		ws[i].FollowUp = followUps[w.ID]
		if w.Webhook != nil {
			ws[i].Webhook = &WebhookInput{TeamID: w.Webhook.TeamID, ReceiptID: w.Webhook.ReceiptID, ReceivedAt: w.Webhook.ReceivedAt}
		}
	}
	return page(ws, q, func(w Work) string { return w.ID })
}
func runPage(st *State, q url.Values, accept func(Run) bool) any {
	rows := things(st.Runs, func(r Run) bool { return accept(r) && (q.Get("status") == "" || q.Get("status") == r.Status) }, func(r Run) time.Time { return r.Created }, func(r Run) string { return r.ID })
	for i := range rows {
		can := canRetryActor(st, rows[i])
		rows[i].CanRetry = &can
	}
	return page(rows, q, func(r Run) string { return r.ID })
}
func descendants(st *State, key string) map[string]bool {
	result := map[string]bool{key: true}
	again := true
	for again {
		again = false
		for _, w := range st.Works {
			if result[w.Parent] && !result[w.ID] {
				result[w.ID] = true
				again = true
			}
		}
	}
	return result
}
func findWork(st *State, key string) (Work, bool) {
	if w, ok := st.Works[key]; ok {
		return w, true
	}
	for _, w := range st.Works {
		if w.Identifier == key {
			return w, true
		}
	}
	return Work{}, false
}
func workAPI(st *State, method string, p []string, q url.Values, raw json.RawMessage) (any, error) {
	if len(p) == 1 {
		switch method {
		case "GET":
			return worksPage(st, q, func(Work) bool { return true }), nil
		case "POST":
			v, err := decode[WorkWrite](raw)
			if err != nil {
				return nil, err
			}
			return workWrite(st, "", v, nil, false)
		}
	}
	if len(p) == 2 && p[1] == "preview-trigger" && method == "POST" {
		v, err := decode[WorkWrite](raw)
		if err != nil {
			return nil, err
		}
		return workWrite(st, v.WorkID, v, nil, true)
	}
	w, ok := findWork(st, pathPart(p, 1))
	if !ok {
		return nil, missing()
	}
	part, sub := pathPart(p, 2), pathPart(p, 3)
	if method == "GET" {
		switch part {
		case "":
			w.FollowUp = activeFollowUps(st)[w.ID]
			return w, nil
		case "children":
			return worksPage(st, q, func(c Work) bool { return c.Parent == w.ID }), nil
		case "comments":
			rows := things(st.Comments, func(c Comment) bool { return c.WorkID == w.ID }, func(c Comment) time.Time { return c.Created }, func(c Comment) string { return c.ID })
			for i := range rows {
				if rows[i].AuthorType == "human" {
					rows[i].CanEdit = !rows[i].Removed && st.Principal.CanWrite && (st.Access.Mode == "" || rows[i].AuthorID == st.Principal.ID)
					if rows[i].AuthorName == "" {
						rows[i].AuthorName = "历史操作者"
					}
				}
				if rows[i].Removed {
					rows[i].Body = ""
					rows[i].Mentions = nil
				}
			}
			return page(rows, q, func(c Comment) string { return c.ID }), nil
		case "timeline":
			rows := things(st.Activities, func(a Activity) bool { return a.WorkID == w.ID }, func(a Activity) time.Time { return a.Created }, func(a Activity) string { return a.ID })
			return page(rows, q, func(a Activity) string { return a.ID }), nil
		case "artifacts":
			rows := things(st.Artifacts, func(a Artifact) bool { return a.WorkID == w.ID }, func(a Artifact) time.Time { return a.Created }, func(a Artifact) string { return a.ID })
			return page(rows, q, func(a Artifact) string { return a.ID }), nil
		case "execution-binding":
			b := st.Bindings[w.Binding]
			numbers := map[string]int{}
			for aid, vid := range b.Versions {
				numbers[aid] = st.Versions[vid].Number
			}
			return struct {
				Binding
				Numbers map[string]int `json:"version_numbers"`
			}{b, numbers}, nil
		case "runs":
			scope := map[string]bool{w.ID: true}
			if q.Get("subtree") == "true" {
				scope = descendants(st, w.ID)
			}
			return runPage(st, q, func(r Run) bool { return scope[r.WorkID] }), nil
		}
	}
	if w.Archived && part != "restore" {
		return nil, conflict("work_archived", "Work 已归档")
	}
	if method == "PUT" && part == "" {
		v, err := decode[WorkWrite](raw)
		if err != nil {
			return nil, err
		}
		return workWrite(st, w.ID, v, nil, false)
	}
	if method != "POST" {
		return nil, missing()
	}
	switch part {
	case "comments":
		v, err := decode[CommentWrite](raw)
		if err != nil {
			return nil, err
		}
		if !among(sub, "", "trigger-preview") {
			return nil, missing()
		}
		return writeComment(st, w, v, nil, sub == "trigger-preview")
	case "artifacts":
		v, err := decode[struct {
			Reference
			Comment string `json:"comment_id"`
			Run     string `json:"run_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return addArtifact(st, w.ID, v.Run, v.Comment, v.Reference)
	case "rerun":
		if len(p) != 3 && !(len(p) == 4 && sub == "preview-trigger") {
			return nil, missing()
		}
		v, err := decode[struct {
			RunID   string `json:"run_id"`
			Preview string `json:"preview_revision"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if v.RunID != "" {
			if sub != "" {
				return nil, invalid("invalid_retry", "请在原执行中预览重试")
			}
			r, ok := st.Runs[v.RunID]
			if !ok || r.WorkID != w.ID {
				return nil, missing()
			}
			return retryRun(st, r)
		}
		b, err := ownerBinding(st, w)
		if err != nil {
			return nil, err
		}
		t := bindingTarget(st, b, "manual")
		pinTarget(st, w, &t)
		ts := []Target{t}
		revision := digest([]string{preview(w, ts), st.Principal.ID, st.Principal.Scope, executionVersion(st)})
		if sub == "preview-trigger" {
			return map[string]any{"preview_revision": revision, "targets": ts}, nil
		}
		if v.Preview != "" && v.Preview != revision {
			return nil, conflict("preview_changed", "工作、版本或授权已变化，请重新预览")
		}
		run := enqueue(st, &w, &t, "manual", "", true)
		if run.ID == "" {
			return nil, invalid("resource_unresolved", t.Reason)
		}
		return run, nil
	case "cancel-executions":
		v, err := decode[cancelWrite](raw)
		if err != nil {
			return nil, err
		}
		return cancelWorks(st, w, v)
	case "archive", "restore":
		v, err := decode[expected](raw)
		if err != nil {
			return nil, err
		}
		if err := revision(w.Revision, v.Revision); err != nil {
			return nil, err
		}
		if part == "archive" {
			for _, r := range st.Runs {
				if r.WorkID == w.ID && active(r) {
					return nil, conflict("active_execution", "请先停止执行")
				}
			}
		}
		w.Archived = part == "archive"
		w.Revision++
		w.Updated = now()
		st.Works[w.ID] = w
		if w.Archived {
			interruptFollowUps(st, w.ID, "finished", "目标 Work 已归档")
		}
		return w, nil
	}
	return nil, missing()
}

type cancelWrite struct {
	Scope     string `json:"scope"`
	Revision  int    `json:"expected_revision"`
	SetStatus bool   `json:"set_work_cancelled"`
	Dry       bool   `json:"dry_run"`
	Preview   string `json:"preview_revision"`
}

func cancelWorks(st *State, w Work, q cancelWrite) (any, error) {
	if !among(q.Scope, "", "self", "subtree") {
		return nil, invalid("invalid_scope", "取消范围无效")
	}
	if !q.Dry {
		if err := revision(w.Revision, q.Revision); err != nil {
			return nil, err
		}
	}
	scope := map[string]bool{w.ID: true}
	if q.Scope == "subtree" {
		scope = descendants(st, w.ID)
	}
	ids := []string{}
	rows := []Run{}
	for wid := range scope {
		ids = append(ids, wid)
	}
	slices.Sort(ids)
	for _, r := range st.Runs {
		if scope[r.WorkID] && active(r) {
			rows = append(rows, r)
		}
	}
	slices.SortFunc(rows, func(a, b Run) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	candidates := []Target{}
	for _, r := range rows {
		candidates = append(candidates, Target{Context: r.ID, Source: r.Status, Reason: r.Observation})
	}
	for _, wid := range ids {
		candidates = append(candidates, Target{Context: wid})
	}
	// The same scope preview covers both "stop" and "cancel and stop".
	followUps := affectedFollowUps(st, scope, true)
	rev := preview(w, candidates)
	if len(followUps) > 0 {
		rev = digest([]any{rev, followUps})
	}
	if !q.Dry {
		if (q.Preview != "" || len(followUps) > 0) && q.Preview != rev {
			return nil, conflict("preview_changed", "相关执行已变化，请重新确认")
		}
		for _, wid := range ids {
			obj := st.Works[wid]
			obj.Epoch++
			obj.Revision++
			obj.Updated = now()
			if q.SetStatus && !closed(obj) {
				obj.Status = "cancelled"
			}
			st.Works[wid] = obj
			activity(st, wid, "", "", "cancel_executions", obj.Status)
		}
		for _, ref := range followUps {
			if q.SetStatus {
				transitionSchedule(st, st.Schedules[ref.ID], "finished", "已取消目标工作及相关执行", now())
			} else if ref.State == "active" {
				transitionSchedule(st, st.Schedules[ref.ID], "paused", "已停止相关执行，请重新确认跟进", now())
			}
		}
		for i := range rows {
			stopExecution(st, &rows[i], st.Principal.ID)
			st.Runs[rows[i].ID] = rows[i]
		}
	}
	return map[string]any{"work_ids": ids, "runs": rows, "follow_ups": followUps, "preview_revision": rev, "dry_run": q.Dry}, nil
}
func runAPI(st *State, method string, p []string, raw json.RawMessage) (any, error) {
	r, ok := st.Runs[pathPart(p, 1)]
	if !ok {
		return nil, missing()
	}
	part := pathPart(p, 2)
	switch {
	case part == "interactions":
		return interactionAPI(st, r, method, p, raw)
	case method == "GET" && part == "retry-preview":
		return retryPreview(st, r), nil
	case method == "GET" && part == "":
		can := canRetryActor(st, r)
		r.CanRetry = &can
		return r, nil
	case method == "POST" && part == "cancel":
		stopExecution(st, &r, st.Principal.ID)
		if r.WorkID != "" {
			activity(st, r.WorkID, r.TeamID, r.ID, "execution_stop", "请求停止执行")
		}
		st.Runs[r.ID] = r
		return r, nil
	case method == "POST" && part == "rerun":
		return retryRun(st, r)
	case method == "POST" && part == "resolve":
		if r.Observation != "unknown" || !active(r) {
			return nil, conflict("execution_state_known", "只有待确认执行可记录终态")
		}
		q, err := decode[struct {
			Instance string `json:"execution_instance"`
			Status   string `json:"status"`
			Reason   string `json:"reason"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if q.Instance != r.Instance {
			return nil, conflict("execution_changed", "执行实例已变化，请刷新")
		}
		if !among(q.Status, "completed", "failed", "cancelled") || norm(q.Reason) == "" {
			return nil, invalid("confirmation_required", "请填写已确认的实际终态和依据")
		}
		stamp := now()
		r.Status = q.Status
		r.Error = q.Reason
		if r.Reason != authorizationRevoked {
			r.Reason = "operator_confirmed"
		}
		r.ResolvedBy = st.Principal.ID
		recordScheduleResult(st, r)
		delete(st.Occupied, r.ID)
		r.Observation = ""
		closeInteractions(st, &r)
		st.event(r.ID, "terminal", map[string]any{"type": r.Status, "reason": q.Reason, "resolved_by": r.ResolvedBy})
		r.Ended = &stamp
		st.Runs[r.ID] = r
		if r.WorkID != "" {
			activity(st, r.WorkID, r.TeamID, r.ID, "execution_resolved", q.Reason)
		}
		if r.Purpose == "work" && r.Status == "failed" {
			rollbackWork(st, r)
		}
		return r, nil
	}
	return nil, missing()
}
func debugAPI(st *State, method string, p []string, q url.Values, raw json.RawMessage) (any, error) {
	d, ok := st.Debug[pathPart(p, 1)]
	if !ok {
		return nil, missing()
	}
	part := pathPart(p, 2)
	if method == "GET" {
		if part == "" {
			return d, nil
		}
		if part == "runs" {
			return runPage(st, q, func(r Run) bool { return r.DebugID == d.ID }), nil
		}
	}
	switch {
	case method == "POST" && part == "messages":
		if d.Closed {
			return nil, conflict("debug_closed", "调试已关闭")
		}
		v, err := decode[struct {
			Content string `json:"content"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if norm(v.Content) == "" || len(v.Content) > 128000 {
			return nil, invalid("invalid_message", "请填写测试消息")
		}
		r := Run{ID: id(), Purpose: "debug", AgentID: d.AgentID, DebugID: d.ID, Status: "queued", Message: v.Content, Trigger: "debug", Attempt: 1, Config: d.Spec, Created: now()}
		if (d.Plan == nil) == v2(st) {
			return nil, conflict("runtime_changed", "执行协议已切换，请新建调试会话")
		}
		if err := stampRun(st, &r, d.Plan); err != nil {
			return nil, err
		}
		r.Triggers = []Trigger{{Type: "debug", Source: "debug", Content: v.Content}}
		st.Runs[r.ID] = r
		return r, nil
	case method == "POST" && part == "close", method == "DELETE" && part == "":
		for _, r := range st.Runs {
			if r.DebugID == d.ID && active(r) {
				return nil, conflict("active_execution", "请先停止调试执行")
			}
		}
		if method == "DELETE" {
			ids := []string{}
			for key, r := range st.Runs {
				if r.DebugID == d.ID {
					if r.Protocol == 2 && r.Dispatched != nil {
						key := digest([]string{d.ID, r.Launcher})
						chatgpt := st.Cleanup[key].ChatGPT || d.Plan != nil && d.Plan.Runtime.Model.AuthMode == "chatgpt" ||
							r.Plan != nil && r.Plan.Runtime.Model.AuthMode == "chatgpt"
						st.Cleanup[key] = CleanupJob{DebugID: d.ID, SessionID: r.Session, Launcher: r.Launcher, Status: "pending", ChatGPT: chatgpt}
					}
					delete(st.Sessions, sessionKey(r))
					delete(st.Runs, key)
					ids = append(ids, key)
				}
			}
			forgetDebugReceipts(st, d.ID, ids)
			st.PruneEvents = append(st.PruneEvents, ids...)
			delete(st.Debug, d.ID)
			return map[string]any{"deleted": true, "run_ids": ids}, nil
		}
		d.Closed = true
		st.Debug[d.ID] = d
		return d, nil
	}
	return nil, missing()
}
