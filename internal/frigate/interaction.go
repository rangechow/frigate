package frigate

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"frigate/internal/dsh"
)

var sensitiveField = regexp.MustCompile("(?i)(password|token|secret|apikey|credential|authorization|privatekey|baseurl|endpoint|command|^env$|^args$)")
var secretText = regexp.MustCompile("(?i)(sk-[a-z0-9_-]{12,}|bearer[ \t]+[a-z0-9_.-]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)")

func safeSpec(s Spec) error {
	var check func(any) bool
	check = func(a any) bool {
		switch x := a.(type) {
		case map[string]any:
			for key, v := range x {
				if sensitiveField.MatchString(strings.NewReplacer("_", "", "-", "", ".", "").Replace(key)) || !check(v) {
					return false
				}
			}
		case []any:
			for _, v := range x {
				if !check(v) {
					return false
				}
			}
		}
		return true
	}
	b, _ := json.Marshal(s)
	var v any
	if secretText.Match(b) || json.Unmarshal(b, &v) != nil || !check(v) {
		return invalid("unsafe_agent_configuration", "请使用受管资源引用，不要填写凭据、环境变量或启动参数")
	}
	return nil
}
func ownsDebug(st *State, d DebugSession) bool {
	if st.Access.Mode != "" {
		return st.Principal.ID != "" && st.Principal.ID != "shared" && st.Principal.Scope != "viewer" && d.OwnerID == st.Principal.ID
	}
	return d.OwnerID == st.Principal.ID || d.OwnerID == "" && st.Principal.ID == "shared"
}

type Interaction struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	Expires   time.Time       `json:"expires_at"`
	Status    string          `json:"status"`
	DecidedBy string          `json:"decided_by,omitempty"`
	DecidedAt *time.Time      `json:"decided_at,omitempty"`
}
type QuestionAnswer struct {
	ID       string   `json:"id"`
	Selected []string `json:"selected"`
	Custom   string   `json:"custom,omitempty"`
}
type Answer struct {
	Instance string           `json:"execution_instance,omitempty"`
	Outcome  string           `json:"outcome,omitempty"`
	Answers  []QuestionAnswer `json:"answers,omitempty"`
}

type runtimeQuestion struct {
	ID      string                                         `json:"id"`
	Multi   bool                                           `json:"multiSelect"`
	Intent  struct{ Kind, Approve, Reject, Always string } `json:"intent"`
	Options []struct{ Label, Value string }                `json:"options"`
}

func needsApproval(x Interaction) bool {
	if x.Kind == "approval" {
		return true
	}
	var body struct {
		Questions []runtimeQuestion `json:"questions"`
	}
	if json.Unmarshal(x.Payload, &body) != nil {
		return false
	}
	return slices.ContainsFunc(body.Questions, func(q runtimeQuestion) bool { return q.Intent.Kind == "approval" })
}

func validateAnswers(p Principal, x Interaction, a Answer) error {
	var prompt struct {
		Questions []runtimeQuestion `json:"questions"`
	}
	bad := invalid("invalid_answer", "请检查问题和选项")
	if json.Unmarshal(x.Payload, &prompt) != nil || a.Outcome != "" || len(a.Answers) == 0 || len(a.Answers) != len(prompt.Questions) {
		return bad
	}
	questions := make(map[string]runtimeQuestion)
	for _, q := range prompt.Questions {
		questions[q.ID] = q
	}
	for _, v := range a.Answers {
		q, ok := questions[v.ID]
		if !ok || v.ID == "" || len(v.Selected) == 0 && norm(v.Custom) == "" {
			return bad
		}
		delete(questions, v.ID)
		if q.Intent.Kind == "approval" {
			if !p.CanApprove || v.Custom != "" || len(v.Selected) != 1 || v.Selected[0] == q.Intent.Always || !among(v.Selected[0], q.Intent.Approve, q.Intent.Reject) {
				return forbidden()
			}
		}
		if !q.Multi && (len(v.Selected) > 1 || len(v.Selected) > 0 && v.Custom != "") {
			return bad
		}
		seen := map[string]bool{}
		for _, selected := range v.Selected {
			valid := false
			for _, option := range q.Options {
				if selected == option.Label || option.Value != "" && selected == option.Value {
					valid = true
					break
				}
			}
			if !valid || selected == "" || seen[selected] {
				return bad
			}
			seen[selected] = true
		}
	}
	return nil
}

