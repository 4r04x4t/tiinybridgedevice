package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

func init() { extMCPConfigure = configureExtMCP }

const (
	extCacheTTL      = 10 * time.Minute
	extFetchTimeout  = 10 * time.Second
	extRemoveTimeout = 5 * time.Second
	maxExtCacheBytes = 24 * 1024
	maxExtArgsBytes  = 64 * 1024
	extGlobalCalls   = 2
)

// extBackoff is the wait after the 1st, 2nd and later failed contacts.
var extBackoff = [...]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// Server states shown by List.
const (
	extStateUnknown     = "unknown"
	extStateReady       = "ready"
	extStateUnreachable = "unreachable"
	extStateAuthFailed  = "auth_failed"
	extStateError       = "error"
	extStateDisabled    = "disabled"
	extStateOff         = "off"
)

// extRuntime is the in-memory state of one server: session, call slot,
// tool cache and backoff. Nothing here is written to flash.
type extRuntime struct {
	sess     *extSession
	slot     chan struct{}
	mu       sync.Mutex
	tools    []extListedTool
	fetched  time.Time
	stale    bool
	state    string
	failures int
	retryAt  time.Time
	refresh  chan struct{}
	lastErr  error
}

func newExtRuntime() *extRuntime {
	return &extRuntime{sess: newExtSession(), slot: make(chan struct{}, 1), state: extStateUnknown}
}

func (rt *extRuntime) markStale() {
	rt.mu.Lock()
	rt.stale = true
	rt.mu.Unlock()
}

// cached returns the cached tool by name; ok is false before the first
// successful fetch.
func (rt *extRuntime) cached(tool string) (extListedTool, bool, bool) {
	if rt.fetched.IsZero() {
		return extListedTool{}, false, false
	}
	for _, item := range rt.tools {
		if item.Name == tool {
			return item, true, true
		}
	}
	return extListedTool{}, false, true
}

// fail records a failed contact and moves the backoff one step on.
func (rt *extRuntime) fail(err error, now time.Time) {
	switch {
	case errors.Is(err, errExtAuthFailed):
		rt.state = extStateAuthFailed
	case errors.Is(err, errExtUnreachable):
		rt.state = extStateUnreachable
	default:
		rt.state = extStateError
	}
	rt.retryAt = now.Add(extBackoff[min(rt.failures, len(extBackoff)-1)])
	if rt.failures < len(extBackoff) {
		rt.failures++
	}
}

func (rt *extRuntime) succeed() {
	rt.state, rt.failures, rt.retryAt = extStateReady, 0, time.Time{}
}

// extRegistry is the extMCPProvider of the bridge.
type extRegistry struct {
	mode      extMCPMode
	tiinyHost string
	store     *extStore
	sem       chan struct{}
	// fetchSlot lets one tools/list fetch run at a time, over all servers.
	fetchSlot chan struct{}
	now       func() time.Time
	mu        sync.Mutex
	runtimes  map[string]*extRuntime
	warm      sync.WaitGroup
	// life ends the background re-warm loop; close cancels it.
	life  context.Context
	close context.CancelFunc
}

func newExtRegistry(mode extMCPMode, tiinyHost string, store *extStore) *extRegistry {
	life, closeFn := context.WithCancel(context.Background())
	return &extRegistry{
		mode: mode, tiinyHost: tiinyHost, store: store,
		sem: make(chan struct{}, extGlobalCalls), now: time.Now,
		fetchSlot: make(chan struct{}, 1),
		runtimes:  map[string]*extRuntime{},
		life:      life, close: closeFn,
	}
}

// configureExtMCP installs the registry. With mode off no file is read and
// the bridge keeps noExtMCP.
func configureExtMCP(mode extMCPMode, tiinyHost string) error {
	if mode == extMCPOff {
		extMCP = noExtMCP{}
		return nil
	}
	if old, ok := extMCP.(*extRegistry); ok {
		old.close()
	}
	reg := newExtRegistry(mode, tiinyHost, loadExtStore(tiinyHost))
	extMCP = reg
	reg.startWarmUp()
	reg.startRewarm()
	return nil
}

