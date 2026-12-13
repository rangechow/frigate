package frigate

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type Resource struct {
	Kind           string                  `json:"kind"`
	Ref            string                  `json:"ref"`
	Name           string                  `json:"name"`
	Version        string                  `json:"version,omitempty"`
	Status         string                  `json:"status,omitempty"`
	Default        bool                    `json:"default,omitempty"`
	CodexSupported *bool                   `json:"codex_supported,omitempty"`
	Engine         string                  `json:"engine,omitempty"`
	AuthMode       string                  `json:"auth_mode,omitempty"`
	OptionsSchema  map[string]OptionSchema `json:"options_schema,omitempty"`
	Directory      string                  `json:"default_directory,omitempty"`
	Access         string                  `json:"access,omitempty"`
	Scope          string                  `json:"scope,omitempty"`
}
type Server struct {
	access         accessControl
	Store          Store
	Resources      []Resource
	Password       string
	Static         http.Handler
	Deployment     *Deployment
	RuntimeCheck   func(context.Context, string, ExecutionPlan, map[string]string) (map[string]any, error)
	auth           authSessions
	vaultMu        sync.Mutex
	mu             sync.Mutex
	watchers       map[chan struct{}]struct{}
	hookNow        func() time.Time
	scheduleNow    func() time.Time
	hookQueueLimit int
	hookBatch      webhookBatcher[HookRecord]
	hookIntake     webhookBatcher[*hookRequest]
}

