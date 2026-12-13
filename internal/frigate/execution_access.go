package frigate

import (
	"slices"
	"strings"
)

// Automated requests use the same resource scope as the old shared login,
// but must never resume a conversation opened by that login.
const automationVersion = "automation/v1"
const authorizationRevoked = "authorization_revoked"

func deploymentOf(st *State) *Deployment {
	if st.Routing != nil {
		return st.Routing.deployment
	}
	return nil
}

func executionVersion(st *State) string {
	p := st.Principal
	if delegatedCodex(p) {
		return p.AuthVersion
	}
	if st.Access.Mode != "" && p.ID == "shared" && p.Scope == "user" {
		return automationVersion
	}
	return p.AuthVersion
}

func runPrincipal(r Run) Principal {
	return Principal{ID: r.Actor, Scope: r.AuthScope, AuthVersion: r.AuthVersion}
}

func canExecute(st *State, d *Deployment, p Principal) bool {
	if delegatedCodex(p) {
		c := st.Settings.Codex
		return st.Access.Mode == "managed" && c.permits(p) &&
			authorizedPerson(st, d, Principal{ID: c.OwnerID, Scope: "admin", AuthVersion: c.OwnerVersion})
	}
	if st.Access.Mode != "" && p.ID == "shared" {
		return among(st.Access.Mode, "open", "managed") && p.Scope == "user" && p.AuthVersion == automationVersion
	}
	return authorizedPerson(st, d, p)
}

// Compare the grant, not the browser session. Signing out does not revoke
// already authorized background work; changing role or mode does.
func canRetryActor(st *State, r Run) bool {
	if r.Reason == authorizationRevoked {
		return false
	}
	p := st.Principal
	if st.Access.Mode == "" && r.Actor == "" && p.ID == "shared" && r.Protocol != 2 && r.FollowUp == nil {
		return true // pre-identity v1 records
	}
	return p.ID == r.Actor && p.Scope == r.AuthScope && p.AuthVersion == r.AuthVersion && canExecute(st, deploymentOf(st), p)
}

// Before named accounts, both people and automation ran as shared/user.
// A Work's origin alone says nothing about the origin of later requests.
// Trust the initial webhook assignment, recorded schedule occurrences and
// their provably machine-generated continuations. Leave ambiguous bindings
// unstamped so a future automatic wake cannot inherit their sessions.
func legacyAutomation(st *State) (runs, bindings map[string]bool) {
	runs, bindings = map[string]bool{}, map[string]bool{}
	firstWork, firstBinding := map[string]string{}, map[string]string{}
	var history []string
	for _, r := range st.Runs {
		if r.Purpose == "work" {
			history = append(history, r.ID)
		}
	}
	slices.SortFunc(history, func(a, b string) int {
		if cmp := st.Runs[a].Created.Compare(st.Runs[b].Created); cmp != 0 {
			return cmp
		}
		return strings.Compare(a, b)
	})
	for _, key := range history {
		r := st.Runs[key]
		if firstWork[r.WorkID] == "" {
			firstWork[r.WorkID] = key
		}
		if firstBinding[r.Binding] == "" {
			firstBinding[r.Binding] = key
		}
		if r.Actor != "shared" || r.AuthScope != "user" || r.AuthVersion != "" || r.RetryOf != "" {
			continue
		}
		w, b := st.Works[r.WorkID], st.Bindings[r.Binding]
		if w.ID == "" || b.ID == "" || b.WorkID != w.ID || b.Actor != "shared" || b.AuthScope != "user" {
			continue
		}
		first := firstWork[w.ID] == r.ID && r.Trigger == "assignment"
		hook := first && w.Webhook != nil && w.Webhook.ReceiptID != "" && r.Leader && r.TeamID == w.Webhook.TeamID
		scheduled := r.Schedule != nil && r.Schedule.OccurrenceID != ""
		root := first && scheduled && w.Schedule != nil && w.Schedule.OccurrenceID == r.Schedule.OccurrenceID
		follow := scheduled && r.Trigger == followUpTrigger && r.FollowUp != nil && r.FollowUp.Binding == b.ID
		if (hook || root || follow) && firstBinding[b.ID] == r.ID {
			bindings[b.ID] = true
		}
		if !bindings[b.ID] {
			continue
		}
		automatic := hook || root || follow || r.Trigger == "children_closed"
		if r.Trigger == "comment" && len(r.Triggers) > 0 {
			automatic = true
		}
		for _, tr := range r.Triggers {
			if tr.Type == "comment" && (tr.SourceRunID == "" || !runs[tr.SourceRunID]) {
				automatic = false
			}
		}
		if automatic {
			runs[r.ID] = true
		}
	}
	return runs, bindings
}

// Preview and commit must make the same decision about legacy automations.
func affectedRuns(st *State, personID string) []Run {
	var legacy map[string]bool
	if personID == "" && st.Access.Mode == "" {
		legacy, _ = legacyAutomation(st)
	}
	return humanRuns(st, personID, legacy)
}

func humanRuns(st *State, personID string, legacy map[string]bool) []Run {
	var rows []Run
	for _, r := range st.Runs {
		delegated := delegatedCodex(runPrincipal(r)) && st.Settings.Codex.OwnerID == personID
		if !active(r) || personID != "" && r.Actor != personID && !delegated {
			continue
		}
		if legacy[r.ID] || r.Actor == "shared" && r.AuthScope == "user" && r.AuthVersion == automationVersion {
			continue
		}
		rows = append(rows, r)
	}
	return rows
}

func revokeRuns(st *State, personID, by string) {
	saved := st.Principal
	defer func() { st.Principal = saved }()
	st.Principal = Principal{ID: by}
	if personID == "" && st.Access.Mode == "" {
		runs, bindings := legacyAutomation(st)
		for key := range bindings {
			b := st.Bindings[key]
			b.AuthVersion = automationVersion
			st.Bindings[key] = b
		}
		for key := range runs {
			r := st.Runs[key]
			if active(r) {
				r.AuthVersion = automationVersion
				st.Runs[key] = r
			}
		}
	}
	for _, r := range humanRuns(st, personID, nil) {
		revokeRun(st, &r, by)
	}
}

func revokeRun(st *State, r *Run, by string) {
	if r.Reason == authorizationRevoked {
		return
	}
	stopExecution(st, r, by)
	r.Reason = authorizationRevoked
	r.WaitReason = ""
	if r.Error == "" {
		r.Error = "人员权限已变更"
	}
	if r.WorkID != "" {
		activity(st, r.WorkID, r.TeamID, r.ID, authorizationRevoked, "人员权限已变更")
	}
	st.Runs[r.ID] = *r
}
