package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
)

// tgHFErrorKeys maps the error codes of a failed hf.co/ chat to a
// translated Telegram line.
var tgHFErrorKeys = map[string]string{
	"openwebui_auth_failed": "telegram.hf_openwebui_auth_failed",
	"openwebui_unavailable": "telegram.hf_openwebui_unavailable",
	"model_not_found":       "telegram.hf_model_not_pulled",
	"model_no_tools":        "telegram.hf_model_no_tools",
}

// tgChatErrorText is the Telegram reply for a failed in-process chat: a
// translated line for a known hf.co/ backend failure, else the status and
// the upstream text.
func tgChatErrorText(ctx context.Context, model string, rec *httptest.ResponseRecorder) string {
	var reply struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	if key, ok := tgHFErrorKeys[reply.Error.Code]; ok && strings.HasPrefix(model, "hf.co/") {
		return trCtx(ctx, key, "model", model)
	}
	return fmt.Sprintf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
}
