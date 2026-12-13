package frigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sync"
	"time"

	"frigate/internal/dsh"
)

func (s *Scheduler) ConfigureRuntime(server *Server) error {
	p := dsh.Process{Command: os.Getenv("FRIGATE_DSH_V2_LAUNCHER")}
	if args := os.Getenv("FRIGATE_DSH_V2_ARGS"); args != "" {
		if err := json.Unmarshal([]byte(args), &p.Args); err != nil {
			return errors.New("invalid FRIGATE_DSH_V2_ARGS")
		}
	}
	s.V2 = p
	s.Deployment = server.Deployment
	if err := s.retentionConfig(); err != nil {
		return err
	}
	if p.Command != "" {
		server.RuntimeCheck = s.check
	}
	return nil
}

// Older v2 launchers ignore new plan fields. Require the selected backend
// before sending a Codex plan, including for checks that make model requests.
func (s *Scheduler) runRuntime(ctx context.Context, rt PlanRuntime, req dsh.Request, receive dsh.Receive) error {
	if !among(rt.Engine, "", "dsh", "codex") {
		return dsh.ErrCapability
	}
	if req.Check == "cleanup" {
		if rt.cleanupChatGPT {
			req.RequiredCapability = "codex_chatgpt"
		}
	} else if rt.Model.AuthMode == "chatgpt" {
		if rt.Engine != "codex" || req.Env["FRIGATE_EXPECT_CREDENTIAL_SOURCE"] != "chatgpt" || req.Env["FRIGATE_CODEX_ACCOUNT"] == "" ||
			rt.Model.Provider != "openai" || rt.Model.BaseURL != "" || req.Env["FRIGATE_MODEL_API_KEY"] != "" || req.Env["DEEPSEEK_API_KEY"] != "" {
			return dsh.ErrCapability
		}
		req.RequiredCapability = "codex_chatgpt"
	} else if rt.Engine == "codex" {
		req.RequiredCapability = "codex"
	}
	if req.RequiredCapability != "" {
		if s.Deployment == nil || s.Deployment.codexBin == "" {
			return dsh.ErrCapability
		}
		bin, err := s.Deployment.codexPath(s.Deployment.codexBin)
		if err != nil || bin != s.Deployment.codexBin {
			return dsh.ErrCapability
		}
		if req.Env == nil {
			req.Env = map[string]string{}
		} else {
			req.Env = maps.Clone(req.Env)
		}
		req.Env["FRIGATE_CODEX_BIN"] = bin
	}
	if req.Check != "cleanup" && rt.Model.AuthMode == "chatgpt" {
		key := req.Env["FRIGATE_CODEX_ACCOUNT"]
		release, err := s.Deployment.claimCodexAccount(key)
		if err != nil {
			return fmt.Errorf("%w: %w", dsh.ErrBeforeSubmit, err)
		}
		defer release()
		// A login may have invalidated the check between preparation and
		// acquiring the account. Do not submit a probe for the new account.
		if rt.checkID != "" {
			err = s.Store.View(ctx, func(st *State) error {
				s.Deployment.Prepare(st)
				c := st.Settings.Checks[rt.checkID]
				version := st.Access.version(st.Access.Accounts[c.PrincipalID])
				st.Principal = Principal{ID: c.PrincipalID, Scope: "admin", AuthVersion: version}
				if c.Ref != rt.Model.Ref || !ownsChatGPTModel(st, st.Settings.Models[c.Ref]) ||
					codexAccountKey(c.PrincipalID, version) != key || projectCheck(st, c).Status != "running" {
					return forbidden()
				}
				return nil
			})
			if err != nil {
				return dsh.ErrBeforeSubmit
			}
		}
	}
	return s.V2.Run(ctx, req, receive)
}

