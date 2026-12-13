package frigate

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// A separate projection keeps the management catalog and credential metadata
// out of otherwise public settings. Never embed a full SettingCheck here.
func settingsSummary(st *State) any {
	a := st.Settings
	check := func(kind, key, engine string) any {
		if v := latestCheck(st, kind, key, engine); v != nil {
			return map[string]any{"status": v.Status, "capabilities": v.Capabilities}
		}
		return nil
	}
	type row = map[string]any
	providers, models, envs := []row{}, []row{}, []row{}
	for _, v := range a.Providers {
		providers = append(providers, row{"name": v.Name, "ref": v.Ref, "enabled": v.Enabled})
	}
	for _, v := range a.Models {
		if !modelVisible(st, v) {
			continue
		}
		model := row{"name": v.Name, "ref": v.Ref, "enabled": v.Enabled, "model_id": v.ModelID,
			"last_check": check("model", v.Ref, "dsh"), "codex_last_check": check("model", v.Ref, "codex")}
		if v.Engine != "" {
			model["engine"] = v.Engine
		}
		if v.AuthMode != "" {
			model["auth_mode"] = v.AuthMode
		}
		if v.Provider != "" {
			model["provider_ref"] = v.Provider
		}
		models = append(models, model)
	}
	for _, v := range a.Environments {
		envs = append(envs, row{"name": v.Name, "ref": v.Ref, "enabled": v.Enabled, "kind": v.Kind, "access": v.Access, "scope": v.Scope, "capacity": v.Capacity,
			"last_check": check("environment", v.Ref, "dsh"), "codex_last_check": check("environment", v.Ref, "codex")})
	}
	for _, rows := range [][]row{models, providers, envs} {
		slices.SortFunc(rows, func(a, b row) int { return strings.Compare(a["ref"].(string), b["ref"].(string)) })
	}
	r := a.Runtime
	return row{"providers": providers, "models": models, "environments": envs, "runtime": row{
		"protocol": r.Protocol, "codex": a.Codex.view(st), "concurrency": r.Concurrency, "timeout_seconds": r.Timeout, "default_model_ref": r.DefaultModel,
		"default_environment_ref": r.DefaultEnvironment, "last_check": check("runtime", "", "dsh"), "codex_last_check": check("runtime", "", "codex"),
	}}
}

var (
	hiddenKey  = regexp.MustCompile(`(?i)(password|passwd|secret|credential|apikey|authorization|privatekey|token|sessionid|endpoint|baseurl|connectionstring|cookie|^env$|^args$|^command$|^shell$|^directory$|^path$|^cwd$|^root$|^workspace(root|path|ref)$|^defaultdirectory$|^workingdirectory$|^homedir$|^session$|^launcherref$|^executioninstance$|^instance$|^sessionref$|^remotecwd$|^runtimemessageid$|^mappingfingerprint$|^environmentfingerprint$|^authorizationversion$|^principalid$|^permissionscope$|^interactions$|^host(name)?$)`)
	hiddenText = regexp.MustCompile(`(?i)(/hooks/[a-z0-9_-]+|(?:password|passwd|secret|api[_-]?key|token|authorization)["']?\s*[:=]\s*["']?[^\s"',}&]+|[a-z][a-z0-9+.-]*://[^/\s]+@|(?:^|[\s"'(=])(?:[a-z]:\\|/)[^\s"'<>]+)`)
	fieldKey   = strings.NewReplacer("_", "", "-", "", ".", "")
)

func (s *Server) scrubText(t string) string {
	if t == "" {
		return t
	}
	if d := s.Deployment; d != nil {
		for _, val := range []string{s.Password, d.adminPassword, d.gatewayToken, d.vaultDir, s.access.setupCode} {
			if len(val) >= 6 {
				t = strings.ReplaceAll(t, val, "[已隐藏]")
			}
		}
		for _, root := range d.Roots {
			if root != "" {
				t = strings.ReplaceAll(t, root, "[目录]")
			}
		}
	}
	t = secretText.ReplaceAllString(t, "[已隐藏]")
	return hiddenText.ReplaceAllString(t, "[已隐藏]")
}

// Use the same sanitization at every read boundary, including paged events,
// nested historical inputs, schedule snapshots and encoded webhook bodies.
func (s *Server) scrubValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x["encoding"] == "base64" {
			x["body"] = "[内容已隐藏]"
		}
		if x["author_type"] == "human" {
			delete(x, "author_id")
		}
		for k, val := range x {
			if hiddenKey.MatchString(fieldKey.Replace(k)) && !among(k, "input_tokens", "output_tokens", "total_tokens", "max_tokens", "cached_tokens") {
				delete(x, k)
				continue
			}
			switch k {
			case "decided_by", "resolved_by", "cancelled_by":
				if key, ok := val.(string); ok {
					if u := s.access.current.Accounts[key]; u.Name != "" {
						val = u.Name
					} else if strings.HasPrefix(key, "open:") {
						val = "共享管理员"
					} else if strings.HasPrefix(key, "gateway:") {
						val = "历史操作者"
					}
				}
			case "arguments", "parameters":
				if _, ok := val.(map[string]any); !ok {
					val = "[内容已隐藏]"
				}
			}
			x[k] = s.scrubValue(val)
		}
	case []any:
		for i, item := range x {
			x[i] = s.scrubValue(item)
		}
	case string:
		return s.scrubText(x)
	}
	return v
}
func (s *Server) businessReply(w http.ResponseWriter, p Principal, status int, value any) {
	if p.Scope != "viewer" {
		reply(w, status, value)
		return
	}
	data, err := json.Marshal(value)
	var out any
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		err = dec.Decode(&out)
	}
	if err != nil {
		errorReply(w, err)
		return
	}
	reply(w, status, s.scrubValue(out))
}