// startWarmUp fetches the tools of every usable server once, one after the
// other, in one goroutine. A failure leaves backoff state behind.
func (r *extRegistry) startWarmUp() {
	r.warm.Add(1)
	go func() {
		defer r.warm.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				recordBridgePanic("ext-mcp warm-up", recovered, debug.Stack())
			}
		}()
		for _, entry := range r.store.entries() {
			if !r.usable(entry) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), extFetchTimeout)
			_ = r.fetch(ctx, entry)
			cancel()
		}
	}()
}

// extRewarmInterval is how often the background loop looks for servers whose
// tools are still unknown or stale. Tests shorten it.
var extRewarmInterval = 60 * time.Second

// startRewarm starts the single background loop that repeats the warm-up for
// a server that failed it (or whose list changed) once its backoff is over.
// Without it, tools/list (which never dials) would hide that server's tools
// until a client called one by name. The loop fetches one server at a time.
func (r *extRegistry) startRewarm() {
	interval := extRewarmInterval
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				recordBridgePanic("ext-mcp re-warm", recovered, debug.Stack())
			}
		}()
		r.warm.Wait()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-r.life.Done():
				return
			case <-ticker.C:
				r.rewarmDue()
			}
		}
	}()
}

// rewarmDue fetches every usable server that has no current tool list and is
// past its backoff, one after the other.
func (r *extRegistry) rewarmDue() {
	for _, entry := range r.store.entries() {
		if r.life.Err() != nil {
			return
		}
		if !r.usable(entry) || !r.needsWarmUp(entry.Name) {
			continue
		}
		ctx, cancel := context.WithTimeout(r.life, extFetchTimeout)
		_ = r.fetch(ctx, entry)
		cancel()
	}
}

func (r *extRegistry) needsWarmUp(name string) bool {
	rt := r.runtime(name)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return (rt.fetched.IsZero() || rt.stale) && rt.refresh == nil && !r.now().Before(rt.retryAt)
}

func (r *extRegistry) Mode() extMCPMode { return r.mode }

func (r *extRegistry) usable(entry extServerEntry) bool {
	return entry.Enabled && extModeAllows(r.mode, entry.Network)
}

// runtime returns the state of a saved server, created on first use. It
// exists only for names in the store, so it is bounded by maxExtServers.
func (r *extRegistry) runtime(name string) *extRuntime {
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.runtimes[name]
	if !ok {
		rt = newExtRuntime()
		r.runtimes[name] = rt
	}
	return rt
}

func (r *extRegistry) dropRuntime(name string) {
	r.mu.Lock()
	delete(r.runtimes, name)
	r.mu.Unlock()
}

func (r *extRegistry) conn(entry extServerEntry, rt *extRuntime) *extConn {
	return &extConn{entry: entry, token: r.store.token(entry.Name), client: extMCPClientFor(entry), sess: rt.sess, onListChanged: rt.markStale}
}

// fetch reads tools/list into the cache. Concurrent fetches of one server
// share one request.
func (r *extRegistry) fetch(ctx context.Context, entry extServerEntry) error {
	rt := r.runtime(entry.Name)
	rt.mu.Lock()
	if wait := rt.refresh; wait != nil {
		rt.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return extUpstream("timed out waiting for a tool refresh")
		}
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return rt.lastErr
	}
	done := make(chan struct{})
	rt.refresh = done
	rt.mu.Unlock()

	tools, dropped, err := r.listInFetchSlot(ctx, entry, rt)
	r.storeFetch(rt, tools, err)
	close(done)
	r.logFetch(entry.Name, dropped, err)
	return err
}

// errExtFetchQueued: the caller gave up while another server's tool list was
// being fetched. It says nothing about this server, so it is no failure.
var errExtFetchQueued = extUpstream("timed out waiting for another tool list fetch")

// listInFetchSlot lists one server's tools while it holds the single fetch
// slot, so at most one tools/list reply is read and parsed at a time. The
// fetch timeout starts once the slot is taken.
func (r *extRegistry) listInFetchSlot(ctx context.Context, entry extServerEntry, rt *extRuntime) ([]extListedTool, int, error) {
	select {
	case r.fetchSlot <- struct{}{}:
	case <-ctx.Done():
		return nil, 0, errExtFetchQueued
	}
	defer func() { <-r.fetchSlot }()
	ctx, cancel := context.WithTimeout(ctx, extFetchTimeout)
	defer cancel()
	return r.conn(entry, rt).listTools(ctx)
}