func (s *Server) Notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	s.access.RLock()
	identity, err := s.accessPrincipal(w, r)
	changed := s.access.changed
	s.access.RUnlock()
	if err != nil || identity.Mode == "setup" {
		errorReply(w, forbidden())
		return
	}
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.watchers == nil {
		s.watchers = map[chan struct{}]struct{}{}
	}
	s.watchers[ch] = struct{}{}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.watchers, ch); s.mu.Unlock() }()
	conn.SetReadLimit(2048)
	_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(45 * time.Second)) })
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	ch <- struct{}{}
	for {
		select {
		case <-changed:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = conn.WriteJSON(map[string]string{"type": "auth:changed"})
			return
		case <-gone:
			return
		case <-ch:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if conn.WriteJSON(map[string]string{"type": "workspace:changed", "workspace_id": "default"}) != nil {
				return
			}
		case <-tick.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		}
	}
}
func reply(w http.ResponseWriter, status int, obj any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(obj)
}
func errorReply(w http.ResponseWriter, err error) {
	var p *problem
	if !errors.As(err, &p) {
		log.Printf("request failed: %v", err)
		p = &problem{Code: "internal_error", Message: "服务暂时无法处理请求", Status: 500}
	}
	reply(w, p.Status, map[string]any{"code": p.Code, "message": p.Message, "details": p.Details, "request_id": w.Header().Get("X-Request-ID")})
}
func replay(st *State, key string, raw json.RawMessage, fn func() (int, any, error)) (Receipt, error) {
	hash := sha256.Sum256(raw)
	mark := hex.EncodeToString(hash[:])
	if prev, ok := st.Receipts[key]; key != "" && ok {
		if prev.Hash != mark {
			return Receipt{}, conflict("idempotency_conflict", "同一幂等键不能用于不同请求")
		}
		return prev, nil
	}
	status, res, err := fn()
	if err != nil {
		return Receipt{}, err
	}
	b, err := json.Marshal(res)
	if err != nil {
		return Receipt{}, err
	}
	result := Receipt{Hash: mark, Status: status, Body: b}
	if key != "" {
		st.Receipts[key] = result
	}
	return result, nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Request-ID", id())
	if strings.HasPrefix(r.URL.Path, "/hooks/") {
		s.receiveWebhook(w, r)
		return
	}
	if r.URL.Path == "/healthz" && r.Method == "GET" {
		if err := s.Store.View(r.Context(), func(*State) error { return nil }); err != nil {
			reply(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		reply(w, 200, map[string]string{"status": "ok"})
		return
	}
	if s.Password != "" {
		_, password, ok := r.BasicAuth()
		sum, want := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(s.Password))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Frigate"`)
			http.Error(w, "Authentication required", 401)
			return
		}
	}
	if r.URL.Path == "/ws" {
		s.socket(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		if s.Static != nil {
			s.Static.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	path := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/"), "/"), "/")
	receiptPath := r.URL.Path
	if path[0] == "work-schedules" {
		// Use the same canonical path as route matching for previews and retries.
		receiptPath = "/api/" + strings.Join(path, "/")
	}
	read := r.Method == "GET" || strings.HasSuffix(receiptPath, "/preview-trigger") || strings.HasSuffix(receiptPath, "/trigger-preview")
	var raw json.RawMessage
	if r.Method != "GET" {
		if origin := r.Header.Get("Origin"); origin != "" {
			o, e := url.Parse(origin)
			if e != nil || o.Host != r.Host {
				errorReply(w, forbidden())
				return
			}
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			errorReply(w, forbidden())
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024*1024))
		if err != nil {
			errorReply(w, invalid("request_too_large", "请求超过大小限制"))
			return
		}
		raw = json.RawMessage(b)
		if len(raw) == 0 {
			raw = json.RawMessage("{}")
		}
		if !json.Valid(raw) || len(norm(string(raw))) == 0 || norm(string(raw))[0] != '{' {
			errorReply(w, invalid("invalid_json", "请求正文必须为 JSON 对象"))
			return
		}
	}
	accountRoute := among(path[0], "access", "people", "auth")
	if accountRoute && r.Method != "GET" {
		s.access.Lock()
		defer s.access.Unlock()
	} else {
		s.access.RLock()
		defer s.access.RUnlock()
	}
	principal, authErr := s.accessPrincipal(w, r)
	if authErr != nil {
		errorReply(w, authErr)
		return
	}
	if r.Method != "GET" {
		v := r.Header.Get("X-Frigate-Authorization-Version")
		if (v != "" || r.Header.Get("Origin") != "") && v != principal.AuthVersion {
			errorReply(w, conflict("identity_changed", "登录身份已变化，请刷新"))
			return
		}
	}
	if accountRoute {
		s.accessAPI(w, r, principal, path, raw)
		return
	}
	if path[0] == "me" {
		s.authAPI(w, r, principal, path, raw)
		return
	}
	if principal.Mode == "setup" || !routeAllowed(principal, path, r.Method) {
		errorReply(w, denied(principal))
		return
	}
	// A one-time authorization URL must never enter workspace receipts.
	if path[0] == "settings" && pathPart(path, 1) == "codex" && len(path) > 2 {
		s.codexAccountAPI(w, r, principal, path, raw)
		return
	}
	if path[0] == "work-schedules" {
		// Verify permissions before replaying an idempotent management response.
		if r.Method != "GET" && !s.automationManager(principal) {
			errorReply(w, forbidden())
			return
		}
		if r.Method == "GET" && len(path) == 3 && among(path[2], "occurrences", "changes") {
			s.scheduleHistory(w, r, path, principal)
			return
		}
		if !read && norm(r.Header.Get("Idempotency-Key")) == "" {
			errorReply(w, invalid("idempotency_key_required", "请提供本次确认的幂等键"))
			return
		}
	}
	if path[0] == "teams" && pathPart(path, 2) == "webhook" {
		// Rotation responses contain a one-time credential. Never cache them in Receipts.
		s.webhookAPI(w, r, principal, path, raw)
		return
	}
	if path[0] == "settings" && pathPart(path, 1) == "credentials" && (among(pathPart(path, 3), "secret", "operations") || r.Method == "DELETE") {
		s.secretAPI(w, r, principal, path, raw)
		return
	}
	if r.Method == "GET" && len(path) == 3 && path[0] == "runs" && among(path[2], "events", "messages") {
		var showInteractions bool
		err := s.Store.View(r.Context(), func(st *State) error {
			st.Principal = principal
			if !allowedObject(st, path) {
				return missing()
			}
			if _, ok := st.Runs[path[1]]; !ok {
				return missing()
			}
			showInteractions = canSeeInteractions(principal, st.Runs[path[1]])
			return nil
		})
		if err != nil {
			errorReply(w, err)
			return
		}
		after, _ := strconv.Atoi(r.URL.Query().Get("after_sequence"))
		e, err := s.Store.Events(r.Context(), path[1], max(0, after), queryLimit(r.URL.Query()))
		if err != nil {
			errorReply(w, err)
			return
		}
		next := after
		for i, item := range e {
			next = item.Sequence
			if !showInteractions && among(item.Type, "interaction", "interaction_result") {
				e[i].Data = map[string]bool{"restricted": true}
			}
		}
		s.businessReply(w, principal, 200, map[string]any{"items": e, "next_sequence": next})
		return
	}
	update := s.Store.Update
	if read {
		update = s.Store.View
	}
	var result Receipt
	var checkID string
	err := update(r.Context(), func(st *State) error {
		st.Principal = principal
		s.Deployment.Prepare(st)
		if s.Deployment == nil {
			st.Resources = s.Resources
		}
		if !allowedObject(st, path) {
			return missing()
		}
		if !canAccessInteractions(st, path, read) {
			return forbidden()
		}
		key := r.Header.Get("Idempotency-Key")
		if len(key) > 200 {
			return invalid("invalid_idempotency_key", "幂等键过长")
		}
		if key != "" && !read {
			scope := principal.Scope
			if principal.AuthVersion != "" {
				scope += ":" + principal.AuthVersion
			}
			key = principal.ID + ":" + scope + ":" + r.Method + ":" + receiptPath + ":" + key
		} else {
			key = ""
		}
		var err error
		result, err = replay(st, key, raw, func() (int, any, error) {
			obj, err := s.route(st, r.Method, path, r.URL.Query(), raw)
			obj = projectInteractions(principal, obj)
			status := 200
			if r.Method == "POST" && !read {
				status = 201
			}
			if pending, ok := obj.(checkReceipt); ok {
				status = 202
				checkID = pending.ID
			}
			return status, obj, err
		})
		return err
	})
	if err != nil {
		errorReply(w, err)
		return
	}
	if !read {
		if checkID != "" {
			go s.runCheck(checkID, principal)
		}
		s.Notify()
	}
	s.businessReply(w, principal, result.Status, result.Body)
}
func queryLimit(q url.Values) int {
	n, _ := strconv.Atoi(q.Get("limit"))
	if n < 1 {
		return 100
	}
	return min(n, 200)
}
func page[T any](rows []T, q url.Values, key func(T) string) map[string]any {
	if rows == nil {
		rows = []T{}
	}
	if cursor := q.Get("cursor"); cursor != "" {
		for i, row := range rows {
			if key(row) == cursor {
				rows = rows[i+1:]
				break
			}
		}
	}
	limit := queryLimit(q)
	next := ""
	if len(rows) > limit {
		next = key(rows[limit-1])
		rows = rows[:limit]
	}
	return map[string]any{"items": rows, "next_cursor": next}
}
func things[T any](m map[string]T, keep func(T) bool, when func(T) time.Time, key func(T) string) []T {
	rows := []T{}
	for _, obj := range m {
		if keep(obj) {
			rows = append(rows, obj)
		}
	}
	slices.SortFunc(rows, func(a, b T) int {
		if c := when(b).Compare(when(a)); c != 0 {
			return c
		}
		return strings.Compare(key(a), key(b))
	})
	return rows
}
func pathPart(p []string, i int) string {
	if i >= len(p) {
		return ""
	}
	return p[i]
}
func (s *Server) route(st *State, method string, path []string, q url.Values, raw json.RawMessage) (any, error) {
	if len(path) > 5 {
		return nil, missing()
	}
	switch path[0] {
	case "work-schedules":
		return s.scheduleAPI(st, method, path, q, raw)
	case "settings":
		return s.settingsAPI(st, method, path, q, raw)
	case "agents":
		return agentAPI(st, method, path, q, raw)
	case "teams":
		return teamAPI(st, method, path, q, raw)
	case "works":
		return workAPI(st, method, path, q, raw)
	case "comments":
		if len(path) != 2 || !among(method, "PUT", "DELETE") {
			return nil, missing()
		}
		c, ok := st.Comments[path[1]]
		if !ok {
			return nil, missing()
		}
		if c.AuthorType != "human" || st.Access.Mode != "" && c.AuthorID != st.Principal.ID {
			return nil, forbidden()
		}
		v, err := decode[CommentWrite](raw)
		if err != nil {
			return nil, err
		}
		return reviseComment(st, c, v, method == "DELETE")
	case "runs":
		result, err := runAPI(st, method, path, raw)
		if err == nil && len(path) == 3 && path[2] == "resolve" {
			if run, ok := result.(Run); ok && run.Purpose == "debug" {
				return projectResolution(run), nil
			}
		}
		return result, err
	case "debug-sessions":
		return debugAPI(st, method, path, q, raw)
	case "agent-resources":
		if method != "GET" || len(path) != 1 {
			return nil, missing()
		}
		return s.resourcePage(st, q), nil
	}
	return nil, missing()
}
