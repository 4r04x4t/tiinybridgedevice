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

func TestTelegramLogsFilterIsEscaped(t *testing.T) {
	_, _ = globalLogBuf.Write([]byte("logfilter-probe one: probe&level=debug is plain text here\n"))
	_, _ = globalLogBuf.Write([]byte("logfilter-probe two: rate 100%zz of #7 done\n"))
	_, _ = globalLogBuf.Write([]byte("logfilter-probe three: unrelated line\n"))
	cases := map[string]string{
		"probe&level=debug": "logfilter-probe one",
		"100%zz of #7":      "logfilter-probe two",
	}
	for filter, wantLine := range cases {
		t.Run(filter, func(t *testing.T) {
			bridge, _ := newTelegramLocalBridge(t, Config{})
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, "/logs "+filter)

			if !strings.Contains(capture.all(), wantLine) {
				t.Fatalf("/logs %s did not find its line: %s", filter, capture.all())
			}
			if strings.Contains(capture.all(), "logfilter-probe three") {
				t.Fatalf("/logs %s was not filtered by the whole text: %s", filter, capture.all())
			}
		})
	}
}