func (r *extRegistry) storeFetch(rt *extRuntime, tools []extListedTool, err error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.refresh, rt.lastErr = nil, err
	if errors.Is(err, errExtFetchQueued) {
		return
	}
	if err != nil {
		rt.fail(err, r.now())
		return
	}
	rt.tools, rt.fetched, rt.stale = capExtCache(tools), r.now(), false
	rt.succeed()
}

func (r *extRegistry) logFetch(name string, dropped int, err error) {
	if err != nil {
		logEvent("warn", "ext_mcp_fetch", "external MCP tool list failed", map[string]any{"server": name, "error": err.Error()})
	} else if dropped > 0 {
		logEvent("info", "ext_mcp_fetch", "external MCP tools dropped", map[string]any{"server": name, "dropped": dropped})
	}
}

// capExtCache keeps tools until the cache of one server reaches 24 KiB.
func capExtCache(tools []extListedTool) []extListedTool {
	size := 0
	for i, tool := range tools {
		size += len(tool.Name) + len(tool.Description) + len(tool.Schema) + len(tool.SHA256)
		if size > maxExtCacheBytes {
			return tools[:i]
		}
	}
	return tools
}

// parseExtExportedName splits ext_<server>__<tool>; server names have no
// underscore, so the first "__" ends the server.
func parseExtExportedName(name string) (server, tool string, ok bool) {
	rest, found := strings.CutPrefix(name, extToolPrefix)
	if !found {
		return "", "", false
	}
	server, tool, ok = strings.Cut(rest, "__")
	if !ok || !extServerNameRE.MatchString(server) || !extToolNameRE.MatchString(tool) {
		return "", "", false
	}
	return server, tool, true
}

func extExportedName(server, tool string) string {
	return extToolPrefix + server + "__" + tool
}

// resolve finds the saved entry and pin of an exported name.
func (r *extRegistry) resolve(exported string) (extServerEntry, extPinInput, bool) {
	server, tool, ok := parseExtExportedName(exported)
	if !ok {
		return extServerEntry{}, extPinInput{}, false
	}
	entry, ok := r.store.get(server)
	if !ok {
		return extServerEntry{}, extPinInput{}, false
	}
	pin, ok := entry.pin(tool)
	return entry, pin, ok
}

// Lookup never dials. Before the first fetch (and outside backoff) a tool
// reads as ready, so the first call can fetch and verify it.
func (r *extRegistry) Lookup(exported string) (extToolDef, extToolState) {
	if r.mode == extMCPOff {
		return extToolDef{}, extToolUnknown
	}
	entry, pin, ok := r.resolve(exported)
	if !ok {
		return extToolDef{}, extToolUnknown
	}
	def := extToolDef{Exported: exported, Server: entry.Name, Tool: pin.Name, LAN: entry.target.lan, NoApproval: pin.NoApproval}
	if !r.usable(entry) {
		return def, extToolOff
	}
	rt := r.runtime(entry.Name)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if r.now().Before(rt.retryAt) {
		return def, extToolServerDown
	}
	tool, found, fetched := rt.cached(pin.Name)
	if !fetched {
		return def, extToolReady
	}
	if !found || tool.SHA256 != pin.SHA256 {
		return def, extToolDrifted
	}
	def.Description, def.InputSchema = tool.Description, decodeExtSchema(tool.Schema)
	return def, extToolReady
}

func decodeExtSchema(raw []byte) map[string]any {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		return map[string]any{"type": "object"}
	}
	return schema
}

// ToolDefs lists pinned tools whose cached definition still matches the
// pin, of enabled servers the mode allows. It reads only the cache.
func (r *extRegistry) ToolDefs() []extToolDef {
	var defs []extToolDef
	for _, entry := range r.store.entries() {
		if !r.usable(entry) {
			continue
		}
		rt := r.runtime(entry.Name)
		rt.mu.Lock()
		for _, pin := range entry.Pins {
			tool, found, _ := rt.cached(pin.Name)
			if !found || tool.SHA256 != pin.SHA256 {
				continue
			}
			defs = append(defs, extToolDef{
				Exported: extExportedName(entry.Name, pin.Name), Server: entry.Name, Tool: pin.Name,
				Description: tool.Description, InputSchema: decodeExtSchema(tool.Schema),
				LAN: entry.target.lan, NoApproval: pin.NoApproval,
			})
		}
		rt.mu.Unlock()
	}
	return defs
}

