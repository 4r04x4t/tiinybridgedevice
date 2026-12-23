//go:build !mips && !mipsle

package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func cliCommandTable(baseURL, token string) map[string]cliCommand {
	table := make(map[string]cliCommand)
	mergeCLICommands(table,
		cliInspectionCommands(baseURL, token),
		cliModelCommands(),
		cliRouteCommands(),
		cliOperationCommands(),
		cliExtMCPCommands(),
		cliSetupCommands(baseURL, token),
	)
	return table
}

func mergeCLICommands(dst map[string]cliCommand, groups ...map[string]cliCommand) {
	for _, group := range groups {
		for name, command := range group {
			dst[name] = command
		}
	}
}

func cliInspectionCommands(baseURL, token string) map[string]cliCommand {
	return map[string]cliCommand{
		"health":    cliStaticCommand(http.MethodGet, "/health", nil),
		"doctor":    cliStaticCommand(http.MethodGet, "/router/selftest", nil),
		"about":     cliStaticCommand(http.MethodGet, "/router/about", nil),
		"donate":    cliStaticCommand(http.MethodGet, "/router/about", nil),
		"status":    cliStaticCommand(http.MethodGet, "/api/v1/sys/status", nil),
		"npu":       cliStaticCommand(http.MethodGet, "/api/v1/npu/status", nil),
		"stats":     {usage: cliStatsUsage, run: runCLIStats},
		"models":    cliStaticCommand(http.MethodGet, "/api/v1/models", nil),
		"modeltest": cliRequiredCommand("modeltest <smoke|multilingual|coding|reasoning> <model1,model2,...>", 2, runCLIModelTest),
		"logs": {
			run: func(do cliRequestFunc, args []string) (cliResult, int) {
				return runCLILogsCommand(do, baseURL, token, args), -1
			},
		},
	}
}

func cliModelCommands() map[string]cliCommand {
	return map[string]cliCommand{
		"load": cliRequiredCommand("load <model_id>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodPost, "/api/v1/models/"+args[0]+"/start", map[string]any{})
		}),
		"unload": cliRequiredCommand("unload <model_id>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodPost, "/api/v1/models/"+args[0]+"/stop", map[string]any{})
		}),
		"unload-all": cliStaticCommand(http.MethodPost, "/api/v1/models/unload_all", map[string]any{}),
		"hf-models":  cliStaticCommand(http.MethodGet, "/router/hf/ollama/models", nil),
		"hf-pull":    cliRequiredCommand("hf-pull [--skip-preflight] <hf.co/owner/repo[:quant]>", 1, runCLIHFPull),
		"hf-del": cliRequiredCommand("hf-del <hf.co/owner/repo:tag>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodDelete, "/router/hf/ollama/delete", map[string]any{"model": args[0]})
		}),
		"hf-ps":         cliStaticCommand(http.MethodGet, "/router/hf/ollama/ps", nil),
		"hf-mem":        cliStaticCommand(http.MethodGet, "/router/hf/memory", nil),
		"mem-stop-apps": {usage: "mem-stop-apps [--confirm] [--include-openwebui] [app...]", run: runCLIMemStopApps},
		"hf-load":       cliRequiredCommand("hf-load <hf.co/owner/repo:tag> [keep_alive]", 1, runCLIHFLoad),
		"hf-unload":     cliRequiredCommand("hf-unload <hf.co/owner/repo:tag | --all>", 1, runCLIHFUnload),
		"ask":           cliRequiredCommand("ask <model> <prompt...>", 2, runCLIAsk),
		"agent":         cliRequiredCommand("agent <name> <task...>", 2, runCLIAgent),
	}
}

func cliRouteCommands() map[string]cliCommand {
	return map[string]cliCommand{
		"client-config": cliRequiredCommand("client-config <codex|claude|opencode|mcp> [model]", 1, runCLIClientConfig),
		"route":         {usage: "route [client [local|cloud|auto] [duration]]", run: runCLIRoute},
		"use":           {usage: "use <local|cloud|auto> --tools <name[,name...]> [--for 2h]", run: runCLIUse},
	}
}

func cliOperationCommands() map[string]cliCommand {
	return map[string]cliCommand{
		"power": {run: runCLIPower},
		"apps":  cliStaticCommand(http.MethodGet, "/api/v1/webapp/", nil),
		"webapp-start": cliRequiredCommand("webapp-start <app_container_name>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodPost, "/api/v1/webapp/start", map[string]string{"app_container_name": args[0]})
		}),
		"webapp-stop": cliRequiredCommand("webapp-stop <app_container_name>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodPost, "/api/v1/webapp/stop", map[string]string{"app_container_name": args[0]})
		}),
		"token": {usage: "token [--ttl 1h] [--name claude-laptop] [--cloud]", run: runCLIToken},
	}
}

