package frigate

import (
	"encoding/json"
	"slices"
	"time"
)

type RunAction struct {
	Replay    string       `json:"replay_of_operation_id"`
	Key       string       `json:"idempotency_key"`
	Type      string       `json:"type"`
	WorkID    string       `json:"work_id"`
	Comment   CommentWrite `json:"comment"`
	Work      WorkWrite    `json:"work"`
	Reference Reference    `json:"artifact"`
	CommentID string       `json:"comment_id"`
	Outcome   string       `json:"outcome"`
	Reason    string       `json:"reason"`
}

func applyAction(st *State, r Run, raw json.RawMessage) (any, error) {
	q, err := decode[RunAction](raw)
	if err != nil {
		return nil, err
	}
	if r.Purpose != "work" || r.Reason == authorizationRevoked {
		return nil, forbidden()
	}
	if norm(q.Key) == "" || len(q.Key) > 160 {
		return nil, invalid("action_key_required", "执行操作必须提供幂等键")
	}
	receipt, err := replay(st, "action:"+r.ID+":"+q.Key, raw, func() (int, any, error) {
		result, err := runAction(st, r, q)
		return 200, result, err
	})
	return receipt.Body, err
}
func runAction(st *State, r Run, q RunAction) (any, error) {
	wid := q.WorkID
	if wid == "" {
		wid = r.WorkID
	}
	w, ok := st.Works[wid]
	if !ok || (w.ID != r.WorkID && w.Parent != r.WorkID) {
		return nil, forbidden()
	}
	if r.CancelRequested != nil && !among(q.Type, "comment", "team_activity") {
		return nil, forbidden()
	}
	switch q.Type {
	case "comment":
		if w.ID != r.WorkID {
			return nil, forbidden()
		}
		return writeComment(st, w, q.Comment, &r, false)
	case "update_work":
		return workWrite(st, w.ID, q.Work, &r, false)
	case "create_child":
		if w.ID != r.WorkID {
			return nil, forbidden()
		}
		q.Work.Parent = &w.ID
		q.Work.Preview = ""
		return workWrite(st, "", q.Work, &r, false)
	case "artifact":
		if w.ID != r.WorkID {
			return nil, forbidden()
		}
		return addArtifact(st, w.ID, r.ID, q.CommentID, q.Reference)
	case "team_activity":
		if !r.Leader || w.ID != r.WorkID || !among(q.Outcome, "action", "no_action", "failed") {
			return nil, forbidden()
		}
		activity(st, w.ID, r.TeamID, r.ID, q.Outcome, q.Reason)
		return map[string]bool{"recorded": true}, nil
	default:
		return nil, invalid("invalid_action", "未知平台操作")
	}
}
func addArtifact(st *State, wid, rid, cid string, ref Reference) (Artifact, error) {
	if err := checkReference(ref); err != nil {
		return Artifact{}, err
	}
	if cid != "" && (st.Comments[cid].WorkID != wid || st.Comments[cid].Removed) {
		return Artifact{}, invalid("invalid_comment", "关联评论不属于此 Work")
	}
	if rid != "" && st.Runs[rid].WorkID != wid {
		return Artifact{}, invalid("invalid_run", "关联执行不属于此 Work")
	}
	a := Artifact{ID: id(), WorkID: wid, RunID: rid, CommentID: cid, Reference: ref, Created: now()}
	st.Artifacts[a.ID] = a
	activity(st, wid, "", rid, "artifact", ref.Name)
	return a, nil
}

type OperationSummary struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Object string `json:"object_id"`
}
type Operation struct {
	OperationSummary
	RunID, WorkID, Key, Intent string
	Result                     json.RawMessage
}

