package web

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"droidyard/internal/enrollprofiles"
)

// stylesheetSHA256 pins the stylesheet copied byte for byte from Tart Oven
// (../tart-oven/web/index.html, lines 8 to 929, the text from "<style>" up to
// the "DroidYard additions" marker). Editing the copied CSS fails this test on
// purpose. Our own CSS goes after the marker. Regenerate only when Tart Oven's
// stylesheet is deliberately re-copied.
const stylesheetSHA256 = "cb4db3460f1782f74bcdd0554df26e5a3f788fcde5f55cfbfbc8a4652ecb56b9"

const additionsMarker = "/* ==== DroidYard additions ==== */"

// pageIDs are the element IDs the page must carry, each exactly once.
var pageIDs = []string{
	"appVersion", "serverLabelDisplay", "statCpu", "statRam", "statPressure",
	"hmeta", "themeToggle", "mainTabs",
	"tab-dashboard", "tab-performance", "tab-images", "tab-config", "tab-logs", "tab-guide",
	"emptyDevicesHero", "emptyCreateBtn", "devicePanel", "deviceCount",
	"createDeviceBtn", "schedPauseBtn", "refreshDevicesBtn", "runningOnlyBtn", "deviceSearch",
	"devicesMsg", "deviceShell", "deviceScroll", "deviceTable", "deviceHead", "deviceRows",
	"prereqPanel", "emulatorDot", "emulatorVersion", "platformToolsDot", "platformToolsVersion",
	"freeDisk", "sdkRoot", "prereqMsg", "prereqRetryBtn", "taskArea", "taskLabel", "taskPercent",
	"taskBar", "taskFill", "taskError", "installToolsBtn", "cancelTaskBtn", "prereqActionMsg",
	"imagesPanel", "imageCount", "refreshImagesBtn", "imagesHint", "imagesWarning", "imagesMsg", "imageRows",
	"maxRunning", "maxRunningError", "sdkPathInput", "sdkPathError", "sdkPathHelpBtn", "sdkPathHint", "avdPathInput", "avdPathError", "avdPathHelpBtn", "avdPathHint", "panelServer", "cfgVersion",
	"serverLabel", "listen", "listenError", "listenHint", "historyDays", "historyDaysError",
	"logPath", "logPathError", "logPathHint", "srvRestart", "srvStop", "panel-addons", "showAgentFeatures",
	"panel-agent-access", "agentHelpBtn", "agentEnabled", "agentWarning",
	"agentMaxLeaseMin", "agentMaxLeaseMinError", "agentTemplatesLabel", "agentTemplatesHelpBtn",
	"agentTemplates", "agentTemplatesBtn", "agentTemplatesText", "agentTemplatesList", "agentTemplatesError",
	"agentTokensInfo", "agentTokenName", "agentTokenCreateBtn", "agentConnectBtn", "agentTokenMsg",
	"agentTokenReveal", "agentTokenValue", "agentTokenCopyBtn", "agentTokenNote", "agentConnect", "agentConnectIntro",
	"agentConnectClaude", "agentConnectJson", "agentConnectCurl", "agentTokenList",
	"agentRevokeModal", "agentRevokeTitle", "agentRevokeText", "agentRevokeError", "agentRevokeCancelBtn", "agentRevokeBtn",
	"serverActionModal", "serverActionTitle", "serverActionText", "serverActionError",
	"serverActionCancelBtn", "serverActionConfirmBtn",
	"panelScheduler", "schedStatus", "schedActive", "schedMsg",
	"intervalMinutes", "intervalMinutesError", "windowMinutes", "windowMinutesError",
	"maxConcurrent", "maxConcurrentError", "schedulerMode", "excluded", "dailyEnabled",
	"dailyStart", "dailyStartError", "dailyStop", "dailyStopError", "schedHeadless",
	"cfgRoot", "serverInfoMsg", "cfgMsg", "cfgSaveBar", "saveBtn", "cfgStatus",
	"logSource", "logRefreshBtn", "logAuto", "logMsg", "logBox",
	"panelHistory", "histSearch", "histRefresh", "histMeta", "histRows",
	"guideMsg", "guideBody",
	"perfRefreshBtn", "perfCpu", "perfMemory", "perfPressure", "perfSystemDisk", "perfAndroidDisk",
	"perfUptime", "perfUpdated", "cpuChartStatus", "memoryChartStatus", "memoryPressureLegend",
	"diskCapacityChartStatus", "diskIOChartStatus", "diskIOCurrent",
	"cpuChart", "memoryChart", "diskCapacityChart", "diskIOChart",
	"createDeviceModal", "createDeviceSlot", "createDeviceForm", "panel-create-device", "createDeviceCancelBtn",
	"newName", "newNameError", "newImage", "newImageError",
	"newProfile", "newProfileError", "newRam", "newRamError", "newDisk", "newDiskError",
	"newServerError", "avdPendingNotice", "avdPendingText", "avdPendingRestartBtn", "newSubmitBtn", "createModeCloneBtn", "createModeImageBtn",
	"cloneSourceField", "cloneSource", "cloneSourceError", "nameTemplateHelpBtn",
	"newCount", "newCountError", "cloneRandSerialField", "cloneRandSerial", "cloneRandSerialHelpBtn",
	"cloneAutoEnrollField", "cloneAutoEnrollProfile", "createAutoEnrollField", "createAutoEnrollProfile",
	"createImageFields", "createSizeFields",
	"deleteDeviceModal", "deleteDeviceText", "deleteDeviceError", "deleteDeviceCancelBtn", "deleteDeviceConfirmBtn",
	"deleteImageModal", "deleteImageText", "deleteImageError", "deleteImageCancelBtn", "deleteImageConfirmBtn",
	"actionModal", "actionTitle", "actionBody", "actionStatus", "actionConfirmBtn", "actionCancelBtn", "deviceFilePick",
	"deviceInfoModal", "deviceInfoTitle", "deviceInfoBody", "deviceInfoClose",
	"argsModal", "argsTitle", "argsInput", "argsHint", "argsStatus", "argsSave", "argsClear",
	"argsSerial", "argsSerialSave", "argsSerialRandom", "argsSerialStatus",
	"editDeviceModal", "editDeviceTitle", "editName", "editRam", "editHint", "editSaveBtn", "editStatus", "editCancelBtn",
	"editTagBox", "editTagInput", "editTagHint", "editTagSuggest", "editNotes", "editNotesHint",
	"termModal", "termTitle", "termInput", "termRun", "termClear", "termOut", "termStatus", "termTimeout",
	"termHint", "termFileError", "termScriptBtn", "termScriptFile", "termScriptBox", "termScriptName",
	"termScriptInfo", "termScriptPreview", "termScriptRun", "termScriptCancel",
	"settingsModal", "settingsTitle", "settingsStatus",
	"setWifi", "setMobileData", "setAirplane", "setProxy", "setClearProxy", "setTimezone", "setDeviceName",
	"setNetApply", "setNetStatus", "setNetResults",
	"setBatLevel", "setBatAc", "setBatStatus", "setBatBtn", "setGeoLon", "setGeoLat", "setGeoBtn",
	"setSpeed", "setSpeedBtn", "setDelay", "setDelayBtn", "setCallNumber", "setCallBtn",
	"setHangNumber", "setHangBtn", "setSmsNumber", "setSmsText", "setSmsBtn", "setRotateBtn", "setSensStatus",
	"snapshotsModal", "snapshotsTitle", "snapshotsClose",
	"snapName", "snapNameError", "snapSave", "snapRefresh", "snapList", "snapStatus",
	"panel-setup-wizard", "launchWizardBtn",
	"panelActivity", "activityRefresh", "activityMeta", "activityMsg", "activityRows",
	"setupWizardModal", "wizTitle", "wizClose", "wizSteps", "wizBody",
	"wizStep1", "wizStep2", "wizStep3", "wizStep4", "wizStep5",
	"wizHostStatus", "wizEmulatorDot", "wizEmulatorStatus", "wizToolsDot", "wizToolsStatus",
	"wizTaskArea", "wizTaskLabel", "wizTaskPercent", "wizTaskBar", "wizTaskFill", "wizTaskError",
	"wizInstallToolsBtn", "wizCancelTaskBtn", "wizActionMsg", "wizShowAgent",
	"wizDataPath", "wizSdkPathInput", "wizSdkPathError", "wizAvdPathInput", "wizAvdPathError", "wizStorageStatus", "wizStorageError", "wizStorageNote", "wizStorageRestart", "wizRestartBtn",
	"wizEnvRestart", "wizEnvRestartText", "wizEnvRestartBtn", "wizEnvError",
	"wizDevName", "wizDevNameError", "wizDevImage", "wizDevImageError", "wizDevHint",
	"wizServerError", "wizDevStatus", "wizCreateBtn", "wizImagesLink",
	"wizDlImage", "wizDlBtn", "wizDlError", "wizDlInstalled", "wizDlRetry",
	"wizReviewHost", "wizReviewTools", "wizReviewStorage", "wizReviewDevice",
	"wizReviewFeatures", "wizCompleteError",
	"wizPrevBtn", "wizSkipBtn", "wizNextBtn", "wizFinishBtn",
	"secWarning", "authStatus", "authMsg", "authGenerateBtn", "authRevokeBtn", "authTokenReveal",
	"authTokenValue", "authCopyBtn", "authTokenNote", "authLogoutBtn",
	"tlsEnabled", "tlsCertPath", "tlsCertPathError", "tlsKeyPath", "tlsKeyPathError", "tlsInfo",
	"tlsMsg", "tlsSelfSignedBtn",
	"launchAtLogin", "launchAtLoginStatus", "checkUpdates",
	"authConfirmModal", "authConfirmTitle", "authConfirmText", "authConfirmError",
	"authConfirmCancelBtn", "authConfirmBtn",
	"loginModal", "loginTitle", "loginForm", "loginToken", "loginError", "loginBtn",
	"enrollModal", "enrollTitle", "enrollClose", "enrollRequirements", "enrollWarning", "enrollOwners", "enrollStatus",
	"enrollLink", "enrollOpenBtn", "enrollProfileStatus",
	"enrollPlayWarning",
	"enrollProfileSelect", "enrollProfileHint", "enrollRunBtn", "enrollRunStatus",
	"panel-enroll-profiles", "addEnrollProfileBtn", "enrollProfileRows",
	"enrollProfileEditor", "enrollProfileEditorTitle", "enrollProfileName", "enrollProfileNameError", "enrollProfileToken",
	"enrollProfileTokenHint", "enrollProfileTokenError", "enrollProfileEditorMsg", "saveEnrollProfileBtn", "cancelEnrollProfileBtn",
	"enrollProfileDeleteModal", "enrollProfileDeleteTitle", "enrollProfileDeleteText", "enrollProfileDeleteError",
	"enrollProfileDeleteCancelBtn", "enrollProfileDeleteBtn",
}

// endpoints are the paths from docs/dev/api-contract.md that the page calls.
var endpoints = []string{
	"'/api/info'",
	"'/api/config'",
	"'/api/agent-tokens'",
	"'/api/agent-tokens/revoke'",
	"'/api/prereq'",
	"'/api/prereq/install'",
	"'/api/setup/check'",
	"'/api/images'",
	"'/api/images/install'",
	"'/api/images/delete'",
	"'/api/tasks'",
	"'/api/task/cancel'",
	"'/api/devices'",
	"'/api/devices/refresh'",
	"'/api/device/create'",
	"'/api/device/run'",
	"'/api/device/restart'",
	"'/api/device/exec'",
	"'/api/device/stop'",
	"'/api/device/delete'",
	"'/api/device/install'",
	"'/api/device/push'",
	"'/api/device/open-url'",
	"'/api/device/screenshot?id='",
	"'/api/device/power'",
	"'/api/device/wipe'",
	"'/api/device/log?id='",
	"'/api/device/info?id='",
	"'/api/device/args'",
	"'/api/device/serial'",
	"'/api/device/config'",
	"'/api/device/console'",
	"'/api/device/snapshots?id='",
	"'/api/device/snapshot'",
	"'/api/profiles'",
	"'/api/history'",
	"'/api/activity'",
	"'/api/scheduler'",
	"'/api/performance'",
	"'/api/performance?history=0'",
	"'/api/server/log?lines=500'",
	"'/api/server/restart'",
	"'/api/server/stop'",
	"'/api/server/launchagent'",
	"'/api/readme'",
	"'/api/update'",
	"'/api/update/dismiss'",
	"'/events'",
	"'/api/auth/status'",
	"'/api/auth/token'",
	"'/api/auth/revoke'",
	"'/api/auth/logout'",
	"'/api/tls'",
	"'/api/tls/self-signed'",
	"'/api/enroll-profiles'",
	"'/api/enroll-profiles/update'",
	"'/api/enroll-profiles/delete'",
}

// pureHelpers are the DOM-free functions in the pure helper block.
var pureHelpers = []string{
	"function pageTitle(",
	"function validateDeviceName(",
	"function enrollProfileFormError(",
	"function validateWholeNumber(",
	"function validateListen(",
	"function folderPathError(",
	"function sdkPathError(",
	"function avdPathError(",
	"function avdFieldText(",
	"function avdRestartText(",
	"function avdErrorText(",
	"function avdPendingNotice(",
	"function storageNoteText(",
	"function wizardRestartNeeded(",
	"function wizardFinishDisabled(",
	"function wizardStorageNoteText(",
	"function wizardRestartWarningText(",
	"function wizardNextDecision(",
	"function wizardRestartSignature(",
	"function wizardEnvWarningText(",
	"function activityKindLabel(",
	"function activityDurationText(",
	"function activityTimeText(",
	"function activityStatusClass(",
	"function listenNeedsRestart(",
	"function collapsedStateKey(",
	"function readCollapsedState(",
	"function writeCollapsedState(",
	"function escapeHtml(",
	"function validateAgentLease(",
	"function validateAgentTemplates(",
	"function validateAgentTokenName(",
	"function agentWarningText(",
	"function agentConnectSnippets(",
	"function agentTokenDetail(",
	"function agentTemplateChoices(",
	"function agentTemplatesSummary(",
	"function imageLabel(",
	"function imageVariantPill(",
	"function defaultImageId(",
	"function deviceActions(",
	"function windowMenuAction(",
	"function runBody(",
	"function formatSizeMB(",
	"function isAtBottom(",
	"function tailLines(",
	"function sortDevices(",
	"function internetCell(",
	"function managementCell(",
	"function probeStale(",
	"function staleTitle(",
	"function filterDevices(",
	"function validateDeviceTags(",
	"function validateDeviceNotes(",
	"function tagsInUse(",
	"function tagListAdd(",
	"function tagSuggestions(",
	"function renderMarkdown(",
	"function errorTextFor(",
	"function formatBytes(",
	"function formatRate(",
	"function performanceColour(",
	"function performanceStatus(",
	"function uptimeText(",
	"function percentOf(",
	"function parseExcluded(",
	"function validateClock(",
	"function formatClock(",
	"function schedulerStatusText(",
	"function schedulerActiveText(",
	"function wizardClampStep(",
	"function wizardNextStep(",
	"function wizardPrevStep(",
	"function suggestDeviceName(",
	"function validateWizardDevice(",
	"function wizardCompletionBody(",
	"function shouldAutoOpenWizard(",
	"function wizardHostStatus(",
	"function wizardToolStatus(",
	"function wizardStorageStatus(",
	"function wizardDownloadChoices(",
	"function nextFocusIndex(",
	"function makeSeq(",
	"function authStatusText(",
	"function securityWarnings(",
	"function tlsInfoText(",
	"function validateTlsFields(",
	"function tlsSettingsChanged(",
	"function loginErrorText(",
	"function restartRedirectUrl(",
	"function configFormChanged(",
	"function wizardFormOverlay(",
	"function shouldPoll(",
	"function restartAnswered(",
	"function termHistoryPush(",
	"function termHistoryMove(",
	"function termScriptError(",
	"function termPreview(",
	"function termTimeoutError(",
	"function termResultLine(",
	"function termResultNotes(",
	"function termOutputAppend(",
	"function termBlock(",
	"function safeFileName(",
	"function defaultPushPath(",
	"function screenshotFileName(",
	"function openUrlError(",
	"function wipeNameMatches(",
	"function splitArgs(",
	"function joinArgs(",
	"function osVersionWarning(",
	"function ownersText(",
	"function ownerStatusText(",
	"function byodImageWarning(",
	"function snapshotNameError(",
	"function serialError(",
	"function configPatchFromForm(",
	"function phoneError(",
	"function smsError(",
	"function batteryError(",
	"function geoError(",
	"function enrollLinkError(",
	"function launchAgentStatusText(",
	"function launchAgentErrorText(",
	"function autoEnrollPart(",
	"function autoEnrollAllowed(",
}

func page(t *testing.T) string {
	t.Helper()
	if len(Index) == 0 {
		t.Fatal("Index is empty")
	}
	return string(Index)
}

func idCounts(s string) map[string]int {
	counts := map[string]int{}
	for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(s, -1) {
		counts[m[1]]++
	}
	return counts
}

func TestIndexIsEmbeddedHTML(t *testing.T) {
	s := page(t)
	if !strings.HasPrefix(s, "<!DOCTYPE html>") {
		t.Fatal("Index does not start with <!DOCTYPE html>")
	}
	if !strings.Contains(s, "</html>") {
		t.Fatal("Index has no closing </html>")
	}
}

func TestStylesheetIsTartOvenCopy(t *testing.T) {
	s := page(t)
	start := strings.Index(s, "<style>")
	end := strings.Index(s, additionsMarker)
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("stylesheet block not found (style at %d, marker at %d)", start, end)
	}
	sum := sha256.Sum256([]byte(s[start:end]))
	if got := hex.EncodeToString(sum[:]); got != stylesheetSHA256 {
		t.Fatalf("the copied Tart Oven stylesheet changed (sha256 %s, want %s). "+
			"Put new CSS after the %q marker instead.", got, stylesheetSHA256, additionsMarker)
	}
}

func TestAdditionsInsideStyleBlock(t *testing.T) {
	s := page(t)
	if strings.Count(s, additionsMarker) != 1 {
		t.Fatalf("the additions marker must appear exactly once")
	}
	marker := strings.Index(s, additionsMarker)
	closeStyle := strings.Index(s, "</style>")
	if closeStyle < marker {
		t.Fatal("the additions block must sit inside the <style> element")
	}
}

func TestPageIDsPresentOnce(t *testing.T) {
	counts := idCounts(page(t))
	for _, id := range pageIDs {
		if counts[id] != 1 {
			t.Errorf("element id %q appears %d times, want 1", id, counts[id])
		}
	}
}

func TestScriptLookupsExistInMarkup(t *testing.T) {
	s := page(t)
	counts := idCounts(s)
	ref := regexp.MustCompile(`\$\('([^']+)'\)`)
	seen := map[string]bool{}
	for _, m := range ref.FindAllStringSubmatch(s, -1) {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		if counts[m[1]] != 1 {
			t.Errorf("script looks up element %q, found %d in markup", m[1], counts[m[1]])
		}
	}
	if len(seen) < 40 {
		t.Errorf("found only %d element lookups; the script should use many", len(seen))
	}
}

func TestEndpointsUsed(t *testing.T) {
	s := page(t)
	for _, p := range endpoints {
		if !strings.Contains(s, p) {
			t.Errorf("page does not call %s", p)
		}
	}
	for _, ev := range []string{"addEventListener('state'", "addEventListener('task'"} {
		if !strings.Contains(s, ev) {
			t.Errorf("page does not handle SSE event: %s", ev)
		}
	}
}

// TestUpdateBannerWiring: the update banner is checked at startup, after each
// reconnect and on every state event, and it is built with DOM calls, never innerHTML.
func TestUpdateBannerWiring(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, "async function loadUpdate() {") {
		t.Fatal("loadUpdate is not defined")
	}
	calls := map[string]string{
		"startup":     `loadPrereq\(\);\n  loadUpdate\(\);`,
		"reconnect":   `es\.onopen = \(\) => \{[^}]*loadUpdate\(\);`,
		"state event": `addEventListener\('state', \(\) => \{[^}]*loadUpdate\(\);`,
	}
	for name, pat := range calls {
		if !regexp.MustCompile(pat).MatchString(s) {
			t.Errorf("loadUpdate is not called on %s", name)
		}
	}
	start := strings.Index(s, "function renderUpdateBanner(info) {")
	if start < 0 {
		t.Fatal("renderUpdateBanner is not defined")
	}
	end := strings.Index(s[start:], "\n}\n")
	if end < 0 {
		t.Fatal("renderUpdateBanner has no closing brace line")
	}
	body := s[start : start+end]
	if strings.Contains(body, "innerHTML") {
		t.Error("renderUpdateBanner must build the banner without innerHTML")
	}
	for _, want := range []string{"id: 'updateBanner'", "class: 'toast update-banner'"} {
		if !strings.Contains(body, want) {
			t.Errorf("renderUpdateBanner does not contain %q", want)
		}
	}
	// Dismiss must name the version the user saw, so the server hides only that one.
	dismiss := regexp.MustCompile(`apiFetch\('/api/update/dismiss', \{ latest: box\.dataset\.latest \}\)`)
	if !dismiss.MatchString(body) {
		t.Error("the update banner close handler must POST /api/update/dismiss with latest taken from the banner it shows")
	}
	if strings.Contains(body, "'/api/update/dismiss', {}") {
		t.Error("the update banner close handler must not dismiss without the version shown")
	}
}

func TestNoExternalResources(t *testing.T) {
	s := page(t)
	// The enrollment link prefix is text the page sends to the device (open-url), not a request the page
	// makes. This one line is the only https string allowed outside a data: URI.
	allowed := "const ENROLL_LINK_PREFIX = '" + enrollprofiles.LinkPrefix + "';"
	for _, bad := range []string{"http://", "https://", "@import", "<link rel=\"stylesheet\"", "<script src"} {
		// The favicon and the chevrons in the copied CSS carry the SVG namespace
		// inside data: URIs. Those are the only allowed occurrences.
		stripped := regexp.MustCompile(`data:[^"]*"`).ReplaceAllString(s, "")
		stripped = strings.ReplaceAll(stripped, allowed, "")
		if strings.Contains(stripped, bad) {
			t.Errorf("page contains %q outside a data: URI; it must make no external requests", bad)
		}
	}
	for _, m := range regexp.MustCompile(`url\(([^)]{0,8})`).FindAllStringSubmatch(s, -1) {
		if !strings.HasPrefix(m[1], `"data:`) {
			t.Errorf("url(%s) is not a data: URI", m[1])
		}
	}
	if regexp.MustCompile(`\ssrc\s*=`).MatchString(s) {
		t.Error("page has a src attribute; scripts and images must be inline")
	}
}

