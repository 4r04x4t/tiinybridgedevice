package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// newTelegramBookkeepingBridge has admin 7 and user 8 and canned device
// replies; the bridge's own admin API is stubbed.
func newTelegramBookkeepingBridge(t *testing.T) (*Bridge, *telegramCapture) {
	t.Helper()
	stubTelegramLocalAPI(t)
	forgetTelegramChats(t, 7, 8)
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	bridge.cfg.TGModel = "chat-model"
	return bridge, capture
}

func TestTelegramStartGreetsAndShowsTheMenu(t *testing.T) {
	bridge, capture := newTelegramBookkeepingBridge(t)

	sendTelegramText(bridge, capture, 8, 8, "/start")

	got := capture.all()
	if !strings.Contains(got, "Hello") || !strings.Contains(got, "Tiiny Bridge Menu") || !strings.Contains(got, `"callback_data":"menu:status"`) {
		t.Fatalf("/start answered %s, want a greeting with the menu", got)
	}
	if hungarian := tr("hu", "telegram.start_greeting"); hungarian == tr("en", "telegram.start_greeting") {
		t.Fatalf("the greeting has no Hungarian text")
	}
}

// Tapping a command in Telegram's command menu sends it without an argument.
func TestTelegramBareCommandAnswersWithItsUsage(t *testing.T) {
	cases := map[string]string{
		"/ask":       "Usage: /ask <question>",
		"/research":  "Usage: /research <topic>",
		"/benchmark": "Usage: /benchmark <smoke|multilingual|coding|reasoning> <model1,model2>",
		"/web":       "Usage: /web <query>",
		"/img":       "Usage: /img <prompt>",
		"/tts":       "Usage: /tts <text>",
		"/vault":     "Usage: /vault <question>",
		"/model":     "Usage: /model <id>",
		"/load":      "Usage: /load <id>",
		"/hf_search": "Usage: /hf_search <query>",
		"/hf_load":   "Usage: /hf_load <hf.co/owner/repo> [keep_alive]",
		"/hf_unload": "Usage: /hf_unload <hf.co/owner/repo>",
		"/hf_del":    "Usage: /hf_del <id>",
		"/ask@a_bot": "Usage: /ask <question>",
	}
	for command, want := range cases {
		t.Run(command, func(t *testing.T) {
			bridge, capture := newTelegramBookkeepingBridge(t)
			sendTelegramText(bridge, capture, 7, 7, command)
			if got := capture.texts(); !strings.Contains(got, want) || strings.Contains(got, "Unknown command") {
				t.Fatalf("bare %s answered %s, want %q", command, got, want)
			}
		})
	}
}

func TestTelegramEveryRegisteredCommandWorksWhenTapped(t *testing.T) {
	for _, entry := range tgMenuCommandList(true) {
		name := entry["command"]
		t.Run(name, func(t *testing.T) {
			bridge, capture := newTelegramBookkeepingBridge(t)
			sendTelegramText(bridge, capture, 7, 7, "/"+name)
			if got := capture.all(); got == "" || strings.Contains(got, "Unknown command") {
				t.Fatalf("tapping /%s in the command menu answered %q", name, got)
			}
		})
	}
}

var tgHelpCommandWord = regexp.MustCompile(`(^|[\s|])(/[a-z_]+)`)

func telegramHelpCommands(help string) map[string]bool {
	commands := map[string]bool{}
	for _, match := range tgHelpCommandWord.FindAllStringSubmatch(help, -1) {
		commands[match[2]] = true
	}
	return commands
}

func telegramHelpFor(t *testing.T, user int64) string {
	t.Helper()
	bridge, capture := newTelegramBookkeepingBridge(t)
	sendTelegramText(bridge, capture, user, user, "/help")
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(capture.all()), &payload); err != nil || payload.Text == "" {
		t.Fatalf("/help sent %q", capture.all())
	}
	return payload.Text
}

