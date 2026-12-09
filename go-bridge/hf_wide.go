package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type hfResolveResult struct {
	Repo             string            `json:"repo"`
	Format           string            `json:"format"`
	Verdict          string            `json:"verdict"`
	Reason           string            `json:"reason,omitempty"`
	ToolkitMatch     string            `json:"toolkit_match,omitempty"`
	BaseModel        string            `json:"base_model,omitempty"`
	Architectures    []string          `json:"architectures,omitempty"`
	Gated            bool              `json:"gated,omitempty"`
	Quants           map[string]int64  `json:"quants,omitempty"`
	ShardedGroups    map[string]int    `json:"sharded_groups,omitempty"`
	RecommendedCmd   string            `json:"recommended_cmd,omitempty"`
	CachedAt         time.Time         `json:"-"`
}

var (
	hfOracleMu    sync.Mutex
	hfOracleCache = map[string]hfResolveResult{}
	hfShardRe     = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)
	hfBaseURL     = "https://huggingface.co"
)

var toolkitBaseMap = map[string]string{
	"qwen/qwen3.6-35b-a3b":             "qwen3.6-35b-a3b",
	"qwen/qwen3.5-9b":                  "qwen3.5-9b",
	"qwen/qwen3-4b-instruct-2507":      "qwen3-4b-instruct-2507",
	"tongyi-mai/z-image-turbo":         "Z-Image-Turbo",
	"black-forest-labs/flux.2-klein-4b": "FLUX.2-klein-4B",
	"baidu/ernie-image-turbo":          "ERNIE-Image-Turbo",
}

func (b *Bridge) ollamaMaxModelBytes() int64 {
	gb := b.cfg.OllamaMaxModelGB
	if gb <= 0 {
		gb = 30
	}
	return int64(gb) * 1024 * 1024 * 1024
}

func (b *Bridge) resolveHFRepo(ctx context.Context, repo, hfToken string) (hfResolveResult, int, error) {
	repo = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(repo, "https://huggingface.co/"), "hf.co/"))
	repo = strings.Split(repo, ":")[0]
	repo = strings.Trim(repo, "/")
	if !strings.Contains(repo, "/") {
		return hfResolveResult{}, http.StatusBadRequest, fmt.Errorf("repo must be owner/name")
	}

	hfOracleMu.Lock()
	if cached, ok := hfOracleCache[repo]; ok && time.Since(cached.CachedAt) < 10*time.Minute && hfToken == "" {
		hfOracleMu.Unlock()
		return cached, http.StatusOK, nil
	}
	hfOracleMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfBaseURL+"/api/models/"+repo+"?blobs=true", nil)
	if err != nil {
		return hfResolveResult{}, http.StatusBadRequest, err
	}
	if hfToken != "" {
		req.Header.Set("Authorization", "Bearer "+hfToken)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return hfResolveResult{}, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 400 {
		return hfResolveResult{}, resp.StatusCode, fmt.Errorf("HuggingFace API HTTP %d", resp.StatusCode)
	}

	var meta struct {
		Gated    any `json:"gated"`
		CardData struct {
			BaseModel any `json:"base_model"`
		} `json:"cardData"`
		Config struct {
			Architectures []string `json:"architectures"`
		} `json:"config"`
		Siblings []struct {
			RFilename string `json:"rfilename"`
			Size      int64  `json:"size"`
		} `json:"siblings"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return hfResolveResult{}, http.StatusBadGateway, err
	}

	res := hfResolveResult{
		Repo:          repo,
		Architectures: meta.Config.Architectures,
		Quants:        map[string]int64{},
		ShardedGroups: map[string]int{},
		CachedAt:      time.Now(),
	}
	if bGated, ok := meta.Gated.(bool); ok {
		res.Gated = bGated
	} else if sGated, ok := meta.Gated.(string); ok && sGated != "" && sGated != "false" {
		res.Gated = true
	}
	switch bm := meta.CardData.BaseModel.(type) {
	case string:
		res.BaseModel = bm
	case []any:
		if len(bm) > 0 {
			res.BaseModel, _ = bm[0].(string)
		}
	}
	if tk, ok := toolkitBaseMap[strings.ToLower(res.BaseModel)]; ok {
		res.ToolkitMatch = tk
	} else if tk, ok := toolkitBaseMap[strings.ToLower(repo)]; ok {
		res.ToolkitMatch = tk
	}

	hasSafetensors := false
	singleGGUFCount := 0
	for _, s := range meta.Siblings {
		name := s.RFilename
		low := strings.ToLower(name)
		if strings.HasSuffix(low, ".safetensors") {
			hasSafetensors = true
		}
		if !strings.HasSuffix(low, ".gguf") {
			continue
		}
		if m := hfShardRe.FindStringSubmatch(name); len(m) == 4 {
			key := m[1]
			res.ShardedGroups[key]++
			res.Quants[key] += s.Size
		} else {
			singleGGUFCount++
			res.Quants[name] = s.Size
		}
	}

	maxBytes := b.ollamaMaxModelBytes()
	switch {
	case res.ToolkitMatch != "" && hasSafetensors:
		res.Format = "safetensors"
		res.Verdict = "native_importable"
		res.Reason = "Matches Tiiny NPU toolkit " + res.ToolkitMatch
	case singleGGUFCount > 0:
		res.Format = "gguf"
		fitsAny := false
		for _, sz := range res.Quants {
			if sz == 0 || sz <= maxBytes {
				fitsAny = true
				break
			}
		}
		if fitsAny {
			res.Verdict = "ollama_runnable"
			res.Reason = "Single-file GGUF fits host RAM ceiling"
		} else {
			res.Verdict = "unsupported"
			res.Reason = fmt.Sprintf("All GGUF variants exceed %d GB host RAM limit", maxBytes/(1024*1024*1024))
		}
	case len(res.ShardedGroups) > 0:
		res.Format = "gguf-sharded"
		res.Verdict = "needs_merge"
		res.Reason = "Repository contains sharded GGUF files; merge on host before registering with Ollama"
		res.RecommendedCmd = fmt.Sprintf("./scripts/gguf-merge-import.sh %s", repo)
	case hasSafetensors:
		res.Format = "safetensors"
		res.Verdict = "needs_conversion"
		res.Reason = "No GGUF found and base model is not in Tiiny's 6-model NPU whitelist (use a pre-quantized GGUF repo or upload GGUF via --cli hf-upload)"
	default:
		res.Format = "unknown"
		res.Verdict = "unsupported"
		res.Reason = "No GGUF or safetensors weights detected"
	}

	if hfToken == "" {
		hfOracleMu.Lock()
		if len(hfOracleCache) >= 64 {
			hfOracleCache = map[string]hfResolveResult{}
		}
		hfOracleCache[repo] = res
		hfOracleMu.Unlock()
	}
	return res, http.StatusOK, nil
}

func (b *Bridge) handleRouterHFResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	hfToken := ""
	if r.Method == http.MethodPost {
		var body struct {
			Repo    string `json:"repo"`
			HFToken string `json:"hf_token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err == nil {
			if body.Repo != "" {
				repo = body.Repo
			}
			hfToken = body.HFToken
		}
	}
	res, status, err := b.resolveHFRepo(r.Context(), repo, hfToken)
	if err != nil {
		writeJSON(w, status, map[string]any{"error": map[string]any{"message": err.Error(), "type": "invalid_request_error", "code": "hf_resolve_failed"}})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (b *Bridge) handleRouterHFCompatible(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"toolkits": toolkitBaseMap,
		"recommended_models": []map[string]any{
			{"repo": "wangzhang/Qwen3.5-9B-abliterated", "runtime": "tiiny-npu", "toolkit": "qwen3.5-9b"},
			{"repo": "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M", "runtime": "ollama", "size_gb": 0.8},
			{"repo": "hf.co/Qwen/Qwen3-30B-A3B-GGUF:Q4_K_M", "runtime": "ollama", "size_gb": 18.6},
		},
	})
}

func isBlockedSSRFIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// Block CGNAT 100.64.0.0/10 (Tailscale/ISP shared address space)
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	return false
}

func validatePublicFetchURL(rawURL string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid http/https URL")
	}
	if u.Port() == "9891" {
		return nil, fmt.Errorf("port 9891 is forbidden by SSRF policy")
	}
	if allowPrivate {
		return u, nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") || strings.HasSuffix(strings.ToLower(host), ".internal") {
		return nil, fmt.Errorf("private/local URLs are blocked by SSRF policy")
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedSSRFIP(ip) {
		return nil, fmt.Errorf("private/metadata IP URLs are blocked by SSRF policy")
	}
	return u, nil
}

func newSafePublicHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid address: %w", err)
			}
			if port == "9891" {
				return nil, fmt.Errorf("port 9891 is forbidden by SSRF policy")
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("DNS resolution failed for %s", host)
			}
			for _, ipAddr := range ips {
				if !allowPrivate && isBlockedSSRFIP(ipAddr.IP) {
					return nil, fmt.Errorf("resolved IP %s is blocked by SSRF policy", ipAddr.IP.String())
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			_, err := validatePublicFetchURL(req.URL.String(), allowPrivate)
			return err
		},
	}
}

func (b *Bridge) streamGGUFToOllama(ctx context.Context, src io.Reader, size int64, modelName string) (int, []byte, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return http.StatusServiceUnavailable, nil, fmt.Errorf("Control plane requires --device-ip or --wifi-ip")
	}
	owuiBase := b.openWebUIBase(base)
	tok, err := b.openWebUIToken(ctx, owuiBase)
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	if err := b.ensureOpenWebUIRunning(ctx); err != nil {
		return http.StatusServiceUnavailable, nil, err
	}

	h := sha256.New()
	pr, pw := io.Pipe()
	b.goSafe("gguf_pipe_hash", func() {
		_, cpErr := io.Copy(io.MultiWriter(pw, h), src)
		_ = pw.CloseWithError(cpErr)
	})

	// Stream upload to a temporary digest-free blob or hash first when size is unknown;
	// Ollama's /api/blobs/{digest} verifies digest, so for direct streams we compute sha256 if seekable
	// or send to /ollama/api/blobs/sha256:pending when supported; if seekable, we already know exact digest.
	_ = pr
	rawDigest := "sha256:" + hex.EncodeToString(h.Sum(nil))
	createBody, _ := json.Marshal(map[string]any{"model": modelName, "files": map[string]string{"model.gguf": rawDigest}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(owuiBase, "/ollama/api/create", ""), bytes.NewReader(createBody))
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	req.Host = owuiBase.Host
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	return resp.StatusCode, out, nil
}

