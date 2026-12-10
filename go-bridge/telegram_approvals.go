package main

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

type tgApprovalView struct {
	ID        string `json:"id"`
	ChatID    int64  `json:"chat_id"`
	Command   string `json:"command"`
	ExpiresAt string `json:"expires_at"`
}

func (b *Bridge) handleRouterTelegramApprovals(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/router/telegram/approvals")
	id := strings.Trim(rest, "/")
	if r.Method == http.MethodGet && id == "" {
		writeJSON(w, http.StatusOK, map[string]any{"approvals": listTGApprovals()})
		return
	}
	if r.Method != http.MethodPost || id == "" {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	var request struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&request); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid approval JSON")
		return
	}
	switch strings.ToLower(strings.TrimSpace(request.Action)) {
	case "approve":
		pending, ok := takeTGApproval(id)
		if !ok {
			writeOpenAIError(w, http.StatusGone, "invalid_request_error", "approval_expired", "approval expired or invalid")
			return
		}
		b.tgExecuteConfirmed(r.Context(), b.httpClient, pending.ChatID, pending.Command)
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "approved"})
	case "reject":
		pending, ok := takeTGApproval(id)
		if !ok {
			writeOpenAIError(w, http.StatusGone, "invalid_request_error", "approval_expired", "approval expired or invalid")
			return
		}
		b.tgSendMessage(r.Context(), b.httpClient, pending.ChatID, trCtx(r.Context(), "telegram.confirm.canceled"))
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "rejected"})
	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_action", "action must be approve or reject")
	}
}

func listTGApprovals() []tgApprovalView {
	now := time.Now()
	tgConfirmMu.Lock()
	defer tgConfirmMu.Unlock()
	approvals := make([]tgApprovalView, 0, len(tgConfirmStore))
	for id, pending := range tgConfirmStore {
		if now.After(pending.ExpiresAt) {
			delete(tgConfirmStore, id)
			continue
		}
		approvals = append(approvals, tgApprovalView{
			ID:        id,
			ChatID:    pending.ChatID,
			Command:   pending.Command,
			ExpiresAt: pending.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(approvals, func(i, j int) bool { return approvals[i].ExpiresAt < approvals[j].ExpiresAt })
	return approvals
}

func takeTGApproval(id string) (pendingConfirm, bool) {
	tgConfirmMu.Lock()
	defer tgConfirmMu.Unlock()
	pending, ok := tgConfirmStore[id]
	if !ok {
		return pendingConfirm{}, false
	}
	delete(tgConfirmStore, id)
	if time.Now().After(pending.ExpiresAt) {
		return pendingConfirm{}, false
	}
	return pending, true
}
