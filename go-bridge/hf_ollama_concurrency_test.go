package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"
)

// fakeOpenWebUI keeps one account password and only changes it when the
// caller presents the current one, like the real service.
type fakeOpenWebUI struct {
	mu       sync.Mutex
	password string
	updates  int
	rejected int
}

func (f *fakeOpenWebUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]string
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/v1/auths/signin":
		if body["password"] != f.password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		time.Sleep(5 * time.Millisecond)
		_, _ = w.Write([]byte(`{"token":"session"}`))
	case "/api/v1/auths/update/password":
		if body["password"] != f.password {
			f.rejected++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.password = body["new_password"]
		f.updates++
		_, _ = w.Write([]byte(`{}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func TestOpenWebUIFirstUseRotatesOnceUnderConcurrency(t *testing.T) {
	originalDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = originalDir })

	fake := &fakeOpenWebUI{password: "bootstrap-password"}
	server := httptest.NewServer(fake)
	defer server.Close()
	base, _ := url.Parse(server.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:                   base.Host,
		OpenWebUIBootstrapEmail:    "bootstrap@example.invalid",
		OpenWebUIBootstrapPassword: "bootstrap-password",
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = bridge.openWebUIToken(context.Background(), base)
		}()
	}
	wg.Wait()

	fake.mu.Lock()
	current, updates, rejected := fake.password, fake.updates, fake.rejected
	fake.mu.Unlock()
	if updates != 1 || rejected != 0 {
		t.Fatalf("password updates = %d, rejected = %d; want exactly one rotation", updates, rejected)
	}
	raw, err := os.ReadFile(openWebUICredFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["password"] != current {
		t.Fatalf("credential file does not hold the password OpenWebUI now expects: the bridge would be locked out after a restart")
	}
}