// extToolStateError says why a tool cannot be called now.
func extToolStateError(state extToolState) error {
	switch state {
	case extToolReady:
		return nil
	case extToolOff:
		return fmt.Errorf("%w: server disabled", errExtMCPOff)
	case extToolServerDown:
		return fmt.Errorf("%w (backing off)", errExtUnreachable)
	case extToolDrifted:
		return extUpstream("tool definition changed; an admin must pin it again")
	}
	return errExtMCPNotFound
}

// Call runs a pinned tool. It neither wraps nor audits the result (the /mcp
// and agent integration do both) and never writes a file.
func (r *extRegistry) Call(ctx context.Context, exported string, args map[string]any) (extCallResult, error) {
	def, state := r.Lookup(exported)
	if err := extToolStateError(state); err != nil {
		return extCallResult{}, err
	}
	entry, pin, ok := r.resolve(exported)
	if !ok {
		return extCallResult{}, errExtMCPNotFound
	}
	if raw, err := json.Marshal(args); err != nil || len(raw) > maxExtArgsBytes {
		return extCallResult{}, extInvalid("arguments must be JSON of at most %d KiB", maxExtArgsBytes/1024)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(entry.TimeoutSec)*time.Second)
	defer cancel()
	rt := r.runtime(entry.Name)
	release, err := r.acquire(ctx, rt)
	if err != nil {
		return extCallResult{}, err
	}
	defer release()
	if err := r.ensureFresh(ctx, entry, rt, pin); err != nil {
		return extCallResult{}, err
	}
	result, err := r.conn(entry, rt).callTool(ctx, def.Tool, args)
	r.recordCall(rt, err)
	if errors.Is(err, errExtCallTimeout) {
		err = fmt.Errorf("%w after %d s", errExtCallTimeout, entry.TimeoutSec)
	}
	return result, err
}

// acquire takes the server's single call slot (busy answers at once) and
// then a global slot, waiting for that one until ctx ends.
func (r *extRegistry) acquire(ctx context.Context, rt *extRuntime) (func(), error) {
	select {
	case rt.slot <- struct{}{}:
	default:
		return nil, extUpstream("external server busy")
	}
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		<-rt.slot
		return nil, extUpstream("too many external calls")
	}
	return func() { <-r.sem; <-rt.slot }, nil
}

// ensureFresh refetches a stale or old cache and checks the pin again.
func (r *extRegistry) ensureFresh(ctx context.Context, entry extServerEntry, rt *extRuntime, pin extPinInput) error {
	rt.mu.Lock()
	old := rt.fetched.IsZero() || rt.stale || r.now().Sub(rt.fetched) > extCacheTTL
	rt.mu.Unlock()
	if old {
		if err := r.fetch(ctx, entry); err != nil {
			return err
		}
	}
	rt.mu.Lock()
	tool, found, _ := rt.cached(pin.Name)
	rt.mu.Unlock()
	if !found || tool.SHA256 != pin.SHA256 {
		return extToolStateError(extToolDrifted)
	}
	return nil
}

// recordCall updates the backoff: only an unreachable or refusing server
// counts as a failure, not a tool error.
func (r *extRegistry) recordCall(rt *extRuntime, err error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	switch {
	case err == nil:
		rt.succeed()
	case errors.Is(err, errExtUnreachable), errors.Is(err, errExtAuthFailed):
		rt.fail(err, r.now())
	}
}

// List shows every saved server; tokens appear only as token_set.
func (r *extRegistry) List() []extServerView {
	entries := r.store.entries()
	views := make([]extServerView, 0, len(entries))
	for _, entry := range entries {
		views = append(views, r.view(entry))
	}
	return views
}

