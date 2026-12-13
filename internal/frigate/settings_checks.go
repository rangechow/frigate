package frigate

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"
)

type checkReceipt struct {
	ID string `json:"check_id"`
}

// Invalidate queued and running checks as well as completed ones. A late
// result can only commit over "running", so it cannot revive an old login.
func (s *Server) invalidateChatGPTChecks(ctx context.Context, owner string) error {
	err := s.Store.Update(ctx, func(st *State) error {
		global := st.Settings.Codex
		for _, r := range st.Runs {
			if (r.Actor == owner || global.OwnerID == owner) && active(r) && runUsesChatGPT(st, r) {
				return conflict("account_busy", "个人订阅有待执行或运行中的任务，请结束后再切换账号")
			}
		}
		for key, c := range st.Settings.Checks {
			m := st.Settings.Models[c.Ref]
			account := m.OwnerID
			if global.AuthMode != "" {
				account = global.OwnerID
			}
			if c.Kind == "model" && usesChatGPT(st, c.Engine, m) && account == owner && c.Status != "stale" {
				c.Status, c.Code, c.Message = "stale", "", "登录状态已变化，请重新检查"
				st.Settings.Checks[key] = c
			}
		}
		return nil
	})
	if err == nil {
		s.Notify()
	}
	return err
}

func checkVersion(st *State, kind, ref, engine string) string {
	a := st.Settings
	version := []any{kind, ref, a.Runtime}
	if st.Routing != nil {
		version = append(version, st.Routing.Ref)
	}
	if d := deploymentOf(st); engine == "codex" && d != nil {
		version = append(version, engine, d.codexFingerprint)
	}
	switch kind {
	case "model":
		m := a.Models[ref]
		provider, owner := m.Provider, m.OwnerID
		if engine == "codex" && a.Codex.AuthMode != "" {
			version = append(version, a.Codex)
			provider, owner = a.Codex.Provider, a.Codex.OwnerID
		}
		if usesChatGPT(st, engine, m) {
			version = append(version, m.Revision, "chatgpt", st.Access.version(st.Access.Accounts[owner]))
			break
		}
		p := a.Providers[provider]
		c := a.Credentials[p.Credential]
		version = append(version, m.Revision, p.Revision, c.Revision, c.PendingOperation, c.Enabled)
	case "environment":
		version = append(version, a.Environments[ref].Revision)
	}
	return digest(version)
}
func projectCheck(st *State, c SettingCheck) SettingCheck {
	if among(c.Status, "running", "pending") && now().Sub(c.Created) > 2*time.Minute {
		failCheck(&c, "check_timeout")
	}
	if c.ConfigRevision != checkVersion(st, c.Kind, c.Ref, c.Engine) {
		c.Status = "stale"
		c.Message = "配置已变化，需要重新检查"
		c.Code = ""
	}
	return c
}
func (c SettingCheck) matches(kind, ref, engine string) bool {
	if c.Engine == "" {
		c.Engine = "dsh"
	}
	return c.Kind == kind && c.Ref == ref && c.Engine == engine
}
func (c SettingCheck) visible(st *State) bool {
	if c.Kind != "model" {
		return true
	}
	m := st.Settings.Models[c.Ref]
	// A generic model may previously have used somebody else's subscription.
	// Older records lack a mode, so don't disclose them across a settings
	// change when their original scope can no longer be verified.
	if c.Engine == "codex" && c.AuthMode != "api_key" {
		if c.AuthMode == "chatgpt" && (c.PrincipalID != st.Principal.ID || !personalCodexAdmin(st)) {
			return false
		}
		if c.ConfigRevision != checkVersion(st, c.Kind, c.Ref, c.Engine) {
			return false
		}
	}
	return modelVisible(st, m) && (!usesChatGPT(st, c.Engine, m) || ownsChatGPTModel(st, m))
}
func latestCheck(st *State, kind, ref, engine string) *SettingCheck {
	var latest SettingCheck
	for _, c := range st.Settings.Checks {
		if c.matches(kind, ref, engine) && c.Created.After(latest.Created) && c.visible(st) {
			latest = c
		}
	}
	if latest.ID == "" {
		return nil
	}
	c := projectCheck(st, latest)
	return &c
}

