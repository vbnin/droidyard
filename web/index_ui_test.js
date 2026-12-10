'use strict';
// Tests for the pure helper block in web/index.html. Plain node, no packages:
//   node web/index_ui_test.js
// The helpers are taken from the text between the two markers in the page and
// run in a function scope, so they are tested exactly as the page ships them.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const html = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
const BEGIN = '// --- pure helpers begin ---';
const END = '// --- pure helpers end ---';
const from = html.indexOf(BEGIN);
const to = html.indexOf(END);
assert.ok(from >= 0 && to > from, 'pure helper markers are missing');
const H = new Function(html.slice(from, to) + '\nreturn { updateBannerText, fmtRemaining, fmtAgo, fmtDateTime, stopTimes, timeMs, imageVariantPill, defaultImageId, validateDeviceName, validateWholeNumber, validateCount, validateNameTemplate, isTemplateDevice, cloneSourceChoices, cloneSourceLabel, batchBody, validateListen, listenNeedsRestart, escapeHtml, imageLabel, imageVariant, parseImageId, stateBadgeText, stateClass, deviceActions, windowMenuAction, runBody, formatSizeMB, formatRamDisk, formatRamGB, formatDateTime, errorTextFor, toolVersionText, isAtBottom, tailLines, sortDevices, filterDevices, validateDeviceTags, validateDeviceNotes, tagsInUse, tagListAdd, tagSuggestions, safeLinkUrl, inlineMarkdown, renderMarkdown, helpSlug, uniqueHelpId, stripRepoOnlySections, helpSearchPattern, highlightParts, formatBytes, formatRate, performanceColour, performanceStatus, uptimeText, percentOf, parseExcluded, validateClock, formatClock, schedulerStatusText, schedulerActiveText, WIZARD_STEPS, WIZARD_DEVICE_DEFAULTS, wizardClampStep, wizardNextStep, wizardPrevStep, suggestDeviceName, validateWizardDevice, wizardCompletionBody, shouldAutoOpenWizard, wizardHostStatus, wizardToolStatus, wizardToolsReady, wizardStorageStatus, wizardDownloadChoices, nextFocusIndex, makeSeq, configFormChanged, wizardFormOverlay, updateCheckOn, disableUpdateCheckFrom, shouldPoll, restartAnswered, authStatusText, securityWarnings, tlsInfoText, validateTlsFields, tlsSettingsChanged, loginErrorText, loginLockedText, isPlainHost, restartRedirectUrl, TERM_HISTORY_MAX, TERM_SCRIPT_MAX, TERM_PREVIEW_BYTES, TERM_OUT_MAX, TERM_TIMEOUT_MAX, termHistoryPush, termHistoryMove, termScriptError, termPreview, termTimeoutError, termResultLine, termResultNotes, termOutputAppend, termBlock, safeFileName, defaultPushPath, screenshotFileName, openUrlError, wipeNameMatches, splitArgs, joinArgs, osVersionWarning, ownersText, snapshotNameError, serialError, configPatchFromForm, phoneError, smsError, batteryError, geoError, enrollLinkError, enrollLinkFrom, ownerStatusText, byodImageWarning, BYOD_PLAY_NOTE, collapsedStateKey, readCollapsedState, writeCollapsedState, sdkPathError, sdkFieldText, sdkRestartText, folderPathError, avdPathError, avdFieldText, avdErrorText, avdRestartText, avdPendingNotice, storageNoteText, wizardRestartNeeded, wizardFinishDisabled, wizardStorageNoteText, wizardRestartWarningText, wizardNextDecision, wizardRestartSignature, wizardEnvWarningText, launchAgentStatusText, launchAgentErrorText, activityKindLabel, activityDurationText, activityTimeText, activityStatusClass, cancelButtonLabel, withTimeout, internetCell, managementCell, channelLine, validateAgentLease, validateAgentTemplates, validateAgentTokenName, agentWarningText, agentConnectSnippets, agentTokenDetail, agentTemplateChoices, agentTemplatesSummary, enrollProfileFormError, enrollTaskView, autoEnrollPart, autoEnrollAllowed, pageTitle };')();

const img = 'system-images;android-35;google_apis;arm64-v8a';

test('validateDeviceName accepts ASCII names and explains refusals', () => {
  assert.equal(H.validateDeviceName('pixel-test_1', []), '');
  assert.equal(H.validateDeviceName('', []), 'Enter a name.');
  assert.match(H.validateDeviceName('a b', []), /Use only letters/);
  assert.match(H.validateDeviceName('x'.repeat(41), []), /40 characters/);
  assert.equal(H.validateDeviceName('x'.repeat(40), []), '');
  assert.match(H.validateDeviceName('Dup', ['dup']), /already exists/);
  assert.match(H.validateDeviceName('<img>', []), /Use only letters/);
});

test('validateWholeNumber needs a whole number at least min', () => {
  assert.equal(H.validateWholeNumber('2048', 1), '');
  assert.equal(H.validateWholeNumber(' 7 ', 1), '');
  assert.match(H.validateWholeNumber('0', 1), /at least 1/);
  assert.match(H.validateWholeNumber('1.5', 1), /whole number/);
  assert.match(H.validateWholeNumber('-3', 1), /whole number/);
  assert.match(H.validateWholeNumber('', 1), /whole number/);
});

test('validateCount needs a whole number from 1 to 20', () => {
  assert.equal(H.validateCount('1'), '');
  assert.equal(H.validateCount(' 20 '), '');
  assert.match(H.validateCount('0'), /from 1 to 20/);
  assert.match(H.validateCount('21'), /from 1 to 20/);
  assert.match(H.validateCount('1.5'), /from 1 to 20/);
  assert.match(H.validateCount(''), /from 1 to 20/);
});

test('validateNameTemplate mirrors the server rules for name templates', () => {
  assert.equal(H.validateNameTemplate(''), '');
  assert.equal(H.validateNameTemplate('   '), '');
  assert.equal(H.validateNameTemplate('pixel-$AUTONUM'), '');
  assert.equal(H.validateNameTemplate('$RAND8'), '');
  assert.equal(H.validateNameTemplate('lab-$RAND8-$AUTONUM_x'), '');
  assert.match(H.validateNameTemplate('pixel-$AUTONUMBER'), /^Unknown variable \$AUTONUMBER\./);
  assert.match(H.validateNameTemplate('cost$5'), /^Unknown variable \$5\./);
  assert.match(H.validateNameTemplate('$'), /^Unknown variable \$\./);
  assert.match(H.validateNameTemplate('a b'), /Use only letters/);
  assert.match(H.validateNameTemplate('a.b'), /Use only letters/);
  assert.equal(H.validateNameTemplate('x'.repeat(32) + '$RAND8'), '');
  assert.match(H.validateNameTemplate('x'.repeat(33) + '$RAND8'), /40 characters or fewer/);
  assert.equal(H.validateNameTemplate('x'.repeat(38) + '$AUTONUM'), '');
  assert.match(H.validateNameTemplate('x'.repeat(39) + '$AUTONUM'), /40 characters or fewer/);
  assert.match(H.validateNameTemplate('x'.repeat(41)), /40 characters or fewer/);
});

test('cloneSourceChoices lists stopped devices only, templates first, then by name', () => {
  const devices = [
    { id: 'a', name: 'zeta', state: 'stopped', tags: [] },
    { id: 'b', name: 'Beta', state: 'running', tags: ['template'] },
    { id: 'c', name: 'mid', state: 'stopped', tags: ['Template'] },
    { id: 'd', name: 'alpha', state: 'stopped', tags: [] },
    { id: 'e', name: 'tpl', state: 'stopped', tags: ['TEMPLATE', 'lab'] },
  ];
  assert.deepEqual(H.cloneSourceChoices(devices).map(d => d.id), ['c', 'e', 'd', 'a']);
  assert.deepEqual(H.cloneSourceChoices(null), []);
  assert.deepEqual(H.cloneSourceChoices([{ id: 'x', name: 'x', state: 'error', tags: [] }]), []);
  assert.equal(H.cloneSourceLabel({ name: 'g', tags: ['TEMPLATE'] }), 'g (template)');
  assert.equal(H.cloneSourceLabel({ name: 'g', tags: [] }), 'g');
});

test('batchBody sends the source and randomSerial only for clone, and the hardware only for create', () => {
  const fields = { source: 'pix', image: 'img', profile: 'pixel_6', ramMB: '2048', diskGB: '6', nameTemplate: '', count: '3', randomSerial: true };
  assert.deepEqual(H.batchBody('clone', fields), { mode: 'clone', source: 'pix', randomSerial: true, nameTemplate: '', count: 3 });
  assert.deepEqual(H.batchBody('create', fields), { mode: 'create', image: 'img', profile: 'pixel_6', ramMB: 2048, diskGB: 6, nameTemplate: '', count: 3 });
  assert.deepEqual(H.batchBody('create', { image: 'img', profile: 'p', ramMB: 1, diskGB: 1, nameTemplate: 'n-$AUTONUM', count: 1 }).nameTemplate, 'n-$AUTONUM');
});

test('batchBody clone sends randomSerial false when the toggle is off, true when on, and true when absent', () => {
  const fields = { source: 'pix', nameTemplate: 'c-$AUTONUM', count: '2' };
  assert.deepEqual(H.batchBody('clone', { ...fields, randomSerial: false }), { mode: 'clone', source: 'pix', randomSerial: false, nameTemplate: 'c-$AUTONUM', count: 2 });
  assert.deepEqual(H.batchBody('clone', { ...fields, randomSerial: true }), { mode: 'clone', source: 'pix', randomSerial: true, nameTemplate: 'c-$AUTONUM', count: 2 });
  assert.equal(H.batchBody('clone', fields).randomSerial, true);
});

test('batchBody create mode has no randomSerial key, even when the field is passed', () => {
  const body = H.batchBody('create', { image: 'img', profile: 'p', ramMB: 1, diskGB: 1, nameTemplate: '', count: 1, randomSerial: false });
  assert.equal(Object.prototype.hasOwnProperty.call(body, 'randomSerial'), false);
});

test('imageLabel is built from the image id', () => {
  assert.equal(H.imageLabel(img), 'Android 15 (API 35), Google APIs');
  assert.equal(H.imageLabel('system-images;android-35;google_apis_playstore;arm64-v8a'), 'Android 15 (API 35), Google Play');
  assert.equal(H.imageLabel({ id: img, androidVersion: '16' }), 'Android 16 (API 35), Google APIs');
  assert.equal(H.imageLabel('system-images;android-99;google_apis;arm64-v8a'), 'API 99, Google APIs');
  assert.equal(H.imageLabel('system-images;android-36;google_apis_ps16k;arm64-v8a'), 'Android 16 (API 36), Google APIs (16 KB pages)');
  assert.equal(H.imageLabel('system-images;android-36;google_apis_playstore_ps16k;arm64-v8a'), 'Android 16 (API 36), Google Play (16 KB pages)');
  assert.equal(H.imageLabel('not-an-image'), 'not-an-image');
  assert.equal(H.imageVariant({ id: img }), 'google_apis');
});

test('imageLabel uses the server variantLabel when present, and the id tag otherwise', () => {
  assert.equal(H.imageLabel({ id: 'system-images;android-35;google_apis_playstore;arm64-v8a', variantLabel: 'Google Play' }), 'Android 15 (API 35), Google Play');
  assert.equal(H.imageLabel({ id: 'system-images;android-35;custom_tag;arm64-v8a', variantLabel: 'Custom label' }), 'Android 15 (API 35), Custom label');
  assert.equal(H.imageLabel({ id: 'system-images;android-35;custom_tag;arm64-v8a' }), 'Android 15 (API 35), custom_tag');
});

test('imageVariantPill marks the Google Play variants only', () => {
  assert.equal(H.imageVariantPill('google_apis_playstore'), 'BYOD enrollment supported');
  assert.equal(H.imageVariantPill('google_apis_playstore_ps16k'), 'BYOD enrollment supported');
  assert.equal(H.imageVariantPill('google_apis'), '');
  assert.equal(H.imageVariantPill('google_apis_ps16k'), '');
  assert.equal(H.imageVariantPill(''), '');
  assert.equal(H.imageVariantPill(undefined), '');
});

test('defaultImageId picks the newest installed Google Play image, else nothing', () => {
  const idOf = (api, tag) => 'system-images;android-' + api + ';' + tag + ';arm64-v8a';
  const item = (api, tag, installed) => ({ id: idOf(api, tag), installed });
  // An installed Google APIs image at API 36 is not chosen; the newest installed Play image is.
  assert.equal(H.defaultImageId([item(36, 'google_apis', true), item(35, 'google_apis_playstore', true), item(34, 'google_apis_playstore', true)]), idOf(35, 'google_apis_playstore'));
  // A Play image that is not installed is skipped.
  assert.equal(H.defaultImageId([item(36, 'google_apis_playstore', false), item(35, 'google_apis', true)]), '');
  // Same API level: the first listed wins, and the server lists plain Google Play before the 16 KB variant.
  assert.equal(H.defaultImageId([item(35, 'google_apis_playstore', true), item(35, 'google_apis_playstore_ps16k', true)]), idOf(35, 'google_apis_playstore'));
  // A 16 KB Play image is a Google Play image too, and a newer one wins.
  assert.equal(H.defaultImageId([item(35, 'google_apis_playstore', true), item(36, 'google_apis_playstore_ps16k', true)]), idOf(36, 'google_apis_playstore_ps16k'));
  assert.equal(H.defaultImageId([item(35, 'google_apis', true)]), '');
  assert.equal(H.defaultImageId([]), '');
  assert.equal(H.defaultImageId(undefined), '');
});

test('deviceActions follows the state rules', () => {
  assert.deepEqual(H.deviceActions('stopped'), { run: true, stop: false, del: true, clone: true });
  assert.deepEqual(H.deviceActions('error'), { run: true, stop: false, del: true, clone: false });
  assert.deepEqual(H.deviceActions('starting'), { run: false, stop: true, del: false, clone: false });
  assert.deepEqual(H.deviceActions('running'), { run: false, stop: true, del: false, clone: false });
  assert.deepEqual(H.deviceActions('stopping'), { run: false, stop: false, del: false, clone: false });
});

test('deviceActions allows Clone only for a stopped device', () => {
  for (const state of ['starting', 'running', 'stopping', 'error', 'unknown', '']) {
    assert.equal(H.deviceActions(state).clone, false, state);
  }
  assert.equal(H.deviceActions('stopped').clone, true);
});

test('runBody sends the window flag: a window unless headless is true', () => {
  assert.deepEqual(H.runBody('d-1', false), { id: 'd-1', window: true });
  assert.deepEqual(H.runBody('d-1', undefined), { id: 'd-1', window: true });
  assert.deepEqual(H.runBody('d-1', true), { id: 'd-1', window: false });
  assert.deepEqual(H.runBody('d-1', 'yes'), { id: 'd-1', window: true });
});

test('windowMenuAction: run with window when stopped or errored', () => {
  assert.deepEqual(H.windowMenuAction('stopped', false), { label: 'Run with window', action: 'run', window: true, allowed: true });
  assert.deepEqual(H.windowMenuAction('error', false), { label: 'Run with window', action: 'run', window: true, allowed: true });
  assert.deepEqual(H.windowMenuAction('stopped', undefined), { label: 'Run with window', action: 'run', window: true, allowed: true });
});

test('windowMenuAction: restart with or without window when starting or running', () => {
  assert.deepEqual(H.windowMenuAction('running', false), { label: 'Restart with window', action: 'restart', window: true, allowed: true });
  assert.deepEqual(H.windowMenuAction('starting', false), { label: 'Restart with window', action: 'restart', window: true, allowed: true });
  assert.deepEqual(H.windowMenuAction('running', true), { label: 'Restart headless', action: 'restart', window: false, allowed: true });
  assert.deepEqual(H.windowMenuAction('starting', true), { label: 'Restart headless', action: 'restart', window: false, allowed: true });
});

test('windowMenuAction: run headless when stopped or errored, and the window item stays', () => {
  assert.deepEqual(H.windowMenuAction('stopped', true), { label: 'Run headless', action: 'run', window: false, allowed: true });
  assert.deepEqual(H.windowMenuAction('error', true), { label: 'Run headless', action: 'run', window: false, allowed: true });
  assert.deepEqual(H.windowMenuAction('stopped', false), { label: 'Run with window', action: 'run', window: true, allowed: true });
});

test('windowMenuAction: both restart items are offered while running, the headless one with window false', () => {
  assert.deepEqual(H.windowMenuAction('running', false), { label: 'Restart with window', action: 'restart', window: true, allowed: true });
  assert.deepEqual(H.windowMenuAction('running', true), { label: 'Restart headless', action: 'restart', window: false, allowed: true });
  assert.deepEqual(H.windowMenuAction('stopping', true), { label: 'Restart headless', action: 'restart', window: false, allowed: false });
});

test('windowMenuAction: stopping refuses a restart, so its item is disabled', () => {
  assert.deepEqual(H.windowMenuAction('stopping', false), { label: 'Restart with window', action: 'restart', window: true, allowed: false });
  assert.deepEqual(H.windowMenuAction('stopping', true), { label: 'Restart headless', action: 'restart', window: false, allowed: false });
});

test('windowMenuAction: every state gives one item per mode with a boolean-safe rule', () => {
  for (const state of ['stopped', 'error', 'starting', 'running', 'stopping']) {
    for (const headless of [true, false, undefined]) {
      const a = H.windowMenuAction(state, headless);
      assert.equal(typeof a.label, 'string');
      assert.ok(a.label.length > 0);
      assert.equal(typeof a.allowed, 'boolean');
      assert.equal(typeof a.window, 'boolean');
      // Only headless === true asks for no window; anything else keeps the window.
      assert.equal(a.window, headless !== true);
      if (a.action === 'run') assert.equal(a.allowed, true);
    }
  }
});

