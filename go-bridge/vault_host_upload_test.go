package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const vaultHostTestCap = 1 << 20

// vaultHostUpstream is a fake device that counts the body bytes it receives.
func vaultHostUpstream(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var received atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		received.Store(n)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(server.Close)
	return server, &received
}

func vaultHostTestBridge(t *testing.T, upstream *httptest.Server, token string) *Bridge {
	t.Helper()
	return newRouteTestBridge(t, Config{
		DeviceIP:     strings.TrimPrefix(upstream.URL, "http://"),
		MaxBodyBytes: vaultHostTestCap,
		BridgeToken:  token,
	})
}

// countingReader counts the bytes the bridge pulls from a client body.
type countingReader struct {
	r    io.Reader
	read atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// A Vault upload sent through the vault.*/kb.* Host subdomain streams to the
// device like /manage/vault/*: past the body cap and never read into RAM,
// with a declared length and chunked.
func TestVaultHostUploadStreamsPastBodyCap(t *testing.T) {
	size := 2 * vaultHostTestCap
	for _, host := range []string{"vault.tiiny.local:11435", "kb.lan"} {
		for _, chunked := range []bool{false, true} {
			upstream, received := vaultHostUpstream(t)
			bridge := vaultHostTestBridge(t, upstream, "")
			reads := countProxyBodyReads(t)
			req := lanTestRequest(http.MethodPost, "/kb/upload", bytes.NewReader(bytes.Repeat([]byte("v"), size)))
			req.Host = host
			req.Header.Set("Content-Type", "application/octet-stream")
			if chunked {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s chunked=%v: status = %d: %s", host, chunked, rec.Code, rec.Body.String())
			}
			if got := received.Load(); got != int64(size) {
				t.Errorf("%s chunked=%v: upstream got %d bytes, want %d", host, chunked, got, size)
			}
			if *reads != 0 {
				t.Errorf("%s chunked=%v: body was read into memory %d times", host, chunked, *reads)
			}
		}
	}
}

// The Vault Host label does not lift the cap on bridge routes that run before
// the Host dispatch: their bodies stay bounded whatever the Host says.
func TestVaultHostKeepsBodyCapOnBridgeRoutes(t *testing.T) {
	for _, path := range []string{"/router/telegram", "/mcp"} {
		upstream, _ := vaultHostUpstream(t)
		bridge := vaultHostTestBridge(t, upstream, "")
		// A JSON string that never ends keeps a decoder reading.
		long := io.MultiReader(strings.NewReader(`{"text":"`), bytes.NewReader(bytes.Repeat([]byte("x"), 6*vaultHostTestCap)))
		body := &countingReader{r: long}
		req := lanTestRequest(http.MethodPost, path, body)
		req.Host = "vault.lan"
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code >= 200 && rec.Code < 300 {
			t.Errorf("%s: status = %d, want an error for an oversized body", path, rec.Code)
		}
		if got := body.read.Load(); got > vaultHostTestCap+1 {
			t.Errorf("%s: bridge read %d body bytes, cap is %d", path, got, vaultHostTestCap)
		}
	}
}

// A Vault Host request whose declared size is over the cap is not refused
// with an early 413 before authentication: without a token it gets 401, as
// /manage/vault/* does.
func TestVaultHostOversizedUploadNeedsAuthFirst(t *testing.T) {
	upstream, received := vaultHostUpstream(t)
	bridge := vaultHostTestBridge(t, upstream, "test-admin-token")
	req := lanTestRequest(http.MethodPost, "/kb/upload", bytes.NewReader(bytes.Repeat([]byte("v"), 2*vaultHostTestCap)))
	req.Host = "vault.tiiny.local"
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "")
	if received.Load() != 0 {
		t.Errorf("upstream got %d bytes from an unauthenticated request", received.Load())
	}
}

// A body that something has already started to read keeps its cap: lifting
// it then could no longer bound what was read.
func TestUncapStreamedUploadKeepsCapOnceRead(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/kb/upload", strings.NewReader(strings.Repeat("a", 64)))
	capRequestBody(httptest.NewRecorder(), req, 8)
	if _, err := req.Body.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	req = uncapStreamedUpload(req)
	if _, err := io.ReadAll(req.Body); err == nil {
		t.Fatal("read past the cap after uncap of a body already read")
	}
	if !streamsUploadByContext(req) {
		t.Error("request is not marked as a streamed upload")
	}

	fresh := httptest.NewRequest(http.MethodPost, "/kb/upload", strings.NewReader(strings.Repeat("a", 64)))
	capRequestBody(httptest.NewRecorder(), fresh, 8)
	fresh = uncapStreamedUpload(fresh)
	if raw, err := io.ReadAll(fresh.Body); err != nil || len(raw) != 64 {
		t.Fatalf("uncapped fresh body: %d bytes, err %v", len(raw), err)
	}
}
