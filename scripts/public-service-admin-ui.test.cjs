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

  const tabBtns = ['access', 'display', 'routes', 'auth'].map(name => {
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
  const daCalls = {
    users: [],
    revokeUser: [],
    banUser: [],
    setNote: [],
    resetProjects: [],
    refreshUser: [],
    refreshAll: [],
    revokeAll: [],
    applyPassTTL: [],
    events: [],
    check: [],
  };
  let daUsersResponder = async () => ({
    ok: true,
    users: [],
    total: 0,
    page: 1,
    limit: 20,
    pass_epoch: 1,
    summary: { total: 0, active: 0, revoked: 0, banned: 0, expired: 0 },
  });
  let daEventsResponder = async () => ({ ok: true, events: [] });
  let daCheckResponder = async () => ({
    ok: true,
    effective_redirect_url: 'https://gpp.example.test/auth/discord/callback',
    checks: [{ key: 'config_basic', label: '基础配置', ok: true, message: 'OK' }],
  });
  let daRefreshUserResponder = async (uid) => ({
    ok: true,
    discord_user_id: uid,
    outcome: 'updated',
    updated: true,
    demoted: false,
    recovered_eligible: false,
    stopped_inflight: 0,
    deny_reason: '',
    message: '已刷新最新资料与社区状态',
  });
  let daRefreshAllResponder = async (onEvent) => {
    const summary = { total: 2, processed: 2, updated: 1, demoted: 1, recovered_eligible: 0, no_token: 0, revoked_grant: 0, failed: 0, stopped_inflight: 2, cancelled: false };
    if (typeof onEvent === 'function') {
      onEvent({ type: 'progress', done: 1, total: 2, discord_user_id: '900000000000000001', username: 'alice', outcome: 'updated' });
      onEvent({ type: 'progress', done: 2, total: 2, discord_user_id: '900000000000000002', username: 'bob', outcome: 'demoted', demoted: true, stopped_inflight: 2 });
      onEvent({ type: 'done', summary });
    }
    return { type: 'done', summary };
  };
  let daRevokeAllResponder = async () => ({ ok: true, pass_epoch: 2 });
  let daApplyPassTTLResponder = async (days) => ({ ok: true, pass_ttl_days: days, updated: 3, active: 2, expired: 1 });
  const toasts = [];
  const confirms = [];
  const copied = [];
  const quickBlockCalls = [];
  const identityTraceCalls = [];
  const traceQueryCalls = [];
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
    openQuickBlockIPModal(ip, note) { quickBlockCalls.push({ ip, note }); },
    openIdentityTraceQuery(q, mode) { identityTraceCalls.push({ q, mode }); },
    openTraceQuery(opts) { traceQueryCalls.push(JSON.parse(JSON.stringify(opts))); },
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
      discordAuth: {
        users: async (qs, signal) => {
          daCalls.users.push({ qs, signal });
          return daUsersResponder(qs, signal);
        },
        revokeUser: async (discord_user_id) => {
          daCalls.revokeUser.push(discord_user_id);
          return { ok: true, token_version: 2, stopped_inflight: 2 };
        },
        banUser: async (discord_user_id, banned, note) => {
          daCalls.banUser.push({ discord_user_id, banned, note });
          return { ok: true };
        },
        setNote: async (discord_user_id, note) => {
          daCalls.setNote.push({ discord_user_id, note });
          return { ok: true };
        },
        resetProjects: async (discord_user_id) => {
          daCalls.resetProjects.push(discord_user_id);
          return { ok: true };
        },
        refreshUser: async (discord_user_id) => {
          daCalls.refreshUser.push(discord_user_id);
          return daRefreshUserResponder(discord_user_id);
        },
        refreshAll: async (onEvent, signal, intervalMs) => {
          daCalls.refreshAll.push({ onEvent, signal, intervalMs });
          return daRefreshAllResponder(onEvent, signal, intervalMs);
        },
        revokeAll: async () => {
          daCalls.revokeAll.push(true);
          return daRevokeAllResponder();
        },
        applyPassTTL: async (pass_ttl_days) => {
          daCalls.applyPassTTL.push(pass_ttl_days);
          return daApplyPassTTLResponder(pass_ttl_days);
        },
        events: async (limit, signal) => {
          daCalls.events.push({ limit, signal });
          return daEventsResponder(limit, signal);
        },
        check: async () => {
          daCalls.check.push(true);
          return daCheckResponder();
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
    daCalls,
    toasts,
    confirms,
    copied,
    quickBlockCalls,
    identityTraceCalls,
    traceQueryCalls,
    windowObj,
    dirtyRegistrations,
    setServerSettings: (next) => { serverSettings = next; },
    setDaUsersResponder: (fn) => { daUsersResponder = fn; },
    setDaEventsResponder: (fn) => { daEventsResponder = fn; },
    setDaCheckResponder: (fn) => { daCheckResponder = fn; },
    setDaRefreshUserResponder: (fn) => { daRefreshUserResponder = fn; },
    setDaRefreshAllResponder: (fn) => { daRefreshAllResponder = fn; },
    setDaRevokeAllResponder: (fn) => { daRevokeAllResponder = fn; },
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
  assert.match(html, /<option value="continue">继续（从上次尝试的下一个开始顺序轮询）<\/option>/);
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
    status_success_rate_include_canceled: true,
    default_server_url: 'https://gpp.custom.test',
    discord_auth: {
      enabled: false,
      client_id: '',
      redirect_url: '',
      guild_id: '',
      allowed_role_ids: [],
      role_match_mode: 'any',
      require_on_status_page: false,
      require_on_nickname_binding: true,
      show_header_when_unauthenticated: true,
      pass_ttl_days: 30,
      session_ttl_days: 7,
      allow_user_ids: [],
      outbound_mode: 'direct',
      max_concurrent_per_user: 0,
      max_projects_per_user: 0,
      custom_notice: '',
    },
  });
  assert.equal('prefill_public_key' in h.putSettingsCalls[0].public_service, false);
  assert.deepEqual(h.putExpressCalls[0], {
    enabled: true,
    private_enabled: true,
    private_path: 'hidden_gpp_01',
  });

  // Switching back to proxy and rotation mode 'continue' saves cleanly
  h.getEl('pubOutboundMode').value = 'proxy';
  h.getEl('pubProjectRotation').value = 'continue';
  assert.equal(await h.ctx.savePublicService(), true);
  assert.equal(h.putSettingsCalls[1].public_service.mode, 'proxy');
  assert.equal(h.putSettingsCalls[1].public_service.project_rotation, 'continue');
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
  h.getById('set_personal_project_rotation').value = 'continue';
  assert.equal(await h.ctx.savePersonalAccessSettings(), true);
  assert.deepEqual(h.putSettingsCalls[0], {
    personal_gateway_enabled: false,
    personal_send_priority_headers: true,
    express_race_mode: 'proxy',
    personal_project_rotation: 'continue',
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

test('API.discordAuth endpoints conform to backend contract', async () => {
  const calls = [];
  const ctx = vm.createContext({
    fetch: async (url, opts) => {
      calls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true }),
      };
    },
  });
  vm.runInContext(apiSource, ctx);

  await vm.runInContext("API.discordAuth.users('q=alice&status=active&page=2&limit=20')", ctx);
  await vm.runInContext("API.discordAuth.revokeUser('123456789012345678')", ctx);
  await vm.runInContext("API.discordAuth.banUser('123456789012345678', true, '违规共享')", ctx);
  await vm.runInContext("API.discordAuth.banUser('123456789012345678', false)", ctx);
  await vm.runInContext("API.discordAuth.setNote('123456789012345678', '熟人')", ctx);
  await vm.runInContext("API.discordAuth.resetProjects('123456789012345678')", ctx);
  await vm.runInContext("API.discordAuth.refreshUser('123456789012345678')", ctx);
  await vm.runInContext('API.discordAuth.revokeAll()', ctx);
  await vm.runInContext('API.discordAuth.applyPassTTL(7)', ctx);
  await vm.runInContext('API.discordAuth.events(100)', ctx);
  await vm.runInContext('API.discordAuth.check()', ctx);

  assert.equal(calls.length, 11);
  assert.equal(calls[0].url, '/api/admin/discord-auth/users?q=alice&status=active&page=2&limit=20');
  assert.equal(calls[1].url, '/api/admin/discord-auth/users/revoke');
  assert.deepEqual(JSON.parse(calls[1].opts.body), { discord_user_id: '123456789012345678' });
  assert.equal(calls[2].url, '/api/admin/discord-auth/users/ban');
  assert.deepEqual(JSON.parse(calls[2].opts.body), { discord_user_id: '123456789012345678', banned: true, note: '违规共享' });
  assert.deepEqual(JSON.parse(calls[3].opts.body), { discord_user_id: '123456789012345678', banned: false });
  assert.equal('note' in JSON.parse(calls[3].opts.body), false, 'banUser omits note when undefined');
  assert.equal(calls[4].url, '/api/admin/discord-auth/users/note');
  assert.deepEqual(JSON.parse(calls[4].opts.body), { discord_user_id: '123456789012345678', note: '熟人' });
  assert.equal(calls[5].url, '/api/admin/discord-auth/users/reset-projects');
  assert.deepEqual(JSON.parse(calls[5].opts.body), { discord_user_id: '123456789012345678' });
  assert.equal(calls[6].url, '/api/admin/discord-auth/users/refresh');
  assert.deepEqual(JSON.parse(calls[6].opts.body), { discord_user_id: '123456789012345678' });
  assert.equal(calls[7].url, '/api/admin/discord-auth/revoke-all');
  assert.equal(calls[7].opts.method, 'POST');
  assert.equal(calls[8].url, '/api/admin/discord-auth/apply-pass-ttl');
  assert.deepEqual(JSON.parse(calls[8].opts.body), { pass_ttl_days: 7 });
  assert.equal(calls[9].url, '/api/admin/discord-auth/events?limit=100');
  assert.equal(calls[10].url, '/api/admin/discord-auth/check');
  assert.equal(calls[10].opts.method, 'POST');

  // Verify streaming NDJSON parsing in API.discordAuth.refreshAll (including split chunks & 409 error)
  const enc = new TextEncoder();
  const chunks = [
    enc.encode('{"type":"progress","done":1,"total":2,"discord_user_id":"1","out'),
    enc.encode('come":"updated"}\n{"type":"done","summary":{"total":2,"processed":2,"updated":2}}\n'),
  ];
  let idx = 0;
  const streamEvents = [];
  const streamCtx = vm.createContext({
    TextDecoder,
    fetch: async (url, opts) => {
      assert.equal(url, '/api/admin/discord-auth/users/refresh-all');
      assert.equal(opts.method, 'POST');
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/x-ndjson' },
        body: {
          getReader() {
            return {
              async read() {
                if (idx >= chunks.length) return { done: true };
                return { done: false, value: chunks[idx++] };
              },
            };
          },
        },
      };
    },
  });
  vm.runInContext(apiSource, streamCtx);
  const streamAPI = vm.runInContext('API', streamCtx);
  const donePayload = await streamAPI.discordAuth.refreshAll(ev => streamEvents.push(ev));
  assert.equal(streamEvents.length, 2);
  assert.equal(streamEvents[0].outcome, 'updated');
  assert.equal(donePayload.summary.updated, 2);

  const conflictCtx = vm.createContext({
    fetch: async () => ({
      ok: false,
      status: 409,
      headers: { get: () => 'application/json' },
      json: async () => ({ error: '全员刷新任务正在进行中' }),
    }),
  });
  vm.runInContext(apiSource, conflictCtx);
  const conflictAPI = vm.runInContext('API', conflictCtx);
  await assert.rejects(() => conflictAPI.discordAuth.refreshAll(), /全员刷新任务正在进行中/);
});

