package main

import (
	"flag"
	"net/http"
	"strings"
	"testing"
)

func parseGuardrailFlags(t *testing.T, args ...string) Config {
	t.Helper()
	var cfg Config
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	registerGuardrailFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestTokenLimitsComeFromTheEnvironmentOrTheFlags(t *testing.T) {
	for _, tc := range []struct {
		name, output, context string
		args                  []string
		wantOutput, wantChars int
	}{
		{"default", "", "", nil, 0, 0},
		{"environment", "512", " 9000 ", nil, 512, 9000},
		{"flag wins over environment", "512", "9000", []string{"--max-output-tokens", "0", "--max-context-chars", "48000"}, 0, 48000},
		{"invalid environment means no limit", "lots", "99999999999999999999", nil, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TIINY_MAX_OUTPUT_TOKENS", tc.output)
			t.Setenv("TIINY_MAX_CONTEXT_CHARS", tc.context)
			cfg := parseGuardrailFlags(t, tc.args...)
			if cfg.MaxOutputTokens != tc.wantOutput || cfg.MaxContextChars != tc.wantChars {
				t.Fatalf("limits = %d, %d; want %d, %d", cfg.MaxOutputTokens, cfg.MaxContextChars, tc.wantOutput, tc.wantChars)
			}
		})
	}
}

// Local mode passes no flags: the limits saved in the WebUI reach the next
// start only through local.env.
func TestTokenLimitsSavedInLocalModeSurviveTheRestart(t *testing.T) {
	useLocalEnv(t, "")
	bridge := newRouteTestBridge(t, Config{})
	rec := serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings", `{"max_output_tokens":512,"max_context_chars":9000}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("save = %d %s", rec.Code, rec.Body.String())
	}
	keys := []string{"TIINY_MAX_OUTPUT_TOKENS", "TIINY_MAX_CONTEXT_CHARS"}
	for i, value := range localWrapperEnv(t, keys...) {
		t.Setenv(keys[i], value)
	}
	if cfg := parseGuardrailFlags(t); cfg.MaxOutputTokens != 512 || cfg.MaxContextChars != 9000 {
		t.Fatalf("limits after the restart = %d, %d; want 512, 9000", cfg.MaxOutputTokens, cfg.MaxContextChars)
	}
}
