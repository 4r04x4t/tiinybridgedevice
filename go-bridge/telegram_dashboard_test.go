package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// tgDashboardFake is a Telegram API double for the pinned dashboard. Each
// sendMessage creates a new message id; editReply decides how an edit ends.
type tgDashboardFake struct {
	mu        sync.Mutex
	lastID    int
	sends     int
	pins      int
	edits     int
	editedIDs []int
	editReply func() (int, string, error)
}

func (f *tgDashboardFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			MessageID int `json:"message_id"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case strings.HasSuffix(req.URL.Path, "/sendMessage"):
			f.sends++
			f.lastID += 100
			return telegramHTTPResponse(req, fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, f.lastID)), nil
		case strings.HasSuffix(req.URL.Path, "/pinChatMessage"):
			f.pins++
			return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
		case strings.HasSuffix(req.URL.Path, "/editMessageText"):
			f.edits++
			f.editedIDs = append(f.editedIDs, body.MessageID)
			if f.editReply != nil {
				status, reply, err := f.editReply()
				if err != nil {
					return nil, err
				}
				return telegramStatusResponse(req, status, reply), nil
			}
			return telegramHTTPResponse(req, fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, body.MessageID)), nil
		}
		return telegramStatusResponse(req, http.StatusNotFound, `{"ok":false,"description":"Not Found"}`), nil
	})}
}

func (f *tgDashboardFake) counts() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprintf("sends=%d pins=%d edits=%d", f.sends, f.pins, f.edits)
}

// useTelegramDashboardState gives the test an empty dashboard state in its
// own private state directory.
func useTelegramDashboardState(t *testing.T) string {
	t.Helper()
	previousDir := bridgePrivateStateDir
	bridgePrivateStateDir = filepath.Join(t.TempDir(), "state")
	restartTelegramDashboards()
	t.Cleanup(func() {
		bridgePrivateStateDir = previousDir
		tgDashboardMu.Lock()
		tgDashboards = map[int64]tgDashboardState{}
		tgDashboardsLoaded = true // other tests start empty, not from a file
		tgDashboardMu.Unlock()
	})
	return bridgePrivateStateDir
}

// restartTelegramDashboards forgets the in-memory state, as a restart of the
// bridge does.
func restartTelegramDashboards() {
	tgDashboardMu.Lock()
	tgDashboards = map[int64]tgDashboardState{}
	tgDashboardsLoaded = false
	tgDashboardMu.Unlock()
}

func upsertTelegramDashboard(t *testing.T, bridge *Bridge, fake *tgDashboardFake, text string) error {
	t.Helper()
	return bridge.tgUpsertDashboard(context.Background(), fake.client(), 42, text)
}

func TestTelegramDashboardSurvivesARestart(t *testing.T) {
	stateDir := useTelegramDashboardState(t)
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "42"})
	fake := &tgDashboardFake{}
	if err := upsertTelegramDashboard(t, bridge, fake, "status one"); err != nil {
		t.Fatal(err)
	}

	restartTelegramDashboards()
	if err := upsertTelegramDashboard(t, bridge, fake, "status two"); err != nil {
		t.Fatal(err)
	}

	if fake.counts() != "sends=1 pins=1 edits=1" || fake.editedIDs[0] != 100 {
		t.Fatalf("after a restart: %s edited=%v, want the pinned message 100 edited in place", fake.counts(), fake.editedIDs)
	}
	info, err := os.Stat(filepath.Join(stateDir, tgDashboardStateFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("dashboard state file: %v, mode %v", err, info)
	}
}

func TestTelegramDashboardUnchangedAfterARestartIsNotRecreated(t *testing.T) {
	useTelegramDashboardState(t)
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "42"})
	fake := &tgDashboardFake{}
	if err := upsertTelegramDashboard(t, bridge, fake, "same status"); err != nil {
		t.Fatal(err)
	}
	fake.editReply = func() (int, string, error) {
		return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message"}`, nil
	}

	restartTelegramDashboards()
	for i := 0; i < 2; i++ {
		if err := upsertTelegramDashboard(t, bridge, fake, "same status"); err != nil {
			t.Fatalf("an unchanged dashboard was reported as an error: %v", err)
		}
	}

	if fake.counts() != "sends=1 pins=1 edits=1" {
		t.Fatalf("unchanged dashboard after a restart: %s, want one edit attempt and no new message", fake.counts())
	}
}

