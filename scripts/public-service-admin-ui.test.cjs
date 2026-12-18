const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const pagePublicSource = fs.readFileSync(path.join(assetsDir, 'page-public.js'), 'utf8');
const pagePersonalSource = fs.readFileSync(path.join(assetsDir, 'page-personal.js'), 'utf8');
const apiSource = fs.readFileSync(path.join(assetsDir, 'api.js'), 'utf8');

const settle = async () => { for (let i = 0; i < 8; i++) await new Promise(setImmediate); };

function escapeHTML(value) {
  return String(value ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
  }[c]));
}

function makeFakeElement(id) {
  const classes = new Set();
  const attrs = {};
  const listeners = {};
  let html = '';
  return {
    id,
    value: '',
    checked: false,
    disabled: false,
    writes: 0,
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v ?? ''); this.writes++; },
    textContent: '',
    className: '',
    style: {},
    dataset: {},
    children: [],
    classList: {
      add(c) { classes.add(c); },
      remove(c) { classes.delete(c); },
      contains(c) { return classes.has(c); },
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
    addEventListener(name, fn) { listeners[name] = fn; },
    dispatch(name, ev = {}) { if (listeners[name]) listeners[name](ev); },
    appendChild(child) { this.children.push(child); return child; },
    querySelectorAll() { return []; },
    scrollIntoView() {},
  };
}

function createPublicHarness(initialSettings = {}, initialExpress = {}) {
  const elements = new Map();
  const getEl = (sel) => {
    const id = sel.startsWith('#') ? sel.slice(1) : sel;
    if (!elements.has(id)) elements.set(id, makeFakeElement(id));
    return elements.get(id);
  };

  const tabBtns = ['access', 'display', 'routes'].map(name => {
    const btn = makeFakeElement('pubtab_' + name);
    btn.dataset = { pubtab: name };
    return btn;
  });

  let serverSettings = JSON.parse(JSON.stringify(initialSettings));
  let serverExpress = Object.assign({ enabled: true, private_enabled: false, private_path: 'temp' }, initialExpress);

  const putSettingsCalls = [];
  const putExpressCalls = [];
  const rotateCalls = [];
  const statusCalls = [];
  const syncCalls = [];
  const toasts = [];
  const confirms = [];
  const copied = [];
  const dirtyRegistrations = {};
  let dirtySyncCount = 0;
  const timers = new Map();
  let nextTimer = 0;
  const docListeners = {};

  const document = {
    hidden: false,
    createElement: tag => makeFakeElement(tag),
    querySelectorAll(sel) {
      if (sel === '[data-pubtab]') return tabBtns;
      return [];
    },
    addEventListener(type, fn) { docListeners[type] = fn; },
  };

  const windowObj = {
    location: { origin: 'https://gpp.example.test' },
    hasUnsavedPublic: false,
    addEventListener() {},
  };

  const ctx = vm.createContext({
    $: getEl,
    document,
    AbortController,
    curPage: 'public',
    esc: escapeHTML,
    URL,
    window: windowObj,
    setTimeout(fn, ms) { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout(id) { timers.delete(id); },
    toast(msg, type) { toasts.push({ msg, type: type || 'info' }); },
    copyText(val) { copied.push(val); },
    showConfirm(opts, onOk) { confirms.push({ opts, onOk }); },
    syncRuntimeModeUI(info) { syncCalls.push(JSON.parse(JSON.stringify(info))); },
    getDefaultPublicNotice: () => '默认接入指南模板内容',
    AdminDirty: {
      register(page, handler) { dirtyRegistrations[page] = handler; },
      syncBar() { dirtySyncCount++; },
    },
    API: {
      settings: {
        get: async () => ({ settings: JSON.parse(JSON.stringify(serverSettings)) }),
        put: async (payload) => {
          const copy = JSON.parse(JSON.stringify(payload));
          putSettingsCalls.push(copy);
          serverSettings = Object.assign({}, serverSettings, copy);
          return { ok: true };
        },
      },
      publicService: {
        rotateKey: async () => {
          rotateCalls.push(true);
          return { ok: true, public_key: 'vpub1.rotated-new-p256-pubkey-999' };
        },
      },
      express: {
        getSettings: async () => ({ settings: JSON.parse(JSON.stringify(serverExpress)) }),
        putSettings: async (payload) => {
          const copy = JSON.parse(JSON.stringify(payload));
          putExpressCalls.push(copy);
          serverExpress = Object.assign({}, serverExpress, copy);
          return { ok: true };
        },
        status: async (signal) => {
          statusCalls.push({ signal });
          return { enabled: true, projects: [{ project_id: '<proj-xss>', request_id: 'r1', node_name: 'HK-1', active: 2 }] };
        },
      },
    },
  });

  vm.runInContext(pagePublicSource, ctx);
  return {
    ctx,
    getEl,
    tabBtns,
    document,
    docListeners,
    timers,
    putSettingsCalls,
    putExpressCalls,
    rotateCalls,
    statusCalls,
    syncCalls,
    toasts,
    confirms,
    copied,
    windowObj,
    dirtyRegistrations,
    setServerSettings: (next) => { serverSettings = next; },
    getDirtySyncCount: () => dirtySyncCount,
  };
}

test('API.publicService.rotateKey posts to /api/admin/public-service/rotate-key', async () => {
  const calls = [];
  const ctx = vm.createContext({
    fetch: async (url, opts) => {
      calls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true, public_key: 'vpub1.test' }),
      };
    },
  });
  vm.runInContext(apiSource, ctx);
  const res = await vm.runInContext('API.publicService.rotateKey()', ctx);
  assert.equal(res.public_key, 'vpub1.test');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/admin/public-service/rotate-key');
  assert.equal(calls[0].opts.method, 'POST');
});

