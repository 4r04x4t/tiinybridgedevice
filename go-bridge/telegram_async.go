package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Detached Telegram jobs hold their whole request and the model's whole reply
// in memory, so both are small and only a few jobs may run at once.
const (
	tgMaxAsyncJobs       = 2
	tgMaxAsyncBodyBytes  = 512 << 10
	tgMaxAsyncReplyBytes = 512 << 10
	tgAsyncRetryAfter    = "5" // seconds, sent with the 429 when all slots are taken
)

var tgAsyncSlots = make(chan struct{}, tgMaxAsyncJobs)

// acquireTGAsyncSlot takes a job slot without waiting. The returned function
// frees it and must be called exactly once.
func acquireTGAsyncSlot() (func(), bool) {
	slots := tgAsyncSlots
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	default:
		return nil, false
	}
}

// tgAsyncChatID returns the whitelisted chat a detached job reports to, or
// writes the refusal and returns false.
func (b *Bridge) tgAsyncChatID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Tiiny-Telegram-Chat-ID")), 10, 64)
	if err != nil || chatID == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_header","message":"Invalid X-Tiiny-Telegram-Chat-ID header"}`)))
		return 0, false
	}
	if b.cfg.TGToken == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"telegram_unconfigured","message":"Telegram bot token is not configured"}`)))
		return 0, false
	}
	if !parseAllowedUsers(b.cfg.TGAllowedUsers)[chatID] {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(normalizeErrorBytes(http.StatusForbidden, []byte(`{"error":"forbidden","message":"Telegram chat_id is not whitelisted"}`)))
		return 0, false
	}
	return chatID, true
}

// decodeTGAsyncRequest reads the bounded request body, or writes the error
// and returns false.
func decodeTGAsyncRequest(w http.ResponseWriter, r *http.Request, maxValues int) (map[string]any, bool) {
	var reqMap map[string]any
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, tgMaxAsyncBodyBytes))
	if err == nil {
		err = decodeJSONWithin(raw, &reqMap, maxValues)
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, errTooManyJSONValues):
		writeTooManyJSONValues(w, r, maxValues)
		return nil, false
	case errors.As(err, &tooLarge):
		writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large",
			fmt.Sprintf("a detached Telegram job accepts at most %d bytes", tgMaxAsyncBodyBytes))
		return nil, false
	case err != nil:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte("Invalid JSON: "+err.Error())))
		return nil, false
	}
	return reqMap, true
}

func (b *Bridge) handleAsyncTelegramInference(w http.ResponseWriter, r *http.Request, isResponses bool) {
	chatID, ok := b.tgAsyncChatID(w, r)
	if !ok {
		return
	}
	// The slot is taken before the body is decoded, so the number of request
	// bodies held in memory is capped as well.
	release, ok := acquireTGAsyncSlot()
	if !ok {
		w.Header().Set("Retry-After", tgAsyncRetryAfter)
		writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", "telegram_async_busy",
			"too many detached Telegram jobs are running; retry later")
		return
	}
	reqMap, ok := decodeTGAsyncRequest(w, r, b.maxJSONValues())
	if !ok {
		release()
		return
	}

	if isResponses {
		reqMap = responsesToChatRequest(reqMap)
	}
	reqMap["stream"] = false
	rewriteModelInMap(reqMap, b.cfg.ModelMap, b.cfg.DefaultModel)
	if b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0 {
		if applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars) {
			b.tokens.RecordTrim()
		}
	}

	jobID := randID("job")
	b.goSafe("telegram-async-"+jobID, func() {
		defer release()
		b.runDetachedTelegramJob(jobID, chatID, reqMap)
	}, GoSafeOptions{OnPanic: func(recovered any) {
		b.tgSendMessage(context.Background(), b.httpClient, chatID, fmt.Sprintf("[%s] %s", jobID, trCtx(context.Background(), "telegram.async.internal_error", "error", fmt.Sprint(recovered))))
	}})

	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":               jobID,
		"object":           "async.job",
		"status":           "accepted",
		"telegram_chat_id": chatID,
	})
}

// tgAsyncReply sends a message of a detached job, under its id, the way tgReply
// sends the final reply of a handler: on a context of its own with a short
// budget, and as the translated "took too long" text once the job deadline
// has passed.
func (b *Bridge) tgAsyncReply(ctx context.Context, client *http.Client, chatID int64, jobID, text string) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		text = trCtx(ctx, "telegram.took_too_long")
	}
	b.tgReply(context.WithoutCancel(ctx), client, chatID, fmt.Sprintf("[%s]\n%s", jobID, text))
}

// runDetachedTelegramJob runs one detached job. Its deadline is the one of a
// Telegram handler (twice the upstream timeout), so an answer that comes
// close to the upstream timeout can still be read and delivered.
func (b *Bridge) runDetachedTelegramJob(jobID string, chatID int64, chatReq map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), b.tgUpdateTimeout())
	defer cancel()

	if m, _ := chatReq["model"].(string); m == "" {
		chatReq["model"] = b.tgPickModel(ctx)
	}

	payload, _ := json.Marshal(chatReq)
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	tgClient := newTelegramHTTPClient()
	if err != nil {
		b.tgAsyncReply(ctx, tgClient, chatID, jobID, trCtx(ctx, "telegram.async.request_error", "error", tgErrText(err)))
		return
	}
	upReq.Host = hostHeader
	upReq.Header.Set("Content-Type", "application/json")
	if tok := b.auth.Get(); tok != "" {
		upReq.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := b.httpClient.Do(upReq)
	if err != nil {
		b.tgAsyncReply(ctx, tgClient, chatID, jobID, trCtx(ctx, "telegram.async.device_error", "error", tgErrText(err)))
		return
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, tgMaxAsyncReplyBytes))
	if err != nil {
		b.tgAsyncReply(ctx, tgClient, chatID, jobID, trCtx(ctx, "telegram.async.read_error", "error", tgErrText(err)))
		return
	}
	if resp.StatusCode >= 400 {
		b.tgAsyncReply(ctx, tgClient, chatID, jobID, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))))
		return
	}

	b.tokens.RecordUsageFromBytes(raw)
	reply := extractChatContent(raw)
	if reply == "" {
		reply = trCtx(ctx, "telegram.async.empty_response")
	}
	b.tgAsyncReply(ctx, tgClient, chatID, jobID, reply)
}

func extractChatContent(raw []byte) string {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return ""
	}
	return parsed.Choices[0].Message.Content
}
