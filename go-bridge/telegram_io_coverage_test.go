package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTelegramDeviceAndMediaFlows(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: "127.0.0.1:1",
		TGToken:  "telegram-token",
		TGModel:  "chat-model",
		Timeout:  time.Second,
	})
	bridge.httpClient = telegramDeviceTestClient()
	var sentPhotos, sentAudio atomic.Int32
	tgClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/getFile"):
			return telegramHTTPResponse(req, `{"ok":true,"result":{"file_path":"documents/item.txt"}}`), nil
		case strings.Contains(req.URL.Path, "/file/bot"):
			return telegramHTTPResponse(req, "file-bytes"), nil
		case strings.HasSuffix(req.URL.Path, "/sendPhoto"):
			sentPhotos.Add(1)
		case strings.HasSuffix(req.URL.Path, "/sendAudio"):
			sentAudio.Add(1)
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":9}}`), nil
	})}

	if reply := bridge.tgControlModel(context.Background(), "chat-model", "start"); !strings.Contains(reply, "HTTP 200") {
		t.Fatalf("control reply = %q", reply)
	}
	if reply := bridge.tgChat(context.Background(), "hello"); reply != "reply" {
		t.Fatalf("chat reply = %q", reply)
	}
	if reply := bridge.tgInterruptAll(context.Background()); !strings.Contains(reply, "interrupt_all") {
		t.Fatalf("interrupt reply = %q", reply)
	}
	raw, err := bridge.tgDownloadFile(context.Background(), tgClient, "file-id")
	if err != nil || string(raw) != "file-bytes" {
		t.Fatalf("download = %q, %v", raw, err)
	}
	transcript, err := bridge.tgTranscribeAudio(context.Background(), tgClient, "voice-id", "voice.ogg")
	if err != nil || transcript != "transcribed" {
		t.Fatalf("transcript = %q, %v", transcript, err)
	}
	ocr, err := bridge.tgExtractPhoto(context.Background(), tgClient, "photo-id", "")
	if err != nil || ocr != "reply" {
		t.Fatalf("OCR = %q, %v", ocr, err)
	}
	bridge.tgHandlePhoto(context.Background(), tgClient, 7, "photo-id", "caption")
	bridge.tgHandleAudio(context.Background(), tgClient, 7, "voice-id", "voice.ogg")
	bridge.tgGenerateImage(context.Background(), tgClient, 7, "draw a router")
	bridge.tgGenerateTTS(context.Background(), tgClient, 7, "say hello")
	bridge.tgGenerateTTS(context.Background(), tgClient, 7, "")
	if sentPhotos.Load() != 1 || sentAudio.Load() != 1 {
		t.Fatalf("sent media photo=%d audio=%d", sentPhotos.Load(), sentAudio.Load())
	}
}

