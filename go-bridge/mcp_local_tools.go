package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	// maxLocalInlineInputBytes caps text passed in the arguments themselves
	// (local_llm prompt, local_log_digest command_output): the request body
	// may be 4 MiB, far more than the model context or the router can hold.
	maxLocalInlineInputBytes = 64 * 1024
	// local_draft reads at most maxLocalDraftPaths context files of at most
	// maxLocalDraftFileBytes each, and at most maxLocalDraftContextBytes in all.
	maxLocalDraftPaths        = 16
	maxLocalDraftFileBytes    = 64 * 1024
	maxLocalDraftContextBytes = 256 * 1024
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
					"model": mcpChatModelProperty(),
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
					"model": mcpChatModelProperty(),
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
					"model":   mcpChatModelProperty(),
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
					"model":          mcpChatModelProperty(),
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
					"model":       mcpChatModelProperty(),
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
					"model":         mcpChatModelProperty(),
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
					"model":      mcpChatModelProperty(),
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

// resolveProjectRoot is the root for a local caller (stdio MCP, the CLI hook):
// TIINY_MCP_ROOT when set, otherwise the directory the user started in.
func resolveProjectRoot() string {
	if root := explicitProjectRoot(); root != "" {
		return root
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// explicitProjectRoot returns TIINY_MCP_ROOT as an absolute path, or "" when
// it is not set.
func explicitProjectRoot() string {
	env := strings.TrimSpace(os.Getenv("TIINY_MCP_ROOT"))
	if env == "" {
		return ""
	}
	abs, err := filepath.Abs(env)
	if err != nil {
		return ""
	}
	return abs
}

type localStdioCallerKey struct{}

// withLocalStdioCaller marks a call that comes from the user's own stdio MCP
// process, where the working directory is the project the user opened.
func withLocalStdioCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, localStdioCallerKey{}, true)
}

// localToolRootFor picks the root of the local_* file tools. On the HTTP
// server and in agent runs the process working directory is the bridge host's
// own (/ on the router), so only an explicit TIINY_MCP_ROOT counts there; ""
// means no root is configured and every file access is refused.
func localToolRootFor(ctx context.Context) string {
	if stdio, _ := ctx.Value(localStdioCallerKey{}).(bool); stdio {
		return resolveProjectRoot()
	}
	return explicitProjectRoot()
}

var (
	deniedPathDirs     = map[string]bool{".git": true, ".ssh": true, ".gnupg": true}
	deniedFileNames    = map[string]bool{".env": true, ".envrc": true, "secrets.env": true, "id_rsa": true, "id_ed25519": true, "id_ecdsa": true, ".git-credentials": true, ".netrc": true, ".npmrc": true}
	deniedFilePrefixes = []string{".env.", "credentials"}
	deniedFileSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".cred"}
	deniedSystemRoots  = []string{"/proc", "/sys", "/dev"}
)

// isDeniedSecretPath compares every path part in lower case: on a
// case-insensitive filesystem (macOS, Windows) ".GIT/config" or ".ENV" opens
// the real file, so the deny list must match any spelling.
func isDeniedSecretPath(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(rel))
	for _, part := range strings.Split(clean, "/") {
		lower := strings.ToLower(part)
		if deniedPathDirs[lower] || isDeniedSecretName(lower) {
			return true
		}
	}
	return false
}

func isDeniedSecretName(lower string) bool {
	if deniedFileNames[lower] {
		return true
	}
	for _, prefix := range deniedFilePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, suffix := range deniedFileSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// isDeniedSystemPath reports whether an absolute path lies in a kernel
// pseudo-filesystem: those expose process environments, memory and devices.
func isDeniedSystemPath(abs string) bool {
	clean := filepath.ToSlash(filepath.Clean(abs))
	for _, root := range deniedSystemRoots {
		if clean == root || strings.HasPrefix(clean, root+"/") {
			return true
		}
	}
	return false
}

// resolveLocalRoot returns the symlink-free absolute root, refusing a missing
// root and the filesystem root itself.
func resolveLocalRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("local file tools are disabled on the bridge host: set TIINY_MCP_ROOT to a project directory")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if realRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = realRoot
	}
	if filepath.Dir(absRoot) == absRoot {
		return "", fmt.Errorf("the filesystem root is not allowed as the project root")
	}
	return absRoot, nil
}

