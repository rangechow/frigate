package frigate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSystemCodexSettingsHTTP(t *testing.T) {
	t.Setenv("FRIGATE_CODEX_BIN", "/opt/fixture/codex")
	s, _ := v2Test(t)
	admin := settingsClient{server: s}
	admin.session = admin.call(t, "POST", "auth/login", `{"password":"local-test-only"}`, 200).Result().Cookies()[0]
	const endpoint = "settings/codex"
	const api = `{"expected_revision":0,"auth_mode":"api_key","provider_ref":"local"}`
	shared := settingsClient{server: s}
	shared.call(t, "PUT", endpoint, api, 403)
	admin.call(t, "GET", endpoint+"/account", "", 403)
	admin.call(t, "PUT", endpoint, `{"expected_revision":0,"auth_mode":"chatgpt"}`, 403)
	admin.call(t, "PUT", endpoint, `{"expected_revision":0,"auth_mode":"api_key","provider_ref":"missing"}`, 422)
	admin.call(t, "PUT", endpoint, `{"expected_revision":0,"auth_mode":"api_key","provider_ref":"local","owner_id":"admin"}`, 422)
	admin.call(t, "PUT", endpoint, `{"auth_mode":"api_key","provider_ref":"local"}`, 422)
	original := as[runtimeView](t, admin.call(t, "GET", "settings/runtime", "", 200).Body.Bytes())
	if !original.Codex.CanEdit || original.Codex.Revision != 0 || original.Codex.AuthMode != "" {
		t.Fatalf("wrong initial Codex config: %+v", original.Codex)
	}
	headers := []string{"Idempotency-Key", "set-codex"}
	updated := admin.call(t, "PUT", endpoint, api, 200, headers...).Body.String()
	if again := admin.call(t, "PUT", endpoint, api, 200, headers...).Body.String(); again != updated {
		t.Fatal("lost idempotent response")
	}
	admin.call(t, "PUT", endpoint, api, 409)
	admin.call(t, "PUT", endpoint, `{"expected_revision":1,"auth_mode":"chatgpt"}`, 409, headers...)
	for _, path := range []string{"settings/runtime", "settings/summary"} {
		data := admin.call(t, "GET", path, "", 200).Body.Bytes()
		if path == "settings/summary" {
			data = as[map[string]json.RawMessage](t, data)["runtime"]
		}
		v := as[runtimeView](t, data)
		if v.Codex.Revision != 1 || v.Codex.AuthMode != "api_key" || v.Codex.Provider != "local" || v.Codex.OwnedByMe || v.Codex.OwnerActive || !v.Codex.CanEdit {
			t.Fatalf("%s: wrong settings: %+v", path, v.Codex)
		}
	}
	// DSH settings have their own revision and retain the existing default.
	current := as[runtimeView](t, admin.call(t, "GET", "settings/runtime", "", 200).Body.Bytes())
	if current.RuntimeSettings != original.RuntimeSettings {
		t.Fatal("Codex configuration changed DSH defaults")
	}
	const model = `{"name":"Code","ref":"code","engine":"codex","model_id":"model-a"}`
	body := admin.call(t, "POST", "settings/models", model, 201).Body.String()
	if strings.Contains(body, "provider_ref") || strings.Contains(body, "auth_mode") || strings.Contains(body, "owner_id") {
		t.Fatal("Codex model saved an authentication binding")
	}
	for _, extra := range []string{`"provider_ref":"local"`, `"auth_mode":"chatgpt"`, `"auth_mode":"api_key"`} {
		admin.call(t, "POST", "settings/models", strings.Replace(model, `"ref":"code"`, `"ref":"bad",`+extra, 1), 422)
	}
	admin.call(t, "POST", "settings/models", `{"name":"Old","ref":"old","auth_mode":"chatgpt","model_id":"old"}`, 422)
	admin.call(t, "POST", "settings/models", `{"name":"D","ref":"d","engine":"dsh","model_id":"d"}`, 422)
	admin.call(t, "POST", "settings/models", `{"name":"D","ref":"d","engine":"dsh","model_id":"d","provider_ref":"local"}`, 201)
	admin.call(t, "PUT", "settings/models/code", `{"expected_revision":1,"name":"Code","ref":"code","engine":"dsh","model_id":"same","provider_ref":"local"}`, 422)
	admin.call(t, "PUT", "settings/runtime", `{"expected_revision":1,"profile_ref":"frigate","default_model_ref":"code","concurrency":1,"timeout_seconds":60}`, 422)
	admin.call(t, "POST", "settings/models/d/check", `{"engine":"codex"}`, 422)
	admin.call(t, "POST", "settings/models/code/check", `{}`, 422)
	admin.call(t, "PUT", "settings/runtime", `{"expected_revision":1,"profile_ref":"frigate","default_model_ref":"d","concurrency":1,"timeout_seconds":60}`, 200)
	if err := s.Store.View(context.Background(), func(st *State) error {
		s.Deployment.Prepare(st)
		if _, err := modelFor(st, ResourceBinding{}, "codex"); err == nil {
			t.Fatal("Codex inherited a DSH-only default")
		}
		_, err := modelFor(st, ResourceBinding{Ref: "code"}, "codex")
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSystemCodexOwnerAndRecovery(t *testing.T) {
	s, _, st, alice, bob := personalModelFixture(t)
	d := s.Deployment
	const personal = `{"expected_revision":0,"auth_mode":"chatgpt"}`
	result, err := d.updateCodex(st, []byte(personal))
	if err != nil {
		t.Fatal(err)
	}
	c := st.Settings.Codex
	if c.OwnerID != alice.ID || c.OwnerVersion != alice.AuthVersion || !c.ownedBy(st) || !c.ownerActive(st) || c.Provider != "" {
		t.Fatal("owner grant not bound")
	}
	for _, data := range []any{result, d.runtimeView(st), settingsSummary(st)} {
		raw := obj(t, data)
		if strings.Contains(raw, "owner_id") || strings.Contains(raw, "owner_version") || strings.Contains(raw, alice.ID) || strings.Contains(raw, alice.AuthVersion) {
			t.Fatal("private owner identity disclosed")
		}
	}
	const oldUpdate = `{"expected_revision":1,"name":"Old","ref":"personal","model_id":"old-edit"}`
	if _, err := d.writeSetting(st, "models", "PUT", "personal", []byte(oldUpdate)); err != nil || st.Settings.Models["personal"].OwnerID != alice.ID || st.Settings.Models["personal"].AuthMode != "chatgpt" {
		t.Fatalf("legacy model lost private binding: %v", err)
	}
	const api = `{"expected_revision":1,"auth_mode":"api_key","provider_ref":"local"}`
	st.Principal = bob
	if v := c.view(st); v.CanEdit || v.OwnedByMe || !v.OwnerActive {
		t.Fatalf("another admin acquired ownership: %+v", v)
	}
	if _, err := d.updateCodex(st, []byte(api)); err == nil {
		t.Fatal("another administrator changed an active subscription")
	}
	if _, err := makeCheckPlan(st, "model", "chat", "codex"); err == nil {
		t.Fatal("another administrator borrowed a subscription via a generic model")
	}
	u := st.Access.Accounts[alice.ID]
	u.Generation = id()
	st.Access.Accounts[alice.ID] = u
	if !c.view(st).CanEdit || c.ownerActive(st) {
		t.Fatal("replacement did not revoke the owner's generation")
	}
	st.Principal = alice
	if c.ownedBy(st) || c.view(st).CanEdit {
		t.Fatal("stale credentials can still change settings")
	}
	st.Principal = bob
	if _, err := d.updateCodex(st, []byte(api)); err != nil {
		t.Fatal(err)
	}
	if c = st.Settings.Codex; c.OwnerID != "" || c.OwnerVersion != "" || c.AuthMode != "api_key" || c.Revision != 2 {
		t.Fatal("new global API key retained a prior grant")
	}
	if modelVisible(st, st.Settings.Models["personal"]) {
		t.Fatal("global API key made an old private model public")
	}
}

func TestSystemCodexBusyChecksAndLegacyRouting(t *testing.T) {
	s, _, st, alice, _ := personalModelFixture(t)
	d := s.Deployment
	const api = `{"expected_revision":0,"auth_mode":"api_key","provider_ref":"local"}`
	st.Bindings["mixed"] = Binding{ID: "mixed", Source: "root"}
	st.Pins["root"] = map[string]Selection{"member": {Runtime: PlanRuntime{Engine: "codex"}}}
	for _, status := range []string{"queued", "dispatched", "running"} {
		st.Runs["mixed"] = Run{Status: status, Binding: "mixed"}
		if _, err := d.updateCodex(st, []byte(api)); err == nil || st.Settings.Codex.Revision != 0 {
			t.Fatalf("mixed team allowed a switch when %s", status)
		}
	}
	delete(st.Runs, "mixed")
	st.Runs["dsh"] = Run{Status: "running", Config: Spec{Execution: Execution{Engine: "dsh"}}}
	a := &st.Settings
	for _, engine := range []string{"dsh", "codex"} {
		a.Checks[engine] = SettingCheck{ID: engine, Kind: "model", Ref: "chat", Engine: engine, Created: now(), Status: "passed", ConfigRevision: checkVersion(st, "model", "chat", engine)}
	}
	if _, err := d.updateCodex(st, []byte(api)); err != nil {
		t.Fatal(err)
	}
	if projectCheck(st, a.Checks["dsh"]).Status != "passed" || a.Checks["codex"].Status != "stale" {
		t.Fatal("did not invalidate only Codex checks")
	}
	a.Providers["disabled"] = ProviderSetting{Ref: "disabled", Revision: 1}
	a.Models["old"] = ModelSetting{Ref: "old", Name: "Generic", ModelID: "generic", Provider: "disabled", Revision: 1, Enabled: true}
	page := as[struct {
		Items []Resource `json:"items"`
	}](t, []byte(obj(t, s.resourcePage(st, nil))))
	found := false
	for _, row := range page.Items {
		if row.Ref == "old" {
			found = true
			if row.Status != "disabled" || row.CodexSupported == nil || !*row.CodexSupported {
				t.Fatalf("legacy status conflated engine availability: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("legacy model missing")
	}
	plan, err := makeCheckPlan(st, "model", "old", "codex")
	if err != nil || plan.Runtime.Model.Provider != "local" || plan.Runtime.Model.BaseURL != "https://local.invalid/v1" {
		t.Fatalf("wrong effective provider: %v", err)
	}
	if _, err := makeCheckPlan(st, "model", "old", "dsh"); err == nil {
		t.Fatal("DSH silently took the Codex provider")
	}
	v := checkVersion(st, "model", "old", "codex")
	p := a.Providers["local"]
	p.Revision++
	a.Providers[p.Ref] = p
	if v == checkVersion(st, "model", "old", "codex") {
		t.Fatal("Codex check did not bind the global provider revision")
	}
	delete(st.Runs, "dsh")
	if _, err := d.updateCodex(st, []byte(`{"expected_revision":1,"auth_mode":"chatgpt"}`)); err != nil {
		t.Fatal(err)
	}
	a.Checks["personal"] = SettingCheck{ID: "personal", Kind: "model", Ref: "old", Engine: "codex", Status: "passed", PrincipalID: alice.ID}
	ctx := context.Background()
	if err := s.Store.Update(ctx, func(current *State) error { *current = *st; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.invalidateChatGPTChecks(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.View(ctx, func(current *State) error {
		if current.Settings.Checks["personal"].Status != "stale" {
			t.Fatal("login change left global model check active")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type switchBeforeProbeStore struct {
	Store
	change func(*State) error
}

func (s switchBeforeProbeStore) View(ctx context.Context, read func(*State) error) error {
	if err := s.Store.Update(ctx, s.change); err != nil {
		return err
	}
	return s.Store.View(ctx, read)
}

func TestSystemCodexCheckBeforeLaunch(t *testing.T) {
	s, _, st, alice, _ := personalModelFixture(t)
	d := s.Deployment
	if _, err := d.updateCodex(st, []byte(`{"expected_revision":0,"auth_mode":"api_key","provider_ref":"local"}`)); err != nil {
		t.Fatal(err)
	}
	check, err := queueCheck(st, "model", "chat", []byte(`{"engine":"codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := s.Store
	if err := store.Update(ctx, func(current *State) error { *current = *st; return nil }); err != nil {
		t.Fatal(err)
	}
	s.Store = switchBeforeProbeStore{store, func(current *State) error {
		current.Principal = alice
		d.Prepare(current)
		_, err := d.updateCodex(current, []byte(`{"expected_revision":1,"auth_mode":"chatgpt"}`))
		return err
	}}
	s.RuntimeCheck = func(context.Context, string, ExecutionPlan, map[string]string) (map[string]any, error) {
		t.Fatal("the previous API key was used after an authentication switch")
		return nil, nil
	}
	key := check.(checkReceipt).ID
	s.runCheck(key, alice)
	if err := store.View(ctx, func(current *State) error {
		if current.Settings.Codex.AuthMode != "chatgpt" || current.Settings.Checks[key].Status != "stale" {
			t.Fatal("obsolete check was not retired")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSystemCodexLegacyModelAuthEcho(t *testing.T) {
	s, _, st, alice, _ := personalModelFixture(t)
	d := s.Deployment
	old := st.Settings.Models["chat"]
	old.AuthMode = "api_key"
	st.Settings.Models[old.Ref] = old
	if _, err := d.updateCodex(st, []byte(`{"expected_revision":0,"auth_mode":"api_key","provider_ref":"local"}`)); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"chat", "personal"} {
		before := st.Settings.Models[ref]
		body := fields{"ref": ref, "name": "Edited", "model_id": before.ModelID, "provider_ref": before.Provider, "expected_revision": before.Revision, "auth_mode": before.AuthMode}
		if _, err := d.writeSetting(st, "models", "PUT", ref, []byte(obj(t, body))); err != nil {
			t.Fatalf("rejected legacy %s echo: %v", before.AuthMode, err)
		}
		after := st.Settings.Models[ref]
		if after.AuthMode != before.AuthMode || after.OwnerID != before.OwnerID || after.Name != "Edited" || after.Engine != "" {
			t.Fatal("legacy authorization changed")
		}
		body["expected_revision"] = after.Revision
		body["auth_mode"] = map[string]string{"chat": "chatgpt", "personal": "api_key"}[ref]
		if _, err := d.writeSetting(st, "models", "PUT", ref, []byte(obj(t, body))); err == nil {
			t.Fatal("legacy authentication switch accepted")
		}
	}
	if st.Settings.Models["personal"].OwnerID != alice.ID {
		t.Fatal("legacy owner changed")
	}
}

func TestSystemCodexOriginalCheckScope(t *testing.T) {
	for _, mode := range []string{"api_key", "chatgpt"} {
		t.Run(mode, func(t *testing.T) {
			s, _, st, alice, bob := personalModelFixture(t)
			d := s.Deployment
			if _, err := d.updateCodex(st, []byte(`{"expected_revision":0,"auth_mode":"chatgpt"}`)); err != nil {
				t.Fatal(err)
			}
			receipt, err := queueCheck(st, "model", "chat", []byte(`{"engine":"codex"}`))
			if err != nil {
				t.Fatal(err)
			}
			key := receipt.(checkReceipt).ID
			c := st.Settings.Checks[key]
			if c.AuthMode != "chatgpt" || !c.visible(st) {
				t.Fatal("personal check lost its owner")
			}
			c.Status = "passed"
			st.Settings.Checks[key] = c
			// Simulate a stored record from before the mode marker was added.
			c.ID, c.AuthMode = "legacy-check", ""
			st.Settings.Checks[c.ID] = c
			if mode == "api_key" {
				_, err = d.updateCodex(st, []byte(`{"expected_revision":1,"auth_mode":"api_key","provider_ref":"local"}`))
				st.Principal = bob
			} else {
				u := st.Access.Accounts[alice.ID]
				u.Generation = id()
				st.Access.Accounts[alice.ID] = u
				st.Principal = bob
				_, err = d.updateCodex(st, []byte(`{"expected_revision":1,"auth_mode":"chatgpt"}`))
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, checkID := range []string{key, "legacy-check"} {
				if _, err := s.settingsAPI(st, "GET", []string{"settings", "checks", checkID}, nil, nil); err == nil {
					t.Fatal("disclosed previous owner's check")
				}
			}
			rows, err := s.settingsAPI(st, "GET", []string{"settings", "models"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if latestCheck(st, "model", "chat", "codex") != nil || strings.Contains(obj(t, rows), alice.ID) || strings.Contains(obj(t, rows), "codex_last_check") {
				t.Fatal("disclosed previous owner's check in catalog")
			}
		})
	}
}

func TestTeamDraftCanLeavePersonalHarness(t *testing.T) {
	_, st, _, other, team := codexAutomationFixture(t)
	aid := team.Members[1].AgentID
	draft := st.Drafts[aid]
	st.Principal = other
	save := func(spec Spec) error {
		raw := obj(t, map[string]any{"expected_revision": draft.Revision, "spec": spec})
		_, err := agentAPI(st, "PUT", []string{"agents", aid, "draft"}, nil, []byte(raw))
		return err
	}
	if err := save(draft.Spec); err == nil {
		t.Fatal("non-owner could target a subscription")
	}
	spec := draft.Spec
	spec.Execution.Engine = "dsh"
	if err := save(spec); err != nil {
		t.Fatal(err)
	}
}
