package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var goMemLimitSetting = regexp.MustCompile(`GOMEMLIMIT=(\d+MiB)`)

// Documents that state the current Go memory limit name the value the
// OpenWrt init script sets.
func TestDocsNameTheInitScriptGoMemoryLimit(t *testing.T) {
	script, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	shipped := goMemLimitSetting.FindStringSubmatch(string(script))
	if shipped == nil {
		t.Fatal("the init script sets no GOMEMLIMIT")
	}
	for _, path := range []string{"webui-guidance.md", "../docs/tasks/LIVE-CHECKS.md"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range goMemLimitSetting.FindAllStringSubmatch(string(raw), -1) {
			if match[1] != shipped[1] {
				t.Errorf("%s names GOMEMLIMIT=%s; the init script sets %s", path, match[1], shipped[1])
			}
		}
	}
}

// VmRSS includes the file-backed pages of the binary (about 9 MB), so the
// on-device check compares the anonymous memory (RssAnon) with the limit.
func TestLiveCheckComparesAnonymousMemoryWithTheGoMemoryLimit(t *testing.T) {
	raw, err := os.ReadFile("../docs/tasks/LIVE-CHECKS.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "`VmRSS` stays below the `GOMEMLIMIT`") {
		t.Error("LIVE-CHECKS.md still compares VmRSS with GOMEMLIMIT")
	}
	if !strings.Contains(text, "`RssAnon` stays below the `GOMEMLIMIT`") {
		t.Error("LIVE-CHECKS.md does not compare RssAnon with GOMEMLIMIT")
	}
}
