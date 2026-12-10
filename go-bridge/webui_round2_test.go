package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// The page names itself to the bridge on every request, so its agents and
// claude-* models follow the "webui" row of the routing panel instead of
// running as an unnamed caller.
func TestWebUINamesItselfAsAClient(t *testing.T) {
	page := servedWebUI(t)
	hdrs := webuiFunction(t, page, "hdrs")
	if !strings.Contains(hdrs, "'X-Tiiny-Client': 'webui'") {
		t.Errorf("hdrs() does not send X-Tiiny-Client: webui:\n%s", hdrs)
	}
	if strings.Contains(hdrs, ": extra;") {
		t.Error("hdrs() returns the caller's headers unnamed when no token is stored")
	}
	// Every request of the page goes through hdrs(): a bare fetch would be unnamed.
	script := page[strings.Index(page, "const themeSel"):]
	for _, call := range strings.Split(script, "fetch(")[1:] {
		if len(call) > 160 {
			call = call[:160]
		}
		if !strings.Contains(call, "hdrs(") && !strings.HasPrefix(call, "path, opts)") {
			t.Errorf("fetch(%s… does not send the page headers", call)
		}
	}
}

// The routing panel lists every client the bridge returns, also one that is
// still in the default mode, and says which row this page follows.
func TestWebUIRoutingPanelShowsDefaultClients(t *testing.T) {
	page := servedWebUI(t)
	if !strings.Contains(page, `data-i18n="webui.route.webui_hint"`) {
		t.Error("the routing panel has no hint about the webui row")
	}
	row := webuiFunction(t, page, "createRouteRow")
	if !strings.Contains(row, "routeModeOf(route)") {
		t.Errorf("a route without an explicit mode is not shown as local:\n%s", row)
	}
	if !strings.Contains(webuiFunction(t, page, "routeModeOf"), "ROUTE_MODES.includes(route.mode) ? route.mode : 'local'") {
		t.Error("routeModeOf does not fall back to local")
	}
	load := webuiFunction(t, page, "loadRoutes")
	if !strings.Contains(load, "routes.forEach(route => list.appendChild(createRouteRow(route)));") {
		t.Errorf("loadRoutes does not render every returned route:\n%s", load)
	}
}

// Until a kiosk token is stored, the kiosk view sends no protected request:
// each one would be an authentication failure and the address would be
// throttled. It shows a prompt instead. The client configuration generator
// uses POST, so the kiosk view never calls it.
func TestWebUIKioskViewWaitsForItsToken(t *testing.T) {
	page := servedWebUI(t)
	if !strings.Contains(webuiFunction(t, page, "kioskLocked"), "return kioskMode && !kioskToken;") {
		t.Error("kioskLocked() does not depend on the stored kiosk token")
	}
	for name, guard := range map[string]string{
		"runRefresh":           "if (kioskLocked()) return;",
		"showTab":              "if (kioskLocked()) return;",
		"kioskTick":            "kioskLocked()",
		"loadPage":             "if (!kioskLocked()) loadHFOllamaModels();",
		"generateClientConfig": "if (kioskMode) return;",
	} {
		body := webuiFunction(t, page, name)
		at := strings.Index(body, guard)
		if at < 0 {
			t.Errorf("%s lacks the kiosk guard %q", name, guard)
			continue
		}
		for _, call := range []string{"api(", "Promise.allSettled(", "refreshAll()", "loadModels()"} {
			if first := strings.Index(body, call); first >= 0 && first < at && name != "loadPage" {
				t.Errorf("%s reaches %s before the kiosk guard", name, call)
			}
		}
	}
	prompt := regexp.MustCompile(`<p id="kioskPrompt"[^>]*>`).FindString(page)
	if !strings.Contains(prompt, " hidden") || !strings.Contains(prompt, `data-i18n="webui.kiosk.enter_token"`) {
		t.Errorf("the kiosk token prompt is missing, untranslated or shown by default: %q", prompt)
	}
	show := webuiFunction(t, page, "showKioskPrompt")
	for _, marker := range []string{"byId('kioskPrompt').hidden = !locked;", "document.querySelector('main').hidden = locked;"} {
		if !strings.Contains(show, marker) {
			t.Errorf("showKioskPrompt lacks %q", marker)
		}
	}
	if !strings.Contains(webuiFunction(t, page, "saveToken"), "loadPage();") {
		t.Error("saving the token does not load the page")
	}
	if strings.Contains(page, "\n    refreshAll();\n    loadHFOllamaModels();\n") {
		t.Error("the page still loads protected panels unconditionally at start")
	}
}

