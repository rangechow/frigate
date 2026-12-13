package frigate

func ownsChatGPTModel(st *State, m ModelSetting) bool {
	return m.AuthMode == "chatgpt" && m.OwnerID != "" && m.OwnerID == st.Principal.ID && personalCodexAdmin(st)
}

func modelVisible(st *State, m ModelSetting) bool {
	return m.AuthMode != "chatgpt" || ownsChatGPTModel(st, m)
}

func checkPersonalModel(st *State, spec Spec) error {
	m := st.Settings.Models[spec.Model.Ref]
	if m.AuthMode != "chatgpt" {
		return nil
	}
	if !ownsChatGPTModel(st, m) {
		return forbidden()
	}
	if spec.Execution.Engine != "codex" {
		return invalid("invalid_model", "ChatGPT 登录模型仅限 Codex Agent 使用")
	}
	return nil
}

// Include frozen pins and inherited roles, even if the addressed member
// uses an API key. A leader can still delegate to a personal model.
func personalBindingRefs(st *State, b Binding) []string {
	var refs []string
	for _, versionID := range b.Versions {
		ref := st.Versions[versionID].Spec.Model.Ref
		if st.Settings.Models[ref].AuthMode == "chatgpt" {
			refs = append(refs, ref)
		}
	}
	for _, key := range []string{b.ID, b.Source} {
		if key == "" {
			continue
		}
		for _, pin := range st.Pins[key] {
			m := pin.Runtime.Model
			if m.AuthMode == "chatgpt" {
				refs = append(refs, m.Ref)
			}
		}
	}
	return refs
}

func runUsesChatGPT(st *State, r Run) bool {
	return r.Plan != nil && r.Plan.Runtime.Model.AuthMode == "chatgpt" ||
		st.Settings.Models[r.Config.Model.Ref].AuthMode == "chatgpt" ||
		len(personalBindingRefs(st, st.Bindings[r.Binding])) != 0
}

func canUseBinding(st *State, b Binding) bool {
	refs := personalBindingRefs(st, b)
	if len(refs) == 0 {
		return true
	}
	for _, ref := range refs {
		if !ownsChatGPTModel(st, st.Settings.Models[ref]) {
			return false
		}
	}
	// An API-key leader's own plan has no account credential. Its frozen
	// team still belongs to the original personal authorization generation.
	for _, key := range []string{b.ID, b.Source} {
		prior := st.Bindings[key]
		if key != "" && (prior.Actor != st.Principal.ID || prior.AuthVersion != st.Principal.AuthVersion || prior.AuthScope != "admin") {
			return false
		}
	}
	return true
}

// The account key belongs only in the trusted runtime environment. Never
// look up a user-defined provider named "openai" for a ChatGPT login.
func (d *Deployment) modelEnv(settings SettingsState, model RuntimeModel, actor Principal) (map[string]string, error) {
	if model.AuthMode == "chatgpt" {
		m := settings.Models[model.Ref]
		if m.AuthMode != "chatgpt" || m.OwnerID == "" || m.OwnerID != actor.ID || actor.Scope != "admin" || actor.AuthVersion == "" {
			return nil, forbidden()
		}
		return map[string]string{
			"FRIGATE_EXPECT_CREDENTIAL_SOURCE": "chatgpt",
			"FRIGATE_CODEX_ACCOUNT":            codexAccountKey(actor.ID, actor.AuthVersion),
		}, nil
	}
	return d.CredentialEnv(&State{Settings: settings}, settings.Providers[model.Provider])
}
