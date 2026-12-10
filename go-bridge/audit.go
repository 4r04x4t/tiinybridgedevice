package main

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

// The audit trail keeps two bounded rings in RAM. Admin records (changes made
// with admin rights, credential rotation, repairs, config import) and denials
// (refused requests) are kept apart, so a flood of denials, which any client
// outside the LAN can cause, never pushes an admin record out. A run of
// identical denials is kept as one record with a count. No record ever holds a
// request body, a query string or command arguments: those can carry secrets.
const (
	maxAuditDenials    = 64
	maxAuditFieldBytes = 160
	auditClassAdmin    = "admin"
	auditClassDenial   = "denial"
)

var (
	auditMu       sync.Mutex
	auditRecords  []AuditRecord // admin ring
	auditDenials  []AuditRecord // denial ring
	maxAuditItems = 100
	auditSeq      uint64 // orders records across both rings; guarded by auditMu
)

type AuditRecord struct {
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Label  string `json:"label,omitempty"`
	IP     string `json:"ip"`
	Action string `json:"action"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	Count  int64  `json:"count,omitempty"`
	Class  string `json:"class"`
	seq    uint64
}

// recordAudit adds a record about request r (nil for an action the bridge
// takes on its own, actor "system"). A result of "denied" makes it a denial.
// Inside a state-changing admin request the record becomes the detail of
// that request's one record (see beginAdminAudit). Outside one, the
// credential was not resolved, so the actor is "unverified" and the
// self-declared client name is only the label.
func recordAudit(r *http.Request, action, result, reason string) {
	rec := AuditRecord{Actor: "system", Action: action, Result: result, Reason: reason}
	if r != nil {
		if result != "denied" && auditRequestDetail(r, action, result, reason) {
			return
		}
		rec.Actor = "unverified"
		rec.Label = detectClientName(r)
		rec.IP = requestRemoteIP(r.RemoteAddr)
	}
	addAuditRecord(rec)
}

// recordAuditAs adds a record for an actor the caller already knows (a
// Telegram user, an MCP caller, an address that got locked out).
func recordAuditAs(actor, ip, action, result, reason string) {
	addAuditRecord(AuditRecord{Actor: actor, IP: ip, Action: action, Result: result, Reason: reason})
}

func addAuditRecord(rec AuditRecord) {
	rec = sanitizeAuditRecord(rec)
	if rec.TS == "" {
		rec.TS = time.Now().UTC().Format(time.RFC3339)
	}
	rec.Class = auditClassOf(rec)
	auditMu.Lock()
	added := appendAuditLocked(rec)
	auditMu.Unlock()
	if added && rec.Class == auditClassAdmin {
		logAuditRecord(rec)
		if p := auditPersist.Load(); p != nil {
			p.enqueue(rec)
		}
	}
}

func auditClassOf(rec AuditRecord) string {
	if rec.Result == "denied" {
		return auditClassDenial
	}
	return auditClassAdmin
}

// appendAuditLocked adds rec to its ring, or merges it into the newest record
// of that ring. It reports whether a new record was added.
func appendAuditLocked(rec AuditRecord) bool {
	ring, limit := &auditRecords, maxAuditItems
	if rec.Class == auditClassDenial {
		ring, limit = &auditDenials, maxAuditDenials
	}
	auditSeq++
	if n := len(*ring); n > 0 && auditMergeable((*ring)[n-1], rec) {
		last := &(*ring)[n-1]
		if last.Count == 0 {
			last.Count = 1
		}
		last.Count++
		last.TS, last.IP, last.seq = rec.TS, rec.IP, auditSeq
		return false
	}
	rec.seq = auditSeq
	if len(*ring) >= limit && limit > 0 {
		// Shift in place, so the ring keeps one backing array of the cap.
		copy(*ring, (*ring)[len(*ring)-limit+1:])
		*ring = (*ring)[:limit-1]
	}
	*ring = append(*ring, rec)
	return true
}

// auditMergeAcrossAddresses are admin actions that anyone can cause from
// many addresses (an auth lockout needs only wrong tokens). A run of them is
// one record with a count and the newest address, so they cannot push the
// other admin records out.
var auditMergeAcrossAddresses = map[string]bool{"auth_lockout": true}

// auditMergeable reports whether rec repeats prev: the same refusal of the
// same address, whatever User-Agent it sends, or a run of lockouts.
func auditMergeable(prev, rec AuditRecord) bool {
	if prev.Action != rec.Action || prev.Result != rec.Result || prev.Class != rec.Class {
		return false
	}
	if auditMergeAcrossAddresses[rec.Action] {
		return true
	}
	if rec.Class != auditClassDenial {
		return false
	}
	return prev.Actor == rec.Actor && prev.Reason == rec.Reason && prev.IP == rec.IP &&
		prev.Method == rec.Method && prev.Path == rec.Path
}

func sanitizeAuditRecord(rec AuditRecord) AuditRecord {
	for _, field := range []*string{&rec.Actor, &rec.Label, &rec.IP, &rec.Action, &rec.Result, &rec.Reason, &rec.Method, &rec.Path} {
		*field = auditField(*field)
	}
	return rec
}

// auditField cuts a value to maxAuditFieldBytes and replaces control
// characters, so a crafted path cannot forge a line in the syslog copy.
func auditField(s string) string {
	if len(s) > maxAuditFieldBytes {
		s = s[:maxAuditFieldBytes]
	}
	s = strings.ToValidUTF8(s, "?")
	return strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return '?'
		}
		return c
	}, s)
}

// auditSnapshot returns the records of both rings, oldest first.
func auditSnapshot() []AuditRecord {
	return auditSnapshotClass("")
}

// auditSnapshotClass returns the records of one class ("admin" or "denial"),
// or of both when class is empty, oldest first.
func auditSnapshotClass(class string) []AuditRecord {
	auditMu.Lock()
	defer auditMu.Unlock()
	var admin, denials []AuditRecord
	if class != auditClassDenial {
		admin = auditRecords
	}
	if class != auditClassAdmin {
		denials = auditDenials
	}
	out := make([]AuditRecord, 0, len(admin)+len(denials))
	for len(admin) > 0 || len(denials) > 0 {
		if len(denials) == 0 || (len(admin) > 0 && admin[0].seq < denials[0].seq) {
			out, admin = append(out, admin[0]), admin[1:]
			continue
		}
		out, denials = append(out, denials[0]), denials[1:]
	}
	return out
}

// handleRouterAudit serves GET /router/audit?class=admin|denial|all.
func (b *Bridge) handleRouterAudit(w http.ResponseWriter, r *http.Request) {
	class := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("class")))
	switch class {
	case "", "all":
		class = ""
	case auditClassAdmin, auditClassDenial:
	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_audit_class", "class must be admin, denial or all")
		return
	}
	recs := auditSnapshotClass(class)
	writeJSON(w, http.StatusOK, map[string]any{"count": len(recs), "records": recs})
}
