//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Remote CLI commands for the external MCP registry (/router/ext-mcp). A
// server token is read from a file or stdin only, never from argv, where
// any local user could read it in the process list.

// cliExtMCPStdin is where --token-stdin reads; tests replace it.
var cliExtMCPStdin io.Reader = os.Stdin

// cliExtMCPMaxToken matches the bridge's limit of 512 bytes per server token
// (maxExtTokenBytes); a few more bytes of surrounding white space are read.
const cliExtMCPMaxToken = 512

const cliExtMCPTokenSpace = 64

const cliExtMCPAddUsage = "ext-mcp-add <name> <url> --network lan|public [--timeout N] [--pin-all | --pin tool[:noapprove],...] [--token-file f | --token-stdin]"

func cliExtMCPCommands() map[string]cliCommand {
	return map[string]cliCommand{
		"ext-mcp-list": cliStaticCommand(http.MethodGet, extMCPRoutePath, nil),
		"ext-mcp-add":  cliRequiredCommand(cliExtMCPAddUsage, 2, runCLIExtMCPAdd),
		"ext-mcp-refresh": cliRequiredCommand("ext-mcp-refresh <name>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodPost, cliExtMCPServerPath(args[0])+"/refresh", nil)
		}),
		"ext-mcp-pin": cliRequiredCommand("ext-mcp-pin <name> tool:sha256[:noapprove]...", 2, runCLIExtMCPPin),
		"ext-mcp-rm": cliRequiredCommand("ext-mcp-rm <name>", 1, func(do cliRequestFunc, args []string) (cliResult, int) {
			return cliRequestResult(do, http.MethodDelete, cliExtMCPServerPath(args[0]), nil)
		}),
	}
}

func cliExtMCPServerPath(name string) string {
	return extMCPRoutePath + "/" + url.PathEscape(name)
}

type cliExtMCPAddOptions struct {
	in         extServerInput
	pins       []extPinInput // names only; the hashes come from the add reply
	tokenFile  string
	tokenStdin bool
}

func runCLIExtMCPAdd(do cliRequestFunc, args []string) (cliResult, int) {
	opts, ok := parseCLIExtMCPAdd(args)
	if !ok {
		return cliResult{}, 2
	}
	token, err := readCLIExtMCPToken(opts)
	if err != nil {
		return cliResult{err: err}, -1
	}
	opts.in.Token = token
	res, _ := cliRequestResult(do, http.MethodPost, extMCPRoutePath, opts.in)
	if res.err != nil || res.code >= 400 || len(opts.pins) == 0 {
		return res, -1
	}
	pins, err := resolveCLIExtMCPPins(res.raw, opts.pins)
	if err != nil {
		return cliResult{err: fmt.Errorf("server %s saved, nothing pinned: %w", opts.in.Name, err)}, -1
	}
	return cliRequestResult(do, http.MethodPost, cliExtMCPServerPath(opts.in.Name)+"/pin", map[string]any{"pins": pins})
}

// parseCLIExtMCPAdd reads <name> <url> and the options; false means a usage
// error (also for --token, which would put the token into argv).
func parseCLIExtMCPAdd(args []string) (cliExtMCPAddOptions, bool) {
	opts := cliExtMCPAddOptions{in: extServerInput{Name: args[0], URL: args[1]}}
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "--pin-all":
			opts.in.PinAll = true
			continue
		case "--token-stdin":
			opts.tokenStdin = true
			continue
		}
		if i+1 >= len(args) || !opts.setValue(args[i], args[i+1]) {
			return opts, false
		}
		i++
	}
	conflict := (opts.tokenFile != "" && opts.tokenStdin) || (opts.in.PinAll && len(opts.pins) > 0)
	return opts, opts.in.Network != "" && !conflict
}

func (opts *cliExtMCPAddOptions) setValue(flag, value string) bool {
	switch flag {
	case "--network":
		opts.in.Network = value
	case "--timeout":
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return false
		}
		opts.in.TimeoutSec = n
	case "--token-file":
		opts.tokenFile = value
	case "--pin":
		for _, entry := range strings.Split(value, ",") {
			name, mark, _ := strings.Cut(entry, ":")
			if name == "" || (mark != "" && mark != "noapprove") {
				return false
			}
			opts.pins = append(opts.pins, extPinInput{Name: name, NoApproval: mark == "noapprove"})
		}
	default:
		return false
	}
	return true
}

// readCLIExtMCPToken reads the token from --token-file or --token-stdin, or
// returns nil to keep the token the bridge already has.
func readCLIExtMCPToken(opts cliExtMCPAddOptions) (*string, error) {
	var src io.Reader
	switch {
	case opts.tokenFile != "":
		f, err := os.Open(opts.tokenFile)
		if err != nil {
			return nil, fmt.Errorf("read --token-file: %w", err)
		}
		defer f.Close()
		src = f
	case opts.tokenStdin:
		src = cliExtMCPStdin
	default:
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(src, cliExtMCPMaxToken+cliExtMCPTokenSpace+1))
	if err != nil {
		return nil, fmt.Errorf("read token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if len(raw) > cliExtMCPMaxToken+cliExtMCPTokenSpace || len(token) > cliExtMCPMaxToken || token == "" {
		return nil, errors.New("the token must be 1 to 512 bytes")
	}
	return &token, nil
}

// resolveCLIExtMCPPins takes the hash of each wanted tool from the tools the
// add reply lists, so the pin covers the definition the bridge just fetched.
func resolveCLIExtMCPPins(raw []byte, wanted []extPinInput) ([]extPinInput, error) {
	var reply struct {
		Server extServerView `json:"server"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("unreadable add reply: %w", err)
	}
	offered := make(map[string]string, len(reply.Server.Tools))
	for _, tool := range reply.Server.Tools {
		offered[tool.Name] = tool.SHA256
	}
	pins := make([]extPinInput, 0, len(wanted))
	for _, pin := range wanted {
		hash, ok := offered[pin.Name]
		if !ok {
			return nil, fmt.Errorf("the server does not offer the tool %q", pin.Name)
		}
		pin.SHA256 = hash
		pins = append(pins, pin)
	}
	return pins, nil
}

// runCLIExtMCPPin pins tools by name and hash: tool:sha256[:noapprove].
func runCLIExtMCPPin(do cliRequestFunc, args []string) (cliResult, int) {
	pins := make([]extPinInput, 0, len(args)-1)
	for _, entry := range args[1:] {
		parts := strings.Split(entry, ":")
		if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" || (len(parts) == 3 && parts[2] != "noapprove") {
			return cliResult{}, 2
		}
		pins = append(pins, extPinInput{Name: parts[0], SHA256: parts[1], NoApproval: len(parts) == 3})
	}
	return cliRequestResult(do, http.MethodPost, cliExtMCPServerPath(args[0])+"/pin", map[string]any{"pins": pins})
}
