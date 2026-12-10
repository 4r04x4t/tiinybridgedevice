package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// The WebUI page and the PWA files answer GET and HEAD (the kiosk view and
// uptime checks send HEAD), and refuse other methods with 405, an Allow
// header and the OpenAI error shape (AGENTS.md invariant 5). HEAD on / used
// to get a bare 405, and POST /sw.js answered 200 with the script.
func TestWebUIAndPWARoutesAnswerGetAndHeadOnly(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	server := httptest.NewServer(bridge)
	t.Cleanup(server.Close)

	for _, path := range []string{"/", "/ui", "/manifest.json", "/sw.js"} {
		get := webUIMethodRequest(t, http.MethodGet, server.URL+path)
		if get.StatusCode != http.StatusOK || len(get.body) == 0 {
			t.Fatalf("GET %s = %d with %d bytes", path, get.StatusCode, len(get.body))
		}
		head := webUIMethodRequest(t, http.MethodHead, server.URL+path)
		if head.StatusCode != http.StatusOK || len(head.body) != 0 {
			t.Errorf("HEAD %s = %d with %d body bytes, want 200 and no body", path, head.StatusCode, len(head.body))
		}
		if head.Header.Get("Content-Type") != get.Header.Get("Content-Type") {
			t.Errorf("HEAD %s Content-Type = %q, GET has %q", path, head.Header.Get("Content-Type"), get.Header.Get("Content-Type"))
		}
		if length := head.Header.Get("Content-Length"); length != "" && length != strconv.Itoa(len(get.body)) {
			t.Errorf("HEAD %s Content-Length = %s, GET body is %d bytes", path, length, len(get.body))
		}
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			reply := webUIMethodRequest(t, method, server.URL+path)
			if reply.StatusCode != http.StatusMethodNotAllowed || reply.Header.Get("Allow") != "GET, HEAD" {
				t.Errorf("%s %s = %d Allow=%q, want 405 with Allow: GET, HEAD", method, path, reply.StatusCode, reply.Header.Get("Allow"))
				continue
			}
			assertOpenAIErrorBody(t, reply.body, "method_not_allowed")
		}
	}
}

type webUIMethodReply struct {
	*http.Response
	body []byte
}

func webUIMethodRequest(t *testing.T, method, target string) webUIMethodReply {
	t.Helper()
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return webUIMethodReply{Response: resp, body: body}
}
