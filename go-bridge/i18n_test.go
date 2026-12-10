package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

func testCatalog(files map[string]string) *i18nCatalog {
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return newI18nCatalog(fsys, ".")
}

func TestNormalizeLang(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"hu", "hu", true},
		{"hu-HU", "hu", true},
		{"HU", "hu", true},
		{"hu_HU", "hu", true},
		{" en-us ", "en", true},
		{"zh-Hant-TW", "zh", true},
		{"fil", "fil", true},
		{"es-419", "es", true},
		{"", "", false},
		{"h", "", false},
		{"hung", "", false},
		{"h1", "", false},
		{"hu-", "", false},
		{"-hu", "", false},
		{"hu--HU", "", false},
		{"hu-!!", "", false},
		{"hu-../../x", "", false},
		{"../en", "", false},
		{"*", "", false},
		{"hü", "", false},
		{"en-a-b-c-d", "", false},
		{"en-toolongsubtag", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeLang(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("normalizeLang(%q) = %q, %v; want %q, %v", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestI18nFallbackOrderAndPlaceholders(t *testing.T) {
	catalog := testCatalog(map[string]string{
		"en.json": `{"a.one":"one en","a.two":"two en {x}","a.order":"{first} then {second}"}`,
		"hu.json": `{"a.one":"one hu","a.order":"{second} then {first}","a.unknown":"dropped"}`,
	})
	cases := []struct {
		name string
		lang string
		key  string
		args []string
		want string
	}{
		{"translation wins", "hu", "a.one", nil, "one hu"},
		{"missing key falls back to English", "hu", "a.two", []string{"x", "1"}, "two en 1"},
		{"unknown key falls back to the key", "hu", "a.missing", nil, "a.missing"},
		{"key outside the base is not served", "hu", "a.unknown", nil, "a.unknown"},
		{"unknown language falls back to English", "zz", "a.one", nil, "one en"},
		{"malformed language falls back to English", "../hu", "a.one", nil, "one en"},
		{"a translation may reorder placeholders", "hu", "a.order", []string{"first", "A", "second", "B"}, "B then A"},
		{"substitution is a single pass", "en", "a.order", []string{"first", "{second}", "second", "B"}, "{second} then B"},
		{"an odd trailing argument is ignored", "en", "a.two", []string{"x", "1", "y"}, "two en 1"},
		{"a placeholder without a value stays", "en", "a.two", nil, "two en {x}"},
	}
	for _, tc := range cases {
		if got := catalog.tr(tc.lang, tc.key, tc.args...); got != tc.want {
			t.Errorf("%s: tr(%q, %q) = %q, want %q", tc.name, tc.lang, tc.key, got, tc.want)
		}
	}
}

func TestI18nCacheKeepsAtMostFourLocales(t *testing.T) {
	files := map[string]string{"en.json": `{"k.v":"en"}`}
	var langs []string
	for _, first := range "abcde" {
		for _, second := range "xy" {
			lang := string(first) + string(second)
			langs = append(langs, lang)
			files[lang+".json"] = fmt.Sprintf(`{"k.v":%q}`, lang)
		}
	}
	catalog := testCatalog(files)
	for _, lang := range langs {
		if got := catalog.tr(lang, "k.v"); got != lang {
			t.Fatalf("tr(%q) = %q", lang, got)
		}
		if len(catalog.cache) > i18nMaxCachedLocales || len(catalog.recent) != len(catalog.cache) {
			t.Fatalf("after %q: cache=%d recent=%d, limit %d", lang, len(catalog.cache), len(catalog.recent), i18nMaxCachedLocales)
		}
	}
	for _, unknown := range []string{"zz", "qq", "../en", ""} {
		catalog.tr(unknown, "k.v")
	}
	if len(catalog.cache) != i18nMaxCachedLocales {
		t.Fatalf("cache holds %d locales, want %d", len(catalog.cache), i18nMaxCachedLocales)
	}
	// The four most recent are dx dy ex ey. Using dx makes dy the oldest.
	catalog.tr("dx", "k.v")
	catalog.tr("ax", "k.v")
	if _, cached := catalog.cache["dx"]; !cached {
		t.Fatalf("recently used locale was evicted: %v", catalog.recent)
	}
	if _, cached := catalog.cache["dy"]; cached {
		t.Fatalf("least recently used locale was kept: %v", catalog.recent)
	}
}

func TestI18nUnusableLocaleFallsBackToEnglish(t *testing.T) {
	catalog := testCatalog(map[string]string{
		"en.json": `{"k.v":"en"}`,
		"aa.json": `{"k.v": not json`,
		"bb.json": `{"k.v":"` + strings.Repeat("x", i18nMaxLocaleBytes) + `"}`,
		"cc.json": `{"k.v":{"nested":"object"}}`,
	})
	for _, lang := range []string{"aa", "bb", "cc"} {
		if got := catalog.tr(lang, "k.v"); got != "en" {
			t.Errorf("tr(%q) = %q, want the English text", lang, got)
		}
	}
}

func TestI18nAvailableLanguages(t *testing.T) {
	catalog := testCatalog(map[string]string{
		"hu.json":        `{}`,
		"en.json":        `{}`,
		"de.json":        `{}`,
		"README.md":      `notes`,
		"x1.json":        `{}`,
		"HU.json":        `{}`,
		"hu-HU.json":     `{}`,
		"toolong.json":   `{}`,
		"nested/fr.json": `{}`,
	})
	if got, want := catalog.available(), []string{"en", "de", "hu"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("available() = %v, want %v", got, want)
	}
}

func TestI18nLanguageSelection(t *testing.T) {
	catalog := testCatalog(map[string]string{"en.json": `{}`, "hu.json": `{}`, "de.json": `{}`})
	cases := []struct {
		name       string
		defaultRaw string
		accept     string
		telegram   string
		wantHTTP   string
		wantTG     string
	}{
		{"nothing given", "", "", "", "en", "en"},
		{"exact match", "", "hu", "hu", "hu", "hu"},
		{"region is ignored", "", "hu-HU,hu;q=0.9,en;q=0.8", "hu-HU", "hu", "hu"},
		{"quality decides, not order", "", "en;q=0.5, de;q=0.9", "DE", "de", "de"},
		{"unavailable languages are skipped", "", "fr-FR, ja;q=0.9, de;q=0.1", "fr", "de", "en"},
		{"q=0 means not acceptable", "", "hu;q=0, de", "", "de", "en"},
		{"garbage falls back to the default", "hu", "*, ;q=x, !!", "klingon", "hu", "hu"},
		{"unknown falls back to the default", "de", "fr", "pt-br", "de", "de"},
	}
	for _, tc := range cases {
		if _, ok := catalog.setDefault(tc.defaultRaw); !ok {
			t.Fatalf("%s: setDefault(%q) was rejected", tc.name, tc.defaultRaw)
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Language", tc.accept)
		if got := catalog.langForRequest(req); got != tc.wantHTTP {
			t.Errorf("%s: langForRequest = %q, want %q", tc.name, got, tc.wantHTTP)
		}
		if got := catalog.langForTelegram(tc.telegram); got != tc.wantTG {
			t.Errorf("%s: langForTelegram = %q, want %q", tc.name, got, tc.wantTG)
		}
	}
}

func TestParseAcceptLanguageIsBounded(t *testing.T) {
	header := strings.Repeat("fr,", 5000) + "hu"
	if got := len(parseAcceptLanguage(header)); got != i18nMaxAcceptLangs {
		t.Fatalf("parsed %d ranges, want the first %d only", got, i18nMaxAcceptLangs)
	}
}

func TestI18nSetDefault(t *testing.T) {
	catalog := testCatalog(map[string]string{"en.json": `{}`, "hu.json": `{}`})
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "en", true},
		{"en", "en", true},
		{"hu", "hu", true},
		{"HU_hu", "hu", true},
		{"de", "en", false},
		{"not a language", "en", false},
	}
	for _, tc := range cases {
		got, ok := catalog.setDefault(tc.raw)
		if got != tc.want || ok != tc.ok || catalog.defaultLanguage() != tc.want {
			t.Errorf("setDefault(%q) = %q, %v (default now %q); want %q, %v",
				tc.raw, got, ok, catalog.defaultLanguage(), tc.want, tc.ok)
		}
	}
}

func assertI18nError(t *testing.T, label string, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	assertOpenAIErrorShape(t, rec)
	if rec.Code != wantStatus || !strings.Contains(rec.Body.String(), `"code":"`+wantCode+`"`) {
		t.Fatalf("%s: status=%d body=%s; want %d with error code %q", label, rec.Code, rec.Body.String(), wantStatus, wantCode)
	}
}

func TestI18nEndpoints(t *testing.T) {
	catalog := testCatalog(map[string]string{
		"en.json": `{"a.one":"one en","a.two":"two en"}`,
		"hu.json": `{"a.one":"one hu","a.extra":"dropped"}`,
	})
	if _, ok := catalog.setDefault("hu"); !ok {
		t.Fatal("setDefault(hu) was rejected")
	}
	serve := func(method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		catalog.serveHTTP(rec, httptest.NewRequest(method, target, nil))
		return rec
	}

	index := serve(http.MethodGet, "/i18n")
	var listing struct {
		Default   string   `json:"default"`
		Languages []string `json:"languages"`
	}
	if err := json.Unmarshal(index.Body.Bytes(), &listing); err != nil || index.Code != http.StatusOK {
		t.Fatalf("index = %d %s (%v)", index.Code, index.Body.String(), err)
	}
	if listing.Default != "hu" || !reflect.DeepEqual(listing.Languages, []string{"en", "hu"}) {
		t.Fatalf("index = %+v", listing)
	}

	merged := map[string]map[string]string{
		"/i18n/en.json":    {"a.one": "one en", "a.two": "two en"},
		"/i18n/hu.json":    {"a.one": "one hu", "a.two": "two en"},
		"/i18n/hu-HU.json": {"a.one": "one hu", "a.two": "two en"},
	}
	for target, want := range merged {
		rec := serve(http.MethodGet, target)
		var got map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s = %d %s (%v)", target, rec.Code, rec.Body.String(), err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", target, got, want)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != i18nCacheControl {
			t.Errorf("%s Cache-Control = %q", target, cc)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%s Content-Type = %q", target, ct)
		}
	}

	notFound := []string{
		"/i18n/zz.json", "/i18n/h1.json", "/i18n/hu", "/i18n/", "/i18n/.json", "/i18n/hu.json/x",
		"/i18n/hu.txt", "/i18n/hu-.json", "/i18n/../en.json", "/i18n/hungarian.json",
	}
	for _, target := range notFound {
		assertI18nError(t, target, serve(http.MethodGet, target), http.StatusNotFound, "language_not_found")
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead} {
		for _, target := range []string{"/i18n", "/i18n/hu.json"} {
			rec := serve(method, target)
			assertI18nError(t, method+" "+target, rec, http.StatusMethodNotAllowed, "method_not_allowed")
			if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
				t.Errorf("%s %s Allow = %q", method, target, allow)
			}
		}
	}
}

