package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// --- Q1: Smart routing (tiiny-auto) ---

func (b *Bridge) resolveSmartModel(reqMap map[string]any) string {
	m, _ := reqMap["model"].(string)
	if !strings.EqualFold(strings.TrimSpace(m), "tiiny-auto") {
		return m
	}
	if b.cfg.DefaultModel != "" {
		return b.cfg.DefaultModel
	}
	if b.cfg.HelperModel != "" {
		return b.cfg.HelperModel
	}
	return m
}

// --- X-FIM: Fill-In-the-Middle completions (/v1/fim/completions) ---

func (b *Bridge) handleFIMCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Model     string `json:"model"`
		Prefix    string `json:"prefix"`
		Suffix    string `json:"suffix"`
		MaxTokens int    `json:"max_tokens"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "invalid json", "type": "invalid_request_error", "code": "invalid_json"}})
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = b.cfg.DefaultModel
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 256
	}
	prompt := "Complete the code between <PRE> and <SUF>. Output ONLY the missing middle code.\n<PRE>\n" + req.Prefix + "\n<SUF>\n" + req.Suffix + "\n<MID>"
	chatBody, _ := json.Marshal(map[string]any{
		"model":       model,
		"messages":    []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens":  maxTok,
		"temperature": 0.1,
		"stream":      false,
	})
	subReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(chatBody)).WithContext(r.Context())
	subReq.Header.Set("Content-Type", "application/json")
	if auth := r.Header.Get("Authorization"); auth != "" {
		subReq.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, subReq)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

