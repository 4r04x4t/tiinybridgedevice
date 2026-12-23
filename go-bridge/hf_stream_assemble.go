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
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
}

// assembleChatStream reads an OpenAI chat stream into one chat.completion
// body, keeping at most limit bytes of content. A stream that reports an error
// or stops with neither a finish_reason nor [DONE] is an error: half a reply
// must not pass for a finished one.
func assembleChatStream(stream io.Reader, model string, limit int64) ([]byte, error) {
	var content strings.Builder
	finish, usage, done := "", json.RawMessage(nil), false
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 4096), 256<<10)
	for !done && scanner.Scan() {
		data, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "data:")
		data = strings.TrimSpace(data)
		done = ok && data == "[DONE]"
		var chunk hfChatStreamChunk
		if !ok || done || json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if message := openAIStreamErrorMessage(chunk.Error); message != "" {
			return nil, errors.New("upstream error: " + message)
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
	if finish == "" && !done {
		return nil, errors.New("upstream stream ended before the reply was complete")
	}
	if finish == "" {
		finish = "stop"
	}
	return chatCompletionBody(model, content.String(), finish, usage)
}

func chatCompletionBody(model, content, finish string, usage json.RawMessage) ([]byte, error) {
	reply := map[string]any{"object": "chat.completion", "model": model, "choices": []map[string]any{{
		"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish}}}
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