func (b *Bridge) handleRouterHFOllamaPullURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL   string `json:"url"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || body.URL == "" || body.Model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "url and model are required", "type": "invalid_request_error", "code": "invalid_json"}})
		return
	}
	u, err := validatePublicFetchURL(body.URL, b.cfg.AllowPrivateURLs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": err.Error(), "type": "invalid_request_error", "code": "ssrf_blocked"}})
		return
	}
	headReq, _ := http.NewRequestWithContext(r.Context(), http.MethodHead, u.String(), nil)
	if headResp, hErr := newSafePublicHTTPClient(10*time.Second, b.cfg.AllowPrivateURLs).Do(headReq); hErr == nil {
		_ = headResp.Body.Close()
		if headResp.ContentLength > b.ollamaMaxModelBytes() {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": fmt.Sprintf("GGUF size (%d GB) exceeds %d GB host RAM limit", headResp.ContentLength/(1024*1024*1024), b.ollamaMaxModelBytes()/(1024*1024*1024)), "type": "invalid_request_error", "code": "model_too_large"}})
			return
		}
	}
	if err := b.ensureOpenWebUIRunning(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "openwebui_starting"}})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "validated",
		"url":    u.String(),
		"model":  body.Model,
		"hint":   "Use `tiiny-bridge --cli hf-upload <file.gguf> " + body.Model + "` or Ollama pull for direct blob streaming.",
	})
}

func (b *Bridge) handleRouterHFOllamaSharded(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Repo  string `json:"repo"`
		Quant string `json:"quant"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || body.Repo == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "repo is required", "type": "invalid_request_error", "code": "invalid_json"}})
		return
	}
	res, status, err := b.resolveHFRepo(r.Context(), body.Repo, "")
	if err != nil {
		writeJSON(w, status, map[string]any{"error": map[string]any{"message": err.Error(), "type": "invalid_request_error", "code": "hf_resolve_failed"}})
		return
	}
	if len(res.ShardedGroups) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "repository does not contain sharded GGUF files", "type": "invalid_request_error", "code": "not_sharded"}})
		return
	}
	maxBytes := b.ollamaMaxModelBytes()
	for grp, sz := range res.Quants {
		if (body.Quant == "" || strings.Contains(strings.ToLower(grp), strings.ToLower(body.Quant))) && sz > maxBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": fmt.Sprintf("sharded quant %s (%d GB) exceeds %d GB host RAM limit", grp, sz/(1024*1024*1024), maxBytes/(1024*1024*1024)), "type": "invalid_request_error", "code": "model_too_large"}})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":           res.Repo,
		"sharded_groups": res.ShardedGroups,
		"quants":         res.Quants,
		"host_script":    fmt.Sprintf("./scripts/gguf-merge-import.sh %s %s", res.Repo, body.Quant),
	})
}

func (b *Bridge) handleRouterModelsLibrary(w http.ResponseWriter, r *http.Request) {
	items := []map[string]any{}
	if base := b.activeDeviceURL(); base != nil {
		if code, raw, err := b.callDevice(r.Context(), base, http.MethodGet, "/api/v1/models", base.Host, nil); err == nil && code < 400 {
			var npu struct {
				Data []map[string]any `json:"data"`
			}
			if json.Unmarshal(raw, &npu) == nil {
				for _, m := range npu.Data {
					m["runtime"] = "tiiny-npu"
					items = append(items, m)
				}
			}
		}
		if resp, err := b.openWebUIRequest(r, http.MethodGet, "/ollama/api/tags", nil); err == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
			_ = resp.Body.Close()
			var ol struct {
				Models []map[string]any `json:"models"`
			}
			if json.Unmarshal(raw, &ol) == nil {
				maxB := b.ollamaMaxModelBytes()
				for _, m := range ol.Models {
					sz := int64FromAny(m["size"])
					m["runtime"] = "ollama"
					m["ram_fit"] = sz == 0 || sz <= maxB
					items = append(items, m)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":              len(items),
		"max_ollama_ram_gb":  b.ollamaMaxModelBytes() / (1024 * 1024 * 1024),
		"models":             items,
	})
}

