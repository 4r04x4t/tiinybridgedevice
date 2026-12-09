package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type ClientUsage struct {
	Requests         int64 `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type TokenStats struct {
	mu                        sync.Mutex
	RequestsTotal             int64 `json:"requests_total"`
	PromptTokens              int64 `json:"prompt_tokens"`
	CompletionTokens          int64 `json:"completion_tokens"`
	TotalTokens               int64 `json:"total_tokens"`
	TrimmedRequests           int64 `json:"trimmed_requests"`
	EstimatedCloudTokensSaved int64 `json:"estimated_cloud_tokens_saved"`
	CloudPromptTokens         int64 `json:"cloud_prompt_tokens"`
	CloudCompletionTokens     int64 `json:"cloud_completion_tokens"`
	CloudTotalTokens          int64 `json:"cloud_total_tokens"`
	clients                   map[string]*ClientUsage
}

func (s *TokenStats) RecordCloudUsage(inTok, outTok int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.CloudPromptTokens += inTok
	s.CloudCompletionTokens += outTok
	s.CloudTotalTokens += inTok + outTok
	s.mu.Unlock()
}

func cloudPricePerMillionUSD() float64 {
	if raw := strings.TrimSpace(os.Getenv("TIINY_CLOUD_PRICE_PER_M")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 {
			return v
		}
	}
	return 15.0
}

func (s *TokenStats) FormatSavingsDigest() string {
	s.mu.Lock()
	local := s.TotalTokens + s.EstimatedCloudTokensSaved
	s.mu.Unlock()
	avoided := float64(local) / 1_000_000.0 * cloudPricePerMillionUSD()
	return fmt.Sprintf("Local models answered %d tokens (est. $%.2f cloud cost avoided)", local, avoided)
}

func (s *TokenStats) RecordSavedTokens(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	s.EstimatedCloudTokensSaved += int64(n)
	s.mu.Unlock()
}

func (s *TokenStats) Snapshot() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]int64{
		"requests_total":               s.RequestsTotal,
		"prompt_tokens":                s.PromptTokens,
		"completion_tokens":            s.CompletionTokens,
		"total_tokens":                 s.TotalTokens,
		"trimmed_requests":             s.TrimmedRequests,
		"estimated_cloud_tokens_saved": s.EstimatedCloudTokensSaved,
	}
}

func (s *TokenStats) SnapshotWithClients() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	localTokens := s.TotalTokens + s.EstimatedCloudTokensSaved
	avoidedUSD := float64(localTokens) / 1_000_000.0 * cloudPricePerMillionUSD()
	out := map[string]any{
		"requests_total":                 s.RequestsTotal,
		"prompt_tokens":                  s.PromptTokens,
		"completion_tokens":              s.CompletionTokens,
		"total_tokens":                   s.TotalTokens,
		"local_tokens":                   localTokens,
		"cloud_tokens":                   s.CloudTotalTokens,
		"trimmed_requests":               s.TrimmedRequests,
		"estimated_cloud_tokens_saved":   s.EstimatedCloudTokensSaved,
		"estimated_cloud_cost_saved_usd": avoidedUSD,
		"savings_digest":                 fmt.Sprintf("Local models answered %d tokens (est. $%.2f cloud cost avoided)", localTokens, avoidedUSD),
	}
	if len(s.clients) > 0 {
		clientsCopy := make(map[string]ClientUsage, len(s.clients))
		for k, v := range s.clients {
			clientsCopy[k] = *v
		}
		out["clients"] = clientsCopy
	}
	if d := disconnectStatsSnapshot(); len(d) > 0 {
		out["disconnects"] = d
	}
	return out
}

func (s *TokenStats) RecordTrim() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TrimmedRequests++
}

func (s *TokenStats) RecordStreamLineUsage(client string, line []byte) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		trimmed = bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte("data:")))
	}
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return
	}
	if !bytes.Contains(trimmed, []byte(`"usage"`)) && !bytes.Contains(trimmed, []byte(`"eval_count"`)) {
		return
	}
	s.RecordClientUsageFromBytes(client, trimmed)
}

func (s *TokenStats) RecordUsageFromBytes(raw []byte) {
	s.RecordClientUsageFromBytes("", raw)
}

func (s *TokenStats) RecordClientUsageFromBytes(client string, raw []byte) {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	var prompt, comp, total int64
	if usage, ok := parsed["usage"].(map[string]any); ok {
		prompt = int64FromAny(usage["prompt_tokens"])
		if prompt == 0 {
			prompt = int64FromAny(usage["input_tokens"])
		}
		comp = int64FromAny(usage["completion_tokens"])
		if comp == 0 {
			comp = int64FromAny(usage["output_tokens"])
		}
		total = int64FromAny(usage["total_tokens"])
	} else if _, hasEval := parsed["eval_count"]; hasEval || parsed["prompt_eval_count"] != nil {
		// Ollama /api/chat and /api/generate usage fields
		prompt = int64FromAny(parsed["prompt_eval_count"])
		comp = int64FromAny(parsed["eval_count"])
	} else {
		return
	}
	if total == 0 {
		total = prompt + comp
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.RequestsTotal++
	s.PromptTokens += prompt
	s.CompletionTokens += comp
	s.TotalTokens += total
	if client != "" {
		if s.clients == nil {
			s.clients = make(map[string]*ClientUsage)
		}
		cu, exists := s.clients[client]
		if !exists {
			cu = &ClientUsage{}
			s.clients[client] = cu
		}
		cu.Requests++
		cu.PromptTokens += prompt
		cu.CompletionTokens += comp
		cu.TotalTokens += total
	}
}

func int64FromAny(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return 0
	}
}

// applyTokenGuardrails caps output tokens and trims oldest non-system turns when maxContextChars > 0.
func applyTokenGuardrails(reqMap map[string]any, maxOutputTokens, maxContextChars int) bool {
	changed := false
	trimmed := false

	if maxOutputTokens > 0 {
		for _, key := range []string{"max_tokens", "max_output_tokens"} {
			if val, exists := reqMap[key]; exists {
				if cur := int(int64FromAny(val)); cur <= 0 || cur > maxOutputTokens {
					reqMap[key] = maxOutputTokens
					changed = true
				}
			}
		}
		if opts, ok := reqMap["options"].(map[string]any); ok {
			if cur := int(int64FromAny(opts["num_predict"])); cur <= 0 || cur > maxOutputTokens {
				opts["num_predict"] = maxOutputTokens
				changed = true
			}
		}
		if _, hasMT := reqMap["max_tokens"]; !hasMT {
			if _, hasMOT := reqMap["max_output_tokens"]; !hasMOT {
				if _, isChat := reqMap["messages"]; isChat {
					reqMap["max_tokens"] = maxOutputTokens
					changed = true
				} else if _, isResp := reqMap["input"]; isResp {
					reqMap["max_output_tokens"] = maxOutputTokens
					changed = true
				}
			}
		}
	}

	if maxContextChars > 0 {
		if msgs, ok := reqMap["messages"].([]any); ok && len(msgs) > 2 {
			totalChars := estimateMessagesChars(msgs)
			if totalChars > maxContextChars {
				var head []any
				var tail []any
				for _, m := range msgs {
					mm, isMap := m.(map[string]any)
					role, _ := mm["role"].(string)
					if isMap && (role == "system" || role == "developer") && len(tail) == 0 {
						head = append(head, m)
					} else {
						tail = append(tail, m)
					}
				}
				for len(tail) > 1 && estimateMessagesChars(append(append([]any{}, head...), tail...)) > maxContextChars {
					tail = tail[1:]
					trimmed = true
					changed = true
				}
				if trimmed {
					reqMap["messages"] = append(head, tail...)
				}
			}
		}
	}

	return changed && trimmed
}

func estimateMessagesChars(msgs []any) int {
	total := 0
	for _, m := range msgs {
		b, err := json.Marshal(m)
		if err == nil {
			total += len(b)
		}
	}
	return total
}

// rewriteModelInMap rewrites reqMap["model"] using modelMap (e.g. "a=b,*=c") or defaultModel.
func rewriteModelInMap(reqMap map[string]any, modelMap, defaultModel string) bool {
	cur, _ := reqMap["model"].(string)
	if cur == "" && defaultModel != "" {
		reqMap["model"] = defaultModel
		return true
	}
	if modelMap == "" {
		return false
	}
	type modelAlias struct {
		source string
		target string
	}
	wildcard := ""
	var prefixes []modelAlias
	for _, pair := range strings.Split(modelMap, ",") {
		kv := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		if k == "*" {
			wildcard = v
		} else if k == cur && v != "" {
			reqMap["model"] = v
			return true
		} else if strings.HasSuffix(k, "*") && v != "" {
			prefix := strings.TrimSpace(strings.TrimSuffix(k, "*"))
			if prefix != "" {
				prefixes = append(prefixes, modelAlias{source: prefix, target: v})
			}
		}
	}
	sort.SliceStable(prefixes, func(i, j int) bool {
		return len(prefixes[i].source) > len(prefixes[j].source)
	})
	for _, alias := range prefixes {
		if strings.HasPrefix(cur, alias.source) {
			reqMap["model"] = alias.target
			return true
		}
	}
	if wildcard != "" && cur != wildcard {
		reqMap["model"] = wildcard
		return true
	}
	return false
}
