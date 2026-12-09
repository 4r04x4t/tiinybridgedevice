package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebUIRoutingPanelAndKioskRoutePolicy(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{KioskToken: "kiosk-token"})

	page := httptest.NewRecorder()
	bridge.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	if page.Code != http.StatusOK {
		t.Fatalf("WebUI status = %d", page.Code)
	}
	for _, marker := range []string{"id=\"routePanel\"", "id=\"routeList\"", "id=\"routeCloudDlg\""} {
		if !strings.Contains(page.Body.String(), marker) {
			t.Fatalf("WebUI missing routing marker %q", marker)
		}
	}

	get := httptest.NewRequest(http.MethodGet, "/router/route", nil)
	get.Header.Set("Authorization", "Bearer kiosk-token")
	getRec := httptest.NewRecorder()
	bridge.ServeHTTP(getRec, get)
	if getRec.Code != http.StatusOK {
		t.Fatalf("kiosk route read = %d: %s", getRec.Code, getRec.Body.String())
	}

	post := httptest.NewRequest(http.MethodPost, "/router/route",
		strings.NewReader(`{"client":"codex","mode":"cloud"}`))
	post.Header.Set("Authorization", "Bearer kiosk-token")
	postRec := httptest.NewRecorder()
	bridge.ServeHTTP(postRec, post)
	if postRec.Code != http.StatusForbidden || !strings.Contains(postRec.Body.String(), "kiosk_read_only") {
		t.Fatalf("kiosk route write = %d: %s", postRec.Code, postRec.Body.String())
	}
}
