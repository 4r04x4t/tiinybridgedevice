package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockableTiiny answers like a Tiiny whose encrypted data disk is closed after
// a power loss. The replies are those of a real device (2026-12-23), without
// its identifiers.
type lockableTiiny struct {
	mu        sync.Mutex
	state     string   // "locked", "unlocking" or "unlocked"
	afterKey  []string // the states that follow a valid unlock request
	logins    int
	unlocks   int
	validKey  string
	noState   bool   // an older firmware without /v1/data/state
	stateDown bool   // /v1/data/state answers 502
	unlockAs  string // data_state of the unlock reply; "" sends none, "now" the real one
	refuse401 bool   // a bad key gets 401 instead of a 200 reply with not_auth
	passwords []string
	connected map[string]string
}

func (d *lockableTiiny) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Host != tiinyAuthHost {
		if d.state != "unlocked" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html><title>502 Bad Gateway</title></html>"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
		return
	}
	body := map[string]string{}
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch r.URL.Path {
	case "/api/v1/account/auth":
		d.logins++
		d.passwords = append(d.passwords, body["password"])
		if body["password"] != "right" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "password_wrong"})
			return
		}
		d.validKey = "fresh-key"
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "device_id": "TNY-TEST", "auth_key": d.validKey, "attestation": "signed-proof", "data_state": d.state})
	case "/api/v1/account/unlock_with_auth_key":
		d.unlocks++
		if body["auth_key"] != d.validKey {
			if d.refuse401 {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not_auth"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "not_auth", "error_code": 190002, "data_state": d.state})
			return
		}
		reply := map[string]any{"status": "ok"}
		if d.unlockAs != "" {
			reply["data_state"] = d.unlockAs
		}
		d.advance()
		if d.unlockAs == "now" {
			reply["data_state"] = d.state
		}
		writeJSON(w, http.StatusOK, reply)
	case "/v1/data/state":
		if d.stateDown {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if d.noState {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data_state": d.state, "requires_unlock": d.state == "locked", "boot_state": "ready"})
		if d.state == "unlocking" {
			d.advance()
		}
	case "/api/v1/connect":
		d.connected = body
		status := "not_auth"
		if body["auth_key"] == d.validKey {
			status = "ok"
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": status, "data_state": d.state})
	default:
		http.NotFound(w, r)
	}
}

func (d *lockableTiiny) set(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
}

func (d *lockableTiiny) advance() {
	if len(d.afterKey) > 0 {
		d.state, d.afterKey = d.afterKey[0], d.afterKey[1:]
	}
}

func newLockedBridge(t *testing.T, device *lockableTiiny, cfg Config) *Bridge {
	t.Helper()
	previous := dataUnlockPoll
	dataUnlockPoll = time.Millisecond
	t.Cleanup(func() { dataUnlockPoll = previous })
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	cfg.DeviceIP = strings.TrimPrefix(server.URL, "http://")
	cfg.OpenAIUpstream = "http://openai.api.tiiny/v1"
	return newRouteTestBridge(t, cfg)
}

func postLogin(t *testing.T, bridge *Bridge, password string) (int, string, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/login", strings.NewReader(`{"password":"`+password+`"}`)))
	reply := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, rec.Body.String(), reply
}

// Signing in used to stop after the password: the Tiiny app opens the data disk
// with a second request, without which no model can start.
func TestLoginUnlocksTheDataDisk(t *testing.T) {
	device := &lockableTiiny{state: "locked", unlockAs: "now", afterKey: []string{"unlocking", "unlocked"}}
	bridge := newLockedBridge(t, device, Config{})
	code, raw, reply := postLogin(t, bridge, "right")
	if code != http.StatusOK || reply["authenticated"] != true || reply["data_state"] != "unlocked" {
		t.Fatalf("login = %d %s, want an unlocked disk", code, raw)
	}
	if device.unlocks != 1 {
		t.Fatalf("unlock requests = %d, want 1", device.unlocks)
	}
	if device.connected["auth_key"] != "fresh-key" || device.connected["device_id"] != "TNY-TEST" {
		t.Fatalf("connect was asked without the sign-in key, so it always said not_auth: %v", device.connected)
	}
}

func TestLoginSaysThatTheDiskStaysLocked(t *testing.T) {
	device := &lockableTiiny{state: "locked"}
	code, raw, reply := postLogin(t, newLockedBridge(t, device, Config{}), "right")
	if code != http.StatusOK || reply["authenticated"] != true || reply["data_state"] != "locked" {
		t.Fatalf("login = %d %s, want authenticated with a locked disk", code, raw)
	}
	if message, _ := reply["message"].(string); !strings.Contains(message, "locked") {
		t.Fatalf("the reply does not explain the lock: %s", raw)
	}
}

func TestLoginReplyHoldsNoDeviceKey(t *testing.T) {
	device := &lockableTiiny{state: "unlocked"}
	_, raw, _ := postLogin(t, newLockedBridge(t, device, Config{}), "right")
	for _, secret := range []string{"fresh-key", "signed-proof"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the login reply shows the device credential %q: %s", secret, raw)
		}
	}
}

func TestLoginOnAnUnlockedOrOlderDeviceSendsNoUnlock(t *testing.T) {
	for name, device := range map[string]*lockableTiiny{
		"unlocked":       {state: "unlocked"},
		"older firmware": {state: "", noState: true},
	} {
		t.Run(name, func(t *testing.T) {
			code, raw, reply := postLogin(t, newLockedBridge(t, device, Config{}), "right")
			if code != http.StatusOK || reply["authenticated"] != true || device.unlocks != 0 {
				t.Fatalf("login = %d %s, unlock requests = %d", code, raw, device.unlocks)
			}
		})
	}
}

// A reply with HTTP 200 can still refuse the sign-in.
func TestLoginRefusedInsideA200ReplyIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "not_activate", "error_code": 88801})
	}))
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://"), TiinyAPIKey: "old-key"})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/login", strings.NewReader(`{"password":"right","persist":true}`)))
	assertOpenAIErrorReply(t, rec, http.StatusForbidden, "tiiny_login_refused")
}

