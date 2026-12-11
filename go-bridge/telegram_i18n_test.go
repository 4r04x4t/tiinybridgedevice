package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// telegramCaptureClient records the text of every sendMessage call instead of
// contacting Telegram.
func telegramCaptureClient(t *testing.T) (*http.Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var texts []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/sendMessage") {
			var payload struct {
				Text string `json:"text"`
			}
			raw, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(raw, &payload)
			mu.Lock()
			texts = append(texts, payload.Text)
			mu.Unlock()
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	})}
	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		sent := texts
		texts = nil
		return sent
	}
}

const englishTelegramHelp = `Tiiny Bridge Bot Commands:
General: /start /menu /help /whoami /about /donate
Chat: /new /system <prompt> /model <id> /temperature <0..2|default> /thinking <on|off|default> /regenerate /presets /preset use <name>
Status & Diagnostics: /status /health /selftest /logs [filter] /errors /disconnects /clear_logs /report /usage /router /npu /sysstatus /sysinfo
Devices: /devices /use_device <ip>
Models: /models /running /load <id> /download <owner/repo> /model_delete <id> /unload <id> /unload_all /interrupt /autostart [id|off] /testmodel <id> /benchmark <suite> <model1,model2> /benchmark_runs /benchmark_results <run_id> /benchmark_rerun <run_id> /benchmark_cancel <run_id>
Routing: /route [client [local|cloud|auto] [duration]]
Hugging Face: /hf_search <query> /hf_files <owner/repo> /hf_inspect <owner/repo> [toolkit=id] [model=id] /hf_import <owner/repo> [toolkit=id] [model=id] /hf_jobs /hf_toolkits /hf_models /hf_ps /hf_mem /hf_load <id> [keep_alive] /hf_unload <id> /hf_unload_all /hf_pull <hf.co/...> /hf_del <id> /hf_ask <model> <prompt>
Config: /client_config <codex|claude|opencode> [model]
AI & Media: /ask <p> /translate <hu|en> <text> /web <q> /research <topic> /img <p> /tts <text> /agent <name> <task> /embed <text> (or send Photo=OCR, Voice=ASR)
Vault & Auth: /login <pw> /vault <q> /vault_files /vault_delete <source_id>
Apps & Power: /apps /webapp_start <name> /webapp_stop <name> /power [on|off] /tiiny_reboot /tiiny_shutdown
Network & VPN: /wifi_status /wifi_scan /wifi_connect <ssid>|<pw> /router_wifi <on|off>
VPN & DynDNS: /vpn /wg_setup /wg_peer [name] <client_pubkey> /dyndns <duckdns|dynv6|off> <domain> <token>
Settings: /settings /set <key> <val> /restart`

