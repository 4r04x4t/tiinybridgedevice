package main

import (
	"context"
	"encoding/json"
	"fmt"
)

// decodeProxyReply decodes a buffered upstream reply in full. It is a
// variable so that tests can count the decodes.
var decodeProxyReply = func(raw []byte) (map[string]any, error) {
	var payload map[string]any
	err := json.Unmarshal(raw, &payload)
	return payload, err
}

// decodedProxyReply decodes a buffered reply of up to 4 MiB once for all the
// checks that read it (tool repair, tool normalisation, structured output),
// instead of once per check. A repair or normalisation replaces the bytes,
// and the next get decodes the new ones.
type decodedProxyReply struct {
	raw     []byte
	payload map[string]any
	err     error
	decoded bool
}

func (reply *decodedProxyReply) get(raw []byte) (map[string]any, error) {
	if reply.decoded && sameBuffer(reply.raw, raw) {
		return reply.payload, reply.err
	}
	reply.raw = raw
	reply.payload, reply.err = decodeProxyReply(raw)
	reply.decoded = true
	return reply.payload, reply.err
}

// reset forgets the decoded form, for example after a check changed it.
func (reply *decodedProxyReply) reset() {
	*reply = decodedProxyReply{}
}

func sameBuffer(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// normalizeToolReply is normalizeToolResponse on the shared decoded reply.
func normalizeToolReply(reply *decodedProxyReply, raw []byte) ([]byte, bool) {
	payload, err := reply.get(raw)
	if err != nil || !normalizeToolPayload(payload) {
		return raw, false
	}
	// The decoded form now differs from raw; whatever happens next, it must
	// not be reused.
	reply.reset()
	normalized, err := json.Marshal(payload)
	if err != nil {
		return raw, false
	}
	return normalized, true
}

// validateStructuredReply is validateStructuredResponseContext on the shared
// decoded reply.
func validateStructuredReply(ctx context.Context, reply *decodedProxyReply, raw []byte, schema map[string]any) error {
	payload, err := reply.get(raw)
	if err != nil {
		return fmt.Errorf("invalid response JSON: %w", err)
	}
	return validateStructuredPayload(ctx, payload, schema)
}

// replyUsageFields are the only parts of a reply that usage counting reads.
// Decoding into them skips the rest (choices, content, embeddings) without
// building it in memory.
type replyUsageFields struct {
	Usage           json.RawMessage `json:"usage"`
	EvalCount       json.RawMessage `json:"eval_count"`
	PromptEvalCount json.RawMessage `json:"prompt_eval_count"`
}

// recordReplyUsage counts the usage of a whole reply exactly as
// RecordClientUsageFromBytes does, but feeds it only the usage fields.
func recordReplyUsage(stats *TokenStats, client string, raw []byte) {
	var fields replyUsageFields
	if json.Unmarshal(raw, &fields) != nil {
		// Not a JSON object, or a usage field of an unexpected type: keep
		// the full decode, which handles every case the same way as before.
		stats.RecordClientUsageFromBytes(client, raw)
		return
	}
	envelope := map[string]json.RawMessage{}
	for key, value := range map[string]json.RawMessage{
		"usage": fields.Usage, "eval_count": fields.EvalCount, "prompt_eval_count": fields.PromptEvalCount,
	} {
		if value != nil {
			envelope[key] = value
		}
	}
	small, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	stats.RecordClientUsageFromBytes(client, small)
}