test('page-public mounts persistent DOM skeleton once (zero re-mount flicker on revisit) and saves P-256 key & toggles', async () => {
  const h = createPublicHarness(
    {
      public_service: {
        enabled: false,
        express_gateway_enabled: true,
        status_page_enabled: false,
        personal_stats_enabled: true,
        credentials_page_enabled: true,
        nickname_binding_enabled: false,
        root_redirect_to_status: true,
        default_server_url: 'https://custom.example.test',
        public_key: 'vpub1.initial-p256-pubkey-abc',
      },
      public_lobby_notice_enabled: true,
      public_lobby_notice: '<b>公告</b>',
      public_credential_notice: '凭据公告',
      public_pause_when_unfocused: true,
      public_node_name_filter: 'bad-tag',
      public_active_fields: ['model', 'state'],
      public_history_fields: ['time', 'result'],
    },
    { enabled: true, private_enabled: true, private_path: 'my-secret-gate' },
  );

  await h.ctx.loadPublicService();
  assert.ok(h.dirtyRegistrations.public, 'page-public must register AdminDirty handler');

  const rootEl = h.getEl('page-public');
  assert.equal(rootEl.writes, 1, 'initial load mounts #page-public skeleton once');
  const html = rootEl.innerHTML;
  assert.match(html, /管理 \/express API、\/status 状态页和 \/credentials 凭据生成页。/);
  assert.match(html, /控制 \/express API、\/status 状态页和 \/credentials 凭据生成页启用状态/);
  assert.match(html, /凭据加密公钥（vpub1\.）/);
  assert.match(html, /用户在 \/credentials 页面基于公钥将 Google 项目与 API Key 加密为 vxe1\. 凭据包来调用 \/express API。/);
  assert.match(html, /<label for="pubOutboundMode">是否启用代理池<\/label>/);
  assert.match(html, /<select id="pubOutboundMode">/);
  assert.match(html, /<option value="proxy">代理池<\/option>/);
  assert.match(html, /<option value="direct">直连<\/option>/);
  assert.match(html, /<label for="pubProjectRotation">项目轮询方式<\/label>/);
  assert.match(html, /<select id="pubProjectRotation">/);
  assert.match(html, /<option value="random_start">随机起点以后顺序<\/option>/);
  assert.match(html, /<option value="random">随机<\/option>/);
  assert.match(html, /<option value="sequential">顺序<\/option>/);
  assert.match(html, /1\. API（\/express）/);
  assert.match(html, /是否启用 API。/);
  assert.match(html, /3\. 用户用量查询（\/status\/personal）/);
  assert.match(html, /不受公共服务总开关限制，供临时调用、调试或紧急情况使用。/);
  assert.match(html, /显示状态页广播/);
  assert.match(html, />广播内容<\/label>/);
  assert.match(html, />公告<\/label>/);
  assert.match(html, /在 \/status 与 \/credentials 页面弹窗展示的说明内容。/);
  assert.ok(!html.includes('访客'), 'public service page must use 用户 instead of 访客');
  assert.doesNotMatch(html, /data-save-bar="public"/, 'page-public must use unified #sidebarSaveBar instead of top-right save bar');
  assert.match(html, /class="toggle-stack"/);
  assert.ok(!html.includes('pubDefaultAccessKey'));
  assert.ok(!html.includes('pubPrefillPublicKey'), 'retired #pubPrefillPublicKey toggle must be removed');
  assert.match(html, /id="pubDim_header_height"[^>]*placeholder="60"/);
  assert.equal(h.getEl('pubOutboundMode').value, 'direct', 'defaults to direct when mode omitted');
  assert.equal(h.getEl('pubProjectRotation').value, 'sequential', 'defaults to sequential when project_rotation omitted');
  assert.equal(h.getEl('pubPublicKey').value, 'vpub1.initial-p256-pubkey-abc');
  assert.equal(h.getEl('set_public_lobby_notice').value, '<b>公告</b>');

  // Re-entering page updates values in-place WITHOUT rewriting #page-public innerHTML!
  h.setServerSettings({
    public_service: { enabled: true, mode: 'proxy', project_rotation: 'random', public_key: 'vpub1.updated-key-222' },
    public_lobby_notice: '第二次更新公告',
    public_active_fields: ['id', 'model'],
    public_history_fields: ['time'],
  });
  await h.ctx.loadPublicService();
  assert.equal(rootEl.writes, 1, 're-entering page-public must NOT destroy/rebuild .card.glass DOM');
  assert.equal(h.getEl('pubEnabled').checked, true);
  assert.equal(h.getEl('pubOutboundMode').value, 'proxy');
  assert.equal(h.getEl('pubProjectRotation').value, 'random');
  assert.equal(h.getEl('pubRootRedirect').checked, true, 'root_redirect_to_status defaults to true when omitted');
  assert.equal(h.getEl('pubPublicKey').value, 'vpub1.updated-key-222');
  assert.equal(h.getEl('set_public_lobby_notice').value, '第二次更新公告');

  // Copy public key & keypair rotation confirmation
  h.ctx.copyPublicServiceKey();
  assert.deepEqual(h.copied, ['vpub1.updated-key-222']);

  h.ctx.rotatePublicServiceKey();
  assert.equal(h.confirms.length, 1);
  assert.equal(h.confirms[0].opts.danger, true);
  await h.confirms[0].onOk();
  assert.equal(h.rotateCalls.length, 1);
  assert.equal(h.getEl('pubPublicKey').value, 'vpub1.rotated-new-p256-pubkey-999');

  // Configure toggles and save
  h.getEl('pubEnabled').checked = true;
  h.getEl('pubOutboundMode').value = 'direct';
  h.getEl('pubProjectRotation').value = 'sequential';
  h.getEl('pubExpressGateway').checked = true;
  h.getEl('pubStatusPage').checked = true;
  h.getEl('pubPersonalStats').checked = false;
  h.getEl('pubCredentialsPage').checked = true;
  h.getEl('pubNicknameBinding').checked = true;
  h.getEl('pubRootRedirect').checked = true;
  h.getEl('pubDefaultServerURL').value = 'https://gpp.custom.test/';
  h.getEl('exPrivateEnabled').checked = true;
  h.getEl('exPrivatePath').value = 'hidden_gpp_01';

  h.getEl('publicServiceForm').dispatch('change');
  assert.equal(h.windowObj.hasUnsavedPublic, true);

  const ok = await h.ctx.savePublicService();
  assert.equal(ok, true);
  assert.equal(h.windowObj.hasUnsavedPublic, false);
  assert.equal(h.putSettingsCalls.length, 1);
  assert.equal(h.putExpressCalls.length, 1);
  assert.deepEqual(h.putSettingsCalls[0].public_service, {
    enabled: true,
    mode: 'direct',
    project_rotation: 'sequential',
    express_gateway_enabled: true,
    status_page_enabled: true,
    personal_stats_enabled: false,
    credentials_page_enabled: true,
    nickname_binding_enabled: true,
    root_redirect_to_status: true,
    default_server_url: 'https://gpp.custom.test',
  });
  assert.equal('prefill_public_key' in h.putSettingsCalls[0].public_service, false);
  assert.deepEqual(h.putExpressCalls[0], {
    enabled: true,
    private_enabled: true,
    private_path: 'hidden_gpp_01',
  });

  // Switching back to proxy saves mode: 'proxy'
  h.getEl('pubOutboundMode').value = 'proxy';
  assert.equal(await h.ctx.savePublicService(), true);
  assert.equal(h.putSettingsCalls[1].public_service.mode, 'proxy');
});