func priorOperations(st *State, r Run) []OperationSummary {
	var items = []OperationSummary{}
	for parent := r.RetryOf; parent != ""; parent = st.Runs[parent].RetryOf {
		for _, op := range st.Operations {
			if op.RunID == parent && op.WorkID == r.WorkID {
				items = append(items, op.OperationSummary)
			}
		}
	}
	slices.SortFunc(items, func(a, b OperationSummary) int {
		if a.ID == b.ID {
			return 0
		}
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return items
}
func retryPreview(st *State, r Run) any {
	preview := r
	preview.RetryOf = r.ID
	p := map[string]any{"agent_id": r.AgentID, "version_no": r.VersionNo, "has_snapshot": r.Input != nil, "operations": priorOperations(st, preview), "warning": "重试会创建新执行，先前外部操作不会回滚。"}
	if r.Plan != nil {
		p["environment_ref"] = r.Plan.Environment.Ref
		p["directory"] = r.Plan.Environment.Directory
	}
	if r.Input == nil {
		p["warning"] = "原执行未冻结输入，将按保留的触发重新组装。"
	}
	return p
}

// applyTool runs inside a workspace transaction. Never pass a bearer token,
// actor or caller-supplied binding into the domain services.
func applyTool(st *State, r Run, raw json.RawMessage) (string, any, error) {
	q, err := decode[RunAction](raw)
	if err != nil {
		return "", nil, err
	}
	if r.Purpose != "work" || r.Status != "running" || r.Observation != "" || r.Reason == authorizationRevoked {
		return "", nil, forbidden()
	}
	w := st.Works[r.WorkID]
	if r.CancelRequested == nil && q.Type == "get_work" && q.WorkID != "" && q.WorkID != r.WorkID {
		child, ok := st.Works[q.WorkID]
		if ok && child.Parent == r.WorkID && r.Leader && w.Binding == r.Binding && !child.Archived {
			return "", child, nil
		}
		return "", nil, forbidden()
	}
	if r.CancelRequested == nil && (q.WorkID == "" || q.WorkID == r.WorkID) {
		switch q.Type {
		case "get_work":
			return "", w, nil
		case "get_team":
			return "", st.Bindings[r.Binding].Team, nil
		case "list_comments":
			rows := things(st.Comments, func(c Comment) bool { return c.WorkID == w.ID && !c.Removed && c.Kind != "note" }, func(c Comment) time.Time { return c.Created }, func(c Comment) string { return c.ID })
			if len(rows) > 20 {
				rows = rows[:20]
			}
			return "", rows, nil
		}
	}
	if norm(q.Key) == "" || len(q.Key) > 160 {
		return "", nil, invalid("action_key_required", "需要稳定的操作键")
	}
	if q.WorkID == "" {
		q.WorkID = r.WorkID
	}
	normalized := q
	normalized.Key, normalized.Replay = "", ""
	intent := digest(normalized)
	delegation := q.Type == "create_child" || q.Type == "comment" && len(q.Comment.Mentions) != 0
	binding := st.Bindings[r.Binding]
	guest := binding.Kind == "guest_team" && binding.Scope == w.Binding && q.Type == "comment"
	if delegation && (!r.Leader || w.Binding != r.Binding && !guest || r.Epoch != w.Epoch || closed(w) || r.CancelRequested != nil) {
		return "", nil, forbidden()
	}
	for _, op := range st.Operations {
		if op.RunID == r.ID && op.Key == q.Key {
			if op.Intent != intent {
				return "", nil, conflict("idempotency_conflict", "同一工具调用标识内容不一致")
			}
			return op.ID, op.Result, nil
		}
	}
	for _, item := range priorOperations(st, r) {
		op := st.Operations[item.ID]
		if q.Replay == op.ID && op.Intent == intent {
			return op.ID, op.Result, nil
		}
		if delegation && op.Intent == intent && q.Replay == "" {
			return "", nil, conflict("replay_confirmation_required", "该委派已提交，请引用原操作 "+op.ID)
		}
	}
	if q.Replay != "" {
		return "", nil, conflict("invalid_replay", "原操作与当前重试链或目标不符")
	}
	res, err := runAction(st, r, q)
	if err != nil {
		return "", nil, err
	}
	result := map[string]any{}
	object := w.ID
	switch val := res.(type) {
	case map[string]any:
		if entity, ok := val["entity"]; ok {
			switch x := entity.(type) {
			case Comment:
				object = x.ID
				result["comment_id"] = object
			case Work:
				object = x.ID
				result["work_id"] = object
			}
			result["targets"] = val["trigger_result"]
		} else {
			result = val
		}
	case Artifact:
		object = val.ID
		result["artifact_id"] = object
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return "", nil, err
	}
	op := Operation{OperationSummary: OperationSummary{ID: id(), Type: q.Type, Object: object}, RunID: r.ID, WorkID: r.WorkID, Key: q.Key, Intent: intent, Result: payload}
	st.Operations[op.ID] = op
	st.event(r.ID, "action", op.OperationSummary)
	return op.ID, op.Result, nil
}