func TestTelegramHelpListsEveryHandledCommand(t *testing.T) {
	listed := telegramHelpCommands(telegramHelpFor(t, 7))
	handled := strings.Fields(`/about /agent /benchmark /benchmark_runs /benchmark_results /benchmark_rerun /benchmark_cancel /donate /errors /disconnects /clear_logs /help /menu /model /new /preset /presets
		/regenerate /report /research /system /temperature /thinking /translate /testmodel /usage /whoami /start
		/status /health /selftest /logs /router /npu /sysstatus /sysinfo /devices /use_device /models /running /load /download /model_delete
		/unload /unload_all /interrupt /autostart /route /hf_search /hf_files /hf_import /hf_inspect /hf_jobs /hf_toolkits /hf_models /hf_ps /hf_mem /hf_load /hf_unload /hf_unload_all /hf_pull /hf_del /hf_ask /client_config /ask /web
		/img /tts /embed /login /vault /vault_files /vault_delete /apps /webapp_start /webapp_stop /power /tiiny_reboot
		/tiiny_shutdown /wifi_status /wifi_scan /wifi_connect /router_wifi /vpn /wg_setup /wg_peer /dyndns /settings
		/set /restart`)
	for _, command := range handled {
		if !listed[command] {
			t.Errorf("/help omits %s", command)
		}
	}
	for command := range tgUserCommands {
		if !listed[command] {
			t.Errorf("/help omits the user-level command %s", command)
		}
	}
}

func TestTelegramHelpForANonAdminListsOnlyUserCommands(t *testing.T) {
	help := telegramHelpFor(t, 8)
	listed := telegramHelpCommands(help)
	for command := range listed {
		if !tgUserCommands[command] {
			t.Errorf("a user who is not an admin is shown the admin command %s", command)
		}
	}
	for command := range tgUserCommands {
		if !listed[command] {
			t.Errorf("the help of a user omits %s", command)
		}
	}
	for _, line := range strings.Split(help, "\n")[1:] {
		if _, commands, _ := strings.Cut(line, ": "); strings.TrimSpace(commands) == "" {
			t.Errorf("the help of a user has an empty section: %q", line)
		}
	}
}

// tgCommandRegistry records setMyCommands calls as "<scope>: <names>".
type tgCommandRegistry struct {
	mu    sync.Mutex
	calls []string
}

func (r *tgCommandRegistry) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(req.Body)
		var body struct {
			Commands []struct {
				Command     string `json:"command"`
				Description string `json:"description"`
			} `json:"commands"`
			Scope *struct {
				Type   string `json:"type"`
				ChatID int64  `json:"chat_id"`
			} `json:"scope"`
		}
		_ = json.Unmarshal(raw, &body)
		if strings.HasSuffix(req.URL.Path, "/setMyCommands") {
			scope := "default"
			if body.Scope != nil {
				scope = body.Scope.Type + " " + strconv.FormatInt(body.Scope.ChatID, 10)
			}
			var names []string
			for _, command := range body.Commands {
				if command.Description == "" {
					names = append(names, command.Command+"(no description)")
					continue
				}
				names = append(names, command.Command)
			}
			r.mu.Lock()
			r.calls = append(r.calls, scope+": "+strings.Join(names, " "))
			r.mu.Unlock()
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
	})}
}

func TestTelegramRegistersAdminCommandsOnlyForAdminChats(t *testing.T) {
	cases := []struct {
		name   string
		admins string
		chats  []string
	}{
		{"with an admin list", "7", []string{"chat 7"}},
		{"without an admin list every allowed user is an admin", "", []string{"chat 7", "chat 8"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, _, _ := newTelegramAdminBridge(t, tc.admins)
			registry := &tgCommandRegistry{}

			bridge.tgSetMyCommands(context.Background(), registry.client())

			got := append([]string(nil), registry.calls...)
			sort.Strings(got[1:])
			if len(got) != 1+len(tc.chats) || !strings.HasPrefix(got[0], "default: ") {
				t.Fatalf("registered command scopes: %q", got)
			}
			if !strings.Contains(" "+got[0]+" ", " model ") || strings.Contains(" "+got[0]+" ", " load ") {
				t.Fatalf("default command list has the wrong roles: %s", got[0])
			}
			for i, chat := range tc.chats {
				if !strings.HasPrefix(got[i+1], chat+": ") || !strings.Contains(" "+got[i+1]+" ", " load ") {
					t.Fatalf("missing admin commands for %s: %q", chat, got)
				}
			}
		})
	}
}

