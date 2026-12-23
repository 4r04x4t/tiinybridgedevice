package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- P7: Unified /v1/models catalog (10s cache) ---

var (
	modelsCacheMu    sync.Mutex
	modelsCacheBytes []byte
	modelsCacheUntil time.Time
	modelsCacheKey   string
)

func (b *Bridge) handleUnifiedModels(w http.ResponseWriter, r *http.Request) {
	cacheKey := unifiedModelsCacheKey(b)
	modelsCacheMu.Lock()
	if modelsCacheKey == cacheKey && time.Now().Before(modelsCacheUntil) && len(modelsCacheBytes) > 0 {
		cached := modelsCacheBytes
		modelsCacheMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(cached)
		return
	}
	modelsCacheMu.Unlock()

	merged := []map[string]any{}
	if b.openaiURL != nil {
		base := b.activeDeviceURL()
		if base == nil {
			base = b.openaiURL
		}
		status, raw, requestErr := b.callDeviceQueryLimited(r.Context(), base, http.MethodGet, "/v1/models", r.URL.RawQuery, b.openaiURL.Host, nil, 512*1024)
		if requestErr == nil && status < http.StatusBadRequest {
			var npu struct {
				Data []map[string]any `json:"data"`
			}
			if json.Unmarshal(raw, &npu) == nil {
				for _, m := range npu.Data {
					if _, has := m["owned_by"]; !has {
						m["owned_by"] = "tiiny-npu"
					}
					merged = append(merged, m)
				}
			}
		}
	}

	if len(merged) == 0 && b.openaiURL != nil {
		merged = append(merged, b.installedChatModels(r)...)
	}
	ollamaModels, owuiErr := b.ollamaListedModels(r)
	merged = append(merged, ollamaModels...)

	out, _ := json.Marshal(map[string]any{"object": "list", "data": merged})
	w.Header().Set("Content-Type", "application/json")
	if owuiErr != nil {
		// Say why the hf.co/ models are missing, and do not cache the list:
		// they are back as soon as OpenWebUI answers again.
		w.Header().Set(openWebUIListErrorHeader, owuiErr.Error())
		_, _ = w.Write(out)
		return
	}
	modelsCacheMu.Lock()
	modelsCacheBytes = out
	modelsCacheUntil = time.Now().Add(10 * time.Second)
	modelsCacheKey = cacheKey
	modelsCacheMu.Unlock()

	_, _ = w.Write(out)
}

func unifiedModelsCacheKey(b *Bridge) string {
	key := ""
	if b.openaiURL != nil {
		key = b.openaiURL.String()
	}
	if b.owuiKnownUp.IsZero() {
		return key
	}
	return key + "|" + b.owuiKnownUp.UTC().Format(time.RFC3339Nano)
}

// --- P9: Per-client RPM/TPD quotas ---

type clientQuotaBucket struct {
	minuteStart time.Time
	minCount    int
	dayStart    time.Time
	// dayBaseline is the client's cumulative token count when the current
	// day started; the daily quota applies to what was used since then.
	dayBaseline int64
}

var (
	quotaMu      sync.Mutex
	quotaBuckets = map[string]*clientQuotaBucket{}
	quotaNow     = time.Now
)

func parseClientTokenLimits(spec, tok string) (name string, rpm int, tpd int64, ok bool) {
	if spec == "" || tok == "" {
		return "", 0, 0, false
	}
	for _, entry := range strings.Split(spec, ",") {
		segs := strings.Split(strings.TrimSpace(entry), ":")
		kv := strings.SplitN(segs[0], "=", 2)
		if len(kv) != 2 {
			continue
		}
		n, secret := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		if n == "" || secret == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) != 1 {
			continue
		}
		for _, opt := range segs[1:] {
			if strings.HasPrefix(opt, "rpm=") {
				rpm, _ = strconv.Atoi(strings.TrimPrefix(opt, "rpm="))
			} else if strings.HasPrefix(opt, "tpd=") {
				tpd, _ = strconv.ParseInt(strings.TrimPrefix(opt, "tpd="), 10, 64)
			}
		}
		return strings.ToLower(n), rpm, tpd, true
	}
	return "", 0, 0, false
}

