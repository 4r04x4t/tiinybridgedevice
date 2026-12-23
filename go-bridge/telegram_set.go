package main

import (
	"context"
	"strconv"
	"strings"
)

// tgSetting is one key of the /set command: the variable it saves and the
// parser that turns the typed value into the text the service reads at start.
type tgSetting struct {
	env   string
	parse func(string) (string, bool)
}

var tgSettings = map[string]tgSetting{
	"idle_unload_minutes": {"TIINY_IDLE_UNLOAD_MINUTES", tgSettingNumber},
	"max_output_tokens":   {"TIINY_MAX_OUTPUT_TOKENS", tgSettingNumber},
	"max_context_chars":   {"TIINY_MAX_CONTEXT_CHARS", tgSettingNumber},
	"default_model":       {"TIINY_DEFAULT_MODEL", tgSettingText},
	"web_tools":           {"TIINY_WEB_TOOLS", tgSettingSwitch},
	"tiinyos_compat":      {"TIINYOS_COMPAT", tgSettingSwitch},
	"lan_passthrough":     {"BRIDGE_LAN_PASSTHROUGH", tgSettingSwitch},
	"offline_mode":        {"BRIDGE_OFFLINE", tgSettingSwitch},
	"tls_auto":            {"BRIDGE_TLS_AUTO", tgSettingSwitch},
}

// tgSettingNumber refuses what the flag parser of the service refuses: a bad
// number would end the service at its next start.
func tgSettingNumber(value string) (string, bool) {
	n, err := strconv.Atoi(value)
	return strconv.Itoa(n), err == nil && n >= 0
}

// tgSettingSwitch maps the usual words to "true" and "false", because the
// service reads anything but "true" as off.
func tgSettingSwitch(value string) (string, bool) {
	switch strings.ToLower(value) {
	case "on", "true", "1", "yes":
		return "true", true
	case "off", "false", "0", "no":
		return "false", true
	}
	return "", false
}

func tgSettingText(value string) (string, bool) { return value, true }

func (b *Bridge) tgApplySetting(ctx context.Context, text string) string {
	fields := strings.Fields(strings.TrimPrefix(text, "/set "))
	if len(fields) != 2 {
		return tgUsageFor(ctx, "/set")
	}
	key := fields[0]
	setting, known := tgSettings[key]
	if !known {
		return trCtx(ctx, "telegram.unknown_setting", "key", key)
	}
	value, ok := setting.parse(fields[1])
	if !ok {
		return tgUsageFor(ctx, "/set")
	}
	persisted, err := persistInitEnvVars(map[string]string{setting.env: value})
	return trCtx(ctx, "telegram.setting_saved", "key", key, "value", value, "persisted", strconv.FormatBool(persisted), "error", tgErrText(err))
}
