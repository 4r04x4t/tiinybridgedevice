package main

import (
	"context"
	"reflect"
)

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
