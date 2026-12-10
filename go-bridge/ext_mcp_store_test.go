package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useExtMCPStateDir gives the test its own private state directory.
func useExtMCPStateDir(t *testing.T) string {
	t.Helper()
	previous := bridgePrivateStateDir
	bridgePrivateStateDir = filepath.Join(t.TempDir(), "state")
	t.Cleanup(func() { bridgePrivateStateDir = previous })
	return bridgePrivateStateDir
}

const extTestSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func extTestEntry(name string) extServerEntry {
	return extServerEntry{Name: name, URL: "http://192.168.1.50:9895/mcp", Network: "lan", Enabled: true, TimeoutSec: 30}
}

func TestExtMCPValidateServerNamesAndFields(t *testing.T) {
	pins := func(n int) []extPinInput {
		out := make([]extPinInput, n)
		for i := range out {
			out[i] = extPinInput{Name: "tool" + strings.Repeat("x", i), SHA256: extTestSHA}
		}
		return out
	}
	cases := []struct {
		name   string
		mutate func(*extServerEntry)
		ok     bool
	}{
		{"valid", func(*extServerEntry) {}, true},
		{"twelve chars", func(e *extServerEntry) { e.Name = "abcdefghijkl" }, true},
		{"thirteen chars", func(e *extServerEntry) { e.Name = "abcdefghijklm" }, false},
		{"upper case", func(e *extServerEntry) { e.Name = "Srv" }, false},
		{"leading digit", func(e *extServerEntry) { e.Name = "1srv" }, false},
		{"underscore", func(e *extServerEntry) { e.Name = "my_srv" }, false},
		{"empty", func(e *extServerEntry) { e.Name = "" }, false},
		{"timeout low", func(e *extServerEntry) { e.TimeoutSec = 4 }, false},
		{"timeout high", func(e *extServerEntry) { e.TimeoutSec = 241 }, false},
		{"timeout edges", func(e *extServerEntry) { e.TimeoutSec = 240 }, true},
		{"sixteen pins", func(e *extServerEntry) { e.Pins = pins(16) }, true},
		{"seventeen pins", func(e *extServerEntry) { e.Pins = pins(17) }, false},
		{"pin name space", func(e *extServerEntry) { e.Pins = []extPinInput{{Name: "a b", SHA256: extTestSHA}} }, false},
		{"pin name long", func(e *extServerEntry) { e.Pins = []extPinInput{{Name: strings.Repeat("a", 41), SHA256: extTestSHA}} }, false},
		{"pin name dash", func(e *extServerEntry) { e.Pins = []extPinInput{{Name: "go-test_1", SHA256: extTestSHA}} }, true},
		{"pin sha upper", func(e *extServerEntry) { e.Pins = []extPinInput{{Name: "a", SHA256: strings.ToUpper(extTestSHA)}} }, false},
		{"pin sha short", func(e *extServerEntry) { e.Pins = []extPinInput{{Name: "a", SHA256: extTestSHA[:63]}} }, false},
		{"pin twice", func(e *extServerEntry) {
			e.Pins = []extPinInput{{Name: "a", SHA256: extTestSHA}, {Name: "a", SHA256: extTestSHA}}
		}, false},
		{"bad url", func(e *extServerEntry) { e.URL = "http://127.0.0.1:9895/mcp" }, false},
	}
	for _, tc := range cases {
		entry := extTestEntry("srv")
		tc.mutate(&entry)
		if err := validateExtServer(&entry, extMCPLAN, ""); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		} else if err != nil && !errors.Is(err, errExtMCPInvalid) {
			t.Errorf("%s: err = %v, want errExtMCPInvalid", tc.name, err)
		}
	}
}

func TestExtMCPStoreCaps(t *testing.T) {
	useExtMCPStateDir(t)
	store := newExtStore()
	for i := 0; i < maxExtServers; i++ {
		if err := store.put(extTestEntry("srv" + string(rune('a'+i)))); err != nil {
			t.Fatalf("server %d: %v", i, err)
		}
	}
	if err := store.put(extTestEntry("srvz")); !errors.Is(err, errExtMCPInvalid) {
		t.Fatalf("ninth server: err = %v, want errExtMCPInvalid", err)
	}
	if err := store.put(extTestEntry("srva")); err != nil {
		t.Fatalf("replacing an existing server at the cap: %v", err)
	}

	big := extTestEntry("big")
	big.URL = "http://192.168.1.50:9895/" + strings.Repeat("p", maxExtEntryBytes)
	if err := newExtStore().put(big); !errors.Is(err, errAutomationStateTooLarge) {
		t.Fatalf("oversized entry: err = %v, want errAutomationStateTooLarge", err)
	}

	file := newExtStore()
	var err error
	for i := 0; i < maxExtServers && err == nil; i++ {
		entry := extTestEntry("f" + string(rune('a'+i)))
		entry.URL = "http://192.168.1.50:9895/" + strings.Repeat("p", 3000)
		err = file.put(entry)
	}
	if !errors.Is(err, errAutomationStateTooLarge) {
		t.Fatalf("file over 16 KiB: err = %v, want errAutomationStateTooLarge", err)
	}
}