test('Column Studio manages add/remove/reorder/search/presets, live header preview, and inline px column widths', async () => {
  const h = createPublicHarness({
    public_service: { enabled: true },
    public_active_fields: ['id', 'model'],
    public_history_fields: ['time', 'result'],
    public_table_layout: {
      row_height: 52,
      overflow_mode: 'ellipsis1',
      active_widths: { model: 160 },
      history_widths: { result: 110 },
      active_ellipsis: { model: true },
    },
  });

  await h.ctx.loadPublicService();

  // Live header preview reflects initial active columns & custom width
  assert.match(h.getEl('colStudioPreviewStrip').innerHTML, /匿名编号/);
  assert.match(h.getEl('colStudioPreviewStrip').innerHTML, /160px/);
  assert.doesNotMatch(h.getEl('colStudioLibraryList').innerHTML, /colStudioAddField\('model'\)/, 'already enabled field should not appear in library');

  // Add 'cost', set inline width to 145px, and drag/move 'cost' before 'id'
  h.ctx.colStudioAddField('cost');
  h.ctx.onColStudioWidthInput('cost', '145');
  h.ctx.colStudioMoveFieldBefore('cost', 'id');
  assert.equal(h.windowObj.hasUnsavedPublic, true);

  const previewHtml = h.getEl('colStudioPreviewStrip').innerHTML;
  assert.ok(previewHtml.indexOf('花费') < previewHtml.indexOf('匿名编号'), 'moved column must appear first in live preview');
  assert.match(previewHtml, /145px/);

  // Search filters library items without marking dirty on its own
  h.ctx.onColStudioSearch('思考');
  assert.match(h.getEl('colStudioLibraryList').innerHTML, /思考 Token/);
  assert.match(h.getEl('colStudioLibraryList').innerHTML, /思考酝酿耗时/);
  assert.doesNotMatch(h.getEl('colStudioLibraryList').innerHTML, /节点名称/);
  h.ctx.onColStudioSearch('');

  // Verify all 16 newly added optional fields are categorized & available in Column Studio
  const activeChoiceIds = JSON.parse(vm.runInContext("JSON.stringify(getFieldChoiceList('active').map(x => x[0]))", h.ctx));
  const historyChoiceIds = JSON.parse(vm.runInContext("JSON.stringify(getFieldChoiceList('history').map(x => x[0]))", h.ctx));
  const commonNew15 = [
    'api_protocol', 'priority_headers', 'search_grounding', 'thought_keepalive',
    'signature_fallback', 'queue_timeout_sec', 'express_location', 'credential_count',
    'outbound_mode', 'node_protocol', 'brewing_ms', 'retry_wait_ms',
    'cache_hit_rate', 'uncached_prompt_tokens', 'thought_ratio',
  ];
  for (const id of ['family', ...commonNew15]) {
    assert.ok(activeChoiceIds.includes(id), `active choices must include ${id}`);
  }
  for (const id of ['started_at', ...commonNew15]) {
    assert.ok(historyChoiceIds.includes(id), `history choices must include ${id}`);
  }
  assert.equal(h.ctx.categorizePublicField('family'), 'status');
  assert.equal(h.ctx.categorizePublicField('brewing_ms'), 'perf');
  assert.equal(h.ctx.categorizePublicField('retry_wait_ms'), 'perf');
  assert.equal(h.ctx.categorizePublicField('started_at'), 'perf');
  assert.equal(h.ctx.categorizePublicField('cache_hit_rate'), 'usage');
  assert.equal(h.ctx.categorizePublicField('uncached_prompt_tokens'), 'usage');
  assert.equal(h.ctx.categorizePublicField('thought_ratio'), 'usage');
  assert.equal(h.ctx.categorizePublicField('outbound_mode'), 'route');
  assert.equal(h.ctx.categorizePublicField('api_protocol'), 'route');

  // Switch target to history table, remove 'result', apply 'recommended' preset, and step column order
  h.ctx.switchColStudioTarget('history');
  h.ctx.colStudioRemoveField('result');
  assert.doesNotMatch(h.getEl('colStudioPreviewStrip').innerHTML, />结果</);

  h.ctx.applyColStudioPreset('recommended');
  assert.match(h.getEl('colStudioPreviewStrip').innerHTML, /完成时间/);
  h.ctx.colStudioStepField('model', -1); // moves 'model' before 'time'

  // Save and verify both ordered field arrays and inline widths + preserved extra flags
  assert.equal(await h.ctx.savePublicService(), true);
  const saved = h.putSettingsCalls[0];
  assert.deepEqual(saved.public_active_fields, ['cost', 'id', 'model']);
  assert.equal(saved.public_history_fields[0], 'model');
  assert.equal(saved.public_history_fields[1], 'time');
  assert.equal(saved.public_table_layout.active_widths.cost, 145);
  assert.equal(saved.public_table_layout.active_widths.model, 160);
  assert.equal(saved.public_table_layout.active_ellipsis.model, true, 'existing ellipsis flag must be preserved');
});

