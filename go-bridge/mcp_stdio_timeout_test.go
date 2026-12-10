package main

import (
	"testing"
	"time"
)

// A PC runner command reached through Claude Code's stdio proxy must not be
// cut by the proxy before the bridge's own external tool timeout ends.
func TestStdioProxyOutlastsTheLongestExternalToolCall(t *testing.T) {
	if mcpStdioProxyTimeout <= time.Duration(extTimeoutMax)*time.Second {
		t.Fatalf("stdio proxy timeout %s is not longer than the external tool limit %ds", mcpStdioProxyTimeout, extTimeoutMax)
	}
}