// TestNoEmoji: house style bans emoji on controls, with one exception that
// the user asked for (2026-11-24): the rocket on the Launch Setup Wizard button,
// as in Tart Oven. That exception is removed before the scan, so any other
// emoji still fails.
func TestNoEmoji(t *testing.T) {
	const rocketButton = "🚀 Launch Setup Wizard"
	s := page(t)
	if strings.Count(s, rocketButton) != 1 || !strings.Contains(s, `id="launchWizardBtn" class="ghost">`+rocketButton+`</button>`) {
		t.Error("the rocket emoji is allowed only once, on the Launch Setup Wizard button")
	}
	s = strings.Replace(s, rocketButton, "Launch Setup Wizard", 1)
	for i, r := range s {
		if !utf8.ValidRune(r) {
			t.Fatalf("invalid rune at byte %d", i)
		}
		if (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x2B00 && r <= 0x2BFF) || r == 0xFE0F {
			t.Errorf("page contains an emoji or pictograph %U at byte %d (house style: no emoji on controls)", r, i)
		}
	}
}

// TestCollapsiblePanelsMatchTartOven pins the panels that collapse. Tart Oven
// has no collapsible Performance panel, so it stays open. The
// keyboard and state rules are in index_ui_test.js.
func TestCollapsiblePanelsMatchTartOven(t *testing.T) {
	s := page(t)
	// Add-Ons is visible so its agentic AI switch shows.
	if got := strings.Count(s, `class="panel collapsible" id="`) + strings.Count(s, `class="panel collapsible hidden" id="`) + strings.Count(s, `class="panel collapsible agent-off" id="`); got != 12 {
		t.Errorf("want 12 collapsible panels, got %d", got)
	}
	if !strings.Contains(s, `class="panel collapsible agent-off" id="panel-agent-access" data-agent>`) {
		t.Error("panel-agent-access must be collapsible (agent-off, data-agent) like the other panels")
	}
	if !strings.Contains(s, `class="panel collapsible" id="panel-addons"`) {
		t.Error("panel-addons must be collapsible and visible so its agentic AI switch shows")
	}
	for _, id := range []string{"panel-setup-wizard", "prereqPanel", "panelScheduler", "panelServer", "panelLogs", "panelActivity", "panelHistory", "panel-create-device", "imagesPanel", "panel-enroll-profiles"} {
		if !strings.Contains(s, `class="panel collapsible" id="`+id+`"`) {
			t.Errorf("panel %q must be collapsible", id)
		}
	}
	if strings.Contains(s, `id="panelLimits"`) {
		t.Error("the Limits panel is gone: Max running devices sits in Android SDK Settings")
	}
	if !strings.Contains(s, "\n  initCollapsiblePanels();\n") {
		t.Error("init() must call initCollapsiblePanels")
	}
	own := s[strings.Index(s, additionsMarker):]
	if !strings.Contains(own, ".dy-kv-gap { margin-bottom: 18px; }") || !strings.Contains(s, `class="kv-section dy-kv-gap"`) {
		t.Error("Server Settings needs an 18px gap below its read-only details, from a class below the additions marker")
	}
	for _, gone := range []string{"Host architecture", "cfgArch", "Active address", "A new address applies"} {
		if strings.Contains(s, gone) {
			t.Errorf("page still has %q, which was removed from Server Settings", gone)
		}
	}
}

// TestCreateDeviceFormMovesBetweenSectionAndModal pins the one Create Device form. It sits in Image
// Management (#panel-create-device). The dashboard window moves it into #createDeviceSlot while open and
// moves it back on close. The window keeps its title, its × and its backdrop. Cancel shows only in the
// window, and every close path goes through closeCreateDeviceModal.
func TestCreateDeviceFormMovesBetweenSectionAndModal(t *testing.T) {
	s := page(t)
	imagesAt := strings.Index(s, `id="tab-images"`)
	configAt := strings.Index(s, `id="tab-config"`)
	panelAt := strings.Index(s, `class="panel collapsible" id="panel-create-device"`)
	formAt := strings.Index(s, `id="createDeviceForm"`)
	if imagesAt < 0 || configAt < 0 || panelAt < 0 || formAt < 0 {
		t.Fatal("tab-images, tab-config, panel-create-device and createDeviceForm must all be in the markup")
	}
	imagesPanelAt := strings.Index(s, `id="imagesPanel"`)
	if !(imagesAt < panelAt && panelAt < imagesPanelAt && imagesPanelAt < configAt) {
		t.Error("the Create Device section must sit in the Image Management tab, above the System Images panel")
	}
	if !strings.Contains(s[panelAt:formAt], "<h2>Create Device</h2>") {
		t.Error("the inline Create Device section needs the heading \"Create Device\" above its form")
	}

	modalAt := strings.Index(s, `id="createDeviceModal"`)
	modalEnd := strings.Index(s, `MODAL: DELETE DEVICE`)
	if modalAt < 0 || modalEnd < modalAt {
		t.Fatal("createDeviceModal must come before the delete device modal")
	}
	modal := s[modalAt:modalEnd]
	if strings.Contains(modal, `id="createDeviceForm"`) {
		t.Error("the form must not sit inside the Create Device window in the markup: it moves there only while open")
	}
	for _, want := range []string{
		`<div class="modal-backdrop" data-close="createDeviceModal"></div>`,
		`id="createDeviceTitle">Create Device</h3>`,
		`<div id="createDeviceSlot"></div>`,
	} {
		if !strings.Contains(modal, want) {
			t.Errorf("the Create Device window is missing %q", want)
		}
	}
	if strings.Index(modal, `<div class="modal-content"`) > strings.Index(modal, `id="createDeviceSlot"`) {
		t.Error("the form slot must sit inside the window's content box")
	}

	cancelAt := strings.Index(s, `id="createDeviceCancelBtn" class="ghost hidden" data-close="createDeviceModal"`)
	if cancelAt < formAt || cancelAt > strings.Index(s[formAt:], "</form>")+formAt {
		t.Error("Cancel must be a button inside the form, hidden until the form moves into the window")
	}
	if strings.Count(s, `id="createDeviceCancelBtn"`) != 1 {
		t.Error("there must be exactly one Cancel for the form")
	}

	for _, want := range []string{
		"function moveCreateForm(inModal) {",
		"const target = inModal ? $('createDeviceSlot') : $('panel-create-device');",
		"$('createDeviceCancelBtn').classList.toggle('hidden', !inModal);",
		"function openCreateDeviceModal(opener, sourceId) {",
		"moveCreateForm(true);",
		"openModal('createDeviceModal', opener, $('newName'));",
		"function closeCreateDeviceModal() {",
		"moveCreateForm(false);",
		"if (id === 'createDeviceModal') { closeCreateDeviceModal(); return; }",
		"closeCreateDeviceModal();\n    loadDevices();",
		"$('createDeviceBtn').addEventListener('click', e => openCreateDeviceModal(e.currentTarget));",
		"$('emptyCreateBtn').addEventListener('click', e => openCreateDeviceModal(e.currentTarget));",
		"$('createDeviceForm').addEventListener('submit', submitCreateDevice);",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Create Device form movement is missing %q", want)
		}
	}
	for _, gone := range []string{"openCreateDevice(", "closeModal('createDeviceModal')"} {
		if strings.Contains(s, gone) {
			t.Errorf("page still calls %q: the window must open and close through openCreateDeviceModal and closeCreateDeviceModal", gone)
		}
	}
}

// TestCreateDeviceFieldsShareOneRow pins the layout: source, name and count share one responsive .grid
// (it wraps on narrow windows), system image and device profile sit in a second .grid, memory and disk in
// a third. The image and size rows are hidden in clone mode and the source row in create mode. Each error
// paragraph stays inside its field's cell, and the Create Device window is 760px wide.
func TestCreateDeviceFieldsShareOneRow(t *testing.T) {
	s := page(t)
	formAt := strings.Index(s, `id="createDeviceForm"`)
	if formAt < 0 {
		t.Fatal("createDeviceForm is missing from the markup")
	}
	form := s[formAt : formAt+strings.Index(s[formAt:], "</form>")]
	firstRowAt := strings.Index(form, `<div class="grid">`)
	imageRowAt := strings.Index(form, `<div class="grid" id="createImageFields" style="margin-top: 14px;">`)
	sizeRowAt := strings.Index(form, `<div class="grid" id="createSizeFields" style="margin-top: 14px;">`)
	if firstRowAt < 0 || imageRowAt < firstRowAt || sizeRowAt < imageRowAt {
		t.Fatal("the create form needs a .grid row for source, name and count, then image and profile, then memory and disk")
	}
	firstRow := form[firstRowAt:imageRowAt]
	imageRow := form[imageRowAt:sizeRowAt]
	sizeRow := form[sizeRowAt:]
	for _, want := range []string{`id="cloneSourceField"`, `id="newName"`, `id="newCount"`,
		`id="cloneSourceError"`, `id="newNameError"`, `id="newCountError"`, `id="cloneRandSerialField"`} {
		if !strings.Contains(firstRow, want) {
			t.Errorf("%s must sit in the first .grid row", want)
		}
	}
	for _, want := range []string{`id="newImage"`, `id="newProfile"`, `id="newImageError"`, `id="newProfileError"`} {
		if !strings.Contains(imageRow, want) || strings.Contains(firstRow, want) {
			t.Errorf("%s must sit in the image and profile .grid row", want)
		}
	}
	for _, want := range []string{`id="newRam"`, `id="newDisk"`} {
		if !strings.Contains(sizeRow, want) || strings.Contains(firstRow+imageRow, want) {
			t.Errorf("%s must sit in the memory and disk .grid row", want)
		}
	}

	modalAt := strings.Index(s, `id="createDeviceModal"`)
	modalEnd := strings.Index(s, `MODAL: DELETE DEVICE`)
	if modalAt < 0 || modalEnd < modalAt {
		t.Fatal("createDeviceModal must come before the delete device modal")
	}
	if !strings.Contains(s[modalAt:modalEnd], `<div class="modal-content" style="width: 760px; max-width: 92vw;">`) {
		t.Error("the Create Device window must be 760px wide (max-width 92vw) so three fields fit on one row")
	}
}

// TestCreateDeviceCloneModeMarkupAndWiring pins the clone and batch parts of the Create Device form: the
// segmented control with its two buttons, the source select, the name template with its help tip, the
// count, the button labels, and the two submit paths (one device through /api/device/create, the rest
// through /api/device/batch).
func TestCreateDeviceCloneModeMarkupAndWiring(t *testing.T) {
	s := page(t)
	formAt := strings.Index(s, `id="createDeviceForm"`)
	if formAt < 0 {
		t.Fatal("createDeviceForm is missing from the markup")
	}
	form := s[formAt : formAt+strings.Index(s[formAt:], "</form>")]
	for _, want := range []string{
		`<div class="segmented-control"`,
		`id="createModeCloneBtn" aria-pressed="false">Clone from template</button>`,
		`id="createModeImageBtn" aria-pressed="false">Create from image</button>`,
		`<div class="field" id="cloneSourceField">`,
		`<label for="cloneSource">Source device / template</label>`,
		`<select id="cloneSource"`,
		`<label for="newName">Name template<button type="button" id="nameTemplateHelpBtn" class="help-tip"`,
		`id="newName" placeholder="pixel-$AUTONUM"`,
		`data-help="Use $AUTONUM for the next free number and $RAND8 for 8 random characters. Blank means $RAND8."`,
		`<label for="newCount">How many to create</label>`,
		`<input type="number" id="newCount" value="1" min="1" max="20" step="1"`,
		`<div class="toggle-item" id="cloneRandSerialField" style="margin-top: 14px;">`,
		`<input type="checkbox" id="cloneRandSerial" checked>`,
		`<span>Random serial<button type="button" id="cloneRandSerialHelpBtn" class="help-tip" aria-label="About random serial" aria-expanded="false" data-help="Off keeps the template's serial number. The two devices then cannot run at the same time.">?</button></span>`,
		`id="newSubmitBtn">Create Device</button>`,
	} {
		if !strings.Contains(form, want) {
			t.Errorf("Create Device form is missing %q", want)
		}
	}
	if strings.Contains(form, `<label for="newName">Name</label>`) {
		t.Error("the name field is labelled Name template now, not Name")
	}
	if strings.Count(s, `id="cloneSource"`) != 1 || strings.Count(s, `id="newCount"`) != 1 {
		t.Error("cloneSource and newCount must each appear once in the page")
	}

	for _, want := range []string{
		"let createDeviceMode = 'create';",
		"function setCreateDeviceMode(mode) {",
		"$('createModeCloneBtn').addEventListener('click', () => setCreateDeviceMode('clone'));",
		"$('createModeImageBtn').addEventListener('click', () => setCreateDeviceMode('create'));",
		"$('newCount').addEventListener('input', updateCreateSubmitLabel);",
		"const sources = cloneSourceChoices(model.devices);",
		"fillSelect($('cloneSource'), sources.map(d => ({ value: d.id, label: cloneSourceLabel(d) })), sourcePlaceholder, '');",
		"$('cloneSourceField').classList.toggle('hidden', !clone);",
		"$('cloneRandSerialField').classList.toggle('hidden', !clone);",
		"$('cloneRandSerial').checked = true;",
		"randomSerial: $('cloneRandSerial').checked,",
		"body.randomSerial = f.randomSerial !== false;",
		"$('createImageFields').classList.toggle('hidden', clone);",
		"$('createSizeFields').classList.toggle('hidden', clone);",
		"textContent = 'Clone Devices';",
		"'Create Devices' : 'Create Device';",
		"const single = !clone && countErr === '' && Number(countRaw) === 1 && name.trim() !== '' && !name.includes('$');",
		"if (single) return submitOneDevice();",
		"const sourceErr = clone && !$('cloneSource').value ? 'Choose a stopped device to clone from.' : '';",
		"const nameErr = validateNameTemplate(name);",
		"const res = await apiFetch('/api/device/batch', body);",
		"toast('Create devices', 'Started creating ' + names.length + ' device(s): ' + names.join(', ') + '. They appear in the table as they are ready; Activity shows progress.', 'ok');",
		"await apiFetch('/api/device/create', {",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Create Device clone wiring is missing %q", want)
		}
	}
}

func TestNoEmDashInText(t *testing.T) {
	s := page(t)
	// The copied stylesheet is Tart Oven's and is pinned by hash; check our own text only.
	own := s[strings.Index(s, additionsMarker):]
	if strings.Contains(own, "—") {
		t.Error("the DroidYard markup or script contains an em dash (D-7)")
	}
}

func TestBothThemesPresent(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, `[data-theme="light"]`) {
		t.Error("the stylesheet has no light theme rules")
	}
	if !strings.Contains(s, "setAttribute('data-theme'") {
		t.Error("the script does not switch data-theme")
	}
	if !strings.Contains(s, `id="themeToggle"`) {
		t.Error("the theme toggle is missing")
	}
	if !strings.Contains(s, "localStorage.setItem('theme'") {
		t.Error("the theme is not saved under the key \"theme\"")
	}
}

func TestTabOrder(t *testing.T) {
	s := page(t)
	want := []string{"dashboard", "performance", "images", "config", "logs", "guide"}
	var got []string
	for _, m := range regexp.MustCompile(`<button class="tabbtn[^"]*" data-tab="([a-z]+)"`).FindAllStringSubmatch(s, -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("tab order = %v, want %v", got, want)
	}
}

func TestDeviceNamesAreNeverParsedAsHTML(t *testing.T) {
	s := page(t)
	// Server text (device names, errors, logs) is placed with textContent through el().
	// The one innerHTML assignment is the guide, whose markdown renderer escapes everything.
	if n := strings.Count(s, ".innerHTML ="); n != 1 {
		t.Errorf("found %d innerHTML assignments, want exactly 1 (the guide)", n)
	}
	if !strings.Contains(s, "$('guideBody').innerHTML = renderMarkdown(text);") {
		t.Error("the single innerHTML assignment must be the guide's escaped markdown")
	}
	for _, bad := range []string{"insertAdjacentHTML", "outerHTML =", "document.write(", "eval("} {
		if strings.Contains(s, bad) {
			t.Errorf("page uses %s, which can run markup from the server", bad)
		}
	}
	if !strings.Contains(s, "text: d.name") {
		t.Error("device names must be set with text: (textContent), not as markup")
	}
}

