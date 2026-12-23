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

func (b *Bridge) resolveSmartModel(w http.ResponseWriter, r *http.Request, reqMap map[string]any) string {
	m, _ := reqMap["model"].(string)
	if !strings.EqualFold(strings.TrimSpace(m), "tiiny-auto") {
		return m
	}

	hasTools := false
	if tools, ok := reqMap["tools"].([]any); ok && len(tools) > 0 {
		hasTools = true
	}
	_, hasRespFmt := reqMap["response_format"]

	hasVision := false
	totalChars := 0
	if msgs, ok := reqMap["messages"].([]any); ok {
		for _, item := range msgs {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch c := mm["content"].(type) {
			case string:
				totalChars += len(c)
			case []any:
				for _, part := range c {
					if pm, ok := part.(map[string]any); ok {
						if t, _ := pm["type"].(string); t == "image_url" || t == "input_image" {
							hasVision = true
						}
						if txt, _ := pm["text"].(string); txt != "" {
							totalChars += len(txt)
						}
					}
				}
			}
		}
	}

	chosen := ""
	switch {
	case hasVision:
		chosen = b.cfg.VisionModel
		if chosen == "" {
			chosen = b.cfg.DefaultModel
		}
	case !hasTools && !hasRespFmt && totalChars > 0 && totalChars < 400:
		if b.cfg.HelperModel != "" {
			chosen = b.cfg.HelperModel
		} else {
			for _, part := range strings.Split(b.cfg.ComputePlan, ",") {
				kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
				if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "cpu") && strings.TrimSpace(kv[1]) != "" {
					chosen = strings.TrimSpace(kv[1])
					break
				}
			}
		}
	}
	if chosen == "" {
		chosen = b.resolveConfiguredAutoModel(m)
	}
	if b.routes.Get(b.clientTokenName(r)).Mode == routeModeAuto && chosen != "" && !b.codingAgentQualityPassed(chosen) {
		fallback := strings.TrimSpace(b.cfg.DefaultModel)
		if fallback != "" && fallback != chosen {
			chosen = fallback
			if w != nil {
				w.Header().Set("X-Tiiny-Quality-Guard", "default-model")
			}
		}
	}
	if chosen != "" && w != nil {
		w.Header().Set("X-Tiiny-Served-By", "local:"+chosen)
	}
	return chosen
}

func (b *Bridge) codingAgentQualityPassed(model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	modelTestMu.Lock()
	defer modelTestMu.Unlock()
	for index := len(modelTestOrder) - 1; index >= 0; index-- {
		run := modelTestRuns[modelTestOrder[index]]
		if run == nil || run.Suite != "coding-agent" || run.Status != "completed" {
			continue
		}
		found := false
		for _, result := range run.Results {
			if result.Model != model {
				continue
			}
			found = true
			if !result.Passed {
				return false
			}
		}
		if found {
			return true
		}
	}
	return false
}

// --- X-FIM: Fill-In-the-Middle completions (/v1/fim/completions) ---

// callerForwardedHeaders carry the caller's credential, client name and egress
// restriction. An inner chat request on the caller's behalf (FIM, batch items)
// needs all of them: without x-api-key it got a 401, and without the last two
// it gets web tools or the route of another client.
var callerForwardedHeaders = []string{"Authorization", "x-api-key", "X-Tiiny-Client", "X-EGRESS"}

// callerIdentityHeaders copies the callerForwardedHeaders that r carries.
func callerIdentityHeaders(r *http.Request) http.Header {
	headers := http.Header{}
	for _, name := range callerForwardedHeaders {
		if value := r.Header.Get(name); value != "" {
			headers.Set(name, value)
		}
	}
	return headers
}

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
	subReq := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(chatBody)).WithContext(r.Context())
	subReq.Header = callerIdentityHeaders(r)
	subReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, subReq)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}