func TestI18nRoutesArePublicOnTheBridge(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "bridge-secret-for-test"})
	serve := func(method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
		return rec
	}
	index := serve(http.MethodGet, "/i18n")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), `"default":"en"`) {
		t.Fatalf("GET /i18n without a token = %d %s", index.Code, index.Body.String())
	}
	english := serve(http.MethodGet, "/i18n/en.json")
	var texts map[string]string
	if err := json.Unmarshal(english.Body.Bytes(), &texts); err != nil || english.Code != http.StatusOK {
		t.Fatalf("GET /i18n/en.json = %d (%v)", english.Code, err)
	}
	base, _ := i18n.merged(i18nBaseLang)
	if !reflect.DeepEqual(texts, base) {
		t.Fatalf("served English catalog differs from the embedded one")
	}
	assertI18nError(t, "unknown language", serve(http.MethodGet, "/i18n/zz.json"), http.StatusNotFound, "language_not_found")
	assertI18nError(t, "POST", serve(http.MethodPost, "/i18n"), http.StatusMethodNotAllowed, "method_not_allowed")
}

func TestDefaultLanguageFlag(t *testing.T) {
	t.Cleanup(func() { i18n.setDefault("") })
	cases := []struct {
		flag     string
		want     string
		wantLogs int
	}{
		{"", "en", 0},
		{"en", "en", 0},
		{"EN-us", "en", 0},
		{"hu", "hu", 0},
		{"HU_hu", "hu", 0},
		{"zz", "en", 1},
		{"not-a-language", "en", 1},
	}
	for _, tc := range cases {
		var logs bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&logs)
		bridge := newRouteTestBridge(t, Config{Lang: tc.flag})
		log.SetOutput(previous)

		if got := strings.Count(logs.String(), "[i18n] unknown language"); got != tc.wantLogs {
			t.Errorf("--lang %q logged %d fallback lines, want %d: %s", tc.flag, got, tc.wantLogs, logs.String())
		}
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/i18n", nil))
		if want := fmt.Sprintf(`"default":%q`, tc.want); !strings.Contains(rec.Body.String(), want) {
			t.Errorf("--lang %q: /i18n = %s, want %s", tc.flag, rec.Body.String(), want)
		}
	}
}