test('state text and class never trust unknown states', () => {
  assert.equal(H.stateBadgeText('running'), 'Running');
  assert.equal(H.stateBadgeText('constructor'), 'Unknown');
  assert.equal(H.stateClass('weird'), 'unknown');
  assert.equal(H.stateClass('starting'), 'starting');
});

test('size and RAM text', () => {
  assert.equal(H.formatSizeMB(2048), '2.0 GB');
  assert.equal(H.formatSizeMB(512), '512 MB');
  assert.equal(H.formatSizeMB(NaN), '-');
  assert.equal(H.formatRamDisk({ ramMB: 2048, diskGB: 6 }), '2.0 GB / 6 GB');
  assert.equal(H.formatRamGB(21.5, 24), '21.5/24.0 GB');
});

test('errorTextFor prefers the server message and names a missing endpoint', () => {
  assert.equal(H.errorTextFor(409, { error: 'already finished' }), 'already finished');
  assert.match(H.errorTextFor(404, null), /HTTP 404/);
  assert.equal(H.errorTextFor(500, null), 'The server returned HTTP 500.');
});

test('toolVersionText', () => {
  assert.equal(H.toolVersionText({ installed: false }), 'Not installed');
  assert.equal(H.toolVersionText({ installed: true, version: '36.5.11' }), '36.5.11');
});

test('log follow: at the bottom within slack, not after scrolling up', () => {
  assert.equal(H.isAtBottom(400, 100, 500), true);
  assert.equal(H.isAtBottom(395, 100, 500), true);
  assert.equal(H.isAtBottom(100, 100, 500), false);
  assert.equal(H.isAtBottom(0, 100, 100, 0), true);
});

test('tailLines keeps the last lines and drops the trailing newline', () => {
  assert.equal(H.tailLines('a\nb\nc\n', 2), 'b\nc');
  assert.equal(H.tailLines('a\nb', 5), 'a\nb');
  assert.equal(H.tailLines('', 3), '');
});

test('sortDevices sorts by column, nulls last, ties by name', () => {
  const devices = [
    { name: 'beta', state: 'stopped', port: 0, image: img, profile: 'pixel_6', serial: 'AAA111', ramMB: 2048, createdAt: '2026-11-22T10:00:00Z' },
    { name: 'Alpha10', state: 'running', port: 5570, image: img, profile: 'pixel_6', serial: '', ramMB: 1024, createdAt: '2026-11-21T10:00:00Z' },
    { name: 'alpha2', state: 'error', port: 5572, image: img, profile: 'pixel_7', serial: 'CCC333', ramMB: 4096, createdAt: 'nonsense' },
  ];
  assert.deepEqual(H.sortDevices(devices, 'name', 'asc').map(d => d.name), ['alpha2', 'Alpha10', 'beta']);
  assert.deepEqual(H.sortDevices(devices, 'name', 'desc').map(d => d.name), ['beta', 'Alpha10', 'alpha2']);
  assert.deepEqual(H.sortDevices(devices, 'state', 'asc').map(d => d.state), ['running', 'stopped', 'error']);
  assert.deepEqual(H.sortDevices(devices, 'serial', 'asc').map(d => d.serial), ['AAA111', 'CCC333', ''], 'serial asc, empty serial last');
  assert.deepEqual(H.sortDevices(devices, 'serial', 'desc').map(d => d.serial), ['CCC333', 'AAA111', ''], 'serial desc, empty serial still last');
  assert.deepEqual(H.sortDevices(devices, 'created', 'asc').map(d => d.name), ['alpha2', 'Alpha10', 'beta'], 'a removed key falls back to name');
  assert.deepEqual(H.sortDevices(devices, 'bogus', 'asc').map(d => d.name), ['alpha2', 'Alpha10', 'beta']);
  assert.equal(devices[0].name, 'beta', 'sort must not reorder the input');
});

test('sortDevices sorts Internet and MDM: yes or managed first, unknown last, ties by name', () => {
  const mk = (name, state, status) => ({ name, state, port: 5570, image: img, profile: 'pixel_6', ramMB: 1024, status });
  const devices = [
    mk('b-yes', 'running', { internet: 'yes', management: 'none' }),
    mk('f-yes', 'running', { internet: 'yes', management: 'managed' }),
    mk('c-none', 'running', { internet: 'no', management: 'managed' }),
    mk('g-no', 'running', { internet: 'no', management: 'none' }),
    mk('a-unknown', 'running', { internet: 'unknown', management: 'unknown' }),
    // A stopped device shows its last known values, so it sorts by them like a fresh one.
    mk('d-stopped', 'stopped', { internet: 'yes', management: 'managed', stale: true }),
    mk('e-noprobe', 'running', undefined),
  ];
  const names = (key, dir) => H.sortDevices(devices, key, dir).map(d => d.name);
  assert.deepEqual(names('internet', 'asc'), ['b-yes', 'd-stopped', 'f-yes', 'c-none', 'g-no', 'a-unknown', 'e-noprobe']);
  assert.deepEqual(names('internet', 'desc'), ['a-unknown', 'e-noprobe', 'c-none', 'g-no', 'b-yes', 'd-stopped', 'f-yes']);
  assert.deepEqual(names('management', 'asc'), ['c-none', 'd-stopped', 'f-yes', 'b-yes', 'g-no', 'a-unknown', 'e-noprobe']);
  assert.deepEqual(names('management', 'desc'), ['a-unknown', 'e-noprobe', 'b-yes', 'g-no', 'c-none', 'd-stopped', 'f-yes']);
  assert.equal(devices[0].name, 'b-yes', 'sort must not reorder the input');
});

test('internetCell and managementCell show the probe, and a dash when there is none', () => {
  const running = status => ({ name: 'x', state: 'running', status });
  assert.deepEqual(H.internetCell(running({ internet: 'yes', management: 'unknown', checkedAt: 'now' })), { text: 'Yes', tone: 'ok' });
  assert.deepEqual(H.internetCell(running({ internet: 'no' })), { text: 'No', tone: 'bad' });
  assert.deepEqual(H.internetCell(running({ internet: 'unknown' })), { text: '-', tone: '' });
  assert.deepEqual(H.internetCell(running(undefined)), { text: '-', tone: '' });
  assert.deepEqual(H.managementCell(running({ management: 'managed', managementDetail: 'Device owner: example' })), { text: 'Enrolled', tone: 'ok', title: 'Device owner: example' });
  assert.deepEqual(H.managementCell(running({ management: 'managed' })), { text: 'Enrolled', tone: 'ok', title: '' });
  assert.deepEqual(H.managementCell(running({ management: 'none' })), { text: 'Not enrolled', tone: 'bad', title: '' });
  assert.deepEqual(H.managementCell(running({ management: 'odd' })), { text: '-', tone: '', title: '' });
  assert.deepEqual(H.managementCell(running(undefined)), { text: '-', tone: '', title: '' });
});

test('managementCell adds the enrollment profile name under Enrolled, on a fresh probe only', () => {
  const running = (status, extra = {}) => ({ name: 'x', state: 'running', ...extra, status });
  const stopped = (status, extra = {}) => ({ name: 'x', state: 'stopped', ...extra, status });
  // With a profile name: the name is the second line and its full text is the sub title.
  assert.deepEqual(H.managementCell(running({ management: 'managed' }, { enrollProfile: 'Production' })),
    { text: 'Enrolled', tone: 'ok', title: '', sub: { text: 'Production', title: 'Production' } });
  assert.deepEqual(H.managementCell(running({ management: 'managed', managementDetail: 'Device owner: example' }, { enrollProfile: 'Sandbox' })),
    { text: 'Enrolled', tone: 'ok', title: 'Device owner: example', sub: { text: 'Sandbox', title: 'Sandbox' } });
  // Without a name (enrolled outside DroidYard, or an empty name): no sub line, the cell is unchanged.
  assert.deepEqual(H.managementCell(running({ management: 'managed' }, { enrollProfile: '' })), { text: 'Enrolled', tone: 'ok', title: '' });
  assert.deepEqual(H.managementCell(running({ management: 'managed' })), { text: 'Enrolled', tone: 'ok', title: '' });
  // A stopped device or a stale probe keeps one line, even with a name.
  assert.equal('sub' in H.managementCell(stopped({ management: 'managed', stale: true }, { enrollProfile: 'Production' })), false);
  assert.equal('sub' in H.managementCell(running({ management: 'managed', stale: true }, { enrollProfile: 'Production' })), false);
  // Only Enrolled carries a name: not Not enrolled, not Enrolling, not a dash.
  assert.equal('sub' in H.managementCell(running({ management: 'none' }, { enrollProfile: 'Production' })), false);
  assert.equal('sub' in H.managementCell(running({ management: 'enrolling' }, { enrollProfile: 'Production' })), false);
  assert.equal('sub' in H.managementCell(running({ management: 'odd' }, { enrollProfile: 'Production' })), false);
});

test('channelLine carries the profile name as sub, and leaves it out when there is none', () => {
  const running = (status, extra = {}) => ({ name: 'x', state: 'running', ...extra, status });
  assert.deepEqual(H.channelLine(H.managementCell(running({ management: 'managed' }, { enrollProfile: 'Production' }))),
    { wrapper: 'access-line', title: null, dot: 'ssh-dot green', label: 'Enrolled', labelClass: 'ssh-status-label ok',
      sub: { text: 'Production', title: 'Production' } });
  assert.equal('sub' in H.channelLine(H.managementCell(running({ management: 'managed' }))), false);
  assert.equal('sub' in H.channelLine(H.internetCell(running({ internet: 'yes' }))), false);
});

test('a stopped device with no probe shows a dash, not a stale value', () => {
  assert.deepEqual(H.internetCell({ name: 'x', state: 'stopped' }), { text: '-', tone: '' });
  assert.deepEqual(H.managementCell({ name: 'x', state: 'stopped' }), { text: '-', tone: '', title: '' });
});

test('a fresh running probe has no stale field', () => {
  const running = status => ({ name: 'x', state: 'running', status });
  assert.equal('stale' in H.internetCell(running({ internet: 'yes' })), false);
  assert.equal('stale' in H.internetCell(running({ internet: 'unknown', stale: false })), false);
  assert.equal('stale' in H.managementCell(running({ management: 'managed', managementDetail: 'x' })), false);
});

test('a stale Internet value keeps its text and is marked stale, with the last-known note in the title', () => {
  const note = '(last known, device is not running)';
  const stopped = status => ({ name: 'x', state: 'stopped', status });
  assert.deepEqual(H.internetCell(stopped({ internet: 'yes', stale: true })), { text: 'Yes', tone: 'ok', stale: true, title: note });
  assert.deepEqual(H.internetCell(stopped({ internet: 'no', stale: true })), { text: 'No', tone: 'bad', stale: true, title: note });
  // Stopped without the stale flag is still last known: the device is not running.
  assert.deepEqual(H.internetCell(stopped({ internet: 'no' })), { text: 'No', tone: 'bad', stale: true, title: note });
  assert.deepEqual(H.internetCell(stopped({ internet: 'unknown', stale: true })), { text: '-', tone: '', stale: true, title: note });
  // A running device the backend has not re-checked is stale too.
  assert.deepEqual(H.internetCell({ name: 'x', state: 'running', status: { internet: 'yes', stale: true } }), { text: 'Yes', tone: 'ok', stale: true, title: note });
});

test('a stale Management value keeps the probe detail first, then the last-known note', () => {
  const note = '(last known, device is not running)';
  const stopped = status => ({ name: 'x', state: 'stopped', status });
  assert.deepEqual(H.managementCell(stopped({ management: 'managed', managementDetail: 'Device owner: example', stale: true })),
    { text: 'Enrolled', tone: 'ok', title: 'Device owner: example ' + note, stale: true });
  assert.deepEqual(H.managementCell(stopped({ management: 'managed', stale: true })), { text: 'Enrolled', tone: 'ok', title: note, stale: true });
  assert.deepEqual(H.managementCell(stopped({ management: 'none', stale: true })), { text: 'Not enrolled', tone: 'bad', title: note, stale: true });
  assert.deepEqual(H.managementCell(stopped({ management: 'odd', stale: true })), { text: '-', tone: '', title: note, stale: true });
});

test('channelLine draws a live cell as a dot and label, and a stale one with the last-known class and title', () => {
  const note = '(last known, device is not running)';
  const running = status => ({ name: 'x', state: 'running', status });
  const stopped = status => ({ name: 'x', state: 'stopped', status });
  // Live Internet: no wrapper class and no title.
  assert.deepEqual(H.channelLine(H.internetCell(running({ internet: 'yes' }))),
    { wrapper: 'access-line', title: null, dot: 'ssh-dot green', label: 'Yes', labelClass: 'ssh-status-label ok' });
  assert.deepEqual(H.channelLine(H.internetCell(running({ internet: 'no' }))),
    { wrapper: 'access-line', title: null, dot: 'ssh-dot red', label: 'No', labelClass: 'ssh-status-label bad' });
  assert.deepEqual(H.channelLine(H.internetCell(running({ internet: 'unknown' }))),
    { wrapper: 'access-line', title: null, dot: 'ssh-dot grey', label: '-', labelClass: 'ssh-status-label muted' });
  // Stale Internet: the same dot and label, wrapped in last-known, with the note as the title.
  assert.deepEqual(H.channelLine(H.internetCell(stopped({ internet: 'yes', stale: true }))),
    { wrapper: 'access-line last-known', title: note, dot: 'ssh-dot green', label: 'Yes', labelClass: 'ssh-status-label ok' });
  assert.deepEqual(H.channelLine(H.internetCell(stopped({ internet: 'unknown', stale: true }))),
    { wrapper: 'access-line last-known', title: note, dot: 'ssh-dot grey', label: '-', labelClass: 'ssh-status-label muted' });
  // MDM: the detail text comes first in a stale title.
  assert.deepEqual(H.channelLine(H.managementCell(running({ management: 'managed', managementDetail: 'Device owner: example' }))),
    { wrapper: 'access-line', title: 'Device owner: example', dot: 'ssh-dot green', label: 'Enrolled', labelClass: 'ssh-status-label ok' });
  assert.deepEqual(H.channelLine(H.managementCell(stopped({ management: 'managed', managementDetail: 'Device owner: example', stale: true }))),
    { wrapper: 'access-line last-known', title: 'Device owner: example ' + note, dot: 'ssh-dot green', label: 'Enrolled', labelClass: 'ssh-status-label ok' });
  assert.deepEqual(H.channelLine(H.managementCell(stopped({ management: 'none', stale: true }))),
    { wrapper: 'access-line last-known', title: note, dot: 'ssh-dot red', label: 'Not enrolled', labelClass: 'ssh-status-label bad' });
});

test('managementCell shows an enrollment in progress as amber Enrolling, and never marks it stale', () => {
  const running = status => ({ name: 'x', state: 'running', status });
  const stopped = status => ({ name: 'x', state: 'stopped', status });
  assert.deepEqual(H.managementCell(running({ management: 'enrolling', managementDetail: 'Enrollment is running' })),
    { text: 'Enrolling', tone: 'warn', title: 'Enrollment is running' });
  assert.deepEqual(H.managementCell(running({ management: 'enrolling' })), { text: 'Enrolling', tone: 'warn', title: '' });
  // A stale flag, or a stopped device, does not turn a live enrollment into a last known value.
  assert.equal('stale' in H.managementCell(running({ management: 'enrolling', stale: true })), false);
  assert.deepEqual(H.managementCell(stopped({ management: 'enrolling', managementDetail: 'Enrollment is running', stale: true })),
    { text: 'Enrolling', tone: 'warn', title: 'Enrollment is running' });
});

test('managementCell keeps Not enrolled in red and shows a failed enrollment detail as the title', () => {
  const note = '(last known, device is not running)';
  const running = status => ({ name: 'x', state: 'running', status });
  const stopped = status => ({ name: 'x', state: 'stopped', status });
  assert.deepEqual(H.managementCell(running({ management: 'none', managementDetail: 'Enrollment did not finish' })),
    { text: 'Not enrolled', tone: 'bad', title: 'Enrollment did not finish' });
  assert.deepEqual(H.managementCell(stopped({ management: 'none', managementDetail: 'Enrollment did not finish', stale: true })),
    { text: 'Not enrolled', tone: 'bad', title: 'Enrollment did not finish ' + note, stale: true });
});

test('channelLine draws Enrolling as an amber dot and label, and a failed enrollment as red with its detail', () => {
  const running = status => ({ name: 'x', state: 'running', status });
  assert.deepEqual(H.channelLine(H.managementCell(running({ management: 'enrolling', managementDetail: 'Enrollment is running' }))),
    { wrapper: 'access-line', title: 'Enrollment is running', dot: 'ssh-dot amber', label: 'Enrolling', labelClass: 'ssh-status-label warn' });
  assert.deepEqual(H.channelLine(H.managementCell(running({ management: 'none', managementDetail: 'Enrollment did not finish' }))),
    { wrapper: 'access-line', title: 'Enrollment did not finish', dot: 'ssh-dot red', label: 'Not enrolled', labelClass: 'ssh-status-label bad' });
});

test('sortDevices ranks enrolling first in MDM, then enrolled, then not enrolled, and unknown last', () => {
  const mk = (name, status) => ({ name, state: 'running', port: 5570, image: img, profile: 'pixel_6', ramMB: 1024, status });
  const devices = [
    mk('c-none', { internet: 'yes', management: 'none' }),
    mk('a-managed', { internet: 'yes', management: 'managed' }),
    mk('d-unknown', { internet: 'yes', management: 'odd' }),
    mk('b-enrolling', { internet: 'yes', management: 'enrolling' }),
  ];
  const names = dir => H.sortDevices(devices, 'management', dir).map(d => d.name);
  assert.deepEqual(names('asc'), ['b-enrolling', 'a-managed', 'c-none', 'd-unknown']);
  assert.deepEqual(names('desc'), ['d-unknown', 'c-none', 'a-managed', 'b-enrolling']);
});

