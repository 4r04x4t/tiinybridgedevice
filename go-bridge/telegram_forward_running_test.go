package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTelegramForwardBridge has one stored forwarded text for chat 7 and a
// device whose chat completion waits for release.
func newTelegramForwardBridge(t *testing.T) (bridge *Bridge, started *atomic.Int32, release chan struct{}) {
	t.Helper()
	started, release = &atomic.Int32{}, make(chan struct{})
	device := tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/chat/completions": func(req *http.Request) (*http.Response, error) {
			started.Add(1)
			select {
			case <-release:
				return telegramHTTPResponse(req, `{"choices":[{"message":{"content":"the summary"}}]}`), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		},
	})
	bridge = newTelegramMediaBridge(t, device)
	forgetTelegramChats(t, 7)
	tgForwardMu.Lock()
	tgForwardItems = map[string]tgForwardItem{
		"item1": {ChatID: 7, Kind: "text", Text: "a long forwarded text", ExpiresAt: time.Now().Add(time.Minute)},
	}
	tgForwardMu.Unlock()
	t.Cleanup(func() {
		tgForwardMu.Lock()
		tgForwardItems = map[string]tgForwardItem{}
		tgForwardMu.Unlock()
	})
	return bridge, started, release
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Pressing "Summarize" again while the first action is still waiting must not
// start another one.
func TestTelegramForwardActionRunsOncePerItem(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramControlSlots(t, tgMaxControlHandlers)
	bridge, started, release := newTelegramForwardBridge(t)
	fake := &tgControlFake{}
	press := func(id int64) {
		bridge.tgDispatchUpdate(context.Background(), fake.client(), tgButtonUpdate(id, "proc:item1:summary"))
	}

	press(1)
	waitFor(t, "the first action to reach the model", func() bool { return started.Load() == 1 })
	press(2)
	press(3)
	waitFor(t, "the answers to the repeated presses", func() bool {
		return strings.Count(fake.sent(), "answerCallbackQuery: This forwarded item is already being processed") == 2
	})
	// A handler answers first and gives its slot back a moment later.
	waitFor(t, "the repeated presses to give their slots back", func() bool { return len(tgUpdateSlots) == 1 })
	close(release)
	waitTelegramHandlersIdle(t)

	if got := fake.sent(); strings.Count(got, "sendMessage: the summary") != 1 || started.Load() != 1 {
		t.Fatalf("model calls = %d, bot sent:\n%s", started.Load(), got)
	}
	// Once the action has ended, the item can be processed again.
	press(4)
	waitTelegramHandlersIdle(t)
	if got := fake.sent(); strings.Count(got, "sendMessage: the summary") != 2 {
		t.Fatalf("a later press on the finished item was not processed:\n%s", got)
	}
}

// A forward action runs inference, so it needs an ordinary handler slot like
// a chat message does.
func TestTelegramForwardActionRunsUnderTheHandlerAllowance(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramControlSlots(t, tgMaxControlHandlers)
	occupyTelegramHandlers(t)
	bridge, started, _ := newTelegramForwardBridge(t)
	fake := &tgControlFake{}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgButtonUpdate(1, "proc:item1:summary"))
	waitTelegramControlIdle(t)

	if got := fake.sent(); !strings.Contains(got, "answerCallbackQuery: The bot is busy") || started.Load() != 0 {
		t.Fatalf("with every handler taken a forward action got %q and started %d model calls", got, started.Load())
	}
}

func TestTelegramForwardItemClaims(t *testing.T) {
	newTelegramForwardBridge(t)
	if _, found, _ := claimTGForwardItem("item1", 8); found {
		t.Fatalf("another chat claimed the item")
	}
	if _, found, busy := claimTGForwardItem("item1", 7); !found || busy {
		t.Fatalf("first claim: found=%v busy=%v", found, busy)
	}
	if _, found, busy := claimTGForwardItem("item1", 7); !found || !busy {
		t.Fatalf("second claim: found=%v busy=%v", found, busy)
	}
	releaseTGForwardItem("item1")
	if _, found, busy := claimTGForwardItem("item1", 7); !found || busy {
		t.Fatalf("claim after release: found=%v busy=%v", found, busy)
	}
	if hungarian := tr("hu", "telegram.forward.already_running"); hungarian == tr("en", "telegram.forward.already_running") {
		t.Fatalf("the already-running text has no Hungarian translation")
	}
}

// A panic inside an action must not leave the press unanswered or the item
// claimed for good.
func TestTelegramForwardActionPanicIsReportedAndReleasesTheItem(t *testing.T) {
	bridge, _, _ := newTelegramForwardBridge(t)
	tgForwardMu.Lock()
	tgForwardItems["photo1"] = tgForwardItem{ChatID: 7, Kind: "photo", FileID: "file-1", ExpiresAt: time.Now().Add(time.Minute)}
	tgForwardMu.Unlock()
	fake := &tgControlFake{}
	inner := fake.client()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/getFile") {
			panic("simulated defect in a forward action")
		}
		return inner.Transport.RoundTrip(req)
	})}
	handled := make(chan struct{})
	bridge.goSafe("test-forward-panic", func() {
		defer close(handled)
		bridge.handleTGForwardCallback(context.Background(), client, "cb", 7, "proc:photo1:summary")
	})
	<-handled

	if got := fake.sent(); !strings.Contains(got, "sendMessage: Process failed after internal error: simulated defect") {
		t.Fatalf("the user was not told about the failure: %q", got)
	}
	if _, found, busy := claimTGForwardItem("photo1", 7); !found || busy {
		t.Fatalf("the item stayed claimed after the panic: found=%v busy=%v", found, busy)
	}
}
