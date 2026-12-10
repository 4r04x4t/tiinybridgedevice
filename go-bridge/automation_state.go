package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Prompt presets and outgoing webhooks are admin-defined and change rarely,
// so each store is written whole to the private state directory (0600 file,
// 0700 dir) on every change and read back once at start. A saved file is
// trusted no more than an API call: entries the API would refuse are dropped
// on load, so a hand-edited file cannot bypass the API rules or caps.

const (
	automationStateVersion = 1
	presetsStateFile       = "presets.json"
	webhooksStateFile      = "webhooks.json"

	maxPresets      = 32
	maxPresetBytes  = 32 * 1024 // request body cap of POST /router/presets
	maxWebhooks     = 16
	maxWebhookBytes = 16 * 1024 // request body cap of POST /router/webhooks

	// Flash budget of each whole file. The router overlay has well under
	// 1 MiB free and an atomic write briefly needs room for the old file and
	// its replacement, so these stay far below cap times entry size; a change
	// that would pass them is refused with 507 like an oversized entry.
	maxPresetsFileBytes  = 128 * 1024
	maxWebhooksFileBytes = 64 * 1024

	// maxLoggedDrops bounds the per-entry log lines of one load; the rest
	// are counted in one summary line.
	maxLoggedDrops = 8
)

var (
	errAutomationStateTooLarge = errors.New("the saved form would exceed its size cap")
	errAutomationNoChange      = errors.New("nothing changed")
	errPresetLimit             = errors.New("preset limit reached")
	errWebhookLimit            = errors.New("webhook limit reached")

	// automationSaveMu keeps file writes in the same order as the changes.
	automationSaveMu sync.Mutex
)

// automationFile names a state file and the size caps that the API and the
// loader share for it.
type automationFile struct {
	name     string
	entryCap int
	fileCap  int
}

var (
	presetsFile  = automationFile{name: presetsStateFile, entryCap: maxPresetBytes, fileCap: maxPresetsFileBytes}
	webhooksFile = automationFile{name: webhooksStateFile, entryCap: maxWebhookBytes, fileCap: maxWebhooksFileBytes}
)

type automationStateDoc struct {
	Version int               `json:"version"`
	Entries []json.RawMessage `json:"entries"`
}

func builtinPresets() map[string]PromptPreset {
	return map[string]PromptPreset{
		"concise":        {Name: "concise", SystemPrompt: "Be concise and direct.", Temperature: 0.2, MaxTokens: 512},
		"coder":          {Name: "coder", SystemPrompt: "You are an expert systems engineer. Provide clean code.", Temperature: 0.1, MaxTokens: 2048},
		"security_audit": {Name: "security_audit", SystemPrompt: "Analyze authorized security tool outputs/logs defensively: summarize findings, severity, false positives, and concrete remediations.", Temperature: 0.1, MaxTokens: 2048},
	}
}