func (s *Scheduler) check(ctx context.Context, kind string, plan ExecutionPlan, env map[string]string) (map[string]any, error) {
	var result map[string]any
	err := s.runRuntime(ctx, plan.Runtime, dsh.Request{Instance: id(), Plan: plan, Check: kind, Env: env}, func(f dsh.Frame, _ dsh.Send) error {
		if !f.OK || f.Result == nil {
			if f.Code != "" {
				return errors.New(f.Code)
			}
			return errors.New("check_failed")
		}
		// Legacy checks may omit the engine, but an explicit result for a
		// different engine must never be shown as a successful check.
		if actual, ok := f.Result["engine"]; ok {
			expected := plan.Runtime.Engine
			if expected == "" {
				expected = "dsh"
			}
			if actual != expected {
				return errors.New("protocol_mismatch")
			}
		}
		result = f.Result
		return nil
	})
	var failure *problem
	if errors.As(err, &failure) {
		return nil, failure
	} else if errors.Is(err, dsh.ErrCapability) {
		err = errors.New("capability_unavailable")
	} else if errors.Is(err, dsh.ErrBeforeSubmit) {
		err = errors.New("protocol_mismatch")
	}
	return result, err
}
func (s *Scheduler) cleanSession(parent context.Context, key string, job CleanupJob) {
	defer s.workers.Done()
	ctx, done := context.WithTimeout(parent, 30*time.Second)
	defer done()
	ok := false
	st := newState()
	s.Deployment.Prepare(st)
	if st.Routing != nil && st.Routing.Ref[2] == job.Launcher {
		plan := ExecutionPlan{Purpose: "debug", DebugID: job.DebugID, Session: PlanSession{ID: job.SessionID}}
		plan.Runtime.cleanupChatGPT = job.ChatGPT
		_, err := s.check(ctx, "cleanup", plan, nil)
		ok = err == nil
	}
	finish, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.Store.Update(finish, func(st *State) error {
		if ok {
			delete(st.Cleanup, key)
			return nil
		}
		if job.Attempts >= 3 {
			job.Status = "failed"
		}
		st.Cleanup[key] = job
		return nil
	})
	s.Notify()
}
func workspaceWait(st *State, r Run, busy []Run) string {
	if r.Plan == nil {
		return ""
	}
	env := st.Settings.Environments[r.Plan.Environment.Ref]
	count := 0
	for _, other := range busy {
		if other.Plan == nil {
			continue
		}
		o, ok := st.Occupied[other.ID]
		if !ok {
			o = st.Settings.Environments[other.Plan.Environment.Ref]
		}
		if o.Ref == env.Ref {
			count++
		}
		if r.Plan.Environment.Access == "read" && other.Plan.Environment.Access == "read" {
			continue
		}
		sameHost := o.Kind == env.Kind && (o.Kind == "local" || o.Workspace == env.Workspace || o.Cwd == env.Cwd)
		if sameHost && (within(env.Root, o.Root) || within(o.Root, env.Root)) {
			return "工作区被占用 · " + other.ID
		}
	}
	if count >= max(1, env.Capacity) {
		return "环境并发已满"
	}
	return ""
}

