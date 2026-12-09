package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramApprovalsListAndReject(t *testing.T) {
	tgConfirmMu.Lock()
	tgConfirmStore["approval_test"] = pendingConfirm{
		ChatID:    42,
		Command:   "/power off",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	tgConfirmMu.Unlock()
	t.Cleanup(func() {
		tgConfirmMu.Lock()
		delete(tgConfirmStore, "approval_test")
		tgConfirmMu.Unlock()
	})
	bridge := &Bridge{}

	listRec := httptest.NewRecorder()
	bridge.handleRouterTelegramApprovals(listRec, httptest.NewRequest(http.MethodGet, "/router/telegram/approvals", nil))
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "/power off") {
		t.Fatalf("list = %d %s", listRec.Code, listRec.Body.String())
	}

	rejectRec := httptest.NewRecorder()
	bridge.handleRouterTelegramApprovals(rejectRec, httptest.NewRequest(
		http.MethodPost,
		"/router/telegram/approvals/approval_test",
		strings.NewReader(`{"action":"reject"}`),
	))
	if rejectRec.Code != http.StatusOK || !strings.Contains(rejectRec.Body.String(), `"rejected"`) {
		t.Fatalf("reject = %d %s", rejectRec.Code, rejectRec.Body.String())
	}
	tgConfirmMu.Lock()
	_, exists := tgConfirmStore["approval_test"]
	tgConfirmMu.Unlock()
	if exists {
		t.Fatal("rejected approval remains pending")
	}
}
