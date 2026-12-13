package frigate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxWebhookBytes = 256 << 10

type webhookTemplate struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Acceptance  string `json:"acceptance_criteria"`
	Priority    string `json:"priority"`
}

type webhookConfig struct {
	webhookTemplate
	Enabled         bool     `json:"enabled"`
	RequireSecret   bool     `json:"require_secret"`
	Keywords        []string `json:"keywords"`
	IgnoreCase      bool     `json:"ignore_case"`
	CooldownSeconds int      `json:"cooldown_seconds"`
	BlockUnfinished bool     `json:"block_unfinished"`
	Revision        int      `json:"revision"`
}

// Kept out of Team, which is returned to ordinary readers and sent to agents.
type webhookEndpoint struct {
	UpdatedBy       string
	UpdaterID       string
	CodexGrant      *automationGrant `json:",omitempty"`
	SecretOwner     *automationGrant `json:",omitempty"`
	Config          webhookConfig
	Key, SecretHash string
	Until           time.Time
}

// This receipt is present only on authorized subscription requests and
// stays in the admission queue. Neither a later login nor a new secret
// can upgrade a previously admitted request.
type webhookGrant struct {
	ConfigRevision int
	CodexRevision  int
}

func (h webhookEndpoint) permitsSubscription(c CodexSettings) bool {
	return h.Config.Enabled && h.Config.RequireSecret && h.SecretHash != "" &&
		h.CodexGrant.matches(c) && h.SecretOwner.matches(c)
}

func subscriptionHook(st *State, team string) bool {
	return st.Settings.Codex.AuthMode == "chatgpt" && targetUsesCodex(st, "team", team)
}

// WebhookInput is written only by the receiver. It is also the immutable
// input snapshot on the root Work, separate from user-editable references.
type WebhookInput struct {
	webhookTemplate
	Grant      *webhookGrant `json:"grant,omitempty"`
	TeamID     string        `json:"team_id"`
	ReceiptID  string        `json:"receipt_id"`
	ReceivedAt time.Time     `json:"received_at"`
	Keywords   []string      `json:"keywords"`
	Encoding   string        `json:"encoding"`
	Body       string        `json:"body"`
}

func webhookToken() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf[:])
}

func hookHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newWebhook(t Team) webhookEndpoint {
	return webhookEndpoint{Key: webhookToken(), Config: webhookConfig{
		Revision: 1, Keywords: []string{},
		webhookTemplate: webhookTemplate{Title: t.Name + " · Webhook", Priority: "none"},
	}}
}

func (c *webhookConfig) normalize() error {
	if c.CooldownSeconds < 0 || c.CooldownSeconds > 86400 {
		return invalid("invalid_cooldown", "冷却时间应为 1 至 86400 秒，关闭时为 0")
	}
	keywords := make([]string, 0, len(c.Keywords))
	for _, word := range c.Keywords {
		word = norm(word)
		if word == "" || slices.Contains(keywords, word) {
			continue
		}
		if len(word) > 256 || strings.ContainsAny(word, "\n\r\x00") || len(keywords) >= 64 {
			return invalid("invalid_keywords", "最多设置 64 个单行关键词，每个不超过 256 字节")
		}
		keywords = append(keywords, word)
	}
	c.Keywords = keywords
	if c.Priority == "" {
		c.Priority = "none"
	}
	if !among(c.Priority, "none", "low", "medium", "high", "urgent") {
		return invalid("invalid_priority", "优先级无效")
	}
	if len(c.Title) > 400 || len(c.Description)+len(c.Acceptance) > 65536 || strings.ContainsRune(c.Title+c.Description+c.Acceptance, 0) {
		return invalid("invalid_template", "标题限 400 字节，工作要求与验收标准合计限 64 KiB，不能包含空字符")
	}
	return nil
}

func (c webhookConfig) match(body string) []string {
	words := []string{}
	if c.IgnoreCase {
		body = strings.ToLower(body)
	}
	for _, word := range c.Keywords {
		needle := word
		if c.IgnoreCase {
			needle = strings.ToLower(needle)
		}
		if strings.Contains(body, needle) {
			words = append(words, word)
		}
	}
	return words
}

// The single scheduler process publishes this immutable projection after
// each committed change. Filtered traffic never reads the workspace document.
type hookRoute struct {
	webhookEndpoint
	TeamID  string
	Busy    bool
	Blocked bool
}
type hookIndex struct {
	mu     sync.RWMutex
	routes map[string]hookRoute
}

func (i *hookIndex) webhookRoute(key string) (hookRoute, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	h, ok := i.routes[key]
	return h, ok
}

func buildHookRoutes(st *State) map[string]hookRoute {
	routes := map[string]hookRoute{}
	for team, h := range st.Webhooks {
		if t, ok := st.Teams[team]; ok && !t.Archived && h.Config.Enabled {
			routes[h.Key] = hookRoute{webhookEndpoint: h, TeamID: team,
				Blocked: subscriptionHook(st, team) && !h.permitsSubscription(st.Settings.Codex)}
		}
	}
	if len(routes) == 0 {
		return routes
	}
	busy := func(team string) {
		key := st.Webhooks[team].Key
		if r, ok := routes[key]; ok && r.Config.BlockUnfinished {
			r.Busy = true
			routes[key] = r
		}
	}
	for _, p := range st.HookQueue {
		busy(p.TeamID)
	}
	for _, w := range st.Works {
		if w.Webhook != nil && !closed(w) {
			busy(w.Webhook.TeamID)
		}
	}
	return routes
}

