package main

import (
	"context"
	"flag"
	"reflect"
)

// registerGuardrailFlags adds --max-output-tokens and --max-context-chars.
// The router's init script passes both as flags; tiiny-bridge-local and a
// systemd unit have only the environment that settings are saved to.
func registerGuardrailFlags(fs *flag.FlagSet, cfg *Config) {
	fs.IntVar(&cfg.MaxOutputTokens, "max-output-tokens", envIntOr("TIINY_MAX_OUTPUT_TOKENS", 0),
		"Optional cap on max_tokens / max_output_tokens (0 = unlimited)")
	fs.IntVar(&cfg.MaxContextChars, "max-context-chars", envIntOr("TIINY_MAX_CONTEXT_CHARS", 0),
		"Optional max prompt/messages char budget before trimming oldest turns (0 = disabled)")
}

// absentField marks a request field that is not present.
type absentField struct{}

// applyRequestGuardrails runs applyTokenGuardrails and reports whether it
// changed the request map, so that a request it left alone is forwarded as
// sent instead of being decoded and encoded again. A trim is counted in /stats.
func (b *Bridge) applyRequestGuardrails(ctx context.Context, reqMap map[string]any) bool {
	before := guardrailFields(reqMap)
	trimmed := applyTokenGuardrailsContext(ctx, reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars)
	if trimmed {
		b.tokens.RecordTrim()
		return true
	}
	return !reflect.DeepEqual(before, guardrailFields(reqMap))
}

// guardrailFields copies the values applyTokenGuardrails may set apart from
// messages, whose trim it reports itself. The values are numbers in practice,
// so the copy and the comparison are cheap.
func guardrailFields(reqMap map[string]any) [3]any {
	fields := [3]any{absentField{}, absentField{}, absentField{}}
	for i, key := range []string{"max_tokens", "max_output_tokens"} {
		if value, ok := reqMap[key]; ok {
			fields[i] = value
		}
	}
	if options, ok := reqMap["options"].(map[string]any); ok {
		if value, ok := options["num_predict"]; ok {
			fields[2] = value
		}
	}
	return fields
}