// TestTerminalMarkupAndGuards pins the terminal: the row button and menu item, the exec call, the
// text-only output, the reply guard that drops a late answer for another device, and Escape.
func TestTerminalMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"text: '>_'",
		"disabled: busy || d.state !== 'running'",
		`id="termScriptBtn">Run script…</button>`,
		"apiFetch('/api/device/exec', { id: id, command: command, timeoutSec: timeoutSec })",
		"if (gen !== termGen) return;",
		"termSess.busy || !running",
		"$('termTitle').textContent = 'Terminal: ' + d.name;",
		"$('termOut').textContent = termSess.out;",
		"termStatusSet(e.message, 'red');",
		"const TERM_SCRIPT_MAX = 60 * 1024;",
		"termTimeoutError($('termTimeout').value)",
		"timeoutSec: timeoutSec })",
		`accept=".sh,.txt,text/plain"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("terminal is missing %q", want)
		}
	}
	// Escape closes the modal through the page-wide handler, which skips sticky modals.
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, `id="termModal"`) && strings.Contains(line, "data-sticky") {
			t.Error("the terminal modal must not be sticky, or Escape will not close it")
		}
	}
}

// termModalBlock is the Terminal modal markup, from its opening tag to the next modal.
func termModalBlock(t *testing.T, s string) string {
	t.Helper()
	from := strings.Index(s, `<div id="termModal"`)
	to := strings.Index(s, "<!-- ================= MODAL: STOP OR RESTART SERVER")
	if from < 0 || to < from {
		t.Fatal("the Terminal modal block was not found")
	}
	return s[from:to]
}

// funcBody is the text of one top-level JavaScript function, from its signature to the closing brace.
func funcBody(t *testing.T, s, signature string) string {
	t.Helper()
	from := strings.Index(s, signature)
	if from < 0 {
		t.Fatalf("%s not found", signature)
	}
	to := strings.Index(s[from:], "\n}\n")
	if to < 0 {
		t.Fatalf("%s has no closing brace", signature)
	}
	return s[from : from+to]
}

// TestDeviceTableShowsInternetAndManagement pins the device table columns. Created leaves the table (it
// stays in the Details window), Internet and Management take its place, and a saved sort key that is no
// longer a column falls back to the default sort.
func TestDeviceTableShowsInternetAndManagement(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		`<col data-col="internet"><col data-col="image">`,
		`<col data-col="serial"><col data-col="management"><col data-col="timer"><col data-col="lastRun"><col data-col="actions">`,
		`<th data-sort="internet">Internet</th>`,
		`<th data-sort="management">MDM</th>`,
		"const DEVICE_COLS = 11;",
		"const SORT_KEYS = ['name', 'state', 'port', 'image', 'profile', 'serial', 'internet', 'management', 'timer', 'lastRun'];",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("device table is missing %q", want)
		}
	}
	if strings.Contains(s, `data-sort="created"`) || strings.Contains(s, `data-col="created"`) {
		t.Error("the device table still has a Created column")
	}
	if !strings.Contains(funcBody(t, s, "function loadSortState("), "SORT_KEYS.includes(s.key)") {
		t.Error("loadSortState must reject a saved key that is not in SORT_KEYS")
	}
}

// TestSerialColumnReplacesRamDisk pins the Serial column that sits where RAM / Disk was (after Profile, before
// Management): its sort key, its default width, and a cell that shows the saved serial or a muted dash.
func TestSerialColumnReplacesRamDisk(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		`<col data-col="profile"><col data-col="serial"><col data-col="management">`,
		`<th data-sort="profile">Profile</th><th data-sort="serial">Serial</th><th data-sort="management">MDM</th>`,
		"serial: 160",
		"state: 130, port: 100, internet: 130",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("device table is missing %q", want)
		}
	}
	for _, gone := range []string{`data-col="ram"`, `data-sort="ram"`, "RAM / Disk", "formatRamDisk(d)"} {
		if strings.Contains(s, gone) {
			t.Errorf("the device table still has %q", gone)
		}
	}
	if !strings.Contains(funcBody(t, s, "function deviceSortValue("), "case 'serial': return device.serial ? String(device.serial).toLowerCase() : null;") {
		t.Error("deviceSortValue must sort Serial case-insensitively with an empty serial last")
	}
	if !strings.Contains(funcBody(t, s, "function deviceRow("), "d.serial ? el('span', { class: 'ip', text: String(d.serial) }) : el('span', { class: 'muted', text: '-' })") {
		t.Error("the Serial cell must show d.serial in the Port cell's monospace style, or a muted dash when it is empty")
	}
}

// TestStaleProbeCellsAreGreyed pins how a last known Internet or Management value is drawn: a stale cell is
// plain muted text with its title, and only a fresh Yes, No or Enrolled gets a coloured badge.
func TestStaleProbeCellsAreGreyed(t *testing.T) {
	s := page(t)
	row := funcBody(t, s, "function deviceRow(")
	for _, want := range []string{
		"const internetTd = statusTd(internetCell(d));",
		"const managementTd = statusTd(managementCell(d));",
		"d.status ? statusLineNode(channelLine(cell)) : el('span', { class: 'muted', text: cell.text })",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("deviceRow is missing %q", want)
		}
	}
	// A stale cell keeps its dot and label and gets the last-known class, which fades it (CSS .last-known).
	line := funcBody(t, s, "function channelLine(")
	for _, want := range []string{
		"wrapper: 'access-line' + (cell.stale ? ' last-known' : '')",
		"title: cell.title || null",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("channelLine is missing %q", want)
		}
	}
	if !strings.Contains(s, ".last-known { opacity: .45; }") {
		t.Error("the .last-known fade rule is missing")
	}
	for _, want := range []string{
		"if (probeStale(device)) { cell.stale = true; cell.title = staleTitle(''); }",
		"if (probeStale(device) && v !== 'enrolling') { cell.stale = true; cell.title = staleTitle(cell.title); }",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("stale cells are missing %q", want)
		}
	}
	if !strings.Contains(s, "(last known, device is not running)") {
		t.Error("the stale title note is missing")
	}
}

// TestMDMColumnHeaderAndLabels pins the MDM column: its header text (the sort key stays 'management' internally),
// the Enrolled / Enrolling / Not enrolled labels, and the enrollment profile name as a second line under Enrolled.
// The second line is wired through channelLine's sub and statusLineNode, and is never drawn for a stopped device.
func TestMDMColumnHeaderAndLabels(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, `<th data-sort="management">MDM</th>`) {
		t.Error("the device table header must read MDM")
	}
	if strings.Contains(s, `<th data-sort="management">Management</th>`) {
		t.Error("the device table header must read MDM, not Management")
	}
	cell := funcBody(t, s, "function managementCell(")
	for _, want := range []string{
		"{ text: 'Enrolled', tone: 'ok', title: detail }",
		"{ text: 'Not enrolled', tone: 'bad', title: detail }",
		"{ text: 'Enrolling', tone: 'warn', title: detail }",
		"const profile = String(device.enrollProfile || '');",
		"if (v === 'managed' && profile && !probeStale(device)) cell.sub = { text: profile, title: profile };",
	} {
		if !strings.Contains(cell, want) {
			t.Errorf("managementCell is missing %q", want)
		}
	}
	for _, gone := range []string{"'Managed'", "'Not managed'"} {
		if strings.Contains(cell, gone) {
			t.Errorf("managementCell still has the old label %s", gone)
		}
	}
	if !strings.Contains(funcBody(t, s, "function channelLine("), "if (cell.sub) line.sub = cell.sub;") {
		t.Error("channelLine must pass the sub line through only when the cell has one")
	}
	node := funcBody(t, s, "function statusLineNode(")
	for _, want := range []string{
		"if (!line.sub) return row;",
		"el('div', { class: 'mdm-url', title: line.sub.title, text: line.sub.text })",
	} {
		if !strings.Contains(node, want) {
			t.Errorf("statusLineNode is missing %q", want)
		}
	}
	if !strings.Contains(s, ".vm-table .mdm-url { max-width: 100%; }") {
		t.Error("the profile name must be cut at the fixed column width: the .vm-table .mdm-url rule is missing from the additions block")
	}
	if !strings.Contains(funcBody(t, s, "function ownerStatusText("), "'Enrolled. The owner lines are below.' : 'Not enrolled'") {
		t.Error("the Details window must say Enrolled and Not enrolled")
	}
}

// TestEnrollingManagementIsAmber pins the MDM cell's enrolling state: channelLine maps the warn tone to
// the amber dot and label classes, and the label's amber rule sits in the DroidYard additions block (the
// stylesheet copy above the marker is pinned by sha256 and cannot change).
func TestEnrollingManagementIsAmber(t *testing.T) {
	s := page(t)
	cell := funcBody(t, s, "function managementCell(")
	if !strings.Contains(cell, "{ text: 'Enrolling', tone: 'warn', title: detail }") {
		t.Error("managementCell must show an enrollment in progress as Enrolling with tone warn")
	}
	line := funcBody(t, s, "function channelLine(")
	for _, want := range []string{
		"tone === 'warn' ? 'amber'",
		"tone === 'warn' ? 'warn'",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("channelLine is missing %q", want)
		}
	}
	if !strings.Contains(s, ".ssh-dot.amber { background: var(--amber);") {
		t.Error("the amber dot rule .ssh-dot.amber is missing from the copied stylesheet")
	}
	rule := ".ssh-status-label.warn { color: var(--amber); }"
	at := strings.Index(s, rule)
	if at < 0 {
		t.Fatalf("the amber label rule %q is missing", rule)
	}
	if at < strings.Index(s, additionsMarker) {
		t.Error("the amber label rule must sit in the DroidYard additions block, after the marker")
	}
}

// TestTerminalControlPanel pins the device buttons in the Terminal modal: exactly ten buttons in two rows of
// five (Run script is the fifth of row 1, Screen off starts row 2), Back gone, the Clear button beside Run,
// the timeout field kept out of the Terminal modal, and the five-column wrapper.
func TestTerminalControlPanel(t *testing.T) {
	s := page(t)
	modal := termModalBlock(t, s)
	controls := []struct{ id, label, class string }{
		{"termCtlInstall", "Install APK…", "ghost"},
		{"termCtlShot", "Screenshot", "ghost"},
		{"termCtlPush", "Push file…", "ghost"},
		{"termCtlUrl", "Open URL…", "ghost"},
		{"termScriptBtn", "Run script…", "ghost"},
		{"termCtlScreenOff", "Screen off", "ghost"},
		{"termCtlWake", "Wake", "ghost"},
		{"termCtlHome", "Home", "ghost"},
		{"termCtlReboot", "Reboot", "ghost"},
		{"termCtlWipe", "Wipe…", "danger"},
	}
	for _, c := range controls {
		want := `<button type="button" class="` + c.class + `" id="` + c.id + `">` + c.label + `</button>`
		if !strings.Contains(modal, want) {
			t.Errorf("the Terminal modal is missing the control %q", want)
		}
	}
	if strings.Contains(s, "termCtlBack") {
		t.Error("the Back control must be gone from the page")
	}
	wrapperAt := strings.Index(modal, `<div class="term-controls" role="group"`)
	if wrapperAt < 0 {
		t.Fatal("the Terminal modal has no device control wrapper")
	}
	panel := modal[wrapperAt:]
	if n := strings.Count(panel, "<button "); n != len(controls) {
		t.Errorf("the device control wrapper has %d buttons, want %d", n, len(controls))
	}
	last := -1
	for _, c := range controls {
		at := strings.Index(panel, `id="`+c.id+`"`)
		if at <= last {
			t.Errorf("the control %q is missing or out of order (want ten buttons: row 1 Install, Screenshot, Push, Open URL, Run script; row 2 Screen off, Wake, Home, Reboot, Wipe)", c.id)
		}
		last = at
	}
	// Order: output, command input (with Clear after Run), then the device controls.
	out := strings.Index(modal, `id="termOut"`)
	input := strings.Index(modal, `<div class="term-input">`)
	run := strings.Index(modal, `id="termRun"`)
	clear := strings.Index(modal, `id="termClear"`)
	if out < 0 || input < out || run < input || clear < run || wrapperAt < clear {
		t.Error("the Terminal modal must read: output, command input with Run then Clear, then the device controls")
	}
	if strings.Contains(modal[input:wrapperAt], "termScriptBtn") {
		t.Error("Run script must sit in the device control panel, not in the prompt line")
	}
	// The timeout field moved to the Edit device modal; the terminal still reads it there by id.
	if strings.Contains(modal, `id="termTimeout"`) || strings.Contains(modal, "term-tools") {
		t.Error("the timeout field and its row must not be in the Terminal modal (it lives in Edit device)")
	}
	if !strings.Contains(modal, `id="termScriptFile"`) {
		t.Error("the hidden script file input must stay in the Terminal modal")
	}
	own := s[strings.Index(s, additionsMarker):]
	if !strings.Contains(own, ".term-controls { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr));") {
		t.Error("the control panel needs a five-column grid rule below the additions marker")
	}
	// Clear and Run share one size rule below the marker, and Run has no inline padding that would override it.
	if !strings.Contains(own, "#termRun, #termClear { padding: 6px 14px; font-size: 13px; height: 30px; }") {
		t.Error("Clear and Run need one shared size rule below the additions marker")
	}
	if strings.Contains(modal, `id="termRun" style=`) || strings.Contains(modal, `id="termClear" style=`) {
		t.Error("Run and Clear must not carry inline sizes: the shared rule sets them")
	}
}

// TestTerminalActionModalStacksAndEscape pins how the action modal sits over the Terminal. The action modal comes
// before the Terminal in the DOM and every modal has z-index 1000, so a rule below the marker lifts it while the
// Terminal is open. Escape and Tab act only on the top modal, so one key press never closes both.
func TestTerminalActionModalStacksAndEscape(t *testing.T) {
	s := page(t)
	own := s[strings.Index(s, additionsMarker):]
	if !strings.Contains(own, "body:has(#termModal:not(.hidden)) #actionModal { z-index: 1100; }") {
		t.Error("the action modal needs a z-index above the Terminal, below the additions marker")
	}
	top := funcBody(t, s, "function topOpenModal(")
	if !strings.Contains(top, "getComputedStyle(m).zIndex") || !strings.Contains(top, ".modal:not(.hidden):not([data-sticky])") {
		t.Error("topOpenModal must pick the open modal with the highest z-index, skipping sticky ones")
	}
	if strings.Contains(s, "[data-sticky])')].pop()") {
		t.Error("Escape must not close the last modal in DOM order: use topOpenModal")
	}
	if !strings.Contains(s, "const open = topOpenModal();") {
		t.Error("the Escape handler must close topOpenModal() only")
	}
	trap := funcBody(t, s, "function trapTermFocus(")
	if !strings.Contains(trap, "topOpenModal() !== $('termModal')") {
		t.Error("the Terminal's Tab trap must act only while the Terminal is the top modal")
	}
	if !strings.Contains(s, "$('actionModal').addEventListener('keydown', trapActionFocus);") {
		t.Error("the action modal must register its own Tab trap")
	}
}

// TestTerminalTitleSpacing pins the space under the Terminal title: the empty hint and status lines take no
// margin, so only a shown hint or status line adds 8px before the output box.
func TestTerminalTitleSpacing(t *testing.T) {
	s := page(t)
	modal := termModalBlock(t, s)
	if strings.Contains(modal, `id="termStatus" style="display: flex; gap: 8px; flex-wrap: wrap; margin-bottom`) {
		t.Error("#termStatus must not carry an inline margin-bottom: it adds space when empty")
	}
	own := s[strings.Index(s, additionsMarker):]
	for _, want := range []string{
		".term-meta { margin-bottom: 0; }",
		".term-meta:has(> :not(.hidden)) { margin-bottom: 8px; }",
		"#termStatus:not(:empty) { margin-bottom: 8px; }",
	} {
		if !strings.Contains(own, want) {
			t.Errorf("the terminal title spacing is missing %q below the additions marker", want)
		}
	}
}

// TestDevicePropertiesActionsUseApplyStyle pins the Set battery and Send SMS buttons to the default blue
// button, the same as Apply in the same modal (no ghost class).
func TestDevicePropertiesActionsUseApplyStyle(t *testing.T) {
	s := page(t)
	settings := modalBlock(t, s, "settingsModal")
	apply := `<button type="button" id="setNetApply">Apply</button>`
	if !strings.Contains(settings, apply) {
		t.Fatalf("the Device properties modal is missing %q", apply)
	}
	for _, want := range []string{
		`<button type="button" id="setBatBtn">Set battery</button>`,
		`<button type="button" id="setSmsBtn">Send SMS</button>`,
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("the Device properties modal is missing %q (it must use the Apply style, no ghost class)", want)
		}
	}
}

// TestRowMenuHasNoDeviceActions pins the row menu after the move: the device actions and Details are gone, and the
// items that stay keep their order, with one separator before Delete.
func TestRowMenuHasNoDeviceActions(t *testing.T) {
	menu := funcBody(t, page(t), "function buildRowMenu(")
	for _, gone := range []string{"'Install APK…'", "'Screenshot'", "'Push file…'", "'Open URL…'", "'Screen off'", "'Wake'", "'Home'", "'Back'", "'Reboot'", "'Wipe…'", "'Details…'"} {
		if strings.Contains(menu, gone) {
			t.Errorf("the row menu still has %s", gone)
		}
	}
	last := -1
	for _, item := range []string{"'Run with arguments…'", "'Run headless'", "'Show log'", "'Device properties…'", "'Enrollment…'", "'Snapshots…'", "'Clone…'", "'Edit device…'", "sep()", "'Delete'"} {
		i := strings.Index(menu, item)
		if i <= last {
			t.Errorf("the row menu item %s is missing or out of order", item)
		}
		last = i
	}
	if n := strings.Count(menu, "sep()"); n != 1 {
		t.Errorf("the row menu has %d separators, want 1", n)
	}
}

// TestRunHeadlessMenuItem pins the Run headless row item: it is offered only for a stopped device, it is disabled
// while the device is busy, and it starts the device without a window through deviceCommand.
func TestRunHeadlessMenuItem(t *testing.T) {
	s := page(t)
	menu := funcBody(t, s, "function buildRowMenu(")
	for _, want := range []string{
		"const stopped = d.state === 'stopped';",
		"...(stopped ? [menuItem('Run headless', busy, () => deviceCommand(d, 'run', false))] : []),",
	} {
		if !strings.Contains(menu, want) {
			t.Errorf("the row menu is missing %q", want)
		}
	}
	if n := strings.Count(menu, "'Run headless'"); n != 1 {
		t.Errorf("the row menu has %d Run headless items, want 1", n)
	}
	if !strings.Contains(funcBody(t, s, "function runBody("), "window: headless !== true") {
		t.Error("runBody must send window false for a headless run")
	}
}

// TestDetailsModalIsGone pins the removal of the Details modal: its markup, its script and the app calls it made
// are not in the page any more.
func TestDetailsModalIsGone(t *testing.T) {
	s := page(t)
	for _, bad := range []string{
		`id="detailsModal"`,
		"openDetails",
		"detailsReset",
		"loadDetailsPackages",
		"renderDetailsApps",
		"initDeviceDetails",
		"Uninstall this app?",
		"'/api/device/packages?id='",
		"'/api/device/start-app'",
		"'/api/device/uninstall'",
	} {
		if strings.Contains(s, bad) {
			t.Errorf("the Details modal is still in the page: %q", bad)
		}
	}
}

// TestTerminalControlEnabledRules pins the enabled rules of the control panel, which are the row menu's:
// every action but Wipe needs a running, idle device; Wipe is refused only while the device is stopping.
// The rules are set from termRefresh, so they follow the terminal opening and every device refresh.
func TestTerminalControlEnabledRules(t *testing.T) {
	s := page(t)
	rules := funcBody(t, s, "function termControlsRefresh(")
	for _, want := range []string{
		"const busy = !!d && !!model.pendingDevice[d.id];",
		"const offline = busy || !running;",
		"const wipeOff = !d || busy || d.state === 'stopping';",
		"].forEach(id => { $(id).disabled = offline; });",
		"$('termCtlWipe').disabled = wipeOff;",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("the control enabled rules are missing %q", want)
		}
	}
	if !strings.Contains(funcBody(t, s, "function termRefresh("), "termControlsRefresh(d, running);") {
		t.Error("termRefresh must set the control panel state")
	}
	if !strings.Contains(funcBody(t, s, "function renderDevices("), "termRefresh();") {
		t.Error("renderDevices must refresh the control panel when the device list changes")
	}
}

// TestTerminalControlsRunTheMenuActions pins what each control does: it keeps the terminal open, passes its own
// control button as the opener (so focus returns there when the action's modal closes), and then runs the action.
func TestTerminalControlsRunTheMenuActions(t *testing.T) {
	s := page(t)
	control := funcBody(t, s, "function termControl(")
	if strings.Contains(control, "closeModal('termModal')") {
		t.Error("termControl must not close the terminal: the action's modal opens above it")
	}
	if !strings.Contains(control, "run(d, $(id));") {
		t.Error("termControl must pass its control button as the opener")
	}
	if strings.Contains(s, "function termRowMenuBtn(") {
		t.Error("termRowMenuBtn is unused now that the control button is the opener")
	}
	init := funcBody(t, s, "function initTerminal(")
	for _, want := range []string{
		"$('termCtlInstall').addEventListener('click', () => termControl('termCtlInstall', (d, btn) => pickFile('.apk', f => openInstall(d, f, btn))));",
		"termControl('termCtlShot', (d, btn) => openScreenshot(d, btn))",
		"termControl('termCtlPush', (d, btn) => openPush(d, btn))",
		"termControl('termCtlUrl', (d, btn) => openOpenUrl(d, btn))",
		"termControl('termCtlScreenOff', d => devicePower(d, 'screen-off', 'turn the screen off'))",
		"termControl('termCtlWake', d => devicePower(d, 'wake', 'wake the screen'))",
		"termControl('termCtlHome', d => devicePower(d, 'home', 'press Home'))",
		"termControl('termCtlReboot', (d, btn) => openReboot(d, btn))",
		"termControl('termCtlWipe', (d, btn) => openWipe(d, btn))",
	} {
		if !strings.Contains(init, want) {
			t.Errorf("the control panel wiring is missing %q", want)
		}
	}
}

// TestTerminalStatusShowsNotesNotExitLine pins the status under the device name. A finished
// command shows only its notes (timed out, cut short), never the exit line. The exit line stays
// in the transcript only. While a command runs the status says Running..., and a failed request
// shows its message in red.
func TestTerminalStatusShowsNotesNotExitLine(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"termStatusSet(termResultNotes(r).join(' '), '');",
		"if (r.timedOut) notes.push('The command timed out.');",
		"if (r.truncated) notes.push('The output was cut short at 1 MiB.');",
		"termStatusSet('Running...', '');",
		"if (gen === termGen) termStatusSet(e.message, 'red');",
		"termBlock(shown, String(r.output || ''), line)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("terminal status is missing %q", want)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if !strings.Contains(line, "termStatusSet(") {
			continue
		}
		if strings.Contains(line, "exit ") || strings.Contains(line, "termResultLine(") {
			t.Errorf("status line must not show the exit line: %s", strings.TrimSpace(line))
		}
	}
}

func TestPureHelpersPresent(t *testing.T) {
	s := page(t)
	begin := "// --- pure helpers begin ---"
	end := "// --- pure helpers end ---"
	bi := strings.Index(s, begin)
	ei := strings.Index(s, end)
	if bi < 0 || ei < bi {
		t.Fatal("pure helper block markers are missing or out of order")
	}
	block := s[bi:ei]
	for _, f := range pureHelpers {
		if !strings.Contains(block, f) {
			t.Errorf("pure helper block is missing %q", f)
		}
	}
}

func TestEveryListHasLoadingEmptyAndErrorStates(t *testing.T) {
	s := page(t)
	for _, text := range []string{
		"'Loading…'",
		"'No devices yet.'",
		"'No system images are available.'",
		"'Could not load devices. '",
		"'Could not load system images. '",
		"'Could not load prerequisites. '",
		"'Could not load the log. '",
		"'Could not load run history. '",
		"'Could not load activity. '",
		"'No recent activity.'",
		"'No runs recorded yet.'",
		"'Could not load the guide. '",
		"'Could not load the configuration. '",
		"'Could not load the scheduler status. '",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing state text %s", text)
		}
	}
}

func TestHouseStyleMarkupUsesTartClasses(t *testing.T) {
	s := page(t)
	for _, class := range []string{"panel", "table-shell", "table-wrap", "vm-table", "pin-l", "pin-r",
		"badge", "ghost", "danger", "big", "hidden", "title-count", "muted", "modal",
		"modal-backdrop", "modal-content", "modal-actions", "banner", "dot", "progress-spinner",
		"spinner-dot", "save-bar", "actions", "row-menu", "row-menu-list", "row-actions", "vm-ctl",
		"logbox", "markdown", "kv-list", "kv-row", "state", "row-running"} {
		if !strings.Contains(s, class) {
			t.Errorf("page never uses Tart Oven class %q", class)
		}
	}
}

// TestHeaderStatusIsEmptyWhenConnected pins the header status text. While the
// event stream is connected the #hmeta element must be empty. Text shows only
// for a problem. An empty text is valid, so the lookup must not fall back on
// the key name (a falsy "" would then show "connected").
func TestHeaderStatusIsEmptyWhenConnected(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, "connected: ''") {
		t.Error("setConnection must map the connected state to an empty header text")
	}
	if strings.Contains(s, "[kind] || kind") {
		t.Error("setConnection falls back on the key name, which shows \"connected\" when the text is empty")
	}
	if !strings.Contains(s, "'reconnecting'") {
		t.Error("the event stream must report a dropped connection as reconnecting")
	}
}

// TestServerLabelIsSavedValueOnly pins the header server label. It shows the
// saved label, trimmed, and nothing else. With no saved label the element stays
// hidden and empty, and the Mac's host name never fills it.
func TestServerLabelIsSavedValueOnly(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, `<span id="serverLabelDisplay" class="server-label hidden"></span>`) {
		t.Error("the header label must start hidden and empty")
	}
	start := strings.Index(s, "function renderServerLabel() {")
	if start < 0 {
		t.Fatal("renderServerLabel is missing")
	}
	end := strings.Index(s[start:], "\n}\n")
	if end < 0 {
		t.Fatal("renderServerLabel has no closing brace")
	}
	body := s[start : start+end]
	for _, want := range []string{
		"String(model.config.serverLabel).trim()",
		"$('serverLabelDisplay').textContent = label;",
		"$('serverLabelDisplay').classList.toggle('hidden', !label);",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("renderServerLabel must contain %q", want)
		}
	}
	for _, gone := range []string{"model.perf", "host.name", "hostName"} {
		if strings.Contains(body, gone) {
			t.Errorf("renderServerLabel must not read %q: the header label never falls back to the host name", gone)
		}
	}
}

// TestServerLabelSetsPageTitle pins the browser tab title. The page starts as
// DroidYard, and renderServerLabel sets it from the saved label so the tab
// follows the header.
func TestServerLabelSetsPageTitle(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, "<title>DroidYard</title>") {
		t.Error("the page must start with the title DroidYard")
	}
	start := strings.Index(s, "function renderServerLabel() {")
	if start < 0 {
		t.Fatal("renderServerLabel is missing")
	}
	end := strings.Index(s[start:], "\n}\n")
	if end < 0 {
		t.Fatal("renderServerLabel has no closing brace")
	}
	body := s[start : start+end]
	if !strings.Contains(body, "document.title = pageTitle(label);") {
		t.Error("renderServerLabel must set document.title from pageTitle so the tab shows the saved label")
	}
}