func TestTelegramReplyLanguageFollowsLanguageCode(t *testing.T) {
	t.Cleanup(func() { i18n.setDefault("") })
	const unknownEN = "Unknown command. Send /help or /menu"
	const unknownHU = "Ismeretlen parancs. Küldd el a /help vagy a /menu parancsot."
	// Without a sender nobody can be an admin, so an unknown command is refused.
	const adminOnlyHU = "Ez a parancs csak a bot adminisztrátorainak érhető el, a bottal folytatott privát csevegésben."
	cases := []struct {
		name         string
		bridgeLang   string
		languageCode string
		noSender     bool
		want         string
	}{
		{"English client", "", "en", false, unknownEN},
		{"Hungarian client", "", "hu", false, unknownHU},
		{"Hungarian client with region", "", "hu-HU", false, unknownHU},
		{"no language code uses the bridge default", "", "", false, unknownEN},
		{"unknown language uses the bridge default", "", "tlh", false, unknownEN},
		{"malformed language uses the bridge default", "", "../hu", false, unknownEN},
		{"no sender uses the bridge default", "hu", "", true, adminOnlyHU},
		{"unknown language uses a Hungarian bridge default", "hu", "tlh", false, unknownHU},
		{"English client on a Hungarian bridge", "hu", "en", false, unknownEN},
	}
	for _, tc := range cases {
		bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "900101", Lang: tc.bridgeLang})
		client, sent := telegramCaptureClient(t)
		message := &tgMessage{MessageID: 1, Chat: tgChat{ID: 900101}, Text: "/definitely_not_a_command"}
		if !tc.noSender {
			message.From = &tgUser{ID: 900101, LanguageCode: tc.languageCode}
		}
		bridge.handleTGMessage(context.Background(), client, message)
		if got := sent(); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: sent %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTelegramHelpIsTranslatedAndEnglishIsUnchanged(t *testing.T) {
	// The asker is an admin, who is shown every command.
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "900102"})
	client, sent := telegramCaptureClient(t)
	ask := func(languageCode string) string {
		bridge.handleTGMessage(context.Background(), client, &tgMessage{
			MessageID: 1,
			From:      &tgUser{ID: 900102, LanguageCode: languageCode},
			Chat:      tgChat{ID: 900102},
			Text:      "/help",
		})
		got := sent()
		if len(got) != 1 {
			t.Fatalf("/help for %q sent %d messages", languageCode, len(got))
		}
		return got[0]
	}
	if got := ask("en"); got != englishTelegramHelp {
		t.Errorf("English /help changed:\n%s", got)
	}
	hungarian := ask("hu")
	englishLines := strings.Split(englishTelegramHelp, "\n")
	hungarianLines := strings.Split(hungarian, "\n")
	if len(hungarianLines) != len(englishLines) || hungarianLines[0] != "Tiiny Bridge bot parancsok:" {
		t.Fatalf("Hungarian /help:\n%s", hungarian)
	}
	for i := 1; i < len(englishLines); i++ {
		_, englishCommands, _ := strings.Cut(englishLines[i], ": ")
		_, hungarianCommands, _ := strings.Cut(hungarianLines[i], ": ")
		commandsOnly := func(line string) string { return strings.SplitN(line, " (", 2)[0] }
		if commandsOnly(englishCommands) != commandsOnly(hungarianCommands) {
			t.Errorf("line %d: the command list was translated: %q", i, hungarianLines[i])
		}
	}
}

func TestTelegramCallbackUsesSenderLanguage(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token"})
	client, sent := telegramCaptureClient(t)
	for languageCode, want := range map[string]string{"hu": "Megszakítva.", "en": "Canceled.", "tlh": "Canceled."} {
		bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
			ID:      "cb",
			From:    &tgUser{ID: 900103, LanguageCode: languageCode},
			Message: &tgMessage{Chat: tgChat{ID: 900103}},
			Data:    "cxl:not-pending",
		})
		if got := sent(); len(got) != 1 || got[0] != want {
			t.Errorf("language_code %q: sent %q, want %q", languageCode, got, want)
		}
	}
}

func TestTelegramUpdateDecodesLanguageCode(t *testing.T) {
	var update tgUpdate
	raw := `{"update_id":1,"message":{"message_id":2,"from":{"id":7,"username":"u","language_code":"hu"},"chat":{"id":7},"text":"/help"}}`
	if err := json.Unmarshal([]byte(raw), &update); err != nil {
		t.Fatal(err)
	}
	if update.Message == nil || update.Message.From == nil || update.Message.From.LanguageCode != "hu" {
		t.Fatalf("language_code was not decoded: %+v", update.Message)
	}
}