var (
	localeKeyPattern         = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z0-9_]+)+$`)
	localePlaceholderPattern = regexp.MustCompile(`\{[a-z][a-z0-9_]*\}`)
)

func localePlaceholders(text string) []string {
	seen := map[string]bool{}
	for _, name := range localePlaceholderPattern.FindAllString(text, -1) {
		seen[name] = true
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// duplicateLocaleKeys reports keys that appear twice in a flat JSON object;
// encoding/json would silently keep the last one.
func duplicateLocaleKeys(raw []byte) []string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var duplicates []string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return duplicates
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return duplicates
		}
		name, _ := key.(string)
		if seen[name] {
			duplicates = append(duplicates, name)
		}
		seen[name] = true
	}
	return duplicates
}

// loadLocaleForCheck parses one locale file and reports per-file problems.
func loadLocaleForCheck(fsys fs.FS, dir, name string) (map[string]string, []string) {
	raw, err := fs.ReadFile(fsys, strings.TrimPrefix(dir+"/"+name, "./"))
	if err != nil {
		return nil, []string{name + ": " + err.Error()}
	}
	var problems []string
	if len(raw) > i18nMaxLocaleBytes {
		problems = append(problems, fmt.Sprintf("%s: %d bytes, limit is %d", name, len(raw), i18nMaxLocaleBytes))
	}
	var texts map[string]string
	if err := json.Unmarshal(raw, &texts); err != nil {
		return nil, append(problems, name+": not a flat JSON object of strings: "+err.Error())
	}
	for _, key := range duplicateLocaleKeys(raw) {
		problems = append(problems, fmt.Sprintf("%s: duplicate key %q", name, key))
	}
	for key, text := range texts {
		if !localeKeyPattern.MatchString(key) {
			problems = append(problems, fmt.Sprintf("%s: key %q is not a lower-case dotted name", name, key))
		}
		if strings.ContainsAny(text, "<>") {
			problems = append(problems, fmt.Sprintf("%s: %q contains < or >", name, key))
		}
		if strings.TrimSpace(text) == "" {
			problems = append(problems, fmt.Sprintf("%s: %q is empty", name, key))
		}
	}
	return texts, problems
}

// localeProblems checks every locale file against the rules in
// docs/TRANSLATING.md and returns one line per violation.
func localeProblems(fsys fs.FS, dir string) []string {
	base, problems := loadLocaleForCheck(fsys, dir, i18nBaseLang+".json")
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, entry := range entries {
		name := entry.Name()
		lang := strings.TrimSuffix(name, ".json")
		if entry.IsDir() || lang == name || lang == i18nBaseLang {
			continue
		}
		if normalized, ok := normalizeLang(lang); !ok || normalized != lang {
			problems = append(problems, name+": file name is not a lower-case language tag")
		}
		texts, fileProblems := loadLocaleForCheck(fsys, dir, name)
		problems = append(problems, fileProblems...)
		for key, text := range texts {
			english, known := base[key]
			if !known {
				problems = append(problems, fmt.Sprintf("%s: key %q does not exist in en.json", name, key))
				continue
			}
			if got, want := localePlaceholders(text), localePlaceholders(english); !reflect.DeepEqual(got, want) {
				problems = append(problems, fmt.Sprintf("%s: %q has placeholders %v, English has %v", name, key, got, want))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

func TestEmbeddedLocaleFilesFollowTheRules(t *testing.T) {
	for _, problem := range localeProblems(embeddedLocales, "locales") {
		t.Error(problem)
	}
}

func TestLocaleRulesCatchViolations(t *testing.T) {
	big := strings.Repeat("x", i18nMaxLocaleBytes)
	cases := []struct {
		name string
		file string
		body string
		want string
	}{
		{"key missing from English", "hu.json", `{"a.other":"x"}`, `does not exist in en.json`},
		{"placeholder dropped", "hu.json", `{"a.two":"no placeholder"}`, `has placeholders []`},
		{"placeholder renamed", "hu.json", `{"a.two":"{modell}"}`, `has placeholders [{modell}]`},
		{"placeholder added", "hu.json", `{"a.one":"{model}"}`, `has placeholders [{model}]`},
		{"markup", "hu.json", `{"a.one":"<b>bold</b>"}`, `contains < or >`},
		{"too large", "hu.json", `{"a.one":"` + big + `"}`, `limit is 65536`},
		{"empty value", "hu.json", `{"a.one":" "}`, `is empty`},
		{"duplicate key", "hu.json", `{"a.one":"x","a.one":"y"}`, `duplicate key "a.one"`},
		{"nested value", "hu.json", `{"a.one":{"x":"y"}}`, `not a flat JSON object`},
		{"bad file name", "Hungarian.json", `{"a.one":"x"}`, `file name is not a lower-case language tag`},
		{"bad key in English", "en.json", `{"A.One":"x","a.two":"{model}"}`, `not a lower-case dotted name`},
	}
	for _, tc := range cases {
		files := fstest.MapFS{
			"en.json": &fstest.MapFile{Data: []byte(`{"a.one":"one","a.two":"two {model}"}`)},
		}
		files[tc.file] = &fstest.MapFile{Data: []byte(tc.body)}
		problems := strings.Join(localeProblems(files, "."), "\n")
		if !strings.Contains(problems, tc.want) {
			t.Errorf("%s: problems = %q, want one containing %q", tc.name, problems, tc.want)
		}
	}
	clean := fstest.MapFS{
		"en.json": &fstest.MapFile{Data: []byte(`{"a.one":"one","a.two":"two {model} {error}"}`)},
		"hu.json": &fstest.MapFile{Data: []byte(`{"a.two":"{error} / {model}"}`)},
	}
	if problems := localeProblems(clean, "."); len(problems) != 0 {
		t.Errorf("clean fixture reported problems: %v", problems)
	}
}
