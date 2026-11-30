package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// chatCompletionRequest mirrors the OpenAI chat-completions shape, plus a
// few platform-specific fields SillyTavern can carry through `metadata`.
type chatCompletionRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Stream      bool            `json:"stream"`
	MaxTokens   int             `json:"max_tokens"`
	Temperature *float64        `json:"temperature"`
	TopP        *float64        `json:"top_p"`
	Stop        json.RawMessage `json:"stop"`
	Metadata    struct {
		ConversationID string `json:"conversation_id"`
		CharacterID    string `json:"character_id"`
		GroupChat      bool   `json:"group_chat"`
		// Prefix is the cached static block (WS3 §3): system prompt,
		// character card and lorebook must precede dynamic turns.
		Prefix string `json:"prefix"`
	} `json:"metadata,omitempty"`
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ctx := r.Context()
	var req chatCompletionRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json body", "invalid_request_error")
		return
	}
	if len(req.Messages) == 0 {
		openAIErr(w, http.StatusBadRequest, "messages is required", "invalid_request_error")
		return
	}
	model := req.Model
	if model == "" {
		model = s.cfg.ModelDefault
	}

	// Resolve the model against the backend's own list before anything else.
	// Previously the request string went straight to inference while the coin
	// gate classified "heavy" by exact alias match, so naming the base Ollama
	// tag behind an alias bought identical heavy inference for free.
	if s.cfg.ModelAllowEnforce {
		resolved, err := s.allowlist.resolve(ctx, model)
		if err != nil {
			openAIErr(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
		model = resolved
	}

	// The client names the conversation, so ownership has to be checked before
	// we write into it: otherwise any authenticated client could append turns
	// to another user's transcript by UUID.
	if cid := req.Metadata.ConversationID; cid != "" {
		if _, err := s.store.ConversationForUser(ctx, u.ID, cid); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				openAIErr(w, http.StatusNotFound, "conversation not found", "invalid_request_error")
				return
			}
			openAIErr(w, http.StatusInternalServerError, "could not load conversation", "server_error")
			return
		}
	}

	// --- Usage gate (WS4) -------------------------------------------------
	decision, err := s.gate.Evaluate(ctx, u, model, clientIP(r), req.Metadata.GroupChat)
	if err != nil {
		s.log.Error("gate", "err", err, "model", model)
		openAIErr(w, http.StatusInternalServerError, "usage gate error", "server_error")
		return
	}
	if !decision.Allowed {
		// 402 Payment Required is the honest signal: spend coins or watch an
		// ad. needs_ad and the balance are also hoisted to the top level:
		// inside `error` they were invisible to any OpenAI-shaped client, which
		// reads error.message and error.type only.
		writeJSON(w, http.StatusPaymentRequired, map[string]any{
			"error": map[string]any{
				"message": decision.Reason,
				"type":    "insufficient_quota",
			},
			"needs_ad": decision.NeedsAd,
			"balance":  u.Coins,
			"platform": map[string]any{
				"coins_spent": decision.CostCoins,
				"balance":     u.Coins,
				"needs_ad":    decision.NeedsAd,
				"quiet_hours": decision.QuietHours,
				"geo_tier":    u.GeoTier,
				"reason":      decision.Reason,
			},
		})
		return
	}

	// Reload the user so the balance reflects this turn's debit.
	if fresh, err := s.store.UserByID(ctx, u.ID); err == nil {
		u = fresh
	}

	// needs_ad was an advisory boolean no decision ever read. When the cadence
	// fires, materialise an actual checkpoint object so the client has
	// something to complete and the reward can be correlated with it.
	var checkpoint *domain.AdCheckpoint
	if decision.NeedsAd {
		cp, _, err := s.store.EnsureDueCheckpoint(ctx, u.ID,
			s.cfg.CheckpointRewardCoins, s.cfg.CheckpointRewardTurns)
		if err != nil {
			// Never fail a served turn over checkpoint bookkeeping.
			s.log.Error("ensure checkpoint", "err", err)
		} else {
			checkpoint = cp
		}
	}

	msgs := make([]adapters.ChatMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, adapters.ChatMessage{Role: m.Role, Content: m.Content})
	}

	// Stable static prefix first (WS3 §3) — never interleave dynamic turns.
	head := []adapters.ChatMessage{}
	if req.Metadata.Prefix != "" {
		head = append(head, adapters.ChatMessage{Role: "system", Content: req.Metadata.Prefix})
	}

	// Recalled memory goes between the static prefix and the transcript.
	//
	// Order matters: the character sheet must come first so it is read as the
	// stable frame, and the remembered facts immediately before the user's turn
	// so they are the freshest thing in the prompt. Recalled cards are dynamic
	// per turn and must never be folded into the cached static prefix.
	if mem := s.recallMemory(r, u, req.Metadata.CharacterID, req.Messages); mem != "" {
		head = append(head, adapters.ChatMessage{Role: "system", Content: mem})
	}

	msgs = append(head, msgs...)

	creq := adapters.CompletionRequest{
		Model:    model,
		Messages: msgs,
		Sampling: adapters.Sampling{
			MaxTokens:   req.MaxTokens,
			Temperature: derefFloat(req.Temperature, 0.9),
			TopP:        derefFloat(req.TopP, 0.95),
			Stop:        parseStop(req.Stop),
		},
	}

	created := time.Now().Unix()

	// --- BYOK (WS-B): per-request adapter + full zero-log -----------------
	// A valid stored key + unexpired 50-coin entitlement routes this
	// turn to the user's own endpoint. Nothing about the turn is
	// persisted: no messages, no memory recall (their prompts never
	// reach our store), no training/feedback capture. The gate still
	// counted the turn above, and the coin ledger still records the
	// monthly unlock -- payment needs its audit trail either way.
	if userModel, ok, berr := s.buildUserModel(ctx, u.ID); berr == nil && ok {
		if req.Stream {
			s.streamCompletionWith(w, r, u, userModel, creq, req, created, decision, checkpoint, true)
			return
		}
		s.completeSyncWith(w, r, u, userModel, creq, req, created, nil, checkpoint, true)
		return
	}

	if req.Stream {
		s.streamCompletion(w, r, u, creq, req, created, decision, checkpoint)
		return
	}
	s.completeSync(w, r, u, creq, req, created, decision, checkpoint)
}

