package frigate

import (
	"strconv"
	"strings"
)

// A delegated run has the shared automation resource scope. Its authorization
// version additionally binds the owner's grant and the system credential
// revision. It cannot act as an administrator or attach to a manual session.
const codexAutomationPrefix = "automation/codex/"

func automationOwner(id, version string) string {
	return codexAutomationPrefix + digest([]string{id, version}) + "/"
}

func (c CodexSettings) automationVersion() string {
	return automationOwner(c.OwnerID, c.OwnerVersion) + strconv.Itoa(c.Revision)
}

func (c CodexSettings) permits(p Principal) bool {
	if c.AuthMode != "chatgpt" || c.OwnerID == "" || c.OwnerVersion == "" {
		return false
	}
	return (p.Scope == "admin" && p.ID == c.OwnerID && p.AuthVersion == c.OwnerVersion) ||
		(p.ID == "shared" && p.Scope == "user" && p.AuthVersion == c.automationVersion())
}

// Only a saved, owner-authorized schedule or authenticated webhook can mint
// a delegated grant. Ordinary automation has no subscription access.
func codexAutomation(st *State, ownerID, ownerVersion string) Principal {
	p := principalFor("shared", "user")
	c := st.Settings.Codex
	if c.ownerActive(st) && c.OwnerID == ownerID && c.OwnerVersion == ownerVersion {
		p.AuthVersion = c.automationVersion()
	}
	return p
}

func targetUsesCodex(st *State, typ, id string) bool {
	uses := func(aid string) bool {
		return st.Versions[st.Agents[aid].Published].Spec.Execution.Engine == "codex"
	}
	if typ == "agent" {
		return uses(id)
	}
	if typ == "team" {
		t := st.Teams[id]
		for _, member := range t.Members {
			if uses(member.AgentID) {
				return true
			}
		}
		return uses(t.Leader)
	}
	return false
}

func bindingUsesCodex(st *State, b Binding) bool {
	for _, vid := range b.Versions {
		if st.Versions[vid].Spec.Execution.Engine == "codex" {
			return true
		}
	}
	for _, key := range []string{b.ID, b.Source} {
		for _, pin := range st.Pins[key] {
			if pin.Runtime.Engine == "codex" {
				return true
			}
		}
	}
	return false
}

func runUsesCodex(st *State, r Run) bool {
	return r.Config.Execution.Engine == "codex" || r.Plan != nil && r.Plan.Runtime.Engine == "codex" ||
		bindingUsesCodex(st, st.Bindings[r.Binding])
}

func usesChatGPT(st *State, engine string, m ModelSetting) bool {
	if engine != "codex" {
		return false
	}
	if c := st.Settings.Codex; c.AuthMode != "" {
		return c.AuthMode == "chatgpt"
	}
	return m.AuthMode == "chatgpt"
}

func ownsChatGPTModel(st *State, m ModelSetting) bool {
	c := st.Settings.Codex
	if c.AuthMode != "" {
		return c.ownerActive(st) && c.permits(st.Principal) && (m.OwnerID == "" || m.OwnerID == c.OwnerID)
	}
	return m.AuthMode == "chatgpt" && m.OwnerID != "" && m.OwnerID == st.Principal.ID && personalCodexAdmin(st)
}

// Old private model records remain private. A new Codex model carries no
// account identity; the system setting selects its credentials at dispatch.
func modelVisible(st *State, m ModelSetting) bool {
	return m.AuthMode != "chatgpt" || m.OwnerID != "" && (m.OwnerID == st.Principal.ID && personalCodexAdmin(st) ||
		st.Principal.ID == "shared" && ownsChatGPTModel(st, m))
}

func codexModelSupported(st *State, m ModelSetting) bool {
	d := deploymentOf(st)
	if d == nil || !m.Enabled || !v2(st) || d.codexBin == "" {
		return false
	}
	model, err := modelFor(st, ResourceBinding{Ref: m.Ref}, "codex")
	if err != nil {
		return false
	}
	provider := st.Settings.Providers[model.Provider]
	return model.AuthMode == "chatgpt" || d.usableCredential(st.Settings.Credentials[provider.Credential], provider.Endpoint)
}

func checkPersonalModel(st *State, spec Spec) error {
	m := st.Settings.Models[spec.Model.Ref]
	if !modelVisible(st, m) {
		return forbidden()
	}
	if spec.Execution.Engine == "codex" {
		if usesChatGPT(st, "codex", m) && !ownsChatGPTModel(st, m) {
			return forbidden()
		}
		if m.Engine == "dsh" {
			return invalid("invalid_model", "请选择适用于 Codex 的模型")
		}
	} else if m.Engine == "codex" || m.AuthMode == "chatgpt" {
		return invalid("invalid_model", "该模型仅支持 Codex CLI")
	}
	return nil
}