func dataComponent(t *testing.T, bridge *Bridge) componentHealth {
	t.Helper()
	bridge.healthRegistry.RunOnce(context.Background())
	for _, component := range bridge.componentHealthSnapshot() {
		if component.Name == "tiiny_data" {
			return component
		}
	}
	t.Fatal("no tiiny_data component")
	return componentHealth{}
}

// After a power loss the disk is closed again. The bridge opens it with the key
// it kept, and signs in again when that key is no longer valid.
func TestHealthCheckUnlocksTheDiskAfterARestart(t *testing.T) {
	cases := []struct {
		name, savedKey string
		logins         int
	}{{"kept key", "kept-key", 0}, {"expired key", "expired-key", 1}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := &lockableTiiny{state: "locked", validKey: "kept-key", afterKey: []string{"unlocked"}}
			bridge := newLockedBridge(t, device, Config{TiinyAPIKey: tc.savedKey, TiinyPassword: "right"})
			if got := dataComponent(t, bridge); !got.Healthy || device.state != "unlocked" {
				t.Fatalf("component = %+v, disk = %s", got, device.state)
			}
			if device.logins != tc.logins {
				t.Fatalf("sign-ins = %d, want %d", device.logins, tc.logins)
			}
		})
	}
}

func TestADiskThatStaysLockedIsReportedAndNotRetriedForever(t *testing.T) {
	device := &lockableTiiny{state: "locked", validKey: "kept-key"}
	bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "kept-key", PinnedModel: "owner/model"})
	var got componentHealth
	for i := 0; i < 6; i++ {
		got = dataComponent(t, bridge)
	}
	if got.Healthy || !strings.Contains(got.Detail, "locked") {
		t.Fatalf("component = %+v, want an unhealthy, locked disk", got)
	}
	if device.unlocks > componentRepairLimit {
		t.Fatalf("unlock requests = %d in an hour, want at most %d", device.unlocks, componentRepairLimit)
	}
	bridge.checkAndPinModel(context.Background())
	if _, stats := pinState(bridge); !strings.Contains(stats.LastError, "locked") {
		t.Fatalf("the pinned model status hides the cause: %q", stats.LastError)
	}

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"owner/model","messages":[{"role":"user","content":"hi"}]}`)))
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "tiiny_data_locked")
}

// "Check connection" on the page posts an empty body.
func TestConnectUsesTheKeyOfTheBridge(t *testing.T) {
	device := &lockableTiiny{state: "unlocked", validKey: "kept-key"}
	bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "kept-key"})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/connect", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("connect = %d %s, want the state of the signed-in bridge", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/connect", strings.NewReader(`{"auth_key":"own-key"}`)))
	if device.connected["auth_key"] != "own-key" {
		t.Fatalf("a caller's own key was replaced: %v", device.connected)
	}
}

// Every chat route names the cause, also once the circuit breaker is open.
func TestChatRoutesNameTheLockedDisk(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/anthropic/v1/messages"} {
		t.Run("hf.co model on "+path, func(t *testing.T) {
			bridge := newLockedBridge(t, &lockableTiiny{state: "locked"}, Config{ResponsesMode: "translate"})
			if _, err := bridge.readDataState(context.Background()); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, path, strings.NewReader(`{"model":"hf.co/a/b","max_tokens":5,"input":"hi","messages":[{"role":"user","content":"hi"}]}`)))
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "data disk is locked") {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
		})
	}
	const chat = `{"model":"owner/model","max_tokens":5,"input":"hi","messages":[{"role":"user","content":"hi"}]}`
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/anthropic/v1/messages"} {
		t.Run(path, func(t *testing.T) {
			device := &lockableTiiny{state: "locked", validKey: "kept-key"}
			bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "kept-key", ResponsesMode: "translate"})
			dataComponent(t, bridge)
			for i := 1; i <= 7; i++ {
				rec := httptest.NewRecorder()
				bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, path, strings.NewReader(chat)))
				if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "data disk is locked") {
					t.Fatalf("request %d: %d %s", i, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

func TestTelegramLoginSaysThatTheDiskStaysLocked(t *testing.T) {
	bridge := newLockedBridge(t, &lockableTiiny{state: "locked"}, Config{TGToken: "telegram-token", TGAllowedUsers: "7"})
	capture := &telegramCapture{}
	useTelegramClient(t, capture.client())
	sendTelegramText(bridge, capture, 7, 7, "/login right")
	if sent := capture.all(); !strings.Contains(sent, "stays locked") {
		t.Fatalf("the bot answered %s", sent)
	}
}

func TestWebUILoginShowsALockedDisk(t *testing.T) {
	login := webuiFunction(t, servedWebUI(t), "loginTiiny")
	for _, want := range []string{"reportPanel('authOut', res)", "data_state === 'locked'", "webui.status.data_locked"} {
		if !strings.Contains(login, want) {
			t.Errorf("loginTiiny lacks %q: %s", want, login)
		}
	}
}

// The unlock reply alone does not decide: it may hold the state from before, or
// none at all. A real device answered ok and stayed locked.
func TestUnlockReplyIsCheckedAgainstTheDisk(t *testing.T) {
	cases := []struct {
		name, reply string
		after       []string
		want        string
	}{
		{"old state in the reply, opens later", "locked", []string{"unlocking", "unlocked"}, "unlocked"},
		{"no state in the reply, opens", "", []string{"unlocked"}, "unlocked"},
		{"no state in the reply, stays locked", "", nil, "locked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := &lockableTiiny{state: "locked", unlockAs: tc.reply, afterKey: tc.after}
			_, raw, reply := postLogin(t, newLockedBridge(t, device, Config{}), "right")
			if reply["data_state"] != tc.want {
				t.Fatalf("login says %v, want %s: %s", reply["data_state"], tc.want, raw)
			}
		})
	}
}

// Too many wrong sign-ins could lock the owner out of the disk, and nobody
// watches the automatic ones.
func TestARefusedSavedPasswordIsNotSentAgain(t *testing.T) {
	device := &lockableTiiny{state: "locked", validKey: "someone-elses-key"}
	bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "expired-key", TiinyPassword: "old-password"})
	now := time.Now()
	previous := healthClock
	healthClock = func() time.Time { return now }
	t.Cleanup(func() { healthClock = previous })
	var last componentHealth
	for hour := 0; hour < 24; hour++ {
		now = now.Add(time.Hour)
		bridge.authRefreshMu.Lock()
		bridge.lastAuthRefresh = time.Time{}
		bridge.authRefreshMu.Unlock()
		last = dataComponent(t, bridge)
	}
	if device.logins != 1 {
		t.Fatalf("the refused password was sent %d times in a day, want once", device.logins)
	}
	if !strings.Contains(last.LastResult, "refused the saved password") {
		t.Fatalf("the check does not say why: %+v", last)
	}
	// A typing mistake of the owner does not start the old password again.
	for _, typo := range []string{"typo-1", "typo-2"} {
		if code, raw, _ := postLogin(t, bridge, typo); code != http.StatusForbidden {
			t.Fatalf("login with a typing mistake = %d %s", code, raw)
		}
		now = now.Add(time.Hour)
		bridge.authRefreshMu.Lock()
		bridge.lastAuthRefresh = time.Time{}
		bridge.authRefreshMu.Unlock()
		dataComponent(t, bridge)
	}
	if want := []string{"old-password", "typo-1", "typo-2"}; !equalStrings(device.passwords, want) {
		t.Fatalf("passwords sent = %v, want %v", device.passwords, want)
	}
	// The owner signs in with the right one: automatic sign-ins work again.
	if code, raw, _ := postLogin(t, bridge, "right"); code != http.StatusOK || bridge.savedPasswordWasRefused() != true {
		t.Fatalf("login without remember = %d %s; the old saved password must stay refused", code, raw)
	}
}

func TestRememberedLoginIsUsedAfterTheNextPowerLoss(t *testing.T) {
	for _, started := range []string{"", "old-password"} {
		t.Run("started with "+started, func(t *testing.T) {
			device := &lockableTiiny{state: "unlocked"}
			bridge := newLockedBridge(t, device, Config{TiinyPassword: started})
			previousSecrets := secretsEnvPath
			secretsEnvPath = filepath.Join(t.TempDir(), "secrets.env")
			t.Cleanup(func() { secretsEnvPath = previousSecrets })
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/login", strings.NewReader(`{"password":"right","persist":true}`)))
			if !strings.Contains(rec.Body.String(), `"persisted":true`) {
				t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
			}
			device.set(func() {
				device.state, device.validKey, device.afterKey = "locked", "new-boot-key", []string{"unlocked"}
			})
			dataComponent(t, bridge)
			if device.state != "unlocked" || device.passwords[len(device.passwords)-1] != "right" {
				t.Fatalf("disk = %s, passwords sent = %v", device.state, device.passwords)
			}
		})
	}
}

// A 401 must not start a sign-in outside the repair, and a repair must use the
// new key in the same round.
func TestAnExpiredKeyAnsweredWith401IsRepairedInOneRound(t *testing.T) {
	device := &lockableTiiny{state: "locked", validKey: "kept-key", refuse401: true, afterKey: []string{"unlocked"}}
	bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "expired-key", TiinyPassword: "right"})
	if got := dataComponent(t, bridge); !got.Healthy || device.logins != 1 || device.unlocks != 2 {
		t.Fatalf("component = %+v, sign-ins = %d, unlock requests = %d", got, device.logins, device.unlocks)
	}
}

// An outage is not a recovery, spends no repair and is not blamed on the disk.
func TestAnOutageKeepsTheVerdictOfALockedDisk(t *testing.T) {
	device := &lockableTiiny{state: "locked", validKey: "kept-key"}
	bridge := newLockedBridge(t, device, Config{TiinyAPIKey: "kept-key"})
	dataComponent(t, bridge)
	spent := device.unlocks
	device.set(func() { device.stateDown = true })
	for i := 0; i < 5; i++ {
		if got := dataComponent(t, bridge); got.Healthy || !strings.Contains(got.Detail, "does not answer") {
			t.Fatalf("component during the outage = %+v", got)
		}
	}
	if device.unlocks != spent {
		t.Fatalf("%d repairs were spent on a device that does not answer", device.unlocks-spent)
	}
	bridge.healthRegistry.mu.Lock()
	open := bridge.healthRegistry.states["tiiny_data"].incidentOpen
	bridge.healthRegistry.mu.Unlock()
	if !open {
		t.Fatal("the outage closed the incident of the locked disk")
	}
	if detail := bridge.closedDiskDetail(http.StatusBadGateway); detail != "" {
		t.Fatalf("a request during the outage is told %q", detail)
	}
}

func TestADeviceErrorKeepsItsStatusAndReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"status": "error", "error_code": 190010, "message": "too many attempts, wait 60 s"})
	}))
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://")})
	if code, raw, _ := postLogin(t, bridge, "right"); code != http.StatusTooManyRequests || !strings.Contains(raw, "wait 60 s") {
		t.Fatalf("login = %d %s, want the device's own 429", code, raw)
	}
}

func TestTelegramLoginRefusalShowsNoDeviceReply(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "not_activate", "error_code": 88801, "attestation": "signed-proof"})
	}))
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://"), TGToken: "telegram-token", TGAllowedUsers: "7"})
	capture := &telegramCapture{}
	useTelegramClient(t, capture.client())
	sendTelegramText(bridge, capture, 7, 7, "/login right")
	if sent := capture.all(); strings.Contains(sent, "signed-proof") || !strings.Contains(sent, "refused the sign-in") {
		t.Fatalf("the bot answered %s", sent)
	}
}

func TestConnectShowsOnlyKnownFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","data_state":"unlocked","auth_key":"top-key","sessions":[{"auth_key":"list-key"}],"user_info":{"user_name":"owner","session_proof":"hidden-proof"}}`))
	}))
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://"), TiinyAPIKey: "kept-key"})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/manage/auth/connect", strings.NewReader(`{}`)))
	for _, secret := range []string{"top-key", "list-key", "hidden-proof"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("connect shows %q: %s", secret, rec.Body.String())
		}
	}
	if !strings.Contains(rec.Body.String(), `"user_name":"owner"`) {
		t.Errorf("connect lacks the account: %s", rec.Body.String())
	}
}