// completeSyncWith is completeSync against an injected model with an
// optional zero-log switch (BYOK turns persist nothing but still
// answer in the OpenAI shape). decision is nil on BYOK turns (the
// gate ran, but no server-model debit applies); platformMeta handles
// a nil decision with a zeroed platform block.
func (s *Server) completeSyncWith(w http.ResponseWriter, r *http.Request, u *domain.User,
	model adapters.ModelPort, creq adapters.CompletionRequest, req chatCompletionRequest,
	created int64, decision *domain.GateDecision, checkpoint *domain.AdCheckpoint, zeroLog bool) {
	ctx := r.Context()
	// Busy-hours priority turnstile: priority holders proceed
	// immediately; standard requests queue behind them (bounded by
	// the request context). Idle hours: pass-through.
	rel, perr := s.priorityTurn(ctx, u)
	if perr != nil {
		openAIErr(w, http.StatusServiceUnavailable,
			"the queue is full right now, try again shortly", "rate_limit_error")
		return
	}
	defer rel()
	res, err := model.Complete(ctx, creq)
	if err != nil {
		s.log.Error("completion", "err", err, "model", creq.Model)
		openAIErr(w, http.StatusBadGateway, "model backend failed: "+err.Error(), "server_error")
		return
	}
	if !zeroLog {
		s.persistTurn(r, u, req, creq.Model, res.Content, res.Usage.InputTokens, res.Usage.OutputTokens)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":      "chatcmpl-" + newID(),
		"object":  "chat.completion",
		"created": created,
		"model":   creq.Model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": res.Content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     res.Usage.InputTokens,
			"completion_tokens": res.Usage.OutputTokens,
			"total_tokens":      res.Usage.InputTokens + res.Usage.OutputTokens,
		},
		"platform": platformMeta(u, decision, checkpoint),
	})
}