// Include frozen pins and inherited roles, even if the addressed member
// uses DSH. A leader can still delegate to a Codex model.
func personalBindingRefs(st *State, b Binding) []string {
	var refs []string
	for _, versionID := range b.Versions {
		spec := st.Versions[versionID].Spec
		if usesChatGPT(st, spec.Execution.Engine, st.Settings.Models[spec.Model.Ref]) {
			refs = append(refs, spec.Model.Ref)
		}
	}
	for _, key := range []string{b.ID, b.Source} {
		for _, pin := range st.Pins[key] {
			if m := pin.Runtime.Model; m.AuthMode == "chatgpt" {
				refs = append(refs, m.Ref)
			}
		}
	}
	return refs
}

func runUsesChatGPT(st *State, r Run) bool {
	return r.Plan != nil && r.Plan.Runtime.Model.AuthMode == "chatgpt" ||
		usesChatGPT(st, r.Config.Execution.Engine, st.Settings.Models[r.Config.Model.Ref]) ||
		len(personalBindingRefs(st, st.Bindings[r.Binding])) != 0
}

func automationOwnsBinding(st *State, bound Binding) bool {
	c := st.Settings.Codex
	return st.Principal.ID == "shared" && c.ownerActive(st) && c.permits(st.Principal) &&
		bound.AuthScope == "admin" && bound.Actor == c.OwnerID && bound.AuthVersion == c.OwnerVersion && bindingUsesCodex(st, bound)
}

func canUseBinding(st *State, b Binding) bool {
	refs := personalBindingRefs(st, b)
	for _, ref := range refs {
		if !ownsChatGPTModel(st, st.Settings.Models[ref]) {
			return false
		}
	}
	for _, key := range []string{b.ID, b.Source} {
		if key == "" {
			continue
		}
		// Even a DSH leader must not reuse a mixed team's old credentials.
		for _, pin := range st.Pins[key] {
			if pin.Runtime.Engine == "codex" && pin.Runtime.Model.AuthRevision != st.Settings.Codex.Revision {
				return false
			}
		}
		if len(refs) == 0 {
			continue
		}
		prior := st.Bindings[key]
		p := st.Principal
		if prior.Actor == p.ID && prior.AuthVersion == p.AuthVersion && prior.AuthScope == p.Scope {
			continue
		}
		if automationOwnsBinding(st, prior) {
			continue
		}
		// The subscription owner can answer an approval or follow up on
		// their own automation, under the owner's separate session identity.
		c := st.Settings.Codex
		if !c.ownedBy(st) || prior.Actor != "shared" || prior.AuthScope != "user" || prior.AuthVersion != c.automationVersion() {
			return false
		}
	}
	return true
}

// Only the trusted runtime receives the account key. It is always derived
// from the owner's active authorization, never from a webhook body or Agent.
func (d *Deployment) modelEnv(settings SettingsState, model RuntimeModel, actor Principal) (map[string]string, error) {
	if model.AuthMode == "chatgpt" {
		m := settings.Models[model.Ref]
		c := settings.Codex
		if c.AuthMode == "" {
			if m.AuthMode != "chatgpt" || m.OwnerID == "" || m.OwnerID != actor.ID || actor.Scope != "admin" || actor.AuthVersion == "" || model.AuthRevision != 0 {
				return nil, forbidden()
			}
			c.OwnerID, c.OwnerVersion = actor.ID, actor.AuthVersion
		} else if !c.permits(actor) || c.Revision != model.AuthRevision || m.OwnerID != "" && m.OwnerID != c.OwnerID {
			return nil, forbidden()
		}
		return map[string]string{
			"FRIGATE_EXPECT_CREDENTIAL_SOURCE": "chatgpt",
			"FRIGATE_CODEX_ACCOUNT":            codexAccountKey(c.OwnerID, c.OwnerVersion),
		}, nil
	}
	if model.AuthRevision != 0 && (settings.Codex.AuthMode != "api_key" || settings.Codex.Revision != model.AuthRevision || settings.Codex.Provider != model.Provider) {
		return nil, forbidden()
	}
	return d.CredentialEnv(&State{Settings: settings}, settings.Providers[model.Provider])
}

func delegatedCodex(p Principal) bool {
	return p.ID == "shared" && p.Scope == "user" && strings.HasPrefix(p.AuthVersion, codexAutomationPrefix)
}