func TestTelegramDashboardKeepsItsMessageOnTransientErrors(t *testing.T) {
	failures := map[string]func() (int, string, error){
		"network error": func() (int, string, error) { return 0, "", errors.New("connection reset by peer") },
		"HTTP 500": func() (int, string, error) {
			return http.StatusInternalServerError, `{"ok":false,"description":"Internal Server Error"}`, nil
		},
		"HTTP 429": func() (int, string, error) {
			return http.StatusTooManyRequests, `{"ok":false,"description":"Too Many Requests: retry after 9","parameters":{"retry_after":9}}`, nil
		},
		"not JSON": func() (int, string, error) { return http.StatusBadGateway, "<html>bad gateway</html>", nil },
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			useTelegramDashboardState(t)
			bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "42"})
			fake := &tgDashboardFake{}
			if err := upsertTelegramDashboard(t, bridge, fake, "status one"); err != nil {
				t.Fatal(err)
			}

			fake.editReply = failure
			if err := upsertTelegramDashboard(t, bridge, fake, "status two"); err == nil {
				t.Fatalf("a failed edit was not reported")
			}
			fake.editReply = nil
			if err := upsertTelegramDashboard(t, bridge, fake, "status three"); err != nil {
				t.Fatal(err)
			}

			if fake.counts() != "sends=1 pins=1 edits=2" || fake.editedIDs[1] != 100 {
				t.Fatalf("after a transient error: %s edited=%v, want the same message edited again", fake.counts(), fake.editedIDs)
			}
		})
	}
}

func TestTelegramDashboardIsRecreatedOnlyWhenTheMessageIsGone(t *testing.T) {
	gone := []string{"Bad Request: message to edit not found", "Bad Request: MESSAGE_ID_INVALID", "Bad Request: message can't be edited"}
	for _, description := range gone {
		t.Run(description, func(t *testing.T) {
			useTelegramDashboardState(t)
			bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "42"})
			fake := &tgDashboardFake{}
			if err := upsertTelegramDashboard(t, bridge, fake, "status one"); err != nil {
				t.Fatal(err)
			}

			fake.editReply = func() (int, string, error) {
				return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"` + description + `"}`, nil
			}
			if err := upsertTelegramDashboard(t, bridge, fake, "status two"); err != nil {
				t.Fatal(err)
			}
			fake.editReply = nil
			restartTelegramDashboards()
			if err := upsertTelegramDashboard(t, bridge, fake, "status three"); err != nil {
				t.Fatal(err)
			}

			if fake.counts() != "sends=2 pins=2 edits=2" || fake.editedIDs[1] != 200 {
				t.Fatalf("after the message was deleted: %s edited=%v, want one new pinned message (200) that survives a restart", fake.counts(), fake.editedIDs)
			}
		})
	}
}

func TestTelegramDashboardStateFileIsBounded(t *testing.T) {
	stateDir := useTelegramDashboardState(t)
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	entries := make([]string, 0, 200)
	for i := 1; i <= 200; i++ {
		entries = append(entries, fmt.Sprintf(`"%d":%d`, i, i))
	}
	if err := os.WriteFile(filepath.Join(stateDir, tgDashboardStateFile), []byte("{"+strings.Join(entries, ",")+"}"), 0600); err != nil {
		t.Fatal(err)
	}

	_, _ = dashboardState(1)

	tgDashboardMu.Lock()
	loaded := len(tgDashboards)
	tgDashboardMu.Unlock()
	if loaded == 0 || loaded > tgMaxDashboards {
		t.Fatalf("loaded %d dashboards from the state file, want between 1 and %d", loaded, tgMaxDashboards)
	}
}
