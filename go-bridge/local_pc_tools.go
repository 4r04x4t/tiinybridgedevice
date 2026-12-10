//go:build !mips && !mipsle

package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func executeLocalPCTool(root string, call LocalToolCall) (string, error) {
	return executeLocalPCToolContext(context.Background(), root, call)
}

// executeLocalPCToolContext runs one read-only PC tool. ctx carries the
// deadline of the local-mode hook, so a long grep stops when it passes; git
// has its own 20 s cap, which fits in the margin below the hook timeout.
func executeLocalPCToolContext(ctx context.Context, root string, call LocalToolCall) (string, error) {
	switch call.Name {
	case "read_file":
		path, ok := call.Arguments["path"].(string)
		if !ok {
			return "", fmt.Errorf("read_file.path is required")
		}
		return readProjectFileBounded(root, path, maxLocalFileBytes)
	case "list_dir":
		path, ok := call.Arguments["path"].(string)
		if !ok {
			return "", fmt.Errorf("list_dir.path is required")
		}
		return listProjectDir(root, path)
	case "grep":
		path, _ := call.Arguments["path"].(string)
		pattern, _ := call.Arguments["pattern"].(string)
		return grepProjectBounded(ctx, root, path, pattern)
	case "git_diff":
		return executeLocalGitDiff(root, call.Arguments)
	case "git_log":
		return executeLocalGitLog(root, call.Arguments)
	default:
		return "", fmt.Errorf("tool %q is not allowed in local hook mode", call.Name)
	}
}

func listProjectDir(root, rel string) (string, error) {
	target, err := safeProjectPath(root, rel)
	if err != nil {
		return "", err
	}
	entries, err := filepath.Glob(filepath.Join(target, "*"))
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := filepath.Base(entry)
		relative := filepath.Join(rel, name)
		if isDeniedSecretPath(relative) {
			continue
		}
		lines = append(lines, relative)
		if len(strings.Join(lines, "\n")) > maxLocalFileBytes {
			break
		}
	}
	return strings.Join(lines, "\n"), nil
}

func executeLocalGitDiff(root string, args map[string]any) (string, error) {
	commandArgs := []string{"-C", root, "diff", "--no-ext-diff", "--no-color"}
	if base, _ := args["base"].(string); base != "" {
		if strings.HasPrefix(base, "-") || strings.ContainsAny(base, "\x00\n\r") {
			return "", fmt.Errorf("invalid git diff base")
		}
		commandArgs = append(commandArgs, base)
	}
	commandArgs = append(commandArgs, "--")
	out, err := runLocalGitCommand(commandArgs...)
	return filterSecretGitDiff(root, out), err
}

func executeLocalGitLog(root string, args map[string]any) (string, error) {
	limit := 20
	switch value := args["limit"].(type) {
	case float64:
		limit = int(value)
	case string:
		parsed, err := strconv.Atoi(value)
		if err == nil {
			limit = parsed
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	// --no-pager is an option of git itself and must come before the subcommand;
	// after "log" git rejects it and the tool always failed.
	return runLocalGitCommand("-C", root, "--no-pager", "log", "--oneline", "-n", strconv.Itoa(limit))
}

func runLocalGitCommand(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
	if len(output) > maxLocalFileBytes {
		output = output[:maxLocalFileBytes]
	}
	return string(output), err
}

func filterSecretGitDiff(root, diff string) string {
	parts := strings.Split(diff, "diff --git ")
	var output strings.Builder
	for _, part := range parts {
		section := part
		if section == "" {
			continue
		}
		lines := strings.SplitN(section, "\n", 2)
		fields := strings.Fields(lines[0])
		denied := false
		for _, field := range fields {
			field = strings.TrimPrefix(strings.TrimPrefix(field, "a/"), "b/")
			if field != "" && isDeniedSecretPath(field) {
				denied = true
				break
			}
			if _, err := safeProjectPath(root, field); field != "" && err != nil {
				denied = true
				break
			}
		}
		if !denied {
			output.WriteString("diff --git ")
			output.WriteString(section)
			if !strings.HasSuffix(section, "\n") {
				output.WriteByte('\n')
			}
		}
	}
	return output.String()
}