// marshalNoEscape keeps '<', '>' and '&' literal, so a saved entry is about
// as large as the request body that created it.
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// encodeAutomationState refuses a store whose entries the loader would drop
// for size, or whose file would pass its flash budget, so whatever the API
// accepted fits on flash and loads after a restart.
func encodeAutomationState[T any](store map[string]T, spec automationFile) ([]byte, error) {
	keys := make([]string, 0, len(store))
	for key := range store {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	doc := automationStateDoc{Version: automationStateVersion, Entries: make([]json.RawMessage, 0, len(keys))}
	for _, key := range keys {
		raw, err := marshalNoEscape(store[key])
		if err != nil {
			return nil, err
		}
		if len(raw) > spec.entryCap {
			return nil, errAutomationStateTooLarge
		}
		doc.Entries = append(doc.Entries, raw)
	}
	raw, err := marshalNoEscape(doc)
	if err == nil && len(raw) > spec.fileCap {
		return nil, errAutomationStateTooLarge
	}
	return raw, err
}

// commitAutomationChange applies change to a copy of *store under mu and,
// when it can be saved, makes the copy current and writes the file. A failed
// write keeps the change in memory and logs one line (no entry content).
func commitAutomationChange[T any](mu *sync.Mutex, store *map[string]T, spec automationFile, change func(map[string]T) error) error {
	automationSaveMu.Lock()
	defer automationSaveMu.Unlock()
	mu.Lock()
	next := make(map[string]T, len(*store)+1)
	for key, value := range *store {
		next[key] = value
	}
	err := change(next)
	var raw []byte
	if err == nil {
		raw, err = encodeAutomationState(next, spec)
	}
	if err != nil {
		mu.Unlock()
		if errors.Is(err, errAutomationNoChange) {
			return nil
		}
		return err
	}
	*store = next
	mu.Unlock()
	if err := writePrivateStateAtomic(spec.name, raw); err != nil {
		log.Printf("[automation] %s was not saved; the change is kept in memory only: %v", spec.name, err)
	}
	return nil
}

// readAutomationState returns the entries of a saved state file. ok is false
// when the file is missing, unreadable, too large or of another version;
// that case is logged in one line and the caller keeps its built-in set.
func readAutomationState(area string, spec automationFile) ([]json.RawMessage, bool) {
	name, maxBytes := spec.name, int64(spec.fileCap)
	dir, err := ensurePrivateStateDir()
	if err != nil {
		log.Printf("[%s] private state unavailable; using the built-in set: %v", area, err)
		return nil, false
	}
	file, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("[%s] no saved %s; using the built-in set", area, name)
		return nil, false
	}
	if err != nil {
		log.Printf("[%s] ignoring %s: unreadable", area, name)
		return nil, false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || info.Size() > maxBytes {
		log.Printf("[%s] ignoring %s: unreadable or larger than %d bytes", area, name, maxBytes)
		return nil, false
	}
	var doc automationStateDoc
	if err := json.NewDecoder(io.LimitReader(file, maxBytes)).Decode(&doc); err != nil {
		log.Printf("[%s] ignoring %s: not valid JSON", area, name)
		return nil, false
	}
	if doc.Version != automationStateVersion {
		log.Printf("[%s] ignoring %s: version %d, want %d", area, name, doc.Version, automationStateVersion)
		return nil, false
	}
	return doc.Entries, true
}

// loadDrops logs dropped entries by index and reason, never their content.
type loadDrops struct {
	area string
	n    int
}

func (d *loadDrops) drop(index int, reason string) {
	d.n++
	if d.n <= maxLoggedDrops {
		log.Printf("[%s] dropping saved entry %d: %s", d.area, index, reason)
	}
}

func (d *loadDrops) finish(kept int) {
	if d.n > maxLoggedDrops {
		log.Printf("[%s] dropped %d more saved entries", d.area, d.n-maxLoggedDrops)
	}
	log.Printf("[%s] loaded %d saved entries", d.area, kept)
}

// loadAutomationState restores the saved presets and webhooks. It runs once
// at start, before the server accepts requests.
func (b *Bridge) loadAutomationState() {
	loadPresetState()
	b.loadWebhookState()
}

func loadPresetState() {
	entries, ok := readAutomationState("presets", presetsFile)
	if !ok {
		return
	}
	drops := loadDrops{area: "presets"}
	loaded := make(map[string]PromptPreset, maxPresets)
	for i, raw := range entries {
		preset, reason := validSavedPreset(raw, loaded)
		if reason != "" {
			drops.drop(i, reason)
			continue
		}
		loaded[preset.Name] = preset
	}
	presetsMu.Lock()
	presetStore = loaded
	presetsMu.Unlock()
	drops.finish(len(loaded))
}

// validSavedPreset applies the rules of POST /router/presets to one entry.
func validSavedPreset(raw json.RawMessage, loaded map[string]PromptPreset) (PromptPreset, string) {
	var preset PromptPreset
	if len(raw) > maxPresetBytes {
		return preset, "larger than the API body cap"
	}
	if err := json.Unmarshal(raw, &preset); err != nil {
		return preset, "not a valid preset"
	}
	preset.Name = strings.TrimSpace(preset.Name)
	if preset.Name == "" {
		return preset, "preset name is empty"
	}
	if _, dup := loaded[preset.Name]; dup {
		return preset, "duplicate preset name"
	}
	if len(loaded) >= maxPresets {
		return preset, "over the preset cap"
	}
	return preset, ""
}

// loadWebhookState restores the saved webhooks. URLs may carry credentials,
// so log lines name only the entry index and the reason.
func (b *Bridge) loadWebhookState() {
	entries, ok := readAutomationState("webhooks", webhooksFile)
	if !ok {
		return
	}
	drops := loadDrops{area: "webhooks"}
	loaded := make(map[string]WebhookSub, maxWebhooks)
	for i, raw := range entries {
		sub, reason := b.validSavedWebhook(raw, loaded)
		if reason != "" {
			drops.drop(i, reason)
			continue
		}
		loaded[sub.ID] = sub
	}
	webhooksMu.Lock()
	webhookStore = loaded
	webhooksMu.Unlock()
	drops.finish(len(loaded))
}

// validSavedWebhook applies the rules of POST /router/webhooks, including the
// SSRF policy of the running configuration, to one entry.
func (b *Bridge) validSavedWebhook(raw json.RawMessage, loaded map[string]WebhookSub) (WebhookSub, string) {
	var sub WebhookSub
	if len(raw) > maxWebhookBytes {
		return sub, "larger than the API body cap"
	}
	err := json.Unmarshal(raw, &sub)
	sub.URL = strings.TrimSpace(sub.URL)
	if err != nil || sub.URL == "" {
		return sub, "no valid webhook url"
	}
	if _, err := validatePublicFetchURL(sub.URL, b.cfg.AllowPrivateURLs); err != nil {
		return sub, "url refused by the SSRF policy or not http/https"
	}
	if sub.ID == "" {
		sub.ID = randID("wh")
	}
	if _, dup := loaded[sub.ID]; dup {
		return sub, "duplicate webhook id"
	}
	if len(loaded) >= maxWebhooks {
		return sub, "over the webhook cap"
	}
	return sub, ""
}
