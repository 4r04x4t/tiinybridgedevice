package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// When the Tiiny's Ollama refuses an hf.co/ model for lack of RAM, the bridge
// frees memory and retries the request once (--hf-make-room):
//   off    - never; the caller gets 507 model_too_large_for_memory
//   ollama - unload other loaded Ollama models, the one expiring first first
//   all    - also stop the running NPU models and the web apps other than
//            OpenWebUI and its Ollama
// A model larger than the Tiiny's whole RAM is refused at once.

const (
	hfMakeRoomOff    = "off"
	hfMakeRoomOllama = "ollama"
	hfMakeRoomAll    = "all"
)

// hfFreedHeader names what the bridge freed for a request.
const hfFreedHeader = "X-Tiiny-Freed"

// hfDefaultUsableRAM is the Tiiny's host RAM as Ollama reports it (32.1 GiB),
// used when its system status does not give a total.
const hfDefaultUsableRAM = int64(321) * (1 << 30) / 10

// maxHFFreedJSONBytes is the largest JSON reply the bridge adds the
// tiiny_freed field to; a larger one only gets the header.
const maxHFFreedJSONBytes = 1 << 20

var hfMemSizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([KMGT]i?B|B)$`)

func validHFMakeRoom(mode string) bool {
	return mode == "" || mode == hfMakeRoomOff || mode == hfMakeRoomOllama || mode == hfMakeRoomAll
}

func (b *Bridge) hfMakeRoomMode() string {
	b.state.mu.RLock()
	mode := b.cfg.HFMakeRoom
	b.state.mu.RUnlock()
	if mode == "" {
		return hfMakeRoomOllama
	}
	return mode
}

type hfNoMakeRoomKey struct{}

// withoutMakeRoom marks the bridge's own requests made while freeing memory,
// so they never start another round.
func withoutMakeRoom(ctx context.Context) context.Context {
	return context.WithValue(ctx, hfNoMakeRoomKey{}, true)
}

// parseMemSize reads "61.3 GiB" or "7 GB" as bytes.
func parseMemSize(text string) (int64, bool) {
	match := hfMemSizePattern.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	units := map[string]float64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
		"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40}
	return int64(value * units[match[2]]), true
}

// parseHFMemoryError returns the required and available bytes of Ollama's
// "requires more system memory (X) than is available (Y)".
func parseHFMemoryError(detail string) (required, available int64, ok bool) {
	match := hfMemoryPattern.FindStringSubmatch(detail)
	if match == nil {
		return 0, 0, false
	}
	required, okRequired := parseMemSize(match[1])
	available, okAvailable := parseMemSize(match[2])
	return required, available, okRequired && okAvailable
}

func formatGiB(n int64) string {
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// hfFreedReport is what one make-room round did.
type hfFreedReport struct {
	Items      []string
	Bytes      int64
	Impossible bool
}

func (r hfFreedReport) summary() string { return strings.Join(r.Items, "; ") }

// hfMakeRoomTransport retries an hf.co/ request once after freeing memory
// when Ollama refuses it for lack of RAM.
type hfMakeRoomTransport struct {
	base   *http.Transport
	bridge *Bridge
}

func (t *hfMakeRoomTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp.StatusCode < http.StatusBadRequest || !t.bridge.mayMakeRoom(req) {
		return resp, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	required, available, ok := parseHFMemoryError(upstreamErrorDetail(raw))
	if !ok {
		return resp, nil
	}
	report := t.bridge.makeRoom(req.Context(), requestModel(req), required, available)
	if len(report.Items) == 0 {
		return resp, nil
	}
	retry, err := cloneRequestWithBody(req)
	if err != nil {
		return resp, nil
	}
	second, err := t.base.RoundTrip(retry)
	if err != nil {
		return nil, err
	}
	markFreed(second, report.summary())
	return second, nil
}

func (b *Bridge) mayMakeRoom(req *http.Request) bool {
	skip, _ := req.Context().Value(hfNoMakeRoomKey{}).(bool)
	return !skip && req.Method == http.MethodPost && req.GetBody != nil &&
		strings.HasPrefix(req.URL.Path, "/ollama/") && b.hfMakeRoomMode() != hfMakeRoomOff
}

func cloneRequestWithBody(req *http.Request) (*http.Request, error) {
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	retry := req.Clone(req.Context())
	retry.Body = body
	return retry, nil
}

// requestModel is the "model" of a JSON request body, or "".
func requestModel(req *http.Request) string {
	body, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer body.Close()
	var payload struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&payload)
	return payload.Model
}

// markFreed tells the caller what was freed: always a header, and for a
// small JSON object reply also a tiiny_freed field.
func markFreed(resp *http.Response, summary string) {
	resp.Header.Set(hfFreedHeader, summary)
	if resp.StatusCode >= http.StatusBadRequest || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHFFreedJSONBytes+1))
	_ = resp.Body.Close()
	if err == nil && len(raw) <= maxHFFreedJSONBytes {
		raw = withJSONField(raw, "tiiny_freed", summary)
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
}

// withJSONField adds key to a JSON object; anything else is returned as is.
func withJSONField(raw []byte, key, value string) []byte {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return raw
	}
	encoded, _ := json.Marshal(value)
	object[key] = encoded
	out, err := json.Marshal(object)
	if err != nil {
		return raw
	}
	return out
}

// makeRoom frees at least required-available bytes for model as the mode
// allows. One round runs at a time.
func (b *Bridge) makeRoom(ctx context.Context, model string, required, available int64) hfFreedReport {
	b.makeRoomMu.Lock()
	defer b.makeRoomMu.Unlock()
	ctx = withoutMakeRoom(ctx)
	mode := b.hfMakeRoomMode()
	var report hfFreedReport
	if total := b.tiinyTotalRAM(ctx); required > total {
		report.Impossible = true
		logEvent("warn", "hf_make_room", "model can never fit in the Tiiny's RAM", map[string]any{
			"model": model, "required": formatGiB(required), "total": formatGiB(total)})
		return report
	}
	need := required - available
	b.unloadOllamaModels(ctx, model, need, &report)
	if report.Bytes < need && mode == hfMakeRoomAll {
		b.stopNPUModels(ctx, &report)
		b.stopOtherWebApps(ctx, &report)
	}
	if len(report.Items) > 0 {
		logEvent("info", "hf_make_room", "freed memory for an hf.co model", map[string]any{"model": model, "freed": report.summary()})
		recordAudit(nil, "hf_make_room", "ok", model+": "+report.summary())
	}
	return report
}

// hfLoadedModel is one entry of Ollama's /api/ps.
type hfLoadedModel struct {
	Name      string `json:"name"`
	Model     string `json:"model"`
	Size      int64  `json:"size"`
	SizeVRAM  int64  `json:"size_vram"`
	ExpiresAt string `json:"expires_at"`
}

func (b *Bridge) ollamaLoadedModels(ctx context.Context) ([]hfLoadedModel, error) {
	status, raw, err := b.ollamaStateCall(withoutMakeRoom(ctx), http.MethodGet, "/ollama/api/ps", nil)
	if err != nil {
		return nil, err
	}
	if status >= http.StatusBadRequest {
		return nil, fmt.Errorf("Ollama /api/ps: HTTP %d", status)
	}
	var reply struct {
		Models []hfLoadedModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	sort.SliceStable(reply.Models, func(i, j int) bool {
		return expiryTime(reply.Models[i].ExpiresAt).Before(expiryTime(reply.Models[j].ExpiresAt))
	})
	return reply.Models, nil
}

func expiryTime(text string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func (m hfLoadedModel) id() string {
	if m.Name != "" {
		return m.Name
	}
	return m.Model
}

// unloadOllamaModel frees one model's RAM (keep_alive 0).
func (b *Bridge) unloadOllamaModel(ctx context.Context, name string) error {
	body, _ := json.Marshal(map[string]any{"model": name, "prompt": "", "keep_alive": 0, "stream": false})
	status, raw, err := b.ollamaStateCall(withoutMakeRoom(ctx), http.MethodPost, "/ollama/api/generate", body)
	if err == nil && status >= http.StatusBadRequest {
		err = fmt.Errorf("HTTP %d: %s", status, upstreamErrorDetail(raw))
	}
	return err
}

func (b *Bridge) unloadOllamaModels(ctx context.Context, keep string, need int64, report *hfFreedReport) {
	loaded, err := b.ollamaLoadedModels(ctx)
	if err != nil {
		return
	}
	for _, model := range loaded {
		if report.Bytes >= need {
			return
		}
		if model.id() == keep || b.unloadOllamaModel(ctx, model.id()) != nil {
			continue
		}
		report.Bytes += model.Size
		report.Items = append(report.Items, fmt.Sprintf("unloaded Ollama model %s (%s)", model.id(), formatGiB(model.Size)))
	}
}

func hfMakeRoomOrDefault(mode string) string {
	if mode == "" {
		return hfMakeRoomOllama
	}
	return mode
}
