package main

import (
	"strings"
	"testing"
)

// The page names itself to the bridge on every request, so its agents and
// claude-* models follow the "webui" row of the routing panel instead of
// running as an unnamed caller.
func TestWebUINamesItselfAsAClient(t *testing.T) {
	page := servedWebUI(t)
	hdrs := webuiFunction(t, page, "hdrs")
	if !strings.Contains(hdrs, "'X-Tiiny-Client': 'webui'") {
		t.Errorf("hdrs() does not send X-Tiiny-Client: webui:\n%s", hdrs)
	}
	if strings.Contains(hdrs, ": extra;") {
		t.Error("hdrs() returns the caller's headers unnamed when no token is stored")
	}
	// Every request of the page goes through hdrs(): a bare fetch would be unnamed.
	script := page[strings.Index(page, "const themeSel"):]
	for _, call := range strings.Split(script, "fetch(")[1:] {
		if len(call) > 160 {
			call = call[:160]
		}
		if !strings.Contains(call, "hdrs(") && !strings.HasPrefix(call, "path, opts)") {
			t.Errorf("fetch(%s… does not send the page headers", call)
		}
	}
}

// The routing panel lists every client the bridge returns, also one that is
// still in the default mode, and says which row this page follows.
func TestWebUIRoutingPanelShowsDefaultClients(t *testing.T) {
	page := servedWebUI(t)
	if !strings.Contains(page, `data-i18n="webui.route.webui_hint"`) {
		t.Error("the routing panel has no hint about the webui row")
	}
	row := webuiFunction(t, page, "createRouteRow")
	if !strings.Contains(row, "routeModeOf(route)") {
		t.Errorf("a route without an explicit mode is not shown as local:\n%s", row)
	}
	if !strings.Contains(webuiFunction(t, page, "routeModeOf"), "ROUTE_MODES.includes(route.mode) ? route.mode : 'local'") {
		t.Error("routeModeOf does not fall back to local")
	}
	load := webuiFunction(t, page, "loadRoutes")
	if !strings.Contains(load, "routes.forEach(route => list.appendChild(createRouteRow(route)));") {
		t.Errorf("loadRoutes does not render every returned route:\n%s", load)
	}
}
