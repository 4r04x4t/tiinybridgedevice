package main

import (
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

// handleChatWithWebTools adds the bridge web tools (through the "web" agent)
// to a chat request that brings no tools of its own; any other request is
// proxied. The request waits for the inference slot before its body is read,
// as doProxy does, so requests queued behind a running one hold no body. The
// agent loop hands the slot back and takes it per model call
// (handleTiinyAgentChat); the proxy gets the bytes read here and does not
// read a second copy.
func (b *Bridge) handleChatWithWebTools(w http.ResponseWriter, r *http.Request, start time.Time) {
	release, ok := b.acquireProxyInferenceSlot(w, r, start)
	if !ok {
		return
	}
	defer release()
	rawReq, err := readRequestBody(r.Body, r.ContentLength)
	if err != nil {
		writeBodyReadError(w, err)
		return
	}
	if b.refuseTooManyJSONValues(w, r, rawReq) {
		return
	}
	if chatRequestWantsWebTools(rawReq) {
		b.handleTiinyAgentChat(w, r, rawReq, "web")
		return
	}
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, r.URL.Path, r.URL.RawQuery)
	b.proxyReadBody(w, r, targetURL, hostHeader, rawReq, start)
}

// chatRequestWantsWebTools reports whether raw is a JSON chat request without
// tools of its own. Invalid JSON is proxied unchanged.
func chatRequestWantsWebTools(raw []byte) bool {
	var reqMap map[string]any
	if err := json.Unmarshal(raw, &reqMap); err != nil {
		return false
	}
	_, hasTools := reqMap["tools"]
	return !hasTools
}
