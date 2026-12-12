package frigate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func envAvailable(key string) bool { return norm(os.Getenv(key)) != "" }

func modelKeyName(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err == nil && strings.EqualFold(u.Hostname(), "api.deepseek.com") {
		return "DEEPSEEK_API_KEY"
	}
	return "FRIGATE_MODEL_API_KEY"
}

func (d *Deployment) allowedSource(c CredentialSetting) bool {
	if d == nil {
		return false
	}
	if c.Purpose == "model" && !slices.Contains(d.Endpoints, c.Endpoint) {
		return false
	}
	switch c.Source {
	case "environment":
		return slices.Contains(d.CredentialEnvs, c.SourceRef) && envAvailable(c.SourceRef) &&
			(c.SourceRef != "DEEPSEEK_API_KEY" || c.Purpose == "model" && c.Endpoint == "https://api.deepseek.com")
	case "dsh":
		return c.Purpose == "model" && c.SourceRef == modelKeyName(c.Endpoint) && slices.Contains(d.DSHCredentials, c.SourceRef)
	case "managed":
		return d.vault != nil && c.SourceRef == ""
	}
	return false
}
func (d *Deployment) usableCredential(c CredentialSetting, endpoint string) bool {
	return c.Purpose == "model" && c.Enabled && c.Configured && c.PendingOperation == "" && c.Endpoint == endpoint && d.allowedSource(c)
}

// CredentialEnv is called after the claim transaction. Only the selected
// provider key may enter the trusted runtime. No DSH key is read by Go.
func (d *Deployment) CredentialEnv(st *State, p ProviderSetting) (map[string]string, error) {
	c := st.Settings.Credentials[p.Credential]
	if !p.Enabled || !d.usableCredential(c, p.Endpoint) {
		return nil, invalid("credential_source_mismatch", "模型凭据来源、授权或目标不匹配")
	}
	env := map[string]string{"FRIGATE_EXPECT_CREDENTIAL_SOURCE": "environment"}
	name := modelKeyName(c.Endpoint)
	switch c.Source {
	case "dsh":
		env["FRIGATE_EXPECT_CREDENTIAL_SOURCE"] = "dsh"
	case "managed":
		plain, err := d.readSecret(c, c.ActiveOperation)
		if err != nil {
			return nil, invalid("credential_unavailable", "受管凭据不可用，请联系管理员")
		}
		env[name] = string(plain)
		clear(plain)
	case "environment":
		env[name] = os.Getenv(c.SourceRef)
	}
	return env, nil
}

func credentialRefs(st *State, ref string) []string {
	var refs []string
	for _, p := range st.Settings.Providers {
		if p.Credential == ref {
			refs = append(refs, p.Ref)
		}
	}
	slices.Sort(refs)
	return refs
}
func (d *Deployment) credentialView(st *State, c CredentialSetting) CredentialSetting {
	c.Writable = c.Enabled && c.Source == "managed" && d.vault != nil
	c.ReferenceCount = len(credentialRefs(st, c.Ref))
	c.Configured = c.Configured && d.allowedSource(c) && c.PendingOperation == ""
	return c
}
func (d *Deployment) addCredential(st *State, raw json.RawMessage) (any, error) {
	var req struct {
		Ref       string `json:"ref"`
		Name      string `json:"name"`
		Purpose   string `json:"purpose"`
		Source    string `json:"source"`
		SourceRef string `json:"source_ref"`
		Endpoint  string `json:"endpoint"`
	}
	if err := strictSetting(raw, &req); err != nil {
		return nil, err
	}
	if err := (settingHeader{Ref: req.Ref, Name: req.Name}).check(st, "credentials", "POST", "", st.Settings.Credentials[req.Ref].Revision); err != nil {
		return nil, err
	}
	c := CredentialSetting{Ref: req.Ref, Name: norm(req.Name), Revision: 1, Enabled: true, Purpose: req.Purpose, Source: req.Source, SourceRef: req.SourceRef, Endpoint: strings.TrimRight(req.Endpoint, "/"), Configured: req.Source != "managed"}
	if !among(c.Purpose, "model", "ssh", "mcp") || c.Purpose != "model" && c.Endpoint != "" || !d.allowedSource(c) {
		return nil, invalid("credential_source_mismatch", "凭据引用、用途或授权目标不受部署支持")
	}
	st.Settings.Credentials[c.Ref] = c
	st.auditSetting("credential.bind", c.Ref, c.Revision)
	return d.credentialView(st, c), nil
}
func (d *Deployment) disableCredential(st *State, ref string, raw json.RawMessage) (any, error) {
	var req struct {
		Revision int `json:"expected_revision"`
	}
	if err := strictSetting(raw, &req); err != nil {
		return nil, err
	}
	c, ok := st.Settings.Credentials[ref]
	if !ok {
		return nil, missing()
	}
	if err := revision(c.Revision, req.Revision); err != nil {
		return nil, err
	}
	if c.PendingOperation != "" {
		return nil, conflict("operation_pending", "请先核对密钥写入结果")
	}
	if c.Deleting {
		return nil, conflict("cleanup_pending", "此凭据正在删除，请重试删除操作")
	}
	c.Enabled = false
	c.Revision++
	st.Settings.Credentials[ref] = c
	st.auditSetting("credential.disable", ref, c.Revision)
	return d.credentialView(st, c), nil
}