test('page-public polls active project routes ONLY when routes sub-tab is active and visible, and validates inputs', async () => {
  const h = createPublicHarness({ public_service: { enabled: true } });
  await h.ctx.loadPublicService();

  assert.equal(h.statusCalls.length, 0);
  assert.equal(h.timers.size, 0);

  h.ctx.switchPublicTab('routes');
  await settle();
  assert.equal(h.statusCalls.length, 1);
  assert.ok(!h.getEl('exProjects').innerHTML.includes('<proj-xss>'));
  assert.ok(h.getEl('exProjects').innerHTML.includes('&lt;proj-xss&gt;'));
  assert.equal(h.timers.size, 1);

  h.ctx.switchPublicTab('display');
  assert.equal(h.timers.size, 0);

  h.getEl('pubDefaultServerURL').value = 'https://bad.example.test/subpath';
  assert.equal(await h.ctx.savePublicService(), false);
  assert.equal(h.putSettingsCalls.length, 0);

  h.getEl('pubDefaultServerURL').value = '';
  h.getEl('exPrivatePath').value = 'bad/path';
  assert.equal(await h.ctx.savePublicService(), false);
  assert.equal(h.putSettingsCalls.length, 0);

  assert.doesNotMatch(pagePublicSource, /[\u{1F300}-\u{1FAFF}]/u, 'page-public.js must not contain emoji');
});

