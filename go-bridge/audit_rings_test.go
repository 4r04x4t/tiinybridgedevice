package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// useEmptyAuditTrail empties both audit rings for one test and restores
// them afterwards, so records from other tests do not leak in or out.
func useEmptyAuditTrail(t *testing.T) {
	t.Helper()
	auditMu.Lock()
	oldAdmin, oldDenials := auditRecords, auditDenials
	auditRecords, auditDenials = nil, nil
	auditMu.Unlock()
	t.Cleanup(func() {
		auditMu.Lock()
		auditRecords, auditDenials = oldAdmin, oldDenials
		auditMu.Unlock()
	})
}

type auditListing struct {
	Count   int `json:"count"`
	Records []struct {
		Action string `json:"action"`
		Result string `json:"result"`
		Reason string `json:"reason"`
		IP     string `json:"ip"`
		Class  string `json:"class"`
		Count  int64  `json:"count"`
	} `json:"records"`
}

func fetchAuditListing(t *testing.T, bridge *Bridge, query string) auditListing {
	t.Helper()
	rec := httptest.NewRecorder()
	bridge.handleRouterAudit(rec, lanTestRequest(http.MethodGet, "/router/audit"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /router/audit%s = %d %s", query, rec.Code, rec.Body.String())
	}
	var out auditListing
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode audit listing: %v", err)
	}
	return out
}

// An anonymous client outside the LAN can hit /router/* as often as it
// likes; every hit is an admin_wan_block denial. Those denials must not push
// the admin records out of the trail, and a run of identical denials is one
// record with a count.
func TestAuditWANBlockFloodKeepsAdminRecords(t *testing.T) {
	useEmptyAuditTrail(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	recordAudit(nil, "config_import", "ok", "")

	for i := 0; i < 1000; i++ {
		req := httptest.NewRequest(http.MethodGet, "/router/info", nil)
		req.RemoteAddr = fmt.Sprintf("203.0.113.9:%d", 10000+i)
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("WAN hit %d = %d, want 403", i, rec.Code)
		}
	}

	listing := fetchAuditListing(t, bridge, "")
	admin, blocks := 0, 0
	var blockCount int64
	for _, r := range listing.Records {
		switch r.Action {
		case "config_import":
			admin++
		case "admin_wan_block":
			blocks++
			blockCount = r.Count
			if r.IP != "203.0.113.9" {
				t.Errorf("denial ip = %q, want the address without the port", r.IP)
			}
		}
	}
	if admin != 1 {
		t.Fatalf("admin record lost after a denial flood: %+v", listing.Records)
	}
	if blocks != 1 || blockCount != 1000 {
		t.Fatalf("denials = %d records, count %d; want 1 merged record with count 1000", blocks, blockCount)
	}
}

// Denials that differ (another address each time) still never evict admin
// records: they live in their own bounded ring.
func TestAuditDistinctDenialsStayInTheirOwnRing(t *testing.T) {
	useEmptyAuditTrail(t)
	bridge := newRouteTestBridge(t, Config{})
	for i := 0; i < maxAuditItems; i++ {
		recordAudit(nil, "test_admin", "ok", fmt.Sprint(i))
	}
	for i := 0; i < 5*maxAuditDenials; i++ {
		req := httptest.NewRequest(http.MethodGet, "/router/info", nil)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1234", i%250)
		recordAudit(req, "kiosk_write_block", "denied", fmt.Sprint(i))
	}

	admin := fetchAuditListing(t, bridge, "?class=admin")
	denials := fetchAuditListing(t, bridge, "?class=denial")
	all := fetchAuditListing(t, bridge, "")
	if admin.Count != maxAuditItems {
		t.Fatalf("admin records = %d, want %d", admin.Count, maxAuditItems)
	}
	if denials.Count != maxAuditDenials {
		t.Fatalf("denial records = %d, want the cap %d", denials.Count, maxAuditDenials)
	}
	if all.Count != maxAuditItems+maxAuditDenials {
		t.Fatalf("all records = %d", all.Count)
	}
	for _, r := range admin.Records {
		if r.Class != "admin" {
			t.Fatalf("class=admin listed %+v", r)
		}
	}
	if last := all.Records[len(all.Records)-1]; last.Action != "kiosk_write_block" {
		t.Fatalf("records are not in time order: last = %+v", last)
	}
}

// Fields copied from the request (path, reason) are cut and lose control
// characters, so a crafted path cannot forge lines in the syslog copy.
func TestAuditRecordFieldsAreBoundedAndPrintable(t *testing.T) {
	useEmptyAuditTrail(t)
	long := ""
	for i := 0; i < 50; i++ {
		long += "abcdefghij"
	}
	recordAudit(nil, "kiosk_write_block", "denied", "x\ny\r"+long)
	recs := auditSnapshot()
	if len(recs) != 1 {
		t.Fatalf("records = %d", len(recs))
	}
	got := recs[0].Reason
	if len(got) > maxAuditFieldBytes {
		t.Fatalf("reason has %d bytes, want at most %d", len(got), maxAuditFieldBytes)
	}
	for _, c := range got {
		if c < 0x20 || c == 0x7f {
			t.Fatalf("reason keeps a control character: %q", got)
		}
	}
}
