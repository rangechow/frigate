package frigate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Routing is transient deployment state. Persist only the route fingerprint,
// never the executable, command arguments or a secret.
type Routing struct {
	deployment *Deployment
	Ref        [3]string
	Profiles   []string
	Allow      []string
	Resolver   bool
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func prepareRouting(st *State, d *Deployment) {
	route := &Routing{Profiles: d.Profiles, Resolver: d.HasResolver(), deployment: d}
	switch st.Access.Mode {
	case "managed":
		route.Resolver = hasActiveAdmin(st, d)
	case "open":
		route.Resolver = true
	case "setup":
		route.Resolver = false
	}
	for i, prefix := range []string{"", "FRIGATE_DSH_", "FRIGATE_DSH_V2_"} {
		if i == 0 {
			continue
		}
		if cmd := os.Getenv(prefix + "LAUNCHER"); cmd != "" {
			route.Ref[i] = "v" + strconv.Itoa(i) + "-" + digest([]string{cmd, os.Getenv(prefix + "ARGS"), os.Getenv("FRIGATE_DSH_HOME"), os.Getenv("FRIGATE_DSH_RESOURCES"), os.Getenv("FRIGATE_DSH_RELEASE")})[:20]
		}
	}
	if allow := norm(os.Getenv("FRIGATE_DSH_V2_ALLOW")); allow != "" {
		route.Allow = strings.Split(allow, ",")
	}
	st.Routing = route
}
func v2(st *State) bool { return st.Settings.Runtime.Protocol == 2 }
func v2Waiting(st *State, r Run) string {
	if r.Protocol != 2 {
		return ""
	}
	v, ref, err := routeFor(st, r.Purpose, r.AgentID, r.TeamID)
	if err != nil {
		return err.Error()
	}
	if v != 2 || ref != r.Launcher {
		return "等待已绑定的 v2 入口恢复，或取消此执行"
	}
	return ""
}
func routeFor(st *State, purpose, aid, team string) (int, string, error) {
	version := 1
	if v2(st) {
		version = 2
	}
	if st.Routing == nil {
		return version, "", nil
	}
	route := st.Routing
	if version == 2 {
		if !route.Resolver {
			return 2, "", invalid("resolver_required", "请先配置独立的执行核对权限")
		}
		if route.Ref[2] == "" {
			return 2, "", invalid("launcher_missing", "未配置协议 v2 启动器")
		}
		if len(route.Allow) > 0 && !slices.ContainsFunc(route.Allow, func(rule string) bool {
			rule = norm(rule)
			return rule == purpose || rule == "agent:"+aid || (team != "" && rule == "team:"+team)
		}) {
			return 2, "", invalid("capability_unavailable", "当前目标尚未开放 v2 执行")
		}
	}
	return version, route.Ref[version], nil
}

type RuntimeModel struct {
	Ref              string         `json:"ref"`
	AuthMode         string         `json:"auth_mode,omitempty"`
	AuthRevision     int            `json:"auth_revision,omitempty"`
	Version          string         `json:"version"`
	Provider         string         `json:"provider"`
	ProviderRevision int            `json:"provider_revision"`
	ID               string         `json:"id"`
	BaseURL          string         `json:"base_url,omitempty"`
	Options          map[string]any `json:"options,omitempty"`
}
type PlanRuntime struct {
	Engine  string       `json:"engine,omitempty"`
	Profile string       `json:"profile"`
	Model   RuntimeModel `json:"model"`
	Timeout int          `json:"timeout_seconds"`
	// Local controls for checks only. Do not send them in the wire plan.
	checkID        string
	cleanupChatGPT bool
}
type PlanEnvironment struct {
	Ref       string `json:"ref"`
	Revision  int    `json:"revision"`
	Kind      string `json:"kind"`
	Directory string `json:"directory"`
	Access    string `json:"access"`
	Source    string `json:"source"`
	// These three fields are materialized only for the trusted launcher.
	Workspace string `json:"workspace_ref,omitempty"`
	Root      string `json:"root,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
}
type Selection struct {
	Runtime     PlanRuntime       `json:"runtime"`
	Environment PlanEnvironment   `json:"environment"`
	Resources   map[string]string `json:"resource_versions,omitempty"`
	Mapping     string            `json:"mapping_fingerprint"`
}
type Trigger struct {
	OccurrenceID string `json:"occurrence_id,omitempty"`
	Type         string `json:"type"`
	Source       string `json:"source"`
	CommentID    string `json:"comment_id,omitempty"`
	SourceRunID  string `json:"source_run_id,omitempty"`
	Revision     int    `json:"revision,omitempty"`
	Content      string `json:"content,omitempty"`
}
type PlanAgent struct {
	ID        string `json:"id"`
	VersionID string `json:"version_id,omitempty"`
	Leader    bool   `json:"leader"`
}
type PlanTask struct {
	WorkID    string    `json:"work_id,omitempty"`
	Goal      string    `json:"goal,omitempty"`
	Triggers  []Trigger `json:"triggers"`
	Artifacts []string  `json:"artifact_ids,omitempty"`
}
type PlanSession struct {
	ID     string `json:"id,omitempty"`
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}
type ExecutionPlan struct {
	Selection
	Schema   int                `json:"schema_version"`
	RunID    string             `json:"run_id,omitempty"`
	Instance string             `json:"execution_instance,omitempty"`
	Purpose  string             `json:"purpose,omitempty"`
	DebugID  string             `json:"debug_session_id,omitempty"`
	Agent    PlanAgent          `json:"agent"`
	Binding  string             `json:"binding_id,omitempty"`
	Thread   string             `json:"thread_id,omitempty"`
	Task     PlanTask           `json:"task"`
	Session  PlanSession        `json:"session"`
	Prior    []OperationSummary `json:"previous_actions,omitempty"`
}
type Actual struct {
	Model       string `json:"model,omitempty"`
	Environment string `json:"environment_ref"`
	Directory   string `json:"directory"`
	Session     string `json:"session_id"`
	Resumed     bool   `json:"resumed"`
}
type SessionRecord struct {
	ID, LastRun, DebugID, Fingerprint string
	Updated                           time.Time
}
type CleanupJob struct {
	DebugID, SessionID, Launcher, Status string
	Next                                 time.Time
	Attempts                             int
	ChatGPT                              bool `json:",omitempty"`
}

// An omitted engine is the original DSH behavior. Leave it omitted when
// serializing old plans so existing pins and session keys remain valid.
func validateEngine(st *State, execution Execution) error {
	switch execution.Engine {
	case "", "dsh":
		return nil
	case "codex":
		d := deploymentOf(st)
		if !v2(st) || d == nil || d.codexBin == "" {
			return invalid("capability_unavailable", "当前部署未启用 Codex CLI，请配置 v2 启动器和 FRIGATE_CODEX_BIN")
		}
		if execution.Profile != "" {
			return invalid("invalid_profile", "Codex CLI 不使用 DSH Profile，请清空该设置")
		}
		return nil
	default:
		return invalid("invalid_engine", "请选择 DSH 或 Codex CLI 执行引擎")
	}
}

func modelFor(st *State, b ResourceBinding, engine string) (RuntimeModel, error) {
	s := st.Settings
	explicit := b.Ref != ""
	if b.Ref == "" {
		b.Ref = s.Runtime.DefaultModel
	}
	m := s.Models[b.Ref]
	if !m.Enabled || m.ModelID == "" || b.Version != "" && b.Version != strconv.Itoa(m.Revision) {
		return RuntimeModel{}, invalid("resource_unresolved", "模型或提供方不可用，请在设置中核对")
	}
	if !modelVisible(st, m) {
		return RuntimeModel{}, forbidden()
	}
	if engine != "codex" && (m.Engine == "codex" || m.AuthMode == "chatgpt") || engine == "codex" && m.Engine == "dsh" {
		return RuntimeModel{}, invalid("invalid_model", "模型与所选 LLM Harness 不兼容")
	}
	model := RuntimeModel{Ref: m.Ref, Version: strconv.Itoa(m.Revision), ID: m.ModelID, Options: b.Options}
	provider := m.Provider
	if engine == "codex" {
		switch s.Codex.AuthMode {
		case "":
			if m.Engine == "codex" {
				return RuntimeModel{}, invalid("codex_auth_required", "请先在系统设置选择 Codex 认证方式")
			}
		case "chatgpt", "api_key":
			model.AuthMode, model.AuthRevision = s.Codex.AuthMode, s.Codex.Revision
			provider = s.Codex.Provider
		default:
			return RuntimeModel{}, invalid("invalid_auth_mode", "Codex 系统认证配置无效")
		}
	}
	if usesChatGPT(st, engine, m) {
		if !ownsChatGPTModel(st, m) {
			return RuntimeModel{}, forbidden()
		}
		if s.Codex.AuthMode == "" && (!explicit || m.Provider != "") {
			return RuntimeModel{}, invalid("invalid_model", "ChatGPT 登录模型仅限 Codex Agent 显式选择")
		}
		model.AuthMode, model.Provider = "chatgpt", "openai"
	} else {
		p := s.Providers[provider]
		if !p.Enabled || model.AuthRevision == 0 && !among(m.AuthMode, "", "api_key") {
			return RuntimeModel{}, invalid("resource_unresolved", "模型或提供方不可用，请在设置中核对")
		}
		c := s.Credentials[p.Credential]
		if !c.Enabled || !c.Configured || c.PendingOperation != "" {
			return RuntimeModel{}, invalid("credential_unavailable", "模型凭据不可用，请联系管理员")
		}
		if engine == "codex" && !codexProvider(p, c) {
			return RuntimeModel{}, invalid("credential_source_mismatch", "Codex CLI 需使用支持 Responses API 的服务地址和环境变量或受管凭据")
		}
		model.Provider, model.ProviderRevision = provider, p.Revision
	}
	if err := validateOptions(m.OptionsSchema, b.Options); err != nil {
		return RuntimeModel{}, err
	}
	if engine == "codex" {
		for k, v := range b.Options {
			effort, _ := v.(string)
			if k != "reasoning_effort" || !among(effort, "none", "minimal", "low", "medium", "high", "xhigh") {
				return RuntimeModel{}, invalid("invalid_option", "Codex CLI 不支持该模型参数或推理强度")
			}
		}
	}
	return model, nil
}
func environmentFor(st *State, w Work, e Execution) (PlanEnvironment, error) {
	ref, source, dir := e.Target, "agent", e.Directory
	if w.Environment != "" {
		ref, source = w.Environment, "work"
		if ref != e.Target {
			dir = ""
		}
	}
	if ref == "" {
		ref, source = st.Settings.Runtime.DefaultEnvironment, "system"
	}
	if w.Directory != "" {
		dir = w.Directory
	}
	env, ok := st.Settings.Environments[ref]
	if !ok || !env.Allows(st.Principal) {
		return PlanEnvironment{}, invalid("resource_unresolved", "执行环境不可用或无权使用")
	}
	if dir == "" {
		dir = env.Directory
	}
	if dir == "" {
		dir = env.Root
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Root, dir)
	}
	if !within(env.Root, dir) || strings.ContainsRune(dir, 0) {
		return PlanEnvironment{}, invalid("workspace_mismatch", "目录不在环境允许范围内")
	}
	return PlanEnvironment{Ref: ref, Revision: env.Revision, Kind: env.Kind, Directory: filepath.Clean(dir), Access: env.Access, Source: source}, nil
}
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return filepath.IsAbs(root) && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func resourceOptions(kind string, schema map[string]OptionSchema, opts map[string]any) error {
	rest := map[string]any{}
	for k, v := range opts {
		switch {
		case kind == "memory" && k == "write":
			if _, ok := v.(bool); !ok {
				return invalid("invalid_option", "记忆写入选项应为布尔值")
			}
		case kind == "mcp" && k == "tools":
			names, ok := v.([]any)
			if !ok || len(names) == 0 {
				return invalid("invalid_option", "请至少选择一个 MCP 工具")
			}
			for _, n := range names {
				name, ok := n.(string)
				allowed := schema[k].Enum
				if !ok || !settingID.MatchString(name) || len(allowed) > 0 && !slices.Contains(allowed, name) {
					return invalid("invalid_option", "MCP 工具未获授权")
				}
			}
		default:
			rest[k] = v
		}
	}
	return validateOptions(schema, rest)
}
func resolveResources(st *State, s Spec) (map[string]string, error) {
	refs := map[string]string{}
	groups := map[string][]ResourceBinding{"skill": s.Skills, "mcp": s.MCP, "knowledge": s.Knowledge}
	if s.Memory.Ref != "" {
		groups["memory"] = []ResourceBinding{s.Memory}
	}
	for kind, group := range groups {
		for _, b := range group {
			var matches []string
			for _, r := range st.Resources {
				if r.Status == "disabled" || r.Scope == "admin" && st.Principal.Scope != "admin" {
					continue
				}
				if (r.Kind == kind || kind == "skill" && r.Kind == "skills") && r.Ref == b.Ref && (b.Version == "" || b.Version == r.Version) && !slices.Contains(matches, r.Version) {
					if err := resourceOptions(kind, r.OptionsSchema, b.Options); err != nil {
						return nil, err
					}
					matches = append(matches, r.Version)
				}
			}
			if len(matches) != 1 {
				return nil, invalid("resource_unresolved", "资源未登记或需要指定唯一版本："+kind)
			}
			refs[kind+":"+b.Ref] = matches[0]
		}
	}
	return refs, nil
}
func selectionFor(st *State, w Work, s Spec) (Selection, error) {
	var sel Selection
	var err error
	if err := validateEngine(st, s.Execution); err != nil {
		return sel, err
	}
	sel.Runtime.Engine = s.Execution.Engine
	if sel.Runtime.Engine != "codex" {
		sel.Runtime.Profile = s.Execution.Profile
		if sel.Runtime.Profile == "" {
			sel.Runtime.Profile = st.Settings.Runtime.Profile
		}
		if st.Routing != nil && !slices.Contains(st.Routing.Profiles, sel.Runtime.Profile) {
			return sel, invalid("invalid_profile", "该 Profile 未获授权")
		}
	}
	sel.Runtime.Timeout = st.Settings.Runtime.Timeout
	if sel.Runtime.Timeout == 0 {
		sel.Runtime.Timeout = 1800
	}
	if s.Execution.Timeout > 0 {
		sel.Runtime.Timeout = min(sel.Runtime.Timeout, s.Execution.Timeout)
	}
	if sel.Runtime.Model, err = modelFor(st, s.Model, sel.Runtime.Engine); err != nil {
		return sel, err
	}
	if sel.Environment, err = environmentFor(st, w, s.Execution); err != nil {
		return sel, err
	}
	if sel.Resources, err = resolveResources(st, s); err != nil {
		return sel, err
	}
	env := st.Settings.Environments[sel.Environment.Ref]
	mapping := []string{env.Kind, env.Workspace, env.Root, env.Cwd}
	if sel.Runtime.Model.AuthMode == "chatgpt" {
		owner, grant := st.Principal.ID, st.Principal.AuthVersion
		if c := st.Settings.Codex; c.AuthMode == "chatgpt" {
			owner, grant = c.OwnerID, c.OwnerVersion
		}
		mapping = append(mapping, "chatgpt", codexAccountKey(owner, grant))
	} else {
		p := st.Settings.Providers[sel.Runtime.Model.Provider]
		mapping = append(mapping, p.Endpoint, p.Credential)
	}
	if sel.Runtime.Engine == "codex" {
		mapping = append(mapping, deploymentOf(st).codexFingerprint)
	}
	sel.Mapping = digest(mapping)
	return sel, nil
}
func (sel *Selection) materialize(st *State) {
	env := st.Settings.Environments[sel.Environment.Ref]
	sel.Environment.Root, sel.Environment.Workspace, sel.Environment.Cwd = env.Root, env.Workspace, env.Cwd
	if sel.Runtime.Model.AuthMode == "chatgpt" {
		sel.Runtime.Model.BaseURL = ""
	} else {
		sel.Runtime.Model.BaseURL = st.Settings.Providers[sel.Runtime.Model.Provider].Endpoint
	}
}
func makeCheckPlan(st *State, kind, ref, engine string) (ExecutionPlan, error) {
	plan := ExecutionPlan{Schema: 2, Purpose: "check"}
	if err := validateEngine(st, Execution{Engine: engine}); err != nil {
		return plan, err
	}
	plan.Runtime.Engine = engine
	if engine != "codex" {
		plan.Runtime.Profile = st.Settings.Runtime.Profile
	}
	plan.Runtime.Timeout = 30
	var err error
	switch kind {
	case "runtime":
	case "model":
		plan.Runtime.Model, err = modelFor(st, ResourceBinding{Ref: ref}, engine)
	case "environment":
		plan.Environment, err = environmentFor(st, Work{Environment: ref}, Execution{})
	default:
		return plan, invalid("invalid_check", "检查类型无效")
	}
	plan.materialize(st)
	return plan, err
}

// Re-evaluate authority and physical mappings, but never select a new default.
func validatePin(st *State, pin Selection, s Spec) error {
	if pin.Runtime.Model.AuthMode == "chatgpt" && (s.Model.Ref == "" && pin.Runtime.Model.AuthRevision == 0 || s.Model.Ref != "" && s.Model.Ref != pin.Runtime.Model.Ref) {
		return forbidden()
	}
	s.Model.Ref, s.Model.Version = pin.Runtime.Model.Ref, pin.Runtime.Model.Version
	if s.Execution.Engine != "codex" {
		s.Execution.Profile = pin.Runtime.Profile
	}
	sel, err := selectionFor(st, Work{Environment: pin.Environment.Ref, Directory: pin.Environment.Directory}, s)
	if err != nil {
		return err
	}
	sel.Environment.Source = pin.Environment.Source
	sel.Runtime.Timeout = pin.Runtime.Timeout
	if digest(sel) != digest(pin) {
		return invalid("resource_changed", "绑定的资源版本或工作区已变化，请重新分配")
	}
	return nil
}

// v1 resolves resources in the external launcher, but catalog entries that
// are explicitly administrator-only must not cross that boundary.
func validateV1Scope(st *State, p Principal, w Work, spec Spec) error {
	if !among(spec.Execution.Engine, "", "dsh") || st.Settings.Models[spec.Model.Ref].AuthMode == "chatgpt" || st.Settings.Models[spec.Model.Ref].Engine == "codex" {
		return invalid("capability_unavailable", "v1 启动器仅支持 DSH")
	}
	if st.Access.Mode == "" || p.Scope == "admin" {
		return nil
	}
	if st.Settings.Environments[w.Environment].Scope == "admin" || st.Settings.Environments[spec.Execution.Target].Scope == "admin" {
		return forbidden()
	}
	for _, resource := range st.Resources {
		if resource.Scope != "admin" {
			continue
		}
		var refs []ResourceBinding
		switch resource.Kind {
		case "skill", "skills":
			refs = spec.Skills
		case "mcp":
			refs = spec.MCP
		case "knowledge":
			refs = spec.Knowledge
		case "memory":
			refs = []ResourceBinding{spec.Memory}
		case "model":
			refs = []ResourceBinding{spec.Model}
		case "profile":
			refs = []ResourceBinding{{Ref: spec.Execution.Profile}}
		case "execution":
			if w.Environment == resource.Ref {
				return forbidden()
			}
			refs = []ResourceBinding{{Ref: spec.Execution.Target}}
		}
		for _, ref := range refs {
			if ref.Ref == resource.Ref && (ref.Version == "" || resource.Version == "" || ref.Version == resource.Version) {
				return forbidden()
			}
		}
	}
	return nil
}

func v1RunScope(st *State, r Run) error {
	w := st.Works[r.WorkID]
	if r.Input != nil && r.Input.Work != nil {
		w = *r.Input.Work
	}
	return validateV1Scope(st, runPrincipal(r), w, r.Config)
}

func pinTarget(st *State, w Work, t *Target) {
	if t.Outcome != "enqueued" {
		return
	}
	team := ""
	b := t.binding
	if !canUseBinding(st, b) {
		t.Outcome, t.Reason = "unavailable", "Codex 认证已变更或未获本人授权，请核对设置并重新分配"
		return
	}
	if b.Team != nil {
		team = b.Team.ID
	}
	version, launcher, err := routeFor(st, "work", t.AgentID, team)
	t.route = launcher
	t.Members = nil
	if err != nil {
		t.Outcome, t.Reason = "unavailable", err.Error()
		return
	}
	if version == 1 {
		for _, versionID := range b.Versions {
			if err := validateV1Scope(st, st.Principal, w, st.Versions[versionID].Spec); err != nil {
				t.Outcome, t.Reason = "unavailable", "执行环境或资源仅限管理员使用"
				if problem, ok := err.(*problem); ok && problem.Code == "capability_unavailable" {
					t.Reason = err.Error()
				}
				break
			}
		}
		return
	}
	t.pins = st.Pins[b.ID]
	if t.pins == nil && b.Source != "" {
		t.pins = st.Pins[b.Source]
	}
	frozen := t.pins != nil
	if !frozen {
		t.pins = make(map[string]Selection)
	}
	ids := []string{t.AgentID}
	if !frozen && b.Team != nil && b.OwnerType == "team" {
		for _, m := range b.Team.Members {
			if m.AgentID != t.AgentID {
				ids = append(ids, m.AgentID)
			}
		}
	}
	for _, aid := range ids {
		v := st.Versions[b.Versions[aid]]
		p := t.pins[aid]
		if frozen {
			err = validatePin(st, p, v.Spec)
		} else {
			p, err = selectionFor(st, w, v.Spec)
			if err == nil {
				t.pins[aid] = p
			}
		}
		scope := TargetScope{Engine: p.Runtime.Engine, Environment: p.Environment.Ref, Directory: p.Environment.Directory, Access: p.Environment.Access, Model: p.Runtime.Model.Ref, Source: p.Environment.Source}
		if err != nil {
			scope = TargetScope{}
			t.Outcome, t.Reason = "unavailable", err.Error()
		}
		if aid == t.AgentID {
			t.TargetScope = scope
		}
		if len(ids) > 1 {
			m := MemberPreview{TargetScope: scope, AgentID: aid, AgentName: v.Spec.Identity.Name}
			if err != nil {
				m.Reason = err.Error()
			}
			t.Members = append(t.Members, m)
		}
	}
}

type TargetScope struct {
	Engine      string `json:"engine,omitempty"`
	Environment string `json:"environment_ref,omitempty"`
	Directory   string `json:"directory,omitempty"`
	Access      string `json:"access,omitempty"`
	Model       string `json:"model_ref,omitempty"`
	Source      string `json:"environment_source,omitempty"`
}
type MemberPreview struct {
	TargetScope
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	Reason    string `json:"reason,omitempty"`
}

func stampRun(st *State, r *Run, pin *Selection) error {
	v, ref, err := routeFor(st, r.Purpose, r.AgentID, r.TeamID)
	if err != nil {
		return err
	}
	r.Protocol, r.Launcher = v, ref
	r.ActorName = actorName(st)
	r.Actor, r.AuthScope, r.AuthVersion = st.Principal.ID, st.Principal.Scope, executionVersion(st)
	if v != 2 {
		return v1RunScope(st, *r)
	}
	if pin == nil {
		return invalid("resource_unresolved", "缺少执行计划")
	}
	if err := validatePin(st, *pin, r.Config); err != nil {
		return err
	}
	r.Plan = &ExecutionPlan{Schema: 2, RunID: r.ID, Purpose: r.Purpose, DebugID: r.DebugID, Binding: r.Binding, Thread: r.Thread, Selection: *pin, Agent: PlanAgent{ID: r.AgentID, VersionID: r.VersionID, Leader: r.Leader}}
	r.Fingerprint = digest([]any{r.Launcher, pin, r.Actor, r.AuthScope})
	return nil
}
func sessionKey(r Run) string { return digest([]string{lane(r), r.VersionID, r.Fingerprint}) }
func finalizePlan(st *State, r *Run, in *RunInput) {
	p := r.Plan
	p.Instance, p.RunID = r.Instance, r.ID
	p.Session = PlanSession{Mode: "new", Reason: "initial"}
	in.Session = ""
	if old := st.Sessions[sessionKey(*r)]; old.ID != "" && !r.Fresh && r.RetryOf == "" {
		p.Session = PlanSession{Mode: "resume", ID: old.ID}
		in.Session = old.ID
	} else if r.Fresh || r.RetryOf != "" {
		p.Session.Reason = "explicit_restart"
	}
	if r.RetryOf != "" {
		p.Prior = priorOperations(st, *r)
		if old := st.Runs[r.RetryOf]; old.Input != nil && old.Plan != nil {
			p.Task = old.Plan.Task
			return
		}
	}
	p.Task = PlanTask{WorkID: r.WorkID, Triggers: slices.Clone(r.Triggers)}
	if in.Work != nil {
		p.Task.Goal = in.Work.Title
	}
	for i, tr := range p.Task.Triggers {
		if c, ok := st.Comments[tr.CommentID]; ok && !c.Removed {
			p.Task.Triggers[i].Content = c.Body
			p.Task.Triggers[i].Revision = c.Revision
		}
	}
	for _, a := range in.Artifacts {
		p.Task.Artifacts = append(p.Task.Artifacts, a.ID)
	}
	// Only include relevant background. A resumed DSH session already owns its history.
	in.Comments = slices.DeleteFunc(in.Comments, func(c Comment) bool {
		return in.Session != "" || c.Kind == "note" || slices.Contains(r.Covered, c.ID) || r.Thread != "" && threadOf(st, c) != r.Thread
	})
	if len(in.Comments) > 20 {
		in.Comments = in.Comments[len(in.Comments)-20:]
	}
	budget := 64000
	for i := len(in.Comments) - 1; i >= 0; i-- {
		budget -= len(in.Comments[i].Body)
		if budget < 0 {
			in.Comments = in.Comments[i+1:]
			break
		}
	}
}
