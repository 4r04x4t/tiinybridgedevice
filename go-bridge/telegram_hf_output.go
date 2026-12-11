package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const tgMaxHFStatusEntries = 20

var tgHFStatusFields = []string{
	"id", "name", "import_id", "model_id", "base_model_id", "toolkit_id",
	"status", "import_status", "import_stage", "import_phase", "stage", "stage_status", "progress",
}

func tgHFStatusValue(value any) string {
	switch v := value.(type) {
	case string:
		if v == "" || len(v) > 128 || !isValidModelID(v) || strings.HasPrefix(strings.ToLower(v), "hf_") {
			return ""
		}
		return v
	case float64:
		if v < 0 || v > 100 {
			return ""
		}
		return fmt.Sprint(v)
	default:
		return ""
	}
}

func tgCollectHFStatus(value any, depth int, entries *[]string, empty *bool) {
	if depth > 8 || len(*entries) >= tgMaxHFStatusEntries {
		return
	}
	switch v := value.(type) {
	case []any:
		if len(v) == 0 {
			*empty = true
		}
		for _, item := range v {
			tgCollectHFStatus(item, depth+1, entries, empty)
		}
	case map[string]any:
		if errValue, exists := v["error"]; exists && errValue != nil {
			entry := "error"
			if details, ok := errValue.(map[string]any); ok {
				if code := tgHFStatusValue(details["code"]); code != "" {
					entry += " " + code
				}
			}
			*entries = append(*entries, entry)
			return
		}
		var fields []string
		for _, name := range tgHFStatusFields {
			if text := tgHFStatusValue(v[name]); text != "" {
				fields = append(fields, name+"="+text)
			}
		}
		if len(fields) > 0 {
			*entries = append(*entries, strings.Join(fields, " "))
		}
		for _, name := range []string{"data", "jobs", "items", "results", "imports", "toolkits"} {
			tgCollectHFStatus(v[name], depth+1, entries, empty)
		}
	}
}

func tgFormatHFStatus(ctx context.Context, raw string) string {
	var entries []string
	empty := false
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		tgCollectHFStatus(value, 0, &entries, &empty)
	} else {
		for _, line := range strings.Split(raw, "\n") {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &value) == nil {
				tgCollectHFStatus(value, 0, &entries, &empty)
			}
		}
	}
	if len(entries) == 0 {
		if empty {
			return trCtx(ctx, "telegram.hf_status_empty")
		}
		return trCtx(ctx, "telegram.hf_status_unavailable")
	}
	for i, entry := range entries {
		if entry == "error" || strings.HasPrefix(entry, "error ") {
			entries[i] = trCtx(ctx, "telegram.hf_status_error")
			if code := strings.TrimPrefix(entry, "error"); code != "" {
				entries[i] += " (" + strings.TrimSpace(code) + ")"
			}
		}
	}
	return strings.Join(entries, "\n")
}