func (s *Scheduler) authorize(st *State, r Run) error {
	st.Principal = runPrincipal(r)
	s.Deployment.Prepare(st)
	if !canExecute(st, s.Deployment, st.Principal) {
		return forbidden()
	}
	if !canUseBinding(st, st.Bindings[r.Binding]) {
		return forbidden()
	}
	if reason := v2Waiting(st, r); reason != "" {
		return invalid("runtime_changed", reason)
	}
	if r.Plan == nil || st.Routing == nil || r.Launcher == "" || st.Routing.Ref[2] != r.Launcher || !st.Routing.Resolver {
		return invalid("launcher_missing", "原启动器或人工核对入口不可用")
	}
	return validatePin(st, r.Plan.Selection, r.Config)
}
func (s *Scheduler) executeV2(ctx context.Context, r Run) {
	var snapshot SettingsState
	var plan ExecutionPlan
	err := s.Store.View(ctx, func(st *State) error {
		current := st.Runs[r.ID]
		if current.Instance != r.Instance || current.CancelRequested != nil || current.Status != "dispatched" {
			return context.Canceled
		}
		if err := s.authorize(st, current); err != nil {
			return err
		}
		snapshot = st.Settings
		plan = *current.Plan
		plan.materialize(st)
		return nil
	})
	var env map[string]string
	if err == nil {
		err = s.Deployment.ValidateEnvironment(snapshot.Environments[plan.Environment.Ref], plan.Environment.Directory)
	}
	if err == nil {
		env, err = s.Deployment.modelEnv(snapshot, plan.Runtime.Model, runPrincipal(r))
	}
	if err == nil {
		// Credential resolution may block. A pending revocation must take
		// effect before we hand the materialized plan to the launcher.
		err = s.Store.View(ctx, func(st *State) error {
			current := st.Runs[r.ID]
			if current.Instance != r.Instance || current.CancelRequested != nil || current.Status != "dispatched" {
				return context.Canceled
			}
			return s.authorize(st, current)
		})
	}
	if err != nil {
		terminal := Frame{Type: "failed", Code: "preparation_failed", Error: "无法准备执行计划"}
		var problem *problem
		if errors.As(err, &problem) {
			terminal.Code, terminal.Error = problem.Code, problem.Message
		}
		if errors.Is(err, context.Canceled) {
			terminal = Frame{Type: "cancelled"}
		}
		s.finish(r, terminal, nil)
		return
	}
	// Project this one plan to the trusted runtime. Private root and endpoint
	// mappings and credentials are deliberately kept out of the stored plan.
	input := *r.Input
	input.Session = ""
	for kind, items := range map[string][]ResourceBinding{"skill": input.Config.Skills, "mcp": input.Config.MCP, "knowledge": input.Config.Knowledge} {
		for i := range items {
			items[i].Version = plan.Resources[kind+":"+items[i].Ref]
		}
	}
	if input.Config.Memory.Ref != "" {
		input.Config.Memory.Version = plan.Resources["memory:"+input.Config.Memory.Ref]
	}
	payload := struct {
		ExecutionPlan
		Config    Spec              `json:"config"`
		Work      *Work             `json:"work,omitempty"`
		Comments  []Comment         `json:"comments,omitempty"`
		Children  []Work            `json:"children,omitempty"`
		Artifacts []Artifact        `json:"artifacts,omitempty"`
		Team      *Team             `json:"team,omitempty"`
		Versions  map[string]string `json:"agent_versions,omitempty"`
		Leader    bool              `json:"leader"`
		Protocol  string            `json:"collaboration_protocol,omitempty"`
		Message   string            `json:"message,omitempty"`
	}{plan, input.Config, input.Work, input.Comments, input.Children, input.Artifacts, input.Team, input.Versions, input.Leader, input.Protocol, input.Message}
	terminal := Frame{}
	stopping := make(chan struct{})
	stopWatch := context.AfterFunc(ctx, func() {
		defer close(stopping)
		s.recordTimeout(ctx, r)
	})

	var wait sync.WaitGroup
	answers, cancel := context.WithCancel(ctx)
	defer cancel()
	started, accepted, session := false, false, ""
	err = s.runRuntime(ctx, plan.Runtime, dsh.Request{RunID: r.ID, Instance: r.Instance, Plan: payload, Env: env}, func(f dsh.Frame, send dsh.Send) error {
		op, end := context.WithTimeout(context.Background(), 10*time.Second)
		defer end()
		switch f.Type {
		case "observation":
			return dsh.ErrLost
		case "completed", "cancelled", "failed":
			if f.Type == "completed" && !started || f.Session != "" && session != "" && f.Session != session {
				return dsh.ErrLost
			}
			terminal = Frame{Type: f.Type, Text: f.Text, Session: f.Session, Error: f.Error, Code: f.Code}
			return nil
		case "session", "accepted", "started":
			err := s.Store.Update(op, func(st *State) error {
				cur := st.Runs[r.ID]
				if cur.Instance != r.Instance || cur.Status != "dispatched" || cur.Observation != "" {
					return dsh.ErrLost
				}
				stamp := now()
				switch f.Type {
				case "session":
					for _, other := range st.Runs {
						if other.ID != cur.ID && active(other) && other.Session == f.Session && f.Session != "" {
							return dsh.ErrLost
						}
					}
					if session != "" || f.Session == "" || f.Environment != plan.Environment.Ref || f.Directory != plan.Environment.Directory || f.Model != plan.Runtime.Model.ID || f.Resumed != (plan.Session.Mode == "resume") || f.Resumed && f.Session != plan.Session.ID {
						return dsh.ErrLost
					}
					for k, record := range st.Sessions {
						if record.ID == f.Session && k != sessionKey(cur) {
							return dsh.ErrLost
						}
					}
					session = f.Session
					cur.Session = session
					cur.Actual = &Actual{Model: f.Model, Session: f.Session, Resumed: f.Resumed, Environment: f.Environment, Directory: f.Directory}
					st.event(cur.ID, "session", cur.Actual)
				case "accepted":
					if session == "" || accepted || f.Message == "" {
						return dsh.ErrLost
					}
					accepted = true
					cur.Accepted = &stamp
					cur.RuntimeMessage = f.Message
					st.event(cur.ID, "accepted", map[string]string{"message_id": f.Message})
				case "started":
					if !accepted || started {
						return dsh.ErrLost
					}
					started = true
					cur.Status = "running"
					cur.Started = &stamp
					st.event(cur.ID, "started", map[string]string{"message_id": cur.RuntimeMessage})
				}
				st.Runs[cur.ID] = cur
				return nil
			})
			s.Notify()
			return err
		case "interaction":
			if !started || ctx.Err() != nil {
				return dsh.ErrLost
			}
			x, err := s.openInteraction(op, r, f)
			if err != nil {
				return send(map[string]any{"type": "interaction_result", "request_id": f.Request, "ok": false, "result": Answer{Outcome: "cancelled"}})
			}
			s.Notify()
			if x.Status == "answered" {
				return send(map[string]any{"type": "interaction_result", "request_id": f.Request, "ok": true, "result": Answer{Outcome: "rejected"}})
			}
			wait.Add(1)
			go func() { defer wait.Done(); s.awaitAnswer(answers, r, x, send) }()
			return nil
		case "action":
			if !started || f.Request == "" {
				return dsh.ErrLost
			}
			var result any
			var operation string
			err := s.Store.Update(op, func(st *State) error {
				cur := st.Runs[r.ID]
				if ctx.Err() != nil || cur.Instance != r.Instance || cur.Status != "running" || cur.Observation != "" {
					return forbidden()
				}
				if err := s.authorize(st, cur); err != nil {
					return err
				}
				var e error
				operation, result, e = applyTool(st, cur, f.Action)
				return e
			})
			answer := map[string]any{"type": "action_result", "request_id": f.Request, "ok": err == nil}
			if err != nil {
				msg := "操作未能确认，请使用原幂等键核对"
				var p *problem
				if errors.As(err, &p) {
					msg = p.Error()
				}
				answer["error"] = msg
				_ = s.emit(op, r.ID, "action_error", map[string]string{"error": msg})
			} else {
				answer["operation_id"] = operation
				answer["result"] = result
				s.Notify()
			}
			return send(answer)
		case "text", "diagnostic", "tool", "usage":
			payload := map[string]any{"type": f.Type, "text": f.Text, "error": f.Error, "code": f.Code, "seq": f.Seq}
			if f.Type == "tool" {
				payload["tool"] = f.Tool
			}
			if f.Type == "usage" {
				payload["usage"] = f.Usage
			}
			return s.emit(op, r.ID, f.Type, payload)
		default:
			return dsh.ErrLost
		}
	})
	cancel()
	wait.Wait()
	if !stopWatch() {
		<-stopping
	}
	if errors.Is(err, dsh.ErrBeforeSubmit) {
		terminal = Frame{Type: "failed", Code: "launcher_start_failed", Error: "启动器或版本握手失败，未提交执行"}
		var failure *problem
		if ctx.Err() != nil {
			terminal = Frame{Type: "cancelled"}
		} else if errors.As(err, &failure) {
			terminal.Code, terminal.Error = failure.Code, failure.Message
		} else if errors.Is(err, dsh.ErrCapability) {
			terminal = Frame{Type: "failed", Code: "capability_unavailable", Error: "启动器不支持所选执行引擎，未提交执行"}
		}
		err = nil
	} else if err != nil {
		err = fmt.Errorf("%w: %s", errUnknown, dsh.ErrLost.Error())
	}
	s.finish(r, terminal, err)
}
