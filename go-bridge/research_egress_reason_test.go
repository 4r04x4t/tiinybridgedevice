package main

import (
	"strings"
	"testing"
)

// assertHeaderReason checks that a job kept off the web by an explicit
// X-EGRESS: local names the header, not the route mode, as the reason.
func assertHeaderReason(t *testing.T, job ResearchJob) {
	t.Helper()
	if len(job.ToolsUnavailable) != 1 || job.ToolsUnavailable[0].Tool != "web_search" {
		t.Fatalf("job does not list web_search as unavailable: %+v", job.ToolsUnavailable)
	}
	reason := job.ToolsUnavailable[0].Reason
	if reason == toolReasonCallerLocal || !strings.Contains(reason, "X-EGRESS: local") {
		t.Fatalf("reason %q does not name the X-EGRESS: local header", reason)
	}
}

// With an explicit X-EGRESS: local the reason names the header: telling a
// caller already in auto or cloud mode to change its route mode misleads.
func TestResearchLocalHeaderReasonNamesTheHeader(t *testing.T) {
	for _, mode := range []string{routeModeAuto, routeModeCloud} {
		t.Run(mode, func(t *testing.T) {
			bridge, _ := newResearchEgressBridge(t, Config{})
			setTestRouteMode(t, bridge, clientNameAdmin, mode)

			job := postResearchAs(t, bridge, "reason topic in "+mode, "local")

			assertHeaderReason(t, job)
		})
	}
}

// A cloud client limited by X-EGRESS: local gets an error that names the
// header and the client whose route mode is cloud.
func TestResearchCloudRefusalNamesTheClient(t *testing.T) {
	bridge, fakes := newResearchEgressBridge(t, Config{})
	setTestRouteMode(t, bridge, clientNameAdmin, routeModeAuto)
	setTestRouteMode(t, bridge, "telegram", routeModeCloud)

	job := postTelegramResearchCommand(t, bridge, "refusal topic", "local")

	assertHeaderReason(t, job)
	if job.Status != "failed" || !strings.Contains(job.Error, "X-EGRESS: local") || !strings.Contains(job.Error, `"telegram"`) {
		t.Fatalf("the refusal does not name the header and the client: %+v", job)
	}
	if fakes.cloud.Load() != 0 || fakes.local.Load() != 0 {
		t.Fatalf("a refused job called a model: local=%d cloud=%d", fakes.local.Load(), fakes.cloud.Load())
	}
}
