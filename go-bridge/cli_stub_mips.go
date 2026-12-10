//go:build mips || mipsle

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// The router build leaves out the code that only runs on a PC: the --cli
// client, the Claude Code local-mode hook and the local PC tools. Their
// code pages would only cost page cache on the 24.9 MB router.

var errPCOnlyOnRouter = errors.New("not available on the router; run tiiny-bridge on a PC for this")

// runRemoteCLI on the router: the --cli client is a PC tool.
func runRemoteCLI(baseURL, token string, args []string) int {
	fmt.Fprintln(os.Stderr, "--cli is not available on the router; run it on a PC")
	return 2
}

// runLocalAgentTask on the router: the local agent loop reads PC files.
func runLocalAgentTask(ctx context.Context, baseURL, token, root, sessionID, prompt string) (localAgentResult, error) {
	return localAgentResult{}, errPCOnlyOnRouter
}

// persistLocalHookAnswer on the router: never reached, since
// runLocalAgentTask always fails there.
func persistLocalHookAnswer(root, answer string) (string, error) {
	return "", errPCOnlyOnRouter
}
