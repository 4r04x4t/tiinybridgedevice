package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// The token counters survive a restart in one small file in the private state
// directory. It is written at most once an hour (when something changed) and
// on a graceful shutdown, so the router's flash sees about 24 writes a day.
const (
	tokenStatsFileName     = "token-stats.json"
	tokenStatsFileVersion  = 1
	tokenStatsMaxFileBytes = 16 << 10
	maxPersistedNameBytes  = 128
	maxPersistedQuotas     = 64
	tokenStatsPersistTick  = time.Minute
)

// writeTokenStatsFile is a seam for tests that count writes.
var writeTokenStatsFile = func(data []byte) error {
	return writePrivateStateAtomic(tokenStatsFileName, data)
}

// statsPersistState remembers what was last written, so an unchanged state
// and a second save in the same hour do not touch the flash.
type statsPersistState struct {
	mu        sync.Mutex
	savedHour int64
	savedSum  uint64
}

type tokenStatsTotals struct {
	Requests          int64 `json:"requests"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	TrimmedRequests   int64 `json:"trimmed_requests"`
	SavedTokens       int64 `json:"saved_tokens"`
	CloudInputTokens  int64 `json:"cloud_input_tokens"`
	CloudOutputTokens int64 `json:"cloud_output_tokens"`
	CloudTotalTokens  int64 `json:"cloud_total_tokens"`
}

func (t tokenStatsTotals) valid() bool {
	for _, v := range []int64{t.Requests, t.PromptTokens, t.CompletionTokens, t.TotalTokens, t.TrimmedRequests,
		t.SavedTokens, t.CloudInputTokens, t.CloudOutputTokens, t.CloudTotalTokens} {
		if v < 0 {
			return false
		}
	}
	return true
}

// persistedClient is one ClientUsage in a compact form: requests, prompt,
// completion, total, cloud input, cloud output and cloud total tokens.
type persistedClient struct {
	Name  string   `json:"n"`
	Usage [7]int64 `json:"u"`
}

// persistedQuota is the daily token-quota window of a client token: when the
// window started (Unix seconds) and how many tokens the client used in it.
// The used amount, not the cumulative baseline, is saved, so the window
// survives even when the client itself did not fit into the file.
type persistedQuota struct {
	Name     string `json:"n"`
	DayStart int64  `json:"s"`
	Used     int64  `json:"u"`
}

// tokenStatsFile is the saved form. Buckets are [start, requests, local
// tokens, cloud input, cloud output, errors].
type tokenStatsFile struct {
	Version  int               `json:"version"`
	Totals   tokenStatsTotals  `json:"totals"`
	CloudDay string            `json:"cloud_day"`
	AlertDay string            `json:"alert_day"`
	Alert80  bool              `json:"alert_80"`
	Alert100 bool              `json:"alert_100"`
	Hours    [][6]int64        `json:"hours"`
	Days     [][6]int64        `json:"days"`
	Quotas   []persistedQuota  `json:"quotas"`
	Clients  []persistedClient `json:"clients"`
}

func clientUsageArray(u ClientUsage) [7]int64 {
	return [7]int64{u.Requests, u.PromptTokens, u.CompletionTokens, u.TotalTokens,
		u.CloudInputTokens, u.CloudOutputTokens, u.CloudTotalTokens}
}

func clientUsageFromArray(a [7]int64) (ClientUsage, bool) {
	for _, v := range a {
		if v < 0 {
			return ClientUsage{}, false
		}
	}
	return ClientUsage{Requests: a[0], PromptTokens: a[1], CompletionTokens: a[2], TotalTokens: a[3],
		CloudInputTokens: a[4], CloudOutputTokens: a[5], CloudTotalTokens: a[6]}, true
}

func persistedClientSize(c persistedClient) int64 {
	return c.Usage[3] + c.Usage[6]
}

// sortPersistedClients puts the largest clients first (local plus cloud
// tokens), so they are the ones kept when the file or the table is full.
func sortPersistedClients(clients []persistedClient) {
	sort.Slice(clients, func(i, j int) bool {
		a, b := persistedClientSize(clients[i]), persistedClientSize(clients[j])
		if a != b {
			return a > b
		}
		return clients[i].Name < clients[j].Name
	})
}

func validPersistedName(name string) bool {
	return name != "" && len(name) <= maxPersistedNameBytes
}

// exportLocked copies the counters into the saved form. s.mu must be held.
func (s *TokenStats) exportLocked(unix int64) (tokenStatsFile, []persistedClient) {
	st := tokenStatsFile{
		Version: tokenStatsFileVersion,
		Totals: tokenStatsTotals{
			Requests: s.RequestsTotal, PromptTokens: s.PromptTokens, CompletionTokens: s.CompletionTokens,
			TotalTokens: s.TotalTokens, TrimmedRequests: s.TrimmedRequests, SavedTokens: s.EstimatedCloudTokensSaved,
			CloudInputTokens: s.CloudPromptTokens, CloudOutputTokens: s.CloudCompletionTokens, CloudTotalTokens: s.CloudTotalTokens,
		},
		CloudDay: s.cloudDay, AlertDay: s.cloudAlertDay, Alert80: s.cloudAlert80, Alert100: s.cloudAlert100,
		Hours: exportUsageWindow(s.history.hours[:], unix, usageHourSeconds),
		Days:  exportUsageWindow(s.history.days[:], unix, usageDaySeconds),
	}
	clients := make([]persistedClient, 0, len(s.clients))
	for name, usage := range s.clients {
		if validPersistedName(name) {
			clients = append(clients, persistedClient{Name: name, Usage: clientUsageArray(*usage)})
		}
	}
	return st, clients
}

// exportUsageWindow returns the non-empty buckets of the current window.
func exportUsageWindow(ring []usageCounts, unix, width int64) [][6]int64 {
	out := make([][6]int64, 0, len(ring))
	for _, b := range usageRingWindow(ring, unix, width) {
		if b.Requests == 0 && b.LocalTokens == 0 && b.CloudInputTokens == 0 && b.CloudOutputTokens == 0 && b.Errors == 0 {
			continue
		}
		out = append(out, [6]int64{b.Start, b.Requests, b.LocalTokens, b.CloudInputTokens, b.CloudOutputTokens, b.Errors})
	}
	return out
}

// exportQuotaWindows saves each window with the tokens used in it, taken from
// the cumulative client totals.
func exportQuotaWindows(totals map[string]int64) []persistedQuota {
	quotaMu.Lock()
	out := make([]persistedQuota, 0, len(quotaBuckets))
	for name, bucket := range quotaBuckets {
		if validPersistedName(name) && !bucket.dayStart.IsZero() {
			used := totals[name] - bucket.dayBaseline
			if used < 0 {
				used = 0
			}
			out = append(out, persistedQuota{Name: name, DayStart: bucket.dayStart.Unix(), Used: used})
		}
	}
	quotaMu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) > maxPersistedQuotas {
		out = out[:maxPersistedQuotas]
	}
	return out
}

// encodePersisted builds the file for the state at now. The quota windows go
// in first, then the largest clients, as long as the file stays within
// tokenStatsMaxFileBytes; the rest of the file is bounded by its fixed rings.
func (s *TokenStats) encodePersisted(now time.Time) ([]byte, error) {
	s.mu.Lock()
	s.resetCloudDayLocked(now)
	st, clients := s.exportLocked(now.Unix())
	s.mu.Unlock()
	sortPersistedClients(clients)
	st.Quotas, st.Clients = []persistedQuota{}, []persistedClient{}
	base, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	room := tokenStatsMaxFileBytes - len(base)
	st.Quotas = fitPersistedEntries(exportQuotaWindows(persistedLocalTotals(clients)), &room)
	st.Clients = fitPersistedEntries(clients, &room)
	raw, err := json.Marshal(st)
	if err == nil && len(raw) > tokenStatsMaxFileBytes {
		err = fmt.Errorf("counters file would be %d bytes", len(raw))
	}
	return raw, err
}

// fitPersistedEntries keeps entries, in order, while they fit in room bytes
// (each costs its JSON size plus a separating comma).
func fitPersistedEntries[T any](entries []T, room *int) []T {
	kept := make([]T, 0, len(entries))
	for _, entry := range entries {
		raw, err := json.Marshal(entry)
		if err != nil || len(raw)+1 > *room {
			break
		}
		*room -= len(raw) + 1
		kept = append(kept, entry)
	}
	return kept
}

func persistedSum(raw []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(raw)
	return h.Sum64()
}

func statsHour(now time.Time) int64 {
	return usageBucketStart(now.Unix(), usageHourSeconds) / usageHourSeconds
}

// SavePersisted writes the counters now, unless nothing changed since the
// last write. The bridge calls it on a graceful shutdown.
func (s *TokenStats) SavePersisted(reason string) {
	s.persist.mu.Lock()
	defer s.persist.mu.Unlock()
	s.saveLocked(s.clock(), reason)
}

// persistOnHourRollover writes the counters once when the hour has changed
// since the last save or load.
func (s *TokenStats) persistOnHourRollover(now time.Time) {
	s.persist.mu.Lock()
	defer s.persist.mu.Unlock()
	hour := statsHour(now)
	if hour == s.persist.savedHour {
		return
	}
	s.persist.savedHour = hour
	s.saveLocked(now, "hourly")
}

// statsClockSet reports whether the clock has been set. A router without a
// battery clock starts in 1970 until NTP sets the time; until then the day
// counters keep their day and nothing is filed under a 1970 day or hour.
func statsClockSet(now time.Time) bool {
	return now.Year() >= 2025
}

// saveLocked writes the file. s.persist.mu must be held. Before the clock is
// set nothing is saved, as the day counters would be filed under the wrong day.
func (s *TokenStats) saveLocked(now time.Time, reason string) {
	if !statsClockSet(now) {
		return
	}
	raw, err := s.encodePersisted(now)
	if err != nil {
		log.Printf("[stats] counters not saved (%s): %v", reason, err)
		return
	}
	sum := persistedSum(raw)
	if sum == s.persist.savedSum {
		return
	}
	if err := writeTokenStatsFile(raw); err != nil {
		log.Printf("[stats] counters not saved (%s): %v", reason, err)
		return
	}
	s.persist.savedSum = sum
}

func readTokenStatsFile() (tokenStatsFile, error) {
	var st tokenStatsFile
	path := filepath.Join(bridgePrivateStateDir, tokenStatsFileName)
	info, err := os.Lstat(path)
	if err != nil {
		return st, err
	}
	if !info.Mode().IsRegular() || info.Size() > tokenStatsMaxFileBytes {
		return st, fmt.Errorf("%s is not a regular file of at most %d bytes", path, tokenStatsMaxFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return st, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, tokenStatsMaxFileBytes+1))
	if err != nil {
		return st, err
	}
	if len(raw) > tokenStatsMaxFileBytes {
		return st, fmt.Errorf("%s is larger than %d bytes", path, tokenStatsMaxFileBytes)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	if st.Version != tokenStatsFileVersion {
		return st, fmt.Errorf("%s has version %d, want %d", path, st.Version, tokenStatsFileVersion)
	}
	if !st.Totals.valid() {
		return st, errors.New("saved counters hold a negative total")
	}
	return st, nil
}

// LoadPersisted restores the saved counters. A missing, unreadable,
// oversized or wrong-version file is ignored with one log line and the
// counters stay at zero. A day that changed while the bridge was down resets
// the day counters as a live day change does.
func (s *TokenStats) LoadPersisted() bool {
	now := s.clock()
	st, err := readTokenStatsFile()
	s.persist.mu.Lock()
	defer s.persist.mu.Unlock()
	s.persist.savedHour = statsHour(now)
	loaded := err == nil
	if loaded {
		s.applyPersisted(st, now)
		applyQuotaWindows(st.Quotas, s.clientLocalTotals())
		log.Printf("[stats] restored saved counters: %d requests, %d clients", st.Totals.Requests, len(st.Clients))
	} else {
		log.Printf("[stats] saved counters not loaded, starting from zero: %v", err)
	}
	if raw, encErr := s.encodePersisted(now); encErr == nil {
		s.persist.savedSum = persistedSum(raw)
	}
	return loaded
}

func (s *TokenStats) applyPersisted(st tokenStatsFile, now time.Time) {
	clients := importPersistedClients(st.Clients)
	t := st.Totals
	s.mu.Lock()
	defer s.mu.Unlock()
	s.RequestsTotal, s.PromptTokens, s.CompletionTokens = t.Requests, t.PromptTokens, t.CompletionTokens
	s.TotalTokens, s.TrimmedRequests, s.EstimatedCloudTokensSaved = t.TotalTokens, t.TrimmedRequests, t.SavedTokens
	s.CloudPromptTokens, s.CloudCompletionTokens, s.CloudTotalTokens = t.CloudInputTokens, t.CloudOutputTokens, t.CloudTotalTokens
	s.cloudDay, s.cloudAlertDay, s.cloudAlert80, s.cloudAlert100 = st.CloudDay, st.AlertDay, st.Alert80, st.Alert100
	s.clients = clients
	s.history = usageHistory{}
	importUsageRing(s.history.hours[:], st.Hours, usageHourSeconds)
	importUsageRing(s.history.days[:], st.Days, usageDaySeconds)
	s.resetCloudDayLocked(now)
}

// importPersistedClients keeps the valid entries, at most
// maxClientUsageEntries of them, the largest first.
func importPersistedClients(saved []persistedClient) map[string]*ClientUsage {
	valid := make([]persistedClient, 0, len(saved))
	for _, c := range saved {
		if _, ok := clientUsageFromArray(c.Usage); ok && validPersistedName(c.Name) {
			valid = append(valid, c)
		}
	}
	sortPersistedClients(valid)
	if len(valid) > maxClientUsageEntries {
		valid = valid[:maxClientUsageEntries]
	}
	clients := make(map[string]*ClientUsage, len(valid))
	for _, c := range valid {
		usage, _ := clientUsageFromArray(c.Usage)
		clients[c.Name] = &usage
	}
	return clients
}

// importUsageRing puts saved buckets back into their slots. A bucket that is
// not aligned to its width or holds a negative count is dropped; when two
// share a slot the newer one wins.
func importUsageRing(ring []usageCounts, saved [][6]int64, width int64) {
	for _, b := range saved {
		if b[0]%width != 0 || b[1] < 0 || b[2] < 0 || b[3] < 0 || b[4] < 0 || b[5] < 0 {
			continue
		}
		slot := &ring[usageRingIndex(b[0], width, len(ring))]
		if slot.Start > b[0] {
			continue
		}
		*slot = usageCounts{Start: b[0], Requests: b[1], LocalTokens: b[2], CloudInputTokens: b[3], CloudOutputTokens: b[4], Errors: b[5]}
	}
}

// applyQuotaWindows restores the daily quota windows of client tokens, so a
// restart does not give a client a fresh daily allowance. The baseline is the
// restored client total minus the used amount; it is negative when the client
// was not restored, which still leaves "used" tokens counted in the window.
func applyQuotaWindows(saved []persistedQuota, totals map[string]int64) {
	now := quotaNow()
	quotaMu.Lock()
	defer quotaMu.Unlock()
	for i, q := range saved {
		if i >= maxPersistedQuotas {
			break
		}
		if !validPersistedName(q.Name) || q.DayStart <= 0 || q.Used < 0 {
			continue
		}
		quotaBuckets[q.Name] = &clientQuotaBucket{minuteStart: now, dayStart: time.Unix(q.DayStart, 0), dayBaseline: totals[q.Name] - q.Used}
	}
}

// startTokenStatsPersistence loads the saved counters and saves them on every
// hour rollover until ctx ends. main saves once more on shutdown.
func (b *Bridge) startTokenStatsPersistence(ctx context.Context) {
	b.tokens.LoadPersisted()
	b.goSafe("token-stats-persist", func() {
		b.tokens.runPersistLoop(ctx, tokenStatsPersistTick)
	}, GoSafeOptions{Restart: true})
}

func (s *TokenStats) runPersistLoop(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.persistOnHourRollover(s.clock())
		}
	}
}

// persistedLocalTotals maps each client to its cumulative local tokens, the
// count the tpd= quota is measured in (clientTotalTokens).
func persistedLocalTotals(clients []persistedClient) map[string]int64 {
	totals := make(map[string]int64, len(clients))
	for _, c := range clients {
		totals[c.Name] = c.Usage[3]
	}
	return totals
}

func (s *TokenStats) clientLocalTotals() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	totals := make(map[string]int64, len(s.clients))
	for name, usage := range s.clients {
		totals[name] = usage.TotalTokens
	}
	return totals
}
