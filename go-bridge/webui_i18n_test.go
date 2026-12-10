package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var (
	webuiI18nAttrPattern = regexp.MustCompile(`data-i18n(-attr)?="([^"]*)"`)
	webuiTCallPattern    = regexp.MustCompile(`\bt\('(webui\.[a-z0-9_.]+)'`)
	// The loader refuses every attribute that is not on this list.
	webuiTranslatableAttrs = map[string]bool{"placeholder": true, "title": true, "aria-label": true}
)

// webuiTagAround returns the start tag that contains offset and the text
// between that tag and the next one. Attribute values may contain ">" (for
// example "() => f()"), so the tag end is searched outside quotes.
func webuiTagAround(page string, offset int) (tag, text string) {
	start := strings.LastIndex(page[:offset], "<")
	end, inQuotes := offset, false
	for ; end < len(page); end++ {
		if page[end] == '"' {
			inQuotes = !inQuotes
		}
		if page[end] == '>' && !inQuotes {
			break
		}
	}
	rest := page[end+1:]
	return page[start : end+1], rest[:strings.Index(rest, "<")]
}

func webuiAttrValue(tag, name string) (string, bool) {
	match := regexp.MustCompile(` ` + regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(tag)
	if match == nil {
		return "", false
	}
	return html.UnescapeString(match[1]), true
}

func TestWebUIServesLanguageLoaderAndSelector(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("WebUI status = %d", rec.Code)
	}
	page := rec.Body.String()
	markers := []string{
		`<script id="i18nLoader">`,
		`<select id="langSel"`,
		`<label for="langSel"`,
		`<title data-i18n="webui.title">`,
		`function t(key, params, fallback)`,
		`fetch('/i18n')`,
	}
	for _, marker := range markers {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI is missing %q", marker)
		}
	}
}

func TestWebUILoaderNeverWritesHTML(t *testing.T) {
	page := string(webUIHTML)
	start := strings.Index(page, `<script id="i18nLoader">`)
	if start < 0 {
		t.Fatal("loader script not found")
	}
	loader := page[start:]
	loader = loader[:strings.Index(loader, "</script>")]
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "http://", "https://"} {
		if strings.Contains(loader, sink) {
			t.Errorf("the i18n loader must not use %q", sink)
		}
	}
	for _, needed := range []string{"el.textContent = t(key)", "el.setAttribute(attr, t(key))", "I18N_ATTRS.includes(attr)", "documentElement.dir"} {
		if !strings.Contains(loader, needed) {
			t.Errorf("the i18n loader no longer contains %q", needed)
		}
	}
	for attr := range webuiTranslatableAttrs {
		if !strings.Contains(loader, "'"+attr+"'") {
			t.Errorf("loader attribute allow-list lacks %q", attr)
		}
	}
}

// Every key used in webui.html must exist in en.json, and the inline English
// fallback must be the same text, so the page reads the same with and without
// the catalog.
func TestWebUIKeysExistAndMatchInlineEnglish(t *testing.T) {
	page := string(webUIHTML)
	english, _ := i18n.merged(i18nBaseLang)
	used := map[string]bool{}
	for _, loc := range webuiI18nAttrPattern.FindAllStringSubmatchIndex(page, -1) {
		isAttrList := loc[2] >= 0
		value := page[loc[4]:loc[5]]
		tag, text := webuiTagAround(page, loc[0])
		if !isAttrList {
			used[value] = true
			want, known := english[value]
			if !known {
				t.Errorf("data-i18n key %q is not in en.json", value)
			} else if got := html.UnescapeString(text); got != want {
				t.Errorf("inline text of %q is %q, en.json says %q", value, got, want)
			}
			continue
		}
		for _, pair := range strings.Split(value, ";") {
			attr, key, ok := strings.Cut(pair, ":")
			if !ok || !webuiTranslatableAttrs[attr] {
				t.Errorf("data-i18n-attr entry %q is not <placeholder|title|aria-label>:<key>", pair)
				continue
			}
			used[key] = true
			want, known := english[key]
			if !known {
				t.Errorf("data-i18n-attr key %q is not in en.json", key)
			} else if got, present := webuiAttrValue(tag, attr); !present || got != want {
				t.Errorf("inline %s of %q is %q, en.json says %q", attr, key, got, want)
			}
		}
	}
	for _, match := range webuiTCallPattern.FindAllStringSubmatch(page, -1) {
		used[match[1]] = true
		if _, known := english[match[1]]; !known {
			t.Errorf("t('%s') is not in en.json", match[1])
		}
	}
	if len(used) < 100 {
		t.Errorf("only %d WebUI keys found; the static shell should be converted", len(used))
	}
	for key := range english {
		if strings.HasPrefix(key, "webui.") && !used[key] {
			t.Errorf("en.json key %q is not used in webui.html", key)
		}
	}
}

func TestWebUIStaticShellIsTranslatable(t *testing.T) {
	page := string(webUIHTML)
	for _, tab := range []string{"overview", "auth", "models", "chat", "ocr", "network", "telegram", "agents", "firmware", "features"} {
		if !strings.Contains(page, `data-i18n="webui.tab.`+tab+`" data-action="showTab" data-arg="`+tab+`"`) {
			t.Errorf("tab %q has no data-i18n key", tab)
		}
	}
	untranslated := regexp.MustCompile(`<h2>`).FindAllStringIndex(page, -1)
	if len(untranslated) != 0 {
		t.Errorf("%d section headings have no data-i18n key", len(untranslated))
	}
}
