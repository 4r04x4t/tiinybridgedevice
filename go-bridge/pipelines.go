package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

type PipelineStep struct {
	Kind   string `json:"kind"` // llm | image | tts | vault
	Model  string `json:"model,omitempty"`
	Prompt string `json:"prompt,omitempty"`
}

type PipelineDef struct {
	Name  string         `json:"name"`
	Steps []PipelineStep `json:"steps"`
}

var (
	pipelinesMu   sync.Mutex
	pipelineStore = map[string]PipelineDef{
		"illustrated_answer": {
			Name: "illustrated_answer",
			Steps: []PipelineStep{
				{Kind: "llm", Prompt: "{{input}}"},
				{Kind: "image", Prompt: "{{prev}}"},
			},
		},
		"vault_qa": {
			Name: "vault_qa",
			Steps: []PipelineStep{
				{Kind: "vault", Prompt: "{{input}}"},
				{Kind: "llm", Prompt: "Context:\n{{prev}}\n\nQuestion: {{input}}"},
			},
		},
	}
)

func (b *Bridge) handleRouterPipelines(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		pipelinesMu.Lock()
		list := make([]PipelineDef, 0, len(pipelineStore))
		for _, p := range pipelineStore {
			list = append(list, p)
		}
		pipelinesMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"pipelines": list})
	case http.MethodPost:
		var req struct {
			Name  string         `json:"name"`
			Input string         `json:"input"`
			Model string         `json:"model"`
			Steps []PipelineStep `json:"steps"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid json")
			return
		}
		steps := req.Steps
		if len(steps) == 0 && req.Name != "" {
			pipelinesMu.Lock()
			if def, ok := pipelineStore[req.Name]; ok {
				steps = def.Steps
			}
			pipelinesMu.Unlock()
		}
		if len(steps) == 0 {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "pipeline_steps_required", "pipeline steps or known name required")
			return
		}
		if len(steps) > 6 {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "too_many_steps", "max 6 pipeline steps allowed")
			return
		}
		results, err := b.executePipeline(r.Context(), steps, req.Input, req.Model)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "pipeline_step_failed"},
				"steps": results,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "steps": results})
	default:
		writeMethodNotAllowed(w, "GET, POST")
	}
}

func (b *Bridge) executePipeline(ctx context.Context, steps []PipelineStep, input, defaultModel string) ([]map[string]any, error) {
	prev := input
	out := make([]map[string]any, 0, len(steps))
	for i, st := range steps {
		prompt := strings.ReplaceAll(st.Prompt, "{{input}}", input)
		prompt = strings.ReplaceAll(prompt, "{{prev}}", prev)
		if prompt == "" {
			prompt = prev
		}
		model := st.Model
		if model == "" {
			model = defaultModel
		}
		var stepRes string
		var err error
		switch strings.ToLower(st.Kind) {
		case "llm":
			if model == "" {
				model = b.cfg.DefaultModel
			}
			body, _ := json.Marshal(map[string]any{
				"model":    model,
				"messages": []map[string]string{{"role": "user", "content": prompt}},
				"stream":   false,
			})
			req := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			if b.cfg.BridgeToken != "" {
				req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
			}
			rec := httptest.NewRecorder()
			b.ServeHTTP(rec, req)
			if rec.Code >= 400 {
				err = fmt.Errorf("step %d (llm) HTTP %d: %s", i, rec.Code, rec.Body.String())
			} else {
				var parsed map[string]any
				if json.Unmarshal(rec.Body.Bytes(), &parsed) == nil {
					if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
						if c0, ok := choices[0].(map[string]any); ok {
							if msg, ok := c0["message"].(map[string]any); ok {
								stepRes, _ = msg["content"].(string)
							}
						}
					}
				}
				if stepRes == "" {
					stepRes = rec.Body.String()
				}
			}
		case "vault":
			var vaultErr error
			if stepRes, vaultErr = b.vaultQueryAnswer(ctx, prompt); vaultErr != nil {
				err = fmt.Errorf("step %d (vault) failed: %w", i, vaultErr)
			}
		case "image":
			if model == "" {
				model = b.pickImageGenerationModel(ctx)
			}
			body, _ := json.Marshal(map[string]any{"model": model, "prompt": prompt, "n": 1, "size": "512x512"})
			code, size, _, callErr := b.tgDeviceReplySize(ctx, "/v1/images/generations", b.openaiURL.Host, body, tgMaxImageReplyBytes)
			if callErr != nil || code >= 400 {
				err = fmt.Errorf("step %d (image) failed: http=%d err=%v", i, code, callErr)
			} else {
				stepRes = fmt.Sprintf("generated_image_bytes=%d", size)
			}
		case "tts":
			if model == "" {
				model = b.pickInstalledModelByType(ctx, "text-to-speech", "tts")
			}
			body, _ := json.Marshal(map[string]any{"model": model, "input": prompt})
			code, size, _, callErr := b.tgDeviceReplySize(ctx, "/v1/audio/speech", b.openaiURL.Host, body, tgMaxSpeechBytes)
			if callErr != nil || code >= 400 {
				err = fmt.Errorf("step %d (tts) failed: http=%d err=%v", i, code, callErr)
			} else {
				stepRes = fmt.Sprintf("generated_audio_bytes=%d", size)
			}
		default:
			err = fmt.Errorf("unsupported step kind: %s", st.Kind)
		}
		if err != nil {
			return out, err
		}
		prev = stepRes
		if len(stepRes) > 500 {
			stepRes = stepRes[:500] + "..."
		}
		out = append(out, map[string]any{"step": i, "kind": st.Kind, "output": stepRes})
	}
	return out, nil
}

func (b *Bridge) applyComputePlan(r *http.Request, reqMap map[string]any) bool {
	if b.cfg.ComputePlan == "" {
		return false
	}
	curM, _ := reqMap["model"].(string)
	wantCPU := strings.EqualFold(r.Header.Get("X-Tiiny-Compute"), "cpu") || strings.EqualFold(curM, "cpu")
	if !wantCPU {
		return false
	}
	for _, part := range strings.Split(b.cfg.ComputePlan, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "cpu") && strings.TrimSpace(kv[1]) != "" {
			reqMap["model"] = strings.TrimSpace(kv[1])
			return true
		}
	}
	return false
}

func (b *Bridge) injectVaultRAGIfRequested(r *http.Request, reqMap map[string]any) bool {
	ragHeader := strings.EqualFold(r.Header.Get("X-Tiiny-RAG"), "vault")
	ragBody, hasRagKey := reqMap["rag"].(bool)
	if hasRagKey {
		delete(reqMap, "rag")
	}
	if !ragHeader && !ragBody {
		return hasRagKey
	}
	msgs, _ := reqMap["messages"].([]any)
	var query string
	for i := len(msgs) - 1; i >= 0; i-- {
		if m, ok := msgs[i].(map[string]any); ok {
			if role, _ := m["role"].(string); role == "user" {
				query, _ = m["content"].(string)
				break
			}
		}
	}
	if strings.TrimSpace(query) == "" {
		return hasRagKey
	}
	ctxText := b.vaultRAGContext(r.Context(), query)
	if strings.TrimSpace(ctxText) == "" {
		return hasRagKey
	}
	sysMsg := map[string]any{"role": "system", "content": "Vault KB Context:\n" + ctxText}
	reqMap["messages"] = append([]any{sysMsg}, msgs...)
	return true
}