func TestOtherModelRoutesNameTheClosedDisk(t *testing.T) {
	for state, want := range map[string]string{"locked": "data disk is locked", "unlocking": "unlocking its data disk"} {
		t.Run(state, func(t *testing.T) {
			bridge := newLockedBridge(t, &lockableTiiny{state: state}, Config{TGModel: "", TGToken: "telegram-token", TGAllowedUsers: "7"})
			if _, err := bridge.readDataState(context.Background()); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"m","query":"q","documents":["a"]}`)))
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), want) {
				t.Errorf("rerank = %d %s", rec.Code, rec.Body.String())
			}
			if text := bridge.tgChat(context.Background(), "hi"); !strings.Contains(text, "is locked") {
				t.Errorf("Telegram chat = %s", text)
			}
		})
	}
}

func TestMCPToolsNameTheClosedDisk(t *testing.T) {
	bridge := newLockedBridge(t, &lockableTiiny{state: "locked"}, Config{})
	if _, err := bridge.readDataState(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string]map[string]any{
		"tiiny_chat":           {"prompt": "hi", "model": "owner/model"},
		"tiiny_npu_status":     {},
		"tiiny_webapp_control": {"action": "list"},
	} {
		result := bridge.executeMCPTool(context.Background(), name, args)
		text := result["content"].([]map[string]any)[0]["text"].(string)
		if result["isError"] != true || !strings.Contains(text, "data disk is locked") {
			t.Errorf("%s = %v", name, result)
		}
	}
}

// Refusals come in other forms than 403 as well.
func TestOtherRefusalsAlsoStopAutomaticSignIns(t *testing.T) {
	for name, reply := range map[string]struct {
		status int
		body   string
	}{
		"200 with a refusal": {http.StatusOK, `{"status":"password_wrong","error_code":190003}`},
		"too many attempts":  {http.StatusTooManyRequests, `{"error":"slow_down"}`},
	} {
		t.Run(name, func(t *testing.T) {
			logins := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				logins++
				w.WriteHeader(reply.status)
				_, _ = w.Write([]byte(reply.body))
			}))
			t.Cleanup(server.Close)
			bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://"), TiinyPassword: "saved"})
			for i := 0; i < 5; i++ {
				bridge.lastAuthRefresh = time.Time{}
				_, _ = bridge.refreshTiinyAuth(context.Background(), "")
			}
			if logins != 1 {
				t.Fatalf("the device was asked %d times, want once", logins)
			}
		})
	}
}

func TestADiskThatHangsWhileUnlockingBecomesAnIncident(t *testing.T) {
	bridge := newLockedBridge(t, &lockableTiiny{state: "unlocking"}, Config{TiinyAPIKey: "kept-key"})
	now := time.Now()
	previous := healthClock
	healthClock = func() time.Time { return now }
	t.Cleanup(func() { healthClock = previous })
	incident := func() bool {
		healthy, _, err := bridge.probeDataDisk(context.Background())
		return !healthy && err == nil
	}
	if incident() {
		t.Fatal("a disk that has just started unlocking counts as a fault")
	}
	now = now.Add(dataUnlockingMax + time.Second)
	if !incident() {
		t.Fatal("a disk that never finishes unlocking is not reported")
	}
}