func (d *Deployment) secretPath(ref, op string) string {
	key := sha256.Sum256([]byte(ref + "\x00" + op))
	return filepath.Join(d.vaultDir, hex.EncodeToString(key[:])+".enc")
}
func secretAAD(c CredentialSetting, op string) []byte {
	return []byte(strings.Join([]string{"frigate-v1", c.Ref, c.Purpose, c.Endpoint, op}, "\x00"))
}

var errVault = errors.New("credential store unavailable")

// Each generation is immutable and authenticated. The workspace points at it
// only after fsync, so an interrupted rotation never overwrites a prior value.
func (d *Deployment) writeSecret(c CredentialSetting, op string, value []byte) error {
	if d == nil || d.vault == nil {
		return errVault
	}
	nonce := make([]byte, d.vault.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return errVault
	}
	data := d.vault.Seal(nonce, nonce, value, secretAAD(c, op))
	f, err := os.CreateTemp(d.vaultDir, ".pending-")
	if err != nil {
		return errVault
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil || cerr != nil {
		return errVault
	}
	if err = os.Link(f.Name(), d.secretPath(c.Ref, op)); err != nil {
		return errVault
	}
	return nil
}

func (d *Deployment) readSecret(c CredentialSetting, op string) ([]byte, error) {
	if d == nil || d.vault == nil || op == "" {
		return nil, errVault
	}
	path := d.secretPath(c.Ref, op)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128*1024 {
		return nil, errVault
	}
	data, err := os.ReadFile(path)
	n := d.vault.NonceSize()
	if err != nil || len(data) < n+d.vault.Overhead() {
		return nil, errVault
	}
	plain, err := d.vault.Open(nil, data[:n], data[n:], secretAAD(c, op))
	if err != nil {
		return nil, errVault
	}
	return plain, nil
}

func (d *Deployment) adminTransport(r *http.Request) bool {
	if d.secureRequest(r) {
		return true
	}
	// Direct loopback is the browser's local secure context. Proxied access
	// always requires verified TLS, even when the proxy is on this host.
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return d != nil && !d.tlsProxy && requestIP(r).IsLoopback() &&
		(host == "localhost" || net.ParseIP(strings.Trim(host, "[]")).IsLoopback()) &&
		r.Header.Get("Forwarded") == "" && r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("X-Forwarded-Proto") == ""
}

// Deliberately separate from general replay: no hash or serialized request
// containing a key can be written to workspace receipts.
func (s *Server) secretAPI(w http.ResponseWriter, r *http.Request, p Principal, path []string, raw json.RawMessage) {
	defer clear(raw)
	d := s.Deployment
	if !p.CanManage || d == nil || !d.adminTransport(r) {
		errorReply(w, forbidden())
		return
	}
	ref := pathPart(path, 2)
	s.vaultMu.Lock()
	defer s.vaultMu.Unlock()
	var result any
	var err error
	switch {
	case len(path) == 3 && r.Method == "DELETE":
		result, err = s.deleteCredential(r.Context(), p, ref, raw)
	case len(path) == 4 && path[3] == "secret" && r.Method == "PUT":
		var req struct {
			Op       string `json:"operation_id"`
			Revision int    `json:"expected_revision"`
			Value    string `json:"value"`
		}
		if e := strictSetting(raw, &req); e != nil || !settingID.MatchString(req.Op) || len(req.Value) > 65536 || norm(req.Value) == "" || strings.ContainsRune(req.Value, 0) {
			errorReply(w, invalid("invalid_credential", "请提供操作号、版本和有效密钥"))
			return
		}
		value := []byte(req.Value)
		defer clear(value)
		req.Value = ""
		result, err = s.rotateCredential(r.Context(), p, ref, req.Op, req.Revision, value)
	case len(path) == 5 && path[3] == "operations" && r.Method == "GET":
		result, err = s.lookupOperation(r.Context(), p, ref, path[4])
	default:
		err = missing()
	}
	if err != nil {
		errorReply(w, err)
		return
	}
	reply(w, 200, result)
	if r.Method != "GET" {
		s.Notify()
	}
}

func (s *Server) rotateCredential(ctx context.Context, p Principal, ref, opID string, expected int, value []byte) (CredentialOperation, error) {
	var c CredentialSetting
	var op CredentialOperation
	var existing bool
	err := s.Store.Update(ctx, func(st *State) error {
		st.Principal = p
		d := s.Deployment
		d.Prepare(st)
		a := &st.Settings
		var ok bool
		if c, ok = a.Credentials[ref]; !ok {
			return missing()
		}
		if prev, ok := a.Operations[opID]; ok {
			if prev.Ref != ref || prev.PrincipalID != p.ID {
				return conflict("operation_conflict", "操作标识已被占用")
			}
			op, existing = prev, true
			return nil
		}
		if err := revision(c.Revision, expected); err != nil {
			return err
		}
		if !c.Enabled || c.Source != "managed" || !d.allowedSource(c) {
			return forbidden()
		}
		if c.PendingOperation != "" {
			old := a.Operations[c.PendingOperation]
			if old.Status == "pending" {
				return conflict("operation_pending", "请先核对上次写入结果")
			}
			old.Status = "failed"
			old.Message = "已由管理员明确改用新操作"
			a.Operations[old.ID] = old
		}
		c.PendingOperation = opID
		op = CredentialOperation{ID: opID, Ref: ref, Status: "pending", Created: now(), Revision: c.Revision, PrincipalID: p.ID, Message: "等待凭据存储确认"}
		a.Operations[op.ID] = op
		a.Credentials[ref] = c
		st.auditSetting("credential.rotate.requested", ref, c.Revision)
		return nil
	})
	if err != nil || existing {
		return op, err
	}
	writeErr := s.Deployment.writeSecret(c, op.ID, value)
	return s.finishRotation(p, c, op, writeErr == nil)
}

func (s *Server) finishRotation(p Principal, c CredentialSetting, op CredentialOperation, success bool) (CredentialOperation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var outcome CredentialOperation
	err := s.Store.Update(ctx, func(st *State) error {
		st.Principal = p
		a := &st.Settings
		current, ok := a.Credentials[c.Ref]
		if !ok || current.Revision != op.Revision || current.PendingOperation != op.ID {
			return conflict("operation_conflict", "凭据写入已变化")
		}
		outcome = op
		current.PendingOperation = ""
		if success {
			current.ActiveOperation = op.ID
			current.Revision++
			current.Configured = true
			stamp := now()
			current.RotatedAt = &stamp
			outcome.Status, outcome.Message, outcome.Revision = "completed", "已写入新的受管密钥", current.Revision
		} else {
			outcome.Status, outcome.Message = "failed", "写入失败，原值未变"
		}
		a.Operations[op.ID] = outcome
		a.Credentials[c.Ref] = current
		st.auditSetting("credential.rotate."+outcome.Status, c.Ref, current.Revision)
		return nil
	})
	if err != nil {
		op.Status, op.Message = "unknown", "写入结果待核对，请通过操作号查询"
		return op, nil
	}
	if success && c.ActiveOperation != "" && c.ActiveOperation != op.ID {
		_ = os.Remove(s.Deployment.secretPath(c.Ref, c.ActiveOperation))
	}
	return outcome, nil
}

func (s *Server) lookupOperation(ctx context.Context, p Principal, ref, opID string) (CredentialOperation, error) {
	var op CredentialOperation
	var c CredentialSetting
	err := s.Store.View(ctx, func(st *State) error {
		c = st.Settings.Credentials[ref]
		op = st.Settings.Operations[opID]
		if op.ID == "" || op.Ref != ref {
			return missing()
		}
		return nil
	})
	if err != nil || !(op.Status == "pending" || op.Status == "unknown") || c.PendingOperation != op.ID {
		return op, err
	}
	// No active writer can hold this generation while the vault lock is held.
	plain, err := s.Deployment.readSecret(c, op.ID)
	if err != nil {
		op.Status, op.Message = "unknown", "无法核实该操作对应的密钥版本，请检查存储后明确重新轮换"
		err = s.Store.Update(ctx, func(st *State) error {
			if st.Settings.Credentials[ref].PendingOperation == op.ID {
				st.Settings.Operations[op.ID] = op
			}
			return nil
		})
		return op, err
	}
	clear(plain)
	outcome, err := s.finishRotation(p, c, op, true)
	if err == nil {
		s.Notify()
	}
	return outcome, err
}

func (s *Server) deleteCredential(ctx context.Context, p Principal, ref string, raw json.RawMessage) (any, error) {
	var req struct {
		Revision int `json:"expected_revision"`
	}
	if err := strictSetting(raw, &req); err != nil {
		return nil, err
	}
	var c CredentialSetting
	err := s.Store.Update(ctx, func(st *State) error {
		st.Principal = p
		var ok bool
		if c, ok = st.Settings.Credentials[ref]; !ok {
			return missing()
		}
		if err := revision(c.Revision, req.Revision); err != nil {
			return err
		}
		if refs := credentialRefs(st, ref); len(refs) > 0 {
			return &problem{Code: "credential_in_use", Message: "请先解除服务引用", Status: 409, Details: refs}
		}
		if c.PendingOperation != "" {
			return conflict("operation_pending", "请先核对密钥写入结果")
		}
		if c.Source == "managed" && s.Deployment.vault == nil {
			return forbidden()
		}
		if c.Source != "managed" || c.ActiveOperation == "" {
			delete(st.Settings.Credentials, ref)
			st.auditSetting("credential.delete", ref, c.Revision)
			return nil
		}
		// Make the generation unusable before unlinking it. A crash in either
		// store leaves a disabled record that can continue cleanup.
		if !c.Deleting {
			c.Enabled, c.Configured, c.Deleting = false, false, true
			c.Revision++
			st.Settings.Credentials[ref] = c
			st.auditSetting("credential.delete.requested", ref, c.Revision)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if c.Source == "managed" && c.ActiveOperation != "" {
		if err = os.Remove(s.Deployment.secretPath(c.Ref, c.ActiveOperation)); err != nil && !os.IsNotExist(err) {
			return nil, conflict("cleanup_failed", "凭据已停用，受管存储清理失败，请核实存储后刷新并重试删除")
		}
		err = s.Store.Update(ctx, func(st *State) error {
			st.Principal = p
			current := st.Settings.Credentials[ref]
			if !current.Deleting || c.Revision != current.Revision {
				return conflict("operation_conflict", "凭据状态已变化")
			}
			delete(st.Settings.Credentials, ref)
			st.auditSetting("credential.delete", ref, c.Revision)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return map[string]bool{"deleted": true}, nil
}
