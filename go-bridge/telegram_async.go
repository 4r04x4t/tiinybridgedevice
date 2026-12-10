package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (b *Bridge) handleAsyncTelegramInference(w http.ResponseWriter, r *http.Request, isResponses bool) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Tiiny-Telegram-Chat-ID")), 10, 64)
	if err != nil || chatID == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_header","message":"Invalid X-Tiiny-Telegram-Chat-ID header"}`)))
		return
	}
	if b.cfg.TGToken == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"telegram_unconfigured","message":"Telegram bot token is not configured"}`)))
		return
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if !allowed[chatID] {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(normalizeErrorBytes(http.StatusForbidden, []byte(`{"error":"forbidden","message":"Telegram chat_id is not whitelisted"}`)))
		return
	}

	var reqMap map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&reqMap); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte("Invalid JSON: "+err.Error())))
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

func (b *Bridge) runDetachedTelegramJob(jobID string, chatID int64, chatReq map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), b.cfg.Timeout)
	defer cancel()

	if m, _ := chatReq["model"].(string); m == "" {
		chatReq["model"] = b.tgPickModel(ctx)
	}

	payload, _ := json.Marshal(chatReq)
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	tgClient := &http.Client{Timeout: 45 * time.Second}
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s]\n%s", jobID, trCtx(ctx, "telegram.async.request_error", "error", tgErrText(err))))
		return
	}
	upReq.Host = hostHeader
	upReq.Header.Set("Content-Type", "application/json")
	if tok := b.auth.Get(); tok != "" {
		upReq.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := b.httpClient.Do(upReq)
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s]\n%s", jobID, trCtx(ctx, "telegram.async.device_error", "error", tgErrText(err))))
		return
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s]\n%s", jobID, trCtx(ctx, "telegram.async.read_error", "error", tgErrText(err))))
		return
	}
	if resp.StatusCode >= 400 {
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s]\nHTTP %d: %s", jobID, resp.StatusCode, strings.TrimSpace(string(raw))))
		return
	}

	b.tokens.RecordUsageFromBytes(raw)
	reply := extractChatContent(raw)
	if reply == "" {
		reply = trCtx(ctx, "telegram.async.empty_response")
	}
	b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s]\n%s", jobID, reply))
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