func (r *extRegistry) view(entry extServerEntry) extServerView {
	view := extServerView{
		Name: entry.Name, URL: entry.URL, Network: entry.Network, Enabled: entry.Enabled,
		TimeoutSec: entry.TimeoutSec, TokenSet: r.store.token(entry.Name) != "",
		Warning: entry.target.warning(), Tools: []extToolView{},
	}
	rt := r.runtime(entry.Name)
	_, view.Protocol = rt.sess.state()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	view.State = r.stateName(entry, rt)
	for _, tool := range rt.tools {
		pin, pinned := entry.pin(tool.Name)
		view.Tools = append(view.Tools, extToolView{
			Name: tool.Name, SHA256: tool.SHA256, Description: tool.Description, Pinned: pinned,
			NoApproval: pin.NoApproval, Drifted: pinned && pin.SHA256 != tool.SHA256, RunnerSafe: tool.ReadOnly,
		})
	}
	for _, pin := range entry.Pins {
		if _, found, fetched := rt.cached(pin.Name); !found {
			view.Tools = append(view.Tools, extToolView{Name: pin.Name, SHA256: pin.SHA256, Pinned: true, NoApproval: pin.NoApproval, Drifted: fetched})
		}
	}
	return view
}

func (r *extRegistry) stateName(entry extServerEntry, rt *extRuntime) string {
	switch {
	case !extModeAllows(r.mode, entry.Network):
		return extStateOff
	case !entry.Enabled:
		return extStateDisabled
	}
	return rt.state
}

// Upsert saves a server, then fetches its tools and applies the pins asked
// for in the same request against that live fetch.
func (r *extRegistry) Upsert(ctx context.Context, in extServerInput) (extServerView, error) {
	entry, reset, err := r.mergeInput(in)
	if err != nil {
		return extServerView{}, err
	}
	// The token is checked first and the entry is rolled back when the token
	// file cannot be written: a server must never be saved without its token.
	if err := r.store.checkToken(entry.Name, in.Token); err != nil {
		return extServerView{}, err
	}
	previous, existed := r.store.get(entry.Name)
	if err := r.store.put(entry); err != nil {
		return extServerView{}, err
	}
	tokenChanged, err := r.store.setToken(entry.Name, in.Token)
	if err != nil {
		r.store.restore(entry.Name, previous, existed)
		return extServerView{}, err
	}
	if reset || tokenChanged {
		r.dropRuntime(entry.Name)
	}
	if err := r.fetch(ctx, entry); err != nil {
		return r.view(entry), fmt.Errorf("server saved, tools not fetched: %w", err)
	}
	if len(in.Pin) == 0 && !in.PinAll {
		return r.view(entry), nil
	}
	return r.applyPins(entry.Name, in.Pin, in.PinAll)
}

// mergeInput builds the entry to save from the request and the saved entry.
// Empty fields keep their saved value; a new URL or network drops the pins.
func (r *extRegistry) mergeInput(in extServerInput) (extServerEntry, bool, error) {
	now := r.now().UTC().Format(time.RFC3339)
	entry, found := r.store.get(strings.TrimSpace(in.Name))
	if !found {
		entry = extServerEntry{Name: strings.TrimSpace(in.Name), Enabled: true, TimeoutSec: extTimeoutDefault, Created: now}
	}
	before := entry
	if in.URL != "" {
		entry.URL = strings.TrimSpace(in.URL)
	}
	if in.Network != "" {
		entry.Network = strings.TrimSpace(in.Network)
	}
	if in.Enabled != nil {
		entry.Enabled = *in.Enabled
	}
	if in.TimeoutSec != 0 {
		entry.TimeoutSec = in.TimeoutSec
	}
	reset := !found || entry.URL != before.URL || entry.Network != before.Network
	if found && reset {
		entry.Pins = nil
	}
	entry.Updated = now
	if in.Token != nil && !validExtToken(*in.Token) {
		return extServerEntry{}, false, extInvalid("token must be at most %d bytes of visible ASCII", maxExtTokenBytes)
	}
	if err := validateExtServer(&entry, r.mode, r.tiinyHost); err != nil {
		return extServerEntry{}, false, err
	}
	return entry, reset, nil
}

