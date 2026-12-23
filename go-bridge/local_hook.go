//go:build !mips && !mipsle

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// localHookTimeoutSeconds is the timeout written into the installed Claude Code
// hooks; localHookTimeout also bounds one bridge request of the local loop.
const (
	localHookTimeoutSeconds = 300
	localHookTimeout        = localHookTimeoutSeconds * time.Second
)

var localModeNow = time.Now

// localHookDeadline bounds the whole hook run. It stays 30 s below the hook
// timeout, so the hook still writes its block (or cloud) decision before
// Claude Code kills it.
var localHookDeadline = localHookTimeout - 30*time.Second

// maxLocalHookResultsBytes caps the tool output the hook posts for one turn.
// Each result is also cut to maxLocalToolResultBytes, which is all the bridge
// keeps; even with JSON escaping the body stays under the bridge's 4 MiB cap.
const maxLocalHookResultsBytes = 512 * 1024

type localHookInput struct {
	Prompt        string `json:"prompt"`
	SessionID     string `json:"session_id"`
	CWD           string `json:"cwd"`
	HookEventName string `json:"hook_event_name"`
}

type localSessionResponse struct {
	Status    string          `json:"status"`
	Answer    string          `json:"answer,omitempty"`
	Model     string          `json:"model,omitempty"`
	ToolCalls []LocalToolCall `json:"tool_calls,omitempty"`
	Usage     any             `json:"usage,omitempty"`
}