test('filterDevices matches name and state, and can keep running devices only', () => {
  const devices = [{ name: 'pixel-a', state: 'running' }, { name: 'pixel-b', state: 'stopped' }];
  assert.deepEqual(H.filterDevices(devices, '', false).length, 2);
  assert.deepEqual(H.filterDevices(devices, 'B', false).map(d => d.name), ['pixel-b']);
  assert.deepEqual(H.filterDevices(devices, 'stopp', false).map(d => d.name), ['pixel-b']);
  assert.deepEqual(H.filterDevices(devices, '', true).map(d => d.name), ['pixel-a']);
});

test('filterDevices also matches tags and notes, without regard to case', () => {
  const devices = [
    { name: 'pixel-a', state: 'running', tags: ['QA', 'lab'], notes: '' },
    { name: 'pixel-b', state: 'stopped', notes: 'Shared with the Berlin team' },
    { name: 'pixel-c', state: 'stopped', tags: ['demo'] },
  ];
  assert.deepEqual(H.filterDevices(devices, 'qa', false).map(d => d.name), ['pixel-a']);
  assert.deepEqual(H.filterDevices(devices, 'BERLIN', false).map(d => d.name), ['pixel-b']);
  assert.deepEqual(H.filterDevices(devices, 'dem', false).map(d => d.name), ['pixel-c']);
  assert.deepEqual(H.filterDevices(devices, 'nothing-here', false), []);
  assert.deepEqual(H.filterDevices(devices, 'lab', true).map(d => d.name), ['pixel-a']);
});

test('validateDeviceTags accepts the server limits and gives its messages', () => {
  assert.equal(H.validateDeviceTags([]), '');
  assert.equal(H.validateDeviceTags(['x'.repeat(24)]), '');
  assert.equal(H.validateDeviceTags(['é'.repeat(24)]), '');
  assert.equal(H.validateDeviceTags(Array.from({ length: 10 }, (_, i) => 't' + i)), '');
  assert.equal(H.validateDeviceTags(['x'.repeat(25)]), 'A tag can be at most 24 characters.');
  assert.equal(H.validateDeviceTags(['ok', 'a\u0007b']), 'A tag cannot contain control characters.');
  assert.equal(H.validateDeviceTags(Array.from({ length: 11 }, (_, i) => 't' + i)), 'A device can have at most 10 tags.');
});

test('validateDeviceNotes allows 2000 characters and newlines, and refuses NUL', () => {
  assert.equal(H.validateDeviceNotes(''), '');
  assert.equal(H.validateDeviceNotes('line one\nline two'), '');
  assert.equal(H.validateDeviceNotes('x'.repeat(2000)), '');
  assert.equal(H.validateDeviceNotes('x'.repeat(2001)), 'Notes can be at most 2000 characters.');
  assert.equal(H.validateDeviceNotes('a\u0000b'), 'Notes cannot contain a NUL character.');
});

test('tagsInUse lists each tag once, most used first, skipping the device being edited', () => {
  const devices = [
    { id: 'd1', tags: ['lab', 'QA'] },
    { id: 'd2', tags: ['qa'] },
    { id: 'd3', tags: ['lab'] },
    { id: 'me', tags: ['only-here'] },
  ];
  assert.deepEqual(H.tagsInUse(devices, 'me'), ['lab', 'QA']);
  assert.deepEqual(H.tagsInUse(null, 'me'), []);
});

test('tagListAdd splits, trims, drops empties and repeats, and reuses the spelling in use', () => {
  assert.deepEqual(H.tagListAdd([], ' lab , ,QA ', []), ['lab', 'QA']);
  assert.deepEqual(H.tagListAdd(['lab'], 'LAB,qa', ['lab', 'QA']), ['lab', 'QA']);
  assert.deepEqual(H.tagListAdd(['lab'], 'Lab', []), ['lab']);
  assert.deepEqual(H.tagListAdd([], 'qa', ['QA']), ['QA']);
});

test('tagSuggestions offers unchosen tags in use that contain the typed text', () => {
  assert.deepEqual(H.tagSuggestions(['lab', 'QA', 'demo'], ['lab'], ''), ['QA', 'demo']);
  assert.deepEqual(H.tagSuggestions(['lab', 'QA', 'demo'], [], 'Q'), ['QA']);
  assert.deepEqual(H.tagSuggestions(['lab'], ['lab'], ''), []);
});

test('escapeHtml escapes every markup character', () => {
  assert.equal(H.escapeHtml(`<a href="x">'&'</a>`), '&lt;a href=&quot;x&quot;&gt;&#39;&amp;&#39;&lt;/a&gt;');
});

test('markdown: headings, paragraphs, lists and code render', () => {
  const out = H.renderMarkdown('# Title\n\nSome **bold** and *em* and `code`.\nNext line.\n\n- one\n- two\n\n1. first\n\n## Sub\n');
  assert.match(out, /<h1 id="title">Title<\/h1>/);
  assert.match(out, /<p>Some <strong>bold<\/strong> and <em>em<\/em> and <code>code<\/code>\. Next line\.<\/p>/);
  assert.match(out, /<ul><li>one<\/li><li>two<\/li><\/ul>/);
  assert.match(out, /<ol><li>first<\/li><\/ol>/);
  assert.match(out, /<h2 id="sub">Sub<\/h2>/);
});

test('markdown: links are http(s) only and open safely', () => {
  const ok = H.renderMarkdown('[docs](https://example.com/a?b=1&c=2)');
  assert.equal(ok, '<p><a href="https://example.com/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">docs</a></p>');
  assert.equal(H.safeLinkUrl('javascript:alert(1)'), '');
  assert.equal(H.safeLinkUrl('http://example.com'), 'http://example.com');
});

test('XSS: markdown never emits raw markup from the guide', () => {
  const payloads = [
    '<img src=x onerror=alert(1)>',
    '<script>alert(1)</script>',
    '[click](javascript:alert(1))',
    '[x](https://ok.example/"onmouseover="alert(1))',
    '**<svg onload=alert(1)>**',
    '# <iframe src=evil></iframe>',
    '- <b onclick=x>item</b>',
    '```\n</code></pre><script>alert(1)</script>\n```',
    '`<img src=x onerror=alert(1)>`',
  ];
  for (const p of payloads) {
    const out = H.renderMarkdown(p);
    // Every "<" in the output must start one of the tags the renderer makes, with no other attributes.
    const tags = out.match(/<\/?[a-zA-Z][^>]*>/g) || [];
    assert.equal(out.split('<').length - 1, tags.length, 'stray < in output for ' + p + ' -> ' + out);
    for (const tag of tags) {
      assert.match(tag, /^<\/?(p|h[1-3]|ul|ol|li|strong|em|code|pre|a|section)(\s+(href|target|rel|class|id)="[^"]*")*\s*>$/,
        'unexpected tag ' + tag + ' for ' + p);
    }
    assert.doesNotMatch(out, /javascript:/i, 'javascript: link in ' + out);
  }
  assert.match(H.renderMarkdown('<img src=x onerror=alert(1)>'), /&lt;img src=x onerror=alert\(1\)&gt;/);
  assert.equal(H.renderMarkdown('[click](javascript:alert(1))'), '<p>click</p>');
});

test('guide: each H2 opens a section, and headings get unique slug ids', () => {
  const out = H.renderMarkdown('# Guide\n\nIntro.\n\n## Quick Start!\n\n### Step one\n\ntext\n\n## Quick Start!\n\nmore\n');
  assert.match(out, /^<h1 id="guide">Guide<\/h1>\n<p>Intro\.<\/p>\n<section class="help-section">/, 'text before the first H2 is not in a section');
  assert.match(out, /<section class="help-section">\n<h2 id="quick-start">Quick Start!<\/h2>/);
  assert.match(out, /<h3 id="step-one">Step one<\/h3>/);
  assert.match(out, /<h2 id="quick-start-2">Quick Start!<\/h2>/, 'a repeated heading gets a new id');
  assert.equal(out.split('<section class="help-section">').length - 1, 2);
  assert.equal(out.split('</section>').length - 1, 2, 'every section is closed');
});

test('guide: helpSlug and uniqueHelpId make safe, unique ids', () => {
  assert.equal(H.helpSlug('Enroll in Manager for Android'), 'enroll-in-manager-for-android');
  assert.equal(H.helpSlug('`adb` tips & **keys**'), 'adb-tips-keys');
  assert.equal(H.helpSlug('!!!'), 'section');
  const used = new Set();
  assert.equal(H.uniqueHelpId('a', used), 'a');
  assert.equal(H.uniqueHelpId('a', used), 'a-2');
  assert.equal(H.uniqueHelpId('a', used), 'a-3');
  assert.equal(H.uniqueHelpId('constructor', used), 'constructor');
});

test('guide: stripRepoOnlySections drops the image block and the Screenshots section', () => {
  const md = '<p align="center">\n  <img src="docs/logo.png" width="128">\n</p>\n\n# DroidYard\n\nIntro.\n\n' +
    '## Screenshots\n\n![Devices](docs/devices.png)\n\n### Devices view\n\n## Requirements\n\nmacOS.\n';
  const out = H.stripRepoOnlySections(md);
  assert.doesNotMatch(out, /<p align|<img|Screenshots|docs\/devices\.png|Devices view/);
  assert.equal(out, '# DroidYard\n\nIntro.\n\n## Requirements\n\nmacOS.\n');
  const plain = '# A\n\n## Requirements\n\nx\n';
  assert.equal(H.stripRepoOnlySections(plain), plain, 'a guide without those parts is left alone');
});

test('guide search: highlight pieces split at the search words, ignoring case', () => {
  assert.equal(H.helpSearchPattern([]), null);
  const pattern = H.helpSearchPattern(['enroll', 'a.b']);
  assert.deepEqual(H.highlightParts('Enroll the a.b device', pattern), [
    { text: 'Enroll', hit: true }, { text: ' the ', hit: false }, { text: 'a.b', hit: true }, { text: ' device', hit: false },
  ]);
  assert.deepEqual(H.highlightParts('a(b', H.helpSearchPattern(['a(b'])), [{ text: 'a(b', hit: true }]);
  assert.deepEqual(H.highlightParts('nothing here', pattern), [{ text: 'nothing here', hit: false }]);
});

// The guide's table of contents and search touch the DOM, so they sit outside the pure block. This
// slice runs them against the small fake DOM below, which has only the calls they make.
const guideFrom = html.indexOf('function buildHelpToc(');
const guideTo = html.indexOf('// ---- Keyboard and clicks ----');
assert.ok(guideFrom > 0 && guideTo > guideFrom, 'guide DOM functions are missing');
const G = new Function('helpSearchPattern', 'highlightParts', html.slice(guideFrom, guideTo) + '\nreturn { buildHelpToc, filterHelp, highlightHelpText };')(H.helpSearchPattern, H.highlightParts);

function fakeNode(nodeType, tagName, nodeValue) {
  const node = {
    nodeType, nodeValue, tagName: tagName ? tagName.toUpperCase() : undefined,
    id: '', href: '', className: '', dataset: {}, childNodes: [], parentNode: null,
    classList: {
      contains: c => node.className.split(' ').includes(c),
      add: c => { if (!node.classList.contains(c)) node.className = (node.className + ' ' + c).trim(); },
      remove: c => { node.className = node.className.split(' ').filter(x => x && x !== c).join(' '); },
    },
    get textContent() { return this.nodeType === 3 ? this.nodeValue : this.childNodes.map(c => c.textContent).join(''); },
    appendChild(c) { return this.insertBefore(c, null); },
    insertBefore(c, ref) {
      if (c.parentNode) c.parentNode.removeChild(c);
      const at = ref ? this.childNodes.indexOf(ref) : -1;
      if (at < 0) this.childNodes.push(c); else this.childNodes.splice(at, 0, c);
      c.parentNode = this;
      return c;
    },
    removeChild(c) { this.childNodes.splice(this.childNodes.indexOf(c), 1); c.parentNode = null; return c; },
    replaceChildren(...nodes) {
      this.childNodes.forEach(c => { c.parentNode = null; });
      this.childNodes = [];
      nodes.forEach(n => this.appendChild(n));
    },
    cloneNode(deep) {
      const c = fakeNode(this.nodeType, this.tagName, this.nodeValue);
      Object.assign(c, { id: this.id, href: this.href, className: this.className, dataset: { ...this.dataset } });
      if (deep) this.childNodes.forEach(k => c.appendChild(k.cloneNode(true)));
      return c;
    },
    querySelectorAll(selector) { return fakeSelect(node, selector); },
  };
  return node;
}

// fakeSelect understands only the forms the guide uses: tag, .class, tag[id], comma lists.
function fakeSelect(root, selector) {
  const parts = selector.split(',').map(s => s.trim());
  const matches = (n, part) => {
    const m = /^([a-z0-9]*)((?:\.[a-z0-9-]+)*)(\[id\])?$/.exec(part);
    assert.ok(m, 'unsupported selector ' + part);
    if (m[1] && n.tagName !== m[1].toUpperCase()) return false;
    if (m[2] && !m[2].split('.').slice(1).every(c => n.classList.contains(c))) return false;
    return !m[3] || n.id !== '';
  };
  const out = [];
  const walk = n => n.childNodes.forEach(c => {
    if (c.nodeType !== 1) return;
    if (parts.some(p => matches(c, p))) out.push(c);
    walk(c);
  });
  walk(root);
  return out;
}

function fakeDocument() {
  const byId = {};
  return {
    getElementById: id => byId[id] || null,
    createElement: tag => fakeNode(1, tag, undefined),
    createTextNode: text => fakeNode(3, undefined, text),
    byId,
  };
}

function withDocument(doc, fn) {
  const saved = globalThis.document;
  globalThis.document = doc;
  try { return fn(); } finally {
    if (saved === undefined) delete globalThis.document; else globalThis.document = saved;
  }
}

// A guide as renderMarkdown builds it: two H2 sections, one with an H3 and a paragraph.
function guideFixture() {
  const doc = fakeDocument();
  const el = (tag, attrs, kids) => {
    const n = fakeNode(1, tag, undefined);
    Object.assign(n, attrs);
    kids.forEach(k => n.appendChild(k));
    return n;
  };
  const text = s => fakeNode(3, undefined, s);
  const sectionA = el('section', { className: 'help-section' }, [
    el('h2', { id: 'enroll-in-manager' }, [text('Enroll in Manager')]),
    el('h3', { id: 'work-profile' }, [text('Work profile')]),
    el('p', {}, [text('Pick the work profile on the device.')]),
  ]);
  const sectionB = el('section', { className: 'help-section' }, [
    el('h2', { id: 'security' }, [text('Security')]),
    el('p', {}, [text('Set a TLS certificate for the server.')]),
  ]);
  const content = el('div', { id: 'guideBody', className: 'markdown help-content' }, [sectionA, sectionB]);
  const toc = el('nav', { id: 'helpToc' }, []);
  doc.byId.guideBody = content;
  doc.byId.helpToc = toc;
  return { doc, content, toc, sectionA, sectionB };
}

test('guide TOC: one link per H2 and H3 of the rendered headings', () => {
  const { doc, content, toc } = guideFixture();
  withDocument(doc, () => G.buildHelpToc(content, toc));
  assert.equal(toc.childNodes.length, 3, 'H2 and H3 headings get a link; paragraphs do not');
  const [a, b, c] = toc.childNodes;
  assert.equal(a.href, '#enroll-in-manager');
  assert.equal(a.className, 'toc-link toc-h2');
  assert.equal(a.dataset.target, 'enroll-in-manager');
  assert.equal(a.textContent, 'Enroll in Manager');
  assert.equal(b.className, 'toc-link toc-h3');
  assert.equal(b.textContent, 'Work profile');
  assert.equal(c.href, '#security');
});

test('guide search: filterHelp hides non-matching sections and their TOC links', () => {
  const { doc, content, toc, sectionA, sectionB } = guideFixture();
  withDocument(doc, () => {
    G.buildHelpToc(content, toc);
    const links = toc.childNodes;
    assert.equal(G.filterHelp('tls'), 1);
    assert.equal(sectionA.classList.contains('hidden'), true);
    assert.equal(sectionB.classList.contains('hidden'), false);
    assert.deepEqual(links.map(l => l.classList.contains('hidden')), [true, true, false], 'only the Security link stays');
    assert.equal(G.filterHelp(''), 2, 'an empty search shows every section');
    assert.deepEqual(links.map(l => l.classList.contains('hidden')), [false, false, false]);
    assert.equal(sectionA.classList.contains('hidden'), false);
  });
});

test('guide search: every word must be in the section, and matches are highlighted', () => {
  const { doc, sectionA, sectionB } = guideFixture();
  withDocument(doc, () => {
    assert.equal(G.filterHelp('work  profile'), 1, 'extra spaces are ignored');
    assert.deepEqual(sectionA.querySelectorAll('mark.help-highlight').map(m => m.textContent),
      ['Work', 'profile', 'work', 'profile']);
    assert.equal(sectionB.querySelectorAll('mark').length, 0, 'a hidden section is not highlighted');
    assert.equal(G.filterHelp('tls'), 1);
    assert.equal(sectionA.querySelectorAll('mark').length, 0, 'a new search removes the old highlights');
    assert.equal(sectionB.textContent, 'SecuritySet a TLS certificate for the server.', 'the text itself is unchanged');
    assert.equal(sectionB.querySelectorAll('mark.help-highlight').length, 1);
    assert.equal(G.filterHelp(''), 2);
    assert.equal(sectionB.querySelectorAll('mark').length, 0, 'clearing the search removes every highlight');
  });
});

test('XSS: escapeHtml neutralises a device name', () => {
  const name = '<img src=x onerror=alert(1)>';
  assert.equal(H.escapeHtml(name), '&lt;img src=x onerror=alert(1)&gt;');
});

test('the page never renders server text as markup except the guide', () => {
  // Every element that shows server data is built with el() and text:, not innerHTML.
  const body = html.slice(html.indexOf('function deviceRow('), html.indexOf('function buildRowMenu('));
  assert.ok(body.length > 100, 'deviceRow not found');
  assert.doesNotMatch(body, /innerHTML/);
  assert.match(body, /text: d\.name/);
});

