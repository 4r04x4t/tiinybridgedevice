package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Optional flash copy of the admin audit records (--audit-persist,
// TIINY_AUDIT_PERSIST=1; off by default). Only admin records are saved, one
// JSON line each, in the private state directory. Records are batched: at
// most one write every auditFlushEvery and never more than
// auditMaxWritesPerHour an hour. The file is rotated at auditMaxFileBytes into
// one older file, so the trail takes at most 32 KiB of flash. Denials stay in
// RAM. When the state directory cannot be used, the trail stays RAM-only.
const (
	auditFileName         = "audit.jsonl"
	auditRotatedFileName  = "audit.jsonl.1"
	auditMaxFileBytes     = 16 << 10
	auditMaxBatchBytes    = 8 << 10
	auditMaxLineBytes     = 2 << 10
	auditPendingMax       = 32
	auditFlushEvery       = 2 * time.Minute
	auditMaxWritesPerHour = 30
)

// auditPersist is the running persister, or nil when persistence is off.
var auditPersist atomic.Pointer[auditPersister]

type auditPersister struct {
	mu       sync.Mutex
	pending  []AuditRecord
	dropped  int64
	writes   int
	windowAt time.Time
	disabled bool
	now      func() time.Time
	flushMu  sync.Mutex // one write at a time; never held by request handlers
}

func newAuditPersister() *auditPersister {
	return &auditPersister{now: time.Now}
}

// auditPersistFromEnv reads TIINY_AUDIT_PERSIST: "1", "true", "yes" or "on"
// turn persistence on.
func auditPersistFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TIINY_AUDIT_PERSIST"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// startAuditPersistence loads the saved records and starts the writer when
// --audit-persist is on. The writer stops when ctx ends; main then calls
// flushAuditOnShutdown, after the HTTP servers have finished their requests.
func (b *Bridge) startAuditPersistence(ctx context.Context) {
	if !b.cfg.AuditPersist {
		return
	}
	p := newAuditPersister()
	p.load()
	auditPersist.Store(p)
	b.goSafe("audit-persist", func() { p.run(ctx) }, GoSafeOptions{Restart: true})
}

func (p *auditPersister) run(ctx context.Context) {
	ticker := time.NewTicker(auditFlushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.flush()
		}
	}
}

// enqueue queues a new admin record. It never waits on flash: a full queue
// only counts the record, which stays in the RAM ring.
func (p *auditPersister) enqueue(rec AuditRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disabled {
		return
	}
	if len(p.pending) >= auditPendingMax {
		p.dropped++
		return
	}
	p.pending = append(p.pending, rec)
}

// flush writes the queued records when the hourly write budget allows it.
func (p *auditPersister) flush() {
	p.flushMu.Lock()
	defer p.flushMu.Unlock()
	p.writeBatch(false)
}

// flushAuditOnShutdown writes every queued admin record before the bridge
// exits (SIGTERM, also the restart after a settings save). It waits for a
// write in progress, and the hourly budget does not refuse it: it runs once
// per restart, and the record of the change that caused a restart is here.
func flushAuditOnShutdown() {
	p := auditPersist.Load()
	if p == nil {
		return
	}
	p.flushMu.Lock()
	defer p.flushMu.Unlock()
	for i := 0; i <= auditPendingMax; i++ {
		if !p.writeBatch(true) {
			return
		}
	}
}

// writeBatch writes one batch. It reports whether queued records are left
// and the next batch may be written. The caller holds flushMu.
func (p *auditPersister) writeBatch(shutdown bool) bool {
	data, ok := p.takeBatch(shutdown)
	if !ok {
		return false
	}
	if err := writeAuditBatch(data); err != nil {
		p.disable(err)
		return false
	}
	return p.pendingCount() > 0
}

