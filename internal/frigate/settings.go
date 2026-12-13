package frigate

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func strictSetting(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("invalid_setting", "配置包含未知字段或格式不正确")
	}
	return nil
}
func validateOptions(schema map[string]OptionSchema, values map[string]any) error {
	for key, val := range values {
		rule, ok := schema[key]
		s, isText := val.(string)
		if !ok || rule.Type != "string" || !isText || !slices.Contains(rule.Enum, s) {
			return invalid("invalid_option", "参数未登记或值不在模型支持范围内")
		}
	}
	return nil
}

func (d *Deployment) ValidateEnvironment(e EnvironmentSetting, dir string) error {
	mismatch := invalid("workspace_mismatch", "工作目录超出授权范围或映射已改变")
	if !within(e.Root, dir) || strings.ContainsAny(dir, "\x00\n\r") {
		return mismatch
	}
	if e.Kind == "local" {
		root, err := d.allowedDir(e.Root)
		if err != nil || root != e.Root {
			return mismatch
		}
		actual, err := d.allowedDir(dir)
		if err != nil || !within(root, actual) || actual != filepath.Clean(dir) {
			return mismatch
		}
	} else if e.Kind == "remote" {
		actual, err := d.allowedDir(e.Cwd)
		if err != nil || actual != e.Cwd || e.Workspace == "" {
			return mismatch
		}
	} else {
		return mismatch
	}
	return nil
}

func (d *Deployment) validateEnvironment(e *EnvironmentSetting) error {
	if !among(e.Kind, "local", "remote") || !among(e.Access, "read", "write") || !among(e.Scope, "all", "admin") || e.Capacity < 1 || e.Capacity > d.MaxConcurrency {
		return invalid("invalid_environment", "请选择环境类型、权限和有效并发上限")
	}
	if !filepath.IsAbs(e.Root) || strings.ContainsAny(e.Root, "\x00\n\r") {
		return invalid("invalid_directory", "请填写绝对根目录")
	}
	e.Root = filepath.Clean(e.Root)
	if e.Directory == "" {
		e.Directory = e.Root
	}
	if !filepath.IsAbs(e.Directory) {
		e.Directory = filepath.Join(e.Root, e.Directory)
	}
	e.Directory = filepath.Clean(e.Directory)
	var err error
	if e.Kind == "local" {
		e.Root, err = d.allowedDir(e.Root)
		if err != nil {
			return err
		}
		e.Directory, err = d.allowedDir(e.Directory)
		if err != nil {
			return err
		}
		e.Cwd = ""
		e.Workspace = "local"
	} else {
		if !settingID.MatchString(e.Workspace) {
			return invalid("invalid_workspace", "远程工作区需指定已登记的引用")
		}
		e.Cwd, err = d.allowedDir(e.Cwd)
		if err != nil {
			return err
		}
	}
	return d.ValidateEnvironment(*e, e.Directory)
}

func codexProvider(p ProviderSetting, c CredentialSetting) bool {
	endpoint, err := url.Parse(p.Endpoint)
	return err == nil && endpoint.Hostname() != "" && !strings.EqualFold(strings.TrimSuffix(endpoint.Hostname(), "."), "api.deepseek.com") &&
		among(c.Source, "environment", "managed") && c.Purpose == "model" && c.Endpoint == p.Endpoint
}