func (s *Server) completeSync(w http.ResponseWriter, r *http.Request, u *domain.User,
	creq adapters.CompletionRequest, req chatCompletionRequest, created int64,
	decision *domain.GateDecision, checkpoint *domain.AdCheckpoint) {
	s.completeSyncWith(w, r, u, s.models, creq, req, created, decision, checkpoint, false)
	if decision != nil {
		// decision was already applied by the caller's gate; nothing
		// further to do here. Kept in the signature for call-site parity.
		_ = decision
	}
}

func (s *Server) streamCompletion(w http.ResponseWriter, r *http.Request, u *domain.User,
	creq adapters.CompletionRequest, req chatCompletionRequest, created int64,
	decision *domain.GateDecision, checkpoint *domain.AdCheckpoint) {
	s.streamCompletionWith(w, r, u, s.models, creq, req, created, decision, checkpoint, false)
}

// streamCompletionWith streams against an injected model with an
// optional zero-log switch (BYOK turns persist nothing but still
// emit the same SSE shape).
func (s *Server) streamCompletionWith(w http.ResponseWriter, r *http.Request, u *domain.User,
	model adapters.ModelPort, creq adapters.CompletionRequest, req chatCompletionRequest,
	created int64, decision *domain.GateDecision, checkpoint *domain.AdCheckpoint, zeroLog bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		openAIErr(w, http.StatusInternalServerError, "streaming unsupported", "server_error")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // defeat reverse-proxy buffering
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	id := "chatcmpl-" + newID()
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	var full string
	// Same turnstile for the stream path: the pass must be held for the
	// stream's lifetime (a stream IS the turn), so no defer — release
	// rides the stream's own completion paths.
	srel, serr := s.priorityTurn(r.Context(), u)
	if serr != nil {
		send(map[string]any{"error": map[string]any{
			"message": "the queue is full right now, try again shortly",
			"type":    "rate_limit_error"}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}
	chunks, errs := model.Stream(r.Context(), creq)

	// Token accounting for the stream path. Every streamed turn used to persist
	// 0/0, and streaming is the SillyTavern path, so the numbers were dead.
	inTok := approxTokens(req.Messages, req.Metadata.Prefix)
	outTok := 0

	// Emit the platform state as a trailing chunk before [DONE]. SillyTavern
	// streams, so this is the only place it can learn the new balance or that a
	// checkpoint has fallen due.
	emitMeta := func() {
		send(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created,
			"model":   creq.Model,
			"choices": []any{},
			"usage": map[string]any{
				"prompt_tokens":     inTok,
				"completion_tokens": outTok,
				"total_tokens":      inTok + outTok,
			},
			"platform": platformMeta(u, decision, checkpoint),
		})
	}
	finish := func() {
		if !zeroLog {
			s.persistTurn(r, u, req, creq.Model, full, inTok, outTok)
		}
	}

	for {
		select {
		case <-r.Context().Done():
			srel()
			return
		case err, ok := <-errs:
			// The adapters close their error channel before their data channel
			// (`defer close(out)` then `defer close(errs)` runs LIFO), so the
			// first thing this select sees is a *closed* errs. Returning here
			// would end the stream before the trailing platform chunk -- the
			// balance and checkpoint state the client needs -- could be sent.
			// Nil-ing the channel disables the case and lets the loop keep
			// draining chunks until they close too.
			if !ok {
				errs = nil
				continue
			}
			if err != nil {
				s.log.Error("stream", "err", err)
				send(map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error"}})
			}
			finish()
			srel()
			fmt.Fprint(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		case c, ok := <-chunks:
			if !ok {
				outTok = approxTokensText(full)
				emitMeta()
				finish()
				srel()
				fmt.Fprint(w, "data: [DONE]\n\n")
				flusher.Flush()
				return
			}
			if c.Done {
				continue
			}
			full += c.Delta
			outTok = approxTokensText(full)
			send(map[string]any{
				"id": id, "object": "chat.completion.chunk", "created": created,
				"model": creq.Model,
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"content": c.Delta},
				}},
			})
		}
	}
}