// takeBatch encodes as many queued records as fit into one batch, plus an
// audit_dropped line for records the queue had no room for, and charges
// one write against the hourly budget. The shutdown flush is not refused
// by that budget.
func (p *auditPersister) takeBatch(shutdown bool) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if p.disabled || (len(p.pending) == 0 && p.dropped == 0) {
		return nil, false
	}
	if p.windowAt.IsZero() || now.Sub(p.windowAt) >= time.Hour {
		p.windowAt, p.writes = now, 0
	}
	if p.writes >= auditMaxWritesPerHour && !shutdown {
		return nil, false
	}
	var buf bytes.Buffer
	taken := 0
	for _, rec := range p.pending {
		line, err := json.Marshal(rec)
		if err != nil || len(line) > auditMaxLineBytes {
			p.dropped++
			taken++
			continue
		}
		if buf.Len()+len(line)+1 > auditMaxBatchBytes {
			break
		}
		buf.Write(append(line, '\n'))
		taken++
	}
	p.pending = append(p.pending[:0], p.pending[taken:]...)
	if p.dropped > 0 {
		marker, _ := json.Marshal(AuditRecord{TS: now.UTC().Format(time.RFC3339), Actor: "system", Action: "audit_dropped",
			Result: "ok", Reason: strconv.FormatInt(p.dropped, 10), Class: auditClassAdmin})
		buf.Write(append(marker, '\n'))
		p.dropped = 0
	}
	p.writes++
	return buf.Bytes(), true
}

func (p *auditPersister) disable(err error) {
	p.mu.Lock()
	p.disabled, p.pending, p.dropped = true, nil, 0
	p.mu.Unlock()
	auditLogf("[audit] audit persistence off, the trail stays in RAM: %v", err)
}

func (p *auditPersister) isDisabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.disabled
}

func (p *auditPersister) pendingCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending)
}

func (p *auditPersister) writeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.writes
}

// writeAuditBatch appends data to the audit file (mode 0600), rotating it
// first when the batch would take it past auditMaxFileBytes.
func writeAuditBatch(data []byte) error {
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, auditFileName)
	info, err := os.Lstat(path)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return errors.New(auditFileName + " is not a regular file")
	case err == nil && info.Size()+int64(len(data)) > auditMaxFileBytes:
		if err := os.Rename(path, filepath.Join(dir, auditRotatedFileName)); err != nil {
			return err
		}
	case err != nil && !os.IsNotExist(err):
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// load puts the saved records (older file first) back into the admin ring.
// It reads at most auditMaxFileBytes from the end of each file and skips
// lines it cannot use, so a damaged file never stops the bridge.
func (p *auditPersister) load() {
	dir := bridgePrivateStateDir
	var recs []AuditRecord
	for _, name := range []string{auditRotatedFileName, auditFileName} {
		recs = append(recs, readAuditFileTail(filepath.Join(dir, name))...)
	}
	restoreAuditRecords(recs)
}

func readAuditFileTail(path string) []AuditRecord {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	cut := info.Size() > auditMaxFileBytes
	if cut {
		if _, err := f.Seek(info.Size()-auditMaxFileBytes, io.SeekStart); err != nil {
			return nil
		}
	}
	scanner := bufio.NewScanner(io.LimitReader(f, auditMaxFileBytes))
	scanner.Buffer(make([]byte, 0, 4096), auditMaxFileBytes)
	var out []AuditRecord
	for first := true; scanner.Scan(); first = false {
		if first && cut {
			continue // starts mid-line
		}
		if rec, ok := parseAuditLine(scanner.Bytes()); ok {
			out = append(out, rec)
		}
	}
	return out
}

func parseAuditLine(line []byte) (AuditRecord, bool) {
	var rec AuditRecord
	if len(line) > auditMaxLineBytes || json.Unmarshal(line, &rec) != nil {
		return AuditRecord{}, false
	}
	if rec.Action == "" {
		return AuditRecord{}, false
	}
	if _, err := time.Parse(time.RFC3339, rec.TS); err != nil {
		return AuditRecord{}, false
	}
	rec = sanitizeAuditRecord(rec)
	rec.Class = auditClassAdmin
	if rec.Count < 0 {
		rec.Count = 0
	}
	return rec, true
}

// restoreAuditRecords puts saved records in front of the admin ring, keeping
// the newest maxAuditItems. They are not queued for writing again.
func restoreAuditRecords(saved []AuditRecord) {
	auditMu.Lock()
	defer auditMu.Unlock()
	room := maxAuditItems - len(auditRecords)
	if room <= 0 || len(saved) == 0 {
		return
	}
	if len(saved) > room {
		saved = saved[len(saved)-room:]
	}
	merged := make([]AuditRecord, 0, len(saved)+len(auditRecords))
	merged = append(merged, saved...)
	auditRecords = append(merged, auditRecords...)
}
