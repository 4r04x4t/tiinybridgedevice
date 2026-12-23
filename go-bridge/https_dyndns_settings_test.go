package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// setDynDNSSettings sets the provider and the domain, and the token if given.
func (b *Bridge) setDynDNSSettings(provider, domain, token string) {
	b.changeDynDNSSettings(&provider, &domain, token)
}

// newDynDNSSettingsBridge has DuckDNS set up in the running bridge and in the
// init script. The last recorded update is the given one; offline, or until
// the clock is set, no newer one follows.
func newDynDNSSettingsBridge(t *testing.T, last DynDNSStatus) *Bridge {
	t.Helper()
	bridge := newTelegramSettingsBridge(t)
	bridge.cfg.OfflineMode = true
	bridge.setDynDNSSettings("duckdns", "home.duckdns.org", "placeholder-token")
	if ok, err := persistInitEnvVars(map[string]string{"DYNDNS_PROVIDER": "duckdns", "DYNDNS_DOMAIN": "home.duckdns.org"}); !ok || err != nil {
		t.Fatalf("persist = %v, %v", ok, err)
	}
	setStatus := func(status DynDNSStatus) {
		dynDNSState.mu.Lock()
		defer dynDNSState.mu.Unlock()
		dynDNSState.status = status
	}
	previous := getDynDNSStatus()
	t.Cleanup(func() { setStatus(previous) })
	setStatus(last)
	return bridge
}

func dynDNSForm(t *testing.T, bridge *Bridge) DynDNSStatus {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodGet, "/router/dyndns", "", "admin-token", lanTestRemoteAddr)
	var reply struct {
		DynDNS DynDNSStatus `json:"dyndns"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	return reply.DynDNS
}

func postDynDNS(t *testing.T, bridge *Bridge, body map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := authTestRequest(bridge, http.MethodPost, "/router/dyndns", string(raw), "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("POST %s = %d %s", raw, rec.Code, rec.Body.String())
	}
}

func assertDynDNSSettings(t *testing.T, bridge *Bridge, provider, domain string) {
	t.Helper()
	if line := savedInitLine(t, "DYNDNS_PROVIDER"); line != `DYNDNS_PROVIDER="`+provider+`"` {
		t.Errorf("saved provider line = %q, want %q", line, provider)
	}
	if line := savedInitLine(t, "DYNDNS_DOMAIN"); line != `DYNDNS_DOMAIN="`+domain+`"` {
		t.Errorf("saved domain line = %q, want %q", line, domain)
	}
	if live := bridge.dynDNSSettings(); live.provider != provider || live.domain != domain {
		t.Errorf("live settings = %q %q, want %q %q", live.provider, live.domain, provider, domain)
	}
}

// The WebUI fills its form from GET and posts every field back, so GET has to
// show the settings and not what the last update recorded: ticking only
// "HTTPS" would else delete or revert them.
func TestDynDNSFormShowsTheSettings(t *testing.T) {
	for name, last := range map[string]DynDNSStatus{
		"no update yet":              {},
		"last update of another one": {Provider: "dynv6", Domain: "old.dynv6.net", LastResult: "OK"},
	} {
		t.Run(name, func(t *testing.T) {
			bridge := newDynDNSSettingsBridge(t, last)
			form := dynDNSForm(t, bridge)
			if !form.TokenSet || form.LastResult != "" {
				t.Errorf("form = %+v, want the token as set and no result of other settings", form)
			}
			postDynDNS(t, bridge, map[string]any{"provider": form.Provider, "domain": form.Domain, "token": "", "tls_auto": true, "restart": false})
			assertDynDNSSettings(t, bridge, "duckdns", "home.duckdns.org")
		})
	}
	t.Run("last update of these settings", func(t *testing.T) {
		last := DynDNSStatus{Provider: "duckdns", Domain: "home.duckdns.org", TokenSet: true, LastResult: "OK"}
		if form := dynDNSForm(t, newDynDNSSettingsBridge(t, last)); form != last {
			t.Errorf("form = %+v, want %+v", form, last)
		}
	})
}

// A field that is not sent stays as it is, an empty one is cleared.
func TestDynDNSPostChangesOnlyTheFieldsItNames(t *testing.T) {
	bridge := newDynDNSSettingsBridge(t, DynDNSStatus{})
	postDynDNS(t, bridge, map[string]any{"tls_auto": true})
	assertDynDNSSettings(t, bridge, "duckdns", "home.duckdns.org")
	if line := savedInitLine(t, "BRIDGE_TLS_AUTO"); line != `BRIDGE_TLS_AUTO="true"` {
		t.Errorf("saved HTTPS line = %q", line)
	}
	postDynDNS(t, bridge, map[string]any{"domain": "new.duckdns.org"})
	assertDynDNSSettings(t, bridge, "duckdns", "new.duckdns.org")
	postDynDNS(t, bridge, map[string]any{"provider": "", "domain": ""})
	assertDynDNSSettings(t, bridge, "", "")
	if form := dynDNSForm(t, bridge); form.Provider != "" || form.Domain != "" {
		t.Errorf("switched off, but the form shows %+v", form)
	}
}

// A domain stored before host names were checked must not block a save that
// does not touch it.
func TestDynDNSPostChecksOnlyTheDomainItNames(t *testing.T) {
	bridge := newDynDNSSettingsBridge(t, DynDNSStatus{})
	bridge.setDynDNSSettings("dynv6", "home_1.dynv6.net", "")
	postDynDNS(t, bridge, map[string]any{"tls_auto": true})
}
