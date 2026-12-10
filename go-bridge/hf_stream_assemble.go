package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// streamedChatBody asks for a stream (with usage) instead of one reply. A
// body that is not a JSON object is returned unchanged.
func streamedChatBody(body []byte) []byte {
	var request map[string]any
	if json.Unmarshal(body, &request) != nil || request == nil {
		return body
	}
	request["stream"] = true
	request["stream_options"] = map[string]any{"include_usage": true}
	out, err := json.Marshal(request)
	if err != nil {
		return body
	}
	return out
}

type hfChatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
}

// assembleChatStream reads an OpenAI chat stream into one chat.completion
// body, keeping at most limit bytes of content.
func assembleChatStream(stream io.Reader, model string, limit int64) ([]byte, error) {
	var content strings.Builder
	finish, usage := "stop", json.RawMessage(nil)
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 4096), 256<<10)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "data:")
		data = strings.TrimSpace(data)
		if !ok || data == "" || data == "[DONE]" {
			continue
		}
		var chunk hfChatStreamChunk
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if len(chunk.Usage) > 0 && string(chunk.Usage) != "null" {
			usage = chunk.Usage
		}
		for _, choice := range chunk.Choices {
			if int64(content.Len()+len(choice.Delta.Content)) > limit {
				return nil, errors.New("model reply is larger than the bridge accepts")
			}
			content.WriteString(choice.Delta.Content)
			if choice.FinishReason != "" {
				finish = choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	reply := map[string]any{"object": "chat.completion", "model": model, "choices": []map[string]any{{
		"index": 0, "message": map[string]any{"role": "assistant", "content": content.String()}, "finish_reason": finish}}}
	if usage != nil {
		reply["usage"] = usage
	}
	return json.Marshal(reply)
}

// jsonStringField is the string value of key in a JSON object, or "".
func jsonStringField(raw []byte, key string) string {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return ""
	}
	var value string
	_ = json.Unmarshal(object[key], &value)
	return value
}
