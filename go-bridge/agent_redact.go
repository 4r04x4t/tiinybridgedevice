package main

import (
	"regexp"
	"strings"
)

// secretKeyNames are the key names whose values are never recorded. They are
// matched as substrings, so "key" also covers api_key and x-api-key and
// "token" covers access_token; the longer names are listed for the reader.
var secretKeyNames = []string{
	"x-api-key", "api_key", "authorization", "bearer", "cookie",
	"passwd", "password", "secret", "token", "key",
}

const (
	redactedMark       = "[REDACTED]"
	maxRecordedArgsLen = 200
)

var (
	secretNamePattern = `(?:authorization|cookie|passwd|password|secret|token|key)`
	// secretPairRE matches `name: value` and `name=value` in JSON, headers,
	// query strings and shell text. A quoted value may lack its closing quote:
	// records are cut before they are redacted.
	secretPairRE = regexp.MustCompile(`(?i)([a-z0-9_.-]*` + secretNamePattern + `[a-z0-9_.-]*\\?["']?\s*[:=]\s*)` +
		`(?:\\?"(?:[^"\\]|\\.)*"?|'[^']*'?|(?:(?:bearer|basic)\s+)?[^\s"'&,;}\]]+)`)
	secretCookieRE = regexp.MustCompile(`(?i)(cookie\\?["']?\s*[:=]\s*)[^\r\n]+`)
	secretBearerRE = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=-]{8,}`)
)

// redactSecretText masks the values of secret-looking keys in free text: a
// task, an error, a tool output. The rest of the text stays readable.
func redactSecretText(text string) string {
	if !mentionsSecretKey(text) {
		return text
	}
	text = secretCookieRE.ReplaceAllString(text, "${1}"+redactedMark)
	text = secretPairRE.ReplaceAllString(text, "${1}"+redactedMark)
	return secretBearerRE.ReplaceAllString(text, "${1} "+redactedMark)
}

func mentionsSecretKey(text string) bool {
	lower := strings.ToLower(text)
	for _, name := range secretKeyNames {
		if strings.Contains(lower, name) {
			return true
		}
	}
	return false
}

// redactToolArgs is stricter than redactSecretText: tool arguments are a
// small blob, so one secret-looking key hides all of them.
func redactToolArgs(raw string) string {
	if mentionsSecretKey(raw) {
		return redactedMark
	}
	if len(raw) > maxRecordedArgsLen {
		return raw[:maxRecordedArgsLen] + "..."
	}
	return raw
}

// redactForRecord prepares free text for a trace or job record: cut first so
// the regular expressions never see megabytes, redact, then enforce the cap
// again because a mask can be longer than the value it replaces.
func redactForRecord(text string, limit int) string {
	return truncateForRecord(redactSecretText(truncateForRecord(text, limit)), limit)
}