test('Discord Auth config tab renders guide, handles masked/clear secret, validates snowflakes, and saves cleanly', async () => {
  const h = createPublicHarness({
    public_service: {
      enabled: false,
      default_server_url: 'https://pub.example.test',
      discord_auth: {
        enabled: false,
        client_id: '111111111111111111',
        client_secret_configured: true,
        client_secret_mask: 'ab12••••ef90',
        redirect_url: '',
        effective_redirect_url: 'https://pub.example.test/auth/discord/callback',
        guild_id: '222222222222222222',
        allowed_role_ids: ['333333333333333333', '444444444444444444'],
        role_match_mode: 'all',
        require_on_status_page: true,
        require_on_nickname_binding: true,
        pass_ttl_days: 15,
        session_ttl_days: 5,
        allow_user_ids: ['555555555555555555'],
        outbound_mode: 'proxy',
        max_concurrent_per_user: 3,
        max_projects_per_user: 4,
        custom_notice: '仅限成员使用',
        pass_epoch: 3,
      },
    },
  });

  await h.ctx.loadPublicService();

  // Tab 4 exists and no premature Discord data fetch while on access tab
  const rootHtml = h.getEl('page-public').innerHTML;
  assert.match(rootHtml, /data-pubtab="auth"[^>]*>身份验证（Discord）</);
  assert.match(rootHtml, /无需创建或邀请 Bot/);
  assert.equal(h.daCalls.users.length, 0);
  assert.equal(h.daCalls.events.length, 0);

  // Hydrated values: never puts plaintext secret into input; shows masked status & effective redirect preview
  assert.equal(h.getEl('daClientId').value, '111111111111111111');
  assert.equal(h.getEl('daClientSecret').value, '');
  assert.match(h.getEl('daSecretStatusText').innerHTML, /ab12••••ef90/);
  assert.equal(h.getEl('daEffectiveRedirectUrl').value, 'https://pub.example.test/auth/discord/callback');
  assert.equal(h.getEl('daPassEpochBadge').textContent, '全站批次 #3');
  assert.equal(h.getEl('daRoleMatchMode').value, 'all');
  assert.equal(h.getEl('daOutboundMode').value, 'proxy');
  assert.equal(h.getEl('daConfigCard').classList.contains('is-dimmed'), true);
  assert.match(h.getEl('daDisabledNotice').textContent, /公共服务总开关当前已关闭/);

  // Copy redirect URL preview
  h.ctx.copyDiscordRedirectUrl();
  assert.deepEqual(h.copied, ['https://pub.example.test/auth/discord/callback']);

  // Editing while master/discord disabled still saves cleanly (keeping secret when blank, deduplicating roles)
  h.getEl('daAllowedRoleIds').value = '333333333333333333, 666666666666666666\n333333333333333333';
  h.getEl('daAllowUserIds').value = '555555555555555555，777777777777777777';
  assert.equal(await h.ctx.savePublicService(), true);
  let savedDa = h.putSettingsCalls[0].public_service.discord_auth;
  assert.deepEqual(savedDa.allowed_role_ids, ['333333333333333333', '666666666666666666']);
  assert.deepEqual(savedDa.allow_user_ids, ['555555555555555555', '777777777777777777']);
  assert.equal('client_secret' in savedDa, false, 'leaving secret blank must keep existing secret');
  assert.equal('clear_client_secret' in savedDa, false);

  // Invalid snowflake in allowed_role_ids must be rejected
  h.getEl('daAllowedRoleIds').value = 'not-a-snowflake';
  assert.equal(await h.ctx.savePublicService(), false);
  assert.equal(h.putSettingsCalls.length, 1);
  h.getEl('daAllowedRoleIds').value = '333333333333333333';

  // Clearing secret while enabled must be rejected; clearing while disabled sends clear_client_secret: true
  h.getEl('daEnabled').checked = true;
  h.getEl('daClearClientSecret').checked = true;
  assert.equal(await h.ctx.savePublicService(), false);

  h.getEl('daEnabled').checked = false;
  assert.equal(await h.ctx.savePublicService(), true);
  savedDa = h.putSettingsCalls[1].public_service.discord_auth;
  assert.equal(savedDa.clear_client_secret, true);
  assert.equal('client_secret' in savedDa, false);
  assert.equal(h.getEl('daClearClientSecret').checked, false);

  // Setting a new secret + enabling Discord auth sends client_secret once and clears DOM input immediately
  h.getEl('pubEnabled').checked = true;
  h.getEl('daEnabled').checked = true;
  h.getEl('daClientSecret').value = 'new-discord-oauth-secret-xyz';
  h.ctx.syncPublicControlStates();
  assert.equal(h.getEl('daConfigCard').classList.contains('is-dimmed'), false);
  assert.equal(await h.ctx.savePublicService(), true);
  savedDa = h.putSettingsCalls[2].public_service.discord_auth;
  assert.equal(savedDa.enabled, true);
  assert.equal(savedDa.client_secret, 'new-discord-oauth-secret-xyz');
  assert.equal(h.getEl('daClientSecret').value, '', 'plaintext secret must be cleared from input after save');

  // Dynamic redirect URL preview updates on editing redirect_url
  h.getEl('daRedirectUrl').value = 'https://auth.example.test/auth/discord/callback';
  h.getEl('publicServiceForm').dispatch('input', { target: h.getEl('daRedirectUrl') });
  assert.equal(h.getEl('daEffectiveRedirectUrl').value, 'https://auth.example.test/auth/discord/callback');
  assert.equal(h.windowObj.hasUnsavedPublic, true);
});

