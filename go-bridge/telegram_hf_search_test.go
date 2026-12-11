package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramHFSearchUsesTheBridgeCatalogue(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	calls := 0
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/router/hf/search" || r.URL.Query().Get("q") != "qwen & gguf" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		_, _ = io.WriteString(w, `{"models":[{"id":"owner/model","pipeline_tag":"text-generation"},{"id":"owner/other","pipeline_tag":null}]}`)
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })

	sendTelegramText(bridge, capture, 7, 7, "/hf_search qwen & gguf")
	if got := capture.texts(); !strings.Contains(got, "owner/model (text-generation)") || !strings.Contains(got, "owner/other") {
		t.Fatalf("unexpected search reply: %s", got)
	}
	if calls != 1 {
		t.Fatalf("search made %d calls, want 1", calls)
	}
}

func TestTelegramHFSearchRequiresPrivateAdminChat(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	calls := 0
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(*Bridge, http.ResponseWriter, *http.Request) { calls++ }
	t.Cleanup(func() { tgServeLocalOverride = previous })
	sendTelegramText(bridge, capture, 8, 8, "/hf_search model")
	sendTelegramText(bridge, capture, 7, -1000555, "/hf_search model")
	if calls != 0 || strings.Count(capture.texts(), "only for bot admins") != 2 {
		t.Fatalf("unauthorized search: calls=%d, reply=%s", calls, capture.texts())
	}
}

func TestTelegramHFSearchShowsEmptyAndErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", `{"models":[]}`, "No Hugging Face models found."},
		{"upstream error", `{"error":{"message":"offline","type":"invalid_request_error","code":"offline_mode"}}`, "offline_mode"},
		{"missing models", `{"query":"model"}`, "Invalid Hugging Face search response."},
		{"invalid JSON", `{"models":[`, "Error:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tgFormatHFSearch(context.Background(), tc.raw)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("reply = %q, want %q", got, tc.want)
			}
		})
	}
}
