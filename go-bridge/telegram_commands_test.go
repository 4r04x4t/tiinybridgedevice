package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTelegramVaultQuestionIsARealQueryString(t *testing.T) {
	const question = "what is a&b = c? #1 100%"
	var path, rawQuery, host string
	bridge := newTelegramMediaBridge(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		path, rawQuery, host = req.URL.Path, req.URL.RawQuery, req.Host
		if req.URL.Path == "/kb/query" {
			return telegramHTTPResponse(req, `{"answer":"forty-two"}`), nil
		}
		return telegramStatusResponse(req, http.StatusNotFound, `{"detail":"Not Found"}`), nil
	})})
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "/vault "+question)

	if path != "/kb/query" || host != "kb.tiiny.local" {
		t.Fatalf("the Vault was asked at %q (host %q), want /kb/query with a query string", path, host)
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil || values.Get("question") != question || len(values) != 1 {
		t.Fatalf("query = %q, want only question=%q", rawQuery, question)
	}
	if !strings.Contains(capture.all(), "forty-two") {
		t.Fatalf("the answer did not reach the chat: %s", capture.all())
	}
}

func TestTelegramVaultWithoutAQuestionShowsUsage(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgMediaDevice(nil))
	if reply := bridge.tgVaultQuery(context.Background(), ""); !strings.Contains(reply, "/vault <question>") {
		t.Fatalf("reply = %q", reply)
	}
}
