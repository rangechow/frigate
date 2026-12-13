package frigate

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func (s *Server) webhookTime() time.Time {
	if s.hookNow != nil {
		return s.hookNow()
	}
	return now()
}

// Concurrent requests share the cost of a commit. Keep intake and metadata
// batches separate so a workspace write never holds up the filtering path.
// Every sender waits for the result, with its own decision and receipt.
type webhookBatcher[T any] struct {
	mu      sync.Mutex
	current *hookBatch[T]
}
type hookBatch[T any] struct {
	records []T
	done    chan struct{}
	err     error
}

func (b *webhookBatcher[T]) submit(record T, commit func(context.Context, []T) error) error {
	b.mu.Lock()
	group := b.current
	if group == nil {
		group = &hookBatch[T]{done: make(chan struct{})}
		b.current = group
		time.AfterFunc(4*time.Millisecond, func() {
			b.mu.Lock()
			if b.current == group {
				b.current = nil
			}
			b.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			group.err = commit(ctx, group.records)
			close(group.done)
		})
	}
	group.records = append(group.records, record)
	if len(group.records) >= 256 {
		b.current = nil
	}
	b.mu.Unlock()
	<-group.done
	return group.err
}

func (h hookRoute) authorized(auth string) bool {
	if h.Blocked {
		return false
	}
	if !h.Config.RequireSecret {
		return true
	}
	scheme, token, ok := strings.Cut(auth, " ")
	return ok && strings.EqualFold(scheme, "Bearer") && secureEqual(hookHash(token), h.SecretHash)
}

func (h hookRoute) decision(at time.Time, words []string) string {
	switch {
	case len(h.Config.Keywords) > 0 && len(words) == 0:
		return "filtered"
	case h.Until.After(at):
		return "cooldown"
	case h.Busy:
		return "unfinished_work"
	default:
		return "pending"
	}
}

func webhookString(data []byte) (string, string) {
	// JSONB cannot store a NUL byte even in a JSON string.
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return base64.StdEncoding.EncodeToString(data), "base64"
	}
	return string(data), "utf-8"
}

type hookRequest struct {
	record                    HookRecord
	key, auth, body, encoding string
	revision                  int
	words                     []string
}

// Count both sides of dispatch. Moving a receipt to a queued leader Run
// must not make an overloaded executor appear available again.
func hookBacklog(st *State) (count, size int) {
	for _, q := range st.HookQueue {
		count++
		size += len(q.Body)
	}
	for _, r := range st.Runs {
		if r.Status == "queued" && r.Leader && r.Trigger == "assignment" {
			if h := st.Works[r.WorkID].Webhook; h != nil {
				count++
				size += len(h.Body)
			}
		}
	}
	return
}

func (s *Server) acceptWebhooks(ctx context.Context, requests []*hookRequest) error {
	return s.Store.Update(ctx, func(st *State) error {
		s.Deployment.Prepare(st)
		// Revalidate after waiting for the lock. Apply the effect of each
		// admission to the next decision, including within this transaction.
		routes := buildHookRoutes(st)
		limit := s.hookQueueLimit
		if limit == 0 {
			limit = 1024
		}
		count, size := hookBacklog(st)
		at := s.webhookTime()
		for _, req := range requests {
			current, ok := routes[req.key]
			if !ok {
				req.record.Status = "not_found"
				continue
			}
			if !current.authorized(req.auth) {
				req.record.Status = "unauthorized"
				continue
			}
			var grant *webhookGrant
			if subscriptionHook(st, current.TeamID) {
				if !st.Settings.Codex.ownerActive(st) {
					req.record.Status = "unauthorized"
					continue
				}
				grant = &webhookGrant{ConfigRevision: current.Config.Revision, CodexRevision: st.Settings.Codex.Revision}
			}
			if current.Config.Revision != req.revision {
				req.words = current.Config.match(req.body)
			}
			req.record.Status = current.decision(at, req.words)
			if req.record.Status != "pending" {
				continue
			}
			if count >= limit || size+len(req.body) > 32<<20 {
				req.record.Status = "overloaded"
				continue
			}
			count++
			size += len(req.body)
			if seconds := current.Config.CooldownSeconds; seconds > 0 {
				current.Until = at.Add(time.Duration(seconds) * time.Second)
				st.Webhooks[current.TeamID] = current.webhookEndpoint
			}
			current.Busy = current.Config.BlockUnfinished
			routes[req.key] = current
			st.HookQueue = append(st.HookQueue, WebhookInput{
				webhookTemplate: current.Config.webhookTemplate,
				TeamID:          current.TeamID, ReceiptID: req.record.ReceiptID, ReceivedAt: req.record.Created,
				Keywords: req.words, Encoding: req.encoding, Body: req.body, Grant: grant,
			})
			st.HookRecords = append(st.HookRecords, req.record)
		}
		return nil
	})
}

func webhookReply(w http.ResponseWriter, code int, status string) {
	reply(w, code, map[string]string{"status": status})
}