func safeProjectPath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("path is required")
	}
	absRoot, err := resolveLocalRoot(root)
	if err != nil {
		return "", err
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
	if isDeniedSecretPath(relFromRoot) || isDeniedSystemPath(absPath) {
		return "", fmt.Errorf("access to secret, VCS or system path denied")
	}
	return absPath, nil
}

// openProjectFile opens a regular file under root and returns its size. FIFOs
// and device nodes are refused: opening one can block forever or never end.
func openProjectFile(root, rel string) (*os.File, int64, error) {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", filepath.ToSlash(rel))
	}
	f, err := os.Open(target)
	return f, info.Size(), err
}

// readProjectFileBounded reads at most the first limit bytes of a regular file.
func readProjectFileBounded(root, rel string, limit int) (string, error) {
	f, _, err := openProjectFile(root, rel)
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

// readProjectLogTail reads the last limit bytes of a log file. It reads one
// byte more, so that lastLogBytes sees a longer log and marks the cut.
func readProjectLogTail(root, rel string, limit int) (string, error) {
	f, size, err := openProjectFile(root, rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	window := int64(limit) + 1
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, size-window), window))
	if err != nil {
		return "", err
	}
	return lastLogBytes(string(data), limit), nil
}

// walkProjectFiles calls visit with the root-relative path of every regular,
// non-secret file under rel. visit returns io.EOF to stop early; a cancelled
// context stops the walk with the context's error.
func walkProjectFiles(ctx context.Context, root, rel string, visit func(relPath string) error) error {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return err
	}
	realRoot, err := resolveLocalRoot(root)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(target, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		relPath, err := filepath.Rel(realRoot, p)
		if err != nil || isDeniedSecretPath(relPath) {
			return skipWalkEntry(d)
		}
		if !isRegularWalkEntry(p, d) {
			return nil
		}
		return visit(relPath)
	})
	if err == io.EOF {
		return nil
	}
	return err
}

