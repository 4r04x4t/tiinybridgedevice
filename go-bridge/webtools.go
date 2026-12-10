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

// webSearchEndpoint and newWebSearchHTTPClient are variables so that tests can
// point the search at a local fake instead of the real service.
var (
	webSearchEndpoint      = "https://html.duckduckgo.com/lite/"
	newWebSearchHTTPClient = func() *http.Client {
		return newFixedHostHTTPClient(12*time.Second, "html.duckduckgo.com")
	}
)

func webSearchDDG(ctx context.Context, query string) (string, error) {
	c := newWebSearchHTTPClient()
	form := url.Values{}
	form.Set("q", query)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webSearchEndpoint, strings.NewReader(form.Encode()))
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
		// Telegram callers carry the sender's language in ctx; every other
		// caller gets the bridge default.
		return trCtx(ctx, "web.no_results"), nil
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
	u, err := validatePublicFetchURL(rawURL, false)
	if err != nil {
		return "", err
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
		return "(empty or non-text page)", nil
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
	if hasTools {
		r.Body = io.NopCloser(bytes.NewReader(rawReq))
		b.proxyOpenAI(w, r, start)
		return
	}
	b.handleTiinyAgentChat(w, r, rawReq, "web")
}
