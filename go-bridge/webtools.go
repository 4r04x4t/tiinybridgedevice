package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reTags        = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces      = regexp.MustCompile(`\s+`)
	reDDGLink     = regexp.MustCompile(`(?is)<a[^>]+class=['"]result-link['"][^>]+href=['"]([^'"]+)['"][^>]*>(.*?)</a>`)
)

func webSearchDDG(ctx context.Context, query string) (string, error) {
	c := newFixedHostHTTPClient(12*time.Second, "html.duckduckgo.com")
	form := url.Values{}
	form.Set("q", query)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://html.duckduckgo.com/lite/", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; tiiny-bridge/1.0)")

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", err
	}
	cleaned := reScriptStyle.ReplaceAllString(string(raw), " ")
	matches := reDDGLink.FindAllStringSubmatch(cleaned, 6)
	if len(matches) == 0 {
		return "Nincs webes találat a keresésre.", nil
	}

	var out strings.Builder
	for i, m := range matches {
		link := html.UnescapeString(strings.TrimSpace(m[1]))
		title := html.UnescapeString(reSpaces.ReplaceAllString(reTags.ReplaceAllString(m[2], " "), " "))
		out.WriteString(fmt.Sprintf("%d. %s\n   URL: %s\n", i+1, strings.TrimSpace(title), link))
	}
	return out.String(), nil
}

func webFetchURL(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("érvénytelen URL: %s", rawURL)
	}
	c := newSafePublicHTTPClient(12*time.Second, false)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; tiiny-bridge/1.0)")

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", err
	}
	s := reScriptStyle.ReplaceAllString(string(raw), " ")
	s = reTags.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	if len(s) > 6000 {
		s = s[:6000] + "..."
	}
	if s == "" {
		return "(Üres vagy nem szöveges oldal)", nil
	}
	return s, nil
}

func bridgeWebToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "web_search",
				"description": "Search the live internet via DuckDuckGo and return top titles and URLs.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Search query"},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "web_fetch",
				"description": "Fetch readable text content from a specific http/https URL.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{"type": "string", "description": "URL to fetch"},
					},
					"required": []string{"url"},
				},
			},
		},
	}
}

func executeBridgeWebTool(ctx context.Context, name string, argsJSON string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(argsJSON), &args)

	switch name {
	case "web_search":
		q, _ := args["query"].(string)
		if strings.TrimSpace(q) == "" {
			return "Error: missing query"
		}
		res, err := webSearchDDG(ctx, q)
		if err != nil {
			return "Search error: " + err.Error()
		}
		return res
	case "web_fetch":
		u, _ := args["url"].(string)
		if strings.TrimSpace(u) == "" {
			return "Error: missing url"
		}
		res, err := webFetchURL(ctx, u)
		if err != nil {
			return "Fetch error: " + err.Error()
		}
		return res
	default:
		return "Unknown tool: " + name
	}
}

func (b *Bridge) handleChatWithWebTools(w http.ResponseWriter, r *http.Request, start time.Time) {
	rawReq, err := io.ReadAll(r.Body)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	var reqMap map[string]any
	if err := json.Unmarshal(rawReq, &reqMap); err != nil {
		// Fall back to regular proxy if not valid JSON
		r.Body = io.NopCloser(bytes.NewReader(rawReq))
		b.proxyOpenAI(w, r, start)
		return
	}

	// Only inject bridge web tools when client didn't pass its own tools
	_, hasTools := reqMap["tools"]
	clientStream, _ := reqMap["stream"].(bool)
	if hasTools {
		r.Body = io.NopCloser(bytes.NewReader(rawReq))
		b.proxyOpenAI(w, r, start)
		return
	}
	if clientStream {
		// Probe tool calls non-streaming first; if tool calls execute, final answer streams or emits SSE.
		reqMap["stream"] = false
	}

	if b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0 {
		if applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars) {
			b.tokens.RecordTrim()
		}
	}
	reqMap["tools"] = bridgeWebToolDefinitions()
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")

	for round := 0; round < 4; round++ {
		payload, _ := json.Marshal(reqMap)
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		upReq.Host = hostHeader
		upReq.Header.Set("Content-Type", "application/json")
		b.applyUpstreamAuth(upReq, r)

		resp, err := b.httpClient.Do(upReq)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		rawResp, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		if resp.StatusCode >= 400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(normalizeErrorBytes(resp.StatusCode, rawResp))
			return
		}

		var respMap map[string]any
		if err := json.Unmarshal(rawResp, &respMap); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawResp)
			return
		}

		choices, _ := respMap["choices"].([]any)
		if len(choices) == 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawResp)
			return
		}
		c0, _ := choices[0].(map[string]any)
		msg, _ := c0["message"].(map[string]any)
		toolCalls, _ := msg["tool_calls"].([]any)
		if len(toolCalls) == 0 {
			b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
			if clientStream {
				writeChatResponseAsSSE(w, rawResp)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawResp)
			return
		}

		// Append assistant message and execute bridge web tools
		msgs, _ := reqMap["messages"].([]any)
		msgs = append(msgs, msg)
		for _, tc := range toolCalls {
			tcm, ok := tc.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := tcm["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			callID, _ := tcm["id"].(string)
			result := executeBridgeWebTool(r.Context(), name, args)
			msgs = append(msgs, map[string]any{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      result,
			})
		}
		reqMap["messages"] = msgs
	}

	writeJSON(w, http.StatusBadGateway, map[string]any{
		"error": map[string]any{
			"message": "Exceeded max web-tool rounds",
			"type":    "server_error",
			"code":    "max_tool_rounds",
		},
	})
}

func writeChatResponseAsSSE(w http.ResponseWriter, rawResp []byte) {
	var parsed map[string]any
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawResp)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	id, _ := parsed["id"].(string)
	model, _ := parsed["model"].(string)
	content := ""
	if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]any); ok {
			if msg, ok := c0["message"].(map[string]any); ok {
				content, _ = msg["content"].(string)
			}
		}
	}
	chunk1, _ := json.Marshal(map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"model":   model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": nil}},
	})
	chunk2Map := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"model":   model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
	}
	if u, ok := parsed["usage"]; ok {
		chunk2Map["usage"] = u
	}
	chunk2, _ := json.Marshal(chunk2Map)
	_, _ = w.Write([]byte("data: " + string(chunk1) + "\n\ndata: " + string(chunk2) + "\n\ndata: [DONE]\n\n"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}
