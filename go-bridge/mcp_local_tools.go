package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxLocalFileBytes = 256 * 1024
	maxLocalDirBytes  = 512 * 1024
)

type localChatFunc func(ctx context.Context, model, system, prompt string, maxTokens int) (string, error)

func mcpLocalTokenToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name":        "local_summarize_file",
			"description": "Read a local file within the project root and summarise it with the local Tiiny model to save cloud tokens.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":  map[string]any{"type": "string", "description": "Relative path inside project root"},
					"focus": map[string]any{"type": "string", "description": "Optional focus question or aspect"},
					"model": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			"name":        "local_summarize_dir",
			"description": "Read files matching an optional glob under a directory in the project root and summarise them locally.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":  map[string]any{"type": "string", "description": "Relative directory path"},
					"glob":  map[string]any{"type": "string", "description": "Filename glob (e.g. *.go)"},
					"model": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			"name":        "local_grep_explain",
			"description": "Search a file or directory for a case-insensitive pattern and explain matching lines locally.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{"type": "string"},
					"path":    map[string]any{"type": "string"},
					"model":   map[string]any{"type": "string"},
				},
				"required": []string{"pattern", "path"},
			},
		},
		{
			"name":        "local_log_digest",
			"description": "Condense a long build or test log (from path or command_output) to the failing root cause locally.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":           map[string]any{"type": "string"},
					"command_output": map[string]any{"type": "string"},
					"model":          map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "local_extract",
			"description": "Extract structured JSON matching json_schema from a large local document.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":        map[string]any{"type": "string"},
					"json_schema": map[string]any{"type": "string"},
					"model":       map[string]any{"type": "string"},
				},
				"required": []string{"path", "json_schema"},
			},
		},
		{
			"name":        "local_draft",
			"description": "Draft docs, tests, or commit messages locally using read-only context_paths for cloud review.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task":          map[string]any{"type": "string"},
					"context_paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"model":         map[string]any{"type": "string"},
				},
				"required": []string{"task"},
			},
		},
		{
			"name":        "local_llm",
			"description": "Delegate an arbitrary bounded prompt to the local Tiiny model and report saved cloud tokens.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt":     map[string]any{"type": "string"},
					"model":      map[string]any{"type": "string"},
					"max_tokens": map[string]any{"type": "integer"},
				},
				"required": []string{"prompt"},
			},
		},
		{
			"name":        "local_agent_task",
			"description": "Run a complete task on the local bridge model with read-only PC tools and optional project paths.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task":  map[string]any{"type": "string"},
					"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"task"},
			},
		},
	}
}
func isLocalTokenTool(name string) bool {
	switch name {
	case "local_summarize_file", "local_summarize_dir", "local_grep_explain",
		"local_log_digest", "local_extract", "local_draft", "local_llm", "local_agent_task":
		return true
	default:
		return false
	}
}

func resolveProjectRoot() string {
	if env := strings.TrimSpace(os.Getenv("TIINY_MCP_ROOT")); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func isDeniedSecretPath(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(rel))
	parts := strings.Split(clean, "/")
	for _, p := range parts {
		if p == ".git" || p == ".ssh" || p == ".gnupg" {
			return true
		}
		lower := strings.ToLower(p)
		if lower == ".env" || strings.HasPrefix(lower, ".env.") ||
			lower == "secrets.env" || strings.HasPrefix(lower, "credentials") ||
			lower == "id_rsa" || lower == "id_ed25519" ||
			strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") ||
			strings.HasSuffix(lower, ".p12") || strings.HasSuffix(lower, ".cred") {
			return true
		}
	}
	return false
}

func safeProjectPath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("path is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if realRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = realRoot
	}
	candidate := rel
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRoot, rel)
	}
	absPath, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = realPath
	}
	relFromRoot, err := filepath.Rel(absRoot, absPath)
	if err != nil || relFromRoot == ".." || strings.HasPrefix(relFromRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes project root")
	}
	if isDeniedSecretPath(relFromRoot) {
		return "", fmt.Errorf("access to secret or VCS path denied")
	}
	return absPath, nil
}

func readProjectFileBounded(root, rel string, limit int) (string, error) {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return "", err
	}
	f, err := os.Open(target)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readProjectDirBounded(root, rel, globPattern string) (string, error) {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	err = filepath.WalkDir(target, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		relPath, err := filepath.Rel(root, p)
		if err != nil || isDeniedSecretPath(relPath) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if globPattern != "" {
			matched, _ := filepath.Match(globPattern, d.Name())
			if !matched {
				return nil
			}
		}
		data, err := readProjectFileBounded(root, relPath, 64*1024)
		if err != nil {
			return nil
		}
		header := fmt.Sprintf("=== %s ===\n", filepath.ToSlash(relPath))
		if sb.Len()+len(header)+len(data) > maxLocalDirBytes {
			return io.EOF
		}
		sb.WriteString(header)
		sb.WriteString(data)
		sb.WriteByte('\n')
		return nil
	})
	if err != nil && err != io.EOF {
		return "", err
	}
	return sb.String(), nil
}

