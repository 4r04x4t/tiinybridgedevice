package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// tgDeviceReplyOf is a device double that answers path with a reply of the
// given size and everything else with the usual canned replies.
func tgDeviceReplyOf(path string, reply func() io.Reader) *http.Client {
	return tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		path: func(req *http.Request) (*http.Response, error) {
			resp := telegramHTTPResponse(req, "")
			resp.Body = io.NopCloser(reply())
			return resp, nil
		},
	})
}

func zeroBytes(n int64) func() io.Reader {
	return func() io.Reader { return &tgTestStream{left: n} }
}

// chatReplyOf is a complete chat completion whose content has n bytes.
func chatReplyOf(n int) func() io.Reader {
	return func() io.Reader {
		return io.MultiReader(strings.NewReader(`{"choices":[{"message":{"content":"`),
			bytes.NewReader(bytes.Repeat([]byte("a"), n)), strings.NewReader(`"}}]}`))
	}
}

func mcpToolOutcome(result map[string]any) (string, bool) {
	isError, _ := result["isError"].(bool)
	content, _ := result["content"].([]map[string]any)
	if len(content) == 0 {
		return "", isError
	}
	text, _ := content[0]["text"].(string)
	return text, isError
}

// A device reply over the limit is an error. Cutting it silently hands a
// broken JSON document to the caller, which then reports an "empty" answer or
// a wrong size as success.
func TestTelegramOversizedDeviceReplyIsAnError(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/api/v1/npu/status", zeroBytes(64<<20)))

	code, raw, err := bridge.tgCallTiiny(context.Background(), http.MethodGet, "/api/v1/npu/status", "", nil)

	if err == nil || !strings.Contains(err.Error(), "larger than 256 KiB") {
		t.Fatalf("an oversized device reply ended with err=%v after keeping %d bytes, want an explicit error", err, len(raw))
	}
	if code != http.StatusOK || len(raw) != 0 {
		t.Fatalf("code=%d, %d bytes of a refused reply were returned", code, len(raw))
	}
	small := newTelegramMediaBridge(t, tgDeviceReplyOf("/api/v1/npu/status", zeroBytes(tgMaxDeviceReplyBytes)))
	if _, raw, err := small.tgCallTiiny(context.Background(), http.MethodGet, "/api/v1/npu/status", "", nil); err != nil || len(raw) != tgMaxDeviceReplyBytes {
		t.Fatalf("a reply of exactly the limit: %d bytes, err=%v", len(raw), err)
	}
}

func TestTelegramCommandReportsAnOversizedDeviceReply(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/kb/query", chatReplyOf(300<<10)))
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "/vault what is stored")

	if got := capture.texts(); !strings.Contains(got, "larger than 256 KiB") || len(got) > 1024 {
		t.Fatalf("/vault with an oversized device reply sent %d bytes: %.200s", len(got), got)
	}
}

func TestTelegramVoiceReportsAnOversizedTranscription(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/v1/audio/transcriptions", chatReplyOf(300<<10)))
	fake := &tgMediaFake{fileBytes: 1024}

	bridge.handleTGMessage(context.Background(), fake.client(), &tgMessage{
		MessageID: 1, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Voice: &tgFileObj{FileID: "voice-1"},
	})

	if got := fake.sent(); !strings.Contains(got, "larger than 256 KiB") || len(got) > 1024 {
		t.Fatalf("a voice message with an oversized transcription sent %d bytes: %.200s", len(got), got)
	}
}

// The MCP tools and pipeline steps for images and speech only report how
// much was generated, so they measure the whole reply without keeping it.
func TestImageAndSpeechToolsReportTheRealSize(t *testing.T) {
	const generated = 1<<20 + 123
	want := fmt.Sprint(generated)
	bridge := newTelegramMediaBridge(t, tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/images/generations": func(req *http.Request) (*http.Response, error) {
			resp := telegramHTTPResponse(req, "")
			resp.Body = &tgTestStream{left: generated}
			return resp, nil
		},
		"/v1/audio/speech": func(req *http.Request) (*http.Response, error) {
			resp := telegramHTTPResponse(req, "")
			resp.Body = &tgTestStream{left: generated}
			return resp, nil
		},
	}))
	ctx := context.Background()

	if text, isError := mcpToolOutcome(bridge.executeMCPGenerateImage(ctx, map[string]any{"prompt": "a lighthouse"})); isError || !strings.Contains(text, "("+want+" bytes)") {
		t.Errorf("tiiny_generate_image = %q (error=%v), want %s bytes", text, isError, want)
	}
	if text, isError := mcpToolOutcome(bridge.executeMCPTTS(ctx, map[string]any{"input": "good morning"})); isError || !strings.Contains(text, "Synthesized "+want+" audio bytes") {
		t.Errorf("tiiny_tts = %q (error=%v), want %s bytes", text, isError, want)
	}
	steps, err := bridge.executePipeline(ctx, []PipelineStep{{Kind: "image", Prompt: "a lighthouse"}, {Kind: "tts", Prompt: "good morning"}}, "", "")
	if err != nil || len(steps) != 2 || steps[0]["output"] != "generated_image_bytes="+want || steps[1]["output"] != "generated_audio_bytes="+want {
		t.Errorf("pipeline steps = %v, err=%v, want %s bytes each", steps, err, want)
	}
}

func TestImageToolRefusesAReplyOverItsLimit(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/v1/images/generations", zeroBytes(tgMaxImageReplyBytes+1)))
	text, isError := mcpToolOutcome(bridge.executeMCPGenerateImage(context.Background(), map[string]any{"prompt": "a lighthouse"}))
	if !isError || !strings.Contains(text, "larger than 8 MiB") || len(text) > 4096 {
		t.Fatalf("tiiny_generate_image with a reply over the limit = %.200q (error=%v)", text, isError)
	}
}

// A chat answer between the bot's limit and the limit of the MCP chat tools
// must arrive whole; before, it was cut and reported as an empty answer.
func TestChatToolsReturnALongAnswerWhole(t *testing.T) {
	const answer = 300 << 10
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/v1/chat/completions", chatReplyOf(answer)))
	ctx := context.Background()

	if text, isError := mcpToolOutcome(bridge.executeMCPChat(ctx, map[string]any{"prompt": "tell me everything"})); isError || len(text) != answer {
		t.Errorf("tiiny_chat returned %d bytes (error=%v): %.80q, want the %d-byte answer", len(text), isError, text, answer)
	}
	if text, err := bridge.runBridgeChatForLocalMCP(ctx, "", "", "tell me everything", 0); err != nil || len(text) != answer {
		t.Errorf("the local tools' chat returned %d bytes, err=%v, want the %d-byte answer", len(text), err, answer)
	}
}

func TestChatToolsReportAnAnswerOverTheirLimit(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgDeviceReplyOf("/v1/chat/completions", chatReplyOf(tgMaxChatReplyBytes)))
	ctx := context.Background()

	if text, isError := mcpToolOutcome(bridge.executeMCPChat(ctx, map[string]any{"prompt": "tell me everything"})); !isError || !strings.Contains(text, "larger than 1 MiB") {
		t.Errorf("tiiny_chat with an answer over the limit = %.120q (error=%v), want an explicit error", text, isError)
	}
	if _, err := bridge.runBridgeChatForLocalMCP(ctx, "", "", "tell me everything", 0); err == nil || !strings.Contains(err.Error(), "larger than 1 MiB") {
		t.Errorf("the local tools' chat with an answer over the limit: err=%v, want an explicit error", err)
	}
}