func skipWalkEntry(d fs.DirEntry) error {
	if d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

// isRegularWalkEntry follows a symlink once, so a link to a regular file is
// still read while directories, FIFOs, sockets and devices are skipped.
func isRegularWalkEntry(path string, d fs.DirEntry) bool {
	if d.Type().IsRegular() {
		return true
	}
	if d.Type()&fs.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func readProjectDirBounded(ctx context.Context, root, rel, globPattern string) (string, error) {
	var sb strings.Builder
	err := walkProjectFiles(ctx, root, rel, func(relPath string) error {
		if globPattern != "" {
			if matched, _ := filepath.Match(globPattern, filepath.Base(relPath)); !matched {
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
	if err != nil {
		return "", err
	}
	return sb.String(), nil
}

func grepProjectBounded(ctx context.Context, root, rel, pattern string) (string, error) {
	needle := strings.ToLower(strings.TrimSpace(pattern))
	if needle == "" {
		return "", fmt.Errorf("pattern is required")
	}
	var sb strings.Builder
	err := walkProjectFiles(ctx, root, rel, func(relPath string) error {
		data, err := readProjectFileBounded(root, relPath, maxLocalFileBytes)
		if err != nil {
			return nil
		}
		return appendGrepMatches(&sb, filepath.ToSlash(relPath), data, needle)
	})
	if err != nil {
		return "", err
	}
	if sb.Len() == 0 {
		return "(no matches found)", nil
	}
	return sb.String(), nil
}

func appendGrepMatches(sb *strings.Builder, name, data, needle string) error {
	for i, line := range strings.Split(data, "\n") {
		if !strings.Contains(strings.ToLower(line), needle) {
			continue
		}
		entry := fmt.Sprintf("%s:%d: %s\n", name, i+1, strings.TrimSpace(line))
		if sb.Len()+len(entry) > maxLocalDirBytes {
			return io.EOF
		}
		sb.WriteString(entry)
	}
	return nil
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
	code, raw, err := b.mcpModelChat(ctx, model, body)
	if err != nil {
		return "", err
	}
	if detail := b.closedDiskDetail(code); detail != "" {
		return "", errors.New(detail)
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
		return "", remoteChatError(resp.StatusCode, raw)
	}
	return extractChatContent(raw), nil
}

func executeLocalMCPTool(ctx context.Context, root, name string, args map[string]any, chatFn localChatFunc, stats *TokenStats) map[string]any {
	model, _ := args["model"].(string)
	var system, prompt, rawInput string
	maxTokens := intFromAnyClamped(args["max_tokens"])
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
		data, err := readProjectDirBounded(ctx, root, rel, glob)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = data
		system = "Summarise the directory contents concisely, highlighting modules, responsibilities, and entrypoints."
		prompt = fmt.Sprintf("Directory: %s (glob=%q)\n\n%s", rel, glob, data)

	case "local_grep_explain":
		pattern, _ := args["pattern"].(string)
		rel, _ := args["path"].(string)
		matches, err := grepProjectBounded(ctx, root, rel, pattern)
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
			data, err := readProjectLogTail(root, rel, maxLocalFileBytes)
			if err != nil {
				return mcpTextResult(err.Error(), true)
			}
			rawInput = data
		} else {
			rawInput = lastLogBytes(cmdOut, maxLocalInlineInputBytes)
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
		if len(task) > maxLocalInlineInputBytes {
			return mcpTextResult(fmt.Sprintf("task is too large: %d bytes, at most %d are accepted", len(task), maxLocalInlineInputBytes), true)
		}
		contextText, err := readLocalDraftContext(root, args["context_paths"])
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		rawInput = contextText
		system = "Produce a clean first draft for the requested task using only the provided context."
		prompt = fmt.Sprintf("Task: %s\n\nContext:\n%s", task, rawInput)

	case "local_llm":
		p, _ := args["prompt"].(string)
		if strings.TrimSpace(p) == "" {
			return mcpTextResult("prompt is required", true)
		}
		if len(p) > maxLocalInlineInputBytes {
			return mcpTextResult(fmt.Sprintf("prompt is too large: %d bytes, at most %d are accepted", len(p), maxLocalInlineInputBytes), true)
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
	result, err := runLocalAgentTask(ctx, remoteURL, bridgeToken, root, randID("local_task"), prompt)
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

// lastLogBytes keeps the end of a long log, where the failure usually is, and
// says that the start was dropped.
func lastLogBytes(log string, limit int) string {
	if len(log) <= limit {
		return log
	}
	tail := strings.ToValidUTF8(log[len(log)-limit:], "")
	return fmt.Sprintf("[log cut to its last %d bytes]\n%s", limit, tail)
}

// readLocalDraftContext reads the context_paths of local_draft. It refuses a
// list longer than maxLocalDraftPaths and a context larger than
// maxLocalDraftContextBytes instead of building a prompt the router cannot
// hold; a path listed twice is read once. Unreadable paths are skipped, as
// before.
func readLocalDraftContext(root string, raw any) (string, error) {
	paths, _ := raw.([]any)
	if len(paths) > maxLocalDraftPaths {
		return "", fmt.Errorf("context_paths lists %d entries, at most %d are accepted", len(paths), maxLocalDraftPaths)
	}
	seen := make(map[string]bool, len(paths))
	var ctxBuf strings.Builder
	for _, p := range paths {
		ps, _ := p.(string)
		if ps == "" || seen[ps] {
			continue
		}
		seen[ps] = true
		data, err := readProjectFileBounded(root, ps, maxLocalDraftFileBytes)
		if err != nil {
			continue
		}
		if ctxBuf.Len()+len(ps)+len(data)+9 > maxLocalDraftContextBytes {
			return "", fmt.Errorf("the context_paths files are too large: at most %d bytes of context are accepted; list fewer or smaller files", maxLocalDraftContextBytes)
		}
		ctxBuf.WriteString("=== " + ps + " ===\n" + data + "\n")
	}
	return ctxBuf.String(), nil
}
