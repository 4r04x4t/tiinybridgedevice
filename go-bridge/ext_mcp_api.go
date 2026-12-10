package main

import (
	"context"
	"errors"
	"strings"
)

// Contract between the external MCP registry/client and the /mcp + agent integration.
type extMCPMode uint8

const (
	extMCPOff extMCPMode = iota
	extMCPLAN
	extMCPPublic
	extMCPAll
)

func parseExtMCPMode(s string) (extMCPMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "0", "off":
		return extMCPOff, nil
	case "lan":
		return extMCPLAN, nil
	case "public":
		return extMCPPublic, nil
	case "1", "all":
		return extMCPAll, nil
	}
	return extMCPOff, errors.New("TIINY_EXT_MCP must be off, lan, public or all")
}

const extToolPrefix = "ext_"

func isExtMCPToolName(name string) bool { return strings.HasPrefix(name, extToolPrefix) }

type extToolState uint8

const (
	extToolReady extToolState = iota
	extToolUnknown
	extToolOff
	extToolServerDown
	extToolDrifted
)

type extToolDef struct {
	Exported, Server, Tool, Description string
	InputSchema                         map[string]any
	LAN, NoApproval                     bool
}

type extCallResult struct {
	Text    string
	IsError bool
}

type extPinInput struct {
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	NoApproval bool   `json:"no_approval"`
}

type extServerInput struct {
	Name       string        `json:"name"`
	URL        string        `json:"url"`
	Network    string        `json:"network"`
	Enabled    *bool         `json:"enabled,omitempty"`
	TimeoutSec int           `json:"timeout_sec,omitempty"`
	Token      *string       `json:"token,omitempty"`
	Pin        []extPinInput `json:"pin,omitempty"`
	PinAll     bool          `json:"pin_all,omitempty"`
}

type extToolView struct {
	Name        string `json:"name"`
	SHA256      string `json:"sha256"`
	Description string `json:"description,omitempty"`
	Pinned      bool   `json:"pinned"`
	NoApproval  bool   `json:"no_approval"`
	Drifted     bool   `json:"drifted"`
	RunnerSafe  *bool  `json:"runner_safe,omitempty"`
}

type extServerView struct {
	Name       string        `json:"name"`
	URL        string        `json:"url"`
	Network    string        `json:"network"`
	Enabled    bool          `json:"enabled"`
	TimeoutSec int           `json:"timeout_sec"`
	TokenSet   bool          `json:"token_set"`
	State      string        `json:"state"`
	Protocol   string        `json:"protocol,omitempty"`
	Warning    string        `json:"warning,omitempty"`
	Tools      []extToolView `json:"tools"`
}

var (
	errExtMCPOff      = errors.New("external MCP is off")
	errExtMCPNotFound = errors.New("external MCP server not found")
	errExtMCPInvalid  = errors.New("invalid external MCP server")
	errExtMCPUpstream = errors.New("external MCP server error")
)

type extMCPProvider interface {
	Mode() extMCPMode
	ToolDefs() []extToolDef
	Lookup(exported string) (extToolDef, extToolState)
	Call(ctx context.Context, exported string, args map[string]any) (extCallResult, error)
	List() []extServerView
	Upsert(ctx context.Context, in extServerInput) (extServerView, error)
	Remove(ctx context.Context, name string) error
	Refresh(ctx context.Context, name string) (extServerView, error)
	Pin(ctx context.Context, name string, pins []extPinInput) (extServerView, error)
}

type noExtMCP struct{}

func (noExtMCP) Mode() extMCPMode                         { return extMCPOff }
func (noExtMCP) ToolDefs() []extToolDef                   { return nil }
func (noExtMCP) Lookup(string) (extToolDef, extToolState) { return extToolDef{}, extToolUnknown }
func (noExtMCP) Call(context.Context, string, map[string]any) (extCallResult, error) {
	return extCallResult{}, errExtMCPOff
}
func (noExtMCP) List() []extServerView { return nil }
func (noExtMCP) Upsert(context.Context, extServerInput) (extServerView, error) {
	return extServerView{}, errExtMCPOff
}
func (noExtMCP) Remove(context.Context, string) error { return errExtMCPOff }
func (noExtMCP) Refresh(context.Context, string) (extServerView, error) {
	return extServerView{}, errExtMCPOff
}
func (noExtMCP) Pin(context.Context, string, []extPinInput) (extServerView, error) {
	return extServerView{}, errExtMCPOff
}

// extMCP is read through a mutex-free swap at start only (set once before serving).
var extMCP extMCPProvider = noExtMCP{}

// extMCPConfigure is replaced by the implementation's init(); main calls it once at start.
var extMCPConfigure = func(mode extMCPMode, tiinyHost string) error { return nil }
