package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type hfResolveResult struct {
	Repo           string           `json:"repo"`
	Format         string           `json:"format"`
	Verdict        string           `json:"verdict"`
	Reason         string           `json:"reason,omitempty"`
	ToolkitMatch   string           `json:"toolkit_match,omitempty"`
	BaseModel      string           `json:"base_model,omitempty"`
	Architectures  []string         `json:"architectures,omitempty"`
	Gated          bool             `json:"gated,omitempty"`
	Quants         map[string]int64 `json:"quants,omitempty"`
	ShardedGroups  map[string]int   `json:"sharded_groups,omitempty"`
	RecommendedCmd string           `json:"recommended_cmd,omitempty"`
	CachedAt       time.Time        `json:"-"`
}

var (
	hfOracleMu    sync.Mutex
	hfOracleCache = map[string]hfResolveResult{}
	hfShardRe     = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)
	hfBaseURL     = "https://huggingface.co"
)

var toolkitBaseMap = map[string]string{
	"qwen/qwen3.6-35b-a3b":              "qwen3.6-35b-a3b",
	"qwen/qwen3.5-9b":                   "qwen3.5-9b",
	"qwen/qwen3-4b-instruct-2507":       "qwen3-4b-instruct-2507",
	"tongyi-mai/z-image-turbo":          "Z-Image-Turbo",
	"black-forest-labs/flux.2-klein-4b": "FLUX.2-klein-4B",
	"baidu/ernie-image-turbo":           "ERNIE-Image-Turbo",
}

func (b *Bridge) ollamaMaxModelBytes() int64 {
	gb := b.cfg.OllamaMaxModelGB
	if gb <= 0 {
		gb = 30
	}
	return int64(gb) * 1024 * 1024 * 1024
}

// validHFRepoID accepts exactly "owner/name" in the characters HuggingFace
// allows. The name is placed in a request URL, so anything else (dot
// segments, "?", "#", "%", spaces, extra segments) could change its path or
// query while the caller's HuggingFace token is attached.
func validHFRepoID(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return false
	}
	for _, part := range []string{owner, name} {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "/") || !isValidModelID(part) {
			return false
		}
	}
	return true
}

func (b *Bridge) resolveHFRepo(ctx context.Context, repo, hfToken string) (hfResolveResult, int, error) {
	repo = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(repo, "https://huggingface.co/"), "hf.co/"))
	repo = strings.Split(repo, ":")[0]
	repo = strings.Trim(repo, "/")
	if !validHFRepoID(repo) {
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
	hfHost := req.URL.Hostname()
	resp, err := hfHTTPClient(15*time.Second, hfHost).Do(req)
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
		res.Verdict, res.Reason = ggufFitVerdict(res.Quants, maxBytes)
	case len(res.ShardedGroups) > 0:
		res.Format = "gguf-sharded"
		res.Verdict = "needs_merge"
		res.Reason = "Repository contains only sharded GGUF files, which cannot be pulled; merge them on a host and publish the result as a single-file GGUF repository"
		res.RecommendedCmd = fmt.Sprintf("./scripts/gguf-merge-import.sh %s", repo)
	case hasSafetensors:
		res.Format = "safetensors"
		res.Verdict = "needs_conversion"
		res.Reason = "No GGUF found and base model is not in Tiiny's 6-model NPU whitelist (use a repository that already offers a single-file GGUF)"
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

// ggufFitVerdict judges the GGUF variants against the RAM ceiling. A size of
// 0 means HuggingFace published none; that is "unknown", never "fits".
func ggufFitVerdict(quants map[string]int64, maxBytes int64) (verdict, reason string) {
	unknown := false
	for _, size := range quants {
		if size > 0 && size <= maxBytes {
			return "ollama_runnable", "Single-file GGUF fits host RAM ceiling"
		}
		unknown = unknown || size <= 0
	}
	if unknown {
		return "unverified", "HuggingFace publishes no size for the GGUF files; the host RAM limit cannot be verified"
	}
	return "unsupported", fmt.Sprintf("All GGUF variants exceed %d GB host RAM limit", maxBytes/(1024*1024*1024))
}

// hfPullProblem says why a pull must not start. A 409 means the check could
// not be completed and the caller may override it; a 400 is a definite no.
type hfPullProblem struct {
	status  int
	code    string
	message string
}

func unverifiedHFPull(reason string) *hfPullProblem {
	return &hfPullProblem{http.StatusConflict, "hf_preflight_unverified",
		"Could not verify that the model fits: " + reason + `. Pass "skip_preflight": true to pull anyway.`}
}

// hfQuantLabel returns the quantisation part of a GGUF file or shard group
// name in lower case: "Llama-3.2-1B-Instruct-Q4_K_M.gguf" gives "q4_k_m".
func hfQuantLabel(name string) string {
	base := strings.TrimSuffix(strings.ToLower(name), ".gguf")
	return base[strings.LastIndexAny(base, "-./")+1:]
}

// hfPullCandidates lists the entries of res.Quants that pulling the given
// tag may fetch. Without a tag Ollama takes Q4_K_M when the repository has
// it and otherwise chooses a file itself, so every file is a candidate then.
func hfPullCandidates(res hfResolveResult, tag string) []string {
	tag = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(tag)), ".gguf")
	explicit := tag != "" && tag != "latest"
	if !explicit {
		tag = "q4_k_m"
	}
	var exact, loose, all []string
	for name := range res.Quants {
		low := strings.TrimSuffix(strings.ToLower(name), ".gguf")
		all = append(all, name)
		if hfQuantLabel(name) == tag || low == tag {
			exact = append(exact, name)
		} else if strings.Contains(low, tag) {
			loose = append(loose, name)
		}
	}
	picked := all
	switch {
	case len(exact) > 0:
		picked = exact
	case len(loose) > 0:
		picked = loose
	case explicit:
		picked = nil
	}
	sort.Strings(picked)
	return picked
}

