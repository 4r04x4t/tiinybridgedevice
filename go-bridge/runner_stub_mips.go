//go:build mips || mipsle

package main

import (
	"fmt"
	"os"
)

// runRunnerCLI on the router: the PC runner is not built into the MIPS
// binary, so the router never runs commands for a client.
func runRunnerCLI(args []string) int {
	fmt.Fprintln(os.Stderr, "runner is not available on the router")
	return 2
}
