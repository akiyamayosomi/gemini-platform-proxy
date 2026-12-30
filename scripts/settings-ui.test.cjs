const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { webcrypto } = require('node:crypto');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const readAsset = name => fs.readFileSync(path.join(assetsDir, name), 'utf8');

function makeEl(id = '') {
  const classes = new Set();
  const attrs = {};
  const listeners = {};
  return {
    id,
    value: '',
    checked: false,
    disabled: false,
    textContent: '',
    innerHTML: '',
    dataset: {},
    style: {},
    classList: {
      contains: c => classes.has(c),
      add: (...cs) => cs.forEach(c => classes.add(c)),
      remove: (...cs) => cs.forEach(c => classes.delete(c)),
      toggle(c, force) {
        if (force === undefined) {
          if (classes.has(c)) classes.delete(c);
          else classes.add(c);
        } else if (force) classes.add(c);
        else classes.delete(c);
      },
    },
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return attrs[k]; },
    removeAttribute(k) { delete attrs[k]; },
    hasAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k); },
    addEventListener(type, fn) { listeners[type] = fn; },
    dispatch(type, ev = {}) { if (listeners[type]) listeners[type](ev); },
    querySelector() { return null; },
    querySelectorAll() { return []; },
    scrollIntoView() {},
  };
}

test('admin.js syncRuntimeModeUI, zero-flicker go() without entering/leaving transform classes, and Ctrl+S unified save shortcut', async () => {
  const elements = new Map();
  const getEl = sel => {
    const id = sel.startsWith('#') ? sel.slice(1) : sel;
    if (!elements.has(id)) elements.set(id, makeEl(id));
    return elements.get(id);
  };

  const canonicalPages = ['overview', 'personal', 'public', 'engine', 'nodes', 'models', 'diagnostics', 'system'];
  const navButtons = canonicalPages.map(p => {
    const b = makeEl('nav_' + p);
    b.dataset = { page: p };
    return b;
  });
  const sections = canonicalPages.map(p => getEl('page-' + p));

  const docListeners = {};
  const switchedTabs = [];
  const loadedPages = [];
  const savedPages = [];

  const document = {
    title: '',
    getElementById: getEl,
    querySelector: sel => {
      if (sel === 'dialog[open]') return null;
      if (sel.startsWith('#')) return getEl(sel.slice(1));
      if (sel === '.main-content') return getEl('mainScroller');
      return null;
    },
    querySelectorAll: sel => {
      if (sel === 'nav button[data-page]') return navButtons;
      if (sel === 'main section') return sections;
      return [];
    },
    addEventListener(type, fn) { docListeners[type] = fn; },
  };

  const ctx = vm.createContext({
    document,
    window: { addEventListener() {} },
    $: sel => document.querySelector(sel),
    $$: sel => document.querySelectorAll(sel),
    requestAnimationFrame: fn => fn(),
    setTimeout: fn => { fn(); return 1; },
    clearTimeout() {},
    AdminDirty: {
      _handlers: { engine: {}, personal: {} },
      isDirty: () => false,
      anyDirty: () => false,
      clear() {},
      syncBar() {},
      save: async (page) => { savedPages.push(page); return true; },
    },
    API: { checkAuth: async () => ({ authenticated: false }) },
    loadOverview: () => loadedPages.push('overview'),
    loadPersonalCenter: () => loadedPages.push('personal'),
    loadPublicService: () => loadedPages.push('public'),
    loadEngineCenter: () => loadedPages.push('engine'),
    loadNodes: () => loadedPages.push('nodes'),
    loadModels: () => loadedPages.push('models'),
    loadDiagnosticsCenter: () => loadedPages.push('diagnostics'),
    loadSystemCenter: () => loadedPages.push('system'),
    switchPersonalTab: tab => switchedTabs.push(['personal', tab]),
    switchPublicTab: tab => switchedTabs.push(['public', tab]),
    switchEngineTab: tab => switchedTabs.push(['engine', tab]),
    switchNodesTab: tab => switchedTabs.push(['nodes', tab]),
    switchModelsTab: tab => switchedTabs.push(['models', tab]),
    switchDiagnosticsTab: tab => switchedTabs.push(['diagnostics', tab]),
    switchSystemTab: tab => switchedTabs.push(['system', tab]),
  });

  vm.runInContext(readAsset('admin.js'), ctx);

  // 1. Verify all 4 runtime modes
  ctx.syncRuntimeModeUI({ personal_gateway_enabled: true, public_service_enabled: true, status_page_enabled: true, version: '3.0.0' });
  assert.equal(getEl('sidebarModeBadge').dataset.mode, 'dual');
  assert.equal(getEl('sidebarModeLabel').textContent, '个人服务 + 公共服务');

  ctx.syncRuntimeModeUI({ personal_gateway_enabled: true, public_service_enabled: false });
  assert.equal(getEl('sidebarModeBadge').dataset.mode, 'personal');
  assert.equal(getEl('sidebarModeLabel').textContent, '个人服务');

  ctx.syncRuntimeModeUI({ personal_gateway_enabled: false, public_service_enabled: true });
  assert.equal(getEl('sidebarModeBadge').dataset.mode, 'arena');

  ctx.syncRuntimeModeUI({ personal_gateway_enabled: false, public_service_enabled: false });
  assert.equal(getEl('sidebarModeBadge').dataset.mode, 'standby');

  // 2. Verify all 7 legacy route aliases map to canonical sections with updated de-raced title
  const expectedAliases = [
    ['keys', 'personal', 'keys', '个人服务 · Gemini Platform Proxy'],
    ['express', 'personal', 'accounts', '个人服务 · Gemini Platform Proxy'],
    ['fingerprint', 'engine', 'headers', '转发与超时 · Gemini Platform Proxy'],
    ['httplog', 'diagnostics', 'http', '日志与诊断 · Gemini Platform Proxy'],
    ['logs', 'diagnostics', 'runtime', '日志与诊断 · Gemini Platform Proxy'],
    ['appearance', 'system', 'appearance', '外观与安全 · Gemini Platform Proxy'],
    ['settings', 'system', 'security', '外观与安全 · Gemini Platform Proxy'],
  ];

  for (const [legacy, expectedPage, expectedTab, expectedTitle] of expectedAliases) {
    ctx.go(legacy, false);
    assert.equal(vm.runInContext('curPage', ctx), expectedPage);
    assert.equal(document.title, expectedTitle);
    assert.deepEqual(switchedTabs.at(-1), [expectedPage, expectedTab]);
    const targetSec = getEl('page-' + expectedPage);
    assert.equal(targetSec.classList.contains('hidden'), false);
    assert.equal(targetSec.classList.contains('entering'), false, 'must not apply entering class that triggers backdrop blur flicker');
    assert.equal(targetSec.classList.contains('leaving'), false, 'must not apply leaving class');
  }

  // 3. Verify Ctrl+S triggers AdminDirty.save(curPage) when #app is visible
  getEl('app').classList.remove('hidden');
  ctx.go('engine', true);
  let prevented = false;
  docListeners.keydown({ ctrlKey: true, key: 's', preventDefault() { prevented = true; } });
  assert.equal(prevented, true);
  assert.deepEqual(savedPages, ['engine']);

  // 4. Verify clicking #sidebarSaveBtn / #sidebarDiscardBtn delegates to AdminDirty.save / AdminDirty.discard
  const discardedPages = [];
  ctx.AdminDirty.discard = async (p) => { discardedPages.push(p); };
  const saveBtnEl = getEl('sidebarSaveBtn');
  saveBtnEl.closest = (sel) => (sel.includes('#sidebarSaveBtn') ? saveBtnEl : null);
  docListeners.click({ target: saveBtnEl });
  assert.deepEqual(savedPages, ['engine', 'engine']);

  const discardBtnEl = getEl('sidebarDiscardBtn');
  discardBtnEl.closest = (sel) => (sel.includes('#sidebarDiscardBtn') ? discardBtnEl : null);
  docListeners.click({ target: discardBtnEl });
  assert.deepEqual(discardedPages, ['engine']);
});