func closeInteractions(st *State, r *Run) {
	for i, x := range r.Interactions {
		if x.Status == "pending" {
			r.Interactions[i].Status = "cancelled"
		}
		delete(st.Answers, r.ID+":"+x.ID)
	}
}
func interactionAPI(st *State, r Run, method string, path []string, raw json.RawMessage) (any, error) {
	if !canUseBinding(st, st.Bindings[r.Binding]) || !modelVisible(st, st.Settings.Models[r.Config.Model.Ref]) {
		return nil, forbidden()
	}
	if len(path) == 3 && method == "GET" {
		return map[string]any{"items": append([]Interaction{}, r.Interactions...)}, nil
	}
	if len(path) != 5 || method != "POST" || path[4] != "answer" {
		return nil, missing()
	}
	a, err := decode[Answer](raw)
	if err != nil {
		return nil, err
	}
	for i, x := range r.Interactions {
		if x.ID != path[3] {
			continue
		}
		if !st.Principal.CanApprove && (x.Kind != "question" || st.Principal.ID != r.Actor) {
			return nil, forbidden()
		}
		if x.Status != "pending" || r.Instance != a.Instance || !now().Before(x.Expires) || r.Status != "running" || r.CancelRequested != nil || r.Observation != "" || !canExecute(st, deploymentOf(st), runPrincipal(r)) {
			return nil, conflict("interaction_closed", "请求已过期、已答复或执行已结束")
		}
		if x.Kind == "approval" {
			if len(a.Answers) > 0 || !among(a.Outcome, "allowed-once", "rejected", "cancelled") {
				return nil, invalid("invalid_decision", "审批决定无效")
			}
		} else if a.Outcome != "cancelled" {
			if secretText.Match(raw) || len(raw) > 32768 {
				return nil, invalid("invalid_answer", "请完整回答问题，不要提交密钥")
			}
			if err := validateAnswers(st.Principal, x, a); err != nil {
				return nil, err
			}
		} else if len(a.Answers) > 0 {
			return nil, invalid("invalid_answer", "取消请求不能同时提交答案")
		}
		stamp := now()
		x.Status, x.DecidedBy, x.DecidedAt = "answered", st.Principal.ID, &stamp
		r.Interactions[i] = x
		if r.WorkID != "" {
			label := "已回答执行问题"
			if x.Kind == "approval" {
				label = "已处理工具审批"
			}
			activity(st, r.WorkID, r.TeamID, r.ID, "interaction_answer", label)
		}
		a.Instance = ""
		st.Answers[r.ID+":"+x.ID] = a
		st.Runs[r.ID] = r
		st.event(r.ID, "interaction_result", map[string]any{"id": x.ID, "status": x.Status, "outcome": a.Outcome, "decided_by": x.DecidedBy})
		return x, nil
	}
	return nil, missing()
}
func (s *Scheduler) openInteraction(ctx context.Context, r Run, f dsh.Frame) (Interaction, error) {
	var x Interaction
	if len(f.Interaction) > 65536 || json.Unmarshal(f.Interaction, &x) != nil || x.ID == "" || x.ID != f.Request || len(x.ID) > 160 || strings.Contains(x.ID, "/") || !among(x.Kind, "approval", "question") || len(x.Payload) == 0 {
		return x, dsh.ErrLost
	}
	x.Status, x.DecidedAt, x.DecidedBy = "pending", nil, ""
	if maxExpiry := now().Add(5 * time.Minute); x.Expires.After(maxExpiry) || x.Expires.IsZero() {
		x.Expires = maxExpiry
	}
	err := s.Store.Update(ctx, func(st *State) error {
		cur := st.Runs[r.ID]
		if cur.Instance != r.Instance || cur.Status != "running" || cur.CancelRequested != nil || cur.Observation != "" || !canExecute(st, s.Deployment, runPrincipal(cur)) || len(cur.Interactions) >= 128 || slices.ContainsFunc(cur.Interactions, func(y Interaction) bool { return y.ID == x.ID }) {
			return forbidden()
		}
		// A private debug transcript cannot be shared with a different
		// administrator, and developers cannot approve their own tools.
		if st.Access.Mode == "managed" && cur.Purpose == "debug" && cur.AuthScope == "developer" && needsApproval(x) {
			stamp := now()
			x.Status, x.DecidedBy, x.DecidedAt = "answered", "system", &stamp
			st.event(cur.ID, "interaction_result", map[string]string{
				"id": x.ID, "status": x.Status, "outcome": "rejected", "decided_by": x.DecidedBy,
				"text": "开发者的个人调试不能审批工具调用，已拒绝本次请求。如需管理员审批，请在正式工作中执行。",
			})
		} else {
			st.event(cur.ID, "interaction", x)
		}
		cur.Interactions = append(cur.Interactions, x)
		st.Runs[cur.ID] = cur
		return nil
	})
	return x, err
}

// The reader stays free to handle cancellation and other concurrent tools.
func (s *Scheduler) awaitAnswer(ctx context.Context, r Run, x Interaction, send dsh.Send) {
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var answer Answer
		ready := false
		err := s.Store.Update(ctx, func(st *State) error {
			cur := st.Runs[r.ID]
			if cur.Instance != r.Instance || cur.Status != "running" || cur.CancelRequested != nil || cur.Observation != "" || !canExecute(st, s.Deployment, runPrincipal(cur)) {
				return errors.New("执行已结束")
			}
			key := r.ID + ":" + x.ID
			if a, ok := st.Answers[key]; ok {
				answer = a
				if !now().Before(x.Expires) {
					answer = Answer{Outcome: "cancelled"}
				}
				ready = true
				delete(st.Answers, key)
			} else if !now().Before(x.Expires) {
				for i, item := range cur.Interactions {
					if item.ID == x.ID && item.Status == "pending" {
						cur.Interactions[i].Status = "expired"
						st.Runs[r.ID] = cur
						st.event(r.ID, "interaction_expired", map[string]string{"id": x.ID})
					}
				}
				ready = true
				answer = Answer{Outcome: "cancelled"}
			}
			return nil
		})
		if err != nil {
			return
		}
		if ready {
			_ = send(map[string]any{"type": "interaction_result", "request_id": x.ID, "ok": true, "result": answer})
			s.Notify()
			return
		}
	}
}
