package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Errors of ensureModelRunning that a request handler turns into a reply.
var (
	errModelNotOnDevice = errors.New("model is not installed on the Tiiny device")
	errModelStartFailed = errors.New("model could not be started on the Tiiny device")
)

// modelAliasTTL is how long an alias such as "default" keeps pointing at the
// model id the device listed for it; a variable so tests can change it.
var modelAliasTTL = time.Minute

// modelAliasCache remembers the last alias the device resolved, so a client
// that always asks for "default" does not cost a model list per request.
type modelAliasCache struct {
	alias  string
	target string
	until  time.Time
}

// modelIDKeys are the fields that name a model in the device's model lists.
// Other fields (aliases, templates, settings) never make a model "installed".
var modelIDKeys = []string{"id", "model", "model_id", "fullname", "name"}

// nativeModelIDKeys is the order in which an entry of the native list
// (/api/v1/models) names the model it starts: fullname, then name, as the
// rest of the bridge reads that list. Its "id" may be an internal number.
var nativeModelIDKeys = []string{"fullname", "name", "model", "model_id", "id"}

// deviceModelLookup is what the device's model lists say about one name.
type deviceModelLookup struct {
	readable bool   // every list was read and decoded
	target   string // the model id the name is or stands for; "" when unknown
}

// ensureModelRunning starts model on the device when it is not running. An
// alias the device lists (such as "default") is started by the id it stands
// for. It returns errModelNotOnDevice when the device's lists were read and do
// not know the name, and errModelStartFailed when a swap (unload_all, then
// start) did not help; other failures return nil and leave the request to the
// device.
func (b *Bridge) ensureModelRunning(ctx context.Context, model string) error {
	model = strings.TrimSpace(model)
	if model == "" || !isSafeDeviceModelName(model) {
		return nil
	}
	b.state.modelMu.Lock()
	defer b.state.modelMu.Unlock()

	base := b.activeDeviceURL()
	if base == nil {
		return nil
	}
	if target, ok := b.cachedModelAlias(model); ok {
		model = target
	}
	if b.deviceModelIsRunning(ctx, base, model) {
		return nil
	}
	lookup := b.lookupDeviceModel(ctx, base, model)
	if lookup.target == "" && lookup.readable {
		log.Printf("[autoload] model %q is not installed on the device; not unloading other models", model)
		return fmt.Errorf("%w: %s", errModelNotOnDevice, model)
	}
	if lookup.target != "" && lookup.target != model {
		if !isSafeDeviceModelName(lookup.target) {
			return nil
		}
		log.Printf("[autoload] model %q is an alias of %q", model, lookup.target)
		b.rememberModelAlias(model, lookup.target)
		model = lookup.target
		if b.deviceModelIsRunning(ctx, base, model) {
			return nil
		}
	}
	return b.startDeviceModel(ctx, base, model, lookup.target != "")
}

// rememberModelAlias caches the model id an alias stands for. The caller
// holds modelMu.
func (b *Bridge) rememberModelAlias(alias, target string) {
	b.state.modelAlias = modelAliasCache{alias: alias, target: target, until: time.Now().Add(modelAliasTTL)}
}

// cachedModelAlias returns the model id a recently resolved alias stands for.
// The caller holds modelMu.
func (b *Bridge) cachedModelAlias(model string) (string, bool) {
	cache := b.state.modelAlias
	if cache.alias != model || cache.target == "" || time.Now().After(cache.until) {
		return "", false
	}
	return cache.target, true
}

func (b *Bridge) deviceModelIsRunning(ctx context.Context, base *url.URL, model string) bool {
	code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models/running", base.Host, nil)
	return err == nil && code < http.StatusBadRequest && isModelRunning(raw, model)
}

// startDeviceModel starts model and waits until it runs. Only an installed
// model whose start failed for a reason a swap can fix (memory, busy device)
// is retried after unload_all; nothing else unloads the running models.
func (b *Bridge) startDeviceModel(ctx context.Context, base *url.URL, model string, installed bool) error {
	log.Printf("[autoload] model %q not running; starting on Tiiny...", model)
	startPath := fmt.Sprintf("/api/v1/models/%s/start", model)
	code, _, err := b.callDevice(ctx, base, http.MethodPost, startPath, base.Host, []byte("{}"))
	if err == nil && code < http.StatusBadRequest {
		b.waitForDeviceModel(ctx, base, model)
		return nil
	}
	if !installed || !swapCanFixModelStart(code, err) {
		log.Printf("[autoload] start of %q failed (http=%d err=%v); not unloading other models", model, code, err)
		return nil
	}
	log.Printf("[autoload] start failed (http=%d err=%v); swapping via unload_all -> start...", code, err)
	_, _, _ = b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
	time.Sleep(modelSwapPause)
	code, _, err = b.callDevice(ctx, base, http.MethodPost, startPath, base.Host, []byte("{}"))
	if err != nil || code >= http.StatusBadRequest {
		log.Printf("[autoload] start of %q failed again after unload_all (http=%d err=%v)", model, code, err)
		return fmt.Errorf("%w: %s", errModelStartFailed, model)
	}
	b.waitForDeviceModel(ctx, base, model)
	return nil
}

