package frigate

// An automation only retains the identity that approved its Codex target.
// Administrative rights, browser sessions and login credentials stay out.
// A later role or access-mode change invalidates this authorization.
type automationGrant struct {
	ID      string
	Version string
}

func automationSigner(st *State) *automationGrant {
	if !personalCodexAdmin(st) {
		return nil
	}
	return &automationGrant{ID: st.Principal.ID, Version: st.Principal.AuthVersion}
}

func (g *automationGrant) matches(c CodexSettings) bool {
	return g != nil && g.ID != "" && g.ID == c.OwnerID && g.Version != "" && g.Version == c.OwnerVersion
}

func automationPrincipal(st *State, codex bool, grant *automationGrant) (Principal, error) {
	c := st.Settings.Codex
	if !codex || c.AuthMode != "chatgpt" {
		return principalFor("shared", "user"), nil
	}
	if grant != nil {
		if p := codexAutomation(st, grant.ID, grant.Version); delegatedCodex(p) {
			return p, nil
		}
	}
	return Principal{}, invalid("codex_approval_required", "请由当前 ChatGPT 账号所有者核对并重新保存自动化配置")
}

func (s WorkSchedule) usesCodex(st *State, initial *ScheduleTemplate) bool {
	if s.Template != nil {
		initial = s.Template
	}
	if initial != nil {
		return targetUsesCodex(st, initial.AssigneeType, initial.AssigneeID)
	}
	// A follow-up must honor the original versions, including those
	// inherited from a parent Team whose current membership may differ.
	b, err := ownerBinding(st, st.Works[s.WorkID])
	return err == nil && bindingUsesCodex(st, b)
}

func (s WorkSchedule) dispatchPrincipal(st *State, manual bool) (Principal, error) {
	codex := s.usesCodex(st, nil)
	if manual && codex && st.Settings.Codex.AuthMode == "chatgpt" && !st.Settings.Codex.ownedBy(st) {
		return Principal{}, forbidden()
	}
	return automationPrincipal(st, codex, s.CodexGrant)
}