func TestTelegramCallbacksForwardsAndDashboard(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:       "127.0.0.1:1",
		TGToken:        "telegram-token",
		TGAllowedUsers: "7",
		TGModel:        "chat-model",
		Timeout:        time.Second,
	})
	bridge.httpClient = telegramDeviceTestClient()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/getFile"):
			return telegramHTTPResponse(req, `{"ok":true,"result":{"file_path":"documents/item.txt"}}`), nil
		case strings.Contains(req.URL.Path, "/file/bot"):
			return telegramHTTPResponse(req, "document text"), nil
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":23}}`), nil
	})}

	message := &tgMessage{MessageID: 2, Chat: tgChat{ID: 7}}
	bridge.handleTGCallbackQuery(context.Background(), client, nil)
	for _, data := range []string{
		"menu:status",
		"menu:models",
		"menu:running",
		"menu:logs",
		"menu:bench",
		"menu:donate",
	} {
		bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
			ID: "callback", Message: message, Data: data,
		})
	}

	tgConfirmMu.Lock()
	tgConfirmStore["confirm-token"] = pendingConfirm{
		ChatID: 7, Command: "/route codex local", ExpiresAt: time.Now().Add(time.Minute),
	}
	tgConfirmStore["cancel-token"] = pendingConfirm{
		ChatID: 7, Command: "/unload_all", ExpiresAt: time.Now().Add(time.Minute),
	}
	tgConfirmMu.Unlock()
	for _, data := range []string{"cxl:cancel-token", "cfm:confirm-token", "cfm:expired"} {
		bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
			ID: "callback", Message: message, Data: data,
		})
	}

	item := forwardItemFromMessage(&tgMessage{
		Chat:        tgChat{ID: 7},
		Text:        "forwarded text",
		ForwardDate: 1,
	})
	storeTGForwardItem("forward-id", item)
	bridge.handleTGForwardedMessage(context.Background(), client, &tgMessage{
		Chat: tgChat{ID: 7}, Text: "forwarded", ForwardDate: 1,
	})
	reply, err := bridge.processTGForwardAction(context.Background(), client, item, "summary")
	if err != nil || reply != "reply" {
		t.Fatalf("forward summary = %q, %v", reply, err)
	}
	documentItem := tgForwardItem{
		ChatID: 7, Kind: "document", FileID: "doc-id", FileName: "notes.txt", MimeType: "text/plain",
	}
	text, err := bridge.extractTGForwardText(context.Background(), client, documentItem)
	if err != nil || text != "document text" {
		t.Fatalf("forward document = %q, %v", text, err)
	}
	if _, err := bridge.extractTGForwardText(context.Background(), client, tgForwardItem{Kind: "binary"}); err == nil {
		t.Fatal("unsupported forward item accepted")
	}
	if _, err := bridge.processTGForwardAction(context.Background(), client, item, "vault"); err != nil {
		t.Fatalf("forward vault = %v", err)
	}

	bridge.tgAnswerCallbackQuery(context.Background(), client, "callback-id", "done")
	bridge.tgDeleteMessage(context.Background(), client, 7, 2)
	bridge.tgEditMessage(context.Background(), client, 7, 2, "edited")
	bridge.tgSendTyping(context.Background(), client, 7)
	bridge.tgSetMyCommands(context.Background(), client)

	tgDashboardMu.Lock()
	tgDashboards = map[int64]tgDashboardState{}
	tgDashboardMu.Unlock()
	status := bridge.tgDashboardText()
	if status == "" {
		t.Fatal("dashboard text is empty")
	}
	if err := bridge.tgUpsertDashboard(context.Background(), client, 7, status); err != nil {
		t.Fatal(err)
	}
	if err := bridge.tgUpsertDashboard(context.Background(), client, 7, status); err != nil {
		t.Fatal(err)
	}
	edited := status + "\nupdated"
	if err := bridge.tgUpsertDashboard(context.Background(), client, 7, edited); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		storeDashboardState(int64(i+100), i, fmt.Sprint(i))
	}
	tgDashboardMu.Lock()
	count := len(tgDashboards)
	tgDashboardMu.Unlock()
	if count > 32 {
		t.Fatalf("dashboard state count = %d", count)
	}
}

func telegramDeviceTestClient() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/v1/models", "/v1/models":
			return telegramHTTPResponse(req, `{"data":[
				{"fullname":"asr-model","type":"asr","status":"running"},
				{"fullname":"vision-model","type":"image-to-text","status":"running"},
				{"fullname":"image-model","type":"text-to-image","status":"running"},
				{"fullname":"tts-model","type":"tts","status":"running"}
			]}`), nil
		case "/api/v1/models/running":
			return telegramHTTPResponse(req, `{"running":["asr-model","vision-model","image-model","tts-model","chat-model"]}`), nil
		case "/v1/audio/transcriptions":
			return telegramHTTPResponse(req, `{"text":"transcribed"}`), nil
		case "/v1/images/generations":
			encoded := base64.StdEncoding.EncodeToString([]byte("png-data"))
			return telegramHTTPResponse(req, `{"data":[{"b64_json":"`+encoded+`"}]}`), nil
		case "/v1/audio/speech":
			return telegramHTTPResponse(req, "wav-data"), nil
		case "/v1/chat/completions":
			return telegramHTTPResponse(req, `{"choices":[{"message":{"content":"reply"}}]}`), nil
		default:
			return telegramHTTPResponse(req, `{"ok":true}`), nil
		}
	})}
}

func telegramHTTPResponse(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}
