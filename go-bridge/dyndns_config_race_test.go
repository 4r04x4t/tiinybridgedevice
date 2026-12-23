package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"
)

// POST /router/dyndns changes the DynDNS provider, domain and token at run
// time while the update loop, the WireGuard endpoint and the secret scrubber
// of every Telegram send read them. Under `go test -race` (VERIFY_RACE=1)
// an unguarded write or read fails this test.
func TestDynDNSSettingsChangeWhileTheyAreRead(t *testing.T) {
	bridge := newSettingsBridge(t) // offline: no update request is sent
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			bridge.updateDynDNSOnce(context.Background())
			bridge.scrubOwnSecrets("text")
			bridge.wireGuardEndpoint(routerVPNRequest{})
		}
	}()
	for i := 0; i < 20; i++ {
		body := fmt.Sprintf(`{"provider":"","domain":"home%d.example.invalid","token":"dyndns-placeholder-%d"}`, i, i)
		if rec := serveHandler(bridge.handleRouterDynDNS, http.MethodPost, "/router/dyndns", body); rec.Code != http.StatusOK {
			close(stop)
			readers.Wait()
			t.Fatalf("POST %d: status = %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	close(stop)
	readers.Wait()

	if got := bridge.dynDNSSettings(); got.domain != "home19.example.invalid" || got.token != "dyndns-placeholder-19" {
		t.Fatalf("settings after the last POST = %+v", got)
	}
	if got := bridge.scrubOwnSecrets("token dyndns-placeholder-19"); got != "token [redacted]" {
		t.Fatalf("the new token is not scrubbed: %q", got)
	}
}

// A request that does not name the domain keeps it, also when another one
// changes it at the same moment: the running bridge must not go back to the
// old domain while the saved settings hold the new one.
func TestDynDNSPartialSaveDoesNotUndoAnotherOne(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DynDNSProvider: "duckdns"})
	enabled := true
	stop, wg := make(chan struct{}), sync.WaitGroup{}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					bridge.applyDynDNSSettings(dynDNSSettingsRequest{TLSAuto: &enabled})
				}
			}
		}()
	}
	defer wg.Wait()
	defer close(stop)
	for i := 0; i < 2000; i++ {
		domain := "home" + strconv.Itoa(i) + ".example.invalid"
		bridge.applyDynDNSSettings(dynDNSSettingsRequest{Domain: &domain})
		if got := bridge.dynDNSSettings().domain; got != domain {
			t.Fatalf("domain in force = %q, saved %q", got, domain)
		}
	}
}