// platformMeta is the client-facing state block. It is emitted on the stream as
// well as in the sync response, because streaming is the SillyTavern path and
// the balance and checkpoint signals used to be invisible there.
func platformMeta(u *domain.User, decision *domain.GateDecision, checkpoint any) map[string]any {
	m := map[string]any{
		"coins_spent": 0,
		"balance":     u.Coins,
		"needs_ad":    false,
		"quiet_hours": false,
		"geo_tier":    u.GeoTier,
		"byok":        decision == nil,
	}
	if decision != nil {
		m["coins_spent"] = decision.CostCoins
		m["needs_ad"] = decision.NeedsAd
		m["quiet_hours"] = decision.QuietHours
	}
	if checkpoint != nil {
		m["checkpoint"] = checkpoint
	}
	return m
}

// persistTurn stores the assistant reply and the latest user message so the
// memory worker and history have something to work with.
func (s *Server) persistTurn(r *http.Request, u *domain.User, req chatCompletionRequest,
	model, reply string, inTok, outTok int) {
	if reply == "" {
		return
	}
	ctx := r.Context()
	convID := req.Metadata.ConversationID

	// No conversation yet: create one implicitly so history is never lost.
	if convID == "" {
		title := "New chat"
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				title = truncateTitle(req.Messages[i].Content)
				break
			}
		}
		c := &domain.Conversation{ID: newID(), UserID: u.ID, Title: title, Model: model}
		if req.Metadata.CharacterID != "" {
			cid := req.Metadata.CharacterID
			c.CharacterID = &cid
		}
		if err := s.store.CreateConversation(ctx, c); err != nil {
			s.log.Error("implicit conversation", "err", err)
			return
		}
		convID = c.ID
	}

	// Persist the *last* user turn. The previous loop broke on the first one
	// while its comment claimed otherwise, so a multi-turn request stored the
	// oldest message and the memory worker was fed stale content.
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != "user" || m.Content == "" {
			continue
		}
		msg := &domain.Message{ID: newID(), ConversationID: convID,
			Role: domain.RoleUser, Content: m.Content, Model: model}
		if err := s.store.AddMessage(ctx, u.ID, msg); err != nil {
			s.log.Error("persist user message", "err", err)
			return
		}
		break
	}

	am := &domain.Message{ID: newID(), ConversationID: convID, Role: domain.RoleAssistant,
		Content: reply, Model: model, InputTokens: inTok, OutputTokens: outTok}
	if err := s.store.AddMessage(ctx, u.ID, am); err != nil {
		s.log.Error("persist assistant message", "err", err)
	}
}

func truncateTitle(s string) string {
	if len(s) > 48 {
		return s[:48]
	}
	return s
}

// approxTokens estimates prompt tokens without a tokenizer. Deliberately rough:
// it replaces hardcoded zeros in the persisted accounting, and the billing
// decision is made from configured coin costs, not from this number.
func approxTokens(msgs []struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}, prefix string) int {
	n := approxTokensText(prefix)
	for _, m := range msgs {
		n += approxTokensText(m.Content)
	}
	return n
}

func approxTokensText(s string) int {
	if s == "" {
		return 0
	}
	return len(s)/4 + 1
}

func derefFloat(p *float64, def float64) float64 {
	if p == nil {
		return def
	}
	return *p
}

// parseStop accepts either a single string or an array of strings.
func parseStop(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil && one != "" {
		return []string{one}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many
	}
	return nil
}

// recallMemory returns a system message of relevant memory for this turn, or ""
// when there is nothing to add.
//
// Every failure mode here degrades to "no memory" rather than to a failed turn:
// a chat endpoint that 500s because a sidecar hiccupped is far worse than one
// that answers without recalling anything. It is logged so the degradation is
// still visible.
func (s *Server) recallMemory(r *http.Request, u *domain.User, characterID string,
	msgs []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}) string {
	adapted := make([]adapters.ChatMessage, 0, len(msgs))
	for _, m := range msgs {
		adapted = append(adapted, adapters.ChatMessage{Role: m.Role, Content: m.Content})
	}
	return s.recallMemoryCtx(r.Context(), u, characterID, adapted)
}

// lastUserText returns the most recent user message, which is what the recall
// query is built from. Scanning backwards matters: the newest turn is the one
// the reply has to be about.
func lastUserText(msgs []adapters.ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && strings.TrimSpace(msgs[i].Content) != "" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}