// TestPerformanceTabMatchesTartOven pins the Performance tab layout: seven cards
// in Tart Oven's order, four charts, and the Tart Oven class names, so the
// copied stylesheet styles them. "VM storage" is "Android storage" here.
func TestPerformanceTabMatchesTartOven(t *testing.T) {
	s := page(t)
	start := strings.Index(s, `id="tab-performance"`)
	end := strings.Index(s, `id="tab-images"`)
	if start < 0 || end < start {
		t.Fatal("the Performance tab is missing or after the Images tab")
	}
	tab := s[start:end]
	var labels []string
	for _, m := range regexp.MustCompile(`<p class="perf-label">([^<]+)</p>`).FindAllStringSubmatch(tab, -1) {
		labels = append(labels, m[1])
	}
	want := []string{"CPU", "Memory used", "Memory pressure", "System disk", "Android storage", "Uptime", "Last update"}
	if strings.Join(labels, ",") != strings.Join(want, ",") {
		t.Errorf("cards = %v, want %v", labels, want)
	}
	if n := strings.Count(tab, "<canvas "); n != 4 {
		t.Errorf("found %d charts, want 4", n)
	}
	for _, class := range []string{"performance-head", "performance-cards", "performance-grid", "perf-card",
		"perf-metric-row", "perf-value", "perf-status", "perf-detail", "perf-chart", "perf-chart-head",
		"perf-chart-status", "perf-legend", "perf-key", "perf-pressure-legend", "perf-pressure-key"} {
		if !strings.Contains(tab, class) {
			t.Errorf("the Performance tab never uses Tart Oven class %q", class)
		}
	}
	if strings.Contains(tab, "VM storage") {
		t.Error("the Performance tab must say Android storage, not VM storage")
	}
	for _, text := range []string{"Current host utilization and up to 24 hours of one-minute samples.", "Refresh now"} {
		if !strings.Contains(tab, text) {
			t.Errorf("the Performance tab is missing Tart Oven text %q", text)
		}
	}
}

// TestPerformanceTabPollsOnlyWhileVisible pins the timer rules: one 60 s timer
// that starts on the tab and is cleared when the user leaves it.
func TestPerformanceTabPollsOnlyWhileVisible(t *testing.T) {
	s := page(t)
	for _, text := range []string{
		"if (id === 'performance') loadPerfTab();",
		"perfTabTimer = setInterval(() => { if (shouldPoll(document.hidden)) loadPerfTab(); }, 60000)",
		"clearInterval(perfTabTimer); perfTabTimer = null;",
		"const on = activeTab === 'performance';",
		"updatePerfTabTimer();",
		"document.addEventListener('visibilitychange', () => {\n    if (shouldPoll(document.hidden)) {",
		"$('perfRefreshBtn').addEventListener('click', () => loadPerfTab());",
		"'Could not load metrics: '",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	if n := strings.Count(s, "perfTabTimer = setInterval("); n != 1 {
		t.Errorf("found %d performance timers, want exactly 1", n)
	}
}

// TestHeaderPollSkipsTheHistory keeps the 3 s header poll light: the full
// history is large and only the Performance tab needs it.
func TestHeaderPollSkipsTheHistory(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, "apiFetch('/api/performance?history=0')") {
		t.Error("the header must poll /api/performance?history=0")
	}
	if n := strings.Count(s, "apiFetch('/api/performance')"); n != 1 {
		t.Errorf("found %d full-history fetches, want 1 (the Performance tab)", n)
	}
}

// TestSchedulerPanelSitsBeforeServerSettings pins the panel order and that the
// pause button posts only the paused flag to /api/config.
func TestSchedulerPanelSitsBeforeServerSettings(t *testing.T) {
	s := page(t)
	sched := strings.Index(s, `id="panelScheduler"`)
	server := strings.Index(s, `id="panelServer"`)
	sdk := strings.Index(s, `id="prereqPanel"`)
	maxRunning := strings.Index(s, `id="maxRunning"`)
	if !(sdk >= 0 && sdk < maxRunning && maxRunning < sched && sched < server) {
		t.Errorf("panel order wrong: sdk %d, maxRunning %d, scheduler %d, server %d", sdk, maxRunning, sched, server)
	}
	if !strings.Contains(s, "apiFetch('/api/config', { paused: !model.sched.paused })") {
		t.Error("the pause button must post only the paused flag to /api/config")
	}
	for _, gone := range []string{"excludeOciFromScheduler", "schedulerSuspend", "noGraphics"} {
		if strings.Contains(s, gone) {
			t.Errorf("page has the Tart-only option %q", gone)
		}
	}
}

// TestSchedulerToggleSitsInDeviceToolbar pins the scheduler toggle on the
// Dashboard: between Create Device and Refresh in the device toolbar, with
// Tart Oven's labels, colours and inline SVG icons, and its toggle errors
// shown on the Dashboard. Load errors stay in the Configuration panel.
func TestSchedulerToggleSitsInDeviceToolbar(t *testing.T) {
	s := page(t)
	panel := strings.Index(s, `id="devicePanel"`)
	create := strings.Index(s, `id="createDeviceBtn"`)
	toggle := strings.Index(s, `id="schedPauseBtn"`)
	refresh := strings.Index(s, `id="refreshDevicesBtn"`)
	sched := strings.Index(s, `id="panelScheduler"`)
	if !(panel >= 0 && panel < create && create < toggle && toggle < refresh && refresh < sched) {
		t.Errorf("the scheduler toggle must sit in the device toolbar between Create Device and Refresh: panel %d, create %d, toggle %d, refresh %d, scheduler panel %d", panel, create, toggle, refresh, sched)
	}
	if !strings.Contains(s, `<h2>Android Virtual Devices <span id="deviceCount"`) {
		t.Error("the Dashboard heading must read Android Virtual Devices")
	}
	if strings.Contains(s, "Local Devices") {
		t.Error("the old Local Devices heading is still on the page")
	}
	for _, old := range []string{"Pause scheduler", "Resume scheduler"} {
		if strings.Contains(s, old) {
			t.Errorf("the old label %q is still on the page", old)
		}
	}
	for _, want := range []string{
		"$('schedLabel').textContent = paused ? 'Scheduler OFF' : 'Scheduler ON';",
		"$('schedIconPlay').classList.toggle('hidden', paused);",
		"$('schedIconPause').classList.toggle('hidden', !paused);",
		"btn.className = paused ? 'pause' : 'resume';",
		`<span id="schedIconPlay" class="hidden" aria-hidden="true"><svg`,
		`<span id="schedIconPause" class="hidden" aria-hidden="true"><svg`,
		"showMsg($('devicesMsg'), 'Could not change the scheduler. ' + e.message);",
		"showMsg($('schedMsg'), model.schedError",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("page is missing scheduler toggle code %q", want)
		}
	}
	for _, glyph := range []string{"⏸", "▶"} {
		if strings.Contains(s, glyph) {
			t.Errorf("the scheduler toggle must use inline SVG, not the character %q", glyph)
		}
	}
}

// TestSetupWizardMarkup pins the wizard: five steps in order, the launch panel
// at the top of Configuration, and the accessibility and safety rules.
func TestSetupWizardMarkup(t *testing.T) {
	s := page(t)
	panel := strings.Index(s, `id="panel-setup-wizard"`)
	sdk := strings.Index(s, `id="prereqPanel"`)
	if !(panel >= 0 && panel < sdk) {
		t.Errorf("the Setup Wizard panel (%d) must sit above Android SDK Settings (%d)", panel, sdk)
	}
	if !strings.Contains(s[panel:sdk], "Launch Setup Wizard") {
		t.Error("the Setup Wizard panel has no Launch Setup Wizard button")
	}
	modal := s[strings.Index(s, `id="setupWizardModal"`):]
	modal = modal[:strings.Index(modal, "<script>")]
	var steps []string
	for _, m := range regexp.MustCompile(`class="wizard-step-indicator step-indicator[^"]*" data-step="(\d)"[^>]*>([^<]+)<`).FindAllStringSubmatch(modal, -1) {
		steps = append(steps, m[1]+m[2])
	}
	want := []string{"11. Storage", "22. Environment", "33. Download images", "44. First device", "55. Review"}
	if strings.Join(steps, "|") != strings.Join(want, "|") {
		t.Errorf("wizard steps = %v, want %v", steps, want)
	}
	for _, attr := range []string{`role="dialog"`, `aria-modal="true"`, `aria-labelledby="wizTitle"`} {
		if !strings.Contains(modal, attr) {
			t.Errorf("the wizard dialog lacks %s", attr)
		}
	}
	for _, text := range []string{"Install Android SDK", "Download an image first", "Complete setup", "Display agentic AI features"} {
		if !strings.Contains(modal, text) {
			t.Errorf("the wizard is missing the text %q", text)
		}
	}
	// The wizard shares the install machinery: no second copy of the task code.
	for _, text := range []string{
		"$('wizInstallToolsBtn').addEventListener('click', installPrereq);",
		"$('wizCancelTaskBtn').addEventListener('click', cancelActiveTask);",
		"function trapWizardFocus(",
		"sessionStorage.setItem(WIZARD_DISMISS_KEY",
		"apiFetch('/api/setup/check')",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	if n := strings.Count(s, "function installPrereq("); n != 1 {
		t.Errorf("found %d installPrereq definitions, want 1", n)
	}
}

// TestWizardStepOrder pins the order Storage, Environment, Download images, First device, Review. Storage comes
// first so the SDK folder is chosen before the SDK tools are installed into it. The indicator labels, the pane
// under each number and the Next guard all agree, and the Review step has no Go to the Dashboard button.
func TestWizardStepOrder(t *testing.T) {
	s := page(t)
	modal := s[strings.Index(s, `id="setupWizardModal"`):]
	modal = modal[:strings.Index(modal, "<script>")]
	var labels []string
	for _, m := range regexp.MustCompile(`class="wizard-step-indicator step-indicator[^"]*" data-step="(\d)"[^>]*>([^<]+)<`).FindAllStringSubmatch(modal, -1) {
		labels = append(labels, m[2])
	}
	if want := []string{"1. Storage", "2. Environment", "3. Download images", "4. First device", "5. Review"}; strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Errorf("wizard indicator labels = %v, want %v", labels, want)
	}
	from1, from2, from3, from4 := strings.Index(s, `id="wizStep1"`), strings.Index(s, `id="wizStep2"`), strings.Index(s, `id="wizStep3"`), strings.Index(s, `id="wizStep4"`)
	if !(from1 >= 0 && from1 < from2 && from2 < from3 && from3 < from4) {
		t.Fatalf("wizard panes are not in order wizStep1..wizStep4 (%d, %d, %d, %d)", from1, from2, from3, from4)
	}
	storage, environment := s[from1:from2], s[from2:from3]
	for _, id := range []string{"wizSdkPathInput", "wizAvdPathInput", "wizRestartBtn"} {
		if !strings.Contains(storage, `id="`+id+`"`) {
			t.Errorf("pane wizStep1 (Storage) must hold %s", id)
		}
	}
	for _, id := range []string{"wizInstallToolsBtn", "wizShowAgent", "wizEnvRestart", "wizEnvRestartBtn", "wizEnvError"} {
		if !strings.Contains(environment, `id="`+id+`"`) || strings.Contains(storage, `id="`+id+`"`) {
			t.Errorf("pane wizStep2 (Environment) must hold %s and no other pane may", id)
		}
	}
	if !strings.Contains(s[from4:], ">Download an image first</button>") {
		t.Error("the First device step must link to Download an image first")
	}
	if goNext := funcBody(t, s, "async function wizardGoNext() {"); !strings.Contains(goNext, "if (!(await wizardSaveStorage())) return;") {
		t.Errorf("wizardGoNext must save the storage folders when leaving step 1 (Storage):\n%s", goNext)
	}
	for _, gone := range []string{"wizDashboardBtn", "Go to the Dashboard"} {
		if strings.Contains(s, gone) {
			t.Errorf("the Review step must not have the %q button", gone)
		}
	}
}