function createPersonalHarness(opts = {}) {
  const elements = new Map();
  const getById = (id) => {
    const cleanId = id.startsWith('#') ? id.slice(1) : id;
    if (!elements.has(cleanId)) elements.set(cleanId, makeFakeElement(cleanId));
    return elements.get(cleanId);
  };

  const tabBtns = ['access', 'keys', 'accounts'].map(name => {
    const b = makeFakeElement('ptab_' + name);
    b.dataset = { ptab: name };
    return b;
  });

  let serverKeys = opts.keys || [
    { name: 'personal-pc', key_masked: 'sk-ab12····ef90', description: '主力桌面' },
  ];
  const addCalls = [];
  const delCalls = [];
  const putSettingsCalls = [];
  const syncCalls = [];
  const toasts = [];
  const modals = [];
  const confirms = [];
  let randomCalls = 0;

  const createElement = (tag) => ({
    tag,
    className: '',
    textContent: '',
    colSpan: 1,
    type: '',
    style: {},
    children: [],
    onclick: null,
    appendChild(child) { this.children.push(child); return child; },
  });

  const cryptoStub = opts.noCrypto ? undefined : {
    getRandomValues(arr) {
      randomCalls++;
      for (let i = 0; i < arr.length; i++) arr[i] = (i * 19 + 7) & 255;
      return arr;
    },
  };

  const dirtyRegistrations = {};
  const windowObj = {
    location: { origin: 'https://self.example.test' },
    hasUnsavedPersonal: false,
  };

  const ctx = vm.createContext({
    $: getById,
    document: {
      getElementById: getById,
      createElement,
      querySelectorAll: sel => (sel === '[data-ptab]' ? tabBtns : []),
    },
    window: windowObj,
    crypto: cryptoStub,
    Uint8Array,
    esc: escapeHTML,
    toast(msg, type) { toasts.push({ msg, type: type || 'info' }); },
    copyText() {},
    syncRuntimeModeUI(info) { syncCalls.push(JSON.parse(JSON.stringify(info))); },
    showSecretKeyModal(name, plainKey) { modals.push({ name, plainKey }); },
    showConfirm(cfg, onOk) { confirms.push({ cfg, onOk }); },
    AdminDirty: {
      register(page, handler) { dirtyRegistrations[page] = handler; },
      syncBar() {},
    },
    API: {
      settings: {
        get: async () => ({
          settings: Object.assign({
            personal_gateway_enabled: true,
          }, opts.settings || {}),
        }),
        put: async (v) => { putSettingsCalls.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
      },
      keys: {
        list: async () => ({ keys: serverKeys }),
        add: async (name, key, desc) => {
          addCalls.push({ name, key, desc });
          const generated = key || 'sk-server-generated-secret-9999';
          serverKeys = serverKeys.concat([{ name, key_masked: 'sk-serv····9999', description: desc }]);
          return { ok: true, key: generated };
        },
        del: async (name) => {
          delCalls.push(name);
          serverKeys = serverKeys.filter(k => k.name !== name);
          return { ok: true };
        },
      },
      express: {
        getAccounts: async () => (opts.raceAccounts || { accounts: [] }),
        putAccounts: async () => ({ ok: true }),
      },
    },
  });

  vm.runInContext(pagePersonalSource, ctx);
  return {
    ctx,
    getById,
    tabBtns,
    addCalls,
    delCalls,
    putSettingsCalls,
    syncCalls,
    toasts,
    modals,
    confirms,
    dirtyRegistrations,
    getRandomCalls: () => randomCalls,
  };
}

test('page-personal unifies access settings (personal_send_priority_headers + suffix variant guide, retired aggregate_stream removed), private sk- keys, and managed project pool', async () => {
  const h = createPersonalHarness();
  await h.ctx.loadPersonalCenter();
  assert.ok(h.dirtyRegistrations.personal, 'page-personal must register AdminDirty handler');

  h.ctx.switchPersonalTab('keys');
  assert.equal(h.tabBtns[0].getAttribute('aria-selected'), 'false');
  assert.equal(h.tabBtns[1].getAttribute('aria-selected'), 'true');
  assert.equal(h.getById('personalTabAccess').classList.contains('hidden'), true);
  assert.equal(h.getById('personalTabKeys').classList.contains('hidden'), false);

  const guideHtml = h.getById('personalEndpointsGrid').innerHTML;
  assert.ok(guideHtml.includes('https://self.example.test/v1'));
  assert.ok(guideHtml.includes('https://self.example.test/v1beta'));
  assert.ok(guideHtml.includes('服务密钥'));
  assert.ok(guideHtml.includes('除原生模型外，另提供附加功能后缀的模型：gemini-4-argon-抗截断、gemini-4-argon-假流式、gemini-4-argon-搜索、gemini-4-argon-抗截断与搜索。'));
  assert.ok(guideHtml.includes('gemini-4-argon-抗截断'));
  assert.ok(guideHtml.includes('gemini-4-argon-假流式'));
  assert.ok(guideHtml.includes('gemini-4-argon-搜索'));
  assert.ok(guideHtml.includes('gemini-4-argon-抗截断与搜索'));

  assert.equal(h.getById('set_personal_send_priority_headers').checked, false, 'personal_send_priority_headers defaults to false when omitted');
  assert.equal(h.getById('set_personal_outbound_mode').value, 'direct');
  assert.equal(h.getById('set_personal_project_rotation').value, 'sequential');
  h.getById('set_personal_gateway_enabled').checked = false;
  h.getById('set_personal_send_priority_headers').checked = true;
  h.getById('set_personal_outbound_mode').value = 'proxy';
  h.getById('set_personal_project_rotation').value = 'random';
  assert.equal(await h.ctx.savePersonalAccessSettings(), true);
  assert.deepEqual(h.putSettingsCalls[0], {
    personal_gateway_enabled: false,
    personal_send_priority_headers: true,
    express_race_mode: 'proxy',
    personal_project_rotation: 'random',
  });
  assert.equal('openai_sse_heartbeat_seconds' in h.putSettingsCalls[0], false);
  assert.equal('aggregate_stream' in h.putSettingsCalls[0], false, 'retired aggregate_stream must be omitted');
  assert.deepEqual(h.syncCalls.at(-1), { personal_gateway_enabled: false });
  assert.equal(h.ctx.maskKey('sk-abcdef1234569876'), 'sk-abc' + '•'.repeat(20) + '9876');

  const generated = h.ctx.generateKey();
  assert.equal(h.getRandomCalls(), 1);
  assert.ok(generated.startsWith('sk-'));
  assert.equal(generated.length, 51);

  h.getById('kName').value = 'desktop-ide';
  h.getById('kKey').value = '';
  h.getById('kDesc').value = '个人主力开发机';
  assert.equal(await h.ctx.addKey(), true);
  assert.deepEqual(h.modals, [{ name: 'desktop-ide', plainKey: 'sk-server-generated-secret-9999' }]);

  h.ctx.delKey('desktop-ide');
  assert.equal(h.confirms.length, 1);
  assert.equal(h.confirms[0].cfg.danger, true);
  await h.confirms[0].onOk();
  assert.deepEqual(h.delCalls, ['desktop-ide']);

  const hNoCrypto = createPersonalHarness({ noCrypto: true });
  const fallbackKey = hNoCrypto.ctx.generateKey();
  assert.ok(fallbackKey.startsWith('sk-'));
  assert.equal(fallbackKey.length, 51);
  assert.doesNotMatch(pagePersonalSource, /[\u{1F300}-\u{1FAFF}]/u, 'page-personal.js must not contain emoji');
});