// The Hungarian replies that used to be written in the Go source must read
// exactly as before now that they live in locales/hu.json.
func TestHungarianTelegramWordingIsPreserved(t *testing.T) {
	cases := []struct {
		key  string
		args []string
		want string
	}{
		{"web.no_results", nil, "Nincs webes találat a keresésre."},
		{"telegram.device_unreachable", []string{"error", "E"}, "Tiiny USB nem elérhető: E"},
		{"telegram.device_reachable", []string{"code", "200"}, "Tiiny USB: elérhető (HTTP 200)"},
		{"telegram.npu_status", []string{"status", "S"}, "NPU státusz: S"},
		{"telegram.models_error", []string{"error", "E"}, "Hiba a modellek lekérésekor: E"},
		{"telegram.no_models", nil, "Nincs elérhető modell."},
		{"telegram.models_title", nil, "Elérhető modellek:"},
		{"telegram.control_needs_device", nil, "A modell indításhoz/leállításhoz állítsd be a --device-ip opciót a bridge-en."},
		{"telegram.model_id_required", nil, "Adj meg egy modell ID-t!"},
		{"telegram.error", []string{"error", "E"}, "Hiba: E"},
		{"telegram.no_active_model", nil, "Nem található aktív modell a Tiiny-n (ellenőrizd a /models parancsot vagy a --tg-model opciót)."},
		{"telegram.invalid_model_response", nil, "Érvénytelen válasz a modelltől."},
		{"telegram.interrupt_needs_device", nil, "Az interrupt parancshoz állítsd be a --device-ip vagy --wifi-ip opciót."},
		{"telegram.interrupt_error", []string{"error", "E"}, "Interrupt hiba: E"},
		{"telegram.web_search_error", []string{"error", "E"}, "Webes keresési hiba: E"},
		{"telegram.web_prompt", []string{"query", "Q", "results", "R"},
			"Kérdés: Q\n\nFriss webes találatok:\nR\n\nVálaszolj röviden és pontosan a fenti találatok alapján (ha kell, hivatkozz az URL-re):"},
	}
	for _, tc := range cases {
		if got := tr("hu", tc.key, tc.args...); got != tc.want {
			t.Errorf("tr(hu, %q) = %q, want %q", tc.key, got, tc.want)
		}
		if english := tr("en", tc.key, tc.args...); english == tc.want || english == tc.key {
			t.Errorf("English text for %q is missing or not English: %q", tc.key, english)
		}
	}
}

func TestTelegramStatusReplyInBothLanguages(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	bridge.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("link down")
	})}
	cases := map[string]string{"en": "Tiiny USB unreachable: ", "hu": "Tiiny USB nem elérhető: "}
	for lang, prefix := range cases {
		reply := bridge.tgFetchStatus(withLang(context.Background(), lang))
		if !strings.HasPrefix(reply, prefix) || !strings.Contains(reply, "link down") {
			t.Errorf("%s status = %q, want prefix %q and the error text", lang, reply, prefix)
		}
	}
}

func TestBridgeDefaultLanguageAppliesWithoutASender(t *testing.T) {
	t.Cleanup(func() { i18n.setDefault("") })
	cases := []struct {
		lang          string
		wantNoResults string
		wantDashboard string
		wantUsage     string
	}{
		{"", "No web results for this search.", "Tiiny status\nDevice: 0 discovered · transport default\n", "Usage: /agent <name> <task>"},
		{"hu", "Nincs webes találat a keresésre.", "Tiiny állapot\nEszköz: 0 felderítve · kapcsolat: default\n", "Használat: /agent <name> <task>"},
	}
	for _, tc := range cases {
		bridge := newRouteTestBridge(t, Config{Lang: tc.lang})
		if got := trCtx(context.Background(), "web.no_results"); got != tc.wantNoResults {
			t.Errorf("--lang %q: web tool text = %q", tc.lang, got)
		}
		if got := bridge.tgDashboardText(); !strings.HasPrefix(got, tc.wantDashboard) {
			t.Errorf("--lang %q: dashboard = %q", tc.lang, got)
		}
		if got := bridge.handleTGAgentCommand(context.Background(), "incomplete"); got != tc.wantUsage {
			t.Errorf("--lang %q: usage = %q", tc.lang, got)
		}
	}
	if got := trCtx(withLang(context.Background(), "hu"), "web.no_results"); got != "Nincs webes találat a keresésre." {
		t.Errorf("a Telegram sender's language must win over the default: %q", got)
	}
}