func TestExtMCPStoreRoundTripAndModes(t *testing.T) {
	dir := useExtMCPStateDir(t)
	store := newExtStore()
	entry := extTestEntry("pc")
	entry.Pins = []extPinInput{{Name: "cmd_go_test", SHA256: extTestSHA, NoApproval: true}}
	if err := store.put(entry); err != nil {
		t.Fatal(err)
	}
	token := "test-ext-token"
	if changed, err := store.setToken("pc", &token); err != nil || !changed {
		t.Fatalf("setToken: changed=%v err=%v", changed, err)
	}
	if changed, err := store.setToken("pc", &token); err != nil || changed {
		t.Fatalf("same token again: changed=%v err=%v, want no write", changed, err)
	}
	for _, name := range []string{extMCPStateFile, extMCPTokensFile} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v, want 0600", name, info.Mode().Perm())
		}
	}
	raw, _ := os.ReadFile(filepath.Join(dir, extMCPStateFile))
	if strings.Contains(string(raw), token) {
		t.Fatal("the registry file holds the token")
	}

	loaded := loadExtStore("")
	got, ok := loaded.get("pc")
	if !ok || got.URL != entry.URL || len(got.Pins) != 1 || !got.Pins[0].NoApproval {
		t.Fatalf("loaded = %+v ok=%v", got, ok)
	}
	if loaded.token("pc") != token {
		t.Fatal("token not restored")
	}
	empty := ""
	if changed, err := loaded.setToken("pc", &empty); err != nil || !changed {
		t.Fatalf("clear token: changed=%v err=%v", changed, err)
	}
	if loadExtStore("").token("pc") != "" {
		t.Fatal("cleared token came back")
	}
}

func TestExtMCPStoreRefusesBadTokensWithoutEchoingThem(t *testing.T) {
	useExtMCPStateDir(t)
	store := newExtStore()
	if err := store.put(extTestEntry("pc")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"bad-token\nInjected: 1", "bad token", strings.Repeat("k", maxExtTokenBytes+1)} {
		_, err := store.setToken("pc", &bad)
		if !errors.Is(err, errExtMCPInvalid) {
			t.Fatalf("token %q: err = %v", bad[:8], err)
		}
		if strings.Contains(err.Error(), "bad") || strings.Contains(err.Error(), "kkkk") {
			t.Fatalf("error echoes the token: %v", err)
		}
	}
}

func TestExtMCPStoreRemoveDropsTheToken(t *testing.T) {
	useExtMCPStateDir(t)
	store := newExtStore()
	token := "test-ext-token"
	if err := store.put(extTestEntry("pc")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.setToken("pc", &token); err != nil {
		t.Fatal(err)
	}
	if err := store.remove("pc"); err != nil {
		t.Fatal(err)
	}
	if err := store.remove("pc"); !errors.Is(err, errExtMCPNotFound) {
		t.Fatalf("second remove: %v", err)
	}
	loaded := loadExtStore("")
	if _, ok := loaded.get("pc"); ok || loaded.token("pc") != "" {
		t.Fatal("removed server or its token came back")
	}
}

// A hand-edited registry loses only its bad entries, which are logged by
// index without their content.
func TestExtMCPStoreLoadDropsBadEntriesByIndex(t *testing.T) {
	dir := useExtMCPStateDir(t)
	good := extTestEntry("good")
	goodRaw, _ := json.Marshal(good)
	loopback := extTestEntry("loop")
	loopback.URL = "http://127.0.0.1:9895/secretpath"
	loopRaw, _ := json.Marshal(loopback)
	doc := `{"version":1,"entries":[` + string(goodRaw) + `,{"name":"BAD","url":"secretpath"},"garbage",` +
		string(loopRaw) + `,` + string(goodRaw) + `]}`
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, extMCPStateFile), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	tokens := `{"good":"test-ext-token","ghost":"test-ghost-token"}`
	if err := os.WriteFile(filepath.Join(dir, extMCPTokensFile), []byte(tokens), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	loaded := loadExtStore("")
	if got := len(loaded.entries()); got != 1 {
		t.Fatalf("kept %d entries, want 1", got)
	}
	if loaded.token("ghost") != "" || loaded.token("good") == "" {
		t.Fatal("tokens not matched to the kept servers")
	}
	text := strings.Join(logs.lines(""), "\n")
	for _, index := range []string{"entry 1", "entry 2", "entry 3", "entry 4"} {
		if !strings.Contains(text, index) {
			t.Errorf("log does not name dropped %s: %s", index, text)
		}
	}
	if strings.Contains(text, "secretpath") || strings.Contains(text, "test-ext-token") {
		t.Fatalf("log leaks entry content: %s", text)
	}
}
