package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var (
	webuiScriptBlockPattern = regexp.MustCompile(`(?s)<script\b[^>]*>(.*?)</script>`)
	// An event-handler attribute inside a start tag, e.g. <button onclick="…">.
	webuiHandlerAttrPattern = regexp.MustCompile(`(?i)<[a-z][^<>]*\son[a-z]+\s*=`)
	// The same thing written into markup that a script builds as a string.
	webuiHandlerInScriptPattern = regexp.MustCompile("(?i)[\\s\"'`]on[a-z]+\\s*=\\s*\\\\?[\"'`]")
)

func servedWebUIWithPolicy(t *testing.T, path string) (page string, directives map[string]string) {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, rec.Code)
	}
	directives = map[string]string{}
	for _, directive := range strings.Split(rec.Header().Get("Content-Security-Policy"), ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(directive), " ")
		directives[name] = value
	}
	return rec.Body.String(), directives
}

// Finding 10: script-src lists the hash of every inline script block and no
// longer allows arbitrary inline script.
func TestWebUIPolicyAllowsOnlyTheHashedInlineScripts(t *testing.T) {
	for _, path := range []string{"/", "/ui"} {
		page, directives := servedWebUIWithPolicy(t, path)
		scriptSrc := directives["script-src"]
		if scriptSrc == "" {
			t.Fatalf("%s: no script-src directive in %v", path, directives)
		}
		for _, unsafe := range []string{"'unsafe-inline'", "'unsafe-eval'", "'unsafe-hashes'", "*", "data:", "http:", "https:"} {
			for _, source := range strings.Fields(scriptSrc) {
				if source == unsafe {
					t.Errorf("%s: script-src contains %s: %s", path, unsafe, scriptSrc)
				}
			}
		}
		blocks := webuiScriptBlockPattern.FindAllStringSubmatch(page, -1)
		if len(blocks) < 3 {
			t.Fatalf("%s: only %d inline script blocks found", path, len(blocks))
		}
		for index, block := range blocks {
			sum := sha256.Sum256([]byte(block[1]))
			source := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
			if !strings.Contains(" "+scriptSrc+" ", " "+source+" ") {
				t.Errorf("%s: script-src lacks the hash %s of inline script block %d", path, source, index)
			}
		}
		if got := len(strings.Fields(scriptSrc)); got != len(blocks)+1 {
			t.Errorf("%s: script-src has %d sources, want 'self' and %d hashes: %s", path, got, len(blocks), scriptSrc)
		}
		for name, want := range map[string]string{"default-src": "'self'", "object-src": "'none'", "base-uri": "'none'", "frame-ancestors": "'none'"} {
			if directives[name] != want {
				t.Errorf("%s: %s = %q, want %q", path, name, directives[name], want)
			}
		}
	}
}

// With 'unsafe-inline' gone an inline handler would silently stop working,
// so the page must not contain any.
func TestWebUIHasNoInlineEventHandlers(t *testing.T) {
	page := servedWebUI(t)
	markup := webuiScriptBlockPattern.ReplaceAllString(page, "")
	for _, found := range webuiHandlerAttrPattern.FindAllString(markup, -1) {
		t.Errorf("inline event-handler attribute: %s", found)
	}
	for _, block := range webuiScriptBlockPattern.FindAllStringSubmatch(page, -1) {
		for _, found := range webuiHandlerInScriptPattern.FindAllString(block[1], -1) {
			t.Errorf("script builds an inline event-handler attribute: %q", found)
		}
		for _, sink := range []string{"setAttribute('on", `setAttribute("on`, "javascript:", "eval(", "new Function("} {
			if strings.Contains(block[1], sink) {
				t.Errorf("script uses %q, which the policy forbids", sink)
			}
		}
	}
	if strings.Contains(markup, "javascript:") {
		t.Error("markup contains a javascript: URL")
	}
}

// Every data-action in the markup must have a registered handler, otherwise
// the control is dead.
func TestWebUIActionsAreRegistered(t *testing.T) {
	page := servedWebUI(t)
	start := strings.Index(page, "const ACTIONS = Object.create(null);")
	end := strings.Index(page, "// End of the action registry.")
	if start < 0 || end < start {
		t.Fatal("action registry not found")
	}
	registry := page[start:end]
	markup := webuiScriptBlockPattern.ReplaceAllString(page, "")
	actions := regexp.MustCompile(` data-action="([A-Za-z]+)"`).FindAllStringSubmatch(markup, -1)
	if len(actions) < 110 {
		t.Fatalf("only %d data-action controls found", len(actions))
	}
	for _, action := range actions {
		if !regexp.MustCompile(`[\s\[,]` + action[1] + `[,:\]\s]`).MatchString(registry) {
			t.Errorf("data-action %q has no handler in the registry", action[1])
		}
	}
	for _, marker := range []string{
		"const el = ev.target.closest('[data-action]');",
		"themeSel.addEventListener('change', ",
		"document.getElementById('cfgClient').addEventListener('change', ",
		"document.getElementById('cfgModel').addEventListener('change', ",
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
}

func TestInlineScriptHashes(t *testing.T) {
	page := []byte("<html><script>a()</script><p>x</p><script id=\"b\">\r\nb()\r\n</script><script src=\"/x.js\"></script></html>")
	want := []string{}
	for _, text := range []string{"a()", "\nb()\n"} {
		sum := sha256.Sum256([]byte(text))
		want = append(want, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	got := inlineScriptHashes(page)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("inlineScriptHashes = %v, want %v", got, want)
	}
}

// The text-to-speech player gets its audio as a blob: URL. Without a
// media-src directive the browser falls back to default-src 'self' and
// refuses to play it.
func TestWebUIPolicyAllowsTheGeneratedSpeechPlayer(t *testing.T) {
	page, directives := servedWebUIWithPolicy(t, "/")
	if !strings.Contains(page, "const url = URL.createObjectURL(blob);") || !strings.Contains(page, "au.src = url;") {
		t.Fatal("the speech player no longer uses a blob: URL; adjust this test and the policy together")
	}
	if directives["media-src"] != "'self' blob:" {
		t.Errorf("media-src = %q, want 'self' blob:", directives["media-src"])
	}
}