func TestRouterTelegramCommandHonoursAcceptLanguage(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	chatID := int64(900104)
	t.Cleanup(func() {
		tgConvMu.Lock()
		delete(tgConvStore, chatID)
		tgConvMu.Unlock()
	})
	cases := map[string]string{
		"":                  "Conversation history cleared.",
		"hu-HU,hu;q=0.9":    "A beszélgetés előzményei törölve.",
		"tlh, en;q=0.5":     "Conversation history cleared.",
		"de;q=0.9, hu;q=.8": "A beszélgetés előzményei törölve.",
	}
	for accept, want := range cases {
		req := lanTestRequest(http.MethodPost, "/router/telegram/command", strings.NewReader(`{"chat_id":900104,"text":"/new"}`))
		if accept != "" {
			req.Header.Set("Accept-Language", accept)
		}
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		var body struct {
			Reply string `json:"reply"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Reply != want {
			t.Errorf("Accept-Language %q: %d %s, want reply %q", accept, rec.Code, rec.Body.String(), want)
		}
	}
}

func TestHungarianCatalogIsServedMergedWithEnglish(t *testing.T) {
	t.Cleanup(func() { i18n.setDefault("") })
	bridge := newRouteTestBridge(t, Config{Lang: "hu-HU"})
	index := httptest.NewRecorder()
	bridge.ServeHTTP(index, httptest.NewRequest(http.MethodGet, "/i18n", nil))
	if !strings.Contains(index.Body.String(), `"default":"hu"`) || !strings.Contains(index.Body.String(), `"hu"]`) {
		t.Fatalf("/i18n = %s", index.Body.String())
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/i18n/hu.json", nil))
	var texts map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &texts); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("/i18n/hu.json = %d (%v)", rec.Code, err)
	}
	base, _ := i18n.merged(i18nBaseLang)
	if len(texts) != len(base) {
		t.Fatalf("merged Hungarian catalog has %d keys, English has %d", len(texts), len(base))
	}
	if texts["telegram.no_models"] != "Nincs elérhető modell." || texts["telegram.help.hf"] != base["telegram.help.hf"] {
		t.Fatalf("merge is wrong: %q / %q", texts["telegram.no_models"], texts["telegram.help.hf"])
	}
}

var catalogKeyLiteral = regexp.MustCompile(`"((?:telegram|web)\.[a-z0-9_.]+)"`)

// Every key the Go code asks for must exist in en.json, and every Telegram or
// web-tool key in en.json must still be used, so the catalog cannot rot.
func TestCatalogKeysMatchGoSources(t *testing.T) {
	base, _ := i18n.merged(i18nBaseLang)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	var prefixes []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range catalogKeyLiteral.FindAllStringSubmatch(string(source), -1) {
			key := match[1]
			switch {
			case strings.HasSuffix(key, "."):
				prefixes = append(prefixes, key) // built at run time: "prefix." + name
			case base[key] == "":
				t.Errorf("%s uses catalog key %q, which is not in en.json", name, key)
			default:
				used[key] = true
			}
		}
	}
	for key := range base {
		if !strings.HasPrefix(key, "telegram.") && !strings.HasPrefix(key, "web.") {
			continue
		}
		byPrefix := false
		for _, prefix := range prefixes {
			byPrefix = byPrefix || strings.HasPrefix(key, prefix)
		}
		if !used[key] && !byPrefix {
			t.Errorf("en.json key %q is not used by any Go source", key)
		}
	}
	dynamic := map[string][]string{
		"telegram.command.":      {"menu", "status", "models", "model", "load", "hf_search", "hf_ps", "hf_mem", "hf_load", "hf_unload", "hf_unload_all", "ask", "research", "benchmark", "logs", "donate"},
		"telegram.menu.":         {"status", "models", "running", "logs", "benchmark", "donate"},
		"telegram.state.":        {"busy", "ready", "up", "unknown", "free"},
		"telegram.forward.kind.": {"text", "photo", "voice", "audio", "document"},
	}
	for prefix, names := range dynamic {
		for _, name := range names {
			if base[prefix+name] == "" {
				t.Errorf("en.json lacks %q, which the code builds at run time", prefix+name)
			}
		}
	}
}
