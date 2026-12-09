package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type cloudRouteTarget struct {
	base     *url.URL
	provider string
	path     string
	apiKey   string
}

func (b *Bridge) cloudTarget(r *http.Request) (cloudRouteTarget, error) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/anthropic/"), strings.HasPrefix(strings.ToLower(r.Host), "anthropic."):
		base, err := url.Parse(strings.TrimRight(b.cfg.CloudAnthropicUpstream, "/"))
		if err != nil || base.Scheme == "" || base.Host == "" {
			return cloudRouteTarget{}, fmt.Errorf("cloud Anthropic upstream is not configured")
		}
		return cloudRouteTarget{
			base:     base,
			provider: "anthropic",
			path:     strings.TrimPrefix(r.URL.Path, "/anthropic"),
			apiKey:   b.cfg.CloudAnthropicAPIKey,
		}, nil
	case r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/"), strings.HasPrefix(strings.ToLower(r.Host), "openai."):
		base, err := url.Parse(strings.TrimRight(b.cfg.CloudOpenAIUpstream, "/"))
		if err != nil || base.Scheme == "" || base.Host == "" {
			return cloudRouteTarget{}, fmt.Errorf("cloud OpenAI upstream is not configured")
		}
		return cloudRouteTarget{
			base:     base,
			provider: "openai",
			path:     r.URL.Path,
			apiKey:   b.cfg.CloudOpenAIAPIKey,
		}, nil
	default:
		return cloudRouteTarget{}, fmt.Errorf("cloud routing is unsupported for %s", r.URL.Path)
	}
}

func (b *Bridge) cloudHTTPClient(base *url.URL) *http.Client {
	client := *b.httpClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if !strings.EqualFold(req.URL.Scheme, base.Scheme) || !strings.EqualFold(req.URL.Host, base.Host) {
			return fmt.Errorf("cloud redirect left configured origin")
		}
		return nil
	}
	return &client
}

func applyCloudHeaders(dst, src *http.Request, target cloudRouteTarget) {
	if ct := src.Header.Get("Content-Type"); ct != "" {
		dst.Header.Set("Content-Type", ct)
	}
	if accept := src.Header.Get("Accept"); accept != "" {
		dst.Header.Set("Accept", accept)
	}
	switch target.provider {
	case "anthropic":
		dst.Header.Set("x-api-key", target.apiKey)
		version := strings.TrimSpace(src.Header.Get("anthropic-version"))
		if version == "" {
			version = "2023-06-01"
		}
		dst.Header.Set("anthropic-version", version)
	default:
		dst.Header.Set("Authorization", "Bearer "+target.apiKey)
	}
}

func (b *Bridge) applyLocalRouteAndCloudPassthrough(w http.ResponseWriter, r *http.Request, start time.Time) bool {
	mode := b.routes.Get(detectClientName(r)).Mode
	if mode != routeModeCloud {
		return false
	}
	lowerHost := strings.ToLower(r.Host)
	if !strings.HasPrefix(r.URL.Path, "/v1") &&
		!strings.HasPrefix(r.URL.Path, "/anthropic/") &&
		!strings.HasPrefix(r.URL.Path, "/ollama/") &&
		!strings.HasPrefix(lowerHost, "openai.") &&
		!strings.HasPrefix(lowerHost, "anthropic.") {
		return false
	}
	target, err := b.cloudTarget(r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "cloud_route_unsupported", err.Error())
		return true
	}
	if strings.TrimSpace(target.apiKey) == "" {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "cloud_api_key_missing", "cloud API key is not configured in bridge secrets")
		return true
	}

	targetURL := joinUpstreamURL(target.base, target.path, r.URL.RawQuery)
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_request_error", err.Error())
		return true
	}
	applyCloudHeaders(upReq, r, target)
	upReq.ContentLength = r.ContentLength

	resp, err := b.cloudHTTPClient(target.base).Do(upReq)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_upstream_error", err.Error())
		return true
	}
	defer resp.Body.Close()
	b.writeCloudResponse(w, r, resp, target.provider, start)
	return true
}

func (b *Bridge) writeCloudResponse(w http.ResponseWriter, r *http.Request, resp *http.Response, provider string, start time.Time) {
	w.Header().Set("X-Tiiny-Served-By", "cloud:"+provider)
	contentType := resp.Header.Get("Content-Type")
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(normalizeErrorBytes(resp.StatusCode, raw))
		return
	}
	if isStreamingContentType(contentType) {
		w.WriteHeader(resp.StatusCode)
		_, err := copyAndFlush(w, resp.Body)
		if err != nil {
			logDisconnect(r, start, "cloud_stream", err)
		}
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil {
		logDisconnect(r, start, "cloud_read", err)
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_read_error", err.Error())
		return
	}
	if len(raw) > 4*1024*1024 {
		err := fmt.Errorf("response exceeded 4 MiB")
		logDisconnect(r, start, "cloud_response_limit", err)
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_response_too_large", err.Error())
		return
	}
	if strings.Contains(contentType, "application/json") {
		b.tokens.RecordClientUsageFromBytes(detectClientName(r), raw)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func isStreamingContentType(contentType string) bool {
	return strings.Contains(contentType, "text/event-stream") ||
		strings.Contains(contentType, "application/x-ndjson")
}

func copyAndFlush(dst http.ResponseWriter, src io.Reader) (int64, error) {
	flusher, _ := dst.(http.Flusher)
	buffer := make([]byte, 32*1024)
	var total int64
	for {
		n, err := src.Read(buffer)
		if n > 0 {
			written, writeErr := dst.Write(buffer[:n])
			total += int64(written)
			if flusher != nil {
				flusher.Flush()
			}
			if writeErr != nil {
				return total, writeErr
			}
		}
		if err != nil {
			if err == io.EOF {
				return total, nil
			}
			return total, err
		}
	}
}