type localModeState struct {
	Enabled   bool      `json:"enabled"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

func runLocalHookCommand(baseURL string, input io.Reader, output io.Writer) int {
	var hook localHookInput
	decoder := json.NewDecoder(io.LimitReader(input, 4*1024*1024))
	if err := decoder.Decode(&hook); err != nil {
		writeLocalHookFailure(output, "invalid hook JSON: "+err.Error())
		return 0
	}
	start := hook.CWD
	if start == "" {
		start, _ = os.Getwd()
	}
	root := localProjectRoot(start)
	enabled, _, err := localModeEnabled(root)
	if err != nil {
		// The state file exists but cannot be read or parsed, so the user may
		// well have switched local mode on. Fail closed like a bridge failure
		// does, instead of letting the prompt go to the cloud.
		return handleLocalHookFailure(output, err)
	}
	if !enabled {
		return 0
	}
	token := strings.TrimSpace(os.Getenv("TIINY_API_KEY"))
	if token == "" {
		return handleLocalHookFailure(output, fmt.Errorf("TIINY_API_KEY is required for Tiiny local mode"))
	}
	sessionID := hook.SessionID
	if sessionID == "" {
		sessionID = strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	ctx, cancel := context.WithTimeout(context.Background(), localHookDeadline)
	defer cancel()
	answer, err := runLocalAgentLoop(ctx, baseURL, token, root, sessionID, hook.Prompt)
	if err != nil {
		return handleLocalHookFailure(output, err)
	}
	context, err := persistLocalHookAnswer(root, answer)
	if err != nil {
		return handleLocalHookFailure(output, err)
	}
	return writeLocalHookContext(output, context)
}

func handleLocalHookFailure(output io.Writer, err error) int {
	if strings.EqualFold(os.Getenv("TIINY_LOCAL_ON_FAIL"), "cloud") {
		return 0
	}
	writeLocalHookFailure(output, err.Error())
	return 0
}

func writeLocalHookFailure(output io.Writer, reason string) {
	writeLocalHookContext(output, "Tiiny local mode blocked this prompt: "+reason+". Re-enable cloud mode with `tiiny-bridge cli local off`, or fix Tiiny and retry.")
}

func writeLocalHookContext(output io.Writer, context string) int {
	_ = json.NewEncoder(output).Encode(map[string]any{
		"decision": "block",
		"reason":   context,
		"hookSpecificOutput": map[string]any{
			"hookEventName":          "UserPromptSubmit",
			"suppressOriginalPrompt": true,
			"additionalContext":      context,
		},
	})
	return 0
}

func localModeEnabled(root string) (bool, time.Time, error) {
	if os.Getenv("TIINY_LOCAL_MODE") == "1" {
		return true, time.Time{}, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, ".tiiny", "local-mode"))
	if os.IsNotExist(err) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, fmt.Errorf("unreadable .tiiny/local-mode: %w", err)
	}
	var state localModeState
	if err := json.Unmarshal(raw, &state); err != nil {
		return false, time.Time{}, fmt.Errorf("invalid .tiiny/local-mode: %w", err)
	}
	if state.ExpiresAt.IsZero() {
		return state.Enabled, state.ExpiresAt, nil
	}
	if !localModeNow().Before(state.ExpiresAt) {
		_ = os.Remove(filepath.Join(root, ".tiiny", "local-mode"))
		return false, state.ExpiresAt, nil
	}
	return state.Enabled, state.ExpiresAt, nil
}

func runLocalAgentLoop(ctx context.Context, baseURL, token, root, sessionID, prompt string) (string, error) {
	result, err := runLocalAgentTask(ctx, baseURL, token, root, sessionID, prompt)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("no local answer within %s, so the hook stopped before the %d s hook timeout", localHookDeadline, localHookTimeoutSeconds)
	}
	return result.Answer, err
}

func runLocalAgentTask(ctx context.Context, baseURL, token, root, sessionID, prompt string) (localAgentResult, error) {
	request := map[string]any{
		"prompt": prompt,
		"model":  os.Getenv("TIINY_LOCAL_MODEL"),
		"preset": os.Getenv("TIINY_LOCAL_PRESET"),
	}
	client := &http.Client{Timeout: localHookTimeout}
	for step := 0; step < 8; step++ {
		response, err := postLocalSession(ctx, client, baseURL, token, sessionID, request)
		if err != nil {
			return localAgentResult{}, err
		}
		if response.Status == "done" {
			return localAgentResult{Answer: response.Answer, Usage: response.Usage}, nil
		}
		if response.Status != "tool_calls" || len(response.ToolCalls) == 0 {
			return localAgentResult{}, fmt.Errorf("invalid local session response status %q", response.Status)
		}
		results, err := runLocalPCTools(ctx, root, response.ToolCalls)
		if err != nil {
			return localAgentResult{}, err
		}
		request = map[string]any{"tool_results": results}
	}
	return localAgentResult{}, fmt.Errorf("local agent exceeded its bounded 8-step tool loop")
}

func postLocalSession(ctx context.Context, client *http.Client, baseURL, token, sessionID string, payload any) (localSessionResponse, error) {
	raw, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(baseURL, "/") + "/router/local-session/" + url.PathEscape(sessionID)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return localSessionResponse{}, err
	}
	request.Header.Set("X-Tiiny-Client", cliClientName)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-EGRESS", "local")
	response, err := client.Do(request)
	if err != nil {
		return localSessionResponse{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil {
		return localSessionResponse{}, err
	}
	if response.StatusCode >= http.StatusBadRequest {
		return localSessionResponse{}, fmt.Errorf("bridge HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	var result localSessionResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return localSessionResponse{}, err
	}
	return result, nil
}

func persistLocalHookAnswer(root, answer string) (string, error) {
	if len(answer) <= 9000 {
		return withLocalPatchNote(root, answer, answer)
	}
	dir := filepath.Join(root, ".tiiny", "answers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	stamp := localModeNow().UTC().Format("20060102T150405Z")
	path, err := createLocalArtifact(dir, []byte(answer), 0, func(n int) string {
		if n == 0 {
			return stamp + ".md"
		}
		return fmt.Sprintf("%s-%d.md", stamp, n+1)
	})
	if err != nil {
		return "", err
	}
	shown := fmt.Sprintf("%s...\n\nFull Tiiny answer: %s", limitForwardText(answer, 800), filepath.ToSlash(path))
	return withLocalPatchNote(root, answer, shown)
}

// withLocalPatchNote saves the patch that the whole answer proposes. It returns
// shown, the text for the user, with a note where the patch is.
func withLocalPatchNote(root, answer, shown string) (string, error) {
	patch := extractUnifiedDiff(answer)
	if patch == "" {
		return shown, nil
	}
	dir := filepath.Join(root, ".tiiny", "patches")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path, err := createLocalArtifact(dir, []byte(patch), highestPatchNumber(dir)+1, func(n int) string {
		return fmt.Sprintf("%03d.diff", n)
	})
	if err != nil {
		return "", err
	}
	return shown + fmt.Sprintf("\n\nProposed patch saved to %s. Review it, then apply explicitly with `git apply %s`.", filepath.ToSlash(path), filepath.ToSlash(path)), nil
}

// extractUnifiedDiff returns the diff in answer, ending with a line break. Blank
// lines at its end stay: they can be context lines that git counts.
func extractUnifiedDiff(answer string) string {
	fenced := regexp.MustCompile("(?s)```diff\\s*(.*?)```")
	if match := fenced.FindStringSubmatch(answer); len(match) == 2 {
		return strings.TrimSuffix(match[1], "\n") + "\n"
	}
	index := strings.Index(answer, "diff --git ")
	if index >= 0 {
		return strings.TrimSuffix(answer[index:], "\n") + "\n"
	}
	return ""
}

func runLocalControl(args []string) int {
	root := localProjectRoot(workingDir())
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: local on [--for duration] | local off | local-install | local-status | local-session-start | local-hook")
		return 2
	}
	switch args[0] {
	case "on":
		var duration string
		for i := 1; i < len(args); i++ {
			if args[i] == "--for" && i+1 < len(args) {
				i++
				duration = args[i]
			}
		}
		if err := enableLocalMode(root, duration); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		ensureTiinyGitignore(root)
		return 0
	case "off":
		return disableLocalMode(workingDir())
	default:
		fmt.Fprintln(os.Stderr, "unknown local action")
		return 2
	}
}

func enableLocalMode(root, duration string) error {
	state := localModeState{Enabled: true}
	if duration != "" {
		ttl, err := time.ParseDuration(duration)
		if err != nil || ttl <= 0 {
			return fmt.Errorf("invalid --for duration %q", duration)
		}
		state.ExpiresAt = localModeNow().Add(ttl).UTC()
	}
	dir := filepath.Join(root, ".tiiny")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, _ := json.Marshal(state)
	return os.WriteFile(filepath.Join(dir, "local-mode"), raw, 0600)
}

func ensureTiinyGitignore(root string) {
	path := filepath.Join(root, ".gitignore")
	raw, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == ".tiiny/" {
			return
		}
	}
	prefix := ""
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		prefix = "\n"
	}
	_ = os.WriteFile(path, append(raw, []byte(prefix+".tiiny/\n")...), 0600)
}

func runLocalStatus() int {
	root := localProjectRoot(workingDir())
	enabled, _, err := localModeEnabled(root)
	switch {
	case err != nil:
		fmt.Println("TIINY LOCAL (state file unreadable, prompts are blocked)")
	case enabled:
		fmt.Println("TIINY LOCAL")
	}
	return 0
}

func runLocalSessionStart(output io.Writer) int {
	root := localProjectRoot(workingDir())
	enabled, _, _ := localModeEnabled(root)
	if !enabled {
		return 0
	}
	_ = json.NewEncoder(output).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "SessionStart",
			"additionalContext": "TIINY LOCAL is enabled for this project. Read/search with local tools and never edit files directly from hook mode.",
		},
	})
	return 0
}

const (
	localHookPromptCommand  = "tiiny-bridge --cli local-hook"
	localHookSessionCommand = "tiiny-bridge --cli local-session-start"
	localHookStatusCommand  = "tiiny-bridge --cli local-status"
)

// installLocalHookSettings adds the Tiiny hooks to .claude/settings.local.json.
// It only adds: hooks the user already has stay in place, and a settings file
// that cannot be parsed is left untouched, because rewriting it would discard
// whatever the user wrote there.
func installLocalHookSettings(root string) error {
	settingsPath := filepath.Join(root, ".claude", "settings.local.json")
	settings, err := readClaudeSettings(settingsPath)
	if err != nil {
		return err
	}
	hooks, err := mergeClaudeHooks(settings["hooks"], map[string]string{
		"UserPromptSubmit": localHookPromptCommand,
		"SessionStart":     localHookSessionCommand,
	})
	if err != nil {
		return fmt.Errorf("%s: %w; nothing was changed", settingsPath, err)
	}
	settings["hooks"] = hooks
	if _, hasStatusLine := settings["statusLine"]; !hasStatusLine {
		settings["statusLine"] = map[string]any{"type": "command", "command": localHookStatusCommand}
	}
	settings["respondToBashCommands"] = false
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(settings, "", "  ")
	return os.WriteFile(settingsPath, append(raw, '\n'), 0600)
}

func readClaudeSettings(path string) (map[string]any, error) {
	settings := map[string]any{}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return settings, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return settings, nil
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (%v); fix or remove it, nothing was changed", path, err)
	}
	return settings, nil
}

// mergeClaudeHooks appends one command hook per event to the hooks that are
// already configured, unless that command is installed already.
func mergeClaudeHooks(existing any, commands map[string]string) (map[string]any, error) {
	hooks, isObject := existing.(map[string]any)
	if existing != nil && !isObject {
		return nil, fmt.Errorf("\"hooks\" is not an object")
	}
	if hooks == nil {
		hooks = make(map[string]any)
	}
	for event, command := range commands {
		entries, isList := hooks[event].([]any)
		if hooks[event] != nil && !isList {
			return nil, fmt.Errorf("hooks.%s is not a list", event)
		}
		if claudeHookInstalled(entries, command) {
			continue
		}
		hooks[event] = append(entries, map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": command, "timeout": localHookTimeoutSeconds, "onFailure": "block",
		}}})
	}
	return hooks, nil
}

func claudeHookInstalled(entries []any, command string) bool {
	for _, entry := range entries {
		group, _ := entry.(map[string]any)
		commands, _ := group["hooks"].([]any)
		for _, item := range commands {
			if hook, _ := item.(map[string]any); hook["command"] == command {
				return true
			}
		}
	}
	return false
}

func runLocalInstall() int {
	root, _ := os.Getwd()
	if err := installLocalHookSettings(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ensureTiinyGitignore(root)
	return 0
}

func workingDir() string {
	dir, _ := os.Getwd()
	return dir
}

// localModeStatePath is the state file that `local on` writes.
func localModeStatePath(root string) string {
	return filepath.Join(root, ".tiiny", "local-mode")
}

// findLocalModeDir walks up from start to the nearest directory that holds
// .tiiny/local-mode. A state path that exists but cannot be checked counts
// as found, so localModeEnabled then fails closed on it.
func findLocalModeDir(start string) (string, bool) {
	if start == "" {
		return "", false
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Lstat(localModeStatePath(dir)); err == nil || !os.IsNotExist(err) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// localProjectRoot returns the project root for local mode. The session's
// cwd can be a subdirectory (or outside the tree after a cd), so the state
// file is looked up from start upwards, then from CLAUDE_PROJECT_DIR, which
// Claude Code sets to the project it was started in. Without a state file
// the root is CLAUDE_PROJECT_DIR when set, else start.
func localProjectRoot(start string) string {
	if dir, ok := findLocalModeDir(start); ok {
		return dir
	}
	project := strings.TrimSpace(os.Getenv("CLAUDE_PROJECT_DIR"))
	if dir, ok := findLocalModeDir(project); ok {
		return dir
	}
	if project != "" {
		return project
	}
	return start
}

// disableLocalMode removes every local-mode state file the hook could find
// from start or CLAUDE_PROJECT_DIR upwards, so no parent directory keeps
// prompts local after `local off`.
func disableLocalMode(start string) int {
	for _, from := range []string{start, strings.TrimSpace(os.Getenv("CLAUDE_PROJECT_DIR"))} {
		for {
			dir, ok := findLocalModeDir(from)
			if !ok {
				break
			}
			if err := os.Remove(localModeStatePath(dir)); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
	}
	return 0
}

// runLocalPCTools runs one turn's tool calls. Each output is cut to what the
// bridge keeps, and once the turn has maxLocalHookResultsBytes the remaining
// calls are not run, so the posted body always fits the bridge's cap.
func runLocalPCTools(ctx context.Context, root string, calls []LocalToolCall) ([]LocalToolResult, error) {
	results := make([]LocalToolResult, 0, len(calls))
	budget := maxLocalHookResultsBytes
	for _, call := range calls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content := fmt.Sprintf("[not run: this turn's tool results already reached %d bytes; ask for it again in the next turn]", maxLocalHookResultsBytes)
		if budget > 0 {
			output, err := executeLocalPCToolContext(ctx, root, call)
			if err != nil {
				output = "error: " + err.Error()
			}
			content = truncateLocalToolOutput(output, min(maxLocalToolResultBytes, budget))
			budget -= len(content)
		}
		results = append(results, LocalToolResult{ID: call.ID, Name: call.Name, Content: content})
	}
	return results, nil
}

// truncateLocalToolOutput cuts output to at most limit bytes, marker included,
// at a UTF-8 rune boundary, and says how much was dropped.
func truncateLocalToolOutput(output string, limit int) string {
	if len(output) <= limit {
		return output
	}
	marker := fmt.Sprintf("\n[truncated: the tool output had %d bytes, only the first part is sent]", len(output))
	keep := limit - len(marker)
	if keep < 0 {
		keep = 0
	}
	for keep > 0 && !utf8.RuneStart(output[keep]) {
		keep--
	}
	return output[:keep] + marker
}

// highestPatchNumber returns the largest n of the saved n.diff patches, so a
// new patch never takes the number of one that is still there. Absurd numbers
// are ignored so that n+1 cannot overflow a 32-bit int.
func highestPatchNumber(dir string) int {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.diff"))
	highest := 0
	for _, match := range matches {
		n, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(match), ".diff"))
		if err == nil && n > highest && n < 1000000 {
			highest = n
		}
	}
	return highest
}

// createLocalArtifact writes data to a new file in dir named by name(n),
// starting at first. It creates with O_EXCL and moves on to the next n when
// the name is taken, so it never overwrites a saved answer or patch.
func createLocalArtifact(dir string, data []byte, first int, name func(int) string) (string, error) {
	for n := first; n < first+1000; n++ {
		path := filepath.Join(dir, name(n))
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = file.Write(data)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		return path, err
	}
	return "", fmt.Errorf("no free file name in %s", dir)
}
