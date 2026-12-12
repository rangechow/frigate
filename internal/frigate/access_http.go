package frigate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

func requiresLogin() error {
	return &problem{Code: "login_required", Message: "请先登录", Status: 401}
}
func denied(p Principal) error {
	if p.Source == "guest" {
		return requiresLogin()
	}
	return forbidden()
}
func (s *Server) accessAPI(w http.ResponseWriter, r *http.Request, p Principal, path []string, raw json.RawMessage) {
	defer clear(raw)
	c := &s.access
	name := strings.Join(path, "/")
	if p.Mode == "legacy" && path[0] == "auth" {
		s.authAPI(w, r, p, path, raw)
		return
	}
	if p.Mode == "managed" && path[0] != "auth" && !p.Admin {
		errorReply(w, denied(p))
		return
	}
	if path[0] == "people" && p.Mode != "managed" {
		errorReply(w, forbidden())
		return
	}
	if r.Method == "GET" && path[0] == "people" {
		if err := s.peopleRead(w, r, p, path); err != nil {
			errorReply(w, err)
		}
		return
	}
	if name == "access/preview" && r.Method == "GET" {
		target := r.URL.Query().Get("person_id")
		if !p.Initialized || target != "" && p.Mode != "managed" {
			errorReply(w, forbidden())
			return
		}
		err := s.Store.View(r.Context(), func(st *State) error {
			if target != "" && st.Access.Accounts[target].ID == "" {
				return missing()
			}
			v := s.accessPreview(st, target)
			reply(w, 200, v)
			return nil
		})
		if err != nil {
			errorReply(w, err)
		}
		return
	}
	if r.Method != "POST" || c.current.Generation == "" {
		errorReply(w, missing())
		return
	}
	if !s.Deployment.adminTransport(r) {
		errorReply(w, &problem{Status: 403, Code: "secure_required", Message: "请使用 HTTPS 或直连本机回环地址"})
		return
	}
	var q personRequest
	if err := strictSetting(raw, &q); err != nil {
		errorReply(w, err)
		return
	}
	stamp := now()
	for k, v := range c.failures {
		if !v.until.After(stamp) {
			delete(c.failures, k)
		}
	}
	ip := requestIP(r).String()
	if c.failures[ip].count >= 8 || len(c.failures) >= 1024 {
		errorReply(w, &problem{Code: "too_many_attempts", Message: "尝试过多，请稍后再试", Status: 429})
		return
	}
	if name == "access/preview" {
		if p.Initialized {
			errorReply(w, forbidden())
			return
		}
		if err := s.verifySetup(p, q.Proof); err != nil {
			s.peopleError(w, r, p, err)
			return
		}
		var v impactPreview
		if err := s.Store.View(r.Context(), func(st *State) error { v = s.accessPreview(st, ""); return nil }); err != nil {
			errorReply(w, err)
			return
		}
		reply(w, 200, v)
		return
	}
	for k, v := range c.sessions {
		if !v.Expires.After(stamp) || v.Version != c.current.Accounts[v.AccountID].SessionVersion {
			delete(c.sessions, k)
		}
	}
	if path[0] == "auth" {
		if p.Mode != "managed" || p.Source == "gateway" {
			errorReply(w, forbidden())
			return
		}
		if name == "auth/logout" {
			if !p.LoggedIn {
				errorReply(w, requiresLogin())
				return
			}
			s.issueSession(w, r, account{})
			s.identityChanged()
			reply(w, 200, map[string]bool{"ok": true})
			return
		}
		if name == "auth/login" && len(c.sessions) >= 4096 {
			errorReply(w, conflict("session_limit", "登录会话过多，请稍后重试"))
			return
		}
	}
	key := r.Header.Get("Idempotency-Key")
	if path[0] != "auth" && (norm(key) == "" || len(key) > 200) {
		errorReply(w, invalid("idempotency_key_required", "请提供本次确认的幂等键"))
		return
	}
	request := w.Header().Get("X-Request-ID")
	var next AccessState
	var login account
	var mustChange, modeChange bool
	var output = map[string]any{"ok": true, "protocol": s.Deployment.Protocol}
	err := s.Store.Update(r.Context(), func(st *State) error {
		a := &st.Access
		if a.Generation != c.current.Generation || a.Revision != c.current.Revision {
			return conflict("access_changed", "权限已发生变化，请刷新")
		}
		var user account
		var err error
		// Never include a password, proof or its digest in workspace receipts.
		clean := q
		clean.Proof = ""
		clean.Password = ""
		clean.NewPassword = ""
		receipt := digest([]string{p.ID, p.AuthVersion, name, key})
		if path[0] != "auth" {
			if existing, ok := a.Receipts[receipt]; ok {
				if existing.Hash != digest(clean) {
					return conflict("idempotency_conflict", "同一请求编号不能用于不同操作")
				}
				output["person"] = a.Accounts[existing.PersonID].Person
				output["replayed"] = true
				next = *a
				return nil
			}
		}
		switch {
		case name == "auth/login":
			login, mustChange, err = verifyLocal(a, q, s.Password, false)
			if err != nil || mustChange {
				return err
			}
			actor := Principal{ID: login.ID, Name: login.Name}
			a.record(actor, login.Person, "登录", "", "", "成功", request)
		case name == "auth/profile":
			if p.Source != "local" {
				return denied(p)
			}
			user = a.Accounts[p.ID]
			before := user.Name
			if q.Name != "" {
				if !validName(q.Name) {
					return invalid("invalid_name", "姓名无效")
				}
				user.Name = norm(q.Name)
			}
			if q.NewPassword != "" {
				if !passwordMatches(user, q.Password) {
					return invalidLogin()
				}
				user.Hash, err = hashPassword(q.NewPassword, s.Password)
				if err != nil {
					return err
				}
				user.SessionVersion = id()
				login = user
			}
			user.Revision++
			a.Accounts[user.ID] = user
			a.Revision++
			a.record(p, user.Person, "更新个人资料", before, user.Name, "成功", request)
		case name == "access/mode":
			if q.Impact != s.accessPreview(st, "").Impact {
				return conflict("impact_changed", "影响范围已变化，请重新预览")
			}
			login, mustChange, err = s.switchMode(st, p, q, request)
			if err != nil || mustChange {
				return err
			}
			// A mode switch retires the old grant. Never replay a login cookie
			// from this receipt: clients recheck /me if the response was lost.
			a.Receipts[receipt] = accessReceipt{Hash: digest(clean)}
			modeChange = true
			output["mode"] = a.Mode
		case path[0] == "people" && (len(path) == 1 || len(path) == 3):
			target, action := "", "create"
			if len(path) == 3 {
				target, action = path[1], path[2]
				if action == "create" {
					return missing()
				}
			}
			person, secret, err := s.changePerson(st, p, target, action, q, request)
			if err != nil {
				return err
			}
			output["person"] = person
			if secret != "" {
				output["temporary_password"] = secret
			}
			a.Receipts[receipt] = accessReceipt{Hash: digest(clean), PersonID: person.ID}
		default:
			return missing()
		}
		next = *a
		return nil
	})
	if err != nil {
		var why *problem
		if !errors.As(err, &why) {
			// A transport error at commit may mean the change is already durable.
			// Drop sessions before admitting more traffic, even if re-reading fails.
			s.refreshAfterCommitError()
		} else if p.Admin && p.Mode == "managed" && path[0] != "auth" {
			// The failed transaction was rolled back. Record only the reason code.
			if e := s.Store.Update(r.Context(), func(st *State) error {
				target := st.Access.Accounts[pathPart(path, 1)]
				st.Access.record(p, target.Person, "管理操作被拒绝", "", "", why.Code, request)
				next = st.Access
				return nil
			}); e == nil {
				c.current = next
			}
		}
		s.peopleError(w, r, p, err)
		return
	}
	if mustChange {
		reply(w, 200, map[string]bool{"must_change": true})
		return
	}
	c.current = next
	if modeChange {
		s.clearSetupCode()
		clear(c.sessions)
		s.auth.mu.Lock()
		clear(s.auth.sessions)
		s.auth.mu.Unlock()
	}
	if login.Source == "local" || modeChange {
		s.issueSession(w, r, login)
	}
	if login.ID != "" || modeChange {
		delete(c.failures, ip)
	}
	if name == "auth/login" {
		s.Notify()
	} else {
		s.identityChanged()
	}
	reply(w, 200, output)
}

func (s *Server) refreshAfterCommitError() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := &s.access
	clear(c.sessions)
	s.auth.mu.Lock()
	clear(s.auth.sessions)
	s.auth.mu.Unlock()
	c.current = AccessState{Mode: "unavailable"}
	var saved AccessState
	if err := s.Store.View(ctx, func(st *State) error { saved = st.Access; return nil }); err == nil && saved.validMode() {
		c.current = saved
		if len(saved.Accounts) > 0 {
			s.clearSetupCode()
		}
	}
	s.identityChanged()
}
func (s *Server) identityChanged() {
	if s.access.changed != nil {
		close(s.access.changed)
	}
	s.access.changed = make(chan struct{})
	s.Notify()
}
