// Package dsh implements Frigate's versioned transport. It knows nothing about
// Work, user permissions, or the SDK's inner JSON-RPC connection.
package dsh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const Limit = 1 << 20

var ErrBeforeSubmit = errors.New("运行请求未提交")
var ErrCapability = fmt.Errorf("%w: 启动器缺少所需能力", ErrBeforeSubmit)
var ErrLost = errors.New("执行通道中断，结果待确认")

type Process struct {
	Command   string
	Args      []string
	Grace     time.Duration
	Handshake time.Duration
}
type Request struct {
	RunID              string
	Instance           string
	Plan               any
	Env                map[string]string
	Check              string
	RequiredCapability string
}
type Frame struct {
	V            int             `json:"v"`
	Type         string          `json:"type"`
	RunID        string          `json:"run_id"`
	Instance     string          `json:"execution_instance"`
	Seq          int             `json:"seq"`
	Request      string          `json:"request_id"`
	Session      string          `json:"session_id"`
	Model        string          `json:"model"`
	Environment  string          `json:"environment_ref"`
	Directory    string          `json:"directory"`
	Message      string          `json:"message_id"`
	Resumed      bool            `json:"resumed"`
	Text         string          `json:"text"`
	Error        string          `json:"error"`
	Code         string          `json:"code"`
	State        string          `json:"state"`
	Action       json.RawMessage `json:"action"`
	Interaction  json.RawMessage `json:"interaction"`
	Tool         json.RawMessage `json:"tool"`
	Usage        json.RawMessage `json:"usage"`
	OK           bool            `json:"ok"`
	Result       map[string]any  `json:"result"`
	Capabilities []string        `json:"capabilities"`
}
type Send func(map[string]any) error
type Receive func(Frame, Send) error

// Environment does not inherit the service environment. Model credentials are
// supplied separately for one provider and never encoded into the request.
func Environment(extra map[string]string) []string {
	var out []string
	for _, key := range []string{"PATH", "LANG", "TZ", "TMPDIR", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR", "FRIGATE_DSH_HOME", "FRIGATE_DSH_RESOURCES"} {
		if v := os.Getenv(key); v != "" {
			out = append(out, key+"="+v)
		}
	}
	if home := os.Getenv("FRIGATE_DSH_HOME"); home != "" {
		out = append(out, "HOME="+home, "DSH_HOME="+home)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

// Run has one reader, one bounded writer and a separate cancellation path.
// Completion is based on the first validated terminal frame, never on exit code.
func (p Process) Run(ctx context.Context, q Request, receive Receive) error {
	if ctx.Err() != nil || p.Command == "" {
		return ErrBeforeSubmit
	}
	grace := p.Grace
	if grace <= 0 {
		grace = 4 * time.Second
	}
	handshake := p.Handshake
	if handshake <= 0 {
		handshake = 15 * time.Second
	}
	cmd := exec.Command(p.Command, p.Args...)
	cmd.Env = Environment(q.Env)
	if home := os.Getenv("FRIGATE_DSH_HOME"); filepath.IsAbs(home) && filepath.IsAbs(p.Command) && (len(p.Args) == 0 || filepath.IsAbs(p.Args[0])) {
		if err := os.MkdirAll(home, 0700); err != nil {
			return ErrBeforeSubmit
		}
		cmd.Dir = home
	}
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ErrBeforeSubmit
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return ErrBeforeSubmit
	}
	if cmd.Start() != nil {
		stdin.Close()
		out.Close()
		return ErrBeforeSubmit
	}
	done := make(chan struct{})
	var group sync.WaitGroup
	defer func() {
		close(done)
		stdin.Close()
		out.Close()
		// A terminal emitter is expected to exit on EOF. Bound a faulty child's
		// lifetime even if the parent context is still alive.
		timer := time.AfterFunc(2*time.Second, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		_ = cmd.Wait()
		timer.Stop()
		group.Wait()
	}()
	writes := make(chan []byte, 32)
	lost := make(chan struct{}, 1)
	group.Add(1)
	go func() {
		defer group.Done()
		for {
			select {
			case <-done:
				return
			case b := <-writes:
				if _, err := stdin.Write(b); err != nil {
					lost <- struct{}{}
					return
				}
			}
		}
	}()
	send := func(m map[string]any) error {
		m["v"] = 2
		if q.Check == "" {
			m["run_id"] = q.RunID
			m["execution_instance"] = q.Instance
		}
		b, err := json.Marshal(m)
		if err != nil || len(b) >= Limit {
			return ErrLost
		}
		select {
		case <-done:
			return ErrLost
		case writes <- append(b, '\n'):
			return nil
		default:
			return ErrLost
		}
	}
	frames := make(chan Frame, 8)
	group.Add(1)
	go func() {
		defer group.Done()
		defer close(frames)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 65536), Limit)
		for scanner.Scan() {
			b := scanner.Bytes()
			for key, val := range q.Env {
				if (strings.Contains(key, "KEY") || key == "FRIGATE_CODEX_ACCOUNT") && val != "" {
					quoted, _ := json.Marshal(val)
					b = bytes.ReplaceAll(b, quoted[1:len(quoted)-1], []byte("[redacted]"))
				}
			}
			var f Frame
			if json.Unmarshal(b, &f) != nil || f.V != 2 {
				return
			}
			select {
			case frames <- f:
			case <-done:
				return
			}
		}
	}()
	timer := time.NewTimer(handshake)
	defer timer.Stop()
	select {
	case f := <-frames:
		if f.Type != "ready" {
			return ErrBeforeSubmit
		}
		if q.RequiredCapability != "" && !slices.Contains(f.Capabilities, q.RequiredCapability) {
			return ErrCapability
		}
	case <-timer.C:
		return ErrBeforeSubmit
	case <-ctx.Done():
		return ErrBeforeSubmit
	}
	if ctx.Err() != nil {
		return ErrBeforeSubmit
	}
	m := map[string]any{"type": "execute", "plan": q.Plan}
	if q.Check != "" {
		m["type"] = "check"
		m["kind"] = q.Check
		m["request_id"] = q.Instance
	}
	if send(m) != nil {
		return ErrBeforeSubmit
	}
	var stop <-chan time.Time
	cancelled := ctx.Done()
	seq := 0
	actionFrames := map[int][32]byte{}
	for {
		select {
		case <-lost:
			return ErrLost
		case <-cancelled:
			if q.Check != "" {
				return ErrLost
			}
			reason := "cancelled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				reason = "timeout"
			}
			if send(map[string]any{"type": "cancel", "reason": reason, "request_id": "stop-" + q.Instance}) != nil {
				return ErrLost
			}
			stop = time.After(grace)
			cancelled = nil
		case <-stop:
			return ErrLost
		case f, ok := <-frames:
			if !ok {
				return ErrLost
			}
			if q.Check != "" {
				if f.Type != "check_result" || f.Request != q.Instance {
					return ErrLost
				}
				return receive(f, send)
			}
			if f.RunID != q.RunID || f.Instance != q.Instance || f.Seq <= 0 {
				return ErrLost
			}
			if f.Seq <= seq {
				// The original action may have committed before its answer arrived.
				if f.Type != "action" {
					continue
				}
				if actionFrames[f.Seq] != sha256.Sum256(f.Action) {
					return ErrLost
				}
			} else {
				seq = f.Seq
				if f.Type == "action" {
					actionFrames[f.Seq] = sha256.Sum256(f.Action)
				}
			}
			if err := receive(f, send); err != nil {
				return err
			}
			switch f.Type {
			case "completed", "failed", "cancelled":
				return nil
			case "observation":
				return ErrLost
			}
		}
	}
}
