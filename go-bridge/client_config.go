package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Helpers behind GET/POST /router/client-config (handleRouterClientConfig in router_admin.go):
// request parsing, one builder per client tool, and response writing.

const unsupportedClientConfigMessage = "unsupported client (use codex|claude|opencode|aider|cline|roo|continue|zed|copilot|goose|gemini-cli|cursor|mcp|tiiny-desktop|home-assistant|obsidian|kali|blackarch)"

// clientConfigTokenRef is the placeholder clients expand from their own environment; the bridge
// never writes a real token into a generated snippet.
const clientConfigTokenRef = "${TIINY_BRIDGE_TOKEN}"

// clientConfigRequest holds the fully resolved parameters of one client-config request.
type clientConfigRequest struct {
	Client          string
	Model           string
	HelperModel     string // fast/weak/FIM model; falls back to Model
	Profile         clientModelProfile
	CodexMode       string // "profile" omits the top-level codex defaults
	ApprovalPolicy  string
	SandboxMode     string
	ProviderID      string
	ProviderName    string
	EnvKey          string
	WireAPI         string
	TrustedProjects string
	IncludeMCP      bool
	NetworkAccess   bool
	Host            string
	BaseOrigin      string
	Raw             bool // format=raw: plain-text attachment instead of the JSON envelope
}

func (p *clientConfigRequest) openAIBase() string { return p.BaseOrigin + "/v1" }

func (p *clientConfigRequest) mcpURL() string { return p.BaseOrigin + "/mcp" }

// clientConfigBuilder renders the configuration snippet of one client tool.
type clientConfigBuilder func(p *clientConfigRequest) (filename, text string)

var clientConfigBuilders = map[string]clientConfigBuilder{
	"codex":          buildCodexClientConfig,
	"claude":         buildClaudeClientConfig,
	"opencode":       buildOpenCodeClientConfig,
	"mcp":            buildMCPClientConfig,
	"tiiny-desktop":  buildTiinyDesktopClientConfig,
	"home-assistant": buildHomeAssistantClientConfig,
	"aider":          buildAiderClientConfig,
	"cline":          buildClineClientConfig,
	"roo":            buildClineClientConfig,
	"continue":       buildContinueClientConfig,
	"zed":            buildZedClientConfig,
	"copilot":        buildCopilotClientConfig,
	"goose":          buildGooseClientConfig,
	"gemini-cli":     buildGeminiCLIClientConfig,
	"cursor":         buildCursorClientConfig,
	"obsidian":       buildGenericOpenAIClientConfig,
	"kali":           buildGenericOpenAIClientConfig,
	"blackarch":      buildGenericOpenAIClientConfig,
}

// clientConfigPicker resolves one parameter: JSON body value first, then query string, then fallback.
type clientConfigPicker struct{ query url.Values }

func (p clientConfigPicker) str(cur, key, fallback string) string {
	if strings.TrimSpace(cur) != "" {
		return strings.TrimSpace(cur)
	}
	if v := strings.TrimSpace(p.query.Get(key)); v != "" {
		return v
	}
	return fallback
}

func (p clientConfigPicker) num(cur int, key string, fallback int) int {
	if cur > 0 {
		return cur
	}
	v := strings.TrimSpace(p.query.Get(key))
	if v == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
		return n
	}
	return fallback
}

// flag defaults to true; only an explicit JSON boolean or the exact query value "false" disables it.
func (p clientConfigPicker) flag(cur *bool, key string) bool {
	if cur != nil {
		return *cur
	}
	return p.query.Get(key) != "false"
}

func (b *Bridge) parseClientConfigRequest(r *http.Request) *clientConfigRequest {
	var opts clientConfigOptions
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&opts)
	}
	q := r.URL.Query()
	pick := clientConfigPicker{query: q}
	req := &clientConfigRequest{
		Client:    strings.ToLower(pick.str(opts.Client, "client", "codex")),
		CodexMode: strings.ToLower(strings.TrimSpace(q.Get("mode"))),
		Raw:       q.Get("format") == "raw",
	}
	req.Model, req.Profile = b.resolveClientConfigProfile(r.Context(), opts, pick)
	req.HelperModel = b.cfg.HelperModel
	if req.HelperModel == "" {
		req.HelperModel = req.Model
	}
	b.applyClientConfigOptions(req, opts, pick)
	req.Host, req.BaseOrigin = b.clientConfigOrigin(r)
	return req
}