func queueCheck(st *State, kind, ref string, raw json.RawMessage) (any, error) {
	var request struct {
		Engine string `json:"engine"`
	}
	if err := strictSetting(raw, &request); err != nil {
		return nil, err
	}
	if request.Engine == "" {
		request.Engine = "dsh"
	}
	if _, err := makeCheckPlan(st, kind, ref, request.Engine); err != nil {
		return nil, err
	}
	t := now()
	inFlight, recent := 0, 0
	for _, c := range st.Settings.Checks {
		if c.PrincipalID == st.Principal.ID && t.Sub(c.Created) < time.Minute {
			recent++
		}
		if among(c.Status, "pending", "running") && t.Sub(c.Created) < 2*time.Minute {
			if c.matches(kind, ref, request.Engine) {
				return nil, conflict("check_pending", "此项已有检查正在进行")
			}
			inFlight++
		}
	}
	if inFlight >= 4 || recent >= 20 {
		return nil, &problem{Code: "check_rate_limit", Message: "检查过于频繁，请稍后再试", Status: 429}
	}
	check := SettingCheck{ID: id(), Kind: kind, Ref: ref, Engine: request.Engine, Status: "pending", Created: t, PrincipalID: st.Principal.ID, ConfigRevision: checkVersion(st, kind, ref, request.Engine)}
	if kind == "model" && request.Engine == "codex" {
		check.AuthMode = "api_key"
		if usesChatGPT(st, request.Engine, st.Settings.Models[ref]) {
			check.AuthMode = "chatgpt"
		}
	}
	st.Settings.Checks[check.ID] = check
	st.auditSetting("check."+kind, ref, st.Settings.Runtime.Revision)
	return checkReceipt{check.ID}, nil
}

var checkErrors = map[string]string{
	"launcher_missing":           "运行时入口未配置",
	"not_installed":              "运行时尚未安装",
	"check_timeout":              "检查超时",
	"credential_unavailable":     "凭据不可用",
	"credential_source_mismatch": "实际凭据来源与授权配置不一致",
	"provider_auth_failed":       "模型服务拒绝鉴权，请核对授权",
	"chatgpt_login_required":     "请先登录 ChatGPT，已有授权可能已过期",
	"chatgpt_account_changed":    "ChatGPT 账号已变更，请登录原账号或新建会话",
	"chatgpt_turn_failed":        "请核对个人订阅的可用模型、剩余额度和网络连接",
	"codex_turn_failed":          "Codex 模型请求失败，请核对服务是否支持 Responses API、模型 ID 和网络连接",
	"execution_state_unknown":    "未收到模型检查的最终结果，重试可能重复计费",
	"workspace_mismatch":         "工作区或目录与配置不符",
	"capability_unavailable":     "当前运行时缺少所需能力",
	"protocol_mismatch":          "协议版本不兼容",
	"resource_unresolved":        "引用的资源不可用",
	"check_failed":               "检查未通过，请核对部署配置",
}

func failCheck(c *SettingCheck, code string) {
	if checkErrors[code] == "" {
		code = "check_failed"
	}
	c.Status, c.Code, c.Message = "failed", code, checkErrors[code]
}

var versionPattern = regexp.MustCompile(`^v?[0-9][A-Za-z0-9+_.-]{0,45}$`)

