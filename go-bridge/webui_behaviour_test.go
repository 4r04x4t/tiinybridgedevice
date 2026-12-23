package main

import (
	"regexp"
	"strings"
	"testing"
)

// webuiFunction returns the source of a top-level function of the page
// script. Top-level functions are indented by four spaces and end with a
// closing brace at the same indentation.
func webuiFunction(t *testing.T, page, name string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?s)\n    (?:async )?function ` + regexp.QuoteMeta(name) + `\(.*?\n    }\n`)
	body := pattern.FindString(page)
	if body == "" {
		t.Fatalf("WebUI script has no top-level function %s", name)
	}
	return body
}

// Every t('key', params, 'fallback') call must carry the English text of
// en.json, so the page reads the same before the catalog has arrived.
func TestWebUIScriptFallbacksMatchEnglish(t *testing.T) {
	page := servedWebUI(t)
	english, _ := i18n.merged(i18nBaseLang)
	calls := regexp.MustCompile(`\bt\('(webui\.[a-z0-9_.]+)', [a-zA-Z{}:, ]+, '((?:[^'\\]|\\.)*)'\)`).FindAllStringSubmatch(page, -1)
	if len(calls) == 0 {
		t.Fatal("no t('webui.…', params, 'fallback') call found")
	}
	for _, call := range calls {
		fallback := strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(call[2])
		if english[call[1]] != fallback {
			t.Errorf("fallback of %s is %q, en.json says %q", call[1], fallback, english[call[1]])
		}
	}
}