// resolveClientConfigProfile looks the model up on the device and applies the caller's overrides.
func (b *Bridge) resolveClientConfigProfile(ctx context.Context, opts clientConfigOptions, pick clientConfigPicker) (string, clientModelProfile) {
	model, prof := b.lookupLiveModelMetadata(ctx, pick.str(opts.Model, "model", b.cfg.DefaultModel))
	prof.ContextWindow = pick.num(opts.ContextWindow, "context_window", prof.ContextWindow)
	// The auto-compact default follows an overridden context window, so it is derived after it.
	prof.AutoCompactLimit = pick.num(opts.AutoCompactLimit, "auto_compact_limit", defaultAutoCompactLimit(prof.ContextWindow))
	prof.ToolOutputLimit = pick.num(opts.ToolOutputLimit, "tool_output_limit", prof.ToolOutputLimit)
	prof.ReasoningEffort = pick.str(opts.ReasoningEffort, "reasoning_effort", prof.ReasoningEffort)
	prof.ReasoningSummary = pick.str(opts.ReasoningSummary, "reasoning_summary", prof.ReasoningSummary)
	return model, prof
}

func (b *Bridge) applyClientConfigOptions(req *clientConfigRequest, opts clientConfigOptions, pick clientConfigPicker) {
	req.ApprovalPolicy = pick.str(opts.ApprovalPolicy, "approval_policy", "")
	req.SandboxMode = pick.str(opts.SandboxMode, "sandbox_mode", "")
	req.ProviderID = pick.str(opts.ProviderID, "provider_id", "tiiny")
	req.ProviderName = pick.str(opts.ProviderName, "provider_name", defaultClientConfigProviderName(req.Model))
	req.EnvKey = pick.str(opts.EnvKey, "env_key", b.defaultClientConfigEnvKey())
	req.WireAPI = pick.str(opts.WireAPI, "wire_api", "responses")
	req.TrustedProjects = pick.str(opts.TrustedProjects, "trusted_projects", "")
	req.IncludeMCP = pick.flag(opts.IncludeMCP, "include_mcp")
	req.NetworkAccess = pick.flag(opts.NetworkAccess, "network_access")
}

func defaultClientConfigProviderName(model string) string {
	if strings.HasPrefix(model, "hf.co/") {
		return "Tiiny HF-GGUF (" + strings.TrimPrefix(model, "hf.co/") + ")"
	}
	return "Tiiny NPU (" + model + ")"
}

// defaultClientConfigEnvKey names an API-key variable only when the bridge actually requires a token.
func (b *Bridge) defaultClientConfigEnvKey() string {
	if b.cfg.BridgeToken != "" || b.cfg.ClientTokens != "" {
		return "TIINY_API_KEY"
	}
	return ""
}

// clientConfigOrigin returns the host and scheme://host the client should use to reach the bridge.
func (b *Bridge) clientConfigOrigin(r *http.Request) (host, baseOrigin string) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host = r.Host
	if host == "" {
		host = b.clientConfigFallbackHost()
	}
	return host, scheme + "://" + host
}

// clientConfigFallbackHost is used when the request has no Host header: the first non-loopback
// local address (else 127.0.0.1) with the listen port.
func (b *Bridge) clientConfigFallbackHost() string {
	_, port, _ := net.SplitHostPort(b.cfg.ListenAddr)
	if port == "" {
		port = "11435"
	}
	localHost := "127.0.0.1"
	for _, ip := range localCertIPs() {
		if !ip.IsLoopback() {
			localHost = ip.String()
			break
		}
	}
	return net.JoinHostPort(localHost, port)
}

func writeClientConfigResponse(w http.ResponseWriter, p *clientConfigRequest, filename, cfgText string) {
	if p.Raw {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(cfgText))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"client":   p.Client,
		"model":    p.Model,
		"filename": filename,
		"base_url": p.BaseOrigin,
		"profile":  p.Profile,
		"config":   cfgText,
	})
}