func (b *Bridge) checkClientQuota(r *http.Request) (bool, string) {
	tok := extractClientBearerOrKey(r)
	name, rpm, tpd, ok := parseClientTokenLimits(b.cfg.ClientTokens, tok)
	if !ok || (rpm <= 0 && tpd <= 0) {
		return true, ""
	}
	now := quotaNow()
	used := b.tokens.ClientTotal(name)
	quotaMu.Lock()
	defer quotaMu.Unlock()
	bk, exists := quotaBuckets[name]
	if !exists {
		if len(quotaBuckets) >= 64 {
			quotaBuckets = map[string]*clientQuotaBucket{}
		}
		bk = &clientQuotaBucket{minuteStart: now, dayStart: now}
		quotaBuckets[name] = bk
	}
	if now.Sub(bk.minuteStart) >= time.Minute {
		bk.minuteStart = now
		bk.minCount = 0
	}
	if now.Sub(bk.dayStart) >= 24*time.Hour || used < bk.dayBaseline {
		bk.dayStart = now
		bk.dayBaseline = used
	}
	if rpm > 0 && bk.minCount >= rpm {
		return false, "client RPM quota exceeded"
	}
	if tpd > 0 && used-bk.dayBaseline >= tpd {
		return false, "client daily token quota exceeded"
	}
	bk.minCount++
	return true, ""
}

// --- P13: POST /v1/rerank ---

func cosineSim(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func (b *Bridge) fetchEmbeddings(ctx context.Context, model string, inputs []string) ([][]float64, int, error) {
	body, _ := json.Marshal(map[string]any{"model": model, "input": inputs})
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/embeddings", "")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	req.Host = hostHeader
	req.Header.Set("Content-Type", "application/json")
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, &upstreamStatusError{status: resp.StatusCode, message: string(raw)}
	}
	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, http.StatusBadGateway, err
	}
	out := make([][]float64, len(inputs))
	for _, d := range parsed.Data {
		if d.Index >= 0 && d.Index < len(out) {
			out[d.Index] = d.Embedding
		}
	}
	return out, http.StatusOK, nil
}

func (b *Bridge) handleRerank(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&req); err != nil || req.Query == "" || len(req.Documents) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "query and documents are required", "type": "invalid_request_error", "code": "invalid_request"}})
		return
	}
	if len(req.Documents) > 64 {
		req.Documents = req.Documents[:64]
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = b.pickInstalledModelByType(r.Context(), "embedding")
	}
	inputs := append([]string{req.Query}, req.Documents...)
	vecs, code, err := b.fetchEmbeddings(r.Context(), model, inputs)
	if err != nil && code == http.StatusBadGateway && b.writeLockedDiskError(w) {
		return
	}
	if err != nil || len(vecs) < 2 {
		msg := "embedding error"
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, code, map[string]any{"error": map[string]any{"message": msg, "type": "server_error", "code": "rerank_failed"}})
		return
	}
	type rankItem struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
		Document       string  `json:"document"`
	}
	results := make([]rankItem, 0, len(req.Documents))
	for i, doc := range req.Documents {
		results = append(results, rankItem{
			Index:          i,
			RelevanceScore: cosineSim(vecs[0], vecs[i+1]),
			Document:       doc,
		})
	}
	sort.Slice(results, func(i, j int) bool { return results[i].RelevanceScore > results[j].RelevanceScore })
	if req.TopN > 0 && req.TopN < len(results) {
		results = results[:req.TopN]
	}
	writeJSON(w, http.StatusOK, map[string]any{"model": model, "results": results})
}

// --- P15: Config backup export & import ---

func (b *Bridge) handleRouterConfigExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	inc := r.URL.Query().Get("include_secrets") == "1"
	cfg := map[string]any{
		"listen":              b.cfg.ListenAddr,
		"local_domain":        b.cfg.LocalDomain,
		"device_ip":           b.cfg.DeviceIP,
		"wifi_ip":             b.cfg.WifiIP,
		"default_model":       b.cfg.DefaultModel,
		"helper_model":        b.cfg.HelperModel,
		"pinned_model":        b.getPinnedModel(),
		"model_map":           b.cfg.ModelMap,
		"fallback_chain":      b.cfg.FallbackChain,
		"max_output_tokens":   b.cfg.MaxOutputTokens,
		"max_context_chars":   b.cfg.MaxContextChars,
		"idle_unload_minutes": b.cfg.IdleUnloadMinutes,
		"web_tools":           b.cfg.WebTools,
		"offline_mode":        b.cfg.OfflineMode,
		"agents":              b.agents.List(),
	}
	if inc {
		cfg["bridge_token_set"] = b.cfg.BridgeToken != ""
		cfg["tiiny_key_set"] = b.auth.Get() != ""
	}
	w.Header().Set("Content-Disposition", `attachment; filename="tiiny-bridge-config.json"`)
	writeJSON(w, http.StatusOK, cfg)
}

