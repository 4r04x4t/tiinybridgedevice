package main

import (
	"bytes"
	"io"
	"net/http"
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
	message := strings.ToLower(string(raw))
	for _, marker := range []string{"out of memory", "out_of_memory", "oom", "unloading", "model unloaded", "not enough memory"} {
		if strings.Contains(message, marker) {
			return true, nil
		}
	}
	return false, nil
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
	b.applyTargetAuth(req, src, authKind)
	return req, nil
}