// hfPullPreflight checks the file that the pull of model ("hf.co/owner/repo"
// with an optional ":tag") will fetch, not just any file of the repository.
func (b *Bridge) hfPullPreflight(ctx context.Context, model string) *hfPullProblem {
	repo, tag, _ := strings.Cut(strings.TrimPrefix(model, "hf.co/"), ":")
	res, _, err := b.resolveHFRepo(ctx, repo, "")
	if isRouterOfflineError(err) {
		logEvent("warn", "hf_preflight_router_offline", "router cannot reach HuggingFace; pull sent to the Tiiny without a size check", map[string]any{"repo": repo, "error": err.Error()})
		return &hfPullProblem{code: hfCodeRouterOffline}
	}
	if err != nil {
		return unverifiedHFPull("HuggingFace could not be asked about " + repo + " (" + err.Error() + ")")
	}
	candidates := hfPullCandidates(res, tag)
	if len(candidates) == 0 {
		return unverifiedHFPull(fmt.Sprintf("%s has no GGUF file for the tag %q", repo, tag))
	}
	return judgeHFPullCandidates(res, candidates, b.ollamaMaxModelBytes())
}

func judgeHFPullCandidates(res hfResolveResult, candidates []string, maxBytes int64) *hfPullProblem {
	var sharded, unknown, tooLarge []string
	for _, name := range candidates {
		switch size := res.Quants[name]; {
		case res.ShardedGroups[name] > 0:
			sharded = append(sharded, name)
		case size <= 0:
			unknown = append(unknown, name)
		case size > maxBytes:
			tooLarge = append(tooLarge, name)
		}
	}
	const gib = 1024 * 1024 * 1024
	switch {
	case len(sharded)+len(unknown)+len(tooLarge) == 0:
		return nil
	case len(sharded) == len(candidates):
		return &hfPullProblem{http.StatusBadRequest, "sharded_gguf_unsupported",
			fmt.Sprintf("%s is split into shards; merge it on a host (./scripts/gguf-merge-import.sh %s) and publish the result as a single-file GGUF repository", sharded[0], res.Repo)}
	case len(tooLarge) == len(candidates):
		return &hfPullProblem{http.StatusBadRequest, "model_too_large",
			fmt.Sprintf("%s (%.1f GB) exceeds the %d GB host RAM limit", tooLarge[0], float64(res.Quants[tooLarge[0]])/gib, maxBytes/gib)}
	case len(candidates) == 1:
		return unverifiedHFPull("HuggingFace publishes no size for " + candidates[0])
	}
	return unverifiedHFPull("the request does not single out one file and not every candidate is known to fit; name a quantisation such as :Q4_K_M")
}

