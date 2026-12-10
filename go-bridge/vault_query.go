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