test('Discord Auth operations, non-dirty filters, user table actions, project expansion & XSS escaping', async () => {
  const h = createPublicHarness({
    public_service: {
      enabled: true,
      discord_auth: {
        enabled: true,
        client_id: '111111111111111111',
        client_secret_configured: true,
        max_projects_per_user: 5,
        max_concurrent_per_user: 2,
        pass_epoch: 2,
      },
    },
  });

  const tenProjects = Array.from({ length: 10 }, (_, i) => ({
    project_id: i === 0 ? '<proj-xss>' : `proj-${i + 1}`,
    first_seen_at: 1700000000,
    last_seen_at: 1700001000,
    request_count: i + 1,
  }));

  let mockPassEpoch = 2;
  h.setDaUsersResponder(async () => ({
    ok: true,
    users: [
      {
        discord_user_id: '900000000000000001',
        username: 'alice<script>',
        global_name: 'Alice',
        guild_nick: '<b>爱丽丝</b>',
        display_name: '<b>爱丽丝</b>',
        avatar_url: 'javascript:alert(1)',
        status: 'active',
        effective_status: 'active',
        token_version: 3,
        pass_issued_at: 1700000000,
        deny_reason: '',
        verified_at: 1700000000,
        expires_at: 0,
        last_seen_at: 1700002000,
        note: '<img onerror=x>老熟人',
        active_concurrent: 1,
        project_count: 10,
        projects: tenProjects,
        requests_24h: 12,
        total_requests: 88,
        cost_usd_24h: 0.25,
        cost_cny_24h: 1.8,
        total_cost_usd: 4.5,
        total_cost_cny: 32.4,
      },
      {
        discord_user_id: '900000000000000002',
        username: 'bob',
        display_name: 'Bob',
        avatar_url: 'https://cdn.discordapp.com/avatars/2/abc.png',
        status: 'banned',
        effective_status: 'banned',
        token_version: 2,
        pass_issued_at: 0,
        deny_reason: '',
        verified_at: 1700000000,
        expires_at: 1702592000,
        last_seen_at: 0,
        note: '违规共享',
        active_concurrent: 0,
        project_count: 0,
        projects: [],
        requests_24h: 0,
        total_requests: 1,
        cost_usd_24h: 0,
        cost_cny_24h: 0,
        total_cost_usd: 0.01,
        total_cost_cny: 0.07,
      },
      {
        discord_user_id: '900000000000000003',
        username: 'charlie',
        display_name: 'Charlie',
        avatar_url: '',
        status: 'denied',
        effective_status: 'denied',
        token_version: 1,
        pass_issued_at: 0,
        deny_reason: 'missing_role',
        verified_at: 0,
        expires_at: 0,
        last_seen_at: 0,
        note: '',
        active_concurrent: 0,
        project_count: 0,
        projects: [],
        requests_24h: 0,
        total_requests: 0,
        cost_usd_24h: 0,
        cost_cny_24h: 0,
        total_cost_usd: 0,
        total_cost_cny: 0,
      },
    ],
    total: 42,
    page: 1,
    limit: 20,
    pass_epoch: mockPassEpoch,
    summary: { total: 42, active: 30, revoked: 5, denied: 2, banned: 4, expired: 1, no_projects: 11 },
  }));

  h.setDaEventsResponder(async () => ({
    ok: true,
    events: [
      {
        id: 1,
        ts: 1700002000,
        discord_user_id: '900000000000000001',
        username: 'alice<script>',
        event_type: 'login',
        success: true,
        reason_code: 'ok',
        detail: '<svg onload=1>验证成功',
        ip: '203.0.113.10',
      },
      {
        id: 2,
        ts: 1700002001,
        discord_user_id: '900000000000000002',
        username: 'bob',
        event_type: 'login_denied',
        success: false,
        reason_code: 'missing_role',
        detail: '缺少身份组',
        ip: '203.0.113.11',
      },
      {
        id: 3,
        ts: 1700002002,
        discord_user_id: '900000000000000001',
        username: 'alice',
        event_type: 'rotate_pass',
        success: true,
        reason_code: '',
        detail: 'self rotate',
        ip: '203.0.113.10',
      },
    ],
  }));

  h.setDaCheckResponder(async () => ({
    ok: false,
    effective_redirect_url: 'https://gpp.example.test/auth/discord/callback',
    checks: [
      { key: 'config_basic', label: 'Client ID / Secret', ok: true, message: '配置完整' },
      { key: 'discord_gateway', label: 'Discord API 连通性', ok: false, message: '<err>连接超时</err>' },
    ],
  }));

  await h.ctx.loadPublicService();
  h.ctx.switchPublicTab('auth');
  await settle();

  assert.equal(h.daCalls.users.length, 1);
  assert.equal(h.daCalls.events.length, 1);

  // Search, status filter, sort selector, events limit, and modal note input must NOT mark form dirty
  h.windowObj.hasUnsavedPublic = false;
  for (const id of ['daUserSearch', 'daUserStatusFilter', 'daUserSortBy', 'daEventsLimit', 'daModalNoteInput']) {
    h.getEl('publicServiceForm').dispatch('input', { target: h.getEl(id) });
    h.getEl('publicServiceForm').dispatch('change', { target: h.getEl(id) });
  }
  assert.equal(h.windowObj.hasUnsavedPublic, false, 'search/filter/sort/modal inputs must not mark public form dirty');

  // Verify summary pills, XSS escaping, safe avatar filtering, warning badge for >=10 projects, and audit log rendering
  const summaryHtml = h.getEl('daUsersSummary').innerHTML;
  assert.match(summaryHtml, /全部.*42/);
  assert.match(summaryHtml, /正常.*30/);
  assert.match(summaryHtml, /未通过.*2/);
  assert.match(summaryHtml, /已拉黑.*4/);
  assert.match(summaryHtml, /无项目.*11/);

  const tableHtml = h.getEl('daUsersTableBox').innerHTML;
  assert.ok(!tableHtml.includes('<b>爱丽丝</b>'));
  assert.ok(tableHtml.includes('&lt;b&gt;爱丽丝&lt;/b&gt;'));
  assert.ok(!tableHtml.includes('<img onerror=x>'));
  assert.ok(!tableHtml.includes('javascript:alert(1)'));
  assert.ok(tableHtml.includes('https://cdn.discordapp.com/avatars/2/abc.png'));
  assert.match(tableHtml, /da-proj-btn is-warn/);
  assert.ok(tableHtml.includes('永久有效'));
  assert.ok(tableHtml.includes('解除拉黑'));
  assert.ok(tableHtml.includes('要求重验'));
  assert.ok(!tableHtml.includes('踢出重验'));
  assert.match(tableHtml, /代理密码起效于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}/);
  assert.ok(tableHtml.includes('缺少所需身份组'));
  // Every user row renders the reset-projects button (disabled when project_count === 0)
  assert.equal((tableHtml.match(/data-da-action="reset-projects"/g) || []).length, 3);
  assert.equal((tableHtml.match(/data-da-action="reset-projects"[^>]*disabled/g) || []).length, 2);

  // Expand project list for user 1 and verify XSS escaping inside project chips
  h.ctx.toggleDiscordUserProjects('900000000000000001');
  const expandedHtml = h.getEl('daUsersTableBox').innerHTML;
  assert.ok(!expandedHtml.includes('<proj-xss>'));
  assert.ok(expandedHtml.includes('&lt;proj-xss&gt;'));
  assert.ok(expandedHtml.includes('proj-10'));

  // Verify audit log escaping, Chinese event labels, and quick-block IP buttons on valid IPs
  const eventsHtml = h.getEl('daEventsBox').innerHTML;
  assert.ok(!eventsHtml.includes('<svg onload=1>'));
  assert.ok(eventsHtml.includes('&lt;svg onload=1&gt;'));
  assert.ok(eventsHtml.includes('验证通过'));
  assert.ok(!eventsHtml.includes('>login<'), 'backend event_type "login" must map to Chinese label');
  assert.ok(eventsHtml.includes('验证拒绝'));
  assert.ok(eventsHtml.includes('作废旧代理密码'));
  assert.ok(eventsHtml.includes('203.0.113.10'));
  assert.ok(eventsHtml.includes('data-da-action="trace-ip" data-ip="203.0.113.10"'));
  assert.ok(eventsHtml.includes('追踪 IP'));
  assert.ok(eventsHtml.includes('data-da-action="quick-block-ip" data-ip="203.0.113.10"'));

  // Clicking trace-ip button on Discord audit event invokes openTraceQuery({ q, mode: 'ip' })
  h.getEl('publicTabAuth').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-da-action]') {
          return { dataset: { daAction: 'trace-ip', ip: '203.0.113.10' } };
        }
        return null;
      },
    },
  });
  assert.deepEqual(h.traceQueryCalls, [{ q: '203.0.113.10', mode: 'ip' }]);

  // Clicking quick-block button on Discord audit event invokes openQuickBlockIPModal
  h.getEl('publicTabAuth').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-da-action]') {
          return { dataset: { daAction: 'quick-block-ip', ip: '203.0.113.10', note: 'Discord 审计：验证通过' } };
        }
        return null;
      },
    },
  });
  assert.deepEqual(h.quickBlockCalls, [{ ip: '203.0.113.10', note: 'Discord 审计：验证通过' }]);

  // Empty / invalid IP in audit log must not render quick-block button
  h.setDaEventsResponder(async () => ({
    ok: true,
    events: [
      { id: 10, ts: 1700002010, event_type: 'login', success: true, ip: '2001:db8::9' },
      { id: 11, ts: 1700002011, event_type: 'login_failed', success: false, ip: '<bad-ip>' },
      { id: 12, ts: 1700002012, event_type: 'logout', success: true, ip: '' },
    ],
  }));
  await h.ctx.loadDiscordAuthEvents();
  const invalidIpHtml = h.getEl('daEventsBox').innerHTML;
  assert.ok(invalidIpHtml.includes('data-da-action="quick-block-ip" data-ip="2001:db8::9"'));
  assert.ok(!invalidIpHtml.includes('data-ip="&lt;bad-ip&gt;"'), 'invalid IP must not get a quick-block button');
  assert.ok(invalidIpHtml.includes('&lt;bad-ip&gt;'));
  for (const [evType, expectedLabel] of [
    ['login', '验证通过'],
    ['login_denied', '验证拒绝'],
    ['rotate_pass', '作废旧代理密码'],
    ['admin_revoke', '后台要求重验'],
    ['admin_ban', '后台拉黑'],
    ['admin_unban', '后台解除拉黑'],
    ['admin_reset_projects', '清空项目计数'],
    ['admin_revoke_all', '全员代理密码失效'],
    ['admin_apply_pass_ttl', '批量应用有效期'],
  ]) {
    assert.equal(h.ctx.formatDiscordEventType(evType), expectedLabel);
  }

  // Self-check renders escaped error messages
  await h.ctx.runDiscordAuthCheck();
  assert.equal(h.daCalls.check.length, 1);
  const checkHtml = h.getEl('daCheckResult').innerHTML;
  assert.ok(checkHtml.includes('存在异常项'));
  assert.ok(!checkHtml.includes('<err>'));
  assert.ok(checkHtml.includes('&lt;err&gt;连接超时&lt;/err&gt;'));

  // Revoke all passes uses extra anti-misclick guard: checkbox + double-click confirm
  h.setDaRevokeAllResponder(async () => {
    mockPassEpoch = 5;
    return { ok: true, pass_epoch: mockPassEpoch };
  });
  h.ctx.revokeAllDiscordPasses();
  assert.equal(h.getEl('daRevokeAllSubmitBtn').disabled, true, 'must be disabled before checkbox checked');
  await h.ctx.submitDiscordRevokeAllModal();
  assert.equal(h.daCalls.revokeAll.length, 0, 'unchecked submit must not trigger revokeAll');

  h.getEl('daRevokeAllCheck').checked = true;
  h.ctx.onDiscordRevokeAllCheckChange();
  assert.equal(h.getEl('daRevokeAllSubmitBtn').disabled, false);
  // First click only arms final confirmation
  await h.ctx.submitDiscordRevokeAllModal();
  assert.equal(h.daCalls.revokeAll.length, 0, 'first click must only arm second confirmation');
  assert.match(h.getEl('daRevokeAllSubmitBtn').textContent, /再次点击/);
  // Second click executes revokeAll
  await h.ctx.submitDiscordRevokeAllModal();
  await settle();
  assert.equal(h.daCalls.revokeAll.length, 1);
  assert.equal(h.getEl('daPassEpochBadge').textContent, '全站批次 #5');

  // Revoke single user, unban banned user, reset projects, edit note, and ban with note
  h.ctx.revokeDiscordUser('900000000000000001');
  await h.confirms.at(-1).onOk();
  assert.deepEqual(h.daCalls.revokeUser, ['900000000000000001']);

  h.ctx.unbanDiscordUser('900000000000000002');
  await h.confirms.at(-1).onOk();
  assert.deepEqual(h.daCalls.banUser[0], { discord_user_id: '900000000000000002', banned: false, note: undefined });

  h.ctx.resetDiscordUserProjects('900000000000000001');
  await h.confirms.at(-1).onOk();
  assert.deepEqual(h.daCalls.resetProjects, ['900000000000000001']);

  h.ctx.openDiscordNoteDialog('900000000000000001');
  assert.equal(h.getEl('daModalNoteInput').value, '<img onerror=x>老熟人');
  h.getEl('daModalNoteInput').value = '已核实成员';
  assert.equal(await h.ctx.submitDiscordUserModal(), true);
  assert.deepEqual(h.daCalls.setNote, [{ discord_user_id: '900000000000000001', note: '已核实成员' }]);

  h.ctx.openDiscordBanDialog('900000000000000001');
  assert.equal(h.getEl('daModalNoteInput').value, '');
  h.getEl('daModalNoteInput').value = '滥用并发';
  assert.equal(await h.ctx.submitDiscordUserModal(), true);
  assert.deepEqual(h.daCalls.banUser[1], { discord_user_id: '900000000000000001', banned: true, note: '滥用并发' });

  // Ban with empty note keeps existing note (passes undefined)
  h.ctx.openDiscordBanDialog('900000000000000001');
  assert.equal(h.getEl('daModalNoteInput').value, '');
  assert.equal(await h.ctx.submitDiscordUserModal(), true);
  assert.deepEqual(h.daCalls.banUser[2], { discord_user_id: '900000000000000001', banned: true, note: undefined });

  // Filter status (including no_projects), sorting + direction toggle, apply-pass-ttl immediate action, pagination, and search debounce
  h.ctx.setDiscordUserStatusFilter('no_projects');
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /status=no_projects/);
  assert.match(h.daCalls.users.at(-1).qs, /page=1/);

  h.ctx.onDiscordUserSortByChange('active_concurrent');
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /sort_by=active_concurrent/);
  assert.match(h.daCalls.users.at(-1).qs, /sort_dir=desc/);

  h.ctx.toggleDiscordUserSortDir();
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /sort_by=active_concurrent/);
  assert.match(h.daCalls.users.at(-1).qs, /sort_dir=asc/);
  assert.equal(h.getEl('btnDaUserSortDir').textContent, '↑ 升序');

  // Apply pass TTL immediately modal saves & recalculates
  h.getEl('daPassTtlDays').value = '7';
  h.ctx.openDiscordApplyPassTTLModal();
  assert.equal(h.getEl('daApplyTTLTarget').textContent, '7 天');
  assert.equal(await h.ctx.submitDiscordApplyPassTTLModal(), true);
  await settle();
  assert.deepEqual(h.daCalls.applyPassTTL, [7]);

  h.ctx.setDiscordUserStatusFilter('banned');
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /status=banned/);
  assert.match(h.daCalls.users.at(-1).qs, /page=1/);

  h.ctx.changeDiscordUsersPage(2);
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /page=2/);

  h.ctx.onDiscordUserSearchInput('alice');
  for (const [, t] of h.timers) t.fn();
  await settle();
  assert.match(h.daCalls.users.at(-1).qs, /q=alice/);
  assert.match(h.daCalls.users.at(-1).qs, /page=1/);

  h.ctx.onDiscordEventsLimitChange('100');
  await settle();
  assert.equal(h.daCalls.events.at(-1).limit, 100);
});

