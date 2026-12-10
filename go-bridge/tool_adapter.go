package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const toolFallbackInstruction = "You may use the supplied tools. If native tool calling is unavailable, answer with exactly one JSON object: {\"tool\":\"<name>\",\"arguments\":{...}}. Do not add Markdown."

func prepareToolCallingProtocol(reqMap map[string]any) bool {
	tools, ok := reqMap["tools"].([]any)
	if !ok || len(tools) == 0 {
		return false
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return false
	}
	if len(encoded) > 16*1024 {
		encoded = encoded[:16*1024]
	}
	instruction := toolFallbackInstruction + " Tool definitions: " + string(encoded)
	if system, ok := reqMap["system"].(string); ok {
		reqMap["system"] = instruction + "\n\n" + system
		return true
	}
	// Bodies that carry their prompt elsewhere ("input", "prompt") must not
	// grow a messages array the upstream endpoint does not expect.
	messages, ok := reqMap["messages"].([]any)
	if !ok {
		return false
	}
	prefix := []any{map[string]any{"role": "system", "content": instruction}}
	reqMap["messages"] = append(prefix, messages...)
	return true
}

func hasToolRequest(reqMap map[string]any) bool {
	tools, ok := reqMap["tools"].([]any)
	return ok && len(tools) > 0
}

func normalizeToolResponse(raw []byte) ([]byte, bool) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || !normalizeToolPayload(payload) {
		return raw, false
	}
	normalized, err := json.Marshal(payload)
	if err != nil {
		return raw, false
	}
	return normalized, true
}

// normalizeToolPayload turns fallback tool calls in a decoded reply into
// OpenAI tool calls. It changes payload only when it returns true.
func normalizeToolPayload(payload map[string]any) bool {
	choices, _ := payload["choices"].([]any)
	changed := false
	for _, choiceValue := range choices {
		choice, ok := choiceValue.(map[string]any)
		if !ok {
			continue
		}
		message, _ := choice["message"].(map[string]any)
		if normalizeMessageToolUse(message) {
			// A reply that now carries tool calls must say so, or clients
			// treat it as a finished answer and never run the tool.
			choice["finish_reason"] = "tool_calls"
			changed = true
		}
	}
	return changed
}

func normalizeMessageToolUse(message map[string]any) bool {
	if _, exists := message["tool_calls"]; exists {
		return false
	}
	if blocks, ok := message["content"].([]any); ok {
		return normalizeAnthropicToolBlocks(message, blocks)
	}
	content, _ := message["content"].(string)
	call, ok := parseTextToolCall(content)
	if !ok {
		return false
	}
	message["content"] = ""
	message["tool_calls"] = []any{call}
	return true
}

func normalizeAnthropicToolBlocks(message map[string]any, blocks []any) bool {
	var calls []any
	var text []string
	for _, blockValue := range blocks {
		block, ok := blockValue.(map[string]any)
		if !ok {
			continue
		}
		switch block["type"] {
		case "text":
			if content, ok := block["text"].(string); ok {
				text = append(text, content)
			}
		case "tool_use":
			name, _ := block["name"].(string)
			call, ok := newOpenAIToolCall(block["id"], name, block["input"])
			if ok {
				calls = append(calls, call)
			}
		}
	}
	if len(calls) == 0 {
		return false
	}
	message["content"] = strings.Join(text, "")
	message["tool_calls"] = calls
	return true
}

// parseTextToolCall reads a fallback tool call written as a JSON object. Only
// an object can be one: checking the first byte spares a copy of every long
// plain-text answer.
func parseTextToolCall(content string) (map[string]any, bool) {
	content = strings.TrimSpace(content)
	if content == "" || content[0] != '{' {
		return nil, false
	}
	var value map[string]any
	if json.Unmarshal([]byte(content), &value) != nil {
		return nil, false
	}
	name, _ := value["tool"].(string)
	if name == "" {
		name, _ = value["name"].(string)
	}
	arguments := value["arguments"]
	if nested, ok := value["tool_call"].(map[string]any); ok {
		name, _ = nested["name"].(string)
		arguments = nested["arguments"]
	}
	return newOpenAIToolCall(value["id"], name, arguments)
}

func newOpenAIToolCall(idValue any, name string, arguments any) (map[string]any, bool) {
	name = strings.TrimSpace(name)
	if name == "" || arguments == nil {
		return nil, false
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return nil, false
	}
	id, _ := idValue.(string)
	if id == "" {
		id = randID("call")
	}
	return map[string]any{
		"id":   id,
		"type": "function",
		"function": map[string]any{
			"name":      name,
			"arguments": string(encoded),
		},
	}, true
}

func toolResponseNeedsRepair(raw []byte) bool {
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	return toolPayloadNeedsRepair(payload)
}

// toolPayloadNeedsRepair is toolResponseNeedsRepair on a decoded reply.
func toolPayloadNeedsRepair(payload map[string]any) bool {
	choices, _ := payload["choices"].([]any)
	if len(choices) == 0 {
		return false
	}
	choice, _ := choices[0].(map[string]any)
	message, _ := choice["message"].(map[string]any)
	content, _ := message["content"].(string)
	return looksLikeBrokenToolCall(strings.TrimSpace(content))
}

// maxToolCallSniffBytes is how much of a reply is searched for the keys of
// an attempted tool call; a tool call names itself at its very start.
const maxToolCallSniffBytes = 4096

var (
	toolCallNameKey      = regexp.MustCompile(`"(tool|tool_call|name|function)"\s*:`)
	toolCallArgumentsKey = regexp.MustCompile(`"arguments"\s*:`)
)

// looksLikeBrokenToolCall reports whether text is an attempted fallback tool
// call ({"tool":...,"arguments":...}) that is not valid JSON. Ordinary
// answers that merely start with a bracket (lists, citations, sets, JSON
// followed by prose) are not: asking the model again would only replace a
// good answer.
func looksLikeBrokenToolCall(text string) bool {
	if !strings.HasPrefix(text, "{") || json.Valid([]byte(text)) {
		return false
	}
	head := text
	if len(head) > maxToolCallSniffBytes {
		head = head[:maxToolCallSniffBytes]
	}
	return toolCallNameKey.MatchString(head) && toolCallArgumentsKey.MatchString(head)
}

func addToolRepairHint(reqMap map[string]any) {
	messages, _ := reqMap["messages"].([]any)
	reqMap["messages"] = append(messages, map[string]any{
		"role":    "user",
		"content": "The prior tool-call reply was invalid JSON. Retry once with exactly one valid JSON tool object and no Markdown.",
	})
}

func (b *Bridge) retryToolCall(src *http.Request, reqMap map[string]any, targetURL, hostHeader, authKind string) (*http.Response, error) {
	addToolRepairHint(reqMap)
	raw, err := json.Marshal(reqMap)
	if err != nil {
		return nil, fmt.Errorf("encode tool repair request: %w", err)
	}
	request, err := b.newProxyAttemptRequest(src, targetURL, hostHeader, authKind, raw)
	if err != nil {
		return nil, err
	}
	return b.httpClient.Do(request)
}
