package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxClientUsageEntries = 256

type ClientUsage struct {
	Requests          int64 `json:"requests"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	CloudInputTokens  int64 `json:"cloud_input_tokens"`
	CloudOutputTokens int64 `json:"cloud_output_tokens"`
	CloudTotalTokens  int64 `json:"cloud_total_tokens"`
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
	now                       func() time.Time
	cloudDay                  string
	cloudAlertDay             string
	cloudAlert80              bool
	cloudAlert100             bool
	history                   usageHistory
	persist                   statsPersistState
}

func (s *TokenStats) RecordClientCloudUsage(client string, inTok, outTok int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	now := s.clock()
	s.resetCloudDayLocked(now)
	s.addCloudUsageLocked(client, inTok, outTok)
	s.history.add(now, usageCounts{CloudInputTokens: inTok, CloudOutputTokens: outTok})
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
	s.resetCloudDayLocked(s.clock())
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
	now := s.clock()
	s.resetCloudDayLocked(now)
	localTokens := s.TotalTokens + s.EstimatedCloudTokensSaved
	avoidedUSD := float64(localTokens) / 1_000_000.0 * cloudPricePerMillionUSD()
	budget := cloudDailyTokenBudget()
	remaining := int64(0)
	if budget > 0 {
		remaining = budget - s.CloudTotalTokens
		if remaining < 0 {
			remaining = 0
		}
	}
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
		"cloud": map[string]any{
			"input_tokens":  s.CloudPromptTokens,
			"output_tokens": s.CloudCompletionTokens,
			"daily_budget":  budget,
			"remaining":     remaining,
			"resets_at":     nextCloudReset(now).Format(time.RFC3339),
		},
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

// ClientTotal returns the cumulative token count recorded for one client (0 for
// an unknown one). The per-request quota check uses it instead of building the
// whole snapshot, which formats dates and does float maths in software on the
// router.
func (s *TokenStats) ClientTotal(name string) int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if usage, ok := s.clients[name]; ok {
		return usage.TotalTokens
	}
	return 0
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
		s.recordErrorReply(parsed)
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
	s.history.add(s.clock(), usageCounts{Requests: 1, LocalTokens: total})
	if client != "" {
		cu, ok := s.clientUsageLocked(client)
		if ok {
			cu.Requests++
			cu.PromptTokens += prompt
			cu.CompletionTokens += comp
			cu.TotalTokens += total
		}
	}
}

func (s *TokenStats) addCloudUsageLocked(client string, input, output int64) {
	s.CloudPromptTokens += input
	s.CloudCompletionTokens += output
	s.CloudTotalTokens += input + output
	if client == "" {
		return
	}
	usage, ok := s.clientUsageLocked(client)
	if !ok {
		return
	}
	usage.CloudInputTokens += input
	usage.CloudOutputTokens += output
	usage.CloudTotalTokens += input + output
}

func (s *TokenStats) clientUsageLocked(client string) (*ClientUsage, bool) {
	if s.clients == nil {
		s.clients = make(map[string]*ClientUsage)
	}
	if usage, ok := s.clients[client]; ok {
		return usage, true
	}
	if len(s.clients) >= maxClientUsageEntries {
		return nil, false
	}
	usage := &ClientUsage{}
	s.clients[client] = usage
	return usage, true
}

func (s *TokenStats) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now().UTC()
}

func (s *TokenStats) resetCloudDayLocked(now time.Time) {
	day := now.UTC().Format("2006-01-02")
	if s.cloudDay == day || !statsClockSet(now) {
		return
	}
	s.cloudDay = day
	s.CloudPromptTokens = 0
	s.CloudCompletionTokens = 0
	s.CloudTotalTokens = 0
	for _, usage := range s.clients {
		usage.CloudInputTokens = 0
		usage.CloudOutputTokens = 0
		usage.CloudTotalTokens = 0
	}
	s.cloudAlertDay = day
	s.cloudAlert80 = false
	s.cloudAlert100 = false
}

func (s *TokenStats) cloudTotal() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetCloudDayLocked(s.clock())
	return s.CloudTotalTokens
}

func (s *TokenStats) cloudBudgetThresholds(limit int64) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	s.resetCloudDayLocked(now)
	day := now.UTC().Format("2006-01-02")
	if s.cloudAlertDay != day && statsClockSet(now) {
		s.cloudAlertDay = day
		s.cloudAlert80 = false
		s.cloudAlert100 = false
	}
	var thresholds []int
	if limit > 0 && s.CloudTotalTokens*100 >= limit*80 && !s.cloudAlert80 {
		s.cloudAlert80 = true
		thresholds = append(thresholds, 80)
	}
	if limit > 0 && s.CloudTotalTokens >= limit && !s.cloudAlert100 {
		s.cloudAlert100 = true
		thresholds = append(thresholds, 100)
	}
	return thresholds
}

func cloudDailyTokenBudget() int64 {
	raw := strings.TrimSpace(os.Getenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET"))
	limit, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || limit <= 0 {
		return 0
	}
	return limit
}

func nextCloudReset(now time.Time) time.Time {
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	return start.Add(24 * time.Hour)
}

func (b *Bridge) recordCloudUsage(r *http.Request, input, output int64) {
	b.tokens.RecordClientCloudUsage(b.clientTokenName(r), input, output)
	limit := cloudDailyTokenBudget()
	if limit == 0 {
		return
	}
	for _, threshold := range b.tokens.cloudBudgetThresholds(limit) {
		message := fmt.Sprintf("Daily cloud token budget reached %d%% (%d/%d tokens).", threshold, b.tokens.cloudTotal(), limit)
		b.sendBridgeAlert(fmt.Sprintf("cloud-budget-%d", threshold), message)
	}
}

// int64FromAny converts a decoded JSON number to int64, truncating fractions
// toward zero. float64 values outside the int64 range saturate and NaN gives
// 0: Go leaves those conversions implementation-defined, so they would differ
// between amd64 and the MIPS softfloat router build.
func int64FromAny(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64FromFloat(x)
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return 0
	}
}

// 2^63 is exactly representable as float64; every float64 at or above it is
// outside the int64 range.
const float64Int64Bound = float64(1 << 63)

func int64FromFloat(x float64) int64 {
	switch {
	case math.IsNaN(x):
		return 0
	case x >= float64Int64Bound:
		return math.MaxInt64
	case x < -float64Int64Bound:
		return math.MinInt64
	}
	return int64(x)
}

// intFromAnyClamped converts a decoded JSON number to int, clamped to
// [-math.MaxInt32, math.MaxInt32]. A plain int(...) of the int64 keeps only
// the low 32 bits on the 32-bit router build (2^32+100 becomes 100, 2^32
// becomes 0), so the same request would mean something else there.
func intFromAnyClamped(v any) int {
	n := int64FromAny(v)
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < -math.MaxInt32:
		return -math.MaxInt32
	}
	return int(n)
}

// tokenValueOutsideCap reports whether a requested token count is missing,
// not positive or above the cap. It compares in int64: a conversion to int
// would keep only the low 32 bits on the 32-bit router build, so 2^32+100
// would pass as 100 and the uncapped value would be forwarded.
func tokenValueOutsideCap(v any, maxOutputTokens int) bool {
	cur := int64FromAny(v)
	return cur <= 0 || cur > int64(maxOutputTokens)
}

// applyTokenGuardrails caps output tokens and trims oldest non-system turns when maxContextChars > 0.
func applyTokenGuardrails(reqMap map[string]any, maxOutputTokens, maxContextChars int) bool {
	return applyTokenGuardrailsContext(context.Background(), reqMap, maxOutputTokens, maxContextChars)
}

// applyTokenGuardrailsContext is applyTokenGuardrails for a request whose
// client may go away: the context trim stops early once ctx is done.
func applyTokenGuardrailsContext(ctx context.Context, reqMap map[string]any, maxOutputTokens, maxContextChars int) bool {
	changed := false
	trimmed := false

	if maxOutputTokens > 0 {
		for _, key := range []string{"max_tokens", "max_output_tokens"} {
			if val, exists := reqMap[key]; exists {
				if tokenValueOutsideCap(val, maxOutputTokens) {
					reqMap[key] = maxOutputTokens
					changed = true
				}
			}
		}
		if opts, ok := reqMap["options"].(map[string]any); ok {
			if tokenValueOutsideCap(opts["num_predict"], maxOutputTokens) {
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

	if maxContextChars > 0 && trimContextMessagesContext(ctx, reqMap, maxContextChars) {
		trimmed = true
		changed = true
	}

	return changed && trimmed
}

// trimContextMessages drops the oldest turns after the leading system and
// developer messages until the messages fit maxContextChars; the newest turn
// always stays. Each message is marshalled once and its size subtracted as it
// is dropped: measuring all remaining messages again on every step was
// quadratic and held the single NPU slot for minutes on the router.
func trimContextMessages(reqMap map[string]any, maxContextChars int) bool {
	return trimContextMessagesContext(context.Background(), reqMap, maxContextChars)
}

// trimContextMessagesContext is trimContextMessages that leaves the messages
// as they are once ctx is done: measuring a long history costs one marshal per
// message, which is wasted on a client that has gone away.
func trimContextMessagesContext(ctx context.Context, reqMap map[string]any, maxContextChars int) bool {
	msgs, ok := reqMap["messages"].([]any)
	if !ok || len(msgs) <= 2 {
		return false
	}
	sizes, total, ok := messageSizes(ctx, msgs)
	if !ok || total <= maxContextChars {
		return false
	}
	start := leadingInstructionCount(msgs)
	first := start
	for len(msgs)-first > 1 && total > maxContextChars {
		total -= sizes[first]
		first++
	}
	if first == start {
		return false
	}
	kept := make([]any, 0, start+len(msgs)-first)
	kept = append(kept, msgs[:start]...)
	reqMap["messages"] = append(kept, msgs[first:]...)
	return true
}

// trimCancelCheckEvery is how many messages are measured between two checks
// of the request context.
const trimCancelCheckEvery = 64

// messageSizes measures each message and their total. It returns false as
// soon as ctx is done.
func messageSizes(ctx context.Context, msgs []any) ([]int, int, bool) {
	sizes := make([]int, len(msgs))
	total := 0
	for i, m := range msgs {
		if i%trimCancelCheckEvery == 0 && ctx.Err() != nil {
			return nil, 0, false
		}
		sizes[i] = messageChars(m)
		total += sizes[i]
	}
	return sizes, total, true
}

// leadingInstructionCount counts the system and developer messages at the
// front; they are never trimmed.
func leadingInstructionCount(msgs []any) int {
	for i, m := range msgs {
		mm, _ := m.(map[string]any)
		if role, _ := mm["role"].(string); role != "system" && role != "developer" {
			return i
		}
	}
	return len(msgs)
}

// messageChars is the JSON size of one message, with each inline picture
// counted as at most inlineImageChars; one that does not encode counts as 0.
func messageChars(m any) int {
	b, err := json.Marshal(m)
	if err != nil {
		return 0
	}
	return len(b) - inlineImageExcess(m)
}

// inlineImageChars is what an inline picture counts for in the context budget
// (about 1000 tokens). Its base64 form is not text the model reads, so its
// length says nothing about the room it takes in the context window.
const inlineImageChars = 4000

// inlineImageExcess is how many characters the pictures of a chat message are
// over that allowance: data URLs in "image_url" parts, and the base64 strings
// of the Ollama API's "images" list.
func inlineImageExcess(message any) int {
	fields, _ := message.(map[string]any)
	excess := 0
	switch parts := fields["content"].(type) {
	case []any: // decoded from the request
		for _, raw := range parts {
			part, _ := raw.(map[string]any)
			excess += partImageExcess(part)
		}
	case []map[string]any: // built by the Anthropic adapter
		for _, part := range parts {
			excess += partImageExcess(part)
		}
	}
	images, _ := fields["images"].([]any)
	for _, raw := range images {
		data, _ := raw.(string)
		excess += max(len(data)-inlineImageChars, 0)
	}
	return excess
}

func partImageExcess(part map[string]any) int {
	image, _ := part["image_url"].(map[string]any)
	url, _ := image["url"].(string)
	if !strings.HasPrefix(url, "data:") {
		return 0
	}
	return max(len(url)-inlineImageChars, 0)
}

func estimateMessagesChars(msgs []any) int {
	total := 0
	for _, m := range msgs {
		total += messageChars(m)
	}
	return total
}

// rewriteModelInMap rewrites reqMap["model"] using modelMap (e.g. "a=b,*=c") or defaultModel.
// A nil map (the JSON body "null") is left for the device to refuse.
func rewriteModelInMap(reqMap map[string]any, modelMap, defaultModel string) bool {
	if reqMap == nil {
		return false
	}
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