func (b *Bridge) handleRouterHFResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET, POST")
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
	if isRouterOfflineError(err) {
		writeHFFetchError(w, err, status, "hf_resolve_failed")
		return
	}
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
	if inner := embeddedIPv4(ip); inner != nil && isBlockedSSRFIP(inner) {
		return true
	}
	// Block CGNAT 100.64.0.0/10 (Tailscale/ISP shared address space)
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	// The router's own WAN and global IPv6 addresses, and LAN hosts on a
	// global IPv6 prefix, are public by the tests above but local in fact.
	return isLocalInterfaceIP(ip)
}

// embeddedIPv4 returns the IPv4 address inside an IPv6 transition address:
// NAT64 64:ff9b::/96, 6to4 2002::/16 and the deprecated IPv4-compatible
// ::a.b.c.d. Such an address can reach the IPv4 host through a gateway, so
// the IPv4 address is checked as well. It returns nil for anything else.
func embeddedIPv4(ip net.IP) net.IP {
	ip16 := ip.To16()
	if ip16 == nil || ip.To4() != nil {
		return nil
	}
	switch {
	case nat64Prefix.Contains(ip16):
		return net.IP(append([]byte{}, ip16[12:16]...))
	case ip16[0] == 0x20 && ip16[1] == 0x02:
		return net.IP(append([]byte{}, ip16[2:6]...))
	case ipv4CompatiblePrefix.Contains(ip16):
		return net.IP(append([]byte{}, ip16[12:16]...))
	}
	return nil
}

var (
	nat64Prefix          = mustParseCIDR("64:ff9b::/96")
	ipv4CompatiblePrefix = mustParseCIDR("::/96")
)

func mustParseCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

func validatePublicFetchURL(rawURL string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid http/https URL")
	}
	if isOpenWebUIBackendPort(u.Port()) {
		return nil, fmt.Errorf("port 9891 is forbidden by SSRF policy")
	}
	if allowPrivate {
		return u, nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return nil, fmt.Errorf("private/local URLs are blocked by SSRF policy")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedSSRFIP(ip) {
			return nil, fmt.Errorf("private/metadata IP URLs are blocked by SSRF policy")
		}
	}
	return u, nil
}

// handleRouterHFOllamaPullURL is a placeholder for importing a GGUF from a
// URL. It never pulled anything, yet answered 202 "validated" and pointed at
// a CLI upload that the bridge itself refuses (OpenWebUI is a private
// backend). It now says so, after the same input checks and without
// contacting the URL or starting OpenWebUI.
func (b *Bridge) handleRouterHFOllamaPullURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	var body struct {
		URL   string `json:"url"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || body.URL == "" || body.Model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "url and model are required")
		return
	}
	if _, err := validatePublicFetchURL(body.URL, b.cfg.AllowPrivateURLs); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "ssrf_blocked", err.Error())
		return
	}
	writeOpenAIError(w, http.StatusNotImplemented, "server_error", "not_implemented",
		"Importing a GGUF from a URL is not implemented; nothing was downloaded. Pull a single-file GGUF repository with POST /router/hf/ollama/pull instead.")
}

func (b *Bridge) handleRouterHFOllamaSharded(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "POST")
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
	sizeUnknown := []string{}
	for grp, sz := range res.Quants {
		if body.Quant != "" && !strings.Contains(strings.ToLower(grp), strings.ToLower(body.Quant)) {
			continue
		}
		if sz <= 0 {
			sizeUnknown = append(sizeUnknown, grp)
		}
		if sz > maxBytes {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": fmt.Sprintf("sharded quant %s (%d GB) exceeds %d GB host RAM limit", grp, sz/(1024*1024*1024), maxBytes/(1024*1024*1024)), "type": "invalid_request_error", "code": "model_too_large"}})
			return
		}
	}
	sort.Strings(sizeUnknown)
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":           res.Repo,
		"sharded_groups": res.ShardedGroups,
		"quants":         res.Quants,
		// Groups without a published size: the RAM limit was not checked for them.
		"size_unverified": sizeUnknown,
		"host_script":     fmt.Sprintf("./scripts/gguf-merge-import.sh %s %s", res.Repo, body.Quant),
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
		"count":             len(items),
		"max_ollama_ram_gb": b.ollamaMaxModelBytes() / (1024 * 1024 * 1024),
		"models":            items,
	})
}