func TestTelegramMenuOffersEveryAuthorizedHelpCommand(t *testing.T) {
	for _, admin := range []bool{false, true} {
		seen := map[string]bool{}
		commands := tgMenuCommandList(admin)
		if len(commands) > 100 {
			t.Fatalf("admin=%v: %d commands exceed Telegram's limit", admin, len(commands))
		}
		for _, command := range commands {
			name, description := command["command"], command["description"]
			if seen[name] || name == "" || description == "" || len([]rune(description)) > 256 {
				t.Fatalf("admin=%v: invalid or duplicate command %q: %q", admin, name, description)
			}
			if !admin && !tgUserCommands["/"+name] {
				t.Errorf("admin command /%s appears in the default menu", name)
			}
			seen[name] = true
		}
		for _, section := range tgHelpSections {
			for _, syntax := range section.commands {
				word := tgCommandWord(syntax)
				if (admin || tgUserCommands[word]) && !seen[strings.TrimPrefix(word, "/")] {
					t.Errorf("admin=%v: menu omits %s", admin, word)
				}
			}
		}
	}
}

func TestTelegramCommandWordIsNormalisedOnce(t *testing.T) {
	cases := []struct {
		name string
		user int64
		text string
		want string
	}{
		{"bot suffix", 8, "/menu@my_bot", "Tiiny Bridge Menu"},
		{"upper case and bot suffix", 8, "/Help@my_bot", "Tiiny Bridge Bot Commands"},
		{"upper case", 8, "/STATUS", "reachable (HTTP 200)"},
		{"suffix with an argument", 8, "/ask@my_bot what is new", `"text":"reply"`},
		{"argument keeps its case", 8, "/system@my_bot Be Concise", "System prompt updated"},
		{"admin command with a suffix", 7, "/unload_all@my_bot", "Confirm action: /unload_all"},
		{"admin gate still applies", 8, "/Logs@my_bot", "only for bot admins"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, capture := newTelegramBookkeepingBridge(t)
			sendTelegramText(bridge, capture, tc.user, tc.user, tc.text)
			if got := capture.all(); !strings.Contains(got, tc.want) || strings.Contains(got, "Unknown command") {
				t.Fatalf("%q answered %s, want %q", tc.text, got, tc.want)
			}
		})
	}
	bridge, capture := newTelegramBookkeepingBridge(t)
	sendTelegramText(bridge, capture, 8, 8, "/System Be Concise")
	state := getOrCreateTGChatState(8)
	tgConvMu.Lock()
	system := state.SystemPrompt
	tgConvMu.Unlock()
	if system != "Be Concise" {
		t.Fatalf("the argument of a normalised command changed: system prompt = %q", system)
	}
	normalised := map[string]string{
		"/Menu@my_bot": "/menu", "  /LOAD@bot  Model-A ": "/load  Model-A", "plain Text": "plain Text", "/": "/", "": "",
	}
	for text, want := range normalised {
		if got := tgNormalizeCommand(text); got != want {
			t.Errorf("tgNormalizeCommand(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestTelegramAboutIsAUserCommandLikeDonate(t *testing.T) {
	for _, command := range []string{"/about", "/donate"} {
		bridge, capture := newTelegramBookkeepingBridge(t)
		sendTelegramText(bridge, capture, 8, 8, command)
		if got := capture.all(); !strings.Contains(got, projectRepoURL) || strings.Contains(got, "only for bot admins") {
			t.Fatalf("%s from a user who is not an admin answered %s", command, got)
		}
	}
}

// texts returns the message texts the bot sent, decoded from the request
// bodies (where "<" and ">" are escaped).
func (c *telegramCapture) texts() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var texts []string
	for _, body := range c.bodies {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(body), &payload)
		texts = append(texts, payload.Text)
	}
	return strings.Join(texts, "\n")
}
