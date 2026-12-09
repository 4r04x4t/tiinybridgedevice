package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const mockModelID = "tiiny-mock"

func (b *Bridge) handleMockInference(w http.ResponseWriter, r *http.Request) bool {
	if !b.cfg.MockModel || !isMockModelPath(r.URL.Path) {
		return false
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": []any{map[string]any{
			"id": mockModelID, "object": "model", "owned_by": "tiiny-mock",
		}}})
		return true
	}
	raw, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return true
	}
	var request map[string]any
	if err := json.Unmarshal(raw, &request); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return true
	}
	model, _ := request["model"].(string)
	if model == "" {
		model = mockModelID
	}
	if model != mockModelID && !strings.HasPrefix(model, "mock/") {
		return false
	}
	request["model"] = mockModelID
	w.Header().Set("X-Tiiny-Served-By", "local:"+mockModelID)
	switch r.URL.Path {
	case "/v1/chat/completions":
		writeMockChat(w, request, raw)
	case "/v1/responses":
		chatRequest := responsesToChatRequest(request)
		response := mockChatResponse(chatRequest, raw)
		writeJSON(w, http.StatusOK, chatToResponsesResponse(response, mockModelID))
	case "/anthropic/v1/messages":
		writeMockAnthropic(w, request, raw)
	case "/ollama/api/chat":
		writeMockOllama(w, request, raw)
	default:
		return false
	}
	return true
}

func isMockModelPath(path string) bool {
	switch path {
	case "/v1/models", "/v1/chat/completions", "/v1/responses", "/anthropic/v1/messages", "/ollama/api/chat":
		return true
	default:
		return false
	}
}

func mockChatResponse(request map[string]any, raw []byte) map[string]any {
	id := mockResponseID(raw)
	content, toolCall := mockMessageResult(request)
	message := map[string]any{"role": "assistant", "content": content}
	finishReason := "stop"
	if toolCall != nil {
		message["content"] = ""
		message["tool_calls"] = []any{toolCall}
		finishReason = "tool_calls"
	}
	promptTokens := mockPromptTokens(request)
	completionTokens := len(strings.Fields(content)) + 1
	return map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": int64(1700000000),
		"model":   mockModelID,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": finishReason,
		}},
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		},
	}
}

func writeMockChat(w http.ResponseWriter, request map[string]any, raw []byte) {
	response := mockChatResponse(request, raw)
	stream, _ := request["stream"].(bool)
	if !stream {
		writeJSON(w, http.StatusOK, response)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	content := mockContentFromChat(response)
	toolCalls, _ := response["choices"].([]any)
	if choice, ok := firstMap(toolCalls); ok {
		message, _ := choice["message"].(map[string]any)
		if calls, ok := message["tool_calls"].([]any); ok {
			writeMockSSE(w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": calls}, "finish_reason": "tool_calls"}}})
			writeMockDoneSSE(w)
			return
		}
	}
	writeMockSSE(w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}}}})
	writeMockSSE(w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}})
	writeMockDoneSSE(w)
}

func writeMockDoneSSE(w http.ResponseWriter) {
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeMockSSE(w http.ResponseWriter, value any) {
	raw, _ := json.Marshal(value)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func mockContentFromChat(response map[string]any) string {
	choices, _ := response["choices"].([]any)
	choice, _ := firstMap(choices)
	message, _ := choice["message"].(map[string]any)
	content, _ := message["content"].(string)
	return content
}

func firstMap(values []any) (map[string]any, bool) {
	if len(values) == 0 {
		return nil, false
	}
	value, ok := values[0].(map[string]any)
	return value, ok
}

func mockMessageResult(request map[string]any) (string, map[string]any) {
	if schema, ok := structuredResponseSchema(request); ok {
		value := minimalJSONSchemaValue(schema)
		raw, _ := json.Marshal(value)
		return string(raw), nil
	}
	tools, _ := request["tools"].([]any)
	if len(tools) > 0 {
		tool, _ := tools[0].(map[string]any)
		function, _ := tool["function"].(map[string]any)
		name, _ := function["name"].(string)
		call, ok := newOpenAIToolCall("mock_call_1", name, map[string]any{})
		if ok {
			return "", call
		}
	}
	return "mock response: " + lastMockPrompt(request), nil
}

func lastMockPrompt(request map[string]any) string {
	messages, _ := request["messages"].([]any)
	for index := len(messages) - 1; index >= 0; index-- {
		message, _ := messages[index].(map[string]any)
		if content, ok := message["content"].(string); ok && content != "" {
			return limitMockText(content, 512)
		}
	}
	if input, ok := request["input"].(string); ok {
		return limitMockText(input, 512)
	}
	return "ready"
}

func limitMockText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

func minimalJSONSchemaValue(schema map[string]any) any {
	switch schema["type"] {
	case "object":
		result := map[string]any{}
		properties, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, raw := range required {
			name, _ := raw.(string)
			child, _ := properties[name].(map[string]any)
			result[name] = minimalJSONSchemaValue(child)
		}
		return result
	case "array":
		return []any{}
	case "integer", "number":
		return 0
	case "boolean":
		return false
	case "null":
		return nil
	default:
		return ""
	}
}

func mockPromptTokens(request map[string]any) int {
	raw, _ := json.Marshal(request)
	return len(strings.Fields(string(raw))) + 1
}

func mockResponseID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "mock_" + hex.EncodeToString(sum[:8])
}

func writeMockAnthropic(w http.ResponseWriter, request map[string]any, raw []byte) {
	content, _ := mockMessageResult(request)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          mockResponseID(raw),
		"type":        "message",
		"role":        "assistant",
		"model":       mockModelID,
		"content":     []any{map[string]any{"type": "text", "text": content}},
		"stop_reason": "end_turn",
		"usage":       map[string]any{"input_tokens": mockPromptTokens(request), "output_tokens": len(strings.Fields(content))},
	})
}

func writeMockOllama(w http.ResponseWriter, request map[string]any, raw []byte) {
	content, _ := mockMessageResult(request)
	response := map[string]any{
		"model":      mockModelID,
		"created_at": time.Unix(1700000000, 0).UTC().Format(time.RFC3339),
		"message":    map[string]any{"role": "assistant", "content": content},
		"done":       true,
		"eval_count": len(strings.Fields(content)) + 1,
	}
	if stream, _ := request["stream"].(bool); stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		encoder := json.NewEncoder(w)
		_ = encoder.Encode(response)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, http.StatusOK, response)
}