func (s *Server) receiveWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		webhookReply(w, 405, "method_not_allowed")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/hooks/")
	h, ok := s.Store.webhookRoute(key)
	if !ok {
		webhookReply(w, 404, "not_found")
		return
	}
	auth := r.Header.Get("Authorization")
	if !h.authorized(auth) {
		webhookReply(w, 401, "unauthorized")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		webhookReply(w, 413, "payload_too_large")
		return
	}
	if err != nil || len(data) == 0 {
		webhookReply(w, 400, "invalid_body")
		return
	}
	body, encoding := webhookString(data)
	// The key or policy may have changed while the sender streamed its body.
	h, ok = s.Store.webhookRoute(key)
	if !ok {
		webhookReply(w, 404, "not_found")
		return
	}
	if !h.authorized(auth) {
		webhookReply(w, 401, "unauthorized")
		return
	}
	record := HookRecord{TeamID: h.TeamID, ReceiptID: id(), Created: s.webhookTime(), Bytes: len(data)}
	words := h.Config.match(body)
	record.Status = h.decision(record.Created, words)
	if record.Status == "pending" {
		req := &hookRequest{record: record, key: key, auth: auth, body: body, encoding: encoding, revision: h.Config.Revision, words: words}
		err = s.hookIntake.submit(req, s.acceptWebhooks)
		record = req.record
		if err != nil {
			// A lost commit acknowledgement can leave a durable receipt.
			// Check it before telling the sender to retry.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			history, _, check := s.Store.WebhookRecords(ctx, record.TeamID, "", record.ReceiptID, 1)
			if check == nil && len(history.Items) == 1 && among(history.Items[0].Status, "pending", "created", "failed") {
				record.Status = "pending"
			} else {
				record.Status = "unavailable"
			}
		}
	}
	switch record.Status {
	case "pending":
		reply(w, 202, map[string]string{"status": "accepted", "receipt_id": record.ReceiptID})
		return
	case "not_found":
		webhookReply(w, 404, record.Status)
		return
	case "unauthorized":
		webhookReply(w, 401, record.Status)
		return
	}
	if err := s.hookBatch.submit(record, s.Store.RecordWebhooks); err != nil {
		log.Printf("webhook metadata unavailable for receipt %s", record.ReceiptID)
		webhookReply(w, 503, "unavailable")
		return
	}
	switch record.Status {
	case "filtered":
		webhookReply(w, 200, record.Status)
	case "cooldown", "unfinished_work":
		reply(w, 200, map[string]string{"status": "ignored", "reason": record.Status})
	case "overloaded":
		w.Header().Set("Retry-After", "1")
		webhookReply(w, 429, record.Status)
	default:
		webhookReply(w, 503, "unavailable")
	}
}

// Consume a bounded FIFO batch in the same transaction as the new Work,
// assignment Run and delivery receipt. Never inherit the configuring admin.
func dispatchWebhooks(st *State) bool {
	n := min(32, len(st.HookQueue))
	if n == 0 {
		return false
	}
	saved := st.Principal
	defer func() { st.Principal = saved }()
	for _, input := range st.HookQueue[:n] {
		record := HookRecord{TeamID: input.TeamID, ReceiptID: input.ReceiptID, Status: "failed"}
		principal, err := webhookPrincipal(st, input)
		if err != nil {
			record.Reason = err.Error()
			st.HookRecords = append(st.HookRecords, record)
			continue
		}
		st.Principal = principal
		input.Grant = nil
		typ := "team"
		result, err := workWrite(st, "", WorkWrite{
			Title: &input.Title, Description: &input.Description, Acceptance: &input.Acceptance, Priority: &input.Priority,
			AssigneeType: &typ, AssigneeID: &input.TeamID,
		}, nil, false)
		if err != nil {
			record.Reason = err.Error()
		} else {
			w := result.(map[string]any)["entity"].(Work)
			w.Webhook = &input
			st.Works[w.ID] = w
			record.Status, record.WorkID, record.Identifier = "created", w.ID, w.Identifier
			activity(st, w.ID, input.TeamID, "", "webhook", "由 Webhook 创建 · "+w.Identifier+" · "+record.ReceiptID)
		}
		st.HookRecords = append(st.HookRecords, record)
	}
	st.HookQueue = st.HookQueue[n:]
	return true
}

func webhookPrincipal(st *State, input WebhookInput) (Principal, error) {
	subscription := subscriptionHook(st, input.TeamID)
	if !subscription && input.Grant == nil {
		return principalFor("shared", "user"), nil
	}
	h := st.Webhooks[input.TeamID]
	c := st.Settings.Codex
	if !subscription || input.Grant == nil || input.Grant.CodexRevision != c.Revision ||
		input.Grant.ConfigRevision != h.Config.Revision || !h.permitsSubscription(c) {
		return Principal{}, invalid("webhook_authorization_changed", "Webhook 或 Codex 授权已变化，请核对配置后重新发送")
	}
	return automationPrincipal(st, true, h.CodexGrant)
}