// TestWizardDownloadStep pins step 3: the image picker and Download sit in the step, the running install
// shows above every step, and step 4's link jumps back to step 3 instead of closing the wizard.
func TestWizardDownloadStep(t *testing.T) {
	s := page(t)
	from, to := strings.Index(s, `id="wizStep3"`), strings.Index(s, `id="wizStep4"`)
	if from < 0 || to < from {
		t.Fatal("wizard steps 3 and 4 are not in order on the page")
	}
	step3 := s[from:to]
	for _, text := range []string{`id="wizDlImage"`, `id="wizDlBtn"`, `id="wizDlRetry"`, `System image to download`, `>Download<`} {
		if !strings.Contains(step3, text) {
			t.Errorf("wizard step 3 is missing %s", text)
		}
	}
	if strings.Contains(s, "wizImagesPlaceholder") {
		t.Error("the step 3 placeholder is still on the page")
	}
	taskArea := strings.Index(s, `id="wizTaskArea"`)
	step1 := strings.Index(s, `id="wizStep1"`)
	if taskArea < 0 || taskArea > step1 {
		t.Errorf("the wizard running-install block (%d) must sit above the step bodies (%d)", taskArea, step1)
	}
	for _, text := range []string{
		"$('wizImagesLink').addEventListener('click', () => selectWizardStep(3));",
		"$('wizDlBtn').addEventListener('click', downloadWizardImage);",
		"$('wizDlRetry').addEventListener('click', loadImages);",
		"function renderWizardDownload(",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	if strings.Contains(s, "closeModal('setupWizardModal'); showTab('images')") {
		t.Error("the Download an image first link still closes the wizard")
	}
}

// The SDK button is one control in two places. It reads Install until the emulator and platform-tools
// are both there, then Update, which posts {"update": true} and shows a refused (409) reason.
func TestSdkInstallButtonLabelsAndUpdateMode(t *testing.T) {
	s := page(t)
	if strings.Contains(s, "Install Missing Tools") {
		t.Error(`the old "Install Missing Tools" label is still on the page`)
	}
	for _, id := range []string{`id="installToolsBtn"`, `id="wizInstallToolsBtn"`} {
		i := strings.Index(s, id)
		if i < 0 {
			t.Errorf("%s is missing", id)
			continue
		}
		tag := s[i:]
		tag = tag[:strings.Index(tag, "</button>")]
		if !strings.Contains(tag, ">Install Android SDK") {
			t.Errorf("%s does not carry the Install Android SDK label: %s", id, tag)
		}
	}
	for _, text := range []string{
		"function paintSdkButton(",
		"paintSdkButton($('installToolsBtn'), p);",
		"paintSdkButton($('wizInstallToolsBtn'), p);",
		"'Update Android SDK'",
		"btn.title = 'Fetch the latest emulator and platform-tools. Stop every device first. Nothing changes when the versions are already the latest.';",
		"sdkNeedsUpdate(model.prereq) ? { update: true } : {}",
		"apiFetch('/api/prereq/install', body)",
		"const reason = e.body && typeof e.body.error === 'string' ? e.body.error : '';",
		"showActionMsg(reason || 'Could not start the install. ' + e.message);",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	if n := strings.Count(s, "function paintSdkButton("); n != 1 {
		t.Errorf("found %d paintSdkButton definitions, want 1", n)
	}
}

// The Configuration labels and limits follow Tart Oven and the server's own limits.
func TestConfigFieldLabelsAndLimits(t *testing.T) {
	s := page(t)
	for _, text := range []string{
		`<label for="intervalMinutes">Run interval (minutes)</label>`,
		`<label for="windowMinutes">Run window (minutes)</label>`,
		`<label for="listen">Listen (host:port)</label>`,
		`<option value="random">Random</option><option value="sequential">Sequential (oldest first)</option>`,
		`id="wizShowAgent" aria-label="Display agentic AI features"`,
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	for id, max := range map[string]string{"maxRunning": "32", "maxConcurrent": "32", "historyDays": "3650", "intervalMinutes": "1440", "windowMinutes": "1440"} {
		re := regexp.MustCompile(`<input type="number" id="` + id + `"[^>]*max="` + max + `"`)
		if !re.MatchString(s) {
			t.Errorf("input %s has no max=%s", id, max)
		}
	}
}

// TestAgentAccessMarkupAndWiring pins the Agentic AI access section (Phase 1 UI): it sits in the
// Configuration tab with data-agent, so the Add-Ons switch shows and hides it; the save path sends the
// three agent fields; the token calls use the agent-token routes; token text is never parsed as HTML;
// and the section adds no CSS, so every class it uses must come from the copied Tart Oven stylesheet.
func TestAgentAccessMarkupAndWiring(t *testing.T) {
	s := page(t)
	cfgStart := strings.Index(s, `id="tab-config"`)
	cfgEnd := strings.Index(s, `id="tab-logs"`)
	if cfgStart < 0 || cfgEnd < cfgStart {
		t.Fatal("tab-config and tab-logs must be present in that order")
	}
	panel := strings.Index(s, `<div class="panel collapsible agent-off" id="panel-agent-access" data-agent>`)
	if panel < cfgStart || panel > cfgEnd {
		t.Error("panel-agent-access must sit in the Configuration tab, with agent-off and data-agent")
	}
	schedAt := strings.Index(s, `id="panelScheduler"`)
	serverAt := strings.Index(s, `id="panelServer"`)
	if !(schedAt < panel && panel < serverAt) {
		t.Errorf("panel-agent-access must sit between the Scheduler panel (%d) and Server Settings (%d), at %d", schedAt, serverAt, panel)
	}
	if n := strings.Count(s, "data-agent>"); n != 1 {
		t.Errorf("want one data-agent panel, found %d", n)
	}
	for _, text := range []string{
		"agentEnabled: snap.agentEnabled,",
		"agentMaxLeaseMin: Number(snap.agentMaxLeaseMin),",
		"agentTemplates: snap.agentTemplates,",
		"validateAgentLease($('agentMaxLeaseMin').value)",
		"validateAgentTemplates(agentTemplatesSelected)",
		"'agentEnabled', 'agentMaxLeaseMin', 'agentTemplates'",
		"apiFetch('/api/agent-tokens', { name: name });",
		"apiFetch('/api/agent-tokens/revoke', { name: name });",
		"if (id !== 'config') hideAgentTokenReveal();",
		"if (id === 'config') { loadPrereq(); loadConfig(); loadScheduler(); loadLaunchAgent(); loadAgentTokens(); }",
		"const AGENT_TOKEN_PLACEHOLDER = '<agent token>';",
		"agentWarningText($('agentEnabled').checked, model.auth)",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("agent access wiring is missing %q", text)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "innerHTML") && strings.Contains(strings.ToLower(line), "agent") {
			t.Errorf("agent access writes markup as HTML: %s", strings.TrimSpace(line))
		}
	}
	// No new CSS: each class the section uses is in the copied stylesheet (above the marker).
	css := s[:strings.Index(s, additionsMarker)]
	for _, class := range []string{
		"multi-select", "multi-select-btn", "multi-select-list", "multi-select-item", "multi-select-empty",
		"token-reveal", "sub-card", "connect-step", "connect-label", "popover-code", "toggle-group",
		"jamf-step-head", "tiny", "agent-token", "placeholder",
	} {
		if !strings.Contains(css, "."+class) {
			t.Errorf("the copied stylesheet has no .%s rule; the agent section must not invent CSS", class)
		}
	}
}

// The agentic AI switches are visible: the Add-Ons switch (Configuration) and the
// Setup Wizard's Agentic AI option. Their ids stay, so the save path still reads
// showAgentFeatures and applyAgentVisibility still controls the data-agent panels.
func TestAgentControlsAreVisible(t *testing.T) {
	s := page(t)
	// Configuration: the wrapper and the Add-Ons panel are not hidden, the checkbox keeps its id.
	cfg := `<div class="toggle-item"><label class="radio"><span class="toggle"><input type="checkbox" id="showAgentFeatures"><span class="slider"></span></span> Display agentic AI features</label></div>`
	if !strings.Contains(s, cfg) {
		t.Error("the Configuration agentic AI switch must sit in a visible toggle-item wrapper")
	}
	if !strings.Contains(s, `class="panel collapsible" id="panel-addons"`) {
		t.Error("the Add-Ons panel must be visible (no hidden class) so its switch shows")
	}
	if !strings.Contains(s, `<div class="panel collapsible agent-off" id="panel-agent-access" data-agent>`) {
		t.Error("panel-agent-access must keep data-agent so applyAgentVisibility controls it")
	}
	// Save path: the checkbox is still read and sent.
	for _, text := range []string{
		"showAgentFeatures: $('showAgentFeatures').checked,",
		"if (agentTouched) body.showAgentFeatures = showAgent === true;",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("save path is missing %q", text)
		}
	}
	// Setup wizard: the option row is visible and holds the switch.
	modal := s[strings.Index(s, `id="setupWizardModal"`):]
	modal = modal[:strings.Index(modal, "<script>")]
	i := strings.Index(modal, `id="wizShowAgent"`)
	if i < 0 {
		t.Fatal("the wizard has no #wizShowAgent switch")
	}
	if row := strings.LastIndex(modal[:i], `<div style="display: flex;`); row < 0 || !strings.Contains(modal[row:i], "Agentic AI") {
		t.Error("the wizard Agentic AI option row must be a visible flex div")
	}
	// Review: the Extra features row that shows the features is hidden too.
	r := strings.Index(s, `<span id="wizReviewFeatures"`)
	if r < 0 {
		t.Fatal("the wizard review has no #wizReviewFeatures")
	}
	if row := strings.LastIndex(s[:r], `<div class="hidden"`); row < 0 || !strings.Contains(s[row:r], "Extra features") {
		t.Error("the wizard review row for Extra features must carry the hidden class")
	}
	// Extra features: the heading, its card and the option row are all visible.
	extra := `<h4 style="margin: 22px 0 10px; font-size: 16px;">Extra features</h4>
        <div style="background: var(--bg); border: 1px solid var(--border); border-radius: 8px; padding: 16px;">
          <div style="display: flex; align-items: center; justify-content: space-between; gap: 12px;">`
	if !strings.Contains(s, extra) {
		t.Error("the wizard Extra features heading, card and Agentic AI row must not carry the hidden class")
	}
}

// TestSdkSettingsMarkupAndWiring pins the SDK folder field and Max running
// devices in Android SDK Settings: the help tip, the restart line, the request
// that keeps an untouched fallback from pinning a folder, and the removed
// Host RAM hint.
func TestSdkSettingsMarkupAndWiring(t *testing.T) {
	s := page(t)
	for _, text := range []string{
		`<label for="sdkPathInput">SDK folder<button type="button" id="sdkPathHelpBtn" class="help-tip"`,
		`<input type="text" id="sdkPathInput"`,
		`<button type="button" id="sdkPathHelpBtn" class="help-tip" aria-label="About the SDK folder" aria-expanded="false" data-help="Point this to an existing Android SDK, for example /Library/Android/SDK. Applies after Restart server.">?</button></label>`,
		`<p id="sdkPathHint" class="field-hint hidden"></p>`,
		`<span>Active SDK folder</span>`,
		"sdkPath: snap.sdkPath === model.sdkFieldShown ? (saved.sdkPath || '') : snap.sdkPath.trim(),",
		"['sdkPathError', 'sdkPathInput', sdkPathError($('sdkPathInput').value)],",
		"['maxRunning', 'sdkPathInput', 'avdPathInput', 'serverLabel',",
		"return saved !== '' && active !== '' && saved !== active ? 'Restart server to use ' + saved + '.' : '';",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	for _, gone := range []string{"hostRamHint", "Host RAM", "The default allows one device per 4 GB"} {
		if strings.Contains(s, gone) {
			t.Errorf("page still has %q, which belongs to the removed Limits panel", gone)
		}
	}
	prereq := strings.Index(s, `id="prereqPanel"`)
	sdkField := strings.Index(s, `id="sdkPathInput"`)
	maxRunning := strings.Index(s, `id="maxRunning"`)
	prereqEnd := strings.Index(s, `id="prereqMsg"`)
	if !(prereq < sdkField && sdkField < maxRunning && maxRunning < prereqEnd) {
		t.Errorf("SDK folder (%d) and Max running devices (%d) must sit inside Android SDK Settings (%d to %d)", sdkField, maxRunning, prereq, prereqEnd)
	}
	if n := strings.Count(s, "function showSdkField("); n != 1 {
		t.Errorf("found %d showSdkField definitions, want 1", n)
	}
}

// TestAvdSettingsMarkupAndWiring pins the virtual devices folder: its field sits under the SDK folder, it shares
// the SDK folder's validation, save, dirty-tracking and restart line, and the Setup Wizard storage step edits
// both folders instead of showing them as fixed.
func TestAvdSettingsMarkupAndWiring(t *testing.T) {
	s := page(t)
	for _, text := range []string{
		`<label for="avdPathInput">Virtual devices folder<button type="button" id="avdPathHelpBtn" class="help-tip" aria-label="About the virtual devices folder" aria-expanded="false" data-help="Where virtual devices are stored. Empty uses the DroidYard data folder. Applies after Restart server. Can only change while no devices exist.">?</button></label>`,
		`<input type="text" id="avdPathInput" spellcheck="false" autocapitalize="off" autocomplete="off" aria-describedby="avdPathError avdPathHint">`,
		`<p id="avdPathHint" class="field-hint hidden"></p>`,
		"avdPath: snap.avdPath === model.avdFieldShown ? (saved.avdPath || '') : snap.avdPath.trim(),",
		"['avdPathError', 'avdPathInput', avdPathError($('avdPathInput').value)],",
		"'avdPathInput', 'serverLabel'",
		"if (model.info && avdRestartText({ avdSavedPath: c.avdPath, avdPath: model.info.avdPath })) notes.push('Restart the server to use the new virtual devices folder.');",
		"return folderPathError(raw, '/Library/Android/SDK');",
		"return folderPathError(raw, '/Volumes/Android/avd');",
		`<input type="text" id="wizSdkPathInput" class="mono"`,
		`<input type="text" id="wizAvdPathInput" class="mono"`,
	} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
	for _, gone := range []string{"These folders are fixed in this release", "wizSdkPath\""} {
		if strings.Contains(s, gone) {
			t.Errorf("page still has %q, the storage step must edit the folders", gone)
		}
	}
	if !strings.Contains(s, "apiFetch('/api/config', body)") || !strings.Contains(s, "wizardSaveStorage()") {
		t.Error("the wizard storage step must save through /api/config when Next is clicked on step 1 (Storage)")
	}
	sdk := strings.Index(s, `id="sdkPathInput"`)
	avd := strings.Index(s, `id="avdPathInput"`)
	maxRunning := strings.Index(s, `id="maxRunning"`)
	if !(sdk < avd && avd < maxRunning) {
		t.Errorf("Virtual devices folder (%d) must sit between SDK folder (%d) and Max running devices (%d)", avd, sdk, maxRunning)
	}
	if n := strings.Count(s, "function avdRestartText("); n != 1 {
		t.Errorf("found %d avdRestartText definitions, want 1", n)
	}
}

// TestAvdPendingRestartMarkupAndWiring pins the restart prompts for a saved virtual devices folder: the
// Setup Wizard storage step and the Create Device form (Create and Clone) both offer Restart server, and
// both use the same restart action as the Configuration pane's button.
func TestAvdPendingRestartMarkupAndWiring(t *testing.T) {
	s := page(t)
	formAt := strings.Index(s, `id="createDeviceForm"`)
	if formAt < 0 {
		t.Fatal("createDeviceForm is missing from the markup")
	}
	form := s[formAt : formAt+strings.Index(s[formAt:], "</form>")]
	notice := strings.Index(form, `id="avdPendingNotice" class="banner warn hidden" role="status"`)
	submit := strings.Index(form, `id="newSubmitBtn"`)
	if notice < 0 || notice > submit {
		t.Errorf("the virtual devices folder notice must sit inside the Create Device form, above the submit button (notice %d, submit %d)", notice, submit)
	}
	for _, want := range []string{
		`<span id="avdPendingText"></span>`,
		`<button type="button" id="avdPendingRestartBtn" class="ghost">Restart server</button>`,
		`<div id="wizStorageRestart" class="hidden"`,
		`<button type="button" id="wizRestartBtn" class="ghost">Restart server now</button>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	for _, want := range []string{
		"function avdPendingNotice(info) {",
		"return avdRestartText(info) !== '' ? 'Restart the server to use the new virtual devices folder before creating devices.' : '';",
		"const pending = avdPendingNotice(model.info);",
		"$('avdPendingNotice').classList.toggle('hidden', pending === '');",
		"$('newSubmitBtn').disabled = submitting || pending !== '' ||",
		"if (submitting || avdPendingNotice(model.info) !== '') return;",
		"const note = wizardStorageNoteText(model.info, restart, wizard.restarting, warned);",
		"$('wizStorageRestart').classList.toggle('hidden', note === '');",
		"$('wizRestartBtn').classList.toggle('hidden', !restart);",
		"$('avdPendingRestartBtn').classList.toggle('hidden', avdRestartText(model.info) === '');",
		"const text = avdErrorText(model.info) || avdRestartText(model.info);",
		"$('srvRestart').addEventListener('click', e => askServerAction('restart', e.currentTarget));",
		"$('wizRestartBtn').addEventListener('click', wizardRestartFromStorage);",
		"$('avdPendingRestartBtn').addEventListener('click', e => askServerAction('restart', e.currentTarget));",
		"refreshCreateForm(); // clears the pending virtual devices folder notice",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if n := strings.Count(s, "function askServerAction("); n != 1 {
		t.Errorf("found %d askServerAction definitions, want 1: the wizard and the form must reuse it", n)
	}
}

// TestWizardRestartButtonSavesFirst pins the Setup Wizard restart. The note and button follow the storage fields
// on every input and save nothing. The decision is the pure wizardRestartNeeded. The button saves the folders
// through the same call Next uses, and only then restarts (without a confirmation).
func TestWizardRestartButtonSavesFirst(t *testing.T) {
	s := page(t)
	refresh := funcBody(t, s, "function wizardRefreshStorageNote() {")
	for _, want := range []string{
		"const restart = wizardRestartNeeded(model.info, sdk, avd);",
		"const note = wizardStorageNoteText(model.info, restart, wizard.restarting, warned);",
		"showMsg($('wizStorageNote'), note);",
		"$('wizStorageRestart').classList.toggle('hidden', note === '');",
		"$('wizRestartBtn').classList.toggle('hidden', !restart);",
	} {
		if !strings.Contains(refresh, want) {
			t.Errorf("wizardRefreshStorageNote is missing %q", want)
		}
	}
	if strings.Contains(refresh, "apiFetch") || strings.Contains(refresh, "wizardSaveStorage") {
		t.Error("wizardRefreshStorageNote must not save: it runs on every keystroke")
	}
	if want := "['wizSdkPathInput', 'wizAvdPathInput'].forEach(id => $(id).addEventListener('input', () => { wizard.storageDirty = true; wizardRefreshStorageNote(); }));"; !strings.Contains(s, want) {
		t.Errorf("page is missing the storage input listener %q", want)
	}
	if fill := funcBody(t, s, "function wizardFillStorage() {"); !strings.Contains(fill, "wizardRefreshStorageNote();") {
		t.Error("wizardFillStorage must refresh the restart note after it fills the fields")
	}
	if n := strings.Count(s, "function wizardRestartNeeded("); n != 1 {
		t.Errorf("found %d wizardRestartNeeded definitions, want 1", n)
	}
	restart := funcBody(t, s, "async function wizardRestartFromStorage() {")
	save := strings.Index(restart, "if (!(await wizardSaveStorage())) {")
	call := strings.Index(restart, "problem = await restartServerNow();")
	if save < 0 || call < 0 {
		t.Fatalf("wizardRestartFromStorage must save the folders and then call restartServerNow:\n%s", restart)
	}
	if save > call {
		t.Errorf("wizardRestartFromStorage must save the folders (%d) before it restarts (%d)", save, call)
	}
	if strings.Contains(restart, "askServerAction") || strings.Contains(restart, "serverActionModal") {
		t.Error("wizardRestartFromStorage must not open the restart confirmation: the button is the confirmation, and the modal would open behind the wizard")
	}
}

// TestWizardRestartNeedsNoConfirmation pins the wizard restart path: restartServerNow posts the restart with no
// modal, and the Configuration pane's confirmServerAction shares that POST. The wizard stays on the Storage step
// with its controls locked until waitForRestart answers, then reloads the check.
func TestWizardRestartNeedsNoConfirmation(t *testing.T) {
	s := page(t)
	if n := strings.Count(s, "'/api/server/restart'"); n != 1 {
		t.Errorf("found %d '/api/server/restart' calls, want 1: postServerRestart is the only one", n)
	}
	post := funcBody(t, s, "async function postServerRestart() {")
	if !strings.Contains(post, "await apiFetch('/api/server/restart', {});") || !strings.Contains(post, "$('hmeta').textContent = 'restarting…';") {
		t.Errorf("postServerRestart must post /api/server/restart and show 'restarting…':\n%s", post)
	}
	now := funcBody(t, s, "async function restartServerNow() {")
	if !strings.Contains(now, "await postServerRestart();") || !strings.Contains(now, "return waitForRestart();") {
		t.Errorf("restartServerNow must post the restart and return the result of waitForRestart:\n%s", now)
	}
	for _, banned := range []string{"askServerAction", "serverActionModal", "openModal"} {
		if strings.Contains(now, banned) {
			t.Errorf("restartServerNow must not open a confirmation (%s found)", banned)
		}
	}
	confirm := funcBody(t, s, "async function confirmServerAction() {")
	if !strings.Contains(confirm, "await postServerRestart();") || !strings.Contains(confirm, "await apiFetch('/api/server/stop', {});") {
		t.Errorf("confirmServerAction must share postServerRestart for the restart and keep the stop call:\n%s", confirm)
	}
	if strings.Contains(confirm, "apiFetch(action === 'restart'") {
		t.Error("confirmServerAction still picks the restart or stop URL in one call: the restart must go through postServerRestart")
	}

	wait := funcBody(t, s, "async function waitForRestart() {")
	for _, want := range []string{"return '';", "return 'The server did not answer after the restart"} {
		if !strings.Contains(wait, want) {
			t.Errorf("waitForRestart must return its reason for the wizard (missing %q)", want)
		}
	}
	if strings.Contains(wait, "location.href = next; return;") {
		t.Error("waitForRestart still returns without a value on the redirect path")
	}

	restart := funcBody(t, s, "async function wizardRestartFromStorage() {")
	for _, want := range []string{
		"if (wizard.restarting || wizard.savingStorage) return;",
		"wizard.restarting = true;",
		"catch (err) {",
		"problem = 'Could not restart the server. ' + err.message;",
		"wizard.restarting = false;",
		"showMsg(wizard.step === 1 ? $('wizStorageError') : $('wizEnvError'), problem);",
		"await loadWizardCheck();",
	} {
		if !strings.Contains(restart, want) {
			t.Errorf("wizardRestartFromStorage is missing %q:\n%s", want, restart)
		}
	}
	// The lock must be on before the restart starts and released only after the wait has ended.
	on := strings.Index(restart, "wizard.restarting = true;")
	call := strings.Index(restart, "problem = await restartServerNow();")
	off := strings.Index(restart, "wizard.restarting = false;")
	if !(on < call && call < off) {
		t.Errorf("wizardRestartFromStorage must set wizard.restarting (%d) before restartServerNow (%d) and clear it (%d) after", on, call, off)
	}
}

// TestWizardNextWarnsBeforeInstallingIntoTheOldFolder pins the Next warning on the Storage step. With a restart
// pending, Next saves the folders, stays on step 1 and warns; the next Next continues. The decision is the pure
// wizardNextDecision, and the warning is remembered by wizardRestartSignature so any change to the folders clears it.
func TestWizardNextWarnsBeforeInstallingIntoTheOldFolder(t *testing.T) {
	s := page(t)
	next := funcBody(t, s, "async function wizardGoNext() {")
	save := strings.Index(next, "if (!(await wizardSaveStorage())) return;")
	decide := strings.Index(next, "wizardNextDecision(restart, wizard.restartWarnedSig === sig) === 'save-and-warn'")
	if save < 0 || decide < 0 || save > decide {
		t.Fatalf("wizardGoNext must save the folders, then ask wizardNextDecision (save %d, decide %d):\n%s", save, decide, next)
	}
	for _, want := range []string{
		"wizard.restartWarnedSig = sig;",
		"wizardRefreshStorageNote();",
		"selectWizardStep(wizardNextStep(wizard.step));",
	} {
		if !strings.Contains(next, want) {
			t.Errorf("wizardGoNext is missing %q", want)
		}
	}
	refresh := funcBody(t, s, "function wizardRefreshStorageNote() {")
	for _, want := range []string{
		"const warned = wizard.restartWarnedSig !== '' && wizard.restartWarnedSig === wizardRestartSignature(model.info, sdk, avd);",
		"$('wizStorageNote').classList.toggle('warn', warned);",
	} {
		if !strings.Contains(refresh, want) {
			t.Errorf("wizardRefreshStorageNote is missing %q", want)
		}
	}
	open := funcBody(t, s, "function openWizard(opener, step) {")
	if !strings.Contains(open, "wizard.restartWarnedSig = '';") {
		t.Error("openWizard must clear the restart warning, so a reopened wizard warns again")
	}
	if n := strings.Count(s, "function wizardNextDecision("); n != 1 {
		t.Errorf("found %d wizardNextDecision definitions, want 1", n)
	}
}

// TestWizardEnvironmentRestartBanner pins the banner above Install Android SDK. It is re-evaluated by renderWizard,
// its restart button uses the same flow as the Storage step, and that flow keeps the wizard on the step it was on.
func TestWizardEnvironmentRestartBanner(t *testing.T) {
	s := page(t)
	from2, from3 := strings.Index(s, `id="wizStep2"`), strings.Index(s, `id="wizStep3"`)
	if from2 < 0 || from3 < from2 {
		t.Fatal("wizStep2 is missing or out of order")
	}
	env := s[from2:from3]
	banner := strings.Index(env, `id="wizEnvRestart" class="hidden"`)
	install := strings.Index(env, `id="wizInstallToolsBtn"`)
	if banner < 0 || install < 0 || banner > install {
		t.Errorf("the Environment restart banner must sit above Install Android SDK (banner %d, install %d)", banner, install)
	}
	for _, want := range []string{
		`<p id="wizEnvRestartText" class="banner warn" role="status" style="margin: 0;"></p>`,
		`<button type="button" id="wizEnvRestartBtn" class="ghost">Restart server now</button>`,
		`<p id="wizEnvError" class="banner bad hidden" role="alert" style="margin-top: 14px;"></p>`,
	} {
		if !strings.Contains(env, want) {
			t.Errorf("Environment pane is missing %q", want)
		}
	}
	if !strings.Contains(s, "$('wizEnvRestartBtn').addEventListener('click', wizardRestartFromStorage);") {
		t.Error("wizEnvRestartBtn must run wizardRestartFromStorage, the same flow as the Storage step")
	}
	render := funcBody(t, s, "function renderWizard() {")
	envRender := strings.Index(render, "renderWizardEnvironment();")
	lock := strings.Index(render, "wizardApplyRestartLock();")
	if envRender < 0 || lock < envRender {
		t.Errorf("renderWizard must re-evaluate the Environment banner before the restart lock is applied (env %d, lock %d)", envRender, lock)
	}
	env2 := funcBody(t, s, "function renderWizardEnvironment() {")
	for _, want := range []string{
		"const text = wizardEnvWarningText(model.info);",
		"$('wizEnvRestartText').textContent = text;",
		"$('wizEnvRestart').classList.toggle('hidden', text === '');",
	} {
		if !strings.Contains(env2, want) {
			t.Errorf("renderWizardEnvironment is missing %q", want)
		}
	}
	// The restart flow must not move the wizard: only the save-failure path may switch to step 1.
	restart := funcBody(t, s, "async function wizardRestartFromStorage() {")
	if n := strings.Count(restart, "selectWizardStep("); n != 1 || !strings.Contains(restart, "if (wizard.step !== 1) selectWizardStep(1);") {
		t.Errorf("wizardRestartFromStorage may only move to step 1 after a failed save (found %d calls)", n)
	}
	if !strings.Contains(restart, "showMsg(wizard.step === 1 ? $('wizStorageError') : $('wizEnvError'), problem);") {
		t.Error("a restart problem must show on the step the button is on")
	}
}

// TestWaitForRestartPollsWithATimeout pins the poll timeout: a hung /api/info request counts as a failed poll,
// so the wait gives up and the wizard unlocks instead of waiting on one request forever. A 401 from the new
// server also refreshes the create form, so the pending folder notice does not stay stale.
func TestWaitForRestartPollsWithATimeout(t *testing.T) {
	s := page(t)
	wait := funcBody(t, s, "async function waitForRestart() {")
	if !strings.Contains(wait, "await withTimeout(apiFetch('/api/info'), 3000, 'The server did not answer.');") {
		t.Errorf("waitForRestart must wrap each /api/info poll in withTimeout(…, 3000, 'The server did not answer.'):\n%s", wait)
	}
	if strings.Contains(wait, "await apiFetch('/api/info');") {
		t.Error("waitForRestart still polls /api/info without a timeout")
	}
	unauth := strings.Index(wait, "if (e.status === 401 && (sawFailure || eventsDropped)) {")
	if unauth < 0 {
		t.Fatalf("waitForRestart lost its 401 branch:\n%s", wait)
	}
	branch := wait[unauth:]
	ret := strings.Index(branch, "return '';")
	refresh := strings.Index(branch, "refreshCreateForm();")
	if refresh < 0 || ret < 0 || refresh > ret {
		t.Errorf("the 401 branch of waitForRestart must call refreshCreateForm() before it returns:\n%s", branch)
	}
	// The lock is released after the wait on every path: restartServerNow throws are caught by the caller,
	// and wizard.restarting is cleared after that try/catch, before the check reloads and unlocks the wizard.
	restart := funcBody(t, s, "async function wizardRestartFromStorage() {")
	catchAt := strings.Index(restart, "catch (err) {")
	clearAt := strings.Index(restart, "wizard.restarting = false;")
	reload := strings.Index(restart, "await loadWizardCheck();")
	if catchAt < 0 || clearAt < catchAt || reload < clearAt {
		t.Errorf("wizardRestartFromStorage must clear wizard.restarting after the try/catch (%d) and before loadWizardCheck (%d):\n%s", catchAt, reload, restart)
	}
}

// TestWizardStaysOnStorageWhileRestarting pins the controls that a wizard restart locks, and the guards that
// keep the wizard open on the Storage step until the server answers.
func TestWizardStaysOnStorageWhileRestarting(t *testing.T) {
	s := page(t)
	start := strings.Index(s, "const WIZARD_RESTART_LOCKED = [")
	if start < 0 {
		t.Fatal("WIZARD_RESTART_LOCKED is missing")
	}
	list := s[start : start+strings.Index(s[start:], "];")]
	for _, id := range []string{"wizPrevBtn", "wizNextBtn", "wizSkipBtn", "wizClose", "wizRestartBtn", "wizEnvRestartBtn", "wizSdkPathInput", "wizAvdPathInput"} {
		if !strings.Contains(list, "'"+id+"'") {
			t.Errorf("WIZARD_RESTART_LOCKED does not lock %s", id)
		}
	}
	apply := funcBody(t, s, "function wizardApplyRestartLock() {")
	if !strings.Contains(apply, "$(id).disabled = wizard.restarting;") {
		t.Errorf("wizardApplyRestartLock is missing the locked-control assignment:\n%s", apply)
	}
	if render := funcBody(t, s, "function renderWizard() {"); !strings.Contains(render, "wizardApplyRestartLock();") {
		t.Error("renderWizard must apply the restart lock last, so no render re-enables a locked control")
	}
	if sel := funcBody(t, s, "function selectWizardStep(step) {"); !strings.Contains(sel, "if (wizard.restarting) return;") {
		t.Error("selectWizardStep must not move the wizard away from the Storage step during a restart")
	}
	if !strings.Contains(s, "if (id === 'setupWizardModal' && wizard.restarting) return;") {
		t.Error("closeModal must not close the wizard during a restart (Escape, the backdrop and Skip all go through it)")
	}
}

// TestWizardFinishFollowsRestartLock pins Complete setup (wizFinishBtn). wizardApplyRestartLock sets it on every
// render from both flags, not only while a restart runs: when only the restart branch set it, a restart that ended
// left the button disabled for good. openWizard clears the save flag and renders, so the button opens enabled.
func TestWizardFinishFollowsRestartLock(t *testing.T) {
	s := page(t)
	apply := funcBody(t, s, "function wizardApplyRestartLock() {")
	const assign = "\n  $('wizFinishBtn').disabled = wizardFinishDisabled(wizard.restarting, wizard.completing);"
	if !strings.Contains(apply, assign) {
		t.Errorf("wizardApplyRestartLock must set wizFinishBtn.disabled from both flags, unconditionally, at the top level of the function:\n%s", apply)
	}
	if strings.Contains(apply, "if (") {
		t.Errorf("wizardApplyRestartLock must not branch around wizFinishBtn (a branch that only disables it leaves it disabled after a restart):\n%s", apply)
	}
	if n := strings.Count(s, "function wizardFinishDisabled("); n != 1 {
		t.Errorf("found %d wizardFinishDisabled definitions, want 1", n)
	}
	fin := funcBody(t, s, "function wizardFinishDisabled(")
	if !strings.Contains(fin, "restarting") || !strings.Contains(fin, "completing") {
		t.Errorf("wizardFinishDisabled must take both flags into account:\n%s", fin)
	}
	open := funcBody(t, s, "function openWizard(opener, step) {")
	clear := strings.Index(open, "wizard.completing = false;")
	render := strings.Index(open, "renderWizard();")
	if clear < 0 || render < 0 || clear > render {
		t.Errorf("openWizard must clear wizard.completing before it renders (clear %d, render %d)", clear, render)
	}
	if strings.Contains(open, "wizFinishBtn').disabled = true") {
		t.Error("openWizard must not disable Complete setup")
	}
	if loadCheck := funcBody(t, s, "async function loadWizardCheck() {"); !strings.Contains(loadCheck, "renderWizard();") {
		t.Error("loadWizardCheck must render the wizard, which refills the storage fields")
	}
}

// The access token block, the HTTPS block and the sign-in screen (WP5).
func TestAccessAndHTTPSMarkup(t *testing.T) {
	s := page(t)
	panel := s[strings.Index(s, `id="panelServer"`):strings.Index(s, `id="panel-addons"`)]
	for _, text := range []string{
		`<div class="sec-sub">Access token</div>`, `<div class="sec-sub">HTTPS</div>`,
		`id="authTokenReveal" class="token-reveal hidden"`,
		`<label for="tlsCertPath">Certificate file (PEM)</label>`,
		`<label for="tlsKeyPath">Private key file (PEM)</label>`,
		`Generate self-signed certificate`, `Remove token`,
	} {
		if !strings.Contains(panel, text) {
			t.Errorf("Server Settings is missing %q", text)
		}
	}
	// Sign out starts hidden: it shows only while a token is set.
	if !strings.Contains(s, `id="authLogoutBtn" class="ghost dy-header-btn hidden"`) {
		t.Error("the Sign out button must start hidden")
	}
	// The sign-in modal cannot be dismissed: no backdrop close, and Escape skips it.
	login := s[strings.Index(s, `id="loginModal"`):]
	login = login[:strings.Index(login, "</form>")]
	if strings.Contains(login, "data-close") || !strings.Contains(login, "data-sticky") {
		t.Error("the sign-in modal must not be closable")
	}
	if !strings.Contains(s, ".modal:not(.hidden):not([data-sticky])") {
		t.Error("Escape must skip the sign-in modal")
	}
	if !strings.Contains(login, `type="password"`) || !strings.Contains(login, `autocomplete="current-password"`) {
		t.Error("the token field must be a password field")
	}
}

// The token is shown once, as text, and never stored by the page.
func TestTokenIsNeverStoredOrParsedAsHTML(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, "$('authTokenValue').textContent = r.token;") {
		t.Error("the token must be written with textContent")
	}
	for _, store := range []string{"localStorage.setItem(", "sessionStorage.setItem(", "document.cookie"} {
		for _, line := range strings.Split(s, "\n") {
			if !strings.Contains(line, store) {
				continue
			}
			if strings.Contains(line, "token") || strings.Contains(line, "Token") {
				t.Errorf("the page stores a token: %s", strings.TrimSpace(line))
			}
		}
	}
	if !strings.Contains(s, "$('authTokenValue').textContent = '';") {
		t.Error("removing the token must clear the revealed value")
	}
	// A 401 opens the sign-in modal, and a successful sign-in reloads the page.
	for _, text := range []string{"if (res.status === 401) showLogin();", "location.reload();"} {
		if !strings.Contains(s, text) {
			t.Errorf("page is missing %q", text)
		}
	}
}

// The script uses the server's current protocol after a restart, never a fixed one.
func TestRestartRedirectFollowsTheProtocol(t *testing.T) {
	s := page(t)
	if strings.Contains(s, "window.location.protocol + '//' + target") {
		t.Error("the restart redirect still reuses the old page protocol")
	}
	if !strings.Contains(s, "restartRedirectUrl(location.protocol") {
		t.Error("waitForRestart does not use restartRedirectUrl")
	}
}

// Browser-only behaviour, checked as far as a Go test can: leaving the
// Configuration tab clears a revealed token from the page. The DOM itself is
// not exercised here (no browser in the test run).
func TestLeavingTheConfigTabClearsTheRevealedToken(t *testing.T) {
	s := page(t)
	start := strings.Index(s, "function showTab(")
	if start < 0 {
		t.Fatal("showTab not found")
	}
	end := strings.Index(s[start:], "\n}\n")
	if end < 0 || !strings.Contains(s[start:start+end], "if (id !== 'config') hideTokenReveal();") {
		t.Error("showTab does not clear the revealed token when another tab opens")
	}
}

// TestDeviceActionsMarkupAndGuards pins the row menu actions: the calls they make, the shared action
// modal, the generation guard that drops late replies, the screenshot blob freed on close, and the
// wipe confirmation.
func TestDeviceActionsMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"const offline = busy || !running;",
		"termControl('termCtlInstall', (d, btn) => pickFile('.apk', f => openInstall(d, f, btn)))",
		"const wipeOff = !d || busy || d.state === 'stopping';",
		"form.append('id', d.id);",
		"form.append('file', file, file.name);",
		"form.append('devicePath', path);",
		"apiFetch('/api/device/wipe', { id: d.id, confirm: true });",
		"apiFetch('/api/device/power', { id: d.id, action: 'reboot' });",
		"apiFetch('/api/device/open-url', { id: d.id, url: url });",
		"'/api/device/screenshot?id=' + encodeURIComponent(d.id)",
		"screenshotFileName(d.name, taken)",
		"a.download = fileName;",
		"URL.revokeObjectURL(actionBlobUrl);",
		"if (id === 'actionModal') actionReset();",
		"if (gen !== actionGen) return;",
		"wipeNameMatches(input.value, d.name)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("device actions are missing %q", want)
		}
	}
}

// TestArgsMarkupAndGuards pins the Run with arguments modal and the owner notes that the Enrollment modal shows: the
// row item and the call it makes, the generation guard that drops late replies, the args limit and hint, and the
// text-only server text (no innerHTML in the script block).
func TestArgsMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"menuItem('Run with arguments…', busy, () => openArgs(d, btn)),",
		"nameKids.push(el('span', { class: 'pill dy-args-pill', text: 'args'",
		"apiFetch('/api/device/args', { id: id, args: list });",
		"if (gen === argsGen) closeModal('argsModal');",
		"if (id === 'argsModal') argsReset();",
		"el('pre', { text: owners })",
		"enrollLine('enrollStatus', ownerStatusText(info), false);",
		"'Lines from dpm list-owners:'",
		"$('enrollOwners').replaceChildren(...ownerNodes(info));",
		"Applies at the next start. Wipe, snapshots and the emulator ports are managed by DroidYard.",
		"'Use at most ' + ARGS_MAX_TOKENS + ' arguments.'",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("arguments or owner notes are missing %q", want)
		}
	}
	from := strings.Index(s, "function ownerNodes(")
	to := strings.Index(s, "// ---- Terminal (run a command on a running device) ----")
	if from < 0 || to < from {
		t.Fatal("arguments and owner notes script block not found or out of order")
	}
	if strings.Contains(s[from:to], "innerHTML") {
		t.Error("the arguments script uses innerHTML; server text must go through text:")
	}
}

// TestSerialMarkupAndGuards pins the serial number field in the Edit device modal: the calls, the generation
// guard, the client check, the honest hint, and text-only server text.
func TestSerialMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"apiFetch('/api/device/serial', { id: id, serial: value });",
		"sendSerial('random')",
		"const problem = serialError(value);",
		"if (gen !== editGen) return;",
		"if (gen === editGen) serialMsg(e.message, true);",
		"$('argsSerial').value = typeof d.serial === 'string' ? d.serial : '';",
		"if (reply && typeof reply.serial === 'string') $('argsSerial').value = reply.serial;",
		"Manager for Android identifies the device by its serial number. Applies at the next start.",
		"serialSetBusy(false);",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("serial number support is missing %q", want)
		}
	}
	from := strings.Index(s, "function serialMsg(")
	to := strings.Index(s, "// ---- Device settings: Network and system")
	if from < 0 || to < from {
		t.Fatal("serial script block not found or out of order")
	}
	if strings.Contains(s[from:to], "innerHTML") {
		t.Error("the serial script uses innerHTML; server text must go through text:")
	}
}

// TestSettingsMarkupAndGuards pins the device settings modal: the row item, the two calls it makes, the
// generation guard that drops late replies, the offline and busy rules, the honest hints, and text-only
// server text (no innerHTML in the settings script). The snapshots moved to the Edit device modal and are
// pinned by TestSnapshotsMarkupAndGuards.
func TestSettingsMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"menuItem('Device properties…', offline, () => openSettings(d, btn)),",
		"settingsCall('net', '/api/device/config', Object.assign({ id: settingsDeviceId }, patch));",
		"settingsCall('sens', '/api/device/console', Object.assign({ id: settingsDeviceId }, body));",
		"if (gen !== settingsGen) return null;",
		"if (!settingsRunning || settingsBusy[section]) return null;",
		"const off = !settingsRunning || !!settingsBusy[box.dataset.section];",
		"'Start the device to change its settings.'",
		"'Nothing to apply. Change a field first.'",
		"Airplane mode and time zone are unconfirmed on the emulator. The command runs, but its effect is not checked.",
		"const body = parseJSON(text);",
		"err.body = body;",
		"e.body || null",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("device settings are missing %q", want)
		}
	}
	from := strings.Index(s, "// ---- Device settings: Network and system")
	to := strings.Index(s, "// ---- Terminal (run a command on a running device) ----")
	if from < 0 || to < from {
		t.Fatal("device settings script block not found or out of order")
	}
	if strings.Contains(s[from:to], "innerHTML") {
		t.Error("the device settings script uses innerHTML; server text must go through text:")
	}
}

// modalBlock is one modal's markup, from its opening tag to the next modal comment or script tag.
func modalBlock(t *testing.T, s, id string) string {
	t.Helper()
	open := `<div id="` + id + `" class="modal hidden"`
	from := strings.Index(s, open)
	if from < 0 {
		t.Fatalf("the %s modal block was not found", id)
	}
	to := len(s)
	if i := strings.Index(s[from+len(open):], "<!-- ================="); i >= 0 {
		to = from + len(open) + i
	}
	if i := strings.Index(s[from:to], "<script"); i >= 0 {
		to = from + i
	}
	return s[from:to]
}

// TestEditDeviceMarkupAndGuards pins the Edit device modal: the row item directly above the separator and Delete, the name and
// memory fields with the stopped-only Save rule and its hint, the save call and the close on success, and the serial
// number section with its guards. The snapshots have their own modal, pinned by TestSnapshotsMarkupAndGuards.
func TestEditDeviceMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"menuItem('Edit device…', busy, () => openEditDevice(d, btn)),",
		`<div id="editDeviceModal" class="modal hidden" role="dialog" aria-modal="true" aria-labelledby="editDeviceTitle">`,
		`<h3 id="editDeviceTitle">Edit device</h3>`,
		`<label for="editName">Name</label>`,
		`<label for="editRam">Memory (MB)</label>`,
		`<input type="number" id="editRam" min="512" step="1"`,
		`<button type="button" id="editSaveBtn" disabled>Save</button>`,
		`<p id="editHint" class="field-hint hidden">Stop the device to change its name or memory.</p>`,
		`<button type="button" id="editCancelBtn" class="ghost" data-close="editDeviceModal">Cancel</button>`,
		"editStopped = d.state === 'stopped';",
		"const locked = !editStopped || editBusy;",
		"$('editSaveBtn').disabled = !editDeviceId || editBusy || (!editStopped && !editNotesChanged());",
		"$('editHint').classList.toggle('hidden', !editDeviceId || editStopped);",
		"if (stopChanged) await apiFetch('/api/device/edit', { id: id, name: name, ramMB: Number(ram) });",
		"apiFetch('/api/device/notes', { id: id, notes: notes, tags: tags });",
		"if (gen === editGen) closeModal('editDeviceModal');",
		"if (id === 'editDeviceModal') editReset();",
		"apiFetch('/api/device/serial', { id: id, serial: value });",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("edit device is missing %q", want)
		}
	}
	menu := funcBody(t, s, "function buildRowMenu(")
	edit, del, sep := strings.Index(menu, "menuItem('Edit device…'"), strings.Index(menu, "menuItem('Delete'"), strings.Index(menu, "sep()")
	if edit < 0 || sep <= edit || del <= sep {
		t.Error("Edit device must sit directly above the separator, with Delete after it")
	}
	open := funcBody(t, s, "function openEditDevice(")
	if strings.Contains(open, "loadSnapshots") || strings.Contains(open, "settingsRunning") || strings.Contains(open, "settingsDeviceId") {
		t.Error("openEditDevice must not touch the snapshots: they have their own modal")
	}
	// The serial controls live only in the Edit device modal.
	args := modalBlock(t, s, "argsModal")
	settings := modalBlock(t, s, "settingsModal")
	edit2 := modalBlock(t, s, "editDeviceModal")
	for _, id := range []string{"argsSerial", "argsSerialSave", "argsSerialRandom", "argsSerialStatus"} {
		if strings.Contains(args, `id="`+id+`"`) || strings.Contains(settings, `id="`+id+`"`) {
			t.Errorf("%s is still in the Run with arguments or Device properties modal", id)
		}
		if !strings.Contains(edit2, `id="`+id+`"`) {
			t.Errorf("%s is missing from the Edit device modal", id)
		}
	}
	if strings.Contains(edit2, `data-section="snap"`) {
		t.Error("the snapshots section must not be in the Edit device modal")
	}
	// The terminal timeout is a field of Edit device, between Name/Memory and the serial number, and not in the terminal modal.
	if !strings.Contains(edit2, `<label for="termTimeout">Terminal timeout (seconds)</label>`) ||
		!strings.Contains(edit2, `<input type="number" id="termTimeout" min="0" max="1800" step="1" value="120">`) {
		t.Error("Edit device must hold the Terminal timeout field (label and number input, min 0, max 1800, value 120)")
	}
	if strings.Contains(termModalBlock(t, s), `id="termTimeout"`) {
		t.Error("termTimeout must not be inside the Terminal modal")
	}
	ram, timeout, serial := strings.Index(edit2, `id="editRam"`), strings.Index(edit2, `id="termTimeout"`), strings.Index(edit2, `id="argsSerial"`)
	if ram < 0 || timeout <= ram || serial <= timeout {
		t.Error("the Terminal timeout field must sit below Memory and above the Serial number section in Edit device")
	}
	if !strings.Contains(args, `id="argsInput"`) {
		t.Error("the arguments field must stay in the Run with arguments modal")
	}
	for _, id := range []string{"editName", "editRam", "editSaveBtn", "editStatus"} {
		if strings.Contains(args, `id="`+id+`"`) || strings.Contains(settings, `id="`+id+`"`) {
			t.Errorf("%s belongs only to the Edit device modal", id)
		}
	}
}

// TestDeviceTagsAndNotesMarkupAndGuards pins the Tags & notes section of Edit device: it sits in the modal, it is
// editable in any device state (only the busy save locks it), name and memory still need a stopped device, the save
// sends the notes only when they changed, the chips are built as text, and the Details modal shows both rows.
func TestDeviceTagsAndNotesMarkupAndGuards(t *testing.T) {
	s := page(t)
	edit := modalBlock(t, s, "editDeviceModal")
	for _, want := range []string{
		`<input type="text" id="editTagInput"`,
		`<div class="tag-box" id="editTagBox">`,
		`<div class="tag-suggest" id="editTagSuggest"></div>`,
		`<textarea id="editNotes" rows="3"`,
	} {
		if !strings.Contains(edit, want) {
			t.Errorf("Edit device is missing the tags and notes markup %q", want)
		}
	}
	if strings.Index(edit, `id="editNotes"`) > strings.Index(edit, `id="editSaveBtn"`) {
		t.Error("the notes field must sit above the Save button, so the Save covers it")
	}
	for _, want := range []string{
		"$('editTagInput').disabled = editBusy;",
		"$('editNotes').disabled = editBusy;",
		"const stopChanged = editStopped && (name !== editOrig.name || ram !== editOrig.ram);",
		"const notesChanged = editNotesChanged();",
		"const problem = validateDeviceTags(tags) || validateDeviceNotes(notes);",
		"if (!notesChanged && !stopChanged) {",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("tags and notes are missing %q", want)
		}
	}
	row := funcBody(t, s, "function deviceRow(")
	if !strings.Contains(row, "el('div', { class: 'tags' }, d.tags.map(t => el('span', { class: 'tag user-tag', text: String(t) })))") {
		t.Error("deviceRow must show the tags as chips built with text, under the name")
	}
	info := funcBody(t, s, "function fillDeviceInfo(")
	for _, want := range []string{"['Tags', ", "text: 'Notes'", "el('pre', { class: 'kv-pre', text:"} {
		if !strings.Contains(info, want) {
			t.Errorf("the Details modal is missing %q", want)
		}
	}
}

// TestSnapshotsMarkupAndGuards pins the Snapshots modal, as Tart Oven has it: the row item directly above Edit device,
// the modal with its title, a × button and a Close button, the focus trap, the snapshot section inside it (and not in
// Edit device or Device properties), the shared guards the section uses, and openSnapshots, which loads the list.
func TestSnapshotsMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"menuItem('Snapshots…', busy, () => openSnapshots(d, btn)),",
		`<div id="snapshotsModal" class="modal hidden" role="dialog" aria-modal="true" aria-labelledby="snapshotsTitle">`,
		`<h3 id="snapshotsTitle">Snapshots</h3>`,
		`<button type="button" class="ghost" data-close="snapshotsModal" aria-label="Close" title="Close">×</button>`,
		`<button type="button" id="snapshotsClose" class="ghost" data-close="snapshotsModal">Close</button>`,
		`<div data-section="snap">`,
		"$('snapshotsModal').addEventListener('keydown', e => trapModalFocus('snapshotsModal', e));",
		"if (id === 'settingsModal' || id === 'snapshotsModal') settingsReset();",
		"document.querySelectorAll('#settingsModal [data-section], #snapshotsModal [data-section]')",
		"settingsCall('snap', '/api/device/snapshot', { id: settingsDeviceId, action: action, name: name });",
		"apiFetch('/api/device/snapshots?id=' + encodeURIComponent(id));",
		"if (gen !== settingsGen || !settingsListSeq.isCurrent(seq)) return;",
		"const problem = snapshotNameError(name);",
		"'Load this snapshot? Everything since it was saved is lost.'",
		"el('span', { text: name })",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the snapshots modal is missing %q", want)
		}
	}
	menu := funcBody(t, s, "function buildRowMenu(")
	snap, edit, sep := strings.Index(menu, "menuItem('Snapshots…'"), strings.Index(menu, "menuItem('Edit device…'"), strings.Index(menu, "sep()")
	if snap < 0 || edit <= snap || sep <= edit {
		t.Error("Snapshots… must sit directly above Edit device, which sits above the separator")
	}
	open := funcBody(t, s, "function openSnapshots(")
	for _, want := range []string{"settingsRunning = d.state === 'running';", "openModal('snapshotsModal'", "loadSnapshots();"} {
		if !strings.Contains(open, want) {
			t.Errorf("openSnapshots is missing %q", want)
		}
	}
	// The snapshot controls live only in their own modal.
	snapModal := modalBlock(t, s, "snapshotsModal")
	// The modal title already says Snapshots, so the body has no second heading.
	if strings.Contains(snapModal, `<h3 class="dy-section-head">Snapshots</h3>`) {
		t.Error("the snapshots modal must not repeat the Snapshots heading inside its body")
	}
	edit2 := modalBlock(t, s, "editDeviceModal")
	settings := modalBlock(t, s, "settingsModal")
	for _, id := range []string{"snapName", "snapSave", "snapRefresh", "snapNameError", "snapList", "snapStatus"} {
		if !strings.Contains(snapModal, `id="`+id+`"`) {
			t.Errorf("%s is missing from the snapshots modal", id)
		}
		if strings.Contains(edit2, `id="`+id+`"`) || strings.Contains(settings, `id="`+id+`"`) {
			t.Errorf("%s is still in the Edit device or Device properties modal", id)
		}
	}
}

// TestRowMenuAndDevicePropertiesLabels pins the "..." menu after the cleanup: the window items and Run
// script are gone from the row menu (the terminal keeps its own Run script button), and the settings modal
// is called Device properties in the menu and in its title. The settings modal keeps its id.
func TestRowMenuAndDevicePropertiesLabels(t *testing.T) {
	s := page(t)
	from := strings.Index(s, "function buildRowMenu(")
	to := strings.Index(s[from:], "\n}\n")
	if from < 0 || to < 0 {
		t.Fatal("buildRowMenu not found")
	}
	menu := s[from : from+to]
	for _, gone := range []string{"Run script…", "win.label", "headless.label", "'Settings…'", "Run with window", "Restart with window", "Restart headless"} {
		if strings.Contains(menu, gone) {
			t.Errorf("the row menu still has %q", gone)
		}
	}
	for _, want := range []string{
		"menuItem('Device properties…', offline, () => openSettings(d, btn)),",
		"menuItem('Run with arguments…', busy, () => openArgs(d, btn)),",
	} {
		if !strings.Contains(menu, want) {
			t.Errorf("the row menu is missing %q", want)
		}
	}
	for _, want := range []string{
		`<h3 id="settingsTitle">Device properties</h3>`,
		"$('settingsTitle').textContent = 'Device properties: ' + d.name;",
		`id="settingsModal"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the device properties modal is missing %q", want)
		}
	}
	if strings.Contains(s, "'Settings: ' + d.name") {
		t.Error("the settings modal title still says Settings")
	}
}

// TestEnrollmentMarkupAndGuards pins the Enrollment modal: the row item and the QR pill, the calls it makes, the
// generation guard that drops late replies, the running-device rules, the text-only server text, and the rule
// that the link is never stored or logged.
func TestEnrollmentMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"menuItem('Enrollment…', false, () => openEnrollment(d, btn)),",
		"if (d.enrollQR === true) nameKids.push(el('span', { class: 'pill dy-qr-pill', text: 'QR',",
		"enrollFromList(list);",
		"initEnrollment();",
		"if (id === 'enrollModal') enrollReset();",
		`id="enrollModal" class="modal hidden" role="dialog"`,
		"Open on device</button>",
		`<select id="enrollProfileSelect" aria-describedby="enrollProfileHint"></select>`,
		`<h4 class="dy-section-head">Use a link or token instead</h4>`,
		`<button type="button" id="enrollRunBtn">Enroll</button>`,
		`<p id="enrollRunStatus" class="banner hidden" role="status" aria-live="polite"></p>`,
		"$('enrollRunBtn').addEventListener('click', enrollRun);",
		"apiFetch('/api/device/enroll', { id: d.id, profile: profile });",
		"apiFetch('/api/tasks');",
		"const ENROLL_POLL_MS = 2000;",
		"enrollRunTimer = setTimeout(() => enrollPoll(gen, t.id), ENROLL_POLL_MS);",
		"$('enrollRunBtn').disabled = !running || !!note || following || !$('enrollProfileSelect').value;",
		"enrollProfiles = list;\n  renderEnrollProfileSelect();",
		"const t = list.find(x => x && x.id === id);",
		"Needs a Google Play image (a device whose image name contains playstore).",
		"byodImageWarning(d && d.image)",
		"apiFetch('/api/device/info?id=' + encodeURIComponent(d.id));",
		"apiFetch('/api/device/open-url', { id: d.id, url: url });",
		"const problem = enrollLinkError(url);",
		"if (gen !== enrollGen) return;",
		"if (gen === enrollGen) { enrollBusy.profile = false; enrollSync(); }",
		"'Start the device first.'",
		"'Start the device to check its Android version and enrollment.'",
		"trapModalFocus('enrollModal', e)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("enrollment is missing %q", want)
		}
	}
	from := strings.Index(s, "// ---- Enrollment: Manager for Android (Enrollment… in the row menu) ----")
	to := strings.Index(s, "// ---- Terminal (run a command on a running device) ----")
	if from < 0 || to < from {
		t.Fatal("enrollment script block not found or out of order")
	}
	block := s[from:to]
	for _, bad := range []string{"innerHTML", "console.", "localStorage", "sessionStorage"} {
		if strings.Contains(block, bad) {
			t.Errorf("the enrollment script contains %q; server text goes through text:, and the link is never stored or logged", bad)
		}
	}
}