func projectCheckResult(c *SettingCheck, result map[string]any, err error) {
	if err != nil {
		var p *problem
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			failCheck(c, "check_timeout")
		case errors.As(err, &p):
			failCheck(c, p.Code)
		default:
			failCheck(c, err.Error())
		}
		return
	}
	code, _ := result["code"].(string)
	if len(result) == 0 || code != "" || result["ok"] == false || result["status"] == "failed" {
		failCheck(c, code)
		return
	}
	c.Status, c.Message = "passed", "检查通过"
	// Upstream messages, addresses, environment dumps and model output are not
	// suitable check metadata. Copy only version tuples and known features.
	c.Versions = map[string]string{}
	for _, k := range []string{"runtime", "sdk", "dsh", "dsh-remote", "frigate-tools", "codex"} {
		version, _ := result[k+"_version"].(string)
		switch versions := result["versions"].(type) {
		case map[string]string:
			version = versions[k]
		case map[string]any:
			version, _ = versions[k].(string)
		}
		if versionPattern.MatchString(version) {
			c.Versions[k] = version
		}
	}
	var capabilities []string
	switch raw := result["capabilities"].(type) {
	case []string:
		capabilities = raw
	case []any:
		for _, v := range raw {
			if name, ok := v.(string); ok {
				capabilities = append(capabilities, name)
			}
		}
	case map[string]any:
		for k, v := range raw {
			if v == true {
				capabilities = append(capabilities, k)
			}
		}
	}
	for _, name := range capabilities {
		if among(name, "session", "resume", "session_resume", "cancel", "approval", "approvals", "question", "questions", "user_questions", "interaction", "interactions", "action", "actions", "tool", "tools", "platform_tools", "mcp", "skills", "memory", "knowledge", "workspace", "local", "remote", "dsh-remote", "remote_workspace", "usage", "cleanup", "runtime", "model", "environment", "check", "codex", "codex_chatgpt") {
			c.Capabilities = append(c.Capabilities, name)
		}
	}
	slices.Sort(c.Capabilities)
}

func (s *Server) runCheck(id string, p Principal) {
	d := s.Deployment
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var c SettingCheck
	var plan ExecutionPlan
	var snapshot SettingsState
	var preparation error
	err := s.Store.Update(ctx, func(st *State) error {
		st.Principal = p
		d.Prepare(st)
		current, ok := st.Settings.Checks[id]
		if !ok || current.Status != "pending" || current.PrincipalID != p.ID {
			return nil
		}
		c = projectCheck(st, current)
		if c.Status != "stale" {
			plan, preparation = makeCheckPlan(st, c.Kind, c.Ref, c.Engine)
			plan.Runtime.checkID = c.ID
			snapshot = st.Settings
			c.Status = "running"
		}
		st.Settings.Checks[id] = c
		return nil
	})
	if err != nil || c.ID == "" {
		return
	}
	s.Notify()
	if c.Status == "stale" {
		return
	}
	env := map[string]string{}
	if preparation == nil {
		switch c.Kind {
		case "model":
			env, preparation = d.modelEnv(snapshot, plan.Runtime.Model, p)
		case "environment":
			preparation = d.ValidateEnvironment(snapshot.Environments[c.Ref], plan.Environment.Directory)
		}
	}
	if preparation == nil && c.Kind == "model" && c.Engine == "codex" {
		// A global switch or a revoked credential may invalidate the probe
		// while its original key is being resolved outside the transaction.
		preparation = s.Store.View(ctx, func(st *State) error {
			st.Principal = p
			d.Prepare(st)
			current := st.Settings.Checks[id]
			if current.Status != "running" || current.PrincipalID != p.ID || !authorizedPerson(st, d, p) ||
				!current.visible(st) || c.ConfigRevision != checkVersion(st, c.Kind, c.Ref, c.Engine) {
				return forbidden()
			}
			return nil
		})
	}
	var result map[string]any
	switch {
	case preparation != nil:
		projectCheckResult(&c, nil, preparation)
	case s.RuntimeCheck == nil:
		failCheck(&c, "launcher_missing")
	default:
		result, err = s.RuntimeCheck(ctx, c.Kind, plan, env)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		projectCheckResult(&c, result, err)
	}
	t := now()
	c.CheckedAt = &t
	finish, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if err := s.Store.Update(finish, func(st *State) error {
		d.Prepare(st)
		if st.Settings.Checks[id].Status == "running" {
			st.Settings.Checks[id] = projectCheck(st, c)
		}
		return nil
	}); err == nil {
		s.Notify()
	}
}
