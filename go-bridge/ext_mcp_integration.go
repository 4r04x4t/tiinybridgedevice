package main

import (
	"flag"
	"log"
)

// registerExtMCPFlag adds --ext-mcp, whose default comes from TIINY_EXT_MCP.
// The value is checked by newBridge, so a typo stops the start.
func registerExtMCPFlag(fs *flag.FlagSet, cfg *Config) {
	fs.StringVar(&cfg.ExtMCP, "ext-mcp", envOr("TIINY_EXT_MCP", "off"),
		"External MCP servers re-exported on /mcp as ext_<server>__<tool>: off | lan | public | all")
}

// startExtMCP loads the external MCP registry once at start. A failure only
// leaves the feature off; the message carries no token.
func (b *Bridge) startExtMCP() {
	mode, err := parseExtMCPMode(b.cfg.ExtMCP)
	if err != nil {
		mode = extMCPOff
	}
	tiinyHost := ""
	if b.deviceURL != nil {
		tiinyHost = b.deviceURL.Hostname()
	}
	if err := extMCPConfigure(mode, tiinyHost); err != nil {
		log.Printf("[ext-mcp] external MCP servers stay off: %v", err)
	}
}