func (s *Server) automationManager(p Principal) bool {
	if p.CanManage || p.Mode == "managed" && p.Scope == "developer" {
		return true
	}
	d := s.Deployment
	if d != nil {
		if d.adminPassword != "" {
			return false
		}
		for _, scope := range d.gatewayUsers {
			if scope == "admin" {
				return false
			}
		}
	}
	// A deployment with only the shared workbench login has no admin role.
	return p.ID == "shared"
}

type hookBlocker struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Archived   bool   `json:"archived"`
}

func (s *Server) webhookAPI(w http.ResponseWriter, r *http.Request, p Principal, path []string, raw json.RawMessage) {
	ctx, team := r.Context(), path[1]
	manager := s.automationManager(p)
	if r.Method != "GET" && !manager {
		errorReply(w, forbidden())
		return
	}
	res := map[string]any{"can_manage": manager}
	update := s.Store.View
	if r.Method == "PUT" {
		update = s.Store.Update
	}
	err := update(ctx, func(st *State) error {
		s.Deployment.Prepare(st)
		st.Principal = p
		t, ok := st.Teams[team]
		h := st.Webhooks[team]
		if !ok || h.Key == "" {
			return missing()
		}
		c := st.Settings.Codex
		codex := targetUsesCodex(st, "team", team)
		subscription := codex && c.AuthMode == "chatgpt"
		switch {
		case r.Method == "GET" && len(path) == 3:
			blockers := []hookBlocker{}
			pending := 0
			for _, q := range st.HookQueue {
				if q.TeamID == team {
					pending++
				}
			}
			if h.Config.BlockUnfinished {
				for _, b := range st.Works {
					if b.Webhook != nil && b.Webhook.TeamID == team && !closed(b) {
						blockers = append(blockers, hookBlocker{b.ID, b.Identifier, b.Title, b.Status, b.Archived})
					}
				}
				slices.SortFunc(blockers, func(a, b hookBlocker) int { return strings.Compare(a.Identifier, b.Identifier) })
			}
			res["pending"], res["blockers"] = pending, blockers
			if h.Until.After(s.webhookTime()) {
				res["cooldown_until"] = h.Until
			}
		case r.Method == "POST" && len(path) == 4 && path[3] == "preview":
			q, err := decode[struct {
				Config webhookConfig `json:"config"`
				Body   string        `json:"body"`
			}](raw)
			if err != nil {
				return err
			}
			if err = q.Config.normalize(); err != nil {
				return err
			}
			if len(q.Body) == 0 || len(q.Body) > maxWebhookBytes {
				return invalid("invalid_sample", "请输入不超过 256 KiB 的样例")
			}
			body, _ := webhookString([]byte(q.Body))
			words := q.Config.match(body)
			res["matched"], res["keywords"] = len(words) > 0 || len(q.Config.Keywords) == 0, words
			return nil
		case r.Method == "PUT" && len(path) == 3:
			if subscription && !c.ownedBy(st) {
				return forbidden()
			}
			if t.Archived {
				return conflict("team_archived", "Team 已归档")
			}
			q, err := decode[struct {
				webhookConfig
				RotateKey    bool `json:"rotate_key"`
				RotateSecret bool `json:"rotate_secret"`
			}](raw)
			if err != nil {
				return err
			}
			if err = revision(h.Config.Revision, q.Revision); err != nil {
				return err
			}
			if err = q.normalize(); err != nil {
				return err
			}
			if q.Enabled && (norm(q.Title) == "" || norm(q.Description) == "") {
				return invalid("template_required", "启用前请填写标题和工作要求")
			}
			if subscription && q.Enabled && !q.RequireSecret {
				return invalid("webhook_secret_required", "使用个人 ChatGPT 订阅的 Webhook 必须开启 Bearer 密钥，仅可交给可信系统")
			}
			h.CodexGrant = nil
			if codex {
				h.CodexGrant = automationSigner(st)
			}
			if q.RotateKey {
				h.Key = webhookToken()
			}
			if q.RequireSecret {
				if q.RotateSecret || h.SecretHash == "" || subscription && !h.SecretOwner.matches(c) {
					secret := webhookToken()
					h.SecretHash = hookHash(secret)
					h.SecretOwner = automationSigner(st)
					res["secret"] = secret
				}
			} else {
				h.SecretHash = ""
				h.SecretOwner = nil
			}
			if q.CooldownSeconds == 0 {
				h.Until = time.Time{}
			}
			q.Revision++
			h.Config = q.webhookConfig
			h.UpdatedBy, h.UpdaterID = p.Name, p.ID
			st.Webhooks[team] = h
		default:
			return missing()
		}
		res["updated_by"] = h.UpdatedBy
		if p.Scope == "viewer" {
			res["config"] = h.Config
		}
		if manager {
			res["path"], res["config"] = "/hooks/"+h.Key, h.Config
			if subscription {
				res["codex_subscription_required"] = true
				res["codex_subscription_owner"] = c.ownedBy(st)
				res["codex_subscription_ready"] = h.permitsSubscription(c) && c.ownerActive(st)
			}
		}
		return nil
	})
	if err == nil && r.Method == "GET" {
		q := r.URL.Query()
		res["records"], res["stats"], err = s.Store.WebhookRecords(ctx, team, q.Get("cursor"), q.Get("receipt_id"), 30)
	}
	if err != nil {
		errorReply(w, err)
		return
	}
	if r.Method == "PUT" {
		s.Notify()
	}
	s.businessReply(w, p, 200, res)
}
