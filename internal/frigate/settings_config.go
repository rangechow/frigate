package frigate

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var settingID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var envID = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,95}$`)
var profileID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

func envList(key string, defaults ...string) []string {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return append([]string{}, defaults...)
	}
	result := []string{}
	for _, v := range strings.Split(raw, ",") {
		value := strings.TrimSpace(v)
		if value != "" && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result
}

func deploymentLimits(key string, fallback, upper int) (int, error) {
	if os.Getenv(key) == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(os.Getenv(key))
	if err != nil || n < 1 || n > upper {
		return 0, fmt.Errorf("%s must be between 1 and %d", key, upper)
	}
	return n, nil
}

// Reject path prefixes, escapes and symlink aliases that point outside the
// operator's workspace list. The launcher also checks the target at use time.
func containsPath(root, path string) bool {
	diff, err := filepath.Rel(root, path)
	return err == nil && diff != ".." && !strings.HasPrefix(diff, ".."+string(os.PathSeparator))
}
func canonicalDir(dir string) (string, error) {
	bad := invalid("invalid_directory", "应选择允许范围内存在的绝对目录")
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n") {
		return "", bad
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", bad
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", bad
	}
	return resolved, nil
}
func (d *Deployment) allowedDir(dir string) (string, error) {
	real, err := canonicalDir(dir)
	if err != nil {
		return "", err
	}
	for _, root := range d.Roots {
		if containsPath(root, real) {
			return real, nil
		}
	}
	return "", invalid("directory_not_allowed", "工作区未在部署允许的根目录内")
}

// Check the target and the path used to reach it. A symlink inside a
// writable root can be replaced even if it currently points outside.
// Missing installations are reported by the Runtime check, so repeat this
// check before launch and only pass the resolved target to the launcher.
func (d *Deployment) codexPath(bin string) (string, error) {
	if !filepath.IsAbs(bin) || strings.ContainsAny(bin, "\r\n") {
		return "", fmt.Errorf("FRIGATE_CODEX_BIN requires an absolute executable path")
	}
	target := bin
	for path := bin; ; path = filepath.Dir(path) {
		real, err := filepath.EvalSymlinks(path)
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("cannot resolve FRIGATE_CODEX_BIN: %w", err)
		}
		if path == bin && err == nil {
			target = real
		}
		for _, root := range d.Roots {
			if containsPath(root, path) || err == nil && containsPath(root, real) {
				return "", fmt.Errorf("FRIGATE_CODEX_BIN must be outside all FRIGATE_DSH_ROOTS")
			}
		}
		if path == filepath.Dir(path) {
			return target, nil
		}
	}
}

func validEndpoint(v string) bool {
	u, err := url.Parse(v)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.Opaque == "" && u.RawPath == "" &&
		(!strings.EqualFold(u.Hostname(), "api.deepseek.com") || strings.TrimRight(v, "/") == "https://api.deepseek.com")
}

// ConfigureSettings runs after resource catalog loading and before the
// scheduler starts accepting work. No browser input can change these limits.
func (s *Server) ConfigureSettings() error {
	d := &Deployment{
		Protocol: 1, adminPassword: os.Getenv("FRIGATE_ADMIN_PASSWORD"), gatewayToken: os.Getenv("FRIGATE_GATEWAY_TOKEN"),
		codexAccounts:  &codexAccounts{},
		tlsProxy:       os.Getenv("FRIGATE_TLS_PROXY") == "1",
		Profiles:       envList("FRIGATE_DSH_PROFILES", "frigate"),
		Endpoints:      envList("FRIGATE_MODEL_ENDPOINTS", "https://api.deepseek.com"),
		CredentialEnvs: envList("FRIGATE_CREDENTIAL_ENVS", "DEEPSEEK_API_KEY"),
		DSHCredentials: envList("FRIGATE_DSH_CREDENTIALS"),
		Roots:          envList("FRIGATE_DSH_ROOTS"),
	}
	if os.Getenv("FRIGATE_DSH_V2_LAUNCHER") != "" {
		d.Protocol = 2
	}
	if d.adminPassword != "" && d.adminPassword == s.Password {
		return fmt.Errorf("FRIGATE_ADMIN_PASSWORD must differ from the shared password")
	}
	if d.gatewayToken != "" || os.Getenv("FRIGATE_GATEWAY_USERS") != "" {
		if len(d.gatewayToken) < 32 || json.Unmarshal([]byte(os.Getenv("FRIGATE_GATEWAY_USERS")), &d.gatewayUsers) != nil || len(d.gatewayUsers) == 0 {
			return fmt.Errorf("configure FRIGATE_GATEWAY_TOKEN (32+ bytes) and FRIGATE_GATEWAY_USERS (JSON object) together")
		}
		for user, role := range d.gatewayUsers {
			if !settingID.MatchString(user) || !among(role, "user", "admin", "approver", "resolver", "developer", "viewer") {
				return fmt.Errorf("invalid FRIGATE_GATEWAY_USERS entry")
			}
		}
	}
	var err error
	d.MaxConcurrency, err = deploymentLimits("FRIGATE_CONCURRENCY", 4, 100)
	if err != nil {
		return err
	}
	d.MaxTimeout, err = deploymentLimits("FRIGATE_MAX_TIMEOUT", 86400, 86400)
	if err != nil {
		return err
	}
	if len(d.Profiles) == 0 {
		return fmt.Errorf("FRIGATE_DSH_PROFILES is empty")
	}
	for _, v := range d.Profiles {
		if !profileID.MatchString(v) || among(v, "desktop", "web") {
			return fmt.Errorf("invalid FRIGATE_DSH_PROFILES name")
		}
	}
	for i, v := range d.Endpoints {
		if !validEndpoint(v) {
			return fmt.Errorf("FRIGATE_MODEL_ENDPOINTS must contain HTTPS base URLs without credentials, queries or fragments")
		}
		d.Endpoints[i] = strings.TrimRight(v, "/")
	}
	for _, v := range d.CredentialEnvs {
		if !envID.MatchString(v) || strings.HasPrefix(v, "FRIGATE_") {
			return fmt.Errorf("invalid FRIGATE_CREDENTIAL_ENVS entry")
		}
	}
	for _, v := range d.DSHCredentials {
		if !among(v, "DEEPSEEK_API_KEY", "FRIGATE_MODEL_API_KEY") {
			return fmt.Errorf("invalid FRIGATE_DSH_CREDENTIALS entry")
		}
	}
	for i, v := range d.Roots {
		real, err := canonicalDir(v)
		if err != nil || real == "/" {
			return fmt.Errorf("FRIGATE_DSH_ROOTS requires existing, non-root absolute paths")
		}
		d.Roots[i] = real
	}
	if bin := os.Getenv("FRIGATE_CODEX_BIN"); bin != "" && d.Protocol == 2 {
		// Codex uses the built-in profile for its restricted tool host.
		if !slices.Contains(d.Profiles, "frigate") {
			return fmt.Errorf("FRIGATE_DSH_PROFILES must include frigate when FRIGATE_CODEX_BIN is enabled")
		}
		d.codexBin, err = d.codexPath(bin)
		if err != nil {
			return err
		}
		d.codexFingerprint = digest([]string{bin, d.codexBin, os.Getenv("FRIGATE_CODEX_RELEASE")})
	}
	if err := d.configureVault(); err != nil {
		return err
	}
	// Normalize legacy aliases once. Ambiguous imported records must never
	// silently win over each other or over an administrator's managed record.
	seen := make(map[string]bool)
	for _, r := range s.Resources {
		if r.Kind == "skills" {
			r.Kind = "skill"
		}
		key := r.Kind + "\x00" + r.Ref + "\x00" + r.Version
		if seen[key] || r.Kind == "" || r.Ref == "" || !among(r.Scope, "", "admin", "all") {
			return fmt.Errorf("ambiguous or invalid FRIGATE_RESOURCES entry for %q", r.Ref)
		}
		seen[key] = true
		d.Resources = append(d.Resources, r)
	}
	s.Deployment = d
	if s.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.Store.Update(ctx, func(st *State) error {
		d.Prepare(st)
		// The original HTTP namespace represented one shared operator.
		// Preserve its in-flight retries without exposing them to new identities.
		for key, receipt := range st.Receipts {
			method, path, ok := strings.Cut(key, ":")
			if !ok || !among(method, "POST", "PUT", "PATCH", "DELETE") || !strings.HasPrefix(path, "/api/") {
				continue
			}
			scoped := "shared:user:" + key
			if _, exists := st.Receipts[scoped]; !exists {
				st.Receipts[scoped] = receipt
			}
			delete(st.Receipts, key)
		}
		for _, resource := range d.Resources {
			_, model := st.Settings.Models[resource.Ref]
			_, environment := st.Settings.Environments[resource.Ref]
			if (resource.Kind == "model" && model) || (resource.Kind == "execution" && environment) {
				return fmt.Errorf("FRIGATE_RESOURCES conflicts with managed %s %q", resource.Kind, resource.Ref)
			}
		}
		for ref, c := range st.Settings.Credentials {
			// The deployment can withdraw a previously allowed source.
			// Do not leave a disabled binding selectable after a restart.
			if c.PendingOperation != "" || c.Deleting {
				continue
			}
			available := d.allowedSource(c) && (c.Source != "managed" || c.ActiveOperation != "")
			if c.Configured != available {
				c.Configured = available
				c.Revision++
				st.Settings.Credentials[ref] = c
			}
		}
		// After a process restart a lost pending operation is never retried.
		// An explicit administrator lookup can verify its encrypted generation.
		for k, op := range st.Settings.Operations {
			if op.Status == "pending" {
				op.Status = "unknown"
				op.Message = "服务重启，需核对写入结果"
				st.Settings.Operations[k] = op
			}
		}
		for k, c := range st.Settings.Checks {
			if among(c.Status, "pending", "running") {
				t := now()
				c.Status = "failed"
				c.CheckedAt = &t
				c.Code = "check_interrupted"
				c.Message = "服务重启，检查已中断"
				st.Settings.Checks[k] = c
			}
		}
		return nil
	})
}

func (d *Deployment) configureVault() error {
	raw, dir := os.Getenv("FRIGATE_CREDENTIAL_KEY"), os.Getenv("FRIGATE_CREDENTIAL_DIR")
	if raw == "" && dir == "" {
		return nil
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(key) != 32 || !filepath.IsAbs(dir) {
		return fmt.Errorf("managed secrets require a 32-byte base64 FRIGATE_CREDENTIAL_KEY and absolute FRIGATE_CREDENTIAL_DIR")
	}
	defer clear(key)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create credential directory: %w", err)
	}
	real, err := canonicalDir(dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(real)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("FRIGATE_CREDENTIAL_DIR requires a private directory (0700)")
	}
	for _, root := range d.Roots {
		if containsPath(root, real) || containsPath(real, root) {
			return fmt.Errorf("credential directory must be outside all execution roots")
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	d.vault, err = cipher.NewGCM(block)
	d.vaultDir = real
	return err
}

func (d *Deployment) Prepare(st *State) {
	a := &st.Settings
	if a.Providers == nil {
		a.Providers = map[string]ProviderSetting{}
	}
	if a.Models == nil {
		a.Models = map[string]ModelSetting{}
	}
	if a.Environments == nil {
		a.Environments = map[string]EnvironmentSetting{}
	}
	if a.Credentials == nil {
		a.Credentials = map[string]CredentialSetting{}
	}
	if a.Operations == nil {
		a.Operations = map[string]CredentialOperation{}
	}
	if a.Checks == nil {
		a.Checks = map[string]SettingCheck{}
	}
	if d == nil {
		return
	}
	st.Resources = d.Resources
	if a.Runtime.Revision == 0 {
		profile := "frigate"
		if len(d.Profiles) > 0 {
			profile = d.Profiles[0]
		}
		a.Runtime = RuntimeSettings{Revision: 1, Profile: profile, Concurrency: max(1, d.MaxConcurrency), Timeout: 1800}
	}
	a.Runtime.Protocol = d.Protocol
	if d.MaxConcurrency > 0 {
		a.Runtime.Concurrency = min(a.Runtime.Concurrency, d.MaxConcurrency)
	}
	if d.MaxTimeout > 0 {
		a.Runtime.Timeout = min(a.Runtime.Timeout, d.MaxTimeout)
	}
	prepareRouting(st, d)
}
