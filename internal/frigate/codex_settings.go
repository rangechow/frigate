package frigate

import "encoding/json"

// Only codexSettingsView crosses the HTTP boundary. The grant is stored
// with the workspace so a replacement administrator cannot inherit it.
type CodexSettings struct {
	Revision     int    `json:"revision"`
	AuthMode     string `json:"auth_mode"`
	Provider     string `json:"provider_ref,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	OwnerVersion string `json:"owner_version,omitempty"`
}

func (c CodexSettings) ownerActive(st *State) bool {
	return c.AuthMode == "chatgpt" && c.OwnerID != "" && c.OwnerVersion != "" && st.Access.Mode == "managed" &&
		authorizedPerson(st, deploymentOf(st), Principal{ID: c.OwnerID, Scope: "admin", AuthVersion: c.OwnerVersion})
}

func (c CodexSettings) ownedBy(st *State) bool {
	return c.ownerActive(st) && c.OwnerID == st.Principal.ID && c.OwnerVersion == st.Principal.AuthVersion && personalCodexAdmin(st)
}

type codexSettingsView struct {
	Revision    int    `json:"revision"`
	AuthMode    string `json:"auth_mode"`
	Provider    string `json:"provider_ref,omitempty"`
	OwnedByMe   bool   `json:"owned_by_me"`
	OwnerActive bool   `json:"owner_active"`
	CanEdit     bool   `json:"can_edit"`
}

func (c CodexSettings) view(st *State) codexSettingsView {
	d := deploymentOf(st)
	active, mine := c.ownerActive(st), c.ownedBy(st)
	canEdit := st.Principal.CanManage && (st.Access.Mode != "managed" || personalCodexAdmin(st)) &&
		v2(st) && d != nil && d.codexBin != "" && (!active || mine)
	return codexSettingsView{Revision: c.Revision, AuthMode: c.AuthMode, Provider: c.Provider,
		OwnedByMe: mine, OwnerActive: active, CanEdit: canEdit}
}

func (d *Deployment) updateCodex(st *State, raw json.RawMessage) (any, error) {
	var req struct {
		Expected *int   `json:"expected_revision"`
		AuthMode string `json:"auth_mode"`
		Provider string `json:"provider_ref"`
	}
	if err := strictSetting(raw, &req); err != nil {
		return nil, err
	}
	if req.Expected == nil {
		return nil, invalid("invalid_setting", "请提供当前 Codex 配置版本")
	}
	if err := validateEngine(st, Execution{Engine: "codex"}); err != nil {
		return nil, err
	}
	old := st.Settings.Codex
	if !old.view(st).CanEdit {
		return nil, forbidden()
	}
	if err := revision(old.Revision, *req.Expected); err != nil {
		return nil, err
	}
	next := CodexSettings{Revision: old.Revision, AuthMode: req.AuthMode, Provider: req.Provider}
	switch req.AuthMode {
	case "chatgpt":
		if !personalCodexAdmin(st) {
			return nil, forbidden()
		}
		if req.Provider != "" {
			return nil, invalid("invalid_setting", "个人 ChatGPT 登录无需选择提供方")
		}
		next.OwnerID, next.OwnerVersion = st.Principal.ID, st.Principal.AuthVersion
	case "api_key":
		p := st.Settings.Providers[req.Provider]
		c := st.Settings.Credentials[p.Credential]
		if !p.Enabled || !codexProvider(p, c) || !d.usableCredential(c, p.Endpoint) {
			return nil, invalid("credential_source_mismatch", "请选择支持 Responses API 且已配置可用密钥的提供方")
		}
	default:
		return nil, invalid("invalid_auth_mode", "请选择 Codex 的认证方式")
	}
	if old == next {
		return old.view(st), nil
	}
	for _, r := range st.Runs {
		if active(r) && runUsesCodex(st, r) {
			return nil, conflict("codex_busy", "仍有待执行或运行中的 Codex 任务，请结束后再切换认证方式")
		}
	}
	next.Revision++
	st.Settings.Codex = next
	for key, check := range st.Settings.Checks {
		if check.Kind == "model" && check.Engine == "codex" {
			check.Status, check.Code, check.Message = "stale", "", "Codex 认证配置已变化，请重新检查"
			st.Settings.Checks[key] = check
		}
	}
	st.auditSetting("codex.update", next.AuthMode, next.Revision)
	return next.view(st), nil
}
