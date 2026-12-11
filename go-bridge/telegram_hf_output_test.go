package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramHFJobsNeverSendsPrivateFields(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"jobs":[{"model_id":"owner/model","status":"running","hf_token":"placeholder-credential"}]}`)
	}

	t.Cleanup(func() { tgServeLocalOverride = previous })
	sendTelegramText(bridge, capture, 7, 7, "/hf_jobs")
	if got := capture.texts(); !strings.Contains(got, "model_id=owner/model") || strings.Contains(got, "placeholder-credential") {
		t.Fatalf("unsafe or unexpected reply: %s", got)
	}
}

func TestTelegramHFJobsWorksWhenImportHandlersAreBusy(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramControlSlots(t, tgMaxControlHandlers)
	occupyTelegramHandlers(t)
	bridge, _, _ := newTelegramAdminBridge(t, "7")
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"jobs":[{"status":"running"}]}`)
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })
	fake := &tgControlFake{}
	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgTextUpdate(1, "/hf_jobs"))
	waitTelegramControlIdle(t)
	if got := fake.sent(); !strings.Contains(got, "status=running") || strings.Contains(got, "busy") {
		t.Fatalf("status command while import handlers were busy: %s", got)
	}
}