// Finding 1: destructive actions go through the confirmation dialog, each
// with its own message, and the API call sits behind the confirmation.
func TestWebUIDestructiveActionsAskFirst(t *testing.T) {
	page := servedWebUI(t)
	gated := map[string]string{
		"deleteVaultFile":     "confirmDestructive('vaultDelete'",
		"deleteHFOllama":      "confirmDestructive('ollamaDelete'",
		"freeHFMemory":        "confirmDestructive('hfFree'",
		"stopWebAppsMemory":   "confirmDestructive('memStopApps'",
		"coolDownTiiny":       "confirmDestructive('unloadAll'",
		"controlModel":        "'unload_all' ? 'unloadAll'",
		"clearLogs":           "confirmDestructive('clearLogs'",
		"setRouterWifi":       "enabled ? '' : 'wifiOff'",
		"saveDynDNS":          "restart ? 'restartDynDNS'",
		"saveTelegram":        "restart ? 'restartTelegram'",
		"saveSettings":        "restart ? 'restartSettings'",
		"saveServerlessToken": "confirmDestructive('restartToken'",
	}
	for name, gate := range gated {
		body := webuiFunction(t, page, name)
		at := strings.Index(body, gate)
		if at < 0 {
			t.Errorf("%s does not ask for confirmation (%s)", name, gate)
			continue
		}
		if call := strings.Index(body, "api("); call >= 0 && call < at {
			t.Errorf("%s calls the API before asking for confirmation", name)
		}
	}
	kinds := page
	for _, kind := range []string{"vaultDelete", "ollamaDelete", "hfFree", "memStopApps", "unloadAll", "clearLogs", "wifiOff", "restartDynDNS", "restartTelegram", "restartSettings", "restartToken"} {
		if !strings.Contains(kinds, "\n      "+kind+": p => [t('webui.confirm.") {
			t.Errorf("confirmation %q has no translatable title and message", kind)
		}
	}
	for _, marker := range []string{
		"{ enabled: false, confirm: 'WIFI_OFF' }",
		`<dialog id="confirmDlg" aria-labelledby="dlgTitle" aria-describedby="dlgMsg">`,
		"delB.addEventListener('click', () => deleteVaultFile(sid, name))",
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	if strings.Contains(page, "delB.onclick = async () => { await api(") {
		t.Error("Vault file Delete still calls the API directly")
	}
}

// Finding 2: a failed fetch is a result, not an unhandled rejection, and a
// panel never stays on its "Loading..." placeholder.
func TestWebUIReportsFailedRequestsInThePanel(t *testing.T) {
	page := servedWebUI(t)
	api := webuiFunction(t, page, "api")
	for _, marker := range []string{"try {", "} catch (err) {", "ok: false, status: 0, data: { error: {"} {
		if !strings.Contains(api, marker) {
			t.Errorf("api() lacks %q", marker)
		}
	}
	for _, marker := range []string{
		"status.className = 'panel-status'",
		"status.setAttribute('role', 'status')",
		"status.setAttribute('aria-live', 'polite')",
		"t('webui.status.unreachable', ",
		"t('webui.status.request_failed', ",
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	// Placeholders that are covered by the status line of another element.
	coveredBy := map[string]string{"npuOut": "metersBox"}
	placeholders := regexp.MustCompile(`<(?:pre|div) id="([A-Za-z]+)"[^>]*>(?:Loading|Checking)\.\.\.<`).FindAllStringSubmatch(page, -1)
	if len(placeholders) < 12 {
		t.Fatalf("only %d loading placeholders found", len(placeholders))
	}
	for _, placeholder := range placeholders {
		id := placeholder[1]
		if other, ok := coveredBy[id]; ok {
			id = other
		}
		if !strings.Contains(page, "reportPanel('"+id+"', ") {
			t.Errorf("no request reports its failure for the %q placeholder", placeholder[1])
		}
	}
	// An error answer must not be written into a settings form.
	for name, guard := range map[string]string{
		"loadSettings": "if (!reportPanel('settingsOut', res)) return;",
		"loadDynDNS":   "if (!reportPanel('dynOut', res)) return;",
		"loadTelegram": "if (!reportPanel('tgOut', res)) {",
	} {
		if !strings.Contains(webuiFunction(t, page, name), guard) {
			t.Errorf("%s fills the form from a failed answer (%s missing)", name, guard)
		}
	}
}

// Finding 3: the overview panels load independently, refreshes do not stack,
// and the kiosk timer rests while the tab is hidden.
func TestWebUIRefreshIsIndependentGuardedAndPausable(t *testing.T) {
	page := servedWebUI(t)
	for name, path := range map[string]string{
		"refreshHealth":       "await api('/health')",
		"refreshStats":        "await api('/stats')",
		"refreshDevice":       "await api('/device.json')",
		"refreshNpu":          "await api('/api/v1/npu/status')",
		"refreshRouterMemory": "await api('/router/info')",
	} {
		body := webuiFunction(t, page, name)
		if !strings.Contains(body, path) || strings.Count(body, "await api(") != 1 {
			t.Errorf("%s must wait for exactly its own request %s", name, path)
		}
	}
	run := webuiFunction(t, page, "runRefresh")
	if !strings.Contains(run, "await runInPairs([") || strings.Contains(run, "await api(") {
		t.Errorf("runRefresh must start the panel requests through runInPairs, not one bare api call")
	}
	refresh := webuiFunction(t, page, "refreshAll")
	if !strings.Contains(refresh, "if (refreshInFlight) {") {
		t.Errorf("refreshAll has no in-flight guard")
	}
	if strings.Contains(page, "setInterval(refreshAll") {
		t.Errorf("the kiosk timer calls refreshAll without an in-flight guard")
	}
	tick := webuiFunction(t, page, "kioskTick")
	if !strings.Contains(tick, "document.hidden") || !strings.Contains(tick, "refreshInFlight") {
		t.Errorf("kioskTick must skip a hidden tab and a refresh that is still running")
	}
	schedule := webuiFunction(t, page, "scheduleKioskRefresh")
	for _, marker := range []string{"window.clearInterval(kioskTimer)", "if (document.hidden) return;", "window.setInterval(kioskTick, KIOSK_REFRESH_MS)"} {
		if !strings.Contains(schedule, marker) {
			t.Errorf("scheduleKioskRefresh lacks %q", marker)
		}
	}
	if !strings.Contains(page, "document.addEventListener('visibilitychange', ") {
		t.Errorf("the kiosk timer does not follow the tab visibility")
	}
}

// Finding 4: a settings form is saved only after the current values were
// loaded into it; otherwise the save is refused with a visible message.
func TestWebUIFormsAreNotSavedUnloaded(t *testing.T) {
	page := servedWebUI(t)
	guards := map[string]string{
		"saveTelegram":        "if (!(await ensureFormLoaded('tgOut', loadTelegram, 'tgOut'))) return;",
		"saveServerlessToken": "if (!(await ensureFormLoaded('tgOut', loadTelegram, 'serverlessOut'))) return;",
		"saveSettings":        "if (!(await ensureFormLoaded('settingsOut', loadSettings, 'settingsOut'))) return;",
		"saveDynDNS":          "if (!(await ensureFormLoaded('dynOut', loadDynDNS, 'dynOut'))) return;",
	}
	for name, guard := range guards {
		body := webuiFunction(t, page, name)
		at := strings.Index(body, guard)
		if at < 0 {
			t.Errorf("%s saves without checking that the form was loaded", name)
			continue
		}
		if call := strings.Index(body, "api("); call < at {
			t.Errorf("%s posts before the loaded check", name)
		}
	}
	loaders := map[string][2]string{
		"loadTelegram": {"if (!reportPanel('tgOut', res)) {", "formLoaded.tgOut = true;"},
		"loadSettings": {"if (!reportPanel('settingsOut', res)) return;", "formLoaded.settingsOut = true;"},
		"loadDynDNS":   {"if (!reportPanel('dynOut', res)) return;", "formLoaded.dynOut = true;"},
	}
	for name, marks := range loaders {
		body := webuiFunction(t, page, name)
		failed, loaded := strings.Index(body, marks[0]), strings.Index(body, marks[1])
		if failed < 0 || loaded < failed {
			t.Errorf("%s must mark the form as loaded only after a successful answer", name)
		}
	}
	ensure := webuiFunction(t, page, "ensureFormLoaded")
	for _, marker := range []string{"if (formLoaded[formOut]) return true;", "await load();", "setPanelStatus(messageOut, t('webui.status.form_not_loaded', "} {
		if !strings.Contains(ensure, marker) {
			t.Errorf("ensureFormLoaded lacks %q", marker)
		}
	}
}

// Finding 5: "AC Power ON" must post its body instead of "{}".
func TestWebUIACPowerOnSendsItsBody(t *testing.T) {
	page := servedWebUI(t)
	view := webuiFunction(t, page, "viewTiinySys")
	for _, marker := range []string{"viewTiinySys(path, method = 'GET', body = {})", "body:JSON.stringify(body)"} {
		if !strings.Contains(view, marker) {
			t.Errorf("viewTiinySys lacks %q", marker)
		}
	}
	if strings.Contains(view, "body:'{}'") {
		t.Error("viewTiinySys still posts a fixed empty body")
	}
	if !regexp.MustCompile(`viewTiinySys\('/api/v1/sys/ac_power/', 'POST', \{ ?ac_power: ?true, ?enabled: ?true ?\}\)`).MatchString(page) {
		t.Error("AC Power ON does not pass {ac_power:true, enabled:true}")
	}
}

// The device's WebAppStartRequest and WebAppStopRequest take app_container_name;
// the bridge passes the body on unchanged.
func TestWebUIWebAppButtonsSendTheContainerName(t *testing.T) {
	control := webuiFunction(t, servedWebUI(t), "controlWebApp")
	if !strings.Contains(control, "api(`/api/v1/webapp/${action}`, post({ app_container_name: name }))") {
		t.Errorf("Start and Stop of a web app do not name the container:\n%s", control)
	}
}

// Finding 6: the hidden attribute must win over component display rules, so
// the kiosk badge only shows in kiosk mode.
func TestWebUIHiddenAttributeHidesTheKioskBadge(t *testing.T) {
	page := servedWebUI(t)
	style := page[strings.Index(page, "<style>"):strings.Index(page, "</style>")]
	if !strings.Contains(style, "[hidden] { display:none !important; }") {
		t.Error("the stylesheet lets a display rule override the hidden attribute")
	}
	badge := regexp.MustCompile(`<span id="kioskBadge"[^>]*>`).FindString(page)
	if !strings.Contains(badge, " hidden") {
		t.Errorf("the kiosk badge is not hidden by default: %s", badge)
	}
	if !strings.Contains(page, "if (kioskMode) document.getElementById('kioskBadge').hidden = false;") {
		t.Error("the kiosk badge is not revealed in kiosk mode only")
	}
}

// Finding 7: the kiosk view never reads or sends the stored admin token. It
// uses only a kiosk token typed into that view and kept in sessionStorage,
// and it refuses to send anything but read requests.
func TestWebUIKioskViewNeverUsesTheAdminToken(t *testing.T) {
	page := servedWebUI(t)
	if strings.Count(page, "'tiiny_bridge_token'") != 1 || strings.Contains(page, "localStorage.getItem('tiiny_bridge_token')") {
		t.Error("the admin token key must appear once, behind the kiosk check")
	}
	for _, marker := range []string{
		"const TOKEN_KEY = kioskMode ? 'tiiny_kiosk_token' : 'tiiny_bridge_token';",
		`<input id="bridgeToken" class="kiosk-keep" type="password"`,
		`<button class="kiosk-keep" data-i18n="webui.header.save_token"`,
		`[data-kiosk="true"] button:not(.tab):not(.mt-sort):not(.kiosk-keep), [data-kiosk="true"] input:not(.kiosk-keep),`,
		"t('webui.kiosk.token_placeholder', ",
		"t('webui.kiosk.token_label', ",
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	bodies := map[string]string{
		"tokenStore":   "return kioskMode ? sessionStorage : localStorage;",
		"currentToken": "return kioskMode ? kioskToken : tokenEl.value.trim();",
		"hdrs":         "const token = currentToken();",
		"api":          "if (kioskMode && !/^(GET|HEAD)$/i.test(opts.method || 'GET')) return kioskRefusal();",
	}
	for name, marker := range bodies {
		if !strings.Contains(webuiFunction(t, page, name), marker) {
			t.Errorf("%s lacks %q", name, marker)
		}
	}
	if api := webuiFunction(t, page, "api"); strings.Index(api, "kioskRefusal()") > strings.Index(api, "fetch(") {
		t.Error("api() must refuse a kiosk write before it calls fetch")
	}
	// The token travels in the Authorization header only.
	for _, leak := range []string{"?token=", "&token=", "token=' +", "access_token="} {
		if strings.Contains(page, leak) {
			t.Errorf("WebUI seems to put a token into a URL (%q)", leak)
		}
	}
}

// Finding 8: without <dialog> support the confirmation falls back to
// window.confirm instead of throwing.
func TestWebUIConfirmDialogHasAFallback(t *testing.T) {
	confirm := webuiFunction(t, servedWebUI(t), "confirmAction")
	guard := strings.Index(confirm, "if (typeof dialog.showModal !== 'function') {")
	ask := strings.Index(confirm, "if (window.confirm(")
	show := strings.Index(confirm, "dialog.showModal();")
	if guard < 0 || ask < guard || show < ask {
		t.Errorf("confirmAction must check for showModal and fall back to window.confirm first:\n%s", confirm)
	}
}

// Finding 9: every label names a control, every control has an accessible
// name, images have a text alternative, and "best" is not shown by colour
// alone.
func TestWebUIControlsHaveAccessibleNames(t *testing.T) {
	page := servedWebUI(t)
	markup := page[strings.Index(page, "<body>"):strings.Index(page, `<script id="i18nLoader">`)]
	controls := map[string]string{}
	for _, tag := range regexp.MustCompile(`<(?:input|select|textarea)\b[^>]*>`).FindAllString(markup, -1) {
		id, _ := webuiAttrValue(tag, "id")
		if id == "" {
			t.Errorf("form control without id: %s", tag)
		}
		controls[id] = tag
	}
	labelled := map[string]bool{}
	labels := regexp.MustCompile(`<label\b[^>]*>`).FindAllString(markup, -1)
	if len(labels) < 50 {
		t.Fatalf("only %d labels found", len(labels))
	}
	for _, label := range labels {
		target, ok := webuiAttrValue(label, "for")
		if _, known := controls[target]; !ok || !known {
			t.Errorf("label is not tied to a form control with for=: %s", label)
		}
		labelled[target] = true
	}
	for id, tag := range controls {
		_, named := webuiAttrValue(tag, "aria-label")
		if !named && !labelled[id] {
			t.Errorf("control %q has neither a label nor an aria-label", id)
		}
	}
	for _, img := range regexp.MustCompile(`<img\b[^>]*>`).FindAllString(markup, -1) {
		if _, ok := webuiAttrValue(img, "alt"); !ok {
			t.Errorf("image without alt: %s", img)
		}
	}
	for _, marker := range []string{
		`<div class="fields" role="group" aria-labelledby="wgPeerGroup">`,
		`<div class="row" role="group" aria-labelledby="vaultBrowseGroup">`,
		"img.alt = t('webui.label.generated_image', ",
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	cell := webuiFunction(t, page, "addModelTestCell")
	if !strings.Contains(cell, "t('webui.modeltest.best', ") || !strings.Contains(cell, "td.classList.add('best')") {
		t.Errorf("the best cell of the leaderboard has no text marker:\n%s", cell)
	}
}
