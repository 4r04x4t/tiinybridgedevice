package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
)

// vaultQueryError is a failed Vault query: the transport error or the HTTP
// status, with the reply body as detail.
type vaultQueryError struct {
	code   int
	err    error
	detail string
}

func (e *vaultQueryError) Error() string {
	return fmt.Sprintf("Vault query failed (http=%d err=%v): %s", e.code, e.err, limitForwardText(e.detail, tgMaxErrorDetailBytes))
}

func (e *vaultQueryError) Unwrap() error { return e.err }

// vaultQueryAnswer asks the Vault one question. It returns the answer, or an
// error when the Vault could not be reached or answered with an error status,
// so callers never take an error text for knowledge-base content.
func (b *Bridge) vaultQueryAnswer(ctx context.Context, q string) (string, error) {
	code, raw, err := b.tgCallTiinyQuery(ctx, http.MethodGet, "/kb/query", url.Values{"question": {q}}.Encode(), "kb.tiiny.local", nil)
	if err != nil || code >= http.StatusBadRequest {
		return "", &vaultQueryError{code: code, err: err, detail: strings.TrimSpace(string(raw))}
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if ans, ok := parsed["answer"].(string); ok && ans != "" {
			return ans, nil
		}
	}
	return strings.TrimSpace(string(raw)), nil
}

// vaultRAGContext is the Vault answer to add to a prompt as context. On a
// Vault error it logs the error and returns "", so no context is added.
func (b *Bridge) vaultRAGContext(ctx context.Context, query string) string {
	answer, err := b.vaultQueryAnswer(ctx, query)
	if err != nil {
		log.Printf("[rag] Vault query failed, no context added: %v", err)
		return ""
	}
	return answer
}

const (
	vaultRAGPrefix = "Vault KB Context:\n"
	// vaultRAGTruncated ends a Vault context that was cut to fit.
	vaultRAGTruncated = "\n[truncated]"
	// vaultRAGMaxBytes caps the Vault context when no context budget
	// (--max-context-chars) applies; the device reply alone may be 256 KiB.
	vaultRAGMaxBytes = 16 * 1024
	// vaultRAGFitAttempts bounds the cuts fitVaultRAGText tries; one or two
	// are enough in practice. When none fits, no context is added.
	vaultRAGFitAttempts = 8
)

// vaultRAGMessage is the system message that carries the Vault context.
func vaultRAGMessage(text string) map[string]any {
	return map[string]any{"role": "system", "content": vaultRAGPrefix + text}
}

// fitVaultRAGContext cuts the Vault context to the request's budget. With
// --max-context-chars on a guardrail path it gets the room left after the
// leading system/developer messages and the newest turn, measured as the
// context trim measures messages, so that the trim drops only older turns.
// Otherwise it is capped at vaultRAGMaxBytes. It returns "" when no room is
// left.
func (b *Bridge) fitVaultRAGContext(path string, msgs []any, text string) string {
	if b.cfg.MaxContextChars <= 0 || !isGuardrailPath(path) || len(msgs) == 0 {
		return fitVaultRAGText(text, vaultRAGMaxBytes, func(s string) int { return len(s) })
	}
	lead := min(leadingInstructionCount(msgs), len(msgs)-1)
	room := b.cfg.MaxContextChars - estimateMessagesChars(msgs[:lead]) - messageChars(msgs[len(msgs)-1])
	return fitVaultRAGText(text, room, func(s string) int { return messageChars(vaultRAGMessage(s)) })
}

// fitVaultRAGText returns text when size(text) <= limit. Otherwise it cuts
// text on a rune boundary and adds vaultRAGTruncated, so that the result's
// size is at most limit, or returns "" when nothing fits. size may count more
// than one byte per byte (JSON escapes), so each try scales the cut by the
// room the text part may take, and every try cuts more than the last.
func fitVaultRAGText(text string, limit int, size func(string) int) string {
	if len(text) <= limit && size(text) <= limit {
		return text
	}
	base := size(vaultRAGTruncated)
	keep := min(len(text), limit)
	for attempt := 0; attempt < vaultRAGFitAttempts && keep > 0 && limit > base; attempt++ {
		clipped := limitForwardText(text, keep)
		if clipped == "" {
			return ""
		}
		candidate := clipped + vaultRAGTruncated
		got := size(candidate)
		if got <= limit {
			return candidate
		}
		scaled := int64(len(clipped)) * int64(limit-base) / int64(got-base)
		keep = min(int(scaled), len(clipped)-1)
	}
	return ""
}
