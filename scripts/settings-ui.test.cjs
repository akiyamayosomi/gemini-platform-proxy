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
    http_log_enabled: true,
    http_log_retention_days: 14,
    failure_diagnostic_retention_days: 5,
    http_log_body_cap_kb: 128,
    debug_mode: true,
    admin_api_log_enabled: true,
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
  assert.equal(getEl('set_failure_diagnostic_retention_days').value, 5);
  getEl('set_failure_diagnostic_retention_days').value = '0';
  assert.equal(await ctx.saveDiagnosticsRetention(), false, 'failure_diagnostic_retention_days < 1 must be rejected');
  getEl('set_failure_diagnostic_retention_days').value = '7';
  assert.equal(await ctx.saveDiagnosticsRetention(), true);

  const mergedSaved = Object.assign({}, ...savedPayloads);
  const activeKeys = [
    'personal_gateway_enabled', 'personal_send_priority_headers',
    'max_concurrent', 'request_total_timeout_seconds', 'max_request_mb', 'max_spill_mb',
    'stream_heartbeat_seconds', 'exit_cooldown_seconds', 'winner_timeout_seconds',
    'batch_test_concurrency', 'batch_test_connect_timeout_seconds', 'batch_test_timeout_seconds',
    'health_disable_threshold', 'force_node_ipv6', 'host_ipv6_interface', 'host_ipv6_address',
    'history_retention_days', 'http_log_enabled', 'http_log_retention_days', 'http_log_body_cap_kb',
    'failure_diagnostic_retention_days',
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
  assert.equal(mergedSaved.failure_diagnostic_retention_days, 7);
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
  assert.ok(baseCss.includes('--bg-pos-x: center;'));
  assert.ok(baseCss.includes('--bg-pos-y: center;'));
  const componentsCss = readAsset('components.css');
  assert.ok(componentsCss.includes('var(--bg-brightness, 1)'));
  assert.ok(componentsCss.includes('var(--bg-saturate, 1)'));
  assert.ok(componentsCss.includes('var(--bg-blur, 0px)'));
  assert.ok(componentsCss.includes('var(--bg-pos-x, center) var(--bg-pos-y, center) / var(--bg-size, cover)'));
  assert.ok(componentsCss.includes('transform-origin: var(--bg-pos-x, center) var(--bg-pos-y, center)'));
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
    for (const retiredTerm of ['个人直连', '入口设置', '访问密钥', '私人项目池', '访客']) {
      assert.equal(raw.includes(retiredTerm), false, `${textAsset} must not contain retired term ${retiredTerm}`);
    }
  }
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
  assert.ok(adminHtml.includes('id="sliderBgZoom"'));
  assert.ok(adminHtml.includes('id="sliderBgOffsetX"'));
  assert.ok(adminHtml.includes('id="sliderBgOffsetY"'));
  assert.ok(adminHtml.includes('id="selBgPositionX"'));
  assert.ok(adminHtml.includes('id="selBgPosition"'));
  assert.ok(adminHtml.includes('id="exExitCooldown"'));
  assert.ok(adminHtml.includes('<title>管理控制台 · Gemini Platform Proxy</title>'));
  assert.ok(adminHtml.includes('<div class="logo" aria-hidden="true">G</div>'));
  assert.ok(adminHtml.includes('<p class="sub">Gemini Platform Proxy</p>'));
  assert.ok(adminHtml.includes('<div class="brand-name">Gemini Platform Proxy</div>'));
  assert.ok(adminHtml.includes('<label for="pubOutboundMode">是否启用代理池</label>'));
  assert.ok(adminHtml.includes('<select id="pubOutboundMode">'));
  assert.ok(adminHtml.includes('<label for="pubProjectRotation">项目轮询方式</label>'));
  assert.ok(adminHtml.includes('<select id="pubProjectRotation">'));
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