func grepProjectBounded(root, rel, pattern string) (string, error) {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return "", err
	}
	needle := strings.ToLower(strings.TrimSpace(pattern))
	if needle == "" {
		return "", fmt.Errorf("pattern is required")
	}
	var sb strings.Builder
	err = filepath.WalkDir(target, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		relPath, err := filepath.Rel(root, p)
		if err != nil || isDeniedSecretPath(relPath) {
			return nil
		}
		data, err := readProjectFileBounded(root, relPath, maxLocalFileBytes)
		if err != nil {
			return nil
		}
		for i, line := range strings.Split(data, "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				entry := fmt.Sprintf("%s:%d: %s\n", filepath.ToSlash(relPath), i+1, strings.TrimSpace(line))
				if sb.Len()+len(entry) > maxLocalDirBytes {
					return io.EOF
				}
				sb.WriteString(entry)
			}
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return "", err
	}
	if sb.Len() == 0 {
		return "(no matches found)", nil
	}
	return sb.String(), nil
}

func estimateTokenCount(text string) int {
	if len(text) == 0 {
		return 0
	}
	t := len(text) / 4
	if t < 1 {
		return 1
	}
	return t
}

func (b *Bridge) runBridgeChatForLocalMCP(ctx context.Context, model, system, prompt string, maxTokens int) (string, error) {
	if model == "" {
		model = b.tgPickModel(ctx)
	}
	if model == "" {
		model = b.cfg.DefaultModel
	}
	if model == "" {
		return "", fmt.Errorf("no model specified and no active model detected on Tiiny")
	}
	release, ok := b.acquireInferenceSlot(ctx)
	if !ok {
		return "", fmt.Errorf("cancelled while waiting in NPU queue")
	}
	defer release()
	b.ensureModelRunning(ctx, model)

	var msgs []map[string]string
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": system})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": prompt})
	reqMap := map[string]any{"model": model, "messages": msgs, "stream": false}
	if maxTokens > 0 {
		reqMap["max_tokens"] = maxTokens
	}
	if b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0 {
		applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars)
	}
	body, _ := json.Marshal(reqMap)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/chat/completions", b.openaiURL.Host, body)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", fmt.Errorf("HTTP %d: %s", code, string(raw))
	}
	b.tokens.RecordUsageFromBytes(raw)
	return extractChatContent(raw), nil
}

func runRemoteChatCompletions(ctx context.Context, client *http.Client, remoteURL, bridgeToken, model, system, prompt string, maxTokens int) (string, error) {
	base := strings.TrimSuffix(strings.TrimRight(remoteURL, "/"), "/mcp")
	var msgs []map[string]string
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": system})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": prompt})
	if model == "" {
		model = "tiiny-auto"
	}
	reqMap := map[string]any{"model": model, "messages": msgs, "stream": false}
	if maxTokens > 0 {
		reqMap["max_tokens"] = maxTokens
	}
	body, _ := json.Marshal(reqMap)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if bridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+bridgeToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return extractChatContent(raw), nil
}