// swapCanFixModelStart reports whether unloading the other models could let
// a failed start succeed. A refused name or request cannot be fixed that way.
func swapCanFixModelStart(code int, err error) bool {
	if err != nil {
		return true
	}
	switch code {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return false
	}
	return code >= http.StatusBadRequest
}

func (b *Bridge) waitForDeviceModel(ctx context.Context, base *url.URL, model string) {
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(modelPollInterval):
		}
		if b.deviceModelIsRunning(ctx, base, model) {
			log.Printf("[autoload] model %q is now running", model)
			return
		}
	}
}

// lookupDeviceModel finds model in the device's native list, then in its
// OpenAI list (where aliases such as "default" are listed). A list that cannot
// be read makes the result not readable, so nothing is refused on a guess.
func (b *Bridge) lookupDeviceModel(ctx context.Context, base *url.URL, model string) deviceModelLookup {
	openaiHost := base.Host
	if b.openaiURL != nil {
		openaiHost = b.openaiURL.Host
	}
	lists := []struct {
		path, host string
		idKeys     []string
	}{
		{"/api/v1/models", base.Host, nativeModelIDKeys},
		{"/v1/models", openaiHost, modelIDKeys},
	}
	result := deviceModelLookup{readable: true}
	for _, list := range lists {
		code, raw, err := b.callDevice(ctx, base, http.MethodGet, list.path, list.host, nil)
		entries, ok := decodeDeviceModelList(raw)
		if err != nil || code >= http.StatusBadRequest || !ok {
			result.readable = false
			continue
		}
		if target := findDeviceModel(entries, model, list.idKeys); target != "" {
			result.target = target
			return result
		}
	}
	return result
}

// decodeDeviceModelList reads {"data":[...]} or a bare array of model objects.
func decodeDeviceModelList(raw []byte) ([]map[string]any, bool) {
	var wrapped struct {
		Data *[]map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Data != nil {
		return *wrapped.Data, true
	}
	var bare []map[string]any
	if json.Unmarshal(raw, &bare) == nil && bare != nil {
		return bare, true
	}
	return nil, false
}

// findDeviceModel returns model when an entry names it, the entry's id (read
// by idKeys) when model is one of its aliases, and "" when the list does not
// know it.
func findDeviceModel(entries []map[string]any, model string, idKeys []string) string {
	for _, entry := range entries {
		if deviceModelEntryNames(entry, model) {
			return model
		}
	}
	for _, entry := range entries {
		if deviceModelEntryHasAlias(entry, model) {
			return deviceModelEntryID(entry, idKeys)
		}
	}
	return ""
}

func deviceModelEntryNames(entry map[string]any, model string) bool {
	for _, key := range modelIDKeys {
		if value, _ := entry[key].(string); value == model {
			return true
		}
	}
	return false
}

func deviceModelEntryHasAlias(entry map[string]any, model string) bool {
	if alias, _ := entry["alias"].(string); alias == model {
		return true
	}
	aliases, _ := entry["aliases"].([]any)
	for _, item := range aliases {
		if alias, _ := item.(string); alias == model {
			return true
		}
	}
	return false
}

func deviceModelEntryID(entry map[string]any, idKeys []string) string {
	for _, key := range idKeys {
		if value, _ := entry[key].(string); strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// writeModelStartError answers a request whose model cannot be started.
func writeModelStartError(w http.ResponseWriter, err error) {
	if errors.Is(err, errModelNotOnDevice) {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "model_not_found", err.Error())
		return
	}
	writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "model_start_failed", err.Error())
}

// isOllamaUpstreamHost reports whether host is the Ollama upstream's own Host
// header (the /ollama/* route and the ollama.* subdomain). When the Ollama and
// OpenAI upstreams share a host the two cannot be told apart, so it is false.
func (b *Bridge) isOllamaUpstreamHost(host string) bool {
	if b.ollamaURL == nil || host == "" || !strings.EqualFold(host, b.ollamaURL.Host) {
		return false
	}
	return b.openaiURL == nil || !strings.EqualFold(host, b.openaiURL.Host)
}
