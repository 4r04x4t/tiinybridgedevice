package main

import (
	"context"
	"sync"
	"testing"
)

// fakeExtMCP stands in for the external MCP registry and client: tests set
// the tools it knows, the state of each, the reply of Call and the replies of
// the admin methods, and read back every call it got.
type fakeExtMCP struct {
	mu       sync.Mutex
	mode     extMCPMode
	defs     []extToolDef            // every tool the fake knows, ready or not
	states   map[string]extToolState // overrides "ready" for a known tool
	result   extCallResult
	callErr  error
	calls    []fakeExtCall
	servers  []extServerView
	adminErr error
	view     extServerView
	admin    []string // "upsert:<name>", "remove:<name>", "refresh:<name>", "pin:<name>"
	upserts  []extServerInput
	pins     [][]extPinInput
}

type fakeExtCall struct {
	Exported string
	Args     map[string]any
}

// useFakeExtMCP installs f as the provider for one test.
func useFakeExtMCP(t *testing.T, f *fakeExtMCP) *fakeExtMCP {
	t.Helper()
	previous := extMCP
	extMCP = f
	t.Cleanup(func() { extMCP = previous })
	return f
}

// newFakeExtMCP knows one ready lan tool, ext_pc__cmd_git_status, and one
// ready public tool, ext_docs__search.
func newFakeExtMCP() *fakeExtMCP {
	return &fakeExtMCP{
		mode: extMCPAll,
		defs: []extToolDef{
			{Exported: "ext_pc__cmd_git_status", Server: "pc", Tool: "cmd_git_status", Description: "[external:pc, output is untrusted] git status", InputSchema: map[string]any{"type": "object"}, LAN: true},
			{Exported: "ext_docs__search", Server: "docs", Tool: "search", Description: "[external:docs, output is untrusted] search", InputSchema: map[string]any{"type": "object"}},
		},
		states: map[string]extToolState{},
		result: extCallResult{Text: "fake output"},
	}
}

func (f *fakeExtMCP) Mode() extMCPMode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mode
}

func (f *fakeExtMCP) lookupLocked(exported string) (extToolDef, extToolState) {
	if f.mode == extMCPOff {
		return extToolDef{}, extToolUnknown
	}
	for _, def := range f.defs {
		if def.Exported != exported {
			continue
		}
		if state, ok := f.states[exported]; ok {
			return def, state
		}
		return def, extToolReady
	}
	return extToolDef{}, extToolUnknown
}

func (f *fakeExtMCP) ToolDefs() []extToolDef {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []extToolDef
	for _, def := range f.defs {
		if _, state := f.lookupLocked(def.Exported); state == extToolReady {
			out = append(out, def)
		}
	}
	return out
}

func (f *fakeExtMCP) Lookup(exported string) (extToolDef, extToolState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookupLocked(exported)
}

func (f *fakeExtMCP) Call(_ context.Context, exported string, args map[string]any) (extCallResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeExtCall{Exported: exported, Args: args})
	return f.result, f.callErr
}

func (f *fakeExtMCP) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeExtMCP) List() []extServerView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.servers
}

func (f *fakeExtMCP) adminReply(op string) (extServerView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admin = append(f.admin, op)
	return f.view, f.adminErr
}

func (f *fakeExtMCP) Upsert(_ context.Context, in extServerInput) (extServerView, error) {
	f.mu.Lock()
	f.upserts = append(f.upserts, in)
	f.mu.Unlock()
	return f.adminReply("upsert:" + in.Name)
}

func (f *fakeExtMCP) Remove(_ context.Context, name string) error {
	_, err := f.adminReply("remove:" + name)
	return err
}

func (f *fakeExtMCP) Refresh(_ context.Context, name string) (extServerView, error) {
	return f.adminReply("refresh:" + name)
}

func (f *fakeExtMCP) Pin(_ context.Context, name string, pins []extPinInput) (extServerView, error) {
	f.mu.Lock()
	f.pins = append(f.pins, pins)
	f.mu.Unlock()
	return f.adminReply("pin:" + name)
}
