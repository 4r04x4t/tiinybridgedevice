package main

import (
	"regexp"
	"strings"
	"testing"
)

// The bridge gives a new WireGuard peer the next free address when
// allowed_ip is empty. The WebUI must not send a fixed default address,
// or every device after the first gets 409 wireguard_address_in_use.
func TestWebUIAddPeerLeavesTheAddressToTheBridge(t *testing.T) {
	page := string(webUIHTML)
	tag := regexp.MustCompile(`<input id="wgAllowedIP"[^>]*>`).FindString(page)
	if tag == "" {
		t.Fatal("the WebUI has no wgAllowedIP input")
	}
	if m := regexp.MustCompile(`\svalue="([^"]*)"`).FindStringSubmatch(tag); m != nil && m[1] != "" {
		t.Errorf("wgAllowedIP is filled with %q; leave it empty so the bridge picks the next free address", m[1])
	}
	// The help sits in persistent hint text linked to the field, not only in a placeholder.
	if !strings.Contains(tag, `aria-describedby="wgPeerHint"`) {
		t.Errorf("wgAllowedIP is not linked to the hint that explains an empty value: %s", tag)
	}
	hint := regexp.MustCompile(`<p class="hint" id="wgPeerHint"[^>]*>([^<]*)</p>`).FindStringSubmatch(page)
	if hint == nil || !strings.Contains(hint[1], "Allowed IP empty to get the next free address") {
		t.Errorf("the WireGuard hint does not say that an empty Allowed IP gets the next free address: %v", hint)
	}
}