test('AdminDirty in utils.js drives unified sidebar-bottom #sidebarSaveBar, #sidebarDirtyHint, #sidebarSaveBtn, #sidebarDiscardBtn, and #mobileDirtyDot', async () => {
  const elements = new Map();
  const getEl = id => {
    const cleanId = String(id).replace(/^#/, '');
    if (!elements.has(cleanId)) elements.set(cleanId, makeEl(cleanId));
    return elements.get(cleanId);
  };
  getEl('mobileDirtyDot').classList.add('hidden');

  const ctx = vm.createContext({
    curPage: 'overview',
    curNodesTab: 'pool',
    curDiagnosticsTab: 'runtime',
    window: { hasUnsavedEngine: false, hasUnsavedSubscriptions: false, hasUnsavedNodePolicy: false, hasUnsavedDiagnostics: false },
    document: {
      getElementById: getEl,
      querySelector: getEl,
      querySelectorAll: () => [],
    },
  });
  vm.runInContext(readAsset('utils.js'), ctx);
  const adminDirty = vm.runInContext('AdminDirty', ctx);

  let engineSaves = 0;
  let engineDiscards = 0;
  adminDirty.register('engine', {
    isDirty: () => ctx.window.hasUnsavedEngine,
    clear: () => { ctx.window.hasUnsavedEngine = false; },
    save: async () => { engineSaves++; ctx.window.hasUnsavedEngine = false; return true; },
    discard: async () => { engineDiscards++; },
    label: '转发与超时有未保存更改',
  });

  // 1. Read-only views (overview, nodes:pool, diagnostics:runtime) when clean -> disabled & .is-readonly
  adminDirty.syncBar();
  assert.equal(getEl('sidebarSaveBar').classList.contains('is-readonly'), true);
  assert.equal(getEl('sidebarSaveBtn').disabled, true);
  assert.equal(getEl('sidebarDiscardBtn').disabled, true);
  assert.equal(getEl('mobileDirtyDot').classList.contains('hidden'), true);

  ctx.curPage = 'nodes';
  ctx.curNodesTab = 'pool';
  adminDirty.syncBar();
  assert.equal(getEl('sidebarSaveBtn').disabled, true);

  ctx.curNodesTab = 'policy';
  adminDirty.syncBar();
  assert.equal(getEl('sidebarSaveBar').classList.contains('is-readonly'), false);
  assert.equal(getEl('sidebarSaveBtn').disabled, false, 'editable sub-tab enables save button');
  assert.equal(getEl('sidebarDiscardBtn').disabled, true, 'clean state keeps discard button disabled');

  // 2. Editable page with unsaved changes -> lights up .is-dirty, shows specific page hint, enables discard & mobile dot
  ctx.curPage = 'engine';
  ctx.window.hasUnsavedEngine = true;
  adminDirty.syncBar();
  assert.equal(getEl('sidebarSaveBar').classList.contains('is-dirty'), true);
  assert.equal(getEl('sidebarDirtyHint').classList.contains('is-dirty'), true);
  assert.equal(getEl('sidebarDirtyText').textContent, '转发与超时有未保存更改');
  assert.equal(getEl('sidebarSaveBtn').disabled, false);
  assert.equal(getEl('sidebarDiscardBtn').disabled, false);
  assert.equal(getEl('mobileDirtyDot').classList.contains('hidden'), false);

  await adminDirty.save('engine');
  assert.equal(engineSaves, 1);
  assert.equal(getEl('sidebarSaveBar').classList.contains('is-dirty'), false);
  assert.equal(getEl('sidebarDiscardBtn').disabled, true);
  assert.equal(getEl('mobileDirtyDot').classList.contains('hidden'), true);

  ctx.window.hasUnsavedEngine = true;
  await adminDirty.discard('engine');
  assert.equal(engineDiscards, 1);
  assert.equal(ctx.window.hasUnsavedEngine, false);
});

test('all active settings + personal_send_priority_headers + failure_diagnostic_retention_days + admin_path hot-reload save cleanly without retired keys', async () => {
  const savedPayloads = [];
  const redirectedTo = [];
  const confirms = [];
  const toasts = [];
  const elements = new Map();
  const getEl = sel => {
    const id = String(sel).replace(/^#/, '');
    if (!elements.has(id)) elements.set(id, makeEl(id));
    return elements.get(id);
  };

  const fullSettings = {
    personal_gateway_enabled: true,
    personal_send_priority_headers: true,
    max_concurrent: 96,
    request_total_timeout_seconds: 1200,
    max_request_mb: 48,
    max_spill_mb: 1536,
    batch_test_concurrency: 24,
    batch_test_connect_timeout_seconds: 6,
    batch_test_timeout_seconds: 18,
    health_disable_threshold: 2,
    force_node_ipv6: true,
    host_ipv6_interface: 'eth0',
    host_ipv6_address: '2001:db8::99',
    history_retention_days: 120,
    runtime_log_retention_days: 14,
    http_log_enabled: true,
    http_log_include_probe: true,
    http_log_redact_sensitive: false,
    http_log_retention_days: 14,
    failure_diagnostic_retention_days: 5,
    failure_diagnostic_max_kb: 96,
    http_log_body_cap_kb: 128,
    debug_mode: true,
    admin_api_log_enabled: true,
    timezone: 'Asia/Tokyo',
    timezone_label: 'UTC+9',
    admin_path: 'AbCdEfGh12345678',
  };

  const ctx = vm.createContext({
    $: getEl,
    document: {
      hidden: false,
      getElementById: getEl,
      querySelector: getEl,
      querySelectorAll: () => [],
      addEventListener() {},
    },
    window: {
      location: {
        origin: 'https://console.example.test',
        pathname: '/AbCdEfGh12345678/',
        assign: url => redirectedTo.push(url),
      },
      addEventListener() {},
    },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    crypto: webcrypto,
    Uint8Array,
    Set,
    esc: String,
    toast(msg, type) { toasts.push({ msg, type }); },
    showConfirm(opts, onOk) { confirms.push(opts); return onOk && onOk(); },
    AdminDirty: { register() {}, syncBar() {} },
    API: {
      settings: {
        get: async () => ({ settings: fullSettings }),
        put: async (v) => { savedPayloads.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
      },
      express: {
        getSettings: async () => ({
          winner_timeout_seconds: 240,
          stream_heartbeat_seconds: 5,
          exit_cooldown_seconds: 30,
          settings: {
            enabled: true,
            locations: ['global'],
            retry_interval_seconds: 3,
            switch_after_429: 8,
            attempt_wait_timeout_seconds: 30,
            stream_idle_timeout_seconds: 20,
            response_idle_timeout_seconds: 300,
            upstream_header_mode: 'deepseek',
          },
        }),
        putSettings: async (v) => { savedPayloads.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
        getAccounts: async () => ({ mode: 'proxy', accounts: [] }),
      },
      keys: { list: async () => ({ keys: [] }) },
    },
  });
  ctx.window.window = ctx.window;

  vm.runInContext(readAsset('page-personal.js'), ctx);
  vm.runInContext(readAsset('page-engine.js'), ctx);
  vm.runInContext(readAsset('page-nodes-ui.js'), ctx);
  vm.runInContext(readAsset('page-diagnostics.js'), ctx);
  vm.runInContext(readAsset('page-system.js'), ctx);

  await ctx.loadPersonalCenter();
  assert.equal(await ctx.savePersonalAccessSettings(), true);

  await ctx.loadEngineCenter();
  assert.equal(await ctx.saveEngineLimitsSettings(), true);
  assert.equal(await ctx.saveEngineRaceSettings(), true);

  await ctx.loadNodePolicySettings(true);
  assert.equal(await ctx.saveNodePolicySettings(), true);

  await ctx.loadDiagnosticsRetention();
  assert.equal(getEl('set_runtime_log_retention_days').value, 14);
  assert.equal(getEl('set_failure_diagnostic_retention_days').value, 5);
  assert.equal(getEl('set_failure_diagnostic_max_kb').value, 96);
  assert.equal(getEl('set_http_log_include_probe').checked, true);
  assert.equal(getEl('set_http_log_redact_sensitive').checked, false);

  getEl('set_failure_diagnostic_retention_days').value = '0';
  assert.equal(await ctx.saveDiagnosticsRetention(), false, 'failure_diagnostic_retention_days < 1 must be rejected');
  getEl('set_failure_diagnostic_retention_days').value = '7';

  getEl('set_runtime_log_retention_days').value = '366';
  assert.equal(await ctx.saveDiagnosticsRetention(), false, 'runtime_log_retention_days > 365 must be rejected');
  getEl('set_runtime_log_retention_days').value = '10';

  getEl('set_failure_diagnostic_max_kb').value = '10';
  assert.equal(await ctx.saveDiagnosticsRetention(), false, 'failure_diagnostic_max_kb in 1..15 must be rejected');
  getEl('set_failure_diagnostic_max_kb').value = '128';
  assert.equal(await ctx.saveDiagnosticsRetention(), true);

  const mergedSaved = Object.assign({}, ...savedPayloads);
  const activeKeys = [
    'personal_gateway_enabled', 'personal_send_priority_headers',
    'max_concurrent', 'request_total_timeout_seconds', 'max_request_mb', 'max_spill_mb',
    'stream_heartbeat_seconds', 'exit_cooldown_seconds', 'winner_timeout_seconds',
    'batch_test_concurrency', 'batch_test_connect_timeout_seconds', 'batch_test_timeout_seconds',
    'health_disable_threshold', 'force_node_ipv6', 'host_ipv6_interface', 'host_ipv6_address',
    'history_retention_days', 'runtime_log_retention_days', 'http_log_enabled',
    'http_log_include_probe', 'http_log_redact_sensitive', 'http_log_retention_days',
    'http_log_body_cap_kb', 'failure_diagnostic_retention_days', 'failure_diagnostic_max_kb',
    'debug_mode', 'admin_api_log_enabled',
  ];
  for (const key of activeKeys) {
    assert.ok(Object.prototype.hasOwnProperty.call(mergedSaved, key), `setting key ${key} must be loadable and savable`);
  }
  for (const retiredKey of [
    'aggregate_stream',
    'openai_sse_heartbeat_seconds',
    'max_n',
    'carbon_attempt_wait_timeout_seconds',
    'health_selfheal_enabled',
    'health_selfheal_interval_minutes',
  ]) {
    assert.equal(Object.prototype.hasOwnProperty.call(mergedSaved, retiredKey), false, `retired key ${retiredKey} must not be saved`);
  }
  assert.equal(mergedSaved.personal_send_priority_headers, true);
  assert.equal(mergedSaved.runtime_log_retention_days, 10);
  assert.equal(mergedSaved.failure_diagnostic_retention_days, 7);
  assert.equal(mergedSaved.failure_diagnostic_max_kb, 128);
  assert.equal(mergedSaved.http_log_include_probe, true);
  assert.equal(mergedSaved.http_log_redact_sensitive, false);
  assert.equal(mergedSaved.stream_heartbeat_seconds, 5);
  assert.equal(mergedSaved.exit_cooldown_seconds, 30);
  assert.equal(mergedSaved.winner_timeout_seconds, 240);
  assert.equal(mergedSaved.host_ipv6_address, '2001:db8::99');
  assert.equal(mergedSaved.http_log_body_cap_kb, 128);

  // Verify system.security admin_path generation, validation, confirmation, and hot redirect
  await ctx.loadSystemSecurity();
  assert.equal(getEl('sysAdminPath').value, 'AbCdEfGh12345678');
  assert.equal(getEl('sysAdminPathPreview').textContent, 'https://console.example.test/AbCdEfGh12345678/');

  getEl('sysAdminPath').value = 'too-short';
  assert.equal(await ctx.saveAdminPath(), false);
  assert.equal(redirectedTo.length, 0);

  const generatedPath = ctx.generateRandomAdminPath();
  assert.match(generatedPath, /^[A-Za-z0-9]{16}$/);
  assert.equal(await ctx.saveAdminPath(), true);
  assert.equal(confirms.length, 1);
  assert.equal(savedPayloads.at(-1).admin_path, generatedPath);
  assert.deepEqual(redirectedTo, ['/' + generatedPath + '/']);
});

test('static hygiene gate: 0 CSS !important, unified 3-end glass, sidebar-bottom save bar, static mode pill, 16MB hint, Xray/V2Ray copy, and accessible form labels', () => {
  const assetFiles = fs.readdirSync(assetsDir);
  const cssFiles = assetFiles.filter(f => f.endsWith('.css'));
  assert.ok(cssFiles.length >= 6);
  for (const cssFile of cssFiles) {
    const content = readAsset(cssFile);
    assert.equal(content.includes('!important'), false, `${cssFile} must contain 0 !important declarations`);
  }
  const adminModernCss = readAsset('admin-modern.css');
  assert.equal(adminModernCss.includes('--surface-card:'), false, 'hardcoded --surface-card must be removed from admin-modern.css');
  assert.equal(adminModernCss.includes('--surface-elevated:'), false, 'hardcoded --surface-elevated must be removed from admin-modern.css');
  assert.equal(adminModernCss.includes('.mode-pill-btn'), false, 'interactive .mode-pill-btn hover style must be removed');
  const baseCss = readAsset('base.css');
  assert.ok(baseCss.includes('--base-font-size: 14px;'));
  assert.ok(baseCss.includes('--veil-alpha: 0.67;'));
  assert.ok(baseCss.includes('--card-alpha: 0.67;'));
  assert.ok(baseCss.includes('--glass-blur: 0px;'));
  assert.ok(baseCss.includes('--radius: 16px;'));
  assert.ok(baseCss.includes('--bg-zoom: 1;'));
  assert.ok(baseCss.includes('--bg-offset-x: 0%;'));
  assert.ok(baseCss.includes('--bg-offset-y: 0%;'));
  assert.ok(baseCss.includes('--bg-size: cover;'));
  assert.ok(baseCss.includes('--bg-pos-x: 50%;'));
  assert.ok(baseCss.includes('--bg-pos-y: 50%;'));
  const componentsCss = readAsset('components.css');
  assert.ok(componentsCss.includes('var(--bg-brightness, 1)'));
  assert.ok(componentsCss.includes('var(--bg-saturate, 1)'));
  assert.ok(componentsCss.includes('var(--bg-blur, 0px)'));
  assert.ok(componentsCss.includes('var(--bg-pos-x, 50%) var(--bg-pos-y, 50%) / var(--bg-size, cover)'));
  assert.ok(componentsCss.includes('transform-origin: var(--bg-pos-x, 50%) var(--bg-pos-y, 50%)'));
  assert.ok(componentsCss.includes('translate3d(var(--bg-offset-x, 0%), var(--bg-offset-y, 0%), 0) scale(var(--bg-scale, 1))'));
  assert.ok(adminModernCss.includes('calc(var(--radius, 18px) * 0.72)'));
  assert.ok(adminModernCss.includes('blur(var(--glass-blur, 14px))'));
  assert.ok(adminModernCss.includes('justify-content: flex-start;'));
  assert.ok(adminModernCss.includes('padding-top: 4px;'));

  for (const retiredFile of ['page-keys.js', 'page-express.js', 'page-settings.js']) {
    assert.equal(assetFiles.includes(retiredFile), false, `retired file ${retiredFile} must be removed`);
  }
  for (const textAsset of assetFiles.filter(f => /\.(html|js|css)$/.test(f))) {
    const raw = readAsset(textAsset);
    for (const retiredTerm of ['个人直连', '入口设置', '访问密钥', '私人项目池', '访客', '傻瓜', '本地拦截']) {
      assert.equal(raw.includes(retiredTerm), false, `${textAsset} must not contain retired/forbidden term ${retiredTerm}`);
    }
  }
  const credBuilderHtml = readAsset('credential-builder.html');
  const credBuilderJs = readAsset('credential-builder.js');
  assert.equal(credBuilderHtml.includes('takeover-mode'), false, 'credential-builder.html must not expose takeover-mode');
  assert.equal(credBuilderJs.includes('takeover-mode'), false, 'credential-builder.js must not expose takeover-mode');
  const adminHtml = readAsset('admin.html');
  assert.equal(adminHtml.includes('main-glass-bg'), false, 'opaque main-glass-bg overlay must be removed');
  assert.equal(adminHtml.includes('id="unsavedBar"'), false, 'floating bottom unsavedBar must be removed');
  assert.equal(adminHtml.includes('class="page-save-bar'), false, 'top-right .page-save-bar must be removed from all page headers');
  assert.equal(adminHtml.includes('id="ovLobbyWrap"'), false, 'retired #ovLobbyWrap must be removed');
  assert.ok(adminHtml.includes('<div class="mode-pill" id="sidebarModeBadge" data-mode="personal">'), '#sidebarModeBadge must be a static <div> without onclick/title');
  assert.ok(adminHtml.includes('id="sidebarSaveBar"'));
  assert.ok(adminHtml.includes('id="sidebarDirtyHint"'));
  assert.ok(adminHtml.includes('id="sidebarSaveBtn"'));
  assert.ok(adminHtml.includes('id="sidebarDiscardBtn"'));
  assert.equal(adminHtml.slice(adminHtml.indexOf('id="adminSidebar"'), adminHtml.indexOf('</aside>')).includes('showChangePasswordModal'), false, 'sidebar footer must not contain change-password button');
  assert.ok(adminHtml.includes('最大 16MB'));
  assert.ok(adminHtml.includes('Xray / V2Ray JSON 配置'));
  assert.equal(adminHtml.includes('sing-box JSON 配置'), false);
  assert.equal(adminHtml.includes('set_aggregate_stream'), false);
  assert.ok(adminHtml.includes('set_personal_send_priority_headers'));
  assert.ok(adminHtml.includes('id="set_personal_outbound_mode"'));
  assert.ok(adminHtml.includes('id="set_personal_project_rotation"'));
  assert.ok(adminHtml.includes('set_failure_diagnostic_retention_days'));
  assert.ok(adminHtml.includes('set_runtime_log_retention_days'));
  assert.ok(adminHtml.includes('set_failure_diagnostic_max_kb'));
  assert.ok(adminHtml.includes('set_http_log_include_probe'));
  assert.ok(adminHtml.includes('set_http_log_redact_sensitive'));
  assert.ok(adminHtml.includes('id="btnPruneOversizedDiagnostics"'));
  assert.ok(adminHtml.includes('<option value="express">AI 上游请求 (express)</option>'));
  assert.ok(adminHtml.includes('data-stab="security" role="tab" aria-selected="false" onclick="switchSystemTab(\'security\')">常规与安全</button>'));
  assert.ok(adminHtml.includes('id="systemTimezoneForm"'));
  assert.ok(adminHtml.includes('id="sysTimezonePreset"'));
  assert.ok(adminHtml.includes('id="sysTimezoneCustom"'));
  assert.ok(adminHtml.includes('id="btnSaveSystemTimezone"'));

  // 确认「日志与诊断 → 保留与采集」中没有任何当前时区提示或跳转按钮
  const diagRetStart = adminHtml.indexOf('id="diagTabRetention"');
  const diagRetEnd = adminHtml.indexOf('id="diagTabTrace"');
  const diagRetHtml = adminHtml.slice(diagRetStart, diagRetEnd);
  assert.equal(diagRetHtml.includes('switchSystemTab'), false, 'diagTabRetention must not contain timezone jump button');
  assert.equal(diagRetHtml.includes('当前生效时区'), false, 'diagTabRetention must not show current timezone banner');
  assert.equal(diagRetHtml.includes('data-app-tz'), false, 'diagTabRetention must not embed timezone summary badges');
  assert.ok(adminHtml.includes('id="sliderCardRadius" class="admin-range" min="0" max="32" step="1"'));
  assert.ok(adminHtml.includes('id="inputCardRadius"'));
  assert.ok(adminHtml.includes('id="sliderBgZoom" class="admin-range" min="10" max="500" step="1"'));
  assert.ok(adminHtml.includes('id="inputBgZoom"'));
  assert.ok(adminHtml.includes('id="sliderBgOffsetX" class="admin-range" min="-100" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputBgOffsetX"'));
  assert.ok(adminHtml.includes('id="sliderBgOffsetY" class="admin-range" min="-100" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputBgOffsetY"'));
  assert.ok(adminHtml.includes('id="sliderBgFocusX" class="admin-range" min="0" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputBgFocusX"'));
  assert.ok(adminHtml.includes('id="sliderBgFocusY" class="admin-range" min="0" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputBgFocusY"'));
  assert.ok(adminHtml.includes('id="bgPreviewCanvas"'));
  assert.ok(adminHtml.includes('id="chkMobileBgCustom"'));
  assert.ok(adminHtml.includes('id="selectMobileBgSize"'));
  assert.ok(adminHtml.includes('id="sliderMobileBgFocusX" class="admin-range" min="0" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputMobileBgFocusX"'));
  assert.ok(adminHtml.includes('id="sliderMobileBgFocusY" class="admin-range" min="0" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputMobileBgFocusY"'));
  assert.ok(adminHtml.includes('id="sliderMobileBgZoom" class="admin-range" min="10" max="500" step="1"'));
  assert.ok(adminHtml.includes('id="inputMobileBgZoom"'));
  assert.ok(adminHtml.includes('id="sliderMobileBgOffsetX" class="admin-range" min="-100" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputMobileBgOffsetX"'));
  assert.ok(adminHtml.includes('id="sliderMobileBgOffsetY" class="admin-range" min="-100" max="100" step="0.1"'));
  assert.ok(adminHtml.includes('id="inputMobileBgOffsetY"'));
  assert.ok(adminHtml.includes('id="exExitCooldown"'));
  assert.ok(adminHtml.includes('<title>管理控制台 · Gemini Platform Proxy</title>'));
  assert.ok(adminHtml.includes('<div class="logo" aria-hidden="true">G</div>'));
  assert.ok(adminHtml.includes('<p class="sub">Gemini Platform Proxy</p>'));
  assert.ok(adminHtml.includes('<div class="brand-name">Gemini Platform Proxy</div>'));
  assert.ok(adminHtml.includes('<label for="pubOutboundMode">是否启用代理池</label>'));
  assert.ok(adminHtml.includes('<select id="pubOutboundMode">'));
  assert.ok(adminHtml.includes('<label for="pubProjectRotation">项目轮询方式</label>'));
  assert.ok(adminHtml.includes('<select id="pubProjectRotation">'));
  assert.equal((adminHtml.match(/<option value="continue">/g) || []).length, 2, 'both personal and public project rotation selects must include continue option');
  for (const expectedCopy of [
    '默认 67%', '默认 0 px', '默认 16 px', '默认 100%', '默认 0%', '默认铺满',
    '默认 3 秒', '默认 3 次', '默认 60 秒', '默认 600 秒', '默认 1200 秒',
    '默认 0（不限制）', '默认 5 秒', '默认 64', '默认 128 MB', '默认 1024 MB', '默认 16',
  ]) {
    assert.ok(adminHtml.includes(expectedCopy), `admin.html must contain default hint copy: ${expectedCopy}`);
  }

  const scriptSrcs = [...adminHtml.matchAll(/<script\s+src="([^"]+)"/g)].map(m => m[1]);
  const pageJsFiles = assetFiles.filter(f => f.startsWith('page-') && f.endsWith('.js'));
  for (const jsFile of pageJsFiles) {
    assert.ok(scriptSrcs.includes(jsFile), `${jsFile} must be loaded by admin.html`);
  }
  for (const src of scriptSrcs) {
    assert.ok(assetFiles.includes(src), `admin.html script ${src} must exist on disk`);
  }

  for (const page of ['overview', 'personal', 'public', 'engine', 'nodes', 'models', 'diagnostics', 'system']) {
    assert.ok(adminHtml.includes(`id="page-${page}"`), `admin.html must contain #page-${page}`);
  }
  const controlsWithId = [...adminHtml.matchAll(/<(?:input|select|textarea)\b([^>]*)>/g)]
    .map(m => m[1])
    .filter(attrs => !/type="hidden"/.test(attrs));
  for (const attrs of controlsWithId) {
    const idMatch = attrs.match(/\bid="([^"]+)"/);
    if (idMatch) {
      const id = idMatch[1];
      assert.ok(adminHtml.includes(`for="${id}"`), `form control #${id} in admin.html must have a matching <label for="${id}">`);
    }
  }
});

test('utils.js unified timezone engine formats timestamps and converts datetime-local accurately across Asia/Shanghai, Asia/Kolkata, America/New_York (EST/EDT), UTC and Pacific/Chatham', () => {
  const ctx = vm.createContext({
    document: { querySelector: () => null, querySelectorAll: () => [] },
    window: {},
  });
  vm.runInContext(readAsset('utils.js'), ctx);

  // Default timezone
  assert.equal(ctx.getAppTimezone(), 'Asia/Shanghai');
  assert.equal(ctx.getAppTimezoneLabel(), 'UTC+8');

  // Rejects invalid & Local
  assert.equal(ctx.setAppTimezone('Local'), false);
  assert.equal(ctx.setAppTimezone('Invalid/Zone'), false);
  assert.equal(ctx.getAppTimezone(), 'Asia/Shanghai');

  // 2026-07-15T12:30:00Z = 1784118600
  const tsSummer = Math.floor(Date.UTC(2026, 6, 15, 12, 30, 45) / 1000);
  assert.equal(ctx.formatAppDateTime(tsSummer), '2026-07-15 20:30:45');
  assert.equal(ctx.formatAppDateTime(tsSummer * 1000, { withSeconds: false }), '2026-07-15 20:30');
  assert.equal(ctx.formatAppDate(tsSummer), '2026-07-15');
  assert.equal(ctx.formatAppTime(tsSummer), '20:30:45');
  assert.equal(ctx.unixToAppDatetimeLocal(tsSummer), '2026-07-15T20:30');
  assert.equal(ctx.appDatetimeLocalToUnix('2026-07-15T20:30'), Math.floor(Date.UTC(2026, 6, 15, 12, 30, 0) / 1000));

  // Half-hour offset: Asia/Kolkata (UTC+5:30)
  assert.equal(ctx.setAppTimezone('Asia/Kolkata'), true);
  assert.equal(ctx.getAppTimezone(), 'Asia/Kolkata');
  assert.equal(ctx.getAppTimezoneLabel(), 'UTC+5:30');
  assert.equal(ctx.formatAppDateTime(tsSummer), '2026-07-15 18:00:45');
  assert.equal(ctx.unixToAppDatetimeLocal(tsSummer), '2026-07-15T18:00');
  assert.equal(ctx.appDatetimeLocalToUnix('2026-07-15T18:00'), Math.floor(Date.UTC(2026, 6, 15, 12, 30, 0) / 1000));

  // DST timezone: America/New_York (Winter EST UTC-5 vs Summer EDT UTC-4)
  assert.equal(ctx.setAppTimezone('America/New_York'), true);
  const winterUtc = Math.floor(Date.UTC(2026, 0, 15, 17, 30, 0) / 1000); // 12:30 EST
  const summerUtc = Math.floor(Date.UTC(2026, 6, 15, 16, 30, 0) / 1000); // 12:30 EDT
  assert.equal(ctx.formatAppDateTime(winterUtc), '2026-01-15 12:30:00');
  assert.equal(ctx.formatAppDateTime(summerUtc), '2026-07-15 12:30:00');
  assert.equal(ctx.unixToAppDatetimeLocal(winterUtc), '2026-01-15T12:30');
  assert.equal(ctx.unixToAppDatetimeLocal(summerUtc), '2026-07-15T12:30');
  assert.equal(ctx.appDatetimeLocalToUnix('2026-01-15T12:30'), winterUtc);
  assert.equal(ctx.appDatetimeLocalToUnix('2026-07-15T12:30'), summerUtc);
  assert.equal(ctx.getAppTimezoneLabel(winterUtc * 1000), 'UTC-5');
  assert.equal(ctx.getAppTimezoneLabel(summerUtc * 1000), 'UTC-4');

  // DST fall-back ambiguous wall time: 2026-11-01 01:30 in America/New_York (earlier EDT = 05:30Z)
  const fallBackEdt = Math.floor(Date.UTC(2026, 10, 1, 5, 30, 0) / 1000);
  assert.equal(ctx.appDatetimeLocalToUnix('2026-11-01T01:30'), fallBackEdt);
  assert.equal(ctx.unixToAppDatetimeLocal(fallBackEdt), '2026-11-01T01:30');

  // 45-minute offset: Pacific/Chatham (Winter +12:45)
  assert.equal(ctx.setAppTimezone('Pacific/Chatham'), true);
  const chathamUtc = Math.floor(Date.UTC(2026, 6, 15, 0, 0, 0) / 1000); // 12:45 +12:45
  assert.equal(ctx.formatAppDateTime(chathamUtc), '2026-07-15 12:45:00');
  assert.equal(ctx.appDatetimeLocalToUnix('2026-07-15T12:45'), chathamUtc);

  // UTC & invalid inputs
  assert.equal(ctx.setAppTimezone('UTC'), true);
  assert.equal(ctx.getAppTimezoneLabel(), 'UTC');
  assert.equal(ctx.appDatetimeLocalToUnix(''), 0);
  assert.equal(ctx.appDatetimeLocalToUnix('2026-02-31T10:00'), 0);
  assert.equal(ctx.appDatetimeLocalToUnix('not-a-date'), 0);
  assert.equal(ctx.unixToAppDatetimeLocal(0), '');
  assert.equal(ctx.formatAppDateTime(0), '-');
});

test('page-system timezone card validates IANA presets/custom input, previews live offset, integrates AdminDirty, and hot-applies timezone on save', async () => {
  const elements = new Map();
  const getEl = sel => {
    const id = String(sel).replace(/^#/, '');
    if (!elements.has(id)) elements.set(id, makeEl(id));
    return elements.get(id);
  };
  const savedPayloads = [];
  const toasts = [];
  const confirms = [];
  const timers = new Map();
  let nextTimer = 0;
  let settingsGetCalls = 0;

  const ctx = vm.createContext({
    $: getEl,
    document: {
      hidden: false,
      getElementById: getEl,
      querySelector: getEl,
      querySelectorAll: () => [],
      addEventListener() {},
    },
    window: { location: { origin: 'https://console.example.test', pathname: '/AbCdEfGh12345678/' } },
    setTimeout(fn, ms) { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout(id) { timers.delete(id); },
    toast(msg, type) { toasts.push({ msg, type }); },
    API: {
      settings: {
        get: async () => {
          settingsGetCalls++;
          return { settings: { admin_path: 'AbCdEfGh12345678', timezone: 'Asia/Shanghai', timezone_label: 'UTC+8' } };
        },
        put: async (v) => {
          savedPayloads.push(JSON.parse(JSON.stringify(v)));
          return { ok: true, timezone: v.timezone, timezone_label: v.timezone === 'Asia/Kolkata' ? 'UTC+5:30' : 'UTC+9' };
        },
      },
    },
  });
  ctx.window.window = ctx.window;

  vm.runInContext(readAsset('utils.js'), ctx);
  ctx.toast = (msg, type) => { toasts.push({ msg, type }); };
  ctx.showConfirm = (opts, onOk) => { confirms.push(opts); return onOk && onOk(); };
  vm.runInContext(readAsset('page-system.js'), ctx);
  const adminDirty = vm.runInContext('AdminDirty', ctx);

  // Verify loadSystemCenter() on security tab fetches settings only once (no duplicate loadSystemSecurity)
  await ctx.switchSystemTab('security');
  assert.equal(settingsGetCalls, 1);
  settingsGetCalls = 0;
  await ctx.loadSystemCenter();
  assert.equal(settingsGetCalls, 1, 'loadSystemCenter on security tab must invoke loadSystemSecurity only once');

  assert.equal(getEl('sysTimezonePreset').value, 'Asia/Shanghai');
  assert.equal(getEl('sysTimezoneCustomWrap').classList.contains('hidden'), true);
  assert.equal(getEl('sysTimezonePreviewOffset').textContent, 'UTC+8');
  assert.equal(getEl('btnSaveSystemTimezone').disabled, false);
  assert.equal(adminDirty.isDirty('system'), false);

  // Switch to preset Asia/Tokyo -> marks dirty, saves via API, hot-applies to utils.js
  getEl('sysTimezonePreset').value = 'Asia/Tokyo';
  getEl('sysTimezonePreset').dispatch('change');
  assert.equal(adminDirty.isDirty('system'), true);
  assert.equal(getEl('sysTimezonePreviewOffset').textContent, 'UTC+9');
  assert.equal(await ctx.saveSystemTimezone(), true);
  assert.equal(savedPayloads.at(-1).timezone, 'Asia/Tokyo');
  assert.equal(ctx.getAppTimezone(), 'Asia/Tokyo');
  assert.equal(ctx.getAppTimezoneLabel(), 'UTC+9');
  assert.equal(adminDirty.isDirty('system'), false);

  // Switch to custom IANA timezone: invalid rejects & disables save, valid Asia/Kolkata saves via sidebar AdminDirty.save('system') without triggering saveAdminPath
  getEl('sysTimezonePreset').value = '__custom__';
  getEl('sysTimezonePreset').dispatch('change');
  assert.equal(getEl('sysTimezoneCustomWrap').classList.contains('hidden'), false);
  getEl('sysTimezoneCustom').value = 'Local';
  getEl('sysTimezoneCustom').dispatch('input');
  assert.equal(getEl('btnSaveSystemTimezone').disabled, true);
  assert.match(getEl('sysTimezoneError').textContent, /无效/);
  assert.equal(await ctx.saveSystemTimezone(), false);

  getEl('sysTimezoneCustom').value = 'Asia/Kolkata';
  getEl('sysTimezoneCustom').dispatch('input');
  assert.equal(getEl('btnSaveSystemTimezone').disabled, false);
  assert.equal(getEl('sysTimezonePreviewOffset').textContent, 'UTC+5:30');
  const putCountBefore = savedPayloads.length;
  assert.equal(await adminDirty.save('system'), true);
  assert.equal(savedPayloads.length, putCountBefore + 1, 'sidebar save with only timezone dirty must issue a single PUT');
  assert.deepEqual(savedPayloads.at(-1), { timezone: 'Asia/Kolkata' });
  assert.equal(confirms.length, 0, 'sidebar save for timezone-only change must not invoke saveAdminPath confirm');
  assert.match(toasts.at(-1).msg, /系统时区已更新为 Asia\/Kolkata/, 'timezone toast must not be overwritten by admin_path unchanged toast');
  assert.equal(ctx.getAppTimezone(), 'Asia/Kolkata');
  assert.equal(ctx.getAppTimezoneLabel(), 'UTC+5:30');

  ctx.stopSystemTimezoneClock();
  assert.equal(timers.size, 0);
});

test('page-diagnostics pruneOversizedDiagnostics guards 0 limit, confirms positive limit, calls API.httpLogs.pruneOversizedDiagnostics and reports freed size', async () => {
  const elements = new Map();
  const getEl = sel => {
    const id = String(sel).replace(/^#/, '');
    if (!elements.has(id)) elements.set(id, makeEl(id));
    return elements.get(id);
  };
  const toasts = [];
  const confirms = [];
  const fetchCalls = [];
  let confirmAnswer = true;

  const ctx = vm.createContext({
    $: getEl,
    document: { getElementById: getEl, querySelector: getEl, querySelectorAll: () => [] },
    window: {},
    toast(msg, type) { toasts.push({ msg, type }); },
    showConfirm(opts, onOk, onCancel) {
      confirms.push(opts);
      return confirmAnswer ? (onOk && onOk()) : (onCancel && onCancel());
    },
    AdminDirty: { register() {}, syncBar() {} },
    fetch: async (url, init) => {
      fetchCalls.push({ url, method: init.method, body: JSON.parse(init.body) });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true, max_kb: 64, deleted: 12, freed_bytes: 2 * 1024 * 1024 }),
      };
    },
  });
  ctx.window.window = ctx.window;

  vm.runInContext(readAsset('api.js'), ctx);
  vm.runInContext(readAsset('page-diagnostics.js'), ctx);
  const apiObj = vm.runInContext('API', ctx);

  // When http_log_redact_sensitive is absent from legacy settings JSON, default checked = true
  apiObj.settings.get = async () => ({ settings: { failure_diagnostic_max_kb: 64 } });
  await ctx.loadDiagnosticsRetention();
  assert.equal(getEl('set_http_log_redact_sensitive').checked, true);
  assert.equal(getEl('set_http_log_include_probe').checked, false);
  assert.equal(getEl('set_runtime_log_retention_days').value, 7);
  assert.equal(getEl('set_failure_diagnostic_max_kb').value, 64);

  // Limit = 0 -> blocked with guidance toast, no confirm & no API call
  getEl('set_failure_diagnostic_max_kb').value = '0';
  assert.equal(await ctx.pruneOversizedDiagnostics(), false);
  assert.equal(confirms.length, 0);
  assert.equal(fetchCalls.length, 0);
  assert.match(toasts.at(-1).msg, /不限制/);

  // Limit = 64 + cancel confirm -> no API call
  getEl('set_failure_diagnostic_max_kb').value = '64';
  confirmAnswer = false;
  assert.equal(await ctx.pruneOversizedDiagnostics(), false);
  assert.equal(confirms.length, 1);
  assert.match(confirms[0].message, /64 KB/);
  assert.equal(fetchCalls.length, 0);

  // Limit = 64 + accept confirm -> POST /api/admin/http-logs/prune-oversized-diagnostics
  confirmAnswer = true;
  assert.equal(await ctx.pruneOversizedDiagnostics(), true);
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/admin/http-logs/prune-oversized-diagnostics');
  assert.equal(fetchCalls[0].method, 'POST');
  assert.deepEqual(fetchCalls[0].body, { max_kb: 64 });
  assert.equal(toasts.at(-1).type, 'ok');
  assert.match(toasts.at(-1).msg, /已清理 12 条.*2\.00 MB/);
});
