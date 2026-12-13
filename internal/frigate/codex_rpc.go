package frigate

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Only account-management methods cross this boundary. Codex owns the browser
// callback, credential storage and refresh. Never forward stderr or raw RPC
// responses, which can contain account identifiers or OAuth parameters.
var errCodexAccount = &problem{Status: 502, Code: "codex_account_unavailable", Message: "无法访问 Codex 账号，请检查 CLI、私有目录与网络"}

func (d *Deployment) accountHome(key string, create bool) (string, error) {
	base := os.Getenv("FRIGATE_DSH_HOME")
	_, decodeErr := hex.DecodeString(key)
	if !filepath.IsAbs(base) || filepath.Clean(base) == "/" || len(key) != 64 || decodeErr != nil {
		return "", errCodexAccount
	}
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", errCodexAccount
		}
	}
	for _, part := range []string{"", "frigate-codex-accounts", key} {
		base = filepath.Join(base, part)
		if create && part != "" {
			if err := os.Mkdir(base, 0700); err != nil && !os.IsExist(err) {
				return "", errCodexAccount
			}
		}
		info, err := os.Lstat(base)
		if !create && os.IsNotExist(err) {
			return "", nil
		}
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", errCodexAccount
		}
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			return "", errCodexAccount
		}
		base = real
		if part != "" {
			for _, root := range d.Roots {
				if containsPath(root, base) || containsPath(base, root) {
					return "", errCodexAccount
				}
			}
		}
	}
	return base, nil
}

type accountRPC struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Scanner
	stop   context.CancelFunc
	seq    int
}

type rpcReply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	Method string          `json:"method"`
	Params struct {
		LoginID string `json:"loginId"`
		Success bool   `json:"success"`
	} `json:"params"`
}

func (d *Deployment) startAccountRPC(parent context.Context, home string) (*accountRPC, error) {
	bin, err := d.codexPath(d.codexBin)
	if err != nil || bin != d.codexBin {
		return nil, errCodexAccount
	}
	ctx, stop := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, bin, "app-server", "--stdio",
		"-c", `cli_auth_credentials_store="file"`, "-c", `forced_login_method="chatgpt"`,
		"-c", "analytics.enabled=false", "-c", "check_for_update_on_startup=false",
		"-c", "memories.use_memories=false", "-c", "memories.generate_memories=false")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH")}
	for _, k := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		if ca := os.Getenv(k); ca != "" {
			cmd.Env = append(cmd.Env, "CODEX_CA_CERTIFICATE="+ca)
			break
		}
	}
	in, e1 := cmd.StdinPipe()
	out, e2 := cmd.StdoutPipe()
	if e1 != nil || e2 != nil || cmd.Start() != nil {
		stop()
		if in != nil {
			in.Close()
		}
		if out != nil {
			out.Close()
		}
		return nil, errCodexAccount
	}
	c := &accountRPC{cmd: cmd, stdin: in, reader: bufio.NewScanner(out), stop: stop}
	c.reader.Buffer(make([]byte, 4096), 1<<20)
	var info struct{ CodexHome string }
	err = c.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "frigate", "version": "2.0.0"}}, &info)
	if err != nil || info.CodexHome != home || json.NewEncoder(in).Encode(map[string]string{"method": "initialized"}) != nil {
		c.close()
		return nil, errCodexAccount
	}
	return c, nil
}

func (c *accountRPC) close() {
	c.stdin.Close()
	timer := time.AfterFunc(time.Second, c.stop)
	_ = c.cmd.Wait()
	timer.Stop()
	c.stop()
}

func (c *accountRPC) next() (rpcReply, error) {
	var msg rpcReply
	if !c.reader.Scan() || json.Unmarshal(c.reader.Bytes(), &msg) != nil {
		return msg, errCodexAccount
	}
	return msg, nil
}

func (c *accountRPC) call(method string, params, dst any) error {
	c.seq++
	q := map[string]any{"id": c.seq, "method": method}
	if params != nil {
		q["params"] = params
	}
	if json.NewEncoder(c.stdin).Encode(q) != nil {
		return errCodexAccount
	}
	for {
		m, err := c.next()
		if err != nil {
			return err
		}
		if m.Method != "" {
			continue
		}
		if m.ID != c.seq || len(m.Error) > 0 || len(m.Result) == 0 || string(m.Result) == "null" || json.Unmarshal(m.Result, dst) != nil {
			return errCodexAccount
		}
		return nil
	}
}

func (c *accountRPC) finishLogin(id string, cancel <-chan struct{}) bool {
	// The scanner is owned by this goroutine. Cancellation can write a
	// second request while the native server is waiting for a browser.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
		case <-cancel:
			_ = json.NewEncoder(c.stdin).Encode(map[string]any{"id": -1, "method": "account/login/cancel", "params": map[string]string{"loginId": id}})
		}
	}()
	for {
		msg, err := c.next()
		if err != nil || msg.ID == -1 {
			return false
		}
		if msg.Method == "account/login/completed" && msg.Params.LoginID == id {
			return msg.Params.Success
		}
	}
}

type nativeAccount struct {
	Type     string `json:"type"`
	Email    string `json:"email"`
	PlanType string `json:"planType"`
}

func (c *accountRPC) read() (*nativeAccount, error) {
	var r struct{ Account *nativeAccount }
	if err := c.call("account/read", map[string]bool{"refreshToken": false}, &r); err != nil {
		return nil, err
	}
	if r.Account != nil && r.Account.Type != "chatgpt" {
		return nil, errCodexAccount
	}
	return r.Account, nil
}