func (s *Server) resourcePage(st *State, q url.Values) any {
	var rows []Resource
	for _, r := range st.Resources {
		if r.Scope == "admin" && st.Principal.Scope != "admin" {
			continue
		}
		if r.Kind == "skills" {
			r.Kind = "skill"
		}
		r.Scope = ""
		r.Engine = ""
		r.AuthMode = ""
		r.CodexSupported = nil
		if r.Status == "" {
			r.Status = "available"
		}
		if v2(st) && among(r.Kind, "model", "execution") {
			r.Status = "unconfigured"
		}
		rows = append(rows, r)
	}
	a := st.Settings
	if s.Deployment != nil {
		for _, profile := range s.Deployment.Profiles {
			rows = append(rows, Resource{Ref: profile, Kind: "profile", Name: profile, Default: a.Runtime.Profile == profile, Status: "available"})
		}
	}
	for ref, m := range a.Models {
		if !modelVisible(st, m) {
			continue
		}
		state := "available"
		p := a.Providers[m.Provider]
		supported := codexModelSupported(st, m)
		if !m.Enabled {
			state = "disabled"
		} else if m.Engine == "codex" || m.AuthMode == "chatgpt" {
			if !supported {
				state = "unconfigured"
			}
		} else if !p.Enabled {
			state = "disabled"
		} else if !s.Deployment.usableCredential(a.Credentials[p.Credential], p.Endpoint) {
			state = "unconfigured"
		}
		row := Resource{Kind: "model", Ref: ref, Engine: m.Engine, AuthMode: m.AuthMode, Name: m.Name, Default: a.Runtime.DefaultModel == ref, Version: strconv.Itoa(m.Revision), OptionsSchema: m.OptionsSchema, Status: state}
		if s.Deployment != nil && s.Deployment.codexBin != "" {
			row.CodexSupported = &supported
		}
		rows = append(rows, row)
	}
	for ref, e := range a.Environments {
		if e.Scope == "admin" && st.Principal.Scope != "admin" {
			continue
		}
		state := "available"
		if !e.Enabled {
			state = "disabled"
		}
		rows = append(rows, Resource{Kind: "execution", Ref: ref, Name: e.Name, Version: strconv.Itoa(e.Revision), Default: a.Runtime.DefaultEnvironment == ref, Directory: e.Directory, Access: e.Access, Status: state})
	}
	kind := q.Get("kind")
	if kind == "skills" {
		kind = "skill"
	}
	rows = slices.DeleteFunc(rows, func(r Resource) bool { return kind != "" && r.Kind != kind || !match(q.Get("q"), r.Name, r.Ref) })
	key := func(r Resource) string { return r.Kind + ":" + r.Ref + ":" + r.Version }
	slices.SortFunc(rows, func(a, b Resource) int { return strings.Compare(key(a), key(b)) })
	return page(rows, q, key)
}

type credentialSource struct {
	Source string `json:"source"`
	Ref    string `json:"source_ref"`
}
type runtimeView struct {
	RuntimeSettings
	Codex          codexSettingsView  `json:"codex"`
	MaxConcurrency int                `json:"max_concurrency"`
	MaxTimeout     int                `json:"max_timeout_seconds"`
	Managed        bool               `json:"managed_credentials"`
	Sources        []credentialSource `json:"credential_sources"`
	Endpoints      []string           `json:"endpoints"`
	Roots          []string           `json:"roots"`
	Profiles       []string           `json:"profiles"`
	LastCheck      *SettingCheck      `json:"last_check,omitempty"`
	CodexLastCheck *SettingCheck      `json:"codex_last_check,omitempty"`
}

func (d *Deployment) runtimeView(st *State) runtimeView {
	view := runtimeView{RuntimeSettings: st.Settings.Runtime, Codex: st.Settings.Codex.view(st), MaxConcurrency: d.MaxConcurrency, MaxTimeout: d.MaxTimeout, Managed: d.vault != nil, Endpoints: d.Endpoints, Roots: d.Roots, Profiles: d.Profiles, Sources: []credentialSource{},
		LastCheck: latestCheck(st, "runtime", "", "dsh"), CodexLastCheck: latestCheck(st, "runtime", "", "codex")}
	for _, name := range d.CredentialEnvs {
		if envAvailable(name) {
			view.Sources = append(view.Sources, credentialSource{"environment", name})
		}
	}
	for _, name := range d.DSHCredentials {
		view.Sources = append(view.Sources, credentialSource{"dsh", name})
	}
	return view
}