test('Discord user nicknames display (main row fold +N & expanded project chips), single refresh outcomes, and refresh-all NDJSON progress', async () => {
  const h = createPublicHarness({
    public_service: {
      enabled: true,
      discord_auth: { enabled: true, client_id: '111111111111111111', client_secret_configured: true },
    },
  });

  h.setDaUsersResponder(async () => ({
    ok: true,
    users: [
      {
        discord_user_id: '910000000000000001',
        username: 'alice',
        display_name: 'Alice',
        status: 'active',
        effective_status: 'active',
        has_oauth_token: true,
        nicknames: ['<星辰>', '月亮', '太阳', '星云'],
        project_count: 2,
        projects: [
          { project_id: 'proj-star', nickname: '<星辰>', first_seen_at: 1700000000, last_seen_at: 1700001000, request_count: 5 },
          { project_id: 'proj-bare', first_seen_at: 1700000000, last_seen_at: 1700001000, request_count: 1 },
        ],
      },
      {
        discord_user_id: '910000000000000002',
        username: 'bob',
        display_name: 'Bob',
        status: 'denied',
        effective_status: 'denied',
        has_oauth_token: false,
        nicknames: [],
        project_count: 0,
        projects: [],
      },
    ],
    total: 2,
    page: 1,
    limit: 20,
    pass_epoch: 1,
    summary: { total: 2, active: 1, revoked: 0, denied: 1, banned: 0, expired: 0, no_projects: 1 },
  }));

  await h.ctx.loadPublicService();
  h.ctx.switchPublicTab('auth');
  await settle();

  // Search placeholder mentions project nickname
  const rootHtml = h.getEl('page-public').innerHTML;
  assert.match(rootHtml, /关联项目昵称/);
  assert.match(rootHtml, /id="btnDaRefreshAll"/);

  // Main row displays 2 nicknames + "+2" folded pill with escaped full title; empty nicknames render nothing
  const tableHtml = h.getEl('daUsersTableBox').innerHTML;
  assert.ok(!tableHtml.includes('<星辰>'), 'nickname pills must escape HTML');
  assert.ok(tableHtml.includes('&lt;星辰&gt;'));
  assert.ok(tableHtml.includes('月亮'));
  assert.match(tableHtml, /da-nick-pill is-more[^>]*>\+2</);
  assert.ok(tableHtml.includes('太阳、星云'));
  assert.equal((tableHtml.match(/class="da-user-nicknames"/g) || []).length, 1, 'empty nicknames must not render noise row');
  assert.ok(tableHtml.includes('data-da-action="refresh-user"'));
  assert.ok(tableHtml.includes('暂无可刷新凭据'));

  // Expanded project chips show "昵称 (project_id)" when bound
  h.ctx.toggleDiscordUserProjects('910000000000000001');
  const expHtml = h.getEl('daUsersTableBox').innerHTML;
  assert.match(expHtml, /&lt;星辰&gt;<\/strong> \(<code class="font-mono">proj-star<\/code>\)/);
  assert.ok(expHtml.includes('data-project-id="proj-star"'));

  // Audit event Chinese labels for new refresh events
  assert.equal(h.ctx.formatDiscordEventType('admin_refresh_user'), '刷新用户状态');
  assert.equal(h.ctx.formatDiscordEventType('admin_refresh_demote'), '刷新降级作废');
  assert.equal(h.ctx.formatDiscordEventType('admin_refresh_all'), '全员刷新状态');

  // Single user refresh disables button while in-flight and handles all outcomes
  let resolvePending;
  h.setDaRefreshUserResponder(async () => new Promise(r => { resolvePending = r; }));
  const inflight = h.ctx.refreshDiscordUser('910000000000000001');
  assert.ok(h.getEl('daUsersTableBox').innerHTML.includes('刷新中…'));
  assert.equal(await h.ctx.refreshDiscordUser('910000000000000001'), false, 'duplicate concurrent click must be ignored');
  resolvePending({ ok: true, outcome: 'demoted', demoted: true, deny_reason: 'missing_role', stopped_inflight: 3 });
  assert.equal(await inflight, true);
  assert.match(h.toasts.at(-1).msg, /资格失效（缺少所需身份组），已降级为未通过，并已中止 3 个在途请求/);

  for (const [resp, expectRe, expectType] of [
    [{ ok: true, outcome: 'recovered_eligible', recovered_eligible: true }, /符合社区与身份组要求/, 'ok'],
    [{ ok: false, outcome: 'no_token' }, /缺少可刷新凭据/, 'err'],
    [{ ok: false, outcome: 'revoked_grant' }, /授权已撤销/, 'err'],
    [{ ok: false, outcome: 'failed', message: 'Discord 502' }, /Discord 502/, 'err'],
  ]) {
    h.setDaRefreshUserResponder(async () => resp);
    await h.ctx.refreshDiscordUser('910000000000000002');
    assert.match(h.toasts.at(-1).msg, expectRe);
    assert.equal(h.toasts.at(-1).type, expectType);
  }

  // Refresh all consumes NDJSON progress, updates progress UI, and shows summary toast
  const seenProgress = [];
  h.setDaRefreshAllResponder(async (onEvent) => {
    onEvent({ type: 'progress', done: 1, total: 2, discord_user_id: '910000000000000001', username: 'alice', outcome: 'updated' });
    seenProgress.push({
      hidden: h.getEl('daRefreshAllProgress').classList.contains('hidden'),
      text: h.getEl('daRefreshAllText').textContent,
      width: h.getEl('daRefreshAllFill').style.width,
    });
    const summary = { total: 2, processed: 2, updated: 1, demoted: 1, recovered_eligible: 0, no_token: 0, revoked_grant: 0, failed: 0, stopped_inflight: 2, cancelled: false };
    onEvent({ type: 'done', summary });
    return { type: 'done', summary };
  });
  const beforeUsersCalls = h.daCalls.users.length;
  const beforeEventsCalls = h.daCalls.events.length;
  assert.equal(await h.ctx.refreshAllDiscordUsers(), true);
  await settle();
  assert.equal(seenProgress[0].hidden, false);
  assert.equal(seenProgress[0].text, '正在刷新 1 / 2…');
  assert.equal(seenProgress[0].width, '50%');
  assert.equal(h.getEl('daRefreshAllProgress').classList.contains('hidden'), true);
  assert.match(h.toasts.at(-1).msg, /全员状态刷新完成（共 2 人）：已更新 1，降级 1（中止 2 个在途请求）/);
  assert.ok(h.daCalls.users.length > beforeUsersCalls, 'refreshAll must reload users');
  assert.ok(h.daCalls.events.length > beforeEventsCalls, 'refreshAll must reload audit events');

  // Cancel refresh-all triggers AbortSignal cleanly
  let observedSignal = null;
  h.setDaRefreshAllResponder(async (_onEvent, signal) => {
    observedSignal = signal;
    return new Promise((_resolve, reject) => {
      signal.addEventListener('abort', () => {
        const err = new Error('aborted');
        err.name = 'AbortError';
        reject(err);
      });
    });
  });
  const pendingAll = h.ctx.refreshAllDiscordUsers();
  h.ctx.cancelRefreshAllDiscordUsers();
  assert.equal(await pendingAll, false);
  assert.equal(observedSignal.aborted, true);
  assert.match(h.toasts.at(-1).msg, /已取消全员状态刷新/);
});