// Status lines that scripts build keep the language they were built in. A
// successful language switch therefore runs the refresh, and the first load
// waits for the language catalog.
func TestWebUILanguageSwitchRebuildsScriptTexts(t *testing.T) {
	page := servedWebUI(t)
	if !strings.Contains(webuiFunction(t, page, "i18nChanged"), "refreshAll();") {
		t.Error("i18nChanged() does not run the refresh")
	}
	start := strings.Index(page, "langSel.addEventListener('change', ")
	end := strings.Index(page, "const i18nReady = i18nInit();")
	if start < 0 || end < start {
		t.Fatal("language change handler or i18nReady not found")
	}
	handlers := page[start:end]
	applied := strings.Index(handlers, "if (!(await i18nApply(lang))) return;")
	if changed := strings.Index(handlers, "i18nChanged();"); applied < 0 || changed < applied {
		t.Errorf("the selector does not rebuild script texts after a successful switch:\n%s", handlers)
	}
	if !strings.Contains(handlers, "i18nApply(lang).then(ok => { if (ok) i18nChanged(); });") {
		t.Error("a language change made in another tab does not rebuild script texts")
	}
	if !strings.Contains(page, "i18nReady.then(loadPage, loadPage);") {
		t.Error("the first load does not wait for the language catalog")
	}
}

// Speech generation and the model test export read a body that is not JSON.
// They go through api() as well, so a network failure is reported in the
// card like every other failed request instead of ending in an unhandled
// rejection.
func TestWebUIRawDownloadsReportNetworkFailures(t *testing.T) {
	page := servedWebUI(t)
	api := webuiFunction(t, page, "api")
	if !strings.Contains(api, "if (opts.raw && r.ok) return { ok: true, status: r.status, data: await r[opts.raw](), type: r.headers.get('Content-Type') };") {
		t.Errorf("api() cannot return a raw body:\n%s", api)
	}
	if strings.Index(api, "opts.raw") < strings.Index(api, "try {") {
		t.Error("api() reads the raw body outside its try block")
	}
	for name, marks := range map[string][2]string{
		"runTTS":          {"raw:'blob'", "if (!reportPanel('ttsOut', res)) {"},
		"exportModelTest": {"raw:'text'", "if (!reportPanel('mtOut', res)) {"},
	} {
		body := webuiFunction(t, page, name)
		if strings.Contains(body, "fetch(") {
			t.Errorf("%s still calls fetch directly", name)
		}
		for _, mark := range marks {
			if !strings.Contains(body, mark) {
				t.Errorf("%s lacks %q", name, mark)
			}
		}
	}
}

// An agent run started from the page may lack tools its definition names
// (for example the web tools). The run reply lists them with a reason, and
// the Agents tab shows that list; without the list it shows nothing.
func TestWebUIAgentRunShowsUnavailableTools(t *testing.T) {
	page := servedWebUI(t)
	note := webuiFunction(t, page, "agentToolsNote")
	for _, marker := range []string{
		"Array.isArray(data && data.tools_unavailable) ? data.tools_unavailable : []",
		"if (!list.length) return '';",
		"t('webui.agents.tools_unavailable', { tools }, ",
	} {
		if !strings.Contains(note, marker) {
			t.Errorf("agentToolsNote lacks %q", marker)
		}
	}
	if !regexp.MustCompile(`<p id="agentRunNote"[^>]*role="status"[^>]*></p>`).MatchString(page) {
		t.Error("the Agents tab has no status line for a run")
	}
	if !strings.Contains(page, "byId('agentRunNote').textContent = res.ok ? agentToolsNote(res.data) : failureText(res);") {
		t.Error("the run reply is not rendered as text into the status line")
	}
}