func (d *Deployment) updateRuntime(st *State, raw json.RawMessage) error {
	var req struct {
		Revision    int    `json:"expected_revision"`
		Profile     string `json:"profile_ref"`
		Model       string `json:"default_model_ref"`
		Environment string `json:"default_environment_ref"`
		Concurrency int    `json:"concurrency"`
		Timeout     int    `json:"timeout_seconds"`
	}
	if err := strictSetting(raw, &req); err != nil {
		return err
	}
	a := &st.Settings
	if err := revision(a.Runtime.Revision, req.Revision); err != nil {
		return err
	}
	if req.Concurrency < 1 || req.Concurrency > d.MaxConcurrency || req.Timeout < 1 || req.Timeout > d.MaxTimeout || !slices.Contains(d.Profiles, req.Profile) {
		return invalid("invalid_runtime", "Profile、并发或超时超出部署允许范围")
	}
	if req.Model != "" {
		if m := a.Models[req.Model]; m.Engine == "codex" || m.AuthMode == "chatgpt" {
			return invalid("invalid_model", "Codex 专属模型不能设为系统默认模型")
		}
		if _, err := modelFor(st, ResourceBinding{Ref: req.Model}, ""); err != nil {
			return err
		}
	}
	if req.Environment != "" && !a.Environments[req.Environment].Allows(st.Principal) {
		return invalid("resource_unresolved", "默认环境不可用")
	}
	a.Runtime = RuntimeSettings{Revision: req.Revision + 1, Protocol: d.Protocol, Profile: req.Profile, DefaultModel: req.Model, DefaultEnvironment: req.Environment, Concurrency: req.Concurrency, Timeout: req.Timeout}
	st.auditSetting("runtime.update", req.Profile, a.Runtime.Revision)
	return nil
}

func settingPage[T any](rows map[string]T, q url.Values, show func(T) T, ref func(T) string) any {
	data := make([]T, 0, len(rows))
	for _, row := range rows {
		if show != nil {
			row = show(row)
		}
		data = append(data, row)
	}
	slices.SortFunc(data, func(a, b T) int { return strings.Compare(ref(a), ref(b)) })
	return page(data, q, ref)
}
func (s *Server) settingsAPI(st *State, method string, path []string, q url.Values, raw json.RawMessage) (any, error) {
	if method == "GET" && len(path) == 2 && path[1] == "summary" {
		return settingsSummary(st), nil
	}
	if st.Principal.CanResolve && method == "GET" && len(path) == 2 && path[1] == "unknown-runs" {
		return unknownRuns(st, q), nil
	}
	d := s.Deployment
	if !st.Principal.CanManage || d == nil {
		return nil, forbidden()
	}
	a := &st.Settings
	kind, ref := pathPart(path, 1), pathPart(path, 2)
	if method != "GET" && secretText.Match(raw) {
		return nil, invalid("invalid_setting", "请使用密钥专用表单，不要在配置元数据中填写密钥")
	}
	if kind == "session-cleanup" {
		return sessionCleanup(st, method, path, q, raw)
	}
	if kind == "codex" && len(path) == 2 && method == "PUT" {
		return d.updateCodex(st, raw)
	}
	if kind == "runtime" && len(path) == 2 && among(method, "GET", "PUT") {
		if method == "PUT" {
			if err := d.updateRuntime(st, raw); err != nil {
				return nil, err
			}
		}
		return d.runtimeView(st), nil
	}
	if method == "GET" {
		switch {
		case kind == "checks" && len(path) == 3:
			c, ok := a.Checks[ref]
			if !ok || !c.visible(st) {
				return nil, missing()
			}
			return projectCheck(st, c), nil
		case len(path) != 2:
			return nil, missing()
		case kind == "metrics":
			return collectMetrics(st, now(), d.MaxTimeout), nil
		case kind == "providers":
			return settingPage(a.Providers, q, nil, func(v ProviderSetting) string { return v.Ref }), nil
		case kind == "models":
			visible := make(map[string]ModelSetting, len(a.Models))
			for ref, m := range a.Models {
				if modelVisible(st, m) {
					m.OwnerID = ""
					visible[ref] = m
				}
			}
			return settingPage(visible, q, func(v ModelSetting) ModelSetting {
				v.LastCheck = latestCheck(st, "model", v.Ref, "dsh")
				v.CodexLastCheck = latestCheck(st, "model", v.Ref, "codex")
				return v
			}, func(v ModelSetting) string { return v.Ref }), nil
		case kind == "environments":
			return settingPage(a.Environments, q, func(v EnvironmentSetting) EnvironmentSetting {
				v.LastCheck = latestCheck(st, "environment", v.Ref, "dsh")
				v.CodexLastCheck = latestCheck(st, "environment", v.Ref, "codex")
				return v
			}, func(v EnvironmentSetting) string { return v.Ref }), nil
		case kind == "credentials":
			return settingPage(a.Credentials, q, func(v CredentialSetting) CredentialSetting { return d.credentialView(st, v) }, func(v CredentialSetting) string { return v.Ref }), nil
		case kind == "audit":
			result := slices.Clone(a.Audit)
			result = slices.DeleteFunc(result, func(entry SettingAudit) bool {
				return among(entry.Action, "model.save", "check.model") && !modelVisible(st, a.Models[entry.Ref])
			})
			slices.Reverse(result)
			return map[string]any{"items": result[:min(len(result), queryLimit(q))]}, nil
		}
	}
	if method == "POST" && kind == "credentials" && len(path) == 4 && path[3] == "disable" {
		return d.disableCredential(st, ref, raw)
	}
	if method == "POST" && (kind == "runtime" && len(path) == 3 && ref == "check" || among(kind, "models", "environments") && len(path) == 4 && path[3] == "check") {
		if kind == "runtime" {
			ref = ""
		}
		return queueCheck(st, strings.TrimSuffix(kind, "s"), ref, raw)
	}
	if !(method == "POST" && len(path) == 2 || method == "PUT" && len(path) == 3) {
		return nil, missing()
	}
	if kind == "credentials" && method == "POST" {
		return d.addCredential(st, raw)
	}
	return d.writeSetting(st, kind, method, ref, raw)
}

var modelIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,199}$`)

type settingHeader struct {
	Name     string `json:"name"`
	Ref      string `json:"ref"`
	Enabled  *bool  `json:"enabled"`
	Expected int    `json:"expected_revision"`
}

func (h settingHeader) check(st *State, kind, method, ref string, current int) error {
	if !settingID.MatchString(h.Ref) || norm(h.Name) == "" || len(h.Name) > 320 || strings.ContainsAny(h.Name, "\x00\r\n") {
		return invalid("invalid_setting", "请填写名称和合法的英文引用标识")
	}
	if method == "POST" {
		if current != 0 {
			return conflict("duplicate_ref", "引用标识已存在")
		}
		for _, r := range st.Resources {
			if r.Ref == h.Ref && (r.Kind == "model" && kind == "models" || r.Kind == "execution" && kind == "environments") {
				return conflict("duplicate_ref", "与已导入的只读资源重名，请显式更换引用或移除旧映射")
			}
		}
		return nil
	}
	if current == 0 {
		return missing()
	}
	if ref != h.Ref {
		return invalid("immutable_ref", "引用标识不可修改")
	}
	return revision(current, h.Expected)
}
func (d *Deployment) writeSetting(st *State, kind, method, ref string, raw json.RawMessage) (any, error) {
	a := &st.Settings
	switch kind {
	case "providers":
		var req struct {
			settingHeader
			Endpoint   string `json:"endpoint"`
			Credential string `json:"credential_ref"`
		}
		if err := strictSetting(raw, &req); err != nil {
			return nil, err
		}
		old := a.Providers[req.Ref]
		if err := req.check(st, kind, method, ref, old.Revision); err != nil {
			return nil, err
		}
		p := ProviderSetting{Ref: req.Ref, Name: norm(req.Name), Endpoint: strings.TrimRight(req.Endpoint, "/"), Credential: req.Credential, Revision: old.Revision + 1, Enabled: req.Enabled == nil || *req.Enabled}
		if !slices.Contains(d.Endpoints, p.Endpoint) || !d.usableCredential(a.Credentials[p.Credential], p.Endpoint) {
			if p.Enabled || old.Ref == "" || p.Endpoint != old.Endpoint || p.Credential != old.Credential {
				return nil, invalid("credential_source_mismatch", "模型凭据没有授权该服务地址或已不可用")
			}
		}
		a.Providers[p.Ref] = p
		st.auditSetting("provider.save", p.Ref, p.Revision)
		return p, nil
	case "models":
		var req struct {
			settingHeader
			Engine        *string                 `json:"engine"`
			AuthMode      *string                 `json:"auth_mode"`
			Provider      string                  `json:"provider_ref"`
			ModelID       string                  `json:"model_id"`
			OptionsSchema map[string]OptionSchema `json:"options_schema"`
		}
		if err := strictSetting(raw, &req); err != nil {
			return nil, err
		}
		old := a.Models[req.Ref]
		if !modelVisible(st, old) {
			return nil, forbidden()
		}
		if err := req.check(st, kind, method, ref, old.Revision); err != nil {
			return nil, err
		}
		m := ModelSetting{Ref: req.Ref, Name: norm(req.Name), Engine: old.Engine, AuthMode: old.AuthMode, OwnerID: old.OwnerID,
			Provider: req.Provider, ModelID: req.ModelID, Revision: old.Revision + 1, Enabled: req.Enabled == nil || *req.Enabled, OptionsSchema: req.OptionsSchema}
		if req.Engine != nil {
			if !among(*req.Engine, "", "dsh", "codex") || old.Revision != 0 && old.Engine != *req.Engine {
				return nil, invalid("invalid_engine", "请选择有效的执行引擎，已有模型不能更换引擎")
			}
			m.Engine = *req.Engine
		}
		// Before global configuration, old clients may still write models
		// without an engine. Omitted authentication preserves their metadata.
		if req.AuthMode != nil {
			legacyEcho := old.Revision != 0 && old.Engine == "" && old.AuthMode == *req.AuthMode
			if m.Engine != "" || a.Codex.AuthMode != "" && !legacyEcho || !among(*req.AuthMode, "", "api_key", "chatgpt") ||
				old.Revision != 0 && (old.AuthMode == "chatgpt") != (*req.AuthMode == "chatgpt") {
				return nil, invalid("invalid_auth_mode", "请在 Codex 系统设置中配置认证方式")
			}
			m.AuthMode = *req.AuthMode
		}
		if m.Engine == "codex" || m.AuthMode == "chatgpt" {
			if err := validateEngine(st, Execution{Engine: "codex"}); err != nil {
				return nil, err
			}
			if m.Provider != "" {
				return nil, invalid("invalid_model", "Codex 模型的提供方由系统设置指定")
			}
			if m.AuthMode == "chatgpt" {
				if !personalCodexAdmin(st) {
					return nil, forbidden()
				}
				m.OwnerID = st.Principal.ID
			}
		} else if !a.Providers[m.Provider].Enabled && (m.Enabled || old.Provider != m.Provider) {
			return nil, invalid("invalid_model", "请选择有效的模型提供方")
		}
		if !modelIDPattern.MatchString(m.ModelID) {
			return nil, invalid("invalid_model", "模型 ID 无效")
		}
		for key, rule := range m.OptionsSchema {
			if key != "reasoning_effort" || rule.Type != "string" || len(rule.Enum) < 1 || len(rule.Enum) > 16 || slices.ContainsFunc(rule.Enum, func(v string) bool { return !settingID.MatchString(v) }) {
				return nil, invalid("invalid_schema", "请登记有效的推理强度枚举值")
			}
		}
		a.Models[m.Ref] = m
		st.auditSetting("model.save", m.Ref, m.Revision)
		m.OwnerID = ""
		return m, nil
	case "environments":
		var req struct {
			settingHeader
			Kind      string `json:"kind"`
			Workspace string `json:"workspace_ref"`
			Root      string `json:"root"`
			Directory string `json:"default_directory"`
			Cwd       string `json:"cwd"`
			Access    string `json:"access"`
			Capacity  int    `json:"capacity"`
			Scope     string `json:"scope"`
		}
		if err := strictSetting(raw, &req); err != nil {
			return nil, err
		}
		old := a.Environments[req.Ref]
		if err := req.check(st, kind, method, ref, old.Revision); err != nil {
			return nil, err
		}
		e := EnvironmentSetting{Ref: req.Ref, Name: norm(req.Name), Revision: old.Revision + 1, Enabled: req.Enabled == nil || *req.Enabled, Kind: req.Kind, Workspace: req.Workspace, Root: req.Root, Directory: req.Directory, Cwd: req.Cwd, Access: req.Access, Capacity: req.Capacity, Scope: req.Scope}
		if err := d.validateEnvironment(&e); err != nil {
			return nil, err
		}
		a.Environments[e.Ref] = e
		st.auditSetting("environment.save", e.Ref, e.Revision)
		return e, nil
	}
	return nil, missing()
}