func cliSetupCommands(baseURL, token string) map[string]cliCommand {
	return map[string]cliCommand{
		"claude-tiiny": {
			usage: "claude-tiiny [claude args...]",
			run: func(do cliRequestFunc, args []string) (cliResult, int) {
				return runCLIClaude(baseURL, token, args), -1
			},
		},
		"codex-setup": {
			usage: "codex-setup [--mode profile|default] [--config ~/.codex/config.toml]",
			run: func(do cliRequestFunc, args []string) (cliResult, int) {
				return runCLICodexSetup(do, args)
			},
		},
	}
}

func cliStaticCommand(method, path string, body any) cliCommand {
	return cliCommand{run: func(do cliRequestFunc, _ []string) (cliResult, int) {
		return cliRequestResult(do, method, path, body)
	}}
}

func cliRequiredCommand(usage string, minimum int, run cliRunFunc) cliCommand {
	return cliCommand{
		usage: usage,
		run: func(do cliRequestFunc, args []string) (cliResult, int) {
			if len(args) < minimum {
				return cliResult{}, 2
			}
			return run(do, args)
		},
	}
}

func cliRequestResult(do cliRequestFunc, method, path string, body any) (cliResult, int) {
	code, raw, err := do(method, path, body)
	return cliResult{code: code, raw: raw, err: err}, -1
}

func runCLIModelTest(do cliRequestFunc, args []string) (cliResult, int) {
	models := strings.Split(args[1], ",")
	return cliRequestResult(do, http.MethodPost, "/router/modeltest", map[string]any{
		"suite": args[0], "models": models,
	})
}

func runCLILogsCommand(do cliRequestFunc, baseURL, token string, args []string) cliResult {
	follow, level, terms := false, "", []string{}
	for _, arg := range args {
		switch {
		case arg == "--follow" || arg == "-f":
			follow = true
		case strings.HasPrefix(arg, "--level="):
			level = strings.TrimPrefix(arg, "--level=")
		default:
			terms = append(terms, arg)
		}
	}
	if follow {
		query := "?"
		if level != "" {
			query += "level=" + url.QueryEscape(level)
		}
		// followSSELogs has already said what went wrong; a non-zero exit
		// code must still reach the shell, which a cliResult code below 400
		// does not.
		if code := followSSELogs(baseURL+"/router/logs/stream"+query, token); code != 0 {
			return cliResult{code: code, err: errors.New("log stream failed")}
		}
		return cliResult{}
	}
	query := "?format=text"
	if level != "" {
		query += "&level=" + url.QueryEscape(level)
	}
	if len(terms) > 0 {
		query += "&filter=" + url.QueryEscape(strings.Join(terms, " "))
	}
	result, _ := cliRequestResult(do, http.MethodGet, "/router/logs"+query, nil)
	return result
}

// runCLIHFPull pulls one model. --skip-preflight sends "skip_preflight":
// true, which the bridge needs to pull a file whose size it cannot verify.
// It streams: a single reply comes only after the whole download, which the
// header timeout of the bridge would cut off.
func runCLIHFPull(do cliRequestFunc, args []string) (cliResult, int) {
	body := map[string]any{"stream": true}
	for _, arg := range args {
		switch {
		case arg == "--skip-preflight":
			body["skip_preflight"] = true
		case strings.HasPrefix(arg, "-"), body["model"] != nil:
			return cliResult{}, 2
		default:
			body["model"] = arg
		}
	}
	if body["model"] == nil {
		return cliResult{}, 2
	}
	return cliRequestResult(do, http.MethodPost, "/router/hf/ollama/pull", body)
}

func runCLIAsk(do cliRequestFunc, args []string) (cliResult, int) {
	return cliRequestResult(do, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": args[0],
		"messages": []map[string]string{{
			"role": "user", "content": strings.Join(args[1:], " "),
		}},
		"stream": false,
	})
}

func runCLIAgent(do cliRequestFunc, args []string) (cliResult, int) {
	return cliRequestResult(do, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": "tiiny-agent:" + args[0],
		"messages": []map[string]string{{
			"role": "user", "content": strings.Join(args[1:], " "),
		}},
	})
}

func runCLIClientConfig(do cliRequestFunc, args []string) (cliResult, int) {
	query := "?client=" + url.QueryEscape(args[0]) + "&format=raw"
	if len(args) > 1 {
		query += "&model=" + url.QueryEscape(args[1])
	}
	return cliRequestResult(do, http.MethodGet, "/router/client-config"+query, nil)
}

func runCLIRoute(do cliRequestFunc, args []string) (cliResult, int) {
	if len(args) == 0 {
		return cliRequestResult(do, http.MethodGet, "/router/route", nil)
	}
	if len(args) == 1 {
		return cliRequestResult(do, http.MethodGet, "/router/route?client="+url.QueryEscape(args[0]), nil)
	}
	if len(args) > 3 {
		return cliResult{}, 2
	}
	mode, err := normalizeRouteMode(args[1])
	if err != nil {
		return cliResult{code: http.StatusBadRequest, raw: []byte(err.Error())}, -1
	}
	body := map[string]any{"client": args[0], "mode": mode}
	if len(args) == 3 {
		body["for"] = args[2]
	}
	return cliRequestResult(do, http.MethodPost, "/router/route", body)
}