// TestEnrollmentSectionOrder pins the order of the enrollment sections: requirements, then the work profile.
func TestEnrollmentSectionOrder(t *testing.T) {
	s := page(t)
	heads := []string{
		`<h3 class="dy-section-head">Requirements</h3>`,
		`<h3 class="dy-section-head">Work profile (BYOD, no factory reset)</h3>`,
	}
	last := -1
	for _, h := range heads {
		i := strings.Index(s, h)
		if i < 0 {
			t.Fatalf("enrollment section heading missing: %s", h)
		}
		if i <= last {
			t.Errorf("enrollment section %q is out of order", h)
		}
		last = i
	}
}

// TestRequirementsIsABulletList: the Requirements section is one real bulleted list. Android 13, Google Play services
// and the device's owner state come in that order, and the owner state is the last item.
func TestRequirementsIsABulletList(t *testing.T) {
	modal := enrollmentModal(t, page(t))
	const head = `<h3 class="dy-section-head">Requirements</h3>`
	i := strings.Index(modal, head)
	if i < 0 {
		t.Fatal("the Requirements heading is missing from the enrollment modal")
	}
	rest := strings.TrimSpace(modal[i+len(head):])
	if !strings.HasPrefix(rest, `<ul id="enrollRequirements" class="dy-req-list">`) {
		t.Fatal("Requirements must be a ul (id enrollRequirements, class dy-req-list) right under its heading")
	}
	end := strings.Index(rest, "</ul>")
	if end < 0 {
		t.Fatal("the Requirements list is not closed")
	}
	list := rest[:end]
	if n := strings.Count(list, "<li"); n < 3 {
		t.Errorf("Requirements has %d items, want at least 3", n)
	}
	for _, want := range []string{
		"<li>Android 13 or later</li>",
		"<li>An EMM solution that uses Google's default policy controller app (e.g.: Jamf's Manager for Android)</li>",
		"<li>Google Play services (use a Google Play image: its name contains playstore)</li>",
		`<li id="enrollStatus" class="hidden" role="status" aria-live="polite"></li>`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("Requirements is missing %q", want)
		}
	}
	if last := strings.LastIndex(list, "<li"); !strings.Contains(list[last:], `id="enrollStatus"`) {
		t.Error("the owner status item must be the last bullet")
	}
	if strings.Contains(list, "<p") || strings.Contains(list, "<div") {
		t.Error("Requirements must hold only list items: no paragraph or div inside the list")
	}
}