test('Discord refresh-all warning modal computes real-time duration estimate, sends interval_ms, handles rate-limit abort alert, and saves show_header_when_unauthenticated', async () => {
  // 1. API.discordAuth.refreshAll sends interval_ms in POST JSON body and stays backward compatible when omitted
  const apiBodies = [];
  const apiCtx = vm.createContext({
    TextDecoder,
    fetch: async (url, opts) => {
      assert.equal(url, '/api/admin/discord-auth/users/refresh-all');
      assert.equal(opts.method, 'POST');
      apiBodies.push(JSON.parse(opts.body));
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/x-ndjson' },
        text: async () => '{"type":"done","summary":{"total":1,"processed":1,"updated":1}}\n',
      };
    },
  });
  vm.runInContext(apiSource, apiCtx);
  const apiObj = vm.runInContext('API', apiCtx);
  await apiObj.discordAuth.refreshAll();
  await apiObj.discordAuth.refreshAll(null, undefined, 3500);
  assert.deepEqual(apiBodies, [{}, { interval_ms: 3500 }]);

  // 2. Load settings with show_header_when_unauthenticated=false and verify toggle + dirty + save
  const h = createPublicHarness({
    public_service: {
      enabled: true,
      discord_auth: {
        enabled: true,
        client_id: '111111111111111111',
        client_secret_configured: true,
        show_header_when_unauthenticated: false,
      },
    },
  });

  h.setDaUsersResponder(async () => ({
    ok: true,
    users: [],
    total: 50,
    page: 1,
    limit: 20,
    pass_epoch: 1,
    default_refresh_interval_ms: 2500,
    summary: { total: 50, active: 40, revoked: 2, denied: 3, banned: 1, expired: 4, no_projects: 5, has_token_count: 30 },
  }));

  await h.ctx.loadPublicService();
  assert.equal(h.getEl('daShowHeaderWhenUnauthenticated').checked, false, 'must load show_header_when_unauthenticated=false');
  const rootHtml = h.getEl('page-public').innerHTML;
  assert.match(rootHtml, /未登录时显示页面顶部栏/);
  assert.match(rootHtml, /openDiscordRefreshAllModal\(\)/, 'refresh-all button must open confirmation warning modal instead of starting immediately');
  assert.ok(!rootHtml.includes('傻瓜'), 'must not contain prohibited wording');

  h.getEl('daShowHeaderWhenUnauthenticated').checked = true;
  h.getEl('publicServiceForm').dispatch('change', { target: h.getEl('daShowHeaderWhenUnauthenticated') });
  assert.equal(h.windowObj.hasUnsavedPublic, true);
  assert.equal(await h.ctx.savePublicService(), true);
  assert.equal(h.putSettingsCalls[0].public_service.discord_auth.show_header_when_unauthenticated, true);

  // Switch to auth tab to populate summary.has_token_count and default_refresh_interval_ms
  h.ctx.switchPublicTab('auth');
  await settle();

  // Opening modal must NOT trigger refreshAll or mark form dirty
  h.windowObj.hasUnsavedPublic = false;
  h.ctx.openDiscordRefreshAllModal();
  assert.equal(h.daCalls.refreshAll.length, 0);
  assert.equal(h.getEl('daRefreshAllTotalCount').textContent, '50');
  assert.equal(h.getEl('daRefreshAllTokenCount').textContent, '30');
  assert.equal(h.getEl('daRefreshAllIntervalSec').value, '2.5');
  // 30 * (2.5 + 0.6) = 93s -> 约 1 分 33 秒
  assert.match(h.getEl('daRefreshAllEstimate').textContent, /约 1 分 33 秒/);

  // Changing interval updates real-time estimate and does NOT mark public form dirty
  h.getEl('daRefreshAllIntervalSec').value = '4';
  h.getEl('publicServiceForm').dispatch('input', { target: h.getEl('daRefreshAllIntervalSec') });
  h.ctx.updateDiscordRefreshAllEstimate();
  assert.equal(h.windowObj.hasUnsavedPublic, false, 'interval input inside refresh-all modal must not mark form dirty');
  // 30 * (4 + 0.6) = 138s -> 约 2 分 18 秒
  assert.match(h.getEl('daRefreshAllEstimate').textContent, /约 2 分 18 秒/);

  // Invalid interval disables submit button and shows error
  h.getEl('daRefreshAllIntervalSec').value = '0.1';
  h.ctx.updateDiscordRefreshAllEstimate();
  assert.equal(h.getEl('daRefreshAllSubmitBtn').disabled, true);
  assert.match(h.getEl('daRefreshAllError').textContent, /0\.5/);
  assert.equal(h.ctx.submitDiscordRefreshAllModal(), false);

  // Valid interval submits Math.round(sec * 1000) and displays prominent alert on aborted_rate_limit
  h.getEl('daRefreshAllIntervalSec').value = '3.5';
  h.ctx.updateDiscordRefreshAllEstimate();
  assert.equal(h.getEl('daRefreshAllSubmitBtn').disabled, false);
  h.setDaRefreshAllResponder(async (onEvent) => {
    const summary = {
      total: 50,
      processed: 12,
      updated: 9,
      demoted: 0,
      recovered_eligible: 0,
      no_token: 0,
      revoked_grant: 0,
      failed: 3,
      stopped_inflight: 0,
      cancelled: false,
      aborted_rate_limit: true,
    };
    if (typeof onEvent === 'function') onEvent({ type: 'done', summary });
    return { type: 'done', summary };
  });
  await h.ctx.submitDiscordRefreshAllModal();
  await settle();
  assert.equal(h.daCalls.refreshAll.length, 1);
  assert.equal(h.daCalls.refreshAll[0].intervalMs, 3500);
  assert.equal(h.toasts.at(-1).type, 'err');
  assert.match(h.toasts.at(-1).msg, /限流保护.*自动中止/);
  assert.equal(h.getEl('daRefreshAllRateLimitAlert').classList.contains('hidden'), false);
  assert.match(h.getEl('daRefreshAllRateLimitText').textContent, /限流保护/);

  // openDiscordUserSearch sets search query and reloads users with q=<uid>
  h.ctx.openDiscordUserSearch('999888777666555444');
  await settle();
  assert.equal(h.getEl('daUserSearch').value, '999888777666555444');
  assert.match(h.daCalls.users.at(-1).qs, /q=999888777666555444/);
});

