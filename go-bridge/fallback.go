package main

import (
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"
)

func parseFallbackChain(raw string) []string {
	parts := strings.Split(raw, ">")
	chain := make([]string, 0, len(parts))
	for _, part := range parts {
		model := strings.TrimSpace(part)
		if model == "" || len(chain) >= 16 {
			continue
		}
		chain = append(chain, model)
	}
	return chain
}

func nextFallbackModel(raw, current string) (string, bool) {
	chain := parseFallbackChain(raw)
	for i := 0; i+1 < len(chain); i++ {
		if chain[i] == current {
			return chain[i+1], true
		}
	}
	return "", false
}

func isFallbackResponse(resp *http.Response) (bool, error) {
	if resp.StatusCode < http.StatusBadRequest {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return false, err
	}
	if resp.StatusCode == 529 {
		return true, nil
	}
	return mentionsModelMemoryLoss(strings.ToLower(string(raw))), nil
}

// fallbackPhrases are unambiguous wherever they appear in an error body.
var fallbackPhrases = []string{"out of memory", "out_of_memory", "unloading", "model unloaded", "not enough memory"}

// oomWord matches the abbreviation only as a word of its own ("OOM",
// "oom-killer", "oom_killed"), never inside "room", "zoom" or "bloom".
var oomWord = regexp.MustCompile(`(^|[^a-z0-9])oom([^a-z0-9]|$)`)

// mentionsModelMemoryLoss expects a lower-cased error body.
func mentionsModelMemoryLoss(message string) bool {
	for _, phrase := range fallbackPhrases {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return oomWord.MatchString(message)
}

func (b *Bridge) newProxyAttemptRequest(src *http.Request, targetURL, hostHeader, authKind string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(src.Context(), src.Method, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = hostHeader
	if contentType := src.Header.Get("Content-Type"); contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept := src.Header.Get("Accept"); accept != "" {
		req.Header.Set("Accept", accept)
	}
	if instance := src.Header.Get("X-Tiiny-Model-Instance"); instance != "" {
		req.Header.Set("X-Tiiny-Model-Instance", instance)
	}
	if egress := src.Header.Get("X-EGRESS"); egress != "" {
		req.Header.Set("X-EGRESS", egress)
	}
	// An hf.co/ request that cannot be signed for OpenWebUI is not sent.
	if err := b.applyTargetAuth(req, src, authKind); err != nil {
		return nil, err
	}
	return req, nil
}
