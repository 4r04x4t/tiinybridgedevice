package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

func tgHFImportPayload(text string) (map[string]any, bool) {
	args := strings.Fields(text)
	if len(args) < 2 || len(args) > 4 || !validHFRepoID(args[1]) {
		return nil, false
	}
	payload := map[string]any{"hf_url": "https://huggingface.co/" + args[1]}
	for _, arg := range args[2:] {
		key, value, ok := strings.Cut(arg, "=")
		if !ok || value == "" || len(value) > 128 || !isValidModelID(value) {
			return nil, false
		}
		switch key {
		case "toolkit":
			key = "toolkit_id"
		case "model":
			key = "requested_model_id"
		default:
			return nil, false
		}
		if _, exists := payload[key]; exists {
			return nil, false
		}
		payload[key] = value
	}
	return payload, true
}

func (b *Bridge) tgNativeHFImport(ctx context.Context, text string) string {
	command := tgCommandWord(text)
	payload, ok := tgHFImportPayload(text)
	if !ok {
		return tgUsageFor(ctx, command)
	}
	path := "/router/hf/import"
	if command == "/hf_inspect" {
		path += "/inspect"
	}
	reply := tgFormatHFStatus(ctx, b.tgLocalJSON(ctx, http.MethodPost, path, payload))
	note := trCtx(ctx, "telegram.hf_response_note")
	if command == "/hf_import" {
		note += " " + trCtx(ctx, "telegram.hf_import_jobs_hint")
	}
	return reply + "\n" + note
}

func (b *Bridge) tgHFFiles(ctx context.Context, repo string) string {
	if !validHFRepoID(repo) {
		return tgUsageFor(ctx, "/hf_files")
	}
	query := url.Values{"repo": {repo}}
	reply := b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/files?"+query.Encode(), nil)
	return reply + "\n" + trCtx(ctx, "telegram.hf_response_note")
}