// configImportRequest is a backup made by GET /router/config/export. The
// settings it shares with POST /router/settings go through the same save
// path; the deployment addresses are read only to report them as skipped.
type configImportRequest struct {
	routerSettingsRequest
	ModelMap      *string           `json:"model_map"`
	FallbackChain *string           `json:"fallback_chain"`
	PinnedModel   *string           `json:"pinned_model"`
	Agents        []AgentDefinition `json:"agents"`
	Listen        json.RawMessage   `json:"listen"`
	LocalDomain   json.RawMessage   `json:"local_domain"`
	DeviceIP      json.RawMessage   `json:"device_ip"`
	WifiIP        json.RawMessage   `json:"wifi_ip"`
}

// normalize trims the string settings and refuses model IDs that the pin
// route would refuse, before anything is changed.
func (in *configImportRequest) normalize() bool {
	for _, field := range []*string{in.DefaultModel, in.HelperModel, in.PinnedModel} {
		if field == nil {
			continue
		}
		*field = strings.TrimSpace(*field)
		if !isValidModelID(*field) {
			return false
		}
	}
	for _, field := range []*string{in.ModelMap, in.FallbackChain} {
		if field != nil {
			*field = strings.TrimSpace(*field)
		}
	}
	return true
}

// skippedKeys lists the deployment-specific keys found in the backup. They
// are never applied: a backup from another router must not move the listen
// address or the device addresses.
func (in *configImportRequest) skippedKeys() []string {
	skipped := []string{}
	for _, field := range []struct {
		key string
		raw json.RawMessage
	}{{"listen", in.Listen}, {"local_domain", in.LocalDomain}, {"device_ip", in.DeviceIP}, {"wifi_ip", in.WifiIP}} {
		if len(field.raw) > 0 {
			skipped = append(skipped, field.key)
		}
	}
	return skipped
}

// applyConfigImport changes the runtime settings and returns the environment
// variables to persist for them.
func (b *Bridge) applyConfigImport(in configImportRequest) map[string]string {
	b.state.mu.Lock()
	env := applyRouterSettings(&b.cfg, in.routerSettingsRequest)
	for _, field := range []struct {
		value, target *string
		key           string
	}{
		{in.ModelMap, &b.cfg.ModelMap, "TIINY_MODEL_MAP"},
		{in.FallbackChain, &b.cfg.FallbackChain, "TIINY_FALLBACK_CHAIN"},
	} {
		if field.value != nil {
			*field.target = *field.value
			env[field.key] = *field.value
		}
	}
	b.state.mu.Unlock()
	if in.PinnedModel != nil {
		b.SetPinnedModel(*in.PinnedModel) // empty clears the pin
		env["TIINY_PINNED_MODEL"] = *in.PinnedModel
	}
	if b.agents != nil {
		for _, d := range in.Agents {
			if strings.TrimSpace(d.Name) != "" {
				b.agents.Upsert(d) // the agent store persists itself
			}
		}
	}
	return env
}

func (b *Bridge) handleRouterConfigImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "POST")
		return
	}
	var in configImportRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&in); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON body")
		return
	}
	if !in.normalize() {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_model_id", "Invalid model ID characters")
		return
	}
	env := b.applyConfigImport(in)
	persisted, note := true, ""
	if len(env) > 0 {
		var pErr error
		if persisted, pErr = persistInitEnvVars(env); pErr != nil {
			note = pErr.Error()
		}
	}
	if note != "" {
		recordAudit(r, "config_import", "persist_failed", note)
	} else {
		recordAudit(r, "config_import", "ok", "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": true, "persisted": persisted, "persist_note": note, "skipped": in.skippedKeys()})
}

func applySecurityHeaders(w http.ResponseWriter, isHTML bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if isHTML {
		w.Header().Set("Content-Security-Policy", webUIContentSecurityPolicy)
	}
}

var _ = bytes.Buffer{}

// installedChatModels lists the chat models installed on the device. The
// device's /v1/models lists only running models, so with nothing running a
// client would see an empty list; a request for an installed model starts it.
func (b *Bridge) installedChatModels(r *http.Request) []map[string]any {
	base := b.activeDeviceURL()
	if base == nil {
		base = b.openaiURL
	}
	code, raw, err := b.callDevice(r.Context(), base, http.MethodGet, "/api/v1/models", base.Host, nil)
	entries, ok := decodeDeviceModelList(raw)
	if err != nil || code >= http.StatusBadRequest || !ok {
		return nil
	}
	var out []map[string]any
	for _, m := range entries {
		id, _ := m["id"].(string)
		kind, _ := m["type"].(string)
		if id == "" || (kind != "Text Generation" && kind != "Image-Text-to-Text") {
			continue
		}
		out = append(out, map[string]any{"id": id, "object": "model", "owned_by": "tiiny-npu", "status": "installed"})
	}
	return out
}