test('performance: byte and rate text', () => {
  assert.equal(H.formatBytes(0), '0 B');
  assert.equal(H.formatBytes(512), '512 B');
  assert.equal(H.formatBytes(1536), '1.50 KB');
  assert.equal(H.formatBytes(24 * 1024 ** 3), '24.0 GB');
  assert.equal(H.formatBytes(-1), 'Unavailable');
  assert.equal(H.formatBytes('x'), 'Unavailable');
  assert.equal(H.formatRate(2048), '2.00 KB/s');
  assert.equal(H.formatRate(-5), 'Unavailable');
});

test('performance: thresholds are CPU 80/95, disk 80/90, pressure by name', () => {
  assert.equal(H.performanceColour('cpu', 80), 'var(--green)');
  assert.equal(H.performanceColour('cpu', 81), 'var(--amber)');
  assert.equal(H.performanceColour('cpu', 95), 'var(--amber)');
  assert.equal(H.performanceColour('cpu', 96), 'var(--red)');
  assert.equal(H.performanceColour('disk', 80), 'var(--green)');
  assert.equal(H.performanceColour('disk', 85), 'var(--amber)');
  assert.equal(H.performanceColour('disk', 91), 'var(--red)');
  assert.equal(H.performanceColour('pressure', 'normal'), 'var(--green)');
  assert.equal(H.performanceColour('pressure', 'warning'), 'var(--amber)');
  assert.equal(H.performanceColour('pressure', 'critical'), 'var(--red)');
  assert.equal(H.performanceStatus('cpu', 50), 'Normal');
  assert.equal(H.performanceStatus('cpu', 90), 'Warning');
  assert.equal(H.performanceStatus('cpu', 99), 'Critical');
  assert.equal(H.performanceStatus('disk', 85), 'Warning');
  assert.equal(H.performanceStatus('disk', 91), 'Critical');
  assert.equal(H.performanceStatus('pressure', 'critical'), 'Critical');
  assert.equal(H.performanceStatus('other', 1), 'Available');
});

test('performance: uptime text and percentages', () => {
  assert.equal(H.uptimeText(0), '0m');
  assert.equal(H.uptimeText(59), '0m');
  assert.equal(H.uptimeText(3660), '1h 1m');
  assert.equal(H.uptimeText(90000 + 120), '1d 1h 2m');
  assert.equal(H.uptimeText(86400), '1d 0m');
  assert.equal(H.uptimeText(undefined), '0m');
  assert.equal(H.percentOf(50, 200, true), 25);
  assert.equal(H.percentOf(50, 200, false), null);
  assert.equal(H.percentOf(50, 0, true), null);
});

test('validateListen accepts loopback host:port and explains the rest', () => {
  assert.equal(H.validateListen(''), '');
  assert.equal(H.validateListen(' 127.0.0.1:9001 '), '');
  assert.equal(H.validateListen('localhost:80'), '');
  assert.equal(H.validateListen('[::1]:9001'), '');
  assert.match(H.validateListen('9001'), /host:port/);
  assert.match(H.validateListen('127.0.0.1:99999'), /host:port/);
  assert.match(H.validateListen('127.0.0.1:'), /host:port/);
  assert.match(H.validateListen('0.0.0.0:9001'), /access token/);
  assert.match(H.validateListen('192.168.1.5:9001'), /loopback/);
  assert.match(H.validateListen('192.168.1.5:9001', false), /Create one first/);
  assert.match(H.validateListen('example.com:9001'), /loopback/);
});

test('updateBannerText is null without an update and names the version when one is available', () => {
  assert.equal(H.updateBannerText({ enabled: true, current: '1.0.1', latest: '1.0.2', available: false, url: '' }), null);
  assert.equal(H.updateBannerText(null), null);
  assert.deepEqual(H.updateBannerText({ available: true, latest: '1.0.2' }), { title: 'DroidYard update available', text: 'Version 1.0.2 is available.' });
});

test('listenNeedsRestart compares the saved address with the active one', () => {
  const info = { listen: '127.0.0.1:9001' };
  assert.equal(H.listenNeedsRestart(info, { listen: '127.0.0.1:9100' }), true);
  assert.equal(H.listenNeedsRestart(info, { listen: '127.0.0.1:9001' }), false);
  assert.equal(H.listenNeedsRestart(info, { listen: '' }), false);
  assert.equal(H.listenNeedsRestart(null, { listen: '127.0.0.1:9100' }), false);
  assert.equal(H.listenNeedsRestart(info, null), false);
});

test('parseExcluded splits on lines and commas, trims, and drops blanks and repeats', () => {
  assert.deepEqual(H.parseExcluded('a\nb, c\n\n  a  ,'), ['a', 'b', 'c']);
  assert.deepEqual(H.parseExcluded(''), []);
  assert.deepEqual(H.parseExcluded(null), []);
});

test('validateClock needs a 24 hour HH:MM', () => {
  assert.equal(H.validateClock('08:30'), '');
  assert.equal(H.validateClock('23:59'), '');
  assert.match(H.validateClock('24:00'), /such as/);
  assert.match(H.validateClock('8:30'), /such as/);
  assert.match(H.validateClock(''), /such as/);
});

test('formatClock shows local HH:MM and nothing for a bad time', () => {
  const d = new Date(2026, 10, 23, 7, 5);
  assert.equal(H.formatClock(d.toISOString()), '07:05');
  assert.equal(H.formatClock(''), '');
  assert.equal(H.formatClock('nope'), '');
});

test('schedulerStatusText covers loading, paused, outside hours, next, random and idle', () => {
  const at = new Date(2026, 10, 23, 9, 30).toISOString();
  const cfg = { dailyStart: '08:30' };
  assert.equal(H.schedulerStatusText(null, cfg), 'Loading\u2026');
  assert.equal(H.schedulerStatusText({ paused: true, withinHours: true }, cfg), 'Scheduler is paused.');
  assert.match(H.schedulerStatusText({ paused: false, withinHours: false }, cfg), /outside its daily hours\. Next start after 08:30/);
  assert.equal(H.schedulerStatusText({ paused: false, withinHours: true, next: { device: 'pixel', at } }, cfg), 'Next start: pixel at 09:30.');
  assert.equal(H.schedulerStatusText({ paused: false, withinHours: true, next: { device: '', at } }, cfg), 'Next start: a random device at 09:30.');
  assert.equal(H.schedulerStatusText({ paused: false, withinHours: true, next: null }, cfg), 'Scheduler is on. No device is ready to start.');
});

test('schedulerActiveText lists owned devices with their stop time', () => {
  const at = new Date(2026, 10, 23, 11, 0).toISOString();
  assert.equal(H.schedulerActiveText({ active: [] }), '');
  assert.equal(H.schedulerActiveText(null), '');
  assert.equal(H.schedulerActiveText({ active: [{ device: 'a', stopAt: at }, { device: 'b', stopAt: 'bad' }] }),
    'Started by the scheduler: a (stops at 11:00), b.');
});

test('wizard steps move forward and back inside 1..5', () => {
  assert.equal(H.WIZARD_STEPS, 5);
  assert.equal(H.wizardNextStep(1), 2);
  assert.equal(H.wizardNextStep(4), 5);
  assert.equal(H.wizardNextStep(5), 5);
  assert.equal(H.wizardPrevStep(5), 4);
  assert.equal(H.wizardPrevStep(1), 1);
  assert.equal(H.wizardClampStep(0), 1);
  assert.equal(H.wizardClampStep(9), 5);
  assert.equal(H.wizardClampStep('3'), 3);
  assert.equal(H.wizardClampStep('x'), 1);
  assert.equal(H.wizardClampStep(undefined), 1);
});

test('suggestDeviceName starts at pixel-1 and skips used names', () => {
  assert.equal(H.WIZARD_DEVICE_DEFAULTS.name, 'pixel-1');
  assert.equal(H.suggestDeviceName([]), 'pixel-1');
  assert.equal(H.suggestDeviceName(undefined), 'pixel-1');
  assert.equal(H.suggestDeviceName(['pixel-1']), 'pixel-2');
  assert.equal(H.suggestDeviceName(['Pixel-1', 'pixel-2', 'other']), 'pixel-3');
});

test('validateWizardDevice checks the name and the image', () => {
  assert.deepEqual(H.validateWizardDevice('pixel-1', img, []), { name: '', image: '', ok: true });
  const noImage = H.validateWizardDevice('pixel-1', '', []);
  assert.equal(noImage.ok, false);
  assert.equal(noImage.name, '');
  assert.match(noImage.image, /installed system image/);
  const bad = H.validateWizardDevice('a b', img, []);
  assert.equal(bad.ok, false);
  assert.match(bad.name, /Use only letters/);
  assert.equal(H.validateWizardDevice('', img, []).name, 'Enter a name.');
  assert.match(H.validateWizardDevice('Pixel-1', img, ['pixel-1']).name, /already exists/);
  assert.equal(H.validateWizardDevice('', '', []).ok, false);
});

test('wizardCompletionBody always completes and adds the feature switch only when touched', () => {
  assert.deepEqual(H.wizardCompletionBody(false, true), { firstRunCompleted: true });
  assert.deepEqual(H.wizardCompletionBody(false, false), { firstRunCompleted: true });
  assert.deepEqual(H.wizardCompletionBody(true, true), { firstRunCompleted: true, showAgentFeatures: true });
  assert.deepEqual(H.wizardCompletionBody(true, false), { firstRunCompleted: true, showAgentFeatures: false });
  assert.deepEqual(H.wizardCompletionBody(true, 'yes'), { firstRunCompleted: true, showAgentFeatures: false });
});

test('shouldAutoOpenWizard needs an unfinished setup, no devices and no earlier showing', () => {
  assert.equal(H.shouldAutoOpenWizard({ firstRunCompleted: false }, [], false), true);
  assert.equal(H.shouldAutoOpenWizard({ firstRunCompleted: true }, [], false), false);
  assert.equal(H.shouldAutoOpenWizard({ firstRunCompleted: false }, [{ name: 'a' }], false), false);
  assert.equal(H.shouldAutoOpenWizard({ firstRunCompleted: false }, [], true), false);
  assert.equal(H.shouldAutoOpenWizard(null, [], false), false);
  assert.equal(H.shouldAutoOpenWizard({ firstRunCompleted: false }, null, false), false);
  assert.equal(H.shouldAutoOpenWizard({}, [], false), false);
});

test('wizard status texts', () => {
  assert.deepEqual(H.wizardHostStatus({ arch: 'arm64', osVersion: '15.1' }), { text: 'Apple silicon, macOS 15.1', tone: 'green' });
  assert.deepEqual(H.wizardHostStatus({ arch: 'arm64', osVersion: '' }), { text: 'Apple silicon', tone: 'green' });
  assert.equal(H.wizardHostStatus({ arch: 'amd64', osVersion: '14.0' }).tone, 'amber');
  assert.match(H.wizardHostStatus({ arch: 'amd64' }).text, /^Intel/);
  assert.equal(H.wizardHostStatus(null).text, 'Unknown');
  assert.deepEqual(H.wizardToolStatus({ installed: true, version: '36.5' }, true), { text: 'Installed, version 36.5', tone: 'green' });
  assert.deepEqual(H.wizardToolStatus({ installed: false }, true), { text: 'Not installed', tone: 'amber' });
  assert.deepEqual(H.wizardToolStatus(null, false), { text: 'Checking…', tone: '' });
  assert.deepEqual(
    [
      H.wizardToolsReady(null),
      H.wizardToolsReady({}),
      H.wizardToolsReady({ emulator: { installed: true }, platformTools: { installed: false } }),
      H.wizardToolsReady({ emulator: { installed: false }, platformTools: { installed: true } }),
      H.wizardToolsReady({ emulator: { installed: true }, platformTools: { installed: true } }),
    ],
    [false, false, false, false, true],
  );
  assert.deepEqual(H.wizardStorageStatus(null), { text: 'Checking…', tone: '' });
  const ok = H.wizardStorageStatus({ enough: true, exists: true, freeBytes: 50 * 1024 ** 3, requiredBytes: 10 * 1024 ** 3 });
  assert.equal(ok.tone, 'green');
  assert.match(ok.text, /^50\.0 GB free\.$/);
  assert.match(H.wizardStorageStatus({ enough: true, exists: false, freeBytes: 50 * 1024 ** 3 }).text, /created when first used/);
  const low = H.wizardStorageStatus({ enough: false, exists: true, freeBytes: 3 * 1024 ** 3, requiredBytes: 10 * 1024 ** 3 });
  assert.equal(low.tone, 'amber');
  assert.match(low.text, /Only 3\.00 GB free\. 10\.0 GB or more is recommended/);
  const err = H.wizardStorageStatus({ error: 'no such volume', enough: false, freeBytes: 0 });
  assert.deepEqual(err, { text: 'Cannot read this location: no such volume', tone: 'red' });
});

test('wizardDownloadChoices keeps the images not yet installed, in order', () => {
  const images = [
    { id: 'a', installed: true },
    { id: 'b', installed: false },
    { id: 'c' },
    { id: 'd', installed: true },
    { id: 'e', installed: false },
  ];
  assert.deepEqual(H.wizardDownloadChoices(images).map(i => i.id), ['b', 'c', 'e']);
  assert.deepEqual(H.wizardDownloadChoices([{ id: 'x', installed: true }]), []);
  assert.deepEqual(H.wizardDownloadChoices([]), []);
  assert.deepEqual(H.wizardDownloadChoices(null), []);
  assert.deepEqual(H.wizardDownloadChoices(undefined), []);
});

test('nextFocusIndex wraps in both directions', () => {
  assert.equal(H.nextFocusIndex(0, -1, false), -1);
  assert.equal(H.nextFocusIndex(3, 0, false), 1);
  assert.equal(H.nextFocusIndex(3, 2, false), 0);
  assert.equal(H.nextFocusIndex(3, 0, true), 2);
  assert.equal(H.nextFocusIndex(3, 2, true), 1);
  assert.equal(H.nextFocusIndex(3, -1, false), 0);
  assert.equal(H.nextFocusIndex(3, -1, true), 2);
});

test('validateWholeNumber enforces an optional maximum', () => {
  assert.equal(H.validateWholeNumber('32', 1, 32), '');
  assert.match(H.validateWholeNumber('33', 1, 32), /from 1 to 32/);
  assert.match(H.validateWholeNumber('0', 1, 32), /from 1 to 32/);
  assert.equal(H.validateWholeNumber('99999', 1), '');
});

test('makeSeq drops the reply of an older request', () => {
  const seq = H.makeSeq();
  const a = seq.next();
  const b = seq.next();
  assert.equal(seq.isCurrent(a), false);
  assert.equal(seq.isCurrent(b), true);
});

test('configFormChanged sees an edit made after the snapshot', () => {
  const snap = { maxRunning: '2', dailyEnabled: false };
  assert.equal(H.configFormChanged(snap, { maxRunning: '2', dailyEnabled: false }), false);
  assert.equal(H.configFormChanged(snap, { maxRunning: '3', dailyEnabled: false }), true);
});

test('configFormChanged sees the Check for DroidYard updates switch', () => {
  // Switch checked (checks on) gives disableUpdateCheck false in the snapshot.
  const snap = { disableUpdateCheck: H.disableUpdateCheckFrom(true) };
  assert.equal(H.configFormChanged(snap, { disableUpdateCheck: false }), false);
  // Switch unchecked (checks off) gives true, which differs from the snapshot.
  assert.equal(H.configFormChanged(snap, { disableUpdateCheck: H.disableUpdateCheckFrom(false) }), true);
});

test('the update-check switch is on unless the server turns checks off', () => {
  // Switch unchecked means the form sends disableUpdateCheck true.
  assert.equal(H.disableUpdateCheckFrom(false), true);
  assert.equal(H.disableUpdateCheckFrom(true), false);
  // The server flag false (or missing, on an older server) shows the switch on.
  assert.equal(H.updateCheckOn(false), true);
  assert.equal(H.updateCheckOn(undefined), true);
  assert.equal(H.updateCheckOn(true), false);
  // The two directions agree on every value.
  assert.equal(H.updateCheckOn(H.disableUpdateCheckFrom(true)), true);
  assert.equal(H.updateCheckOn(H.disableUpdateCheckFrom(false)), false);
});

test('wizardFormOverlay keeps only fields the form shows', () => {
  const body = H.wizardCompletionBody(true, true);
  assert.deepEqual(H.wizardFormOverlay(body), { showAgentFeatures: true });
  assert.deepEqual(H.wizardFormOverlay({ disableUpdateCheck: true }), { disableUpdateCheck: true });
  assert.deepEqual(H.wizardFormOverlay(H.wizardCompletionBody(false, false)), {});
  assert.deepEqual(H.wizardFormOverlay(null), {});
});

test('shouldPoll is false while the page is hidden', () => {
  assert.equal(H.shouldPoll(true), false);
  assert.equal(H.shouldPoll(false), true);
});

test('restartAnswered needs the old server to have gone away first', () => {
  assert.equal(H.restartAnswered(false, true), false);
  assert.equal(H.restartAnswered(true, true), true);
  assert.equal(H.restartAnswered(true, false), false);
});

test('validateListen allows a network address once a token exists', () => {
  assert.equal(H.validateListen('0.0.0.0:9001', true), '');
  assert.equal(H.validateListen('192.168.1.5:9001', true), '');
  assert.equal(H.validateListen('[::]:9001', true), '');
  assert.match(H.validateListen('nonsense', true), /host:port/);
  assert.match(H.validateListen('0.0.0.0:70000', true), /host:port/);
  // Only an explicit true counts: a truthy value is not a token.
  assert.match(H.validateListen('0.0.0.0:9001', 'yes'), /access token/);
});