test('public display tab renders status_success_rate_include_canceled toggle (default true), persists false, and Discord user management supports one-click identity trace jumps', async () => {
  const h = createPublicHarness({
    public_service: {
      enabled: true,
    },
  });
  await h.ctx.loadPublicService();

  const html = h.getEl('page-public').innerHTML;
  assert.match(html, /id="pubStatusSuccessRateIncludeCanceled"/);
  assert.match(html, /状态页成功率计入已取消请求（499）/);
  assert.match(html, /成功率（含取消）/);
  assert.match(html, /成功率（不含取消）/);
  assert.match(html, /请求非法/);
  assert.equal(html.includes('本地拦截'), false, 'public service UI must never use 本地拦截 wording');
  assert.equal(h.getEl('pubStatusSuccessRateIncludeCanceled').checked, true, 'toggle defaults to true when omitted');

  // Toggle off and save
  h.getEl('pubStatusSuccessRateIncludeCanceled').checked = false;
  assert.equal(await h.ctx.savePublicService(), true);
  assert.equal(h.putSettingsCalls.at(-1).public_service.status_success_rate_include_canceled, false);

  // Reload preserves false from server
  await h.ctx.loadPublicService();
  assert.equal(h.getEl('pubStatusSuccessRateIncludeCanceled').checked, false);

  // Discord user management renders trace buttons for both users and expanded projects
  h.setDaUsersResponder(async () => ({
    ok: true,
    users: [{
      discord_user_id: '900000000000000011',
      username: 'star_user',
      display_name: '星河玩家',
      status: 'active',
      effective_status: 'active',
      project_count: 1,
      projects: [{ project_id: 'gcp-star-01', nickname: '星河主号', request_count: 12, last_seen_at: 1735100000 }],
    }],
    total: 1,
    page: 1,
    limit: 20,
    pass_epoch: 1,
    summary: { total: 1, active: 1, revoked: 0, denied: 0, banned: 0, expired: 0, no_projects: 0 },
  }));
  h.ctx.switchPublicTab('auth');
  await settle();
  h.ctx.toggleDiscordUserProjects('900000000000000011');
  const tableHtml = h.getEl('daUsersTableBox').innerHTML;
  assert.ok(tableHtml.includes('data-da-action="trace-user"'));
  assert.ok(tableHtml.includes('data-da-action="trace-project"'));
  assert.ok(tableHtml.includes('data-project-id="gcp-star-01"'));

  // Clicking trace-user & trace-project triggers openIdentityTraceQuery with proper mode
  h.getEl('publicTabAuth').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-da-action]') {
          return { dataset: { daAction: 'trace-user', uid: '900000000000000011', traceQ: 'star_user' } };
        }
        return null;
      },
    },
  });
  h.getEl('publicTabAuth').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-da-action]') {
          return { dataset: { daAction: 'trace-project', projectId: 'gcp-star-01' } };
        }
        return null;
      },
    },
  });
  assert.deepEqual(h.identityTraceCalls, [
    { q: 'star_user', mode: 'nickname' },
    { q: 'gcp-star-01', mode: 'project_id' },
  ]);
});