// Pin fetches the live tool list and replaces the pins of a server. Every
// pin must name an offered tool with its current sha256; an empty list
// unpins everything.
func (r *extRegistry) Pin(ctx context.Context, name string, pins []extPinInput) (extServerView, error) {
	entry, ok := r.store.get(name)
	if !ok {
		return extServerView{}, errExtMCPNotFound
	}
	if !extModeAllows(r.mode, entry.Network) {
		return extServerView{}, fmt.Errorf("%w: TIINY_EXT_MCP does not allow %s servers", errExtMCPOff, entry.Network)
	}
	if err := r.fetch(ctx, entry); err != nil {
		return r.view(entry), err
	}
	return r.applyPins(name, pins, false)
}

func (r *extRegistry) applyPins(name string, pins []extPinInput, pinAll bool) (extServerView, error) {
	entry, ok := r.store.get(name)
	if !ok {
		return extServerView{}, errExtMCPNotFound
	}
	rt := r.runtime(name)
	rt.mu.Lock()
	offered := append([]extListedTool(nil), rt.tools...)
	rt.mu.Unlock()
	next, err := chooseExtPins(offered, pins, pinAll)
	if err != nil {
		return r.view(entry), err
	}
	entry.Pins, entry.Updated = next, r.now().UTC().Format(time.RFC3339)
	if err := validateExtServer(&entry, r.mode, r.tiinyHost); err != nil {
		return r.view(entry), err
	}
	if err := r.store.put(entry); err != nil {
		return r.view(entry), err
	}
	return r.view(entry), nil
}

// chooseExtPins checks the requested pins against the offered tools. With
// pinAll every offered tool is pinned; a listed pin still sets no_approval.
func chooseExtPins(offered []extListedTool, pins []extPinInput, pinAll bool) ([]extPinInput, error) {
	byName := make(map[string]extListedTool, len(offered))
	for _, tool := range offered {
		byName[tool.Name] = tool
	}
	next := make([]extPinInput, 0, len(pins))
	asked := make(map[string]bool, len(pins))
	for _, pin := range pins {
		tool, ok := byName[pin.Name]
		if !ok {
			return nil, extInvalid("tool %s is not offered by the server", extSanitizeText(pin.Name, 40))
		}
		if pin.SHA256 != tool.SHA256 {
			return nil, extInvalid("tool %s: sha256 does not match the live definition", tool.Name)
		}
		asked[pin.Name] = true
		next = append(next, extPinInput{Name: tool.Name, SHA256: tool.SHA256, NoApproval: pin.NoApproval})
	}
	if !pinAll {
		return next, nil
	}
	if len(offered) > maxExtPins {
		return nil, extInvalid("the server offers %d tools; pin at most %d by name", len(offered), maxExtPins)
	}
	for _, tool := range offered {
		if !asked[tool.Name] {
			next = append(next, extPinInput{Name: tool.Name, SHA256: tool.SHA256})
		}
	}
	return next, nil
}

// Refresh fetches the live tool list and pins nothing.
func (r *extRegistry) Refresh(ctx context.Context, name string) (extServerView, error) {
	entry, ok := r.store.get(name)
	if !ok {
		return extServerView{}, errExtMCPNotFound
	}
	if !extModeAllows(r.mode, entry.Network) {
		return extServerView{}, fmt.Errorf("%w: TIINY_EXT_MCP does not allow %s servers", errExtMCPOff, entry.Network)
	}
	err := r.fetch(ctx, entry)
	return r.view(entry), err
}

// Remove deletes a server and its token. A held session is ended with a
// best-effort DELETE first.
func (r *extRegistry) Remove(ctx context.Context, name string) error {
	entry, ok := r.store.get(name)
	if !ok {
		return errExtMCPNotFound
	}
	if extModeAllows(r.mode, entry.Network) {
		r.endSession(ctx, entry)
	}
	if err := r.store.remove(name); err != nil {
		return err
	}
	r.dropRuntime(name)
	return nil
}

func (r *extRegistry) endSession(ctx context.Context, entry extServerEntry) {
	ctx, cancel := context.WithTimeout(ctx, extRemoveTimeout)
	defer cancel()
	rt := r.runtime(entry.Name)
	if rt.sess.acquire(ctx) != nil {
		return
	}
	defer rt.sess.release()
	r.conn(entry, rt).closeSession(ctx)
}