// TestNoEnrolmentSpelling: the page says enrollment everywhere, never enrolment.
func TestNoEnrolmentSpelling(t *testing.T) {
	if strings.Contains(strings.ToLower(page(t)), "enrolment") {
		t.Error(`the page contains the misspelling "enrolment"; use "enrollment"`)
	}
}

// TestEnrollmentModalEndsWithLinkStatus: the QR image, enrollment token and Wipe sections were removed from the
// Enrollment modal, and the numbered help under the link box was removed too. The link box ends with the Open on
// device button, and only the status banner comes after it.
func TestEnrollmentModalEndsWithLinkStatus(t *testing.T) {
	modal := enrollmentModal(t, page(t))
	const openBtn = `<button type="button" id="enrollOpenBtn" class="ghost">Open on device</button>`
	i := strings.Index(modal, openBtn)
	if i < 0 {
		t.Fatal("the Open on device button is missing from the enrollment modal")
	}
	rest := modal[i+len(openBtn):]
	if !strings.Contains(rest, `<p id="enrollProfileStatus" class="banner hidden" role="status" aria-live="polite"></p>`) {
		t.Error("the enrollment status banner must stay after the link box")
	}
	if strings.Contains(rest, "<button") || strings.Contains(rest, "How it works") {
		t.Error("the enrollment modal must end with the status banner after the link box: no buttons and no How it works link")
	}
	if strings.Contains(rest, "<input") || strings.Contains(rest, "dy-section-head") {
		t.Error("the enrollment modal still has an input or a section after the link box")
	}
	if !strings.Contains(modal, `id="enrollClose"`) {
		t.Error("the enrollment modal lost its close button")
	}
}

// TestEnrollmentRemovedControlsGone: the QR image, enrollment token and Wipe controls were removed from the
// Enrollment modal. Their ids, handlers, endpoints and text must not come back. The device list keeps its
// Wipe action in the row menu, and the QR pill in the device row is not part of this check.
func TestEnrollmentRemovedControlsGone(t *testing.T) {
	s := page(t)
	counts := idCounts(s)
	for _, id := range []string{"enrollWipeBtn", "enrollQrFile", "enrollQrPill", "enrollQrRemoveBtn", "enrollQrStatus",
		"enrollToken", "enrollTypeBtn", "enrollTokenHint", "enrollTokenStatus"} {
		if counts[id] != 0 {
			t.Errorf("removed element id %q is still in the page", id)
		}
		if strings.Contains(s, "$('"+id+"')") {
			t.Errorf("the page still looks up removed element %q", id)
		}
	}
	for _, bad := range []string{
		"QR image for the device camera",
		"Enrollment token",
		"Type on device",
		"If a step fails",
		"enroll-qr",
		"/api/device/input",
		"enrollTypeToken",
		"enrollUploadQr",
		"enrollClearQr",
		"enrollQrOn",
		"enrollImageError",
		"enrollTokenError",
		"ENROLL_IMAGE_MAX",
		"ENROLL_TOKEN_MAX",
	} {
		if strings.Contains(s, bad) {
			t.Errorf("the page still contains %q; the QR image, token and Wipe controls were removed from the Enrollment modal", bad)
		}
	}
	if !strings.Contains(s, `id="enrollProfileStatus"`) {
		t.Error("the enrollment status banner must stay: the step buttons write to it")
	}
}

// TestEnrollmentModalHasNoRelaySwitchOrNumberedHelp: the server turns the IPv4 relay on by itself when an enrollment
// runs or a link is opened, so the page has no relay switch and no numbered steps under the link box. The device
// row no longer shows a relay tag; the relay state is a row in the device details modal instead.
func TestEnrollmentModalHasNoRelaySwitchOrNumberedHelp(t *testing.T) {
	s := page(t)
	modal := enrollmentModal(t, s)
	for _, bad := range []string{"enrollRelay", "IPv4 relay", "enrollLinkHint", "enrollPlayHint",
		"1. Use a Google Play image", "2. Turn on", "3. Paste the enrollment link", "4. At Sign in", "5. When it shows managed"} {
		if strings.Contains(modal, bad) {
			t.Errorf("the enrollment modal still has %q", bad)
		}
	}
	for _, bad := range []string{"enrollRelay", "enrollRelayStatus", "enrollSetRelay", "renderRelay(", "/api/device/relay"} {
		if strings.Contains(s, bad) {
			t.Errorf("the page still has %q; the server turns the relay on by itself", bad)
		}
	}
	if strings.Contains(funcBody(t, s, "function deviceRow(d) {"), "dy-relay-pill") {
		t.Error("the device row must not show a relay tag; the relay state is in the device details modal")
	}
	if !strings.Contains(funcBody(t, s, "function fillDeviceInfo(d) {"), "['IPv4 relay', d.ipv4Relay === true ? 'On' : 'Off'],") {
		t.Error("the device details modal must show an 'IPv4 relay' row")
	}
}

// TestEnrollmentModalSkipMatchesTenant: Skip at the work-account sign-in works only when the tenant does not require
// an account (a tenant test on 2026-11-25). The old warning "Do not tap Skip: enrollment fails without an account"
// was wrong for those tenants and must not come back.
func TestEnrollmentModalSkipMatchesTenant(t *testing.T) {
	s := page(t)
	const old = "Do not tap Skip: enrollment fails without an account."
	if strings.Contains(s, old) {
		t.Errorf("the page still says %q; Skip works when the tenant does not require an account", old)
	}
}

// enrollmentModal returns the markup of the Enrollment modal only.
func enrollmentModal(t *testing.T, s string) string {
	t.Helper()
	from := strings.Index(s, `<div id="enrollModal"`)
	to := strings.Index(s, "<!-- ================= MODAL: DEVICE ACTION")
	if from < 0 || to <= from {
		t.Fatal("enrollment modal markup not found")
	}
	return s[from:to]
}

// TestEnrollmentWindowUsesProfiles: the Enrollment window picks a saved profile, starts the enrollment with its id,
// follows the task, and keeps the link box under its own label.
func TestEnrollmentWindowUsesProfiles(t *testing.T) {
	modal := enrollmentModal(t, page(t))
	for _, want := range []string{
		`<label for="enrollProfileSelect">Enrollment profile</label>`,
		`<button type="button" id="enrollRunBtn">Enroll</button>`,
		`<h4 class="dy-section-head">Use a link or token instead</h4>`,
		`<label for="enrollLink">Enrollment link or token</label>`,
	} {
		if !strings.Contains(modal, want) {
			t.Errorf("the Enrollment window is missing %q", want)
		}
	}
	if strings.Index(modal, `id="enrollRunBtn"`) > strings.Index(modal, `id="enrollLink"`) {
		t.Error("the profile Enroll button must sit above the link box")
	}
	// The old warning and any other claim that Skip always fails must be gone from the page.
	if strings.Contains(page(t), "enrollment fails without an account") {
		t.Error("the page still claims enrollment fails without an account")
	}
}

// TestPageHasNoFullyManagedEnrollment: fully managed (device owner) and COPE enrollment were removed from the page
// (2026-11-24). Only the work profile (BYOD) path stays, so none of these words or endpoints may come back.
func TestPageHasNoFullyManagedEnrollment(t *testing.T) {
	s := page(t)
	for _, bad := range []string{
		"COPE",
		"Fully managed",
		"fully managed",
		"Set as device owner",
		"Install Android Device Policy",
		"/api/device/install-dpc",
		"/api/device/set-owner",
	} {
		if strings.Contains(s, bad) {
			t.Errorf("the page still contains %q; fully managed and COPE enrollment were removed", bad)
		}
	}
}

// TestPageHasNoSetupScreenEnrollment: the Welcome screen QR scan and afw#setup need a fully managed device, which the
// page no longer offers (2026-11-24). Neither may come back in the enrollment text.
func TestPageHasNoSetupScreenEnrollment(t *testing.T) {
	s := page(t)
	for _, bad := range []string{"afw#", "Welcome screen"} {
		if strings.Contains(s, bad) {
			t.Errorf("the page still contains %q; the setup screen enrollment path was removed", bad)
		}
	}
}

// TestSpacingClassesBelowMarker pins two gaps: 20px under the Android SDK Settings info block (above the SDK folder
// field) and 18px above the Launch at login toggle. Both classes sit below the additions marker.
func TestSpacingClassesBelowMarker(t *testing.T) {
	s := page(t)
	own := s[strings.Index(s, additionsMarker):]
	if !strings.Contains(own, ".dy-sdk-info-gap { margin-bottom: 20px; }") {
		t.Error("the SDK info block needs a 20px gap from a class below the additions marker")
	}
	if !strings.Contains(own, ".dy-toggle-gap { margin-top: 18px; }") {
		t.Error("the Launch at login toggle needs an 18px gap above it from a class below the additions marker")
	}
	prereq := strings.Index(s, `id="prereqPanel"`)
	sdkField := strings.Index(s, `id="sdkPathInput"`)
	if prereq < 0 || sdkField < prereq || !strings.Contains(s[prereq:sdkField], `<div class="kv-section dy-sdk-info-gap">`) {
		t.Error("the Android SDK Settings info block must carry dy-sdk-info-gap, above the SDK folder field")
	}
	toggle := strings.Index(s, `id="launchAtLogin"`)
	if toggle < 0 || !strings.Contains(s[:toggle], `<div class="toggle-group toggle-group-only dy-toggle-gap">`) {
		t.Error("the Launch at login toggle group must carry dy-toggle-gap")
	}
}

// The Launch at login toggle acts at once: it sits in Server Settings, posts on
// change and is not one of the fields the Save bar tracks.
func TestLaunchAtLoginIsImmediateNotSaved(t *testing.T) {
	s := page(t)
	panel := s[strings.Index(s, `id="panelServer"`):strings.Index(s, `id="panel-addons"`)]
	for _, text := range []string{`id="launchAtLogin"`, `id="launchAtLoginStatus"`} {
		if !strings.Contains(panel, text) {
			t.Errorf("Server Settings is missing %q", text)
		}
	}
	if !strings.Contains(s, "$('launchAtLogin').addEventListener('change', e => setLaunchAgent(e.target.checked));") {
		t.Error("the Launch at login toggle must post on change")
	}
	start := strings.Index(s, "['maxRunning', 'sdkPathInput', 'avdPathInput', 'serverLabel'")
	if start < 0 {
		t.Fatal("the Save bar's field list is missing")
	}
	list := s[start : start+strings.Index(s[start:], "]")+1]
	if strings.Contains(list, "launchAtLogin") {
		t.Error("the Launch at login toggle must not be in the Save bar's field list")
	}
}

// The Check for DroidYard updates switch sits in Server Settings, is saved with the Configuration form (it is
// tracked by the Save bar) and refreshes the update banner after a save. The server flag is inverted: the
// switch is on when disableUpdateCheck is false.
func TestCheckUpdatesSwitchIsSavedAndRefreshesBanner(t *testing.T) {
	s := page(t)
	markup := `<div class="toggle-item"><label class="radio"><span class="toggle"><input type="checkbox" id="checkUpdates"><span class="slider"></span></span> Check for DroidYard updates</label></div>`
	if !strings.Contains(s, markup) {
		t.Fatal("the Check for DroidYard updates switch is missing or has the wrong markup")
	}
	panel := s[strings.Index(s, `id="panelServer"`):strings.Index(s, `id="panel-addons"`)]
	if !strings.Contains(panel, `id="checkUpdates"`) {
		t.Error("the Check for DroidYard updates switch must sit in Server Settings")
	}
	for _, text := range []string{
		"$('checkUpdates').checked = updateCheckOn(c.disableUpdateCheck);",
		"if ('disableUpdateCheck' in o) { $('checkUpdates').checked = updateCheckOn(o.disableUpdateCheck); }",
		"disableUpdateCheck: disableUpdateCheckFrom($('checkUpdates').checked),",
		"disableUpdateCheck: snap.disableUpdateCheck,",
		"$('checkUpdates').addEventListener('change', () => setConfigDirty(true));",
	} {
		if !strings.Contains(s, text) {
			t.Errorf("update-check wiring is missing %q", text)
		}
	}
	save := strings.Index(s, "async function saveConfig() {")
	if save < 0 {
		t.Fatal("saveConfig is missing")
	}
	if !strings.Contains(s[save:], "    loadScheduler();\n    loadUpdate();\n") {
		t.Error("saveConfig must call loadUpdate after a successful save")
	}
}

// TestModalsHaveCloseButton pins the header close button of every modal: a button with data-close for its own
// id and aria-label "Close". The sign-in modal is the exception. It is sticky and must not be closable.
func TestModalsHaveCloseButton(t *testing.T) {
	s := page(t)
	opens := regexp.MustCompile(`<div id="([A-Za-z0-9]+)" class="modal hidden"[^>]*>`).FindAllStringSubmatchIndex(s, -1)
	if want := strings.Count(s, `class="modal hidden"`); len(opens) != want {
		t.Fatalf("matched %d modal containers, the page has %d", len(opens), want)
	}
	buttons := regexp.MustCompile(`<button [^>]*>`)
	for i, m := range opens {
		id := s[m[2]:m[3]]
		start, end := m[0], len(s)
		if i+1 < len(opens) {
			end = opens[i+1][0]
		}
		if j := strings.Index(s[start:end], "<script"); j >= 0 {
			end = start + j
		}
		closeBtn := false
		for _, b := range buttons.FindAllString(s[start:end], -1) {
			if strings.Contains(b, `data-close="`+id+`"`) && strings.Contains(b, `aria-label="Close"`) {
				closeBtn = true
			}
		}
		if strings.Contains(s[start:m[1]], "data-sticky") {
			if closeBtn {
				t.Errorf("%s is sticky and must not have a close button", id)
			}
			continue
		}
		if !closeBtn {
			t.Errorf("%s has no close button: a button with data-close=%q and aria-label=\"Close\"", id, id)
		}
	}
}

// TestEveryModalTrapsTab pins Tab focus in every modal in the markup. Each modal's keydown listener must call a trap:
// trapModalFocus with its own id, or trapTermFocus, trapActionFocus or trapWizardFocus. Without one, Tab leaves the dialog.
func TestEveryModalTrapsTab(t *testing.T) {
	s := page(t)
	modals := regexp.MustCompile(`<div id="([A-Za-z0-9]+)" class="modal hidden"`).FindAllStringSubmatch(s, -1)
	if len(modals) == 0 {
		t.Fatal("no modals found in the markup")
	}
	listeners := regexp.MustCompile(`\$\('([A-Za-z0-9]+)'\)\.addEventListener\('keydown', (?:e => trapModalFocus\('([A-Za-z0-9]+)', e\)|(trapTermFocus|trapActionFocus|trapWizardFocus))\)`)
	trapped := map[string]bool{}
	for _, m := range listeners.FindAllStringSubmatch(s, -1) {
		if m[2] != "" && m[2] != m[1] {
			t.Errorf("%s listens for Tab with trapModalFocus(%q): each modal traps its own id", m[1], m[2])
			continue
		}
		trapped[m[1]] = true
	}
	for _, m := range modals {
		if !trapped[m[1]] {
			t.Errorf("%s has no Tab trap: add $('%s').addEventListener('keydown', e => trapModalFocus('%s', e))", m[1], m[1], m[1])
		}
	}
}

// TestActionModalDoneState pins the shared action modal's Cancel label. Reopening restores Cancel, a finished
// action reads Close, and a failed one keeps Cancel and re-enables its confirm button for a retry.
func TestActionModalDoneState(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		`<button type="button" id="actionCancelBtn" class="ghost" data-close="actionModal">Cancel</button>`,
		"function cancelButtonLabel(state) {",
		"  return state === 'done' ? 'Close' : 'Cancel';",
		"  $('actionCancelBtn').textContent = cancelButtonLabel(state);",
		"  actionSetState('idle');",
		"if (e.key === 'Enter' && actionSubmit && (actionState === 'idle' || actionState === 'failed'))",
		"if (actionState === 'idle' || actionState === 'failed') actionConfirm('Wipe', true, !wipeNameMatches(input.value, d.name));",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("action modal is missing %q", want)
		}
	}
	// Install, Push, Open URL and Wipe each end in done or failed. Reboot closes itself on success.
	if n := strings.Count(s, "actionSetState(ok ? 'done' : 'failed');"); n != 4 {
		t.Errorf("expected 4 finish paths that set done or failed, found %d", n)
	}
}

// TestImageVariantsMarkup pins the Google Play rows: the variant label, the enrollment pill, the hint under
// the table title, the default image in the create and wizard selects, and no hiding of uninstalled Play images.
func TestImageVariantsMarkup(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		`<p id="imagesHint" class="field-hint">Manager for Android enrollment needs a Google Play image.</p>`,
		"google_apis_playstore_ps16k: 'Google Play (16 KB pages)'",
		"img.variantLabel || VARIANT_TEXT[variant] || variant",
		"imageVariantPill(variant)",
		"const shown = model.images;",
		"defaultImageId(installed)",
		"defaultImageId(images)",
		"return api + ', ' + variant;",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(s, "imageVariant(img) !== 'google_apis_playstore'") {
		t.Error("the image list still hides uninstalled Google Play images")
	}
}

