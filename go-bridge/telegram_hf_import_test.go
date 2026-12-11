package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramNativeHFImportCommands(t *testing.T) {
	cases := []struct {
		command string
		call    string
	}{
		{"/hf_jobs", "bridge GET /router/hf/import/jobs"},
		{"/hf_toolkits", "bridge GET /router/hf/import/toolkits"},
		{"/hf_files owner/model", "bridge GET /router/hf/files?repo=owner%2Fmodel"},
		{"/hf_inspect owner/model", `bridge POST /router/hf/import/inspect {"hf_url":"https://huggingface.co/owner/model"}`},
		{"/hf_import owner/model toolkit=tool model=local-id", `bridge POST /router/hf/import {"hf_url":"https://huggingface.co/owner/model","requested_model_id":"local-id","toolkit_id":"tool"}`},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			bridge, fake, _ := newTGCommandBridge(t)
			reply, handled := bridge.handleTGAdminCommand(context.Background(), tc.command)
			_, calls := fake.Take()
			if !handled || reply == "" {
				t.Fatalf("handled=%v reply=%q", handled, reply)
			}
			assertCalls(t, calls, []string{tc.call})
		})
	}
}

func TestTelegramNativeHFImportRejectsInvalidArguments(t *testing.T) {
	for _, command := range []string{
		"/hf_import owner/model?bad=value",
		"/hf_import owner/model secret=value",
		"/hf_import owner/model toolkit=a toolkit=b",
		"/hf_inspect owner/model model=",
		"/hf_files ../model",
	} {
		t.Run(command, func(t *testing.T) {
			bridge, fake, _ := newTGCommandBridge(t)
			reply, handled := bridge.handleTGAdminCommand(context.Background(), command)
			_, calls := fake.Take()
			if !handled || !strings.Contains(reply, "Usage:") || len(calls) != 0 {
				t.Fatalf("handled=%v reply=%q calls=%q", handled, reply, calls)
			}
		})
	}
}

func TestTelegramNativeHFImportUsesTheImportFacade(t *testing.T) {
	bridge, _, _ := newTGCommandBridge(t)
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(b *Bridge, w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		if _, ok := b.decodeHFImportBody(rec, r); !ok {
			t.Errorf("import facade rejected the request: %s", rec.Body.String())
		}
		_, _ = w.Write([]byte(`{"status":"started"}`))
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })
	reply, handled := bridge.handleTGAdminCommand(context.Background(), "/hf_import owner/model toolkit=tool")
	if !handled || !strings.Contains(reply, "started") || !strings.Contains(reply, "/hf_jobs") {
		t.Fatalf("handled=%v reply=%q", handled, reply)
	}
}

func TestTelegramNativeHFImportHasLongDeadline(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGAllowedUsers: "7", Timeout: time.Minute, HFTimeout: 15 * time.Minute})
	for _, command := range []string{"/hf_import owner/model", "/hf_inspect owner/model"} {
		job, ok := bridge.tgUpdateJob(tgTextUpdate(7, command))
		if !ok || bridge.tgHandlerTimeout(job) < 15*time.Minute+tgReplyBudget {
			t.Fatalf("%s: allowed=%v timeout=%s", command, ok, bridge.tgHandlerTimeout(job))
		}
	}
	status, ok := bridge.tgUpdateJob(tgTextUpdate(7, "/hf_jobs"))
	if !ok || !status.control {
		t.Fatal("import status must retain a control slot while imports run")
	}
}

func TestTelegramNativeHFImportNotifiesBeforeRequest(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, _ *http.Request) {
		if !strings.Contains(capture.texts(), "Starting native import") {
			t.Error("the bot did not notify the user before starting")
		}
		_, _ = w.Write([]byte(`{"status":"started"}`))
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })
	sendTelegramText(bridge, capture, 7, 7, "/hf_import owner/model")
	if got := capture.texts(); !strings.Contains(got, "started") || !strings.Contains(got, "/hf_jobs") {
		t.Fatalf("unexpected import reply: %s", got)
	}
}

func TestTelegramNativeHFImportRelaysDeviceEvents(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			HFURL   string `json:"hf_url"`
			Toolkit string `json:"toolkit_id"`
		}
		if r.URL.Path != "/api/v1/models/import" || json.NewDecoder(r.Body).Decode(&payload) != nil ||
			payload.HFURL != "https://huggingface.co/owner/model" || payload.Toolkit != "tool" {
			t.Errorf("unexpected import path or payload: %s %+v", r.URL.Path, payload)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: progress\ndata: {\"status\":\"started\"}\n\n"))
	}))
	t.Cleanup(device.Close)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: strings.TrimPrefix(device.URL, "http://"), TGToken: "test-bot-token", TGAllowedUsers: "7",
	})
	capture := &telegramCapture{}
	sendTelegramText(bridge, capture, 7, 7, "/hf_import owner/model toolkit=tool")
	if got := capture.texts(); !strings.Contains(got, "status=started") || !strings.Contains(got, "/hf_jobs") {
		t.Fatalf("unexpected import event reply: %s", got)
	}
}

func TestTelegramHFImportStatusOmitsPrivateFields(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"jobs":[{"model_id":"owner/model","status":"running","hf_token":"placeholder-credential"}]}`, "model_id=owner/model"},
		{"data: {\"status\":\"running\",\"password\":\"placeholder-credential\"}\n\n", "status=running"},
		{`{"error":{"code":"import_failed","message":"placeholder-credential"}}`, "import_failed"},
		{`{"jobs":[{"token":"placeholder-credential"}]}`, "unavailable"},
		{`{"jobs":[]}`, "No entries."},
	}
	for _, tc := range cases {
		got := tgFormatHFStatus(context.Background(), tc.raw)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "placeholder-credential") {
			t.Errorf("unsafe or unexpected reply: %q", got)
		}
	}
}

func TestTelegramHFImportStatusIsBounded(t *testing.T) {
	raw := `{"jobs":[` + strings.Repeat(`{"status":"running"},`, tgMaxHFStatusEntries) + `{"status":"running"}]}`
	got := tgFormatHFStatus(context.Background(), raw)
	if count := strings.Count(got, "status=running"); count != tgMaxHFStatusEntries {
		t.Fatalf("got %d entries, want %d", count, tgMaxHFStatusEntries)
	}
}