test('authStatusText and securityWarnings follow the auth status', () => {
  assert.equal(H.authStatusText(null), 'Checking…');
  assert.match(H.authStatusText({ enabled: false }), /No token set/);
  assert.match(H.authStatusText({ enabled: true }), /token is set/);
  assert.deepEqual(H.securityWarnings(null), []);
  assert.deepEqual(H.securityWarnings({ enabled: true, exposed: false, tls: false }), []);
  assert.deepEqual(H.securityWarnings({ enabled: true, exposed: true, tls: true }), []);
  const open = H.securityWarnings({ enabled: true, exposed: true, tls: false });
  assert.equal(open.length, 1);
  assert.match(open[0], /without HTTPS/);
  assert.equal(H.securityWarnings({ enabled: false, exposed: true, tls: false }).length, 2);
});

test('tlsInfoText describes the certificate and the restart', () => {
  assert.equal(H.tlsInfoText(null), '');
  assert.equal(H.tlsInfoText({ enabled: false, active: false, managed: true }), 'HTTPS is off.');
  assert.match(H.tlsInfoText({ enabled: true, active: false, managed: true }), /created when the server starts\. Restart to apply/);
  const cert = { subject: 'CN=DroidYard', notAfter: '2027-11-23T19:23:20Z', sans: ['localhost', '127.0.0.1', '::1'], selfSigned: true };
  const on = H.tlsInfoText({ enabled: true, active: true, managed: true, cert });
  assert.match(on, /^Self-signed certificate, expires 2027-11-23\./);
  assert.match(on, /Names: localhost, 127\.0\.0\.1, ::1\./);
  assert.match(on, /HTTPS is on\.$/);
  assert.match(H.tlsInfoText({ enabled: true, active: false, managed: false, cert: { ...cert, selfSigned: false } }), /^Certificate, expires/);
  const many = H.tlsInfoText({ enabled: false, active: false, cert: { ...cert, sans: ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'] } });
  assert.match(many, /and 2 more/);
  assert.match(H.tlsInfoText({ enabled: false, active: true, managed: true }), /Restart to apply/);
});

test('validateTlsFields wants both paths or none while HTTPS is on', () => {
  assert.deepEqual(H.validateTlsFields(false, '', ''), { cert: '', key: '' });
  assert.deepEqual(H.validateTlsFields(true, '', ''), { cert: '', key: '' });
  assert.deepEqual(H.validateTlsFields(true, '/a/c.pem', '/a/k.pem'), { cert: '', key: '' });
  assert.match(H.validateTlsFields(true, '/a/c.pem', '').key, /Set both files/);
  assert.match(H.validateTlsFields(true, '', '/a/k.pem').cert, /Set both files/);
  assert.equal(H.validateTlsFields(false, '/a/c.pem', '').key, '');
  assert.match(H.validateTlsFields(true, 'c.pem', '/a/k.pem').cert, /full path/);
  assert.match(H.validateTlsFields(false, '/a/c.pem', 'k.pem').key, /full path/);
});

test('tlsSettingsChanged is true only when the HTTPS setting moved', () => {
  const off = { tlsEnabled: false, tlsCertPath: '', tlsKeyPath: '' };
  const managed = { tlsEnabled: true, tlsCertPath: '', tlsKeyPath: '' };
  const own = { tlsEnabled: true, tlsCertPath: '/a/c.pem', tlsKeyPath: '/a/k.pem' };
  assert.equal(H.tlsSettingsChanged(off, off), false);
  assert.equal(H.tlsSettingsChanged(off, managed), true);
  assert.equal(H.tlsSettingsChanged(managed, off), true);
  assert.equal(H.tlsSettingsChanged(managed, own), true);
  assert.equal(H.tlsSettingsChanged(own, own), false);
  // Paths kept while HTTPS is off do not count as a change.
  assert.equal(H.tlsSettingsChanged(off, { ...off, tlsCertPath: '/a/c.pem' }), false);
  assert.equal(H.tlsSettingsChanged(null, null), false);
});

test('loginErrorText names the problem without echoing the token', () => {
  assert.equal(H.loginErrorText(401, { error: 'That token is not valid.' }), 'That token is not valid.');
  assert.match(H.loginErrorText(429, { error: 'Too many failed attempts. Try again in 30 seconds.' }), /30 seconds/);
  assert.match(H.loginErrorText(429, null), /Try again in a minute/);
  assert.match(H.loginErrorText(400, null), /Enter the access token/);
  assert.match(H.loginErrorText(500, null), /HTTP 500/);
});

test('restartRedirectUrl follows the protocol the new server uses', () => {
  const page = ['http:', 'mac.local', 'mac.local:9001'];
  const go = (config, failures, listen) => H.restartRedirectUrl(page[0], page[1], page[2], listen === undefined ? '127.0.0.1:9001' : listen, config, failures);
  // Nothing moved: stay.
  assert.equal(go({ listen: '', tlsEnabled: false }, 10), '');
  // Too early: stay.
  assert.equal(go({ listen: '', tlsEnabled: true }, 5), '');
  // HTTPS turned on: same host, new protocol.
  assert.equal(go({ listen: '', tlsEnabled: true }, 6), 'https://mac.local:9001/#tab=config');
  // A new port on a specific host: that host, and the saved protocol.
  assert.equal(go({ listen: '127.0.0.1:9100', tlsEnabled: false }, 6), 'http://127.0.0.1:9100/#tab=config');
  assert.equal(go({ listen: '127.0.0.1:9100', tlsEnabled: true }, 6), 'https://127.0.0.1:9100/#tab=config');
  // A wildcard keeps this page's host name and takes the new port.
  assert.equal(go({ listen: '0.0.0.0:9200', tlsEnabled: true }, 6), 'https://mac.local:9200/#tab=config');
  assert.equal(go({ listen: ':9201', tlsEnabled: false }, 6), 'http://mac.local:9201/#tab=config');
  assert.equal(go({ listen: '[::]:9202', tlsEnabled: false }, 6), 'http://mac.local:9202/#tab=config');
  // On an https page with HTTPS turned off, go back to http.
  assert.equal(H.restartRedirectUrl('https:', 'mac.local', 'mac.local:9001', '127.0.0.1:9001', { listen: '', tlsEnabled: false }, 6), 'http://mac.local:9001/#tab=config');
  assert.equal(H.restartRedirectUrl('https:', 'mac.local', 'mac.local:9001', '127.0.0.1:9001', { listen: '', tlsEnabled: true }, 6), '');
  assert.equal(go(null, 10), '');
});

test('a locked dashboard says to run token generate and is not a bad token', () => {
  assert.match(H.authStatusText({ enabled: true, locked: true }), /droidyard token generate/);
  assert.match(H.loginLockedText({ locked: true }), /droidyard token generate/);
  assert.equal(H.loginLockedText({ locked: false }), '');
  assert.equal(H.loginLockedText(null), '');
  assert.match(H.loginErrorText(423, null), /droidyard token generate/);
  assert.doesNotMatch(H.loginErrorText(423, null), /not valid/);
});

test('the no-token warning says the server listens on this Mac only', () => {
  const w = H.securityWarnings({ enabled: false, exposed: true, tls: true });
  assert.equal(w.length, 1);
  assert.match(w[0], /listen on this Mac only/);
  assert.doesNotMatch(w[0], /stays closed/);
});

test('isPlainHost accepts names and addresses and nothing that bends a link', () => {
  for (const ok of ['localhost', 'mac.local', '10.0.0.5', '::1', 'fe80::1', 'a-b.example.com']) assert.equal(H.isPlainHost(ok), true, ok);
  for (const bad of ['', 'evil.com@good', 'a/b', 'a?b', 'a#b', 'a b', '-a', 'a-', 'a..b', 'a:b@c', 'x.y.']) assert.equal(H.isPlainHost(bad), false, bad);
});

test('restartRedirectUrl never redirects to a host that could rewrite the link', () => {
  const go = listen => H.restartRedirectUrl('http:', 'mac.local', 'mac.local:9001', '127.0.0.1:9001', { listen, tlsEnabled: false }, 6);
  assert.equal(go('evil.com@10.0.0.5:9001'), '');
  assert.equal(go('a/b:9001'), '');
  assert.equal(go('host?x=1:9001'), '');
  assert.equal(go('host #x:9001'), '');
  assert.equal(go('10.0.0.5:99x'), '');
  assert.equal(go('10.0.0.5:9100'), 'http://10.0.0.5:9100/#tab=config');
  assert.equal(go('[::1]:9100'), 'http://[::1]:9100/#tab=config');
});

test('termHistoryPush keeps the last 50 commands and skips blanks and repeats', () => {
  assert.deepEqual(H.termHistoryPush([], 'ls'), ['ls']);
  assert.deepEqual(H.termHistoryPush(['ls'], '   '), ['ls']);
  assert.deepEqual(H.termHistoryPush(['ls'], 'ls'), ['ls']);
  assert.deepEqual(H.termHistoryPush(['ls'], 'pwd'), ['ls', 'pwd']);
  const full = Array.from({ length: H.TERM_HISTORY_MAX }, (_, i) => 'c' + i);
  const next = H.termHistoryPush(full, 'new');
  assert.equal(next.length, H.TERM_HISTORY_MAX);
  assert.equal(next[0], 'c1');
  assert.equal(next[next.length - 1], 'new');
  assert.equal(full.length, H.TERM_HISTORY_MAX, 'the input array is not changed');
});

test('termHistoryMove walks up and down, with -1 as the draft line', () => {
  assert.equal(H.termHistoryMove(0, -1, 'up'), -1, 'empty history stays on the draft');
  assert.equal(H.termHistoryMove(3, -1, 'up'), 2, 'first Up goes to the newest command');
  assert.equal(H.termHistoryMove(3, 2, 'up'), 1);
  assert.equal(H.termHistoryMove(3, 0, 'up'), 0, 'Up stops at the oldest command');
  assert.equal(H.termHistoryMove(3, -1, 'down'), -1, 'Down from the draft does nothing');
  assert.equal(H.termHistoryMove(3, 1, 'down'), 2);
  assert.equal(H.termHistoryMove(3, 2, 'down'), -1, 'Down past the newest returns to the draft');
});

test('termScriptError accepts .sh and .txt up to 60 KB and explains refusals', () => {
  assert.equal(H.TERM_SCRIPT_MAX, 60 * 1024);
  assert.equal(H.termScriptError('fix.sh', 100, null), '');
  assert.equal(H.termScriptError('NOTES.TXT', 100, 'echo hi'), '');
  assert.match(H.termScriptError('app.py', 100, null), /\.sh or \.txt/);
  assert.match(H.termScriptError('big.sh', H.TERM_SCRIPT_MAX + 1, null), /larger than 60 KB/);
  assert.equal(H.termScriptError('edge.sh', H.TERM_SCRIPT_MAX, 'x'), '');
  assert.match(H.termScriptError('bin.sh', 5, 'ab\u0000cd'), /text script/);
  assert.match(H.termScriptError('blank.sh', 2, '   \n'), /text script/);
});

test('termPreview cuts a script to 2 KB of UTF-8 and says so', () => {
  assert.deepEqual(H.termPreview('echo 1\n'), { text: 'echo 1\n', cut: false });
  const long = 'a'.repeat(H.TERM_PREVIEW_BYTES + 10);
  const cut = H.termPreview(long);
  assert.equal(cut.cut, true);
  assert.equal(cut.text.length, H.TERM_PREVIEW_BYTES);
  // A two-byte character straddling the limit must not break the preview.
  const accent = 'a'.repeat(H.TERM_PREVIEW_BYTES - 1) + 'é' + 'b';
  assert.equal(H.termPreview(accent).cut, true);
});

test('termTimeoutError accepts whole seconds from 0 to 1800', () => {
  assert.equal(H.termTimeoutError('120'), '');
  assert.equal(H.termTimeoutError(' 0 '), '');
  assert.equal(H.termTimeoutError('1800'), '');
  assert.match(H.termTimeoutError('1801'), /0 to 1800/);
  assert.match(H.termTimeoutError('-1'), /0 to 1800/);
  assert.match(H.termTimeoutError('1.5'), /0 to 1800/);
  assert.match(H.termTimeoutError(''), /0 to 1800/);
});

test('termResultLine and termResultNotes describe the reply', () => {
  const ok = { exitCode: 0, durationMs: 42, timedOut: false, truncated: false };
  assert.equal(H.termResultLine(ok), 'exit 0 in 42 ms');
  assert.deepEqual(H.termResultNotes(ok), []);
  const slow = { exitCode: -1, durationMs: 120000, timedOut: true, truncated: true };
  assert.equal(H.termResultLine(slow), 'exit -1 in 120000 ms');
  assert.deepEqual(H.termResultNotes(slow), ['The command timed out.', 'The output was cut short at 1 MiB.']);
});

test('termOutputAppend caps the transcript and termBlock formats a run', () => {
  assert.equal(H.termOutputAppend('a\n', 'b\n'), 'a\nb\n');
  const big = 'x'.repeat(H.TERM_OUT_MAX - 2);
  const capped = H.termOutputAppend(big, 'yyyy\n');
  assert.ok(capped.length <= H.TERM_OUT_MAX + '(earlier output removed)\n'.length);
  assert.ok(capped.startsWith('(earlier output removed)\n'));
  assert.ok(capped.endsWith('yyyy\n'));
  assert.equal(H.termBlock('$ uname', 'Darwin\n', 'exit 0 in 9 ms'), '$ uname\nDarwin\n[exit 0 in 9 ms]\n');
  assert.equal(H.termBlock('$ true', '', 'exit 0 in 1 ms'), '$ true\n[exit 0 in 1 ms]\n');
  assert.equal(H.termBlock('$ x', 'no newline', 'exit 2 in 3 ms'), '$ x\nno newline\n[exit 2 in 3 ms]\n');
});

test('safeFileName keeps one plain file name and never a path', () => {
  assert.equal(H.safeFileName('shot 1.png'), 'shot_1.png');
  assert.equal(H.safeFileName('a/b.apk'), 'a_b.apk');
  assert.equal(H.safeFileName('..secret'), 'secret');
  assert.equal(H.safeFileName('/'), '_');
  assert.equal(H.safeFileName(''), 'file');
  assert.equal(H.safeFileName('x'.repeat(200)).length, 120);
  assert.doesNotMatch(H.safeFileName('../../etc/passwd'), /\//);
  assert.doesNotMatch(H.safeFileName('../../etc/passwd'), /^\./);
});

test('defaultPushPath puts a file in the Download folder under a safe name', () => {
  assert.equal(H.defaultPushPath('my app.apk'), '/sdcard/Download/my_app.apk');
  assert.equal(H.defaultPushPath('../x'), '/sdcard/Download/_x');
  assert.equal(H.defaultPushPath(''), '/sdcard/Download/file');
});

test('screenshotFileName uses the device name and the local time', () => {
  assert.equal(H.screenshotFileName('pixel-1', new Date(2026, 10, 24, 9, 5, 2)), 'droidyard-pixel-1-20261124-090502.png');
  assert.equal(H.screenshotFileName('pixel 1', new Date(2026, 0, 3, 23, 59, 59)), 'droidyard-pixel_1-20260103-235959.png');
});

test('openUrlError allows the six schemes and refuses the rest', () => {
  for (const ok of ['https://example.com/a?b=1', 'http://10.0.0.5:8080/', 'HTTPS://example.com', 'mailto:a@example.com',
    'tel:+33123456789', 'geo:48.85,2.35', 'market://details?id=com.example.app']) {
    assert.equal(H.openUrlError(ok), '', ok);
  }
  assert.equal(H.openUrlError(''), 'Enter a link.');
  assert.equal(H.openUrlError('   '), 'Enter a link.');
  assert.match(H.openUrlError('example.com'), /scheme/);
  assert.match(H.openUrlError('javascript:alert(1)'), /Only http/);
  assert.match(H.openUrlError('file:///etc/passwd'), /Only http/);
  assert.match(H.openUrlError('intent://scan/#Intent;end'), /Only http/);
  assert.equal(H.openUrlError('https://example.com/' + 'a'.repeat(2028)), '');
  assert.match(H.openUrlError('https://example.com/' + 'a'.repeat(2029)), /2048 bytes/);
});

test('wipeNameMatches needs the exact device name', () => {
  assert.equal(H.wipeNameMatches('pixel-1', 'pixel-1'), true);
  assert.equal(H.wipeNameMatches('Pixel-1', 'pixel-1'), false);
  assert.equal(H.wipeNameMatches('pixel-1 ', 'pixel-1'), false);
  assert.equal(H.wipeNameMatches('pixel', 'pixel-1'), false);
  assert.equal(H.wipeNameMatches('', ''), false);
  assert.equal(H.wipeNameMatches(undefined, 'pixel-1'), false);
});

test('splitArgs splits on any whitespace and drops blanks', () => {
  assert.deepEqual(H.splitArgs('  -gpu   host\t-netspeed lte\n'), ['-gpu', 'host', '-netspeed', 'lte']);
  assert.deepEqual(H.splitArgs(''), []);
  assert.deepEqual(H.splitArgs('   '), []);
  assert.deepEqual(H.splitArgs(undefined), []);
});

test('joinArgs shows saved tokens one space apart', () => {
  assert.equal(H.joinArgs(['-gpu', 'host', '-timezone', 'Europe/Paris']), '-gpu host -timezone Europe/Paris');
  assert.equal(H.joinArgs([]), '');
  assert.equal(H.joinArgs(undefined), '');
  assert.deepEqual(H.splitArgs(H.joinArgs(['-gpu', 'host'])), ['-gpu', 'host']);
});

test('serialError: 6 to 20 letters or digits, no empty value, no literal "random"', () => {
  assert.equal(H.serialError('DYDUV34TH2IU'), '');
  assert.equal(H.serialError('abcdef'), '');
  assert.equal(H.serialError('ABC123'), '');
  assert.equal(H.serialError('a'.repeat(20)), '');
  assert.match(H.serialError(''), /Enter a serial number, or press Random\./);
  assert.match(H.serialError(undefined), /Enter a serial number/);
  assert.match(H.serialError('abcde'), /6 to 20 letters or digits/);
  assert.match(H.serialError('a'.repeat(21)), /6 to 20 letters or digits/);
  assert.match(H.serialError('ab-cdef'), /6 to 20 letters or digits/);
  assert.match(H.serialError('ab_cdef'), /6 to 20 letters or digits/);
  assert.match(H.serialError(' abcdef'), /6 to 20 letters or digits/);
  assert.match(H.serialError('abcdef '), /6 to 20 letters or digits/);
  assert.match(H.serialError('abc def'), /6 to 20 letters or digits/);
  assert.match(H.serialError('abcdéf'), /6 to 20 letters or digits/);
  assert.match(H.serialError('<img>x'), /6 to 20 letters or digits/);
  assert.match(H.serialError('random'), /Random button/);
  assert.equal(H.serialError('Random'), '');
});

test('osVersionWarning needs Android 13 (API 33) and Google Play services', () => {
  assert.equal(H.osVersionWarning('14', '34', true), '');
  assert.equal(H.osVersionWarning('13', '33', true), '');
  assert.match(H.osVersionWarning('12', '31', true), /older than Android 13\. /);
  assert.match(H.osVersionWarning('14', '34', false), /Google Play services is not installed/);
  const both = H.osVersionWarning('12', '31', false);
  assert.match(both, /Android 12 is older than Android 13/);
  assert.match(both, /Google Play services is not installed/);
  // The release number decides only when the API level is not a number.
  assert.equal(H.osVersionWarning('13', '', true), '');
  assert.match(H.osVersionWarning('12', '', true), /older than Android 13/);
});

test('ownersText is empty when no owner lines exist', () => {
  assert.equal(H.ownersText([]), '');
  assert.equal(H.ownersText(undefined), '');
  assert.equal(H.ownersText(['  ', '']), '');
  assert.equal(H.ownersText(['  Device Owner: com.example.mdm  ', '', 'Profile Owner: x']), 'Device Owner: com.example.mdm\nProfile Owner: x');
});

test('ownersText drops a "no owners" line, in any case, and keeps other lines', () => {
  // Real output from an Android 15 (API 35) emulator with no management.
  assert.equal(H.ownersText(['no owners']), '');
  assert.equal(H.ownersText(['  NO Owners  ']), '');
  assert.equal(H.ownersText(['no owners', 'Device owner: com.example.mdm']), 'Device owner: com.example.mdm');
  // INVENTED managed lines: the real managed format is unconfirmed. Only the drop rule is tested here.
  assert.equal(H.ownersText(['Device owner: com.example.dpc', 'Profile owner (User 10): com.example.work']),
    'Device owner: com.example.dpc\nProfile owner (User 10): com.example.work');
});

test('snapshotNameError: 1 to 40 letters, digits, underscore or hyphen, not trimmed', () => {
  assert.equal(H.snapshotNameError('boot'), '');
  assert.equal(H.snapshotNameError('clean_state-2'), '');
  assert.equal(H.snapshotNameError('x'.repeat(40)), '');
  assert.equal(H.snapshotNameError(''), 'Enter a name for the snapshot.');
  assert.equal(H.snapshotNameError(undefined), 'Enter a name for the snapshot.');
  assert.match(H.snapshotNameError('x'.repeat(41)), /at most 40/);
  assert.match(H.snapshotNameError('a b'), /Use only letters/);
  assert.match(H.snapshotNameError(' boot'), /Use only letters/);
  assert.match(H.snapshotNameError('a/b'), /Use only letters/);
  assert.match(H.snapshotNameError('<img>'), /Use only letters/);
  assert.match(H.snapshotNameError('café'), /Use only letters/);
});

test('configPatchFromForm sends only the fields the user changed', () => {
  const none = { wifi: 'keep', mobileData: 'keep', airplane: 'keep', proxy: '', clearProxy: false, timezone: '', deviceName: '' };
  assert.deepEqual(H.configPatchFromForm(none), {});
  assert.deepEqual(H.configPatchFromForm({ ...none, wifi: 'on', airplane: 'off' }), { wifi: true, airplane: false });
  assert.deepEqual(H.configPatchFromForm({ ...none, mobileData: 'off' }), { mobileData: false });
  assert.deepEqual(H.configPatchFromForm({ ...none, proxy: ' host:8080 ' }), { proxy: 'host:8080' });
  assert.deepEqual(H.configPatchFromForm({ ...none, proxy: 'host:8080', clearProxy: true }), { proxy: '' });
  assert.deepEqual(H.configPatchFromForm({ ...none, timezone: 'Europe/Paris', deviceName: '  ' }), { timezone: 'Europe/Paris' });
  assert.deepEqual(H.configPatchFromForm({ ...none, deviceName: ' pixel ' }), { deviceName: 'pixel' });
  assert.deepEqual(H.configPatchFromForm({}), {});
});

test('phoneError: 3 to 20 digits with an optional leading plus', () => {
  assert.equal(H.phoneError('5551234'), '');
  assert.equal(H.phoneError('+33123456789'), '');
  assert.equal(H.phoneError(' 555 '), '');
  assert.match(H.phoneError(''), /Enter a phone number/);
  assert.match(H.phoneError('12'), /3 to 20 digits/);
  assert.match(H.phoneError('1'.repeat(21)), /3 to 20 digits/);
  assert.match(H.phoneError('555-1234'), /3 to 20 digits/);
  assert.match(H.phoneError('++555'), /3 to 20 digits/);
  assert.match(H.phoneError('5 55'), /3 to 20 digits/);
});

test('smsError checks the number, then 1 to 140 printable ASCII characters', () => {
  assert.equal(H.smsError('5551234', 'Hello there'), '');
  assert.equal(H.smsError('5551234', 'x'.repeat(140)), '');
  assert.match(H.smsError('', 'Hi'), /Enter a phone number/);
  assert.match(H.smsError('5551234', ''), /Enter the message text/);
  assert.match(H.smsError('5551234', 'x'.repeat(141)), /at most 140/);
  assert.match(H.smsError('5551234', 'café'), /printable ASCII/);
  assert.match(H.smsError('5551234', 'line\nbreak'), /printable ASCII/);
  assert.match(H.smsError('5551234', 'smile \u{1F600}'), /printable ASCII/);
});

test('batteryError: level is a whole number from 0 to 100, status is a known one', () => {
  assert.equal(H.batteryError('0', 'charging'), '');
  assert.equal(H.batteryError(' 100 ', 'full'), '');
  assert.match(H.batteryError('101', 'full'), /0 to 100/);
  assert.match(H.batteryError('-1', 'full'), /0 to 100/);
  assert.match(H.batteryError('50.5', 'full'), /0 to 100/);
  assert.match(H.batteryError('', 'full'), /0 to 100/);
  assert.match(H.batteryError('50', 'dead'), /battery status/);
});

test('geoError: longitude -180 to 180 and latitude -90 to 90, as decimal numbers', () => {
  assert.equal(H.geoError('2.35', '48.85'), '');
  assert.equal(H.geoError('-180', '-90'), '');
  assert.equal(H.geoError('180', '90'), '');
  assert.match(H.geoError('180.1', '0'), /Longitude/);
  assert.match(H.geoError('abc', '0'), /Longitude/);
  assert.match(H.geoError('0', '90.5'), /Latitude/);
  assert.match(H.geoError('', ''), /Longitude/);
  assert.match(H.geoError('1e3', '0'), /Longitude/);
});

test('enrollLinkError allows only http and https, using the openUrlError checks', () => {
  assert.equal(H.enrollLinkError('https://example.com/enroll?x=1'), '');
  assert.equal(H.enrollLinkError('HTTP://example.com'), '');
  assert.match(H.enrollLinkError(''), /Enter a link/);
  assert.match(H.enrollLinkError('mailto:a@example.com'), /http or https/);
  assert.match(H.enrollLinkError('tel:+33123'), /http or https/);
  assert.match(H.enrollLinkError('ftp://example.com'), /Only http, https/);
  assert.match(H.enrollLinkError('example.com'), /Start the link with a scheme/);
});

test('enrollLinkFrom turns a bare token into the enrollment link', () => {
  const token = 'AbC_123-xyz';
  assert.equal(H.enrollLinkFrom(token), 'https://enterprise.google.com/android/enroll?et=AbC_123-xyz');
  assert.equal(H.enrollLinkError(token), '');
});

test('enrollLinkFrom leaves a full enrollment link unchanged', () => {
  const link = 'https://enterprise.google.com/android/enroll?et=AbC_123-xyz';
  assert.equal(H.enrollLinkFrom(link), link);
  assert.equal(H.enrollLinkError(link), '');
});

test('enrollLinkFrom trims spaces, tabs and new lines around a token', () => {
  assert.equal(H.enrollLinkFrom('  AbC_123-xyz \t\n'), 'https://enterprise.google.com/android/enroll?et=AbC_123-xyz');
  assert.equal(H.enrollLinkError('\n  AbC_123-xyz  '), '');
});

test('enrollLinkError still rejects a short token and text that is not a token', () => {
  assert.match(H.enrollLinkError('abc'), /Start the link with a scheme/);
  assert.match(H.enrollLinkError('not a token!'), /Start the link with a scheme/);
  assert.equal(H.enrollLinkFrom('abc'), 'abc');
});

test('ownerStatusText uses ownerSummary and falls back to the owner lines', () => {
  // Summaries as the server writes them (api-contract: GET /api/device/info).
  assert.equal(H.ownerStatusText({ ownerSummary: 'Not managed', owners: [] }), 'Not managed');
  assert.equal(H.ownerStatusText({ ownerSummary: 'Managed by com.example.app (device owner)', owners: ['1 owner:'] }),
    'Managed by com.example.app (device owner)');
  assert.equal(H.ownerStatusText({ ownerSummary: 'Work profile managed by com.example.mdm (user 10)' }),
    'Work profile managed by com.example.mdm (user 10)');
  // An empty summary means the dpm call failed; the state is unknown.
  assert.equal(H.ownerStatusText({ ownerSummary: '', owners: [] }), 'Owner state unknown');
  assert.equal(H.ownerStatusText({ ownerSummary: '  ' }), 'Owner state unknown');
  // Without ownerSummary, the old owner lines decide.
  assert.equal(H.ownerStatusText({ owners: [] }), 'Not enrolled');
  assert.equal(H.ownerStatusText({ owners: ['no owners'] }), 'Not enrolled');
  assert.match(H.ownerStatusText({ owners: ['1 owner:', 'User  0: admin=x,DeviceOwner,Affiliated'] }), /owner lines are below/);
  assert.equal(H.ownerStatusText({}), 'Owner state unknown');
  assert.equal(H.ownerStatusText(undefined), 'Owner state unknown');
});

test('byodImageWarning warns only on an image without a Play Store', () => {
  assert.equal(H.byodImageWarning('system-images;android-35;google_apis_playstore;arm64-v8a'), '');
  assert.equal(H.byodImageWarning('system-images;android-36;google_apis;arm64-v8a'), H.BYOD_PLAY_NOTE);
  assert.match(H.byodImageWarning('system-images;android-36;google_apis;arm64-v8a'), /^Needs a Google Play image/);
  // An image that is not known gets no warning.
  assert.equal(H.byodImageWarning(''), '');
  assert.equal(H.byodImageWarning(undefined), '');
});

// Collapsible panels: the stored state is "true" or "false" under Tart Oven's key style.
function fakeStorage(initial = {}, { broken = false } = {}) {
  const data = { ...initial };
  return {
    data,
    getItem(k) {
      if (broken) throw new Error('blocked');
      return Object.prototype.hasOwnProperty.call(data, k) ? data[k] : null;
    },
    setItem(k, v) {
      if (broken) throw new Error('full');
      data[k] = String(v);
    },
  };
}

test('collapsedStateKey keeps the Tart Oven key style', () => {
  assert.equal(H.collapsedStateKey('panelServer'), 'panel-collapsed-panelServer');
});

test('readCollapsedState is true only for a stored "true"', () => {
  const s = fakeStorage({ 'panel-collapsed-a': 'true', 'panel-collapsed-b': 'false', 'panel-collapsed-c': 'yes' });
  assert.equal(H.readCollapsedState(s, 'a'), true);
  assert.equal(H.readCollapsedState(s, 'b'), false);
  assert.equal(H.readCollapsedState(s, 'c'), false);
  assert.equal(H.readCollapsedState(s, 'missing'), false);
});

test('collapse state helpers survive storage that refuses or is missing', () => {
  const broken = fakeStorage({}, { broken: true });
  assert.equal(H.readCollapsedState(broken, 'a'), false);
  assert.doesNotThrow(() => H.writeCollapsedState(broken, 'a', true));
  assert.equal(H.readCollapsedState(null, 'a'), false);
  assert.doesNotThrow(() => H.writeCollapsedState(null, 'a', true));
});

test('writeCollapsedState stores true or false and reads back', () => {
  const s = fakeStorage();
  H.writeCollapsedState(s, 'panelLogs', true);
  assert.equal(s.data['panel-collapsed-panelLogs'], 'true');
  assert.equal(H.readCollapsedState(s, 'panelLogs'), true);
  H.writeCollapsedState(s, 'panelLogs', false);
  assert.equal(s.data['panel-collapsed-panelLogs'], 'false');
  assert.equal(H.readCollapsedState(s, 'panelLogs'), false);
});

test('sdkPathError: empty is the default folder, otherwise an absolute clean path up to 400 bytes', () => {
  assert.equal(H.sdkPathError(''), '');
  assert.equal(H.sdkPathError('   '), '');
  assert.equal(H.sdkPathError('/Library/Android/SDK'), '');
  assert.equal(H.sdkPathError('  /Library/Android/SDK  '), '');
  assert.match(H.sdkPathError('Library/Android/SDK'), /starts with \//);
  assert.match(H.sdkPathError('~/Android/SDK'), /starts with \//);
  assert.match(H.sdkPathError('/tmp/sdk\nx'), /control characters/);
  assert.match(H.sdkPathError('/tmp/sdk\u007f'), /control characters/);
  assert.equal(H.sdkPathError('/' + 'a'.repeat(399)), '');
  assert.match(H.sdkPathError('/' + 'a'.repeat(400)), /400 bytes/);
  // The server counts bytes: 200 two-byte characters plus the slash is 401 bytes.
  assert.match(H.sdkPathError('/' + 'é'.repeat(200)), /400 bytes/);
  assert.equal(H.sdkPathError(null), '');
});

test('sdkFieldText shows the saved folder, else the folder in use', () => {
  assert.equal(H.sdkFieldText({ sdkSavedPath: '/Volumes/SDK', sdkPath: '/Users/me/sdk' }), '/Volumes/SDK');
  assert.equal(H.sdkFieldText({ sdkSavedPath: '', sdkPath: '/Users/me/sdk' }), '/Users/me/sdk');
  assert.equal(H.sdkFieldText({ sdkPath: '/Users/me/sdk' }), '/Users/me/sdk');
  assert.equal(H.sdkFieldText(null), '');
  assert.equal(H.sdkFieldText({ sdkSavedPath: 7 }), '');
});

test('sdkRestartText names the saved folder only when it differs from the one in use', () => {
  assert.equal(H.sdkRestartText({ sdkSavedPath: '/Volumes/SDK', sdkPath: '/Users/me/sdk' }), 'Restart server to use /Volumes/SDK.');
  assert.equal(H.sdkRestartText({ sdkSavedPath: '/Users/me/sdk', sdkPath: '/Users/me/sdk' }), '');
  assert.equal(H.sdkRestartText({ sdkSavedPath: '', sdkPath: '/Users/me/sdk' }), '');
  assert.equal(H.sdkRestartText({ sdkSavedPath: '/Volumes/SDK', sdkPath: '' }), '');
  assert.equal(H.sdkRestartText(null), '');
});

test('avdPathError: same rules as the SDK folder, with a virtual devices example', () => {
  assert.equal(H.avdPathError(''), '');
  assert.equal(H.avdPathError('   '), '');
  assert.equal(H.avdPathError('/Volumes/Android/avd'), '');
  assert.equal(H.avdPathError('  /Volumes/Android/avd  '), '');
  assert.match(H.avdPathError('Volumes/avd'), /starts with \//);
  assert.match(H.avdPathError('Volumes/avd'), /\/Volumes\/Android\/avd/);
  assert.match(H.avdPathError('~/avd'), /starts with \//);
  assert.match(H.avdPathError('/tmp/avd\nx'), /control characters/);
  assert.match(H.avdPathError('/tmp/avd\u007f'), /control characters/);
  assert.equal(H.avdPathError('/' + 'a'.repeat(399)), '');
  assert.match(H.avdPathError('/' + 'a'.repeat(400)), /400 bytes/);
  assert.match(H.avdPathError('/' + 'é'.repeat(200)), /400 bytes/);
  assert.equal(H.avdPathError(null), '');
  // The SDK folder keeps its own example in the message.
  assert.match(H.sdkPathError('Library/Android/SDK'), /\/Library\/Android\/SDK/);
});

test('avdFieldText shows the saved virtual devices folder, else the folder in use', () => {
  assert.equal(H.avdFieldText({ avdSavedPath: '/Volumes/AVD', avdPath: '/Users/me/avd' }), '/Volumes/AVD');
  assert.equal(H.avdFieldText({ avdSavedPath: '', avdPath: '/Users/me/avd' }), '/Users/me/avd');
  assert.equal(H.avdFieldText({ avdPath: '/Users/me/avd' }), '/Users/me/avd');
  assert.equal(H.avdFieldText(null), '');
  assert.equal(H.avdFieldText({ avdSavedPath: 7 }), '');
});

test('avdRestartText names the saved folder only when it differs from the one in use', () => {
  assert.equal(H.avdRestartText({ avdSavedPath: '/Volumes/AVD', avdPath: '/Users/me/avd' }), 'Restart server to use /Volumes/AVD.');
  assert.equal(H.avdRestartText({ avdSavedPath: '/Users/me/avd', avdPath: '/Users/me/avd' }), '');
  assert.equal(H.avdRestartText({ avdSavedPath: '', avdPath: '/Users/me/avd' }), '');
  assert.equal(H.avdRestartText({ avdSavedPath: '/Volumes/AVD', avdPath: '' }), '');
  assert.equal(H.avdRestartText(null), '');
});

test('avdPendingNotice warns only while a saved virtual devices folder is not in use', () => {
  const warn = 'Restart the server to use the new virtual devices folder before creating devices.';
  assert.equal(H.avdPendingNotice({ avdSavedPath: '/Volumes/AVD', avdPath: '/Users/me/avd' }), warn);
  assert.equal(H.avdPendingNotice({ avdSavedPath: '/Users/me/avd', avdPath: '/Users/me/avd' }), '');
  assert.equal(H.avdPendingNotice({ avdSavedPath: '', avdPath: '/Users/me/avd' }), '');
  assert.equal(H.avdPendingNotice({ avdSavedPath: '/Volumes/AVD', avdPath: '' }), '');
  assert.equal(H.avdPendingNotice(null), '');
  assert.equal(H.avdPendingNotice(undefined), '');
});

test('a rejected virtual devices folder shows its error, with no restart line', () => {
  const err = 'The virtual devices folder /x cannot be used (not a directory). Change it in Configuration, Android SDK Settings.';
  const saved = { avdSavedPath: '/x', avdPath: '/Users/me/avd', avdError: err };
  assert.equal(H.avdErrorText(saved), err);
  assert.equal(H.avdErrorText({ avdError: '' }), '');
  assert.equal(H.avdErrorText({ avdError: '   ' }), '');
  assert.equal(H.avdErrorText({ avdError: 7 }), '');
  assert.equal(H.avdErrorText(null), '');
  // The error replaces the pending notice, so the create form shows it, not a restart request.
  assert.equal(H.avdPendingNotice(saved), err);
  // avdRestartText says nothing while the folder is rejected: a restart cannot fix it.
  assert.equal(H.avdRestartText(saved), '');
  assert.equal(H.avdRestartText({ avdSavedPath: '/x', avdPath: '/Users/me/avd', avdError: '' }), 'Restart server to use /x.');
  // The Setup Wizard note shows the error and no restart line when no restart is needed.
  assert.equal(H.storageNoteText(saved, false), err);
});

test('storageNoteText joins the rejected-folder error and the restart line, and is empty when neither applies', () => {
  const restartLine = 'Restart the server to use the new folders.';
  assert.equal(H.storageNoteText({}, true), restartLine);
  assert.equal(H.storageNoteText({}, false), '');
  assert.equal(H.storageNoteText(null, false), '');
  // A rejected folder plus a folder change that needs a restart: both lines, the error first.
  assert.equal(H.storageNoteText({ avdError: 'bad folder.' }, true), 'bad folder. ' + restartLine);
  assert.equal(H.storageNoteText({ avdError: 'bad folder.' }, false), 'bad folder.');
});

test('wizardStorageNoteText says the server is restarting while it restarts, and is storageNoteText otherwise', () => {
  const restartLine = 'Restart the server to use the new folders.';
  // During a restart the note replaces the restart line and any rejected-folder error.
  assert.equal(H.wizardStorageNoteText({}, true, true), 'Restarting the server…');
  assert.equal(H.wizardStorageNoteText({ avdError: 'bad folder.' }, true, true), 'Restarting the server…');
  assert.equal(H.wizardStorageNoteText({}, false, true), 'Restarting the server…');
  // Once the restart is over the note is the same as the one under the fields before it.
  assert.equal(H.wizardStorageNoteText({}, true, false), restartLine);
  assert.equal(H.wizardStorageNoteText({}, false, false), '');
  assert.equal(H.wizardStorageNoteText({ avdError: 'bad folder.' }, true, false), 'bad folder. ' + restartLine);
  assert.equal(H.wizardStorageNoteText(null, false, false), '');
});

test('wizardNextDecision: a pending restart warns once, then the next Next continues', () => {
  assert.equal(H.wizardNextDecision(true, false), 'save-and-warn');
  assert.equal(H.wizardNextDecision(true, true), 'continue');
  assert.equal(H.wizardNextDecision(false, false), 'continue');
  assert.equal(H.wizardNextDecision(false, true), 'continue');
});

test('wizardRestartSignature changes with either field and with the saved or in-use folders', () => {
  const base = H.wizardRestartSignature(inUse, '/Opt/sdk', '/Users/me/.android/avd');
  assert.equal(H.wizardRestartSignature(inUse, '/Opt/sdk', '/Users/me/.android/avd'), base);
  assert.notEqual(H.wizardRestartSignature(inUse, '/Opt/sdk2', '/Users/me/.android/avd'), base);
  assert.notEqual(H.wizardRestartSignature(inUse, '/Opt/sdk', '/Volumes/AVD'), base);
  assert.notEqual(H.wizardRestartSignature({ ...inUse, sdkSavedPath: '/Opt/sdk' }, '/Opt/sdk', '/Users/me/.android/avd'), base);
  assert.notEqual(H.wizardRestartSignature({ ...inUse, sdkPath: '/Opt/sdk' }, '/Opt/sdk', '/Users/me/.android/avd'), base);
  assert.notEqual(H.wizardRestartSignature({ ...inUse, avdSavedPath: '/Volumes/AVD' }, '/Opt/sdk', '/Users/me/.android/avd'), base);
  assert.equal(H.wizardRestartSignature(null, '', ''), H.wizardRestartSignature({}, '', ''));
});

test('wizardRestartWarningText names the folder in use and the two ways on', () => {
  assert.equal(
    H.wizardRestartWarningText(inUse),
    'You have not restarted the server yet. The Android SDK would be installed in the old folder (/Library/Android/SDK). Click Restart server now, or click Next again to continue anyway.'
  );
});

test('wizardStorageNoteText shows the warning only when a restart is pending and Next has warned', () => {
  const warning = H.wizardRestartWarningText(inUse);
  // Warned and pending: the warning replaces the plain restart line.
  assert.equal(H.wizardStorageNoteText(inUse, true, false, true), warning);
  // The rejected virtual devices folder stays in front of the warning.
  assert.equal(H.wizardStorageNoteText({ ...inUse, avdError: 'bad folder.' }, true, false, true), 'bad folder. ' + warning);
  // Not warned yet: the plain restart line, as before.
  assert.equal(H.wizardStorageNoteText(inUse, true, false, false), 'Restart the server to use the new folders.');
  assert.equal(H.wizardStorageNoteText(inUse, true, false), 'Restart the server to use the new folders.');
  // No restart pending: no warning, even when a stale warned flag is passed.
  assert.equal(H.wizardStorageNoteText(inUse, false, false, true), '');
  // While restarting, the restart text wins over the warning.
  assert.equal(H.wizardStorageNoteText(inUse, true, true, true), 'Restarting the server…');
});

test('wizardEnvWarningText names the SDK folder in use while a saved SDK folder waits for a restart, and is empty otherwise', () => {
  const pending = { sdkPath: '/Library/Android/SDK', sdkSavedPath: '/Opt/sdk' };
  assert.equal(
    H.wizardEnvWarningText(pending),
    'The server still uses /Library/Android/SDK. Restart it first (Storage step) or the SDK installs there.'
  );
  assert.equal(H.wizardEnvWarningText({ sdkPath: '/Opt/sdk', sdkSavedPath: '/Opt/sdk' }), '');
  assert.equal(H.wizardEnvWarningText(inUse), '');
  assert.equal(H.wizardEnvWarningText({ sdkPath: '/Library/Android/SDK', sdkSavedPath: '' }), '');
  assert.equal(H.wizardEnvWarningText(null), '');
  // A saved SDK folder with no folder in use has nothing to compare against.
  assert.equal(H.wizardEnvWarningText({ sdkPath: '', sdkSavedPath: '/Opt/sdk' }), '');
});

// The folder in use is /Library/Android/SDK and the virtual devices folder in use is /Users/me/.android/avd.
const inUse = { sdkPath: '/Library/Android/SDK', sdkSavedPath: '', avdPath: '/Users/me/.android/avd', avdSavedPath: '' };

test('wizardRestartNeeded: a valid pasted folder that differs from the one in use asks for a restart', () => {
  assert.equal(H.wizardRestartNeeded(inUse, '/Opt/sdk', '/Users/me/.android/avd'), true);
  assert.equal(H.wizardRestartNeeded(inUse, '/Library/Android/SDK', '/Volumes/AVD'), true);
  assert.equal(H.wizardRestartNeeded(inUse, '  /Opt/sdk  ', ''), true);
});

test('wizardRestartNeeded: a field that holds the folder in use, or the saved one, asks for nothing', () => {
  assert.equal(H.wizardRestartNeeded(inUse, '/Library/Android/SDK', '/Users/me/.android/avd'), false);
  assert.equal(H.wizardRestartNeeded(inUse, '  /Library/Android/SDK  ', ''), false);
  // A save that is not in use yet: the field shows the saved folder, so the restart is still needed.
  assert.equal(H.wizardRestartNeeded({ ...inUse, sdkSavedPath: '/Opt/sdk' }, '/Opt/sdk', ''), true);
  // Once the saved folder is in use, nothing is pending.
  assert.equal(H.wizardRestartNeeded({ sdkPath: '/Opt/sdk', sdkSavedPath: '/Opt/sdk' }, '/Opt/sdk', ''), false);
});

test('wizardRestartNeeded: an invalid path asks for nothing, in either field', () => {
  assert.equal(H.wizardRestartNeeded(inUse, 'Opt/sdk', '/Users/me/.android/avd'), false);
  assert.equal(H.wizardRestartNeeded(inUse, '/Opt/sdk', '~/avd'), false);
  assert.equal(H.wizardRestartNeeded(inUse, '/Opt/sdk\nx', ''), false);
  assert.equal(H.wizardRestartNeeded(inUse, '/' + 'a'.repeat(400), ''), false);
});

test('wizardRestartNeeded: an empty field means the default folder, a change only when a folder is saved', () => {
  assert.equal(H.wizardRestartNeeded(inUse, '', ''), false);
  assert.equal(H.wizardRestartNeeded({ ...inUse, sdkSavedPath: '/Opt/sdk' }, '', ''), true);
  assert.equal(H.wizardRestartNeeded({ ...inUse, avdSavedPath: '/Volumes/AVD' }, '/Library/Android/SDK', ''), true);
});

test('wizardRestartNeeded: a rejected virtual devices folder never asks for a restart, but the SDK folder still does', () => {
  const rejected = { avdError: 'The saved virtual devices folder is not usable.', avdSavedPath: '/x', avdPath: '/y', sdkPath: '/s', sdkSavedPath: '' };
  assert.equal(H.wizardRestartNeeded(rejected, '/s', '/z'), false);
  assert.equal(H.wizardRestartNeeded(rejected, '/t', '/z'), true);
});

test('wizardRestartNeeded: no info means no restart', () => {
  assert.equal(H.wizardRestartNeeded(null, '/Opt/sdk', ''), false);
  assert.equal(H.wizardRestartNeeded(undefined, '', ''), false);
});

test('wizardFinishDisabled: Complete setup is disabled only while a restart or a save runs', () => {
  assert.equal(H.wizardFinishDisabled(false, false), false);
  assert.equal(H.wizardFinishDisabled(undefined, undefined), false);
  assert.equal(H.wizardFinishDisabled(true, false), true);
  assert.equal(H.wizardFinishDisabled(false, true), true);
  assert.equal(H.wizardFinishDisabled(true, true), true);
});

test('launchAgentStatusText says when the agent is missing or the state is unknown', () => {
  assert.equal(H.launchAgentStatusText(null), 'Launch at login is unavailable');
  assert.equal(H.launchAgentStatusText(undefined), 'Launch at login is unavailable');
  assert.equal(H.launchAgentStatusText({ installed: false, enabled: false }), '(LaunchAgent not installed)');
  assert.equal(H.launchAgentStatusText({ installed: true, enabled: false }), '');
  assert.equal(H.launchAgentStatusText({ installed: true, enabled: true }), '');
});

test('launchAgentErrorText shows the server reason or a fallback', () => {
  assert.equal(H.launchAgentErrorText(new Error('Move DroidYard out of a temp folder first.')), 'Move DroidYard out of a temp folder first.');
  assert.equal(H.launchAgentErrorText(new Error('  ')), 'Could not change launch at login.');
  assert.equal(H.launchAgentErrorText(null), 'Could not change launch at login.');
  assert.equal(H.launchAgentErrorText({}), 'Could not change launch at login.');
});

test('activityKindLabel names the known kinds and shows unknown ones as words', () => {
  assert.equal(H.activityKindLabel('sdk-install'), 'SDK install');
  assert.equal(H.activityKindLabel('image-install'), 'Image install');
  assert.equal(H.activityKindLabel('device-create'), 'Create device');
  assert.equal(H.activityKindLabel('device-clone'), 'Clone device');
  assert.equal(H.activityKindLabel('device-run'), 'Run device');
  assert.equal(H.activityKindLabel('device-stop'), 'Stop device');
  assert.equal(H.activityKindLabel('device-restart'), 'Restart device');
  assert.equal(H.activityKindLabel('device-delete'), 'Delete device');
  assert.equal(H.activityKindLabel('device-wipe'), 'Wipe device');
  assert.equal(H.activityKindLabel('device-install-apk'), 'Install APK');
  assert.equal(H.activityKindLabel('device-push'), 'Push file');
  assert.equal(H.activityKindLabel('device-exec'), 'Run command');
  assert.equal(H.activityKindLabel('device-new-thing'), 'device new thing');
  assert.equal(H.activityKindLabel('toString'), 'toString');
  assert.equal(H.activityKindLabel(''), 'Unknown');
  assert.equal(H.activityKindLabel(null), 'Unknown');
});

test('activityDurationText says running until finishedAt, then counts seconds, minutes and hours', () => {
  const at = '2026-11-24T10:00:00Z';
  assert.equal(H.activityDurationText({ status: 'running', startedAt: at }), 'running');
  assert.equal(H.activityDurationText({ status: 'running', startedAt: at, finishedAt: '2026-11-24T10:00:05Z' }), 'running');
  assert.equal(H.activityDurationText({ status: 'success', startedAt: at, finishedAt: '2026-11-24T10:00:12Z', durationMs: 12000 }), '12 s');
  assert.equal(H.activityDurationText({ status: 'success', startedAt: at, finishedAt: '2026-11-24T10:01:05Z', durationMs: 65000 }), '1 m 05 s');
  assert.equal(H.activityDurationText({ status: 'error', startedAt: at, finishedAt: '2026-11-24T11:02:00Z', durationMs: 3720000 }), '1 h 02 m');
  assert.equal(H.activityDurationText({ status: 'success', startedAt: at, finishedAt: '2026-11-24T10:01:05Z' }), '1 m 05 s');
  assert.equal(H.activityDurationText({ status: 'success', startedAt: 'bad', finishedAt: '2026-11-24T10:01:05Z' }), 'unknown');
  assert.equal(H.activityDurationText({ status: 'success', startedAt: '2026-11-24T10:01:05Z', finishedAt: at }), 'unknown');
});

test('activityTimeText shows the clock today and the date on other days, in local time', () => {
  const at = new Date(2026, 10, 24, 9, 5, 7).toISOString();
  assert.equal(H.activityTimeText(at, new Date(2026, 10, 24, 18, 0, 0).getTime()), '09:05:07');
  assert.equal(H.activityTimeText(at, new Date(2026, 10, 25, 8, 0, 0).getTime()), '2026-11-24 09:05:07');
  assert.equal(H.activityTimeText('', 0), 'Unknown');
  assert.equal(H.activityTimeText('not a time', 0), 'Unknown');
});

test('activityStatusClass maps the four statuses to badge classes and anything else to plain badge', () => {
  assert.equal(H.activityStatusClass('running'), 'badge running');
  assert.equal(H.activityStatusClass('success'), 'badge success');
  assert.equal(H.activityStatusClass('error'), 'badge error');
  assert.equal(H.activityStatusClass('cancelled'), 'badge cancelled');
  assert.equal(H.activityStatusClass('weird'), 'badge');
  assert.equal(H.activityStatusClass(undefined), 'badge');
});

test('cancelButtonLabel reads Close only once the action is done', () => {
  assert.equal(H.cancelButtonLabel('idle'), 'Cancel');
  assert.equal(H.cancelButtonLabel('running'), 'Cancel');
  assert.equal(H.cancelButtonLabel('done'), 'Close');
  assert.equal(H.cancelButtonLabel('failed'), 'Cancel');
});

test('withTimeout passes a fast result through and clears its timer', async () => {
  // The 60 s limit would keep the process alive if the timer were not cleared.
  assert.equal(await H.withTimeout(Promise.resolve(42), 60000, 'late'), 42);
});

test('withTimeout passes a rejection through unchanged', async () => {
  await assert.rejects(H.withTimeout(Promise.reject(new Error('boom')), 60000, 'late'), { message: 'boom' });
});

test('withTimeout rejects with the message when the promise never settles', async () => {
  await assert.rejects(H.withTimeout(new Promise(() => {}), 20, 'The server did not answer.'), { message: 'The server did not answer.' });
});

test('validateAgentLease needs a whole number from 5 to 1440', () => {
  assert.equal(H.validateAgentLease('5'), '');
  assert.equal(H.validateAgentLease(' 1440 '), '');
  assert.equal(H.validateAgentLease('60'), '');
  assert.match(H.validateAgentLease('4'), /from 5 to 1440/);
  assert.match(H.validateAgentLease('1441'), /from 5 to 1440/);
  assert.match(H.validateAgentLease('1.5'), /from 5 to 1440/);
  assert.match(H.validateAgentLease('-5'), /from 5 to 1440/);
  assert.match(H.validateAgentLease(''), /from 5 to 1440/);
});

test('validateAgentTemplates allows up to 20 templates', () => {
  assert.equal(H.validateAgentTemplates([]), '');
  assert.equal(H.validateAgentTemplates(Array.from({ length: 20 }, (_, i) => 'd' + i)), '');
  assert.match(H.validateAgentTemplates(Array.from({ length: 21 }, (_, i) => 'd' + i)), /at most 20/);
  assert.equal(H.validateAgentTemplates(undefined), '');
});

test('validateAgentTokenName mirrors the server: 1 to 32 letters, digits, - or _', () => {
  assert.equal(H.validateAgentTokenName('claude'), '');
  assert.equal(H.validateAgentTokenName(' ci_bot-2 '), '');
  assert.equal(H.validateAgentTokenName('a'.repeat(32)), '');
  assert.match(H.validateAgentTokenName(''), /1 to 32/);
  assert.match(H.validateAgentTokenName('a'.repeat(33)), /1 to 32/);
  assert.match(H.validateAgentTokenName('has space'), /1 to 32/);
  assert.match(H.validateAgentTokenName('<b>'), /1 to 32/);
});

test('agentWarningText warns only when agents are on and no dashboard token is set', () => {
  const warn = 'No dashboard access token is set, so any program on this Mac, including an agent, can use the whole dashboard. Generate a token under Server Settings to keep agents inside the agent API.';
  assert.equal(H.agentWarningText(true, { enabled: false }), warn);
  assert.equal(H.agentWarningText(true, { enabled: true }), '');
  assert.equal(H.agentWarningText(false, { enabled: false }), '');
  assert.equal(H.agentWarningText(true, null), '');
});

test('agentConnectSnippets builds the Claude Code command, the mcpServers entry and the curl test', () => {
  const origin = 'https://mac.example:9001';
  const sn = H.agentConnectSnippets(origin, 'da_abc-DEF_123');
  assert.equal(sn.claude, 'claude mcp add droidyard --scope user -e DROIDYARD_TOKEN=da_abc-DEF_123 -e DROIDYARD_URL=https://mac.example:9001 -- /usr/local/bin/droidyard mcp');
  assert.deepEqual(JSON.parse(sn.json), {
    mcpServers: { droidyard: { command: '/usr/local/bin/droidyard', args: ['mcp'], env: { DROIDYARD_TOKEN: 'da_abc-DEF_123', DROIDYARD_URL: origin } } },
  });
  assert.equal(sn.curl, 'curl -s -H "Authorization: Bearer da_abc-DEF_123" https://mac.example:9001/api/agent/info');
});

test('agentConnectSnippets keeps the placeholder literal when no token is known', () => {
  const sn = H.agentConnectSnippets('http://127.0.0.1:9001', '<agent token>');
  assert.match(sn.claude, /DROIDYARD_TOKEN=<agent token> /);
  assert.equal(JSON.parse(sn.json).mcpServers.droidyard.env.DROIDYARD_TOKEN, '<agent token>');
  assert.match(sn.curl, /Authorization: Bearer <agent token>"/);
});

test('agentConnectSnippets quotes a value that would break the JSON', () => {
  const sn = H.agentConnectSnippets('http://h"x:9001', 'tok"en');
  assert.equal(JSON.parse(sn.json).mcpServers.droidyard.env.DROIDYARD_URL, 'http://h"x:9001');
  assert.equal(JSON.parse(sn.json).mcpServers.droidyard.env.DROIDYARD_TOKEN, 'tok"en');
});

test('agentTokenDetail says when a token was made and when it was last used', () => {
  const made = '2026-11-20T10:00:00Z';
  const never = H.agentTokenDetail({ name: 'a', createdAt: made, lastUsed: '' });
  assert.match(never, /^created /);
  assert.match(never, /not used yet$/);
  const used = H.agentTokenDetail({ name: 'a', createdAt: made, lastUsed: '2026-11-21T09:00:00Z' });
  assert.match(used, /^created .*, last used /);
  assert.doesNotMatch(used, /not used yet/);
});

test('agentTemplateChoices lists every device with its state, flags templates and keeps saved names that are gone', () => {
  const devices = [
    { name: 'pixel-b', state: 'running', tags: [] },
    { name: 'pixel-a', state: 'stopped', tags: ['Template'] },
    { name: '', state: 'stopped' },
    null,
  ];
  const rows = H.agentTemplateChoices(devices, ['pixel-a', 'gone-1']);
  assert.deepEqual(rows.map(r => r.name), ['gone-1', 'pixel-a', 'pixel-b']);
  assert.equal(rows[0].note, 'not found');
  assert.equal(rows[1].note, 'stopped, template');
  assert.equal(rows[2].note, 'running');
  assert.deepEqual(H.agentTemplateChoices(null, []), []);
});

test('agentTemplatesSummary names up to two devices and counts more', () => {
  assert.equal(H.agentTemplatesSummary([]), '');
  assert.equal(H.agentTemplatesSummary(['a']), 'a');
  assert.equal(H.agentTemplatesSummary(['a', 'b']), 'a, b');
  assert.equal(H.agentTemplatesSummary(['a', 'b', 'c']), '3 devices selected');
});

test('enrollProfileFormError needs a server name and a token, on add and on edit alike', () => {
  assert.deepEqual(H.enrollProfileFormError('Production', 'TESTTOKEN12345678'), { name: '', token: '' });
  assert.deepEqual(H.enrollProfileFormError(' Production ', ' TESTTOKEN12345678 '), { name: '', token: '' });
  assert.equal(H.enrollProfileFormError('', 'x').name, 'Enter a server name.');
  assert.equal(H.enrollProfileFormError('   ', 'x').name, 'Enter a server name.');
  assert.equal(H.enrollProfileFormError(null, undefined).name, 'Enter a server name.');
  // The token box shows the saved token on edit, so an empty box means it was removed: refused, as on add.
  assert.equal(H.enrollProfileFormError('Prod', '').token, 'Enter the token or the enrollment link.');
  assert.equal(H.enrollProfileFormError('Prod', '   ').token, 'Enter the token or the enrollment link.');
  assert.equal(H.enrollProfileFormError('Prod', null).token, 'Enter the token or the enrollment link.');
  assert.equal(H.enrollProfileFormError('x'.repeat(64), 't').name, '');
  assert.equal(H.enrollProfileFormError('\u00e9'.repeat(64), 't').name, '');
  assert.match(H.enrollProfileFormError('x'.repeat(65), 't').name, /64 characters or fewer/);
  assert.match(H.enrollProfileFormError('a\u0007b', 't').name, /control characters/);
  // Both problems are reported together.
  assert.deepEqual(H.enrollProfileFormError('', ''), { name: 'Enter a server name.', token: 'Enter the token or the enrollment link.' });
});

test('enrollTaskView shows the step while a task runs, and its label before the first step', () => {
  assert.deepEqual(H.enrollTaskView(null), { text: '', tone: '' });
  assert.deepEqual(H.enrollTaskView({ state: 'running', label: 'Enroll pixel-1 with Prod', step: 'Tapping Next' }),
    { text: 'Tapping Next', tone: '' });
  assert.deepEqual(H.enrollTaskView({ state: 'running', label: 'Enroll pixel-1 with Prod' }),
    { text: 'Enroll pixel-1 with Prod', tone: '' });
  assert.deepEqual(H.enrollTaskView({ state: 'queued', label: 'Enroll pixel-1 with Prod', step: '' }),
    { text: 'Enroll pixel-1 with Prod (queued)', tone: '' });
});

test('enrollTaskView: done is ok, a sign-in error is a warning, other errors are bad', () => {
  assert.deepEqual(H.enrollTaskView({ state: 'done', step: 'STEP_ENROLLMENT, status: SUCCESS' }),
    { text: 'Enrollment finished.', tone: 'ok' });
  const signIn = H.enrollTaskView({ state: 'error', error: 'this tenant needs a managed Google account sign-in; finish it on the device' });
  assert.equal(signIn.tone, 'warn');
  assert.equal(signIn.text, 'Sign-in needed. This tenant needs a managed Google account sign-in; finish it on the device');
  const other = H.enrollTaskView({ state: 'error', error: 'adb: device offline' });
  assert.deepEqual(other, { text: 'Enrollment failed. adb: device offline', tone: 'bad' });
  assert.deepEqual(H.enrollTaskView({ state: 'error', error: '' }),
    { text: 'Enrollment failed. No details were given.', tone: 'bad' });
});

test('enrollTaskView: a cancelled task is plain, and the sign-in text is matched exactly', () => {
  assert.deepEqual(H.enrollTaskView({ state: 'cancelled' }), { text: 'Enrollment cancelled.', tone: '' });
  // Only the server's sign-in sentence makes a warning; a similar error stays bad.
  assert.equal(H.enrollTaskView({ state: 'error', error: 'sign-in failed' }).tone, 'bad');
});

test('enrollTaskView: a work checklist that did not finish is a warning and keeps its text', () => {
  const detail = 'the work checklist did not finish: Accept and continue was not reached';
  assert.deepEqual(H.enrollTaskView({ state: 'error', error: detail }),
    { text: 'Enrollment failed. ' + detail, tone: 'warn' });
  // A similar error without the phrase stays bad.
  assert.equal(H.enrollTaskView({ state: 'error', error: 'the checklist failed' }).tone, 'bad');
});

// ? help tips: one shared popover beside the button (Tart Oven's mechanism), not a hint under the field.
test('every ? help tip is a button with its text in data-help or data-help-src', () => {
  const tips = html.match(/<button[^>]*class="help-tip[^"]*"[^>]*>/g) || [];
  assert.ok(tips.length >= 5, 'the ? help tips are missing');
  for (const tag of tips) {
    assert.match(tag, / data-help="[^"]+"| data-help-src="[^"]+"/, tag);
    assert.match(tag, /aria-label="[^"]+"/, tag);
    assert.match(tag, /aria-expanded="false"/, tag);
    assert.doesNotMatch(tag, /aria-controls=/, tag);
  }
});

test('the old hidden hint paragraphs and their toggles are gone', () => {
  assert.doesNotMatch(html, /id="[A-Za-z]+Tip"/);
  assert.doesNotMatch(html, /aria-controls="[A-Za-z]+Tip"/);
  assert.doesNotMatch(html, /aria-describedby="[A-Za-z]+Tip"/);
  assert.doesNotMatch(html, /HelpBtn'\)\.addEventListener/);
  assert.doesNotMatch(html, /Tip'\)\.classList/);
});

test('#helpPopover is in the page once, after the script', () => {
  assert.equal(html.split('id="helpPopover"').length - 1, 1);
  assert.match(html, /<div id="helpPopover" class="popover hidden" role="dialog" aria-label="Help"><\/div>\n<\/body>/);
  assert.ok(html.indexOf('id="helpPopover"') > html.indexOf('</script>'));
});

test('every data-help-src names a template that exists in the page', () => {
  const names = [...html.matchAll(/data-help-src="([^"]+)"/g)].map(m => m[1]);
  for (const name of names) assert.match(html, new RegExp('<template id="' + name + '">'), name);
});

test('the help popover fills from a template clone or plain text, never innerHTML', () => {
  const start = html.indexOf('function openHelp(btn) {');
  const end = html.indexOf('\n}\n', start);
  assert.ok(start > 0 && end > start, 'openHelp is missing');
  const body = html.slice(start, end);
  assert.doesNotMatch(body, /innerHTML/);
  assert.match(body, /pop\.replaceChildren\(tpl\.content\.cloneNode\(true\)\)/);
  assert.match(body, /pop\.textContent = btn\.dataset\.help \|\| ''/);
});

test('Esc closes the open tip first; a click outside, a scroll or a resize closes it', () => {
  assert.match(html, /document\.addEventListener\('keydown', e => \{\n  if \(e\.key === 'Escape' && helpOwner\) \{ closeHelp\(\); e\.stopPropagation\(\); \}\n\}, true\);/);
  assert.match(html, /else if \(!e\.target\.closest\('#helpPopover'\)\) \{\n    closeHelp\(\);/);
  assert.match(html, /document\.addEventListener\('scroll', closeHelp, true\);/);
  assert.match(html, /window\.addEventListener\('resize', closeHelp\);/);
});

test('the create form reset closes an open tip, so it cannot stay on screen', () => {
  assert.match(html, /closeHelp\(\);\n  \$\('cloneRandSerial'\)\.checked = true;/);
});

test('autoEnrollPart sends the profile id, and nothing for None', () => {
  assert.deepEqual(H.autoEnrollPart('pm1'), { autoEnroll: 'pm1' });
  assert.deepEqual(H.autoEnrollPart(''), {});
  assert.deepEqual(H.autoEnrollPart(undefined), {});
  assert.deepEqual(H.autoEnrollPart(null), {});
});

test('batchBody adds autoEnroll only when a profile is chosen, in clone and create', () => {
  const clone = { source: 'pix', nameTemplate: 'c-$AUTONUM', count: '2', randomSerial: true };
  assert.deepEqual(H.batchBody('clone', { ...clone, autoEnroll: 'pm1' }),
    { mode: 'clone', source: 'pix', randomSerial: true, nameTemplate: 'c-$AUTONUM', count: 2, autoEnroll: 'pm1' });
  assert.equal(Object.prototype.hasOwnProperty.call(H.batchBody('clone', { ...clone, autoEnroll: '' }), 'autoEnroll'), false);
  assert.equal(Object.prototype.hasOwnProperty.call(H.batchBody('clone', clone), 'autoEnroll'), false);
  const create = { image: 'img', profile: 'pixel_6', ramMB: '2048', diskGB: '6', nameTemplate: '', count: '1' };
  assert.deepEqual(H.batchBody('create', { ...create, autoEnroll: 'pm1' }),
    { mode: 'create', image: 'img', profile: 'pixel_6', ramMB: 2048, diskGB: 6, nameTemplate: '', count: 1, autoEnroll: 'pm1' });
  assert.equal(Object.prototype.hasOwnProperty.call(H.batchBody('create', { ...create, autoEnroll: null }), 'autoEnroll'), false);
});

test('autoEnrollAllowed is true only for a Google Play image', () => {
  assert.equal(H.autoEnrollAllowed(img), false);
  assert.equal(H.autoEnrollAllowed('system-images;android-35;google_apis_playstore;arm64-v8a'), true);
  assert.equal(H.autoEnrollAllowed('system-images;android-35;google_apis_playstore_ps16k;arm64-v8a'), true);
  assert.equal(H.autoEnrollAllowed('system-images;android-35;google_apis;arm64-v8a'), false);
  assert.equal(H.autoEnrollAllowed(''), false);
  assert.equal(H.autoEnrollAllowed(undefined), false);
  assert.equal(H.autoEnrollAllowed('not an image id playstore'), false);
});

test('Timer and Last run: time left, age, and sort order with no value last', () => {
  const now = Date.parse('2026-11-27T12:00:00Z');
  assert.equal(H.fmtRemaining('2026-11-27T12:01:05Z', now), '1m 5s');
  assert.equal(H.fmtRemaining('2026-11-27T13:02:03Z', now), '1h 2m 3s');
  assert.equal(H.fmtRemaining('2026-11-27T11:59:00Z', now), 'expiring…');
  assert.equal(H.fmtRemaining('', now), '-');
  assert.equal(H.fmtRemaining('0001-01-01T00:00:00Z', now), '-');
  assert.equal(H.fmtAgo(undefined, now), 'never');
  assert.equal(H.fmtAgo('0001-01-01T00:00:00Z', now), 'never');
  assert.equal(H.fmtAgo('2026-11-27T11:59:30Z', now), '30s ago');
  assert.equal(H.fmtAgo('2026-11-27T11:30:00Z', now), '30m ago');
  assert.equal(H.fmtAgo('2026-11-27T09:00:00Z', now), '3h ago');
  assert.equal(H.fmtAgo('2026-11-24T12:00:00Z', now), '3d ago');
  assert.equal(H.fmtAgo('2026-11-27T12:05:00Z', now), '0s ago', 'a time in the future reads as now');
  assert.equal(H.fmtDateTime(undefined), '-');
  const stops = H.stopTimes({ active: [{ device: 'b', stopAt: '2026-11-27T12:10:00Z' }, { device: 'c', stopAt: 'junk' }] });
  assert.deepEqual([...stops.keys()], ['b'], 'an entry without a valid stop time is skipped');
  assert.equal(H.stopTimes(null).size, 0);
  const devices = [
    { name: 'a', lastRun: '2026-11-27T10:00:00Z' },
    { name: 'b' },
    { name: 'c', lastRun: '2026-11-27T11:00:00Z' },
  ];
  assert.deepEqual(H.sortDevices(devices, 'lastRun', 'asc').map(d => d.name), ['a', 'c', 'b'], 'an absent last run sorts last');
  assert.deepEqual(H.sortDevices(devices, 'lastRun', 'desc').map(d => d.name), ['c', 'a', 'b'], 'an absent last run still sorts last in desc');
  const late = H.stopTimes({ active: [{ device: 'a', stopAt: '2026-11-27T12:30:00Z' }, { device: 'c', stopAt: '2026-11-27T12:10:00Z' }] });
  assert.deepEqual(H.sortDevices(devices, 'timer', 'asc', late).map(d => d.name), ['c', 'a', 'b'], 'earliest stop first, no stop last');
  assert.deepEqual(H.sortDevices(devices, 'timer', 'desc', late).map(d => d.name), ['a', 'c', 'b'], 'latest stop first in desc, no stop last');
});

test('pageTitle puts the trimmed server label before the app name', () => {
  assert.equal(H.pageTitle('My server'), 'My server \u2014 DroidYard');
  assert.equal(H.pageTitle('  My server  '), 'My server \u2014 DroidYard');
  assert.equal(H.pageTitle(''), 'DroidYard');
  assert.equal(H.pageTitle('   '), 'DroidYard');
  assert.equal(H.pageTitle(null), 'DroidYard');
  assert.equal(H.pageTitle(undefined), 'DroidYard');
});