// TestImageDeleteMarkupAndGuards pins the delete button on installed images: the trash icon from Tart Oven,
// the call to the delete endpoint, the toast on success, the guards shared with Install, and the button
// sizing below the additions marker. The confirmation itself is in the modal (see the tests below).
func TestImageDeleteMarkupAndGuards(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"apiFetch('/api/images/delete', { id: img.id });",
		"type: 'button', class: 'danger dy-icon-danger', title: 'Delete this image',",
		"'aria-label': 'Delete image ' + imageLabel(img),",
		"disabled: guard || !!model.deletingImage,",
		"[svgNode('trash')]",
		"disabled: busy || guard,",
		"const guard = !!model.installingImage || !!activeTask();",
		"toast('Image deleted', imageLabel(img) + ' was removed.', 'ok');",
		"function toast(title, text, type) {",
		"trash: '<svg width=\"16\" height=\"16\" viewBox=\"0 0 24 24\"",
		"<path d=\"M3 6h18\"/><path d=\"M8 6V4h8v2\"/><path d=\"M19 6l-1 14H6L5 6\"/><path d=\"M10 11v6M14 11v6\"/></svg>',",
		`<div id="toasts"></div>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("image delete is missing %q", want)
		}
	}
	from := strings.Index(s, "function toast(title, text, type) {")
	if from >= 0 {
		body := s[from:]
		if end := strings.Index(body, "\n}\n"); end >= 0 && strings.Contains(body[:end], "innerHTML") {
			t.Error("toast must set its text with textContent, not innerHTML")
		}
	}
	marker := strings.Index(s, additionsMarker)
	rule := ".dy-icon-danger { flex: none; width: 38px; height: 38px; padding: 0; }"
	at := strings.Index(s, rule)
	if at < 0 || at < marker {
		t.Error("the trash button size rule must sit below the DroidYard additions marker")
	}
	if !strings.Contains(s, ".dy-icon-danger svg { flex: none; width: 18px; height: 18px; display: block; }") {
		t.Error("the trash icon must be 18px inside the 38px button")
	}
}

// TestDeleteImageModalMatchesDeleteDevice pins the image confirmation to the device one: the same markup
// with its own ids and title, so the two dialogs look and close the same way.
func TestDeleteImageModalMatchesDeleteDevice(t *testing.T) {
	s := page(t)
	start := strings.Index(s, `<div id="deleteDeviceModal"`)
	if start < 0 {
		t.Fatal("deleteDeviceModal is missing from the markup")
	}
	end := strings.Index(s[start:], "\n</div>\n")
	if end < 0 {
		t.Fatal("deleteDeviceModal has no closing tag")
	}
	device := s[start : start+end+len("\n</div>")]
	want := strings.NewReplacer("deleteDevice", "deleteImage", "Delete device", "Delete image").Replace(device)
	if !strings.Contains(s, want) {
		t.Errorf("deleteImageModal must match deleteDeviceModal in markup, expected:\n%s", want)
	}
	for _, want := range []string{
		`<button type="button" id="deleteImageCancelBtn" class="ghost" data-close="deleteImageModal">Cancel</button>`,
		`<button type="button" id="deleteImageConfirmBtn" class="danger">Delete</button>`,
		`<p id="deleteImageError" class="banner bad hidden" role="alert"></p>`,
		"'Delete \"' + imageLabel(img) + '\"? The image files are removed from the Android SDK. This cannot be undone. Install it again to use it.'",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("image delete modal is missing %q", want)
		}
	}
}

// TestTrashButtonOpensDeleteImageModal pins the flow: the trash button opens the modal with the image in the
// model, Delete calls the endpoint with both buttons disabled while it runs, a failure shows the server's text
// in the modal and keeps it open, Escape and the backdrop close it through the shared handlers, and Tab stays
// trapped. The image row no longer carries an inline confirmation.
func TestTrashButtonOpensDeleteImageModal(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"on: { click: e => openImageDelete(img, e.currentTarget) },",
		"function openImageDelete(img, opener) {",
		"model.imageDelete = img;",
		"openModal('deleteImageModal', opener, $('deleteImageCancelBtn'));",
		"if (id === 'deleteImageModal') model.imageDelete = null;",
		"$('deleteImageConfirmBtn').addEventListener('click', confirmImageDelete);",
		"$('deleteImageModal').addEventListener('keydown', e => trapModalFocus('deleteImageModal', e));",
		"cancel.disabled = true;",
		"ok.disabled = true;",
		"showMsg($('deleteImageError'), e.message);",
		"closeModal('deleteImageModal');",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("image delete flow is missing %q", want)
		}
	}
	from := strings.Index(s, "function imageRow(img) {")
	if from < 0 {
		t.Fatal("imageRow is missing")
	}
	row := s[from:]
	if end := strings.Index(row, "\n}\n"); end >= 0 {
		row = row[:end]
	}
	for _, gone := range []string{"Delete it", "askImageDelete", "imageAsk", "data-confirm", "cannot be recovered"} {
		if strings.Contains(row, gone) {
			t.Errorf("imageRow still has %q: the inline confirmation must go", gone)
		}
	}
}

// TestCloneMenuItem pins the Clone… row item: it sits between Snapshots… and Edit device…, it is enabled only for a
// stopped device (deviceActions), a device in any other state shows it disabled with the reason as its title, and
// it opens the Create Device form in clone mode with this device as the source. The Activity label names the kind.
func TestCloneMenuItem(t *testing.T) {
	s := page(t)
	menu := funcBody(t, s, "function buildRowMenu(")
	for _, want := range []string{
		"const menuItem = (text, disabled, run, cls, title) => el('button', {",
		"const cloneTitle = allowed.clone ? null : 'Stop the device first to clone it.';",
		"menuItem('Clone…', busy || !allowed.clone, () => openCreateDeviceModal(btn, d.id), null, cloneTitle),",
	} {
		if !strings.Contains(menu, want) {
			t.Errorf("the row menu is missing %q", want)
		}
	}
	snap, clone, edit := strings.Index(menu, "menuItem('Snapshots…'"), strings.Index(menu, "menuItem('Clone…'"), strings.Index(menu, "menuItem('Edit device…'")
	if snap < 0 || clone <= snap || edit <= clone {
		t.Error("Clone… must sit between Snapshots… and Edit device…")
	}
	if !strings.Contains(funcBody(t, s, "function deviceActions("), "clone: state === 'stopped',") {
		t.Error("deviceActions must allow clone for a stopped device only")
	}
	open := funcBody(t, s, "function openCreateDeviceModal(")
	for _, want := range []string{
		"function openCreateDeviceModal(opener, sourceId) {",
		"createDeviceMode = 'clone';",
		"if (sourceId) $('cloneSource').value = sourceId;",
		"openModal('createDeviceModal', opener, $('newName'));",
	} {
		if !strings.Contains(open, want) {
			t.Errorf("openCreateDeviceModal is missing %q", want)
		}
	}
	if !strings.Contains(s, "'device-clone': 'Clone device',") {
		t.Error("the Activity label map must name device-clone")
	}
}

// TestEnrollProfilesPanelSitsInImageManagement: the panel is in the Image Management tab, after Create Device and
// before System Images. Its token box is a password field, and it uses Tart Oven's step markup.
func TestEnrollProfilesPanelSitsInImageManagement(t *testing.T) {
	s := page(t)
	imagesTab := strings.Index(s, `id="tab-images"`)
	createAt := strings.Index(s, `id="panel-create-device"`)
	panelAt := strings.Index(s, `id="panel-enroll-profiles"`)
	imagesPanelAt := strings.Index(s, `id="imagesPanel"`)
	configTab := strings.Index(s, `id="tab-config"`)
	if imagesTab < 0 || createAt < 0 || panelAt < 0 || imagesPanelAt < 0 || configTab < 0 {
		t.Fatal("tab-images, panel-create-device, panel-enroll-profiles, imagesPanel and tab-config must all be in the markup")
	}
	if !(imagesTab < createAt && createAt < panelAt && panelAt < imagesPanelAt && imagesPanelAt < configTab) {
		t.Error("the Enrollment Profiles panel must sit in the Image Management tab, after Create Device and before System Images")
	}
	// The panel is a collapsible panel like System Images: its title row holds the heading and the Add button.
	panel := s[panelAt:imagesPanelAt]
	if !strings.Contains(s, `class="panel collapsible" id="panel-enroll-profiles"`) {
		t.Error("the Enrollment Profiles panel must be a collapsible panel, as System Images is")
	}
	titleRow := `<div class="dy-title-row">` + "\n" +
		`        <h2>BYOD Enrollment Tokens for EMM</h2>` + "\n" +
		`        <button type="button" class="ghost" id="addEnrollProfileBtn">+ Add Token</button>` + "\n" +
		`      </div>`
	if !strings.Contains(panel, titleRow) {
		t.Error("the Enrollment Profiles title row must be the dy-title-row with the heading and the Add button, as in System Images")
	}
	if !strings.Contains(panel, `<p class="field-hint">Add your BYOD enrollment tokens`) {
		t.Error("the one-line intro must be a field-hint paragraph")
	}
	if !strings.Contains(panel, `<div class="table-wrap">`) {
		t.Error("the profile table must sit in a table-wrap, as System Images does")
	}
	for _, gone := range []string{"jamf-step", "jamf-step-num", "jamf-step-head", "Enrollment Profiles</h3>", ">1</span>"} {
		if strings.Contains(panel, gone) {
			t.Errorf("the Enrollment Profiles panel still has %q; the jamf-step box and number badge were removed", gone)
		}
	}
	if !strings.Contains(s, `type="text" id="enrollProfileToken"`) {
		t.Error("the token box must be a plain text field, so the saved token can be read and checked")
	}
	if strings.Contains(s, `type="password" id="enrollProfileToken"`) {
		t.Error("the token box must not be a password field")
	}
	for _, old := range []string{"never shown again", "Leave empty to keep the saved token", "ENROLL_PROFILE_SAVED", "•••••••• (saved)"} {
		if strings.Contains(s, old) {
			t.Errorf("the page still has the old token wording or mask %q", old)
		}
	}
}

// TestEnrollProfileListShowsTheTokenInMono: a row shows the saved token in full, as plain monospace text.
func TestEnrollProfileListShowsTheTokenInMono(t *testing.T) {
	s := page(t)
	start := strings.Index(s, "function renderEnrollProfiles(")
	end := strings.Index(s, "function clearEnrollProfileErrors(")
	if start < 0 || end < start {
		t.Fatal("renderEnrollProfiles is missing or out of order")
	}
	body := s[start:end]
	if !strings.Contains(body, "el('span', { class: 'mono', text: p.token || '' })") {
		t.Error("the Token column must show p.token as monospace text")
	}
	if strings.Contains(body, "innerHTML") {
		t.Error("the profile list must not use innerHTML for the token")
	}
}

// TestEnrollProfileEditorKeepsTheSavedToken: an edit opens with the saved token in its box, and the editor has no
// wording that says the token is hidden or that an empty box keeps it.
func TestEnrollProfileEditorKeepsTheSavedToken(t *testing.T) {
	s := page(t)
	body := funcBody(t, s, "function openEnrollProfileEditor(")
	if !strings.Contains(body, "$('enrollProfileToken').value = p ? (p.token || '') : '';") {
		t.Error("an edit must open with the saved token in the token box")
	}
	if strings.Contains(body, "enrollProfileTokenHint") {
		t.Error("the token hint is static now; the editor must not rewrite it")
	}
	if !strings.Contains(s, `<p id="enrollProfileTokenHint" class="field-hint">The token is saved on this Mac. It shows here in full, so you can check or change it.</p>`) {
		t.Error("the token hint must describe the visible token")
	}
	check := funcBody(t, s, "function enrollProfileFormError(")
	if strings.Contains(check, "isNew") {
		t.Error("the form check must require the token on edit too; it takes no isNew flag")
	}
}

// TestEnrollProfileDeleteAsksFirst: Delete opens the confirm dialog and sends nothing until it is confirmed.
func TestEnrollProfileDeleteAsksFirst(t *testing.T) {
	s := page(t)
	start := strings.Index(s, "function askEnrollProfileDelete(")
	end := strings.Index(s, "async function confirmEnrollProfileDelete(")
	if start < 0 || end < start {
		t.Fatal("askEnrollProfileDelete is missing or out of order")
	}
	body := s[start:end]
	if !strings.Contains(body, "openModal('enrollProfileDeleteModal'") {
		t.Error("Delete must open the confirm dialog")
	}
	if strings.Contains(body, "apiFetch(") || strings.Contains(body, "confirm(") {
		t.Error("Delete must not send anything or use a browser confirm before the dialog is confirmed")
	}
}

// TestEnrollProfileRowButtonsNameTheirProfile: the Edit and Delete buttons in each row name the profile they act on.
func TestEnrollProfileRowButtonsNameTheirProfile(t *testing.T) {
	s := page(t)
	body := funcBody(t, s, "function renderEnrollProfiles(")
	for _, want := range []string{"'aria-label': 'Edit ' + p.name", "'aria-label': 'Delete ' + p.name"} {
		if !strings.Contains(body, want) {
			t.Errorf("profile row button is missing %s", want)
		}
	}
}

// TestLeavingImagesTabClosesProfileEditor: a typed profile token does not stay in the password box once the
// Image Management tab is left.
func TestLeavingImagesTabClosesProfileEditor(t *testing.T) {
	s := page(t)
	body := funcBody(t, s, "function showTab(")
	if !strings.Contains(body, "if (id !== 'images') closeEnrollProfileEditor();") {
		t.Error("showTab does not close the profile editor when another tab opens")
	}
}

// TestEnrollProfileDeleteLateReplyKeepsNewerDialog: a delete reply that arrives after the confirm dialog was opened
// for another profile must not clear that dialog's id or close it. The id is cleared and the dialog closed only
// inside the check that the dialog still holds the deleted profile.
func TestEnrollProfileDeleteLateReplyKeepsNewerDialog(t *testing.T) {
	s := page(t)
	body := funcBody(t, s, "async function confirmEnrollProfileDelete(")
	guard := "if (enrollProfileDeleteId === id) {"
	at := strings.Index(body, guard)
	if at < 0 {
		t.Fatal("confirmEnrollProfileDelete must check that the dialog still holds the profile it deleted")
	}
	closeAt := strings.Index(body, "closeModal('enrollProfileDeleteModal')")
	if closeAt < 0 || closeAt < at {
		t.Fatal("the confirm dialog must be closed inside that check")
	}
	if !strings.Contains(body[at:closeAt], "enrollProfileDeleteId = '';") {
		t.Error("the delete id must be cleared inside that check")
	}
}

// autoEnrollWarnButton is Tart Oven's warning ? tip, copied byte for byte from ../tart-oven/web/index.html.
const autoEnrollWarnButton = `<button type="button" class="help-tip warn-tip" data-help-src="autoEnrollHelp" aria-label="Warning: auto enroll is experimental" aria-expanded="false"><svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true"><path d="M8 1.5 15 14H1z" fill="currentColor"/><path d="M8 6v3.6" stroke="var(--panel)" stroke-width="1.6" stroke-linecap="round"/><circle cx="8" cy="11.7" r="0.9" fill="var(--panel)"/></svg></button>`

// TestAutoEnrollSelectsMarkup: both Create Device tabs carry an auto enroll choice that starts at None, and its
// label carries Tart Oven's experimental warning tip.
func TestAutoEnrollSelectsMarkup(t *testing.T) {
	s := page(t)
	for _, tab := range []string{"clone", "create"} {
		label := `<label for="` + tab + `AutoEnrollProfile">Auto enroll at first boot` + autoEnrollWarnButton + `</label>`
		sel := `<select id="` + tab + `AutoEnrollProfile"><option value="">None</option></select>`
		field := `<div class="field" id="` + tab + `AutoEnrollField">`
		for _, want := range []string{label, sel, field} {
			if strings.Count(s, want) != 1 {
				t.Errorf("%s tab: want exactly one %s", tab, want)
			}
		}
	}
}

// TestAutoEnrollHelpTemplate: the warning tip names a template that holds the four points the user asked for.
func TestAutoEnrollHelpTemplate(t *testing.T) {
	s := page(t)
	open := `<template id="autoEnrollHelp">`
	if strings.Count(s, open) != 1 {
		t.Fatalf("want exactly one %s", open)
	}
	start := strings.Index(s, open)
	end := strings.Index(s[start:], "</template>")
	if end < 0 {
		t.Fatal("template autoEnrollHelp is not closed")
	}
	body := s[start : start+end]
	for _, want := range []string{
		"<h4>Experimental feature</h4>",
		"<p>Auto enroll taps through the device's setup screens, so an Android or Google update that changes them can break it.</p>",
		"<li>Needs a Google Play image and a hardware profile DroidYard knows: Pixel 4, Pixel 6, Pixel 7, Pixel 8, Medium Phone, Small Phone, Tablet or Pixel Tablet.</li>",
		"<li>It uses the enrollment profile you pick (Image Management, BYOD Enrollment Tokens for EMM). DroidYard turns the IPv4 relay on for you.</li>",
		"<li>It runs once, when the device first finishes booting. Later, use Enrollment in the device's three-dot menu.</li>",
		"<li>A tenant that requires a sign-in stops the run and leaves the device as it is.</li>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("autoEnrollHelp template is missing %q", want)
		}
	}
	if n := strings.Count(body, "<li>"); n != 4 {
		t.Errorf("autoEnrollHelp has %d list items, want 4", n)
	}
}

// TestRandomSerialIsOutsideTheFieldGrid: on the Clone tab the random serial switch sits on its own line below the
// field grid, not inside it. Divs must balance in each part, which proves the grid closes first.
func TestRandomSerialIsOutsideTheFieldGrid(t *testing.T) {
	s := page(t)
	grid := strings.Index(s, "<div class=\"grid\">\n          <div class=\"field\" id=\"cloneSourceField\">")
	randAt := strings.Index(s, `<div class="toggle-item" id="cloneRandSerialField" style="margin-top: 14px;">`)
	imagesAt := strings.Index(s, `<div class="grid" id="createImageFields"`)
	if grid < 0 || randAt < 0 || imagesAt < 0 {
		t.Fatalf("markers missing (grid %d, random serial %d, image fields %d)", grid, randAt, imagesAt)
	}
	if !(grid < randAt && randAt < imagesAt) {
		t.Fatalf("order must be field grid, random serial, image fields (%d, %d, %d)", grid, randAt, imagesAt)
	}
	balance := func(part string) int { return strings.Count(part, "<div") - strings.Count(part, "</div>") }
	if n := balance(s[grid:randAt]); n != 0 {
		t.Errorf("the field grid is not closed before the random serial line (open divs %d)", n)
	}
	if n := balance(s[randAt:imagesAt]); n != 0 {
		t.Errorf("the random serial line is not closed before the image fields (open divs %d)", n)
	}
}

// TestAutoEnrollWiring: the one profile list refreshes all three selects, the create tab follows the image,
// and both submit paths send autoEnroll only when a profile is chosen.
func TestAutoEnrollWiring(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		"renderEnrollProfileSelect();\n  renderAutoEnrollSelects();",
		"  $('cloneAutoEnrollField').classList.toggle('hidden', !clone);\n  syncAutoEnrollChoice();",
		"$('newImage').addEventListener('change', syncAutoEnrollChoice);",
		"    autoEnroll: autoEnrollChoice(clone),",
		"      ...autoEnrollPart(autoEnrollChoice(false)),",
		"  select.disabled = !play;",
		"return select.disabled ? '' : select.value;",
	} {
		if strings.Count(s, want) != 1 {
			t.Errorf("want exactly one %q in the page", want)
		}
	}
}

// TestBYODEnrollmentTokenTexts pins the names the page shows for the BYOD enrollment tokens: the panel title and its
// Add button, the editor's titles and Save button, the empty-list hint, the Enrollment window's link label and its
// first requirement after Android 13.
func TestBYODEnrollmentTokenTexts(t *testing.T) {
	s := page(t)
	for _, want := range []string{
		`<h2>BYOD Enrollment Tokens for EMM</h2>`,
		`<button type="button" class="ghost" id="addEnrollProfileBtn">+ Add Token</button>`,
		`<h3 id="enrollProfileEditorTitle" style="margin: 0 0 10px 0; font-size: 14px;">Add Enrollment Token</h3>`,
		`<button type="button" id="saveEnrollProfileBtn">Save Token</button>`,
		`'Edit Enrollment Token' : 'Add Enrollment Token'`,
		`Click + Add Token to add one.`,
		`Add one in BYOD Enrollment Tokens for EMM, under Image Management.`,
		`(Image Management, BYOD Enrollment Tokens for EMM).`,
		`<label for="enrollLink">Enrollment link or token</label>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	modal := enrollmentModal(t, s)
	const req = "      <li>Android 13 or later</li>\n      <li>An EMM solution that uses Google's default policy controller app (e.g.: Jamf's Manager for Android)</li>\n"
	if !strings.Contains(modal, req) {
		t.Error("the EMM requirement must be the second Requirements bullet, right after Android 13 or later")
	}
	for _, old := range []string{"Prepare for Manager for Android", "+ Add Profile", "Save Profile", "Enrollment link from the Manager for Android"} {
		if strings.Contains(s, old) {
			t.Errorf("the page still says %q", old)
		}
	}
}

// TestEnrollLinkPrefixMatchesGo: the page builds the enrollment link from the same prefix the server uses, so the
// two cannot drift apart. A bare token becomes the link in the page (enrollLinkFrom) with this prefix.
func TestEnrollLinkPrefixMatchesGo(t *testing.T) {
	s := page(t)
	if !strings.Contains(s, enrollprofiles.LinkPrefix) {
		t.Errorf("the page does not contain the enrollment link prefix %q", enrollprofiles.LinkPrefix)
	}
	if !strings.Contains(s, "const ENROLL_LINK_PREFIX = '"+enrollprofiles.LinkPrefix+"';") {
		t.Error("ENROLL_LINK_PREFIX must be set to enrollprofiles.LinkPrefix")
	}
}

// TestRefreshDevicesProbesAndSharesTheLoader: the Refresh button POSTs to /api/devices/refresh (which probes
// every running device) and shows the list through the same helper as the cached load, so the two cannot drift.
func TestRefreshDevicesProbesAndSharesTheLoader(t *testing.T) {
	s := page(t)
	if want := "<button type=\"button\" id=\"refreshDevicesBtn\" class=\"ghost\" title=\"Check device state, internet and MDM enrollment now\">"; !strings.Contains(s, want) {
		t.Error("the Refresh button title must be \"Check device state, internet and MDM enrollment now\"")
	}
	if !strings.Contains(s, "$('refreshDevicesBtn').addEventListener('click', () => refreshDevices());") {
		t.Error("the Refresh button click must call refreshDevices")
	}
	refresh := funcBody(t, s, "async function refreshDevices() {")
	for _, want := range []string{
		"if (devicesRefreshing) return;",
		"btn.disabled = true;",
		"btn.textContent = 'Refreshing…';",
		"runDevicesLoad('/api/devices/refresh', {});",
		"} finally {",
		"btn.textContent = label;",
		"btn.disabled = false;",
	} {
		if !strings.Contains(refresh, want) {
			t.Errorf("refreshDevices is missing %q", want)
		}
	}
	if !strings.Contains(funcBody(t, s, "async function loadDevices() {"), "runDevicesLoad('/api/devices');") {
		t.Error("loadDevices must load the cached list through runDevicesLoad")
	}
	shared := funcBody(t, s, "async function runDevicesLoad(path, body) {")
	for _, want := range []string{
		"const gen = devicesSeq.next();",
		"apiFetch(path, body)",
		"if (!devicesSeq.isCurrent(gen)) return;",
		"model.devicesError = e.message;",
		"renderDevices();",
	} {
		if !strings.Contains(shared, want) {
			t.Errorf("runDevicesLoad is missing %q", want)
		}
	}
}