// marshalClientConfigJSON renders a JSON snippet the way every JSON-based client config is emitted.
func marshalClientConfigJSON(v any) string {
	raw, _ := json.MarshalIndent(v, "", "  ")
	return string(raw) + "\n"
}

const codexProfilesTemplate = "\n# Temporary local profiles (codex --profile tiiny / codex --profile tiiny-fast):\n# Optional shell aliases: alias codex-local='codex --profile tiiny'  alias codex-cloud='codex'\n[profiles.tiiny]\nmodel = %q\nmodel_provider = %q\n\n[profiles.tiiny-fast]\nmodel = %q\nmodel_provider = %q\n"

// buildCodexClientConfig emits ~/.codex/config.toml. mode=profile leaves out everything that
// would overwrite the user's top-level defaults and keeps only provider, MCP and profile tables.
func buildCodexClientConfig(p *clientConfigRequest) (string, string) {
	profileOnly := p.CodexMode == "profile"
	var sb strings.Builder
	if !profileOnly {
		writeCodexDefaults(&sb, p)
	}
	writeCodexProvider(&sb, p)
	if !profileOnly {
		writeCodexWorkspace(&sb, p)
	}
	if p.IncludeMCP {
		fmt.Fprintf(&sb, "\n[mcp_servers.tiiny-bridge]\nurl = %q\n", p.mcpURL())
	}
	fmt.Fprintf(&sb, codexProfilesTemplate, p.Model, p.ProviderID, p.HelperModel, p.ProviderID)
	return "config.toml", sb.String()
}

func writeTOMLStringIfSet(sb *strings.Builder, key, value string) {
	if value != "" {
		fmt.Fprintf(sb, "%s = %q\n", key, value)
	}
}

func writeCodexDefaults(sb *strings.Builder, p *clientConfigRequest) {
	fmt.Fprintf(sb, "model = %q\n", p.Model)
	fmt.Fprintf(sb, "model_provider = %q\n", p.ProviderID)
	fmt.Fprintf(sb, "model_context_window = %d\n", p.Profile.ContextWindow)
	fmt.Fprintf(sb, "model_auto_compact_token_limit = %d\n", p.Profile.AutoCompactLimit)
	fmt.Fprintf(sb, "tool_output_token_limit = %d\n", p.Profile.ToolOutputLimit)
	writeTOMLStringIfSet(sb, "model_reasoning_effort", p.Profile.ReasoningEffort)
	writeTOMLStringIfSet(sb, "model_reasoning_summary", p.Profile.ReasoningSummary)
	writeTOMLStringIfSet(sb, "approval_policy", p.ApprovalPolicy)
	writeTOMLStringIfSet(sb, "sandbox_mode", p.SandboxMode)
}