func executeLocalMCPTool(ctx context.Context, root, name string, args map[string]any, chatFn localChatFunc, stats *TokenStats) map[string]any {
	model, _ := args["model"].(string)
	var system, prompt, rawInput string
	maxTokens := int(int64FromAny(args["max_tokens"]))
	if maxTokens <= 0 {
		maxTokens = 1024
	}

	switch name {
	case "local_summarize_file":
		rel, _ := args["path"].(string)
		focus, _ := args["focus"].(string)
		data, err := readProjectFileBounded(root, rel, maxLocalFileBytes)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = data
		system = "Summarise the file concisely for another developer. Include key symbols and line-level facts."
		prompt = fmt.Sprintf("File: %s\nFocus: %s\n\n%s", rel, focus, data)

	case "local_summarize_dir":
		rel, _ := args["path"].(string)
		glob, _ := args["glob"].(string)
		data, err := readProjectDirBounded(root, rel, glob)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = data
		system = "Summarise the directory contents concisely, highlighting modules, responsibilities, and entrypoints."
		prompt = fmt.Sprintf("Directory: %s (glob=%q)\n\n%s", rel, glob, data)

	case "local_grep_explain":
		pattern, _ := args["pattern"].(string)
		rel, _ := args["path"].(string)
		matches, err := grepProjectBounded(root, rel, pattern)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = matches
		system = "Explain the grep matches concisely: what each site does and how they relate."
		prompt = fmt.Sprintf("Pattern: %s\nPath: %s\n\n%s", pattern, rel, matches)

	case "local_log_digest":
		rel, _ := args["path"].(string)
		cmdOut, _ := args["command_output"].(string)
		if strings.TrimSpace(rel) != "" {
			data, err := readProjectFileBounded(root, rel, maxLocalFileBytes)
			if err != nil {
				return mcpTextResult(err.Error(), true)
			}
			rawInput = data
		} else {
			rawInput = cmdOut
		}
		if strings.TrimSpace(rawInput) == "" {
			return mcpTextResult("path or command_output is required", true)
		}
		system = "Extract only the failing tests/errors, file:line references, and root cause from this log."
		prompt = rawInput

	case "local_extract":
		rel, _ := args["path"].(string)
		schema, _ := args["json_schema"].(string)
		data, err := readProjectFileBounded(root, rel, maxLocalFileBytes)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = data
		system = "Extract structured JSON strictly matching the requested schema. Return JSON only."
		prompt = fmt.Sprintf("Schema:\n%s\n\nDocument (%s):\n%s", schema, rel, data)

	case "local_draft":
		task, _ := args["task"].(string)
		if strings.TrimSpace(task) == "" {
			return mcpTextResult("task is required", true)
		}
		var ctxBuf strings.Builder
		if paths, ok := args["context_paths"].([]any); ok {
			for _, p := range paths {
				if ps, ok := p.(string); ok && ps != "" {
					if data, err := readProjectFileBounded(root, ps, 64*1024); err == nil {
						ctxBuf.WriteString("=== " + ps + " ===\n" + data + "\n")
					}
				}
			}
		}
		rawInput = ctxBuf.String()
		system = "Produce a clean first draft for the requested task using only the provided context."
		prompt = fmt.Sprintf("Task: %s\n\nContext:\n%s", task, rawInput)

	case "local_llm":
		p, _ := args["prompt"].(string)
		if strings.TrimSpace(p) == "" {
			return mcpTextResult("prompt is required", true)
		}
		rawInput = p
		prompt = p
	default:
		return mcpTextResult("Unknown local tool: "+name, true)
	}

	reply, err := chatFn(ctx, model, system, prompt, maxTokens)
	if err != nil {
		return mcpTextResult("Local model error: "+err.Error(), true)
	}
	inTok := estimateTokenCount(prompt)
	outTok := estimateTokenCount(reply)
	localTokens := inTok + outTok
	saved := estimateTokenCount(rawInput) - outTok
	if saved < 0 {
		saved = 0
	}
	if stats != nil {
		stats.RecordSavedTokens(saved)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"result":                       reply,
		"local_tokens":                 localTokens,
		"estimated_cloud_tokens_saved": saved,
	}, "", "  ")
	return mcpTextResult(string(out), false)
}

func executeLocalAgentTaskMCP(ctx context.Context, client *http.Client, remoteURL, bridgeToken, root string, args map[string]any, stats *TokenStats) map[string]any {
	task, _ := args["task"].(string)
	if strings.TrimSpace(task) == "" {
		return mcpTextResult("task is required", true)
	}
	paths := []string{}
	if rawPaths, ok := args["paths"].([]any); ok {
		for _, value := range rawPaths {
			if path, ok := value.(string); ok && strings.TrimSpace(path) != "" {
				paths = append(paths, strings.TrimSpace(path))
			}
		}
	}
	for _, path := range paths {
		if _, err := safeProjectPath(root, path); err != nil {
			return mcpTextResult(err.Error(), true)
		}
	}
	prompt := "Task: " + task
	if len(paths) > 0 {
		prompt += "\nFocus paths: " + strings.Join(paths, ", ")
	}
	prompt += "\nUse PC read-only tools only. Return a compact result and any proposed unified diff; do not claim files were edited."
	result, err := runLocalAgentTask(remoteURL, bridgeToken, root, randID("local_task"), prompt)
	if err != nil {
		return mcpTextResult("Local agent task error: "+err.Error(), true)
	}
	rendered, err := persistLocalHookAnswer(root, result.Answer)
	if err != nil {
		return mcpTextResult("Local agent result persistence error: "+err.Error(), true)
	}
	localTokens := localUsageTokens(result.Usage)
	if stats != nil && localTokens > 0 {
		stats.RecordSavedTokens(localTokens)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"result":                       rendered,
		"local_tokens":                 localTokens,
		"estimated_cloud_tokens_saved": localTokens,
	}, "", "  ")
	_ = ctx
	_ = client
	return mcpTextResult(string(out), false)
}

func localUsageTokens(usage any) int {
	raw, _ := json.Marshal(usage)
	var parsed struct {
		TotalTokens int `json:"total_tokens"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return parsed.TotalTokens
}