func runCLIUse(do cliRequestFunc, args []string) (cliResult, int) {
	mode, clients, duration, err := parseCLIUseArgs(args)
	if err != nil {
		return cliResult{code: http.StatusBadRequest, raw: []byte(err.Error())}, 2
	}
	return runCLIUseSwitch(do, mode, clients, duration), -1
}

func runCLIPower(do cliRequestFunc, args []string) (cliResult, int) {
	if len(args) == 0 {
		return cliRequestResult(do, http.MethodGet, "/api/v1/sys/ac_power/", nil)
	}
	on := strings.EqualFold(args[0], "on") || args[0] == "true"
	return cliRequestResult(do, http.MethodPost, "/api/v1/sys/ac_power/", map[string]bool{
		"ac_power": on, "enabled": on,
	})
}

func runCLIToken(do cliRequestFunc, args []string) (cliResult, int) {
	ttl, name, cloud := "1h", "cli-ephemeral", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--ttl":
			if i+1 < len(args) {
				ttl = args[i+1]
				i++
			}
		case "--name":
			if i+1 < len(args) {
				name = args[i+1]
				i++
			}
		case "--cloud":
			cloud = true
		}
	}
	return cliRequestResult(do, http.MethodPost, "/router/tokens/ephemeral?format=raw", map[string]any{
		"name": name, "ttl": ttl, "cloud": cloud, "format": "raw",
	})
}

func runCLIClaude(baseURL, token string, args []string) cliResult {
	command, err := buildClaudeTiinyCommand(baseURL, token, args)
	if err != nil {
		return cliResult{code: 2, raw: []byte(err.Error()), err: err}
	}
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	err = command.Run()
	if err == nil {
		return cliResult{code: 0}
	}
	exitCode := 1
	if exitErr, ok := err.(*exec.ExitError); ok {
		exitCode = exitErr.ExitCode()
	}
	return cliResult{code: exitCode, err: err}
}

func runCLICodexSetup(do cliRequestFunc, args []string) (cliResult, int) {
	mode, configPath := "profile", ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--mode" && i+1 < len(args) {
			mode = args[i+1]
			i++
		} else if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
			i++
		}
	}
	result, exitEarly := cliRequestResult(do, http.MethodGet,
		"/router/client-config?client=codex&format=raw&mode="+url.QueryEscape(mode), nil)
	if result.err != nil || result.code >= 400 {
		return result, exitEarly
	}
	if configPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			configPath = filepath.Join(home, ".codex", "config.toml")
		}
	}
	// -1 means "not a usage error": the caller then prints the message or the
	// error. Any other value makes it print the usage text and nothing else.
	created, kept, err := mergeCodexConfigFile(configPath, string(result.raw))
	if errors.Is(err, errCodexConfigUpToDate) {
		return cliResult{
			code: http.StatusOK,
			raw:  []byte(fmt.Sprintf("Codex config %s already has [profiles.tiiny]: nothing changed (to merge again, remove that table and every other tiiny table you want renewed)\n", configPath)),
		}, -1
	}
	if err != nil {
		return cliResult{code: http.StatusInternalServerError, err: fmt.Errorf("write Codex config %s: %w", configPath, err)}, -1
	}
	if created {
		return cliResult{code: http.StatusOK, raw: []byte(fmt.Sprintf("Wrote new Codex %s config %s\n", mode, configPath))}, -1
	}
	message := fmt.Sprintf("Merged Codex %s config into %s (backup: %s.bak)\n", mode, configPath, configPath)
	if len(kept) > 0 {
		message += fmt.Sprintf("Kept as they were, because the config already had them: %s. Check that a url or base_url there points to this bridge.\n", strings.Join(kept, ", "))
	}
	return cliResult{code: http.StatusOK, raw: []byte(message)}, -1
}

func runCLIHFLoad(do cliRequestFunc, args []string) (cliResult, int) {
	body := map[string]any{"model": args[0]}
	if len(args) > 1 {
		body["keep_alive"] = args[1]
	}
	return cliRequestResult(do, http.MethodPost, "/router/hf/ollama/load", body)
}

func runCLIHFUnload(do cliRequestFunc, args []string) (cliResult, int) {
	if args[0] == "--all" {
		return cliRequestResult(do, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"all": true})
	}
	return cliRequestResult(do, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"model": args[0]})
}

func runCLIMemStopApps(do cliRequestFunc, args []string) (cliResult, int) {
	var confirm, includeOWUI bool
	var apps []string
	for _, a := range args {
		switch a {
		case "--confirm":
			confirm = true
		case "--include-openwebui":
			includeOWUI = true
		default:
			apps = append(apps, a)
		}
	}
	return cliRequestResult(do, http.MethodPost, "/router/memory/stop-webapps", map[string]any{
		"apps":              apps,
		"include_openwebui": includeOWUI,
		"confirm":           confirm,
	})
}