// tomlKey writes s as a TOML key: as it is when it is a bare key, otherwise
// as a quoted key. Unquoted, a provider id with a dot would name a nested
// table, and one with "]" and a line break could add tables of its own to
// the user's Codex config.
func tomlKey(s string) string {
	bare := s != ""
	for _, r := range s {
		bare = bare && (r == '_' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}
	if bare {
		return s
	}
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case r == '\n':
			sb.WriteString(`\n`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&sb, `\u%04X`, r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

func writeCodexProvider(sb *strings.Builder, p *clientConfigRequest) {
	fmt.Fprintf(sb, "\n[model_providers.%s]\n", tomlKey(p.ProviderID))
	fmt.Fprintf(sb, "base_url = %q\n", p.openAIBase())
	writeTOMLStringIfSet(sb, "env_key", p.EnvKey)
	fmt.Fprintf(sb, "name = %q\n", p.ProviderName)
	fmt.Fprintf(sb, "wire_api = %q\n", p.WireAPI)
}

// writeCodexWorkspace emits the trusted project tables and the sandbox network switch.
func writeCodexWorkspace(sb *strings.Builder, p *clientConfigRequest) {
	for _, proj := range strings.Split(p.TrustedProjects, ",") {
		if path := strings.TrimSpace(proj); path != "" {
			fmt.Fprintf(sb, "\n[projects.%q]\ntrust_level = \"trusted\"\n", path)
		}
	}
	fmt.Fprintf(sb, "\n[sandbox_workspace_write]\nnetwork_access = %v\n", p.NetworkAccess)
}

func buildClaudeClientConfig(p *clientConfigRequest) (string, string) {
	keyRef := clientConfigTokenRef
	if p.EnvKey != "" {
		keyRef = fmt.Sprintf("${%s}", p.EnvKey)
	}
	return "tiiny.json", marshalClientConfigJSON(map[string]any{
		"_comment": "Unsupported by Anthropic: Mode A fully-local Claude Code profile. Launch with: claude --settings ~/.claude/tiiny.json",
		"env": map[string]any{
			"ANTHROPIC_BASE_URL":                       p.BaseOrigin + "/anthropic",
			"ANTHROPIC_AUTH_TOKEN":                     keyRef,
			"ANTHROPIC_MODEL":                          p.Model,
			"ANTHROPIC_DEFAULT_OPUS_MODEL":             p.Model,
			"ANTHROPIC_DEFAULT_SONNET_MODEL":           p.Model,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL":            p.HelperModel,
			"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            fmt.Sprintf("%d", p.Profile.MaxOutputTokens),
			"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS":   "1",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
			"DISABLE_PROMPT_CACHING":                   "1",
			"CLAUDE_CODE_DISABLE_THINKING":             "1",
			"CLAUDE_CODE_ATTRIBUTION_HEADER":           "0",
		},
	})
}

func buildOpenCodeClientConfig(p *clientConfigRequest) (string, string) {
	apiKeyVal := "tiiny"
	if p.EnvKey != "" {
		apiKeyVal = "{env:" + p.EnvKey + "}"
	}
	return "opencode.json", marshalClientConfigJSON(map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"provider": map[string]any{
			p.ProviderID: map[string]any{
				"npm":     "@ai-sdk/openai-compatible",
				"name":    p.ProviderName,
				"options": map[string]any{"baseURL": p.openAIBase(), "apiKey": apiKeyVal},
				"models": map[string]any{
					p.Model: map[string]any{
						"name":  p.Model,
						"limit": map[string]any{"context": p.Profile.ContextWindow, "output": p.Profile.MaxOutputTokens},
					},
				},
			},
		},
		"model": p.ProviderID + "/" + p.Model,
	})
}

func buildMCPClientConfig(p *clientConfigRequest) (string, string) {
	return "mcp_config.json", marshalClientConfigJSON(map[string]any{
		"mcpServers": map[string]any{
			"tiiny-bridge": map[string]any{"serverUrl": p.mcpURL()},
		},
	})
}

const tiinyDesktopRemoteTemplate = `#!/usr/bin/env bash
set -euo pipefail
# Run on your remote PC (over WireGuard / Tailscale) so the official Tiiny Desktop app
# discovers and connects to your remote Tiiny through %s.
BIN="$(command -v tiiny-bridge || true)"
if [ -z "$BIN" ]; then
  echo "tiiny-bridge not found in PATH for $(uname -s)/$(uname -m)" >&2
  exit 1
fi
# Grant low-port bind capability once instead of running as root:
#   sudo setcap cap_net_bind_service=+ep "$BIN"
exec "$BIN" --tiinyos-compat --device-ip %s --listen 127.0.0.1:11435 \
  --tiinyos-http-addr 127.0.0.1:80 --tiinyos-upgrade-addr 127.0.0.1:5555 --tiinyos-discovery-addr 127.0.0.1:39218
`

func buildTiinyDesktopClientConfig(p *clientConfigRequest) (string, string) {
	remoteHost := strings.Split(p.Host, ":")[0]
	return "tiiny-desktop-remote.sh", fmt.Sprintf(tiinyDesktopRemoteTemplate, p.BaseOrigin, remoteHost)
}

func buildHomeAssistantClientConfig(p *clientConfigRequest) (string, string) {
	return "home-assistant-openai.yaml", fmt.Sprintf(`# Home Assistant Extended OpenAI Conversation / Ollama config
base_url: %s/v1
api_key: tiiny
model: %s
`, p.BaseOrigin, p.Model)
}

func buildAiderClientConfig(p *clientConfigRequest) (string, string) {
	return ".aider.conf.yml", fmt.Sprintf("# Aider config (use --weak-model for local commits/summaries)\nopenai-api-base: %s/v1\nopenai-api-key: ${TIINY_BRIDGE_TOKEN}\nmodel: openai/%s\nweak-model: openai/%s\n",
		p.BaseOrigin, p.Model, p.HelperModel)
}

// buildClineClientConfig serves both cline and roo; only the filename differs.
func buildClineClientConfig(p *clientConfigRequest) (string, string) {
	return p.Client + "-tiiny.json", marshalClientConfigJSON(map[string]any{
		"apiProvider":       "openai",
		"openAiBaseUrl":     p.openAIBase(),
		"openAiModelId":     p.Model,
		"openAiApiKey":      clientConfigTokenRef,
		"planActSeparate":   true,
		"recommended_split": "Plan on cloud, Act on local Tiiny",
	})
}

func buildContinueClientConfig(p *clientConfigRequest) (string, string) {
	return "continue-tiiny.json", marshalClientConfigJSON(map[string]any{
		"models": []map[string]any{
			{"title": "Tiiny Local Chat", "provider": "openai", "apiBase": p.openAIBase(), "model": p.Model, "apiKey": clientConfigTokenRef, "roles": []string{"chat", "edit", "apply"}},
		},
		"tabAutocompleteModel": map[string]any{
			"title": "Tiiny Local FIM", "provider": "openai", "apiBase": p.openAIBase(), "model": p.HelperModel, "apiKey": clientConfigTokenRef,
		},
	})
}

func buildZedClientConfig(p *clientConfigRequest) (string, string) {
	return "zed-settings.json", marshalClientConfigJSON(map[string]any{
		"language_models": map[string]any{
			"openai": map[string]any{"api_url": p.openAIBase(), "available_models": []map[string]any{{"name": p.Model, "max_tokens": p.Profile.ContextWindow}}},
			"ollama": map[string]any{"api_url": p.BaseOrigin + "/ollama"},
		},
	})
}

func buildCopilotClientConfig(p *clientConfigRequest) (string, string) {
	return "vscode-copilot-byok.json", marshalClientConfigJSON(map[string]any{
		"github.copilot.chat.byok.ollamaEndpoint": p.BaseOrigin + "/ollama",
		"model": p.Model,
	})
}

func buildGooseClientConfig(p *clientConfigRequest) (string, string) {
	return "goose-profiles.yaml", fmt.Sprintf("# Equivalent environment: GOOSE_PROVIDER=openai GOOSE_MODEL=%s\ndefault:\n  provider: openai\n  processor: %s\n  openai_host: %s\n  openai_api_key: ${TIINY_BRIDGE_TOKEN}\n",
		p.Model, p.Model, p.openAIBase())
}

// clientConfigMCPStdioServers is the MCP delegation block shared by gemini-cli and cursor.
func clientConfigMCPStdioServers(p *clientConfigRequest) map[string]any {
	return map[string]any{
		"tiiny-bridge": map[string]any{
			"command": "tiiny-bridge",
			"args":    []string{"--mcp-stdio", "--mcp-url", p.mcpURL()},
		},
	}
}

func buildGeminiCLIClientConfig(p *clientConfigRequest) (string, string) {
	return p.Client + "-mcp.json", marshalClientConfigJSON(map[string]any{
		"_note":      "Use MCP delegation (T-AG-4) with tiiny-bridge --mcp-stdio",
		"mcpServers": clientConfigMCPStdioServers(p),
	})
}

func buildCursorClientConfig(p *clientConfigRequest) (string, string) {
	return "cursor-mcp-and-openai.json", marshalClientConfigJSON(map[string]any{
		"openai": map[string]any{
			"apiBase": p.openAIBase(),
			"model":   p.Model,
			"apiKey":  clientConfigTokenRef,
		},
		"mcpServers": clientConfigMCPStdioServers(p),
	})
}

// buildGenericOpenAIClientConfig serves obsidian, kali and blackarch; only the filename differs.
func buildGenericOpenAIClientConfig(p *clientConfigRequest) (string, string) {
	return p.Client + "-tiiny.json", marshalClientConfigJSON(map[string]any{
		"provider": "openai",
		"apiBase":  p.openAIBase(),
		"model":    p.Model,
		"apiKey":   "CHANGE_ME",
	})
}