// The page no longer keeps a hand-written copy of the route table or of the
// MCP tool names: both went stale. It points to the documentation and to the
// server's own tools/list instead.
func TestWebUIHasNoHandWrittenRouteCatalog(t *testing.T) {
	page := servedWebUI(t)
	for _, gone := range []string{
		"const FEATURES", "renderFeatures", `id="featureCatalog"`, "Complete catalog of every protocol",
		"tiiny_health, tiiny_stats", "['GET', '/v1/models'", "'/router/upload-tplink', 'Stream",
	} {
		if strings.Contains(page, gone) {
			t.Errorf("the page still contains %q", gone)
		}
	}
	for _, marker := range []string{
		`data-i18n="webui.api.docs_pointer"`,
		`href="https://github.com/4r04x4t/tiinybridgedevice/blob/main/SPEC.md"`,
		"t('webui.connect.mcp_tools', ",
		`data-action="listMcpTools"`,
		`data-action="runCustomApi"`,
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
}

// The page has seven tabs, everyday things first and administration last.
// The tab bar is an ARIA tablist in one scrolling row; every tab names its
// panel, only the first panel is shown at load, and what a tab loads is one
// table.
func TestWebUITabsAreOneScrollingTablist(t *testing.T) {
	page := servedWebUI(t)
	tabs := regexp.MustCompile(`<button type="button" class="tab" role="tab" id="tab-([a-z]+)" aria-selected="(true|false)"( tabindex="-1")? data-i18n="webui\.tab\.([a-z]+)" data-action="showTab" data-arg="([a-z]+)">`).FindAllStringSubmatch(page, -1)
	want := []string{"overview", "models", "chat", "media", "connect", "network", "system"}
	if len(tabs) != len(want) {
		t.Fatalf("found %d tabs, want %d", len(tabs), len(want))
	}
	for i, tab := range tabs {
		id := want[i]
		if tab[1] != id || tab[4] != id || tab[5] != id {
			t.Errorf("tab %d is %v, want id, key and panel %q", i, tab[1:], id)
		}
		first := i == 0
		if (tab[2] == "true") != first || (tab[3] == "") != first {
			t.Errorf("tab %q: only the first tab is selected and in the tab order at load", id)
		}
		panel := `<section id="` + id + `" class="panel" role="tabpanel" aria-labelledby="tab-` + id + `"`
		if first {
			panel += ">"
		} else {
			panel += " hidden>"
		}
		if !strings.Contains(page, panel) {
			t.Errorf("no panel %s", panel)
		}
	}
	style := page[strings.Index(page, "<style>"):strings.Index(page, "</style>")]
	for _, rule := range []string{`role="tablist"`, "overflow-x:auto", ".tab { flex:none;", `.tab[aria-selected="true"]::after`} {
		if !strings.Contains(page, rule) {
			t.Errorf("WebUI lacks %q", rule)
		}
	}
	if strings.Contains(style, ".tab.active") || strings.Contains(style, ".panel.active") {
		t.Error("the stylesheet still shows tabs and panels by an .active class")
	}
	show := webuiFunction(t, page, "showTab")
	for _, marker := range []string{
		"tab.setAttribute('aria-selected', selected);",
		"panel.hidden = panel.id !== id;",
		"(TAB_LOADERS[id] || []).forEach(load => load());",
	} {
		if !strings.Contains(show, marker) {
			t.Errorf("showTab lacks %q", marker)
		}
	}
	if strings.Contains(page, "querySelectorAll('.tab')[") {
		t.Error("a script still opens a tab by its position in the bar")
	}
	for _, loader := range []string{"models: [loadModels]", "chat: [needModels, listVaultFiles, loadAgentsTab]", "system: [loadRouterInfo, loadSettings]"} {
		if !strings.Contains(page, loader) {
			t.Errorf("TAB_LOADERS lacks %q", loader)
		}
	}
}

// webuiMarkup returns the static markup of the page: the body without the
// script blocks.
func webuiMarkup(t *testing.T) string {
	t.Helper()
	page := servedWebUI(t)
	start, end := strings.Index(page, "<body>"), strings.Index(page, `<script id="i18nLoader">`)
	if start < 0 || end < start {
		t.Fatal("page body not found")
	}
	return page[start:end]
}

// webuiFoldDepth reports how many <details> elements are open around the
// first occurrence of marker in markup (-1 when the marker is missing).
func webuiFoldDepth(markup, marker string) int {
	at := strings.Index(markup, marker)
	if at < 0 {
		return -1
	}
	before := markup[:at]
	return strings.Count(before, "<details") - strings.Count(before, "</details>")
}

// Repeated inline styles moved into classes of the one stylesheet; this is
// also what keeps the embedded page small.
func TestWebUIStylesLiveInTheStylesheet(t *testing.T) {
	markup := webuiMarkup(t)
	if found := regexp.MustCompile(` style="[^"]*"`).FindAllString(markup, -1); len(found) != 0 {
		t.Errorf("%d inline style attributes in the markup, first: %s", len(found), found[0])
	}
	page := servedWebUI(t)
	script := page[strings.Index(page, `<script id="i18nLoader">`):]
	if strings.Contains(script, ".style.cssText") {
		t.Error("a script still sets style.cssText instead of a class")
	}
	// The gauge width is data, not design: it is the one style a script writes.
	if got := strings.Count(script, `style="`); got != 1 || !strings.Contains(script, `<i style="width:${p}%;background:${col}"></i>`) {
		t.Errorf("scripts write %d inline style attributes, want only the gauge width", got)
	}
	style := page[strings.Index(page, "<style>"):strings.Index(page, "</style>")]
	for _, rule := range []string{
		"--s1:4px; --s2:8px; --s3:12px; --s4:16px; --s5:24px;", "--fs-s:", "--fs-l:", "--tap:36px;",
		"@media (pointer:coarse) { :root { --tap:44px;", "@media (prefers-reduced-motion:reduce)",
		":focus-visible { outline:2px solid var(--accent); outline-offset:2px; }",
		"button.pri {", "button.warn {", "button.danger {", ".table-wrapper { overflow:auto;",
		`[data-theme="pastel-night"] {`,
	} {
		if !strings.Contains(style, rule) {
			t.Errorf("the stylesheet lacks %q", rule)
		}
	}
	// Both themes define every colour token, so neither falls back to the other.
	classic := style[strings.Index(style, ":root {"):]
	classic = classic[:strings.Index(classic, "}")]
	pastel := style[strings.Index(style, `[data-theme="pastel-night"] {`):]
	pastel = pastel[:strings.Index(pastel, "}")]
	for _, token := range []string{"--bg:", "--card:", "--sunk:", "--border:", "--line:", "--text:", "--muted:", "--accent:", "--accent-gradient:", "--on-accent:", "--ok:", "--warn:", "--err:"} {
		if !strings.Contains(classic, token) || !strings.Contains(pastel, token) {
			t.Errorf("colour token %s is not defined in both themes", token)
		}
	}
}

// Rare and advanced controls are folded into native <details> sections; the
// common task of a card stays in the open.
func TestWebUIFoldsAdvancedControls(t *testing.T) {
	markup := webuiMarkup(t)
	folded := []string{
		`id="healthOut"`, `id="npuOut"`, `id="devicesList"`, `id="autostartOut"`, `id="dlModelId"`, `id="hfSearchInput"`,
		`id="hfImportToolkit"`, `id="hfOllamaModel"`, `id="mtSuite"`, `id="mtBaseline"`, `id="chatTemp"`, `id="chatSystem"`,
		`id="ocrPrompt"`, `id="embText"`, `id="cfgCtx"`, `id="tgAdmins"`, `id="tgSecret"`, `id="tgOut"`, `id="tgBridgeToken"`,
		`id="routerWifiOut"`, `id="wgServerAddr"`, `id="dynOut"`, `id="setClientTokens"`, `id="settingsOut"`, `id="routerOut"`,
		`id="webappName"`, `data-action="factoryReset"`, `id="sysupgradeFile"`, `id="tplinkFile"`, `data-arg="/manage/vault/kb/memories"`,
	}
	for _, marker := range folded {
		if depth := webuiFoldDepth(markup, marker); depth < 1 {
			t.Errorf("%s is not inside a <details> section (depth %d)", marker, depth)
		}
	}
	open := []string{
		`id="routeList"`, `id="metersBox"`, `id="logsOut"`, `id="modelId"`, `id="pinModelId"`, `id="downloadedList"`, `id="chatPrompt"`,
		`data-action="sendChat"`, `id="vaultQuery"`, `id="agentsList"`, `id="ocrFile"`, `id="imgPrompt"`, `id="asrFile"`, `id="ttsText"`,
		`id="clientConnectOut"`, `id="cfgClient"`, `id="tgToken"`, `id="testPath"`, `id="wifiSsid"`, `id="wgPeerName"`, `id="dynProv"`,
		`id="tiinyPass"`, `id="setIdle"`,
	}
	for _, marker := range open {
		if depth := webuiFoldDepth(markup, marker); depth != 0 {
			t.Errorf("%s should be visible without opening a section (depth %d)", marker, depth)
		}
	}
	if opens, closes, summaries := strings.Count(markup, "<details"), strings.Count(markup, "</details>"), strings.Count(markup, "<summary"); opens != closes || opens != summaries || opens < 25 {
		t.Errorf("details: %d opened, %d closed, %d summaries", opens, closes, summaries)
	}
	if untranslated := regexp.MustCompile(`<summary>`).FindAllString(markup, -1); len(untranslated) != 0 {
		t.Errorf("%d summaries have no data-i18n key", len(untranslated))
	}
}

// One button hierarchy: quiet by default, at most one primary action in a
// card or folded section, and destructive actions set apart and marked.
func TestWebUIButtonHierarchy(t *testing.T) {
	markup := webuiMarkup(t)
	sections := regexp.MustCompile(`<summary|class="card`).Split(markup, -1)
	if len(sections) < 50 {
		t.Fatalf("only %d cards and sections found", len(sections))
	}
	for _, section := range sections[1:] {
		if count := strings.Count(section, `class="pri"`) + strings.Count(section, ` pri"`); count > 1 {
			heading, _, _ := strings.Cut(section, "\n")
			t.Errorf("%d primary buttons in the section starting %q", count, heading)
		}
	}
	if strings.Contains(markup, `class="sec"`) || strings.Contains(markup, `class="sec `) {
		t.Error("the old .sec class is still used; a button is quiet by default")
	}
	zone := strings.Index(markup, `<div class="card wide zone">`)
	if zone < 0 {
		t.Fatal("no danger zone card")
	}
	for _, action := range []string{"factoryReset", "flashOpenwrt", "flashTplink"} {
		button := regexp.MustCompile(`<button class="danger" data-i18n="[a-z_.]+" data-action="` + action + `">`).FindStringIndex(markup)
		if button == nil || button[0] < zone {
			t.Errorf("%s is not a marked danger button inside the danger zone", action)
		}
	}
	for _, marker := range []string{
		`<button class="danger" data-i18n="webui.action.unload_all" data-action="controlModel" data-arg="unload_all">`,
		`<button class="danger" data-i18n="webui.action.power_off_tiiny" data-action="powerOffTiiny">`,
		`<button type="button" class="danger end" data-i18n="webui.action.clear_logs" data-action="clearLogs">`,
		`<div class="row sep">`,
	} {
		if !strings.Contains(markup, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
}

// Every static label, heading, summary and button of the page is in the
// catalog, and the Hungarian catalog translates every WebUI text.
func TestWebUIStaticTextsAreTranslated(t *testing.T) {
	markup := webuiMarkup(t)
	plain := regexp.MustCompile(`<(label|h2|h3|summary|button|dt|caption)\b([^>]*)>([^<]+)<`).FindAllStringSubmatch(markup, -1)
	if len(plain) < 250 {
		t.Fatalf("only %d labelled elements found", len(plain))
	}
	for _, match := range plain {
		if strings.TrimSpace(match[3]) == "" || strings.Contains(match[2], "data-i18n=") {
			continue
		}
		if match[1] == "h3" && strings.Contains(match[2], `id="dlgTitle"`) {
			continue // filled by the script from the catalog
		}
		t.Errorf("<%s%s> shows %q without a data-i18n key", match[1], match[2], match[3])
	}
	english, _ := i18n.merged(i18nBaseLang)
	// The file itself, not the merged catalog: a missing key must not hide behind its English text.
	raw, err := embeddedLocales.ReadFile("locales/hu.json")
	if err != nil {
		t.Fatal(err)
	}
	hungarian := map[string]string{}
	if err := json.Unmarshal(raw, &hungarian); err != nil {
		t.Fatal(err)
	}
	for key, text := range english {
		if !strings.HasPrefix(key, "webui.") {
			continue
		}
		if hungarian[key] == "" {
			t.Errorf("hu.json lacks %s", key)
		}
		// Product names, units and symbols may be the same in both languages.
		if hungarian[key] == text && len(text) > 24 {
			t.Errorf("hu.json repeats the English text of %s", key)
		}
	}
}

// The overview shows the state as a few readable tiles built from the
// answers the page already fetches (/health and /stats); the raw JSON stays
// available behind a disclosure.
func TestWebUIOverviewShowsStatusTiles(t *testing.T) {
	page := servedWebUI(t)
	markup := webuiMarkup(t)
	for _, tile := range []string{"stLink", "stModel", "stQueue", "stTokens", "stCloud", "stError"} {
		if !regexp.MustCompile(`<div class="stat[^>]*><dt data-i18n="webui\.stat\.[a-z]+">[^<]+</dt><dd id="` + tile + `">`).MatchString(markup) {
			t.Errorf("no status tile %s with a translated name", tile)
		}
		if webuiFoldDepth(markup, `id="`+tile+`"`) != 0 {
			t.Errorf("status tile %s is folded away", tile)
		}
	}
	if !strings.Contains(markup, `<div class="stat" id="stCloudBox" hidden>`) {
		t.Error("the cloud budget tile must stay hidden until a budget is set")
	}
	for _, raw := range []string{`<pre id="healthOut">`, `<pre id="statsOut">`, `<pre id="deviceOut">`} {
		if webuiFoldDepth(markup, raw) != 1 {
			t.Errorf("%s is not behind the raw-data disclosure", raw)
		}
	}
	set := webuiFunction(t, page, "setStat")
	if !strings.Contains(set, "el.textContent = value;") || strings.Contains(set, "innerHTML") {
		t.Errorf("setStat must write text only:\n%s", set)
	}
	health := webuiFunction(t, page, "renderHealthStats")
	for _, field := range []string{"d.usb_reachable", "d.wifi_reachable", "d.watchdog", "d.npu_busy", "d.last_error"} {
		if !strings.Contains(health, field) {
			t.Errorf("renderHealthStats does not read %s", field)
		}
	}
	usage := webuiFunction(t, page, "renderUsageStats")
	for _, marker := range []string{"s.total_tokens", "cloud.daily_budget", "cloud.remaining", "byId('stCloudBox').hidden = !budget;"} {
		if !strings.Contains(usage, marker) {
			t.Errorf("renderUsageStats lacks %q", marker)
		}
	}
	for name, call := range map[string]string{"renderHealth": "renderHealthStats(h.data);", "refreshStats": "if (st.ok && st.data) renderUsageStats(st.data);"} {
		if !strings.Contains(webuiFunction(t, page, name), call) {
			t.Errorf("%s does not fill the tiles (%s)", name, call)
		}
	}
	// The tiles add no request: the overview still asks only what it asked before.
	if strings.Contains(health+usage+set, "api(") || strings.Contains(health+usage+set, "fetch(") {
		t.Error("the status tiles must not send requests of their own")
	}
}

// The page is embedded in a binary for a router with 8 MB of flash. It was
// 164448 bytes before this round and must stay below that.
func TestWebUIPageDidNotGrow(t *testing.T) {
	const before = 164448
	if size := len(webUIHTML); size >= before {
		t.Errorf("webui.html is %d bytes, it must stay below %d", size, before)
	}
	page := servedWebUI(t)
	// Two helpers keep the script short; requests they build are unchanged.
	if !strings.Contains(webuiFunction(t, page, "post"), "return { method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body) };") {
		t.Error("post() does not build the JSON POST options")
	}
	if !strings.Contains(webuiFunction(t, page, "byId"), "return document.getElementById(id);") {
		t.Error("byId() is not document.getElementById")
	}
	// The page neither registers a service worker nor refers to one: /sw.js is not used by it.
	for _, unused := range []string{"serviceWorker", "sw.js"} {
		if strings.Contains(page, unused) {
			t.Errorf("the page refers to %q although it does not use a service worker", unused)
		}
	}
	for _, external := range []string{"<link rel=\"stylesheet\"", "<script src=", "@import", "url(http", "fonts.googleapis"} {
		if strings.Contains(page, external) {
			t.Errorf("the page loads an external resource (%q)", external)
		}
	}
}

// The header shows the title, Refresh and one Settings button; language,
// theme, token and support are behind it. The bar opens by itself when the
// token is needed: for a locked kiosk view and after a 401 answer.
func TestWebUIHeaderSettingsAreBehindOneButton(t *testing.T) {
	page := servedWebUI(t)
	markup := webuiMarkup(t)
	for _, marker := range []string{
		`<button type="button" id="settingsBtn" class="kiosk-keep" aria-expanded="false" aria-controls="settingsBar" data-i18n="webui.header.settings" data-action="toggleSettings">`,
		`<div id="settingsBar" class="fields bar" hidden>`,
	} {
		if !strings.Contains(markup, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	bar := markup[strings.Index(markup, `<div id="settingsBar"`):strings.Index(markup, "</header>")]
	for _, control := range []string{`id="langSel"`, `id="themeSel"`, `id="bridgeToken"`, `data-action="saveToken"`, `id="supportBtn"`} {
		if !strings.Contains(bar, control) {
			t.Errorf("the settings bar lacks %s", control)
		}
	}
	show := webuiFunction(t, page, "showSettings")
	for _, marker := range []string{"byId('settingsBar').hidden = !open;", "byId('settingsBtn').setAttribute('aria-expanded', open);"} {
		if !strings.Contains(show, marker) {
			t.Errorf("showSettings lacks %q", marker)
		}
	}
	if !strings.Contains(webuiFunction(t, page, "showKioskPrompt"), "if (locked) showSettings(true);") {
		t.Error("a locked kiosk view does not open the settings bar with the token field")
	}
	if !strings.Contains(webuiFunction(t, page, "api"), "if (r.status === 401) showSettings(true);") {
		t.Error("a 401 answer does not open the settings bar with the token field")
	}
}

// The Copy buttons of the client configuration and the WireGuard
// configuration must work over plain HTTP, where navigator.clipboard does
// not exist, and a refused clipboard write must not end as an unhandled
// rejection. They use the helper with the execCommand fallback and show
// the result on the button.
func TestWebUICopyButtonsWorkOverPlainHTTP(t *testing.T) {
	page := servedWebUI(t)
	copyPre := webuiFunction(t, page, "copyPre")
	if !strings.Contains(copyPre, "copyTextWithFallback(byId(id).textContent || '', btn);") || strings.Contains(copyPre, "navigator.clipboard") {
		t.Errorf("copyPre does not use the copy helper with the fallback:\n%s", copyPre)
	}
	if !strings.Contains(page, "copyPre: el => copyPre(el.dataset.arg, el),") {
		t.Error("the Copy action does not pass its button for the feedback")
	}
	helper := webuiFunction(t, page, "copyTextWithFallback")
	for _, marker := range []string{"window.isSecureContext", ".catch(() => fallbackExecCopy(text, done))", "t('webui.action.copied', null, 'Copied')"} {
		if !strings.Contains(helper, marker) {
			t.Errorf("copyTextWithFallback lacks %q", marker)
		}
	}
}

// Layout details found by looking at the page at desktop and phone width:
// a route row wraps inside its card instead of squeezing the mode buttons,
// the header title gives way to the buttons, the kiosk view shows no empty
// settings cells, and the arrow keys leave the tab stop on the selected tab.
func TestWebUIPhoneAndKioskLayout(t *testing.T) {
	page := servedWebUI(t)
	style := page[strings.Index(page, "<style>"):strings.Index(page, "</style>")]
	for _, rule := range []string{
		".route-row { display:flex; flex-wrap:wrap;",
		".route-toolbar { display:inline-flex; flex:none;",
		"h1 { flex:1 1 8rem;",
		"scrollbar-width:none;",
		".row > input { flex:1 1 8rem; width:auto; min-width:0; }",
		`[data-kiosk="true"] label:not(.kiosk-keep), [data-kiosk="true"] .no-kiosk { display:none !important; }`,
		".panel { display:grid; gap:var(--s4); grid-template-columns:repeat(auto-fit,minmax(min(310px,100%),1fr));",
	} {
		if !strings.Contains(style, rule) {
			t.Errorf("the stylesheet lacks %q", rule)
		}
	}
	if strings.Contains(style, "overflow-x:hidden") || strings.Contains(style, "overflow:hidden; }\n    body") {
		t.Error("the page must not hide horizontal overflow instead of fitting")
	}
	markup := webuiMarkup(t)
	if got := strings.Count(markup, `<div class="no-kiosk">`); got != 2 {
		t.Errorf("%d settings cells are hidden in the kiosk view, want the theme and the support cell", got)
	}
	if !strings.Contains(markup, `<p id="kioskPrompt" class="banner info" role="status" hidden data-i18n="webui.kiosk.enter_token">`) {
		t.Error("the kiosk prompt is not a calm, translated status line")
	}
	if !strings.Contains(page, "if (toolbar.matches('.route-toolbar')) buttons.forEach((button, i) => { button.tabIndex = i === next ? 0 : -1; });") {
		t.Error("the arrow keys move the tab stop of the tab bar away from the selected tab")
	}
	if save := webuiFunction(t, page, "saveToken"); !strings.Contains(save, "showSettings(false);") {
		t.Error("saving the token leaves the settings bar open")
	}
}

// A route without a time limit comes from the bridge with Go's zero time
// ("0001-01-01T00:00:00Z"), not without the field. The routing panel must
// show it as "no expiry", not as an expiry in the year 1.
func TestWebUIRouteWithoutExpiryIsNotShownAsExpiring(t *testing.T) {
	page := servedWebUI(t)
	text := webuiFunction(t, page, "routeExpiryText")
	for _, marker := range []string{
		"const until = new Date(route.expires_at || 0);",
		"if (!(until.getFullYear() > 2000)) return t('webui.route.no_expiry', null, 'No expiry');",
		"t('webui.route.expires', { time }, 'Expires {time}')",
	} {
		if !strings.Contains(text, marker) {
			t.Errorf("routeExpiryText lacks %q", marker)
		}
	}
	row := webuiFunction(t, page, "createRouteRow")
	if !strings.Contains(row, "expiry.textContent = routeExpiryText(route);") || strings.Contains(row, "route.expires_at ?") {
		t.Errorf("createRouteRow still treats every expires_at value as a time limit:\n%s", row)
	}
	// The zero time the bridge really sends for such a route.
	raw, _ := json.Marshal(ClientRoute{Client: "codex", Mode: "local"})
	if !strings.Contains(string(raw), `"expires_at":"0001-01-01T00:00:00Z"`) {
		t.Skipf("the bridge no longer sends the zero time for a route without expiry: %s", raw)
	}
}
