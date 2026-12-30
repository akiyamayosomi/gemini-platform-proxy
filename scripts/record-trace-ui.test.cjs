const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const readAsset = name => fs.readFileSync(path.join(assetsDir, name), 'utf8');

const settle = async () => {
  for (let i = 0; i < 6; i++) await new Promise(setImmediate);
};

function escapeHTML(value) {
  return String(value ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
  }[c]));
}

function makeFakeElement(id = '') {
  const classes = new Set();
  const attrs = {};
  const listeners = {};
  let html = '';
  return {
    id,
    value: '',
    checked: false,
    disabled: false,
    textContent: '',
    dataset: {},
    style: {},
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v ?? ''); },
    classList: {
      add: c => classes.add(c),
      remove: c => classes.delete(c),
      contains: c => classes.has(c),
      toggle(c, force) {
        if (force === undefined) {
          if (classes.has(c)) { classes.delete(c); return false; }
          classes.add(c); return true;
        }
        if (force) classes.add(c); else classes.delete(c);
        return !!force;
      },
    },
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return attrs[k]; },
    addEventListener(name, fn) { listeners[name] = fn; },
    dispatch(name, ev = {}) { if (listeners[name]) listeners[name](ev); },
    scrollIntoView() {},
  };
}

function createTraceHarness(traceResponder) {
  const elements = new Map();
  const getEl = sel => {
    const id = sel.startsWith('#') ? sel.slice(1) : sel;
    if (!elements.has(id)) elements.set(id, makeFakeElement(id));
    return elements.get(id);
  };
  const dTabs = ['runtime', 'http', 'retention', 'trace', 'blocks', 'ipblock'].map(name => {
    const b = makeFakeElement('dtab_' + name);
    b.dataset = { dtab: name };
    return b;
  });

  const traceCalls = [];
  const toasts = [];
  const copied = [];
  const goCalls = [];
  const discordJumps = [];
  const quickBlockCalls = [];
  const removeBlockCalls = [];
  let logStops = 0;

  const ctx = vm.createContext({
    $: getEl,
    document: {
      querySelectorAll: sel => (sel === '[data-dtab]' ? dTabs : []),
    },
    window: {},
    URL,
    AbortController,
    esc: escapeHTML,
    curPage: 'overview',
    toast: (msg, type) => toasts.push({ msg, type: type || 'info' }),
    copyText: (text) => copied.push(text),
    renderCurrencyHtml: (v, sym) => `<span class="money-val">${sym}${Number(v).toFixed(2)}</span>`,
    openDiscordUserSearch: uid => discordJumps.push(uid),
    openQuickBlockIPModal: (ip, note, onDone) => {
      quickBlockCalls.push({ ip, note, onDone });
    },
    showConfirm: (_opts, onOk) => onOk && onOk(),
    loadLogs: () => {},
    stopLogsPolling: () => { logStops++; },
    loadHTTPLog: () => {},
    AdminDirty: { register() {}, syncBar() {} },
    go(page, opts) {
      goCalls.push({ page, opts });
      ctx.curPage = page;
      if (opts && opts.tab) ctx.switchDiagnosticsTab(opts.tab);
      if (page === 'diagnostics') ctx.loadDiagnosticsCenter();
    },
    API: {
      settings: { get: async () => ({ settings: {} }), put: async () => ({ ok: true }) },
      records: {
        trace: async (q, optsOrSignal, maybeSignal) => {
          const isOpts = optsOrSignal && typeof optsOrSignal === 'object' && (
            'mode' in optsOrSignal || 'range' in optsOrSignal || 'from_ts' in optsOrSignal || 'to_ts' in optsOrSignal ||
            'outcome' in optsOrSignal || 'only_failed' in optsOrSignal || 'status_code' in optsOrSignal ||
            'model' in optsOrSignal || 'error_q' in optsOrSignal || 'include_noise' in optsOrSignal ||
            'limit' in optsOrSignal || 'offset' in optsOrSignal || 'signal' in optsOrSignal
          );
          const opts = isOpts ? Object.assign({}, optsOrSignal) : {};
          const signal = isOpts ? (optsOrSignal.signal || maybeSignal) : optsOrSignal;
          traceCalls.push({ q, opts, signal });
          return traceResponder(q, opts, signal);
        },
      },
      ipBlacklist: {
        remove: async (target) => {
          removeBlockCalls.push(target);
          return { ok: true, target, deleted: true };
        },
      },
    },
  });
  ctx.window = ctx;

  vm.runInContext(readAsset('page-trace.js'), ctx);
  vm.runInContext(readAsset('page-diagnostics.js'), ctx);
  return { ctx, getEl, dTabs, traceCalls, toasts, copied, goCalls, discordJumps, quickBlockCalls, removeBlockCalls, getLogStops: () => logStops };
}

test('API.records.trace calls /api/admin/records/trace with encoded q parameter', async () => {
  const calls = [];
  const ctx = vm.createContext({
    fetch: async (url, opts) => {
      calls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true, found: true }),
      };
    },
  });
  vm.runInContext(readAsset('api.js'), ctx);
  const res = await vm.runInContext("API.records.trace('  #12345  ')", ctx);
  assert.equal(res.found, true);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/admin/records/trace?q=%2312345');
});

test('openRecordTrace switches to diagnostics trace tab once, renders all 5 sections safely with XSS escaping, copy, jump and empty state', async () => {
  const sampleResp = {
    ok: true,
    found: true,
    message: '',
    query: { raw: '#12345', mode: 'record_id', record_id: 12345, req_id: '0123456789abcdef01234567' },
    in_flight: false,
    record: {
      id: 12345,
      ts: 1735100000,
      req_id: '0123456789abcdef01234567',
      model: 'gemini-2.5-pro',
      requested_model: 'gemini-2.5-pro-抗截断',
      family: 'text',
      api_key_name: 'key-main',
      useid: 'proj-alpha',
      discord_user_id: '912345678901234567',
      node_name: 'JP-01<img onerror=x>',
      node_uri: 'vless://secret-uuid@jp01.example.test:443#JP-01',
      streaming: true,
      response_mode: '增量',
      anti_truncate: true,
      anti_truncate_transport: 'tool-transport',
      tool_transport_audit: '{"takeover_mode":true,"enabled":true,"restored":true}',
      audit_fields: { takeover_mode: true, enabled: true, restored: true, search_grounding: true },
      integrity: 'complete',
      success: true,
      status_code: 200,
      error_reason: '',
      prompt_tokens: 1000,
      candidates_tokens: 500,
      total_tokens: 1500,
      total_ms: 4200,
      ttfb_ms: 800,
      upstream_ttfb_ms: 600,
      attempt_ttfb_ms: 550,
      output_ms: 3400,
      finish_reason: 'STOP',
      continuation_triggered: true,
      continuation_segments: 2,
      rate_limits: 3,
      channel: 'express',
      usage_source: 'upstream',
      cached_tokens: 200,
      thought_tokens: 120,
      tool_input_tokens: 30,
      cost_usd: 0.05,
      cost_cny: 0.36,
      exchange_rate: 7.2,
      personal_direct: false,
    },
    active: null,
    identity: {
      discord_user_id: '912345678901234567',
      discord_user: {
        discord_user_id: '912345678901234567',
        username: 'alice',
        global_name: 'Alice',
        guild_nick: '<b>小爱</b>',
        status: 'active',
        effective_status: 'active',
        note: '<script>note</script>',
        verified_at: 1735000000,
        expires_at: 1737592000,
        last_seen_at: 1735100000,
      },
      project_id: 'proj-alpha',
      project_nickname: '<星河>',
    },
    http_logs: [
      {
        id: 88,
        ts: 1735100000,
        request_id: '0123456789abcdef01234567',
        scope: 'request-diagnostic',
        is_diagnostic: true,
        node_uri: 'vless://secret-uuid@jp01.example.test:443',
        node_name: 'JP-01',
        peer_ip: '203.0.113.8',
        tcp_reused: true,
        http_version: 'HTTP/2.0',
        final_url: 'https://us-central1-aiplatform.googleapis.com/v1/models',
        request_headers: 'Authorization: [REDACTED]\nX-Test: <hdr>',
        request_body: '{"prompt":"<xss>"}',
        response_headers: 'Content-Type: application/json',
        response_body: '{"error":"rate limit"}',
        status_code: 429,
        success: false,
        error: 'HTTP 429 <err>',
        response_code: 429,
        response_result: 'RESOURCE_EXHAUSTED',
        elapsed_ms: 350,
      },
    ],
    race_logs: [
      { id: 1, ts: 1735099999, req_id: '0123456789abcdef01234567', node_name: 'SG-02', node_uri: 'vless://u@sg02.example.test:443', outcome: 'rate_limit', elapsed_ms: 210 },
      { id: 2, ts: 1735100000, req_id: '0123456789abcdef01234567', node_name: 'JP-01', node_uri: 'vless://u@jp01.example.test:443', outcome: 'win', elapsed_ms: 550 },
    ],
    runtime_logs: {
      matched: [
        { file: 'gpp-2026-12-26.log', line_number: 42, text: '2026/12/26 12:00:00 [WARN] req=0123456789abcdef01234567 <script>alert(1)</script>' },
      ],
      scanned_files: ['logs_latest.log', 'gpp-2026-12-26.log'],
      truncated: true,
      note: '超过单次上限已截断',
    },
  };

  let responder = async () => sampleResp;
  const h = createTraceHarness((q, signal) => responder(q, signal));

  // Cross-page jump via openRecordTrace('#12345') must execute exactly ONE trace query
  h.ctx.openRecordTrace('#12345');
  await settle();
  assert.equal(h.goCalls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(h.goCalls[0])), { page: 'diagnostics', opts: { tab: 'trace' } });
  assert.equal(h.traceCalls.length, 1, 'must not trigger duplicate trace lookup when entering diagnostics');
  assert.equal(h.traceCalls[0].q, '#12345');
  assert.equal(h.getEl('diagTabTrace').classList.contains('hidden'), false);
  assert.equal(h.getEl('diagTabRuntime').classList.contains('hidden'), true);
  assert.equal(h.dTabs[3].getAttribute('aria-selected'), 'true');
  assert.ok(h.getLogStops() >= 1, 'entering trace tab must stop runtime log polling');

  const html = h.getEl('traceResultContainer').innerHTML;
  // Section 1: Overview card
  assert.ok(html.includes('#12345'));
  assert.ok(html.includes('0123456789abcdef01234567'));
  assert.ok(html.includes('接管模式'));
  assert.ok(html.includes('长解码续传 (2 段)'));
  assert.ok(html.includes('联网搜索'));
  assert.ok(html.includes('jp01.example.test:443'));
  assert.ok(!html.includes('secret-uuid'), 'must never leak raw proxy URI credentials');
  assert.ok(!html.includes('<img onerror=x>'));
  assert.ok(html.includes('&lt;img onerror=x&gt;'));

  // Section 2: Identity card + jump to Discord user search
  assert.ok(!html.includes('<b>小爱</b>'));
  assert.ok(html.includes('&lt;b&gt;小爱&lt;/b&gt;'));
  assert.ok(!html.includes('<script>note</script>'));
  assert.ok(html.includes('&lt;星河&gt;'));
  assert.ok(html.includes('data-trace-discord-uid="912345678901234567"'));

  // Click delegation for Discord user jump & cached payload copy
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-discord-uid]') return { dataset: { traceDiscordUid: '912345678901234567' } };
        return null;
      },
    },
  });
  assert.deepEqual(h.discordJumps, ['912345678901234567']);

  // Section 3: Upstream HTTP & diagnostic logs (collapsed by default)
  assert.ok(html.includes('自动失败诊断'));
  assert.ok(html.includes('<details class="trace-payload-details">'));
  assert.ok(!html.includes('<details class="trace-payload-details" open'), 'HTTP headers/bodies must be collapsed by default');
  assert.ok(html.includes('&lt;xss&gt;'));

  const copyKeyMatch = html.match(/data-trace-copy-key="(http_0_88_req_b)"/);
  assert.ok(copyKeyMatch);
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-copy-key]') return { dataset: { traceCopyKey: copyKeyMatch[1] } };
        return null;
      },
    },
  });
  assert.equal(h.copied.at(-1), '{"prompt":"<xss>"}');

  // Section 4: Race logs table
  assert.ok(html.includes('SG-02'));
  assert.ok(html.includes('429 限流'));
  assert.ok(html.includes('胜出'));

  // Section 5: Runtime logs with scanned files, truncation badge & XSS escape
  assert.ok(html.includes('logs_latest.log、gpp-2026-12-26.log'));
  assert.ok(html.includes('结果已截断'));
  assert.ok(!html.includes('<script>alert(1)</script>'));
  assert.ok(html.includes('&lt;script&gt;alert(1)&lt;/script&gt;'));

  // Copy full JSON diagnostic summary
  assert.equal(h.getEl('btnTraceCopyJson').disabled, false);
  assert.equal(h.ctx.copyRecordTraceSummaryJSON(), true);
  const parsedCopy = JSON.parse(h.copied.at(-1));
  assert.equal(parsedCopy.record.id, 12345);

  // Not found empty state
  responder = async () => ({
    ok: true,
    found: false,
    message: '未找到编号 #999999 的请求记录',
    query: { raw: '#999999', mode: 'record_id', record_id: 999999, req_id: '' },
    in_flight: false,
    record: null,
    active: null,
    identity: { discord_user_id: '', discord_user: null, project_id: '', project_nickname: '' },
    http_logs: [],
    race_logs: [],
    runtime_logs: { matched: [], scanned_files: ['logs_latest.log'], truncated: false, note: '' },
  });
  await h.ctx.runRecordTraceSearch('#999999');
  const emptyHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(emptyHtml.includes('未查到相关记录'));
  assert.ok(emptyHtml.includes('未找到编号 #999999 的请求记录'));
  assert.equal(h.getEl('btnTraceCopyJson').disabled, true);

  // Clear resets input & renders initial hint
  h.ctx.clearRecordTrace();
  assert.equal(h.getEl('traceQueryInput').value, '');
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('输入记录编号、请求 ID、IP / 网段、项目 ID、昵称或节点名开始追踪'));

  // Static hygiene checks on admin.html and page-trace.js
  const adminHtml = readAsset('admin.html');
  assert.ok(adminHtml.includes('data-dtab="trace"'));
  assert.ok(adminHtml.includes('id="diagTabTrace"'));
  assert.ok(adminHtml.includes('id="traceModeSelect"'));
  for (const modeVal of ['auto', 'record_id', 'ip', 'project_id', 'nickname', 'node', 'global']) {
    assert.ok(adminHtml.includes(`value="${modeVal}"`), `traceModeSelect must include option ${modeVal}`);
  }
  assert.ok(adminHtml.includes('id="traceFilterBar"'));
  assert.ok(adminHtml.includes('id="traceRangeSelect"'));
  assert.ok(adminHtml.includes('id="traceOutcomeSelect"'));
  assert.ok(adminHtml.includes('id="traceStatusCodeInput"'));
  assert.ok(adminHtml.includes('id="traceModelFilterInput"'));
  assert.ok(adminHtml.includes('id="traceErrorKeywordInput"'));
  assert.ok(adminHtml.includes('id="btnTraceResetFilters"'));
  assert.ok(adminHtml.includes('<script src="page-trace.js"></script>'));
  const traceSrc = readAsset('page-trace.js');
  assert.ok(!traceSrc.includes('傻瓜'));
  assert.ok(!traceSrc.includes('本地拦截'), 'page-trace.js must use 请求非法 instead of 本地拦截');
  assert.doesNotMatch(traceSrc, /[\u{1F300}-\u{1FAFF}]/u, 'page-trace.js must not contain emoji');
});

test('record trace displays client_ip with copy, quick-block modal trigger, and unblock refresh when ip_blocked is true', async () => {
  let blockedState = false;
  const h = createTraceHarness(async () => ({
    ok: true,
    found: true,
    query: { raw: '#501', mode: 'record_id', record_id: 501, req_id: 'aaaa1111bbbb2222cccc3333' },
    in_flight: false,
    record: {
      id: 501,
      ts: 1735100020,
      started_at: 1735100010,
      req_id: 'aaaa1111bbbb2222cccc3333',
      model: 'gemini-2.5-pro',
      client_ip: '203.0.113.55',
      success: true,
      status_code: 200,
    },
    active: null,
    identity: {
      client_ip: '203.0.113.55',
      ip_blocked: blockedState,
      discord_user_id: '',
      discord_user: null,
      project_id: 'proj-501',
      project_nickname: '追踪测试',
    },
    http_logs: [],
    race_logs: [],
    runtime_logs: { matched: [], scanned_files: [], truncated: false, note: '' },
  }));

  await h.ctx.runRecordTraceSearch('#501');
  const htmlUnblocked = h.getEl('traceResultContainer').innerHTML;
  assert.ok(htmlUnblocked.includes('请求来源 IP'));
  assert.ok(htmlUnblocked.includes('203.0.113.55'));
  assert.ok(htmlUnblocked.includes('data-trace-copy-text="203.0.113.55"'));
  assert.ok(htmlUnblocked.includes('data-trace-block-ip="203.0.113.55"'));
  assert.ok(htmlUnblocked.includes('拉黑此 IP'));
  assert.ok(!htmlUnblocked.includes('已在黑名单'));

  // Clicking quick-block invokes openQuickBlockIPModal and its onDone refreshes trace result
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-block-ip]') {
          return { dataset: { traceBlockIp: '203.0.113.55', traceBlockNote: '记录追踪 #501' } };
        }
        return null;
      },
    },
  });
  assert.equal(h.quickBlockCalls.length, 1);
  assert.equal(h.quickBlockCalls[0].ip, '203.0.113.55');
  assert.equal(h.quickBlockCalls[0].note, '记录追踪 #501');

  blockedState = true;
  h.quickBlockCalls[0].onDone();
  await settle();
  const htmlBlocked = h.getEl('traceResultContainer').innerHTML;
  assert.ok(htmlBlocked.includes('已在黑名单'));
  assert.ok(htmlBlocked.includes('data-trace-unblock-ip="203.0.113.55"'));
  assert.ok(htmlBlocked.includes('解除拉黑'));

  // Clicking unblock calls API.ipBlacklist.remove and refreshes trace result
  blockedState = false;
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-unblock-ip]') {
          return { dataset: { traceUnblockIp: '203.0.113.55' } };
        }
        return null;
      },
    },
  });
  await settle();
  assert.deepEqual(h.removeBlockCalls, ['203.0.113.55']);
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('拉黑此 IP'));
});

test('API.records.trace encodes mode, only_failed, limit, offset and API.gatewayBlocks covers list & clear', async () => {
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
  vm.runInContext(readAsset('api.js'), ctx);

  await vm.runInContext("API.records.trace('星河', { mode: 'nickname', only_failed: true, limit: 25, offset: 50 })", ctx);
  assert.equal(calls[0].url, '/api/admin/records/trace?q=%E6%98%9F%E6%B2%B3&mode=nickname&only_failed=1&limit=25&offset=50');

  await vm.runInContext("API.gatewayBlocks.list({ category: 'auth', include_noise: true, ip: '1.2.3.4', q: 'key', limit: 20, offset: 40 })", ctx);
  assert.equal(calls[1].url, '/api/admin/gateway-blocks?category=auth&include_noise=1&ip=1.2.3.4&q=key&limit=20&offset=40');

  await vm.runInContext("API.gatewayBlocks.clear('probe')", ctx);
  assert.equal(calls[2].url, '/api/admin/gateway-blocks?category=probe');
  assert.equal(calls[2].opts.method, 'DELETE');

  await vm.runInContext("API.gatewayBlocks.clear('')", ctx);
  assert.equal(calls[3].url, '/api/admin/gateway-blocks');
  assert.equal(calls[3].opts.method, 'DELETE');
});

test('identity trace (kind=identity) renders profile summary, active requests, paginated history with 请求非法 badge, in-place drill-down and back-to-list restoration', async () => {
  const identityPage1 = {
    ok: true,
    found: true,
    kind: 'identity',
    message: '',
    query: { raw: '星河', mode: 'nickname', only_failed: false, limit: 2, offset: 0 },
    identity_summary: {
      matched_projects: [
        { project_id: 'proj-star-1', nickname: '星河<主号>', discord_user_id: '900000000000000088' },
        { project_id: 'proj-star-2', nickname: '星河备用', discord_user_id: '900000000000000088' },
      ],
      matched_discord_users: [
        {
          discord_user_id: '900000000000000088',
          username: 'star_dc',
          display_name: '阿星',
          status: 'active',
          effective_status: 'active',
          note: '白名单测试',
        },
      ],
      recent_ips: [
        { ip: '198.51.100.20', blocked: false },
        { ip: '198.51.100.21', blocked: true },
      ],
      stats: { total: 4, success: 1, errors: 1, canceled: 1, intercepted: 1, total_429: 2 },
    },
    active_requests: [
      {
        record_id: 8801,
        req_id: 'act000111222333444555666',
        started_at: 1735100200,
        elapsed_ms: 1500,
        model: 'gemini-2.5-pro',
        useid: 'proj-star-1',
        project_nickname: '星河<主号>',
        client_ip: '198.51.100.20',
        node_name: 'JP-01',
        status: '等待首包',
        success: null,
        express_attempts: 2,
        express_429: 1,
      },
    ],
    records: [
      {
        id: 7001,
        ts: 1735100100,
        started_at: 1735100098,
        req_id: 'rec700100000000000000001',
        model: 'gemini-2.5-pro',
        requested_model: 'gemini-2.5-pro-抗截断',
        useid: 'proj-star-1',
        client_ip: '198.51.100.20',
        success: false,
        local_intercept: true,
        status_code: 400,
        error_reason: 'HTTP 400 | 思考等级不受支持',
        total_ms: 12,
      },
      {
        id: 7002,
        ts: 1735100050,
        started_at: 1735100045,
        req_id: 'rec700200000000000000002',
        model: 'gemini-2.5-pro',
        useid: 'proj-star-2',
        client_ip: '198.51.100.21',
        ip_blocked: true,
        success: true,
        local_intercept: false,
        status_code: 200,
        error_reason: '',
        total_ms: 3200,
      },
    ],
    total: 4,
    limit: 2,
    offset: 0,
  };

  const singleRecord7001 = {
    ok: true,
    found: true,
    kind: 'single',
    query: { raw: '7001', mode: 'record_id', record_id: 7001, req_id: 'rec700100000000000000001' },
    in_flight: false,
    record: {
      id: 7001,
      ts: 1735100100,
      req_id: 'rec700100000000000000001',
      model: 'gemini-2.5-pro',
      success: false,
      local_intercept: true,
      status_code: 400,
      error_reason: 'HTTP 400 | 思考等级不受支持',
    },
    active: null,
    identity: { project_id: 'proj-star-1', project_nickname: '星河<主号>', client_ip: '198.51.100.20', ip_blocked: false },
    http_logs: [],
    race_logs: [],
    runtime_logs: { matched: [], scanned_files: [], truncated: false, note: '' },
  };

  const h = createTraceHarness(async (q, opts) => {
    if (q === '7001') return singleRecord7001;
    return Object.assign({}, identityPage1, {
      query: { raw: q, mode: opts.mode || 'nickname', only_failed: !!opts.only_failed, limit: 2, offset: opts.offset || 0 },
      offset: opts.offset || 0,
      limit: 2,
    });
  });

  // 1. Cross-page jump via openIdentityTraceQuery('星河', 'nickname') triggers exactly ONE query with mode='nickname'
  h.ctx.openIdentityTraceQuery('星河', 'nickname');
  await settle();
  assert.equal(h.traceCalls.length, 1);
  assert.equal(h.traceCalls[0].q, '星河');
  assert.equal(h.traceCalls[0].opts.mode, 'nickname');
  assert.equal(h.getEl('traceModeSelect').value, 'nickname');

  const idHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(idHtml.includes('身份与项目档案汇总'));
  assert.ok(idHtml.includes('proj-star-1'));
  assert.ok(idHtml.includes('星河&lt;主号&gt;'), 'project nickname must be HTML-escaped');
  assert.ok(idHtml.includes('阿星'));
  assert.ok(idHtml.includes('data-trace-discord-uid="900000000000000088"'));
  assert.ok(idHtml.includes('198.51.100.20'));
  assert.ok(idHtml.includes('data-trace-block-ip="198.51.100.20"'));
  assert.ok(idHtml.includes('data-trace-unblock-ip="198.51.100.21"'));
  assert.ok(idHtml.includes('请求非法'));
  assert.ok(!idHtml.includes('本地拦截'));
  assert.ok(idHtml.includes('当前匹配到的在途请求'));
  assert.ok(idHtml.includes('#8801'));
  assert.ok(idHtml.includes('#7001'));
  assert.ok(idHtml.includes('请求非法 (400)'));
  assert.ok(idHtml.includes('1 / 2'));

  // 2. Paginating to page 2 passes offset=2
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-page]') return { dataset: { tracePage: '2' }, disabled: false };
        return null;
      },
    },
  });
  await settle();
  assert.equal(h.traceCalls.at(-1).opts.offset, 2);

  // 3. Clicking #7001 drills down to single trace view with back-to-list button and 请求非法 badge
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-drill-q]') return { dataset: { traceDrillQ: '7001' } };
        return null;
      },
    },
  });
  await settle();
  assert.equal(h.traceCalls.at(-1).q, '7001');
  assert.equal(h.traceCalls.at(-1).opts.mode, 'record_id');
  const drillHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(drillHtml.includes('返回查询列表'));
  assert.ok(drillHtml.includes('请求总览'));
  assert.ok(drillHtml.includes('请求非法'));

  // 4. Clicking 返回查询列表 restores previous identity query results cleanly without extra fetch
  const callCountBeforeBack = h.traceCalls.length;
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-back-identity]') return { dataset: { traceBackIdentity: '1' } };
        return null;
      },
    },
  });
  assert.equal(h.traceCalls.length, callCountBeforeBack);
  assert.equal(h.getEl('traceQueryInput').value, '星河');
  assert.equal(h.getEl('traceModeSelect').value, 'nickname');
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('身份与项目档案汇总'));

  // 5. Selecting outcome=failed re-queries identity list with outcome='failed', only_failed=true and offset=0
  h.getEl('traceOutcomeSelect').value = 'failed';
  h.ctx.onTraceFilterChange();
  await settle();
  assert.equal(h.traceCalls.at(-1).opts.outcome, 'failed');
  assert.equal(h.traceCalls.at(-1).opts.only_failed, true);
  assert.equal(h.traceCalls.at(-1).opts.offset, 0);
});

test('API.records.trace encodes full filter parameters, global empty-q queries, and object-form invocation without URLSearchParams', async () => {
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
  vm.runInContext(readAsset('api.js'), ctx);

  await vm.runInContext(`API.records.trace('198.51.100.0/24', {
    mode: 'ip',
    range: '7d',
    from_ts: 1735000000,
    to_ts: 1735100000,
    outcome: 'upstream_failed',
    only_failed: true,
    status_code: 429,
    model: 'gemini-2.5-pro',
    error_q: 'RESOURCE EXHAUSTED',
    include_noise: true,
    limit: 30,
    offset: 60,
  })`, ctx);
  assert.equal(
    calls[0].url,
    '/api/admin/records/trace?q=198.51.100.0%2F24&mode=ip&range=7d&from_ts=1735000000&to_ts=1735100000&outcome=upstream_failed&only_failed=1&status_code=429&model=gemini-2.5-pro&error_q=RESOURCE%20EXHAUSTED&include_noise=1&limit=30&offset=60',
  );

  // Empty q global filter omits q parameter
  await vm.runInContext(`API.records.trace('', { mode: 'global', range: '24h', outcome: 'intercepted', status_code: 400 })`, ctx);
  assert.equal(calls[1].url, '/api/admin/records/trace?mode=global&range=24h&outcome=intercepted&status_code=400');

  // Object-form invocation works cleanly
  await vm.runInContext(`API.records.trace({ q: 'JP-01', mode: 'node', include_noise: false, limit: 20 })`, ctx);
  assert.equal(calls[2].url, '/api/admin/records/trace?q=JP-01&mode=node&include_noise=0&limit=20');
});

test('IP/CIDR 4-source panorama (kind=ip) renders profile, blacklist rules, active/history/blocks/discord subtabs, noise toggle, CIDR expand-all, and block/unblock auto-refresh', async () => {
  let blockedFlag = true;
  const makeIPResp = (q, opts) => ({
    ok: true,
    found: true,
    kind: 'ip',
    message: '',
    query: {
      raw: q,
      mode: 'ip',
      range: opts.range || '',
      effective_range: opts.range === 'all' ? 'all' : '7d',
      include_noise: !!opts.include_noise,
      limit: 50,
      offset: opts.offset || 0,
    },
    ip_summary: {
      target: q,
      is_cidr: q.includes('/'),
      blocked: blockedFlag,
      blacklist_rules: blockedFlag ? [
        { target: '198.51.100.10', is_cidr: false, note: '旧过期规则', expires_at: 1700000000, active: false, hit_count: 1 },
        { target: '198.51.100.0/24', is_cidr: true, note: '网段封禁<xss>', expires_at: 0, active: true, hit_count: 42 },
      ] : [],
      effective_range: opts.range === 'all' ? 'all' : '7d',
      matched_projects: [
        { project_id: 'proj-ip-1', nickname: '风铃<测试>', discord_user_id: '900000000000000099' },
      ],
      matched_discord_users: [
        { discord_user_id: '900000000000000099', username: 'wind_dc', display_name: '风铃', status: 'active', effective_status: 'active', note: '观察中' },
      ],
      recent_ips: [
        { ip: '198.51.100.10', blocked: blockedFlag },
        { ip: '198.51.100.11', blocked: false },
      ],
      stats: { total: 10, success: 6, errors: 2, canceled: 1, intercepted: 1, total_429: 3, avg_first_ms: 420, truncated_scan: q.includes('/') },
      block_counts: { auth: 5, discord: 1, ip_blacklist: 4, probe: 2, rate_limit: 0, noise: 18 },
      block_total: opts.include_noise ? 30 : 12,
      discord_event_total: 2,
    },
    active_requests: [
      {
        record_id: 9101,
        req_id: 'ipact0001112223334445556',
        started_at: 1735100300,
        elapsed_ms: 900,
        model: 'gemini-2.5-pro',
        useid: 'proj-ip-1',
        project_nickname: '风铃<测试>',
        client_ip: '198.51.100.10',
        node_name: 'JP-02',
        status: '等待首包',
        success: null,
      },
    ],
    records: [
      {
        id: 9001,
        ts: 1735100250,
        started_at: 1735100248,
        req_id: 'iprec9001000000000000001',
        model: 'gemini-2.5-pro',
        useid: 'proj-ip-1',
        project_nickname: '风铃<测试>',
        node_name: 'JP-02',
        client_ip: '198.51.100.10',
        ip_blocked: blockedFlag,
        success: false,
        local_intercept: true,
        status_code: 400,
        error_reason: 'HTTP 400 | 非法模型参数',
        total_ms: 8,
      },
    ],
    total: 1,
    limit: 50,
    offset: 0,
    gateway_blocks: [
      {
        id: 301,
        ts: 1735100200,
        last_ts: 1735100240,
        category: 'auth',
        error_code: 'invalid_api_key',
        status_code: 401,
        method: 'POST',
        path: '/v1/chat/completions',
        client_ip: '198.51.100.10',
        ip_blocked: blockedFlag,
        summary: '鉴权失败 <script>bad()</script>',
        hit_count: 9,
      },
    ],
    discord_events: [
      {
        id: 401,
        ts: 1735100100,
        discord_user_id: '900000000000000099',
        username: 'wind_dc',
        event_type: 'login_denied',
        success: false,
        reason_code: 'missing_role',
        detail: '缺少身份组 <svg/onload=1>',
        ip: '198.51.100.10',
      },
    ],
  });

  const h = createTraceHarness(async (q, opts) => makeIPResp(q, opts));

  // 1. Open CIDR panorama via openTraceQuery
  h.ctx.openTraceQuery({ q: '198.51.100.0/24', mode: 'ip' });
  await settle();
  assert.equal(h.traceCalls.length, 1);
  assert.equal(h.traceCalls[0].q, '198.51.100.0/24');
  assert.equal(h.traceCalls[0].opts.mode, 'ip');
  assert.equal(h.traceCalls[0].opts.range, undefined, 'default CIDR query omits range so backend applies 7d safe window');

  const html = h.getEl('traceResultContainer').innerHTML;
  assert.ok(html.includes('IP / 网段四源全景档案'));
  assert.ok(html.includes('CIDR 网段'));
  assert.ok(html.includes('生效时间窗：近 7 天'));
  assert.ok(html.includes('扩展至全部时间'));
  assert.ok(html.includes('CIDR 网段扫描已达安全行数上限'));
  assert.ok(html.includes('网段内近期活跃 IP'));
  assert.ok(html.includes('198.51.100.11'));
  assert.ok(html.includes('网段封禁&lt;xss&gt;'));
  assert.ok(!html.includes('<xss>'));
  assert.ok(html.includes('风铃&lt;测试&gt;'));
  assert.ok(html.includes('×9'));
  assert.ok(html.includes('&lt;script&gt;bad()&lt;/script&gt;'));
  assert.ok(!html.includes('<script>bad()</script>'));
  assert.ok(html.includes('验证拒绝'));
  assert.ok(html.includes('&lt;svg/onload=1&gt;'));
  assert.ok(!html.includes('本地拦截'));

  // 2. Clicking "扩展至全部时间" sends explicit range='all'
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-expand-range]') return { dataset: { traceExpandRange: 'all' } };
        return null;
      },
    },
  });
  await settle();
  assert.equal(h.traceCalls.at(-1).opts.range, 'all');

  // 3. Switching IP subtab to 'blocks' focuses gateway blocks only, and toggling noise re-fetches with include_noise=true
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-ip-tab]') return { dataset: { traceIpTab: 'blocks' } };
        return null;
      },
    },
  });
  const blocksOnlyHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(blocksOnlyHtml.includes('门外拦截记录'));
  assert.ok(!blocksOnlyHtml.includes('业务请求历史'));
  assert.ok(!blocksOnlyHtml.includes('Discord 认证审计事件'));

  h.getEl('traceResultContainer').dispatch('change', {
    target: { id: 'traceIPIncludeNoiseCheck', checked: true },
  });
  await settle();
  assert.equal(h.traceCalls.at(-1).opts.include_noise, true);
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('(30 条)'));

  // 4. Single IP query picks the active rule ('198.51.100.0/24') rather than expired rule for top unblock button, and refreshes after unblock
  await h.ctx.runRecordTraceSearch('198.51.100.10', { mode: 'ip' });
  await settle();
  const singleIpHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(singleIpHtml.includes('data-trace-unblock-ip="198.51.100.0/24"'));

  blockedFlag = false;
  h.getEl('traceResultContainer').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-trace-unblock-ip]') return { dataset: { traceUnblockIp: '198.51.100.0/24' } };
        return null;
      },
    },
  });
  await settle();
  assert.deepEqual(h.removeBlockCalls, ['198.51.100.0/24']);
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('未在黑名单'));
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('拉黑此 IP'));
});

test('node view (kind=node), global filter view (kind=global), validation guards, and identity Discord events + stale back-context refresh', async () => {
  const h = createTraceHarness(async (q, opts) => {
    if (opts.mode === 'record_id' && q === '8001') {
      return {
        ok: true,
        found: true,
        kind: 'single',
        query: { raw: '8001', mode: 'record_id', record_id: 8001, req_id: 'n80010000000000000000001' },
        in_flight: false,
        record: { id: 8001, ts: 1735100500, req_id: 'n80010000000000000000001', model: 'gemini-2.5-pro', client_ip: '203.0.113.88', success: false, status_code: 429 },
        active: null,
        identity: { client_ip: '203.0.113.88', ip_blocked: true },
        http_logs: [],
        race_logs: [],
        runtime_logs: { matched: [], scanned_files: [], truncated: false, note: '' },
      };
    }
    if (opts.mode === 'node') {
      return {
        ok: true,
        found: true,
        kind: 'node',
        query: { raw: q, mode: 'node', range: opts.range || '24h', limit: 50, offset: 0 },
        node_summary: {
          keyword: q,
          matched_nodes: ['JP-01', 'JP-02'],
          stats: { total: 20, success: 15, errors: 3, canceled: 1, intercepted: 1, total_429: 7, avg_first_ms: 680 },
        },
        active_requests: [],
        records: [
          { id: 8001, ts: 1735100500, model: 'gemini-2.5-pro', node_name: 'JP-01', client_ip: '203.0.113.88', success: false, status_code: 429, error_reason: 'HTTP 429', total_ms: 1200 },
        ],
        total: 1,
        limit: 50,
        offset: 0,
      };
    }
    if (opts.mode === 'global') {
      return {
        ok: true,
        found: true,
        kind: 'global',
        query: { raw: '', mode: 'global', range: opts.range || '24h', outcome: opts.outcome || '', status_code: opts.status_code || 0, model: opts.model || '', error_q: opts.error_q || '', limit: 50, offset: 0 },
        global_summary: {
          stats: { total: 5, success: 0, errors: 5, canceled: 0, intercepted: 0, total_429: 5, avg_first_ms: 510 },
        },
        active_requests: [],
        records: [
          { id: 8001, ts: 1735100500, model: 'gemini-2.5-pro', node_name: 'JP-01', client_ip: '203.0.113.88', success: false, status_code: 429, error_reason: 'RESOURCE_EXHAUSTED', total_ms: 950 },
        ],
        total: 1,
        limit: 50,
        offset: 0,
      };
    }
    return {
      ok: true,
      found: true,
      kind: 'identity',
      query: { raw: q, mode: 'nickname', limit: 50, offset: 0 },
      identity_summary: {
        matched_projects: [{ project_id: 'proj-ev', nickname: '审计用户' }],
        matched_discord_users: [{ discord_user_id: '900000000000000077', username: 'audit_u', display_name: '审计用户', status: 'active', effective_status: 'active' }],
        recent_ips: [],
        stats: { total: 1, success: 1, errors: 0, canceled: 0, intercepted: 0, total_429: 0 },
      },
      active_requests: [],
      records: [],
      total: 0,
      limit: 50,
      offset: 0,
      discord_events: [
        { id: 9, ts: 1735100400, discord_user_id: '900000000000000077', username: 'audit_u', event_type: 'login', success: true, reason_code: 'ok', detail: 'OAuth 成功', ip: '203.0.113.88' },
      ],
      discord_event_total: 1,
    };
  });

  // 1. Validation: custom from_ts > to_ts rejected; invalid status_code rejected
  h.getEl('traceRangeSelect').value = 'custom';
  h.getEl('traceFromTime').value = '2026-12-30T12:00';
  h.getEl('traceToTime').value = '2026-12-30T10:00';
  assert.equal(await h.ctx.runRecordTraceSearch(''), false);
  assert.match(h.toasts.at(-1).msg, /起始时间不能晚于结束时间/);

  h.getEl('traceRangeSelect').value = '24h';
  h.getEl('traceStatusCodeInput').value = '999';
  assert.equal(await h.ctx.runRecordTraceSearch(''), false);
  assert.match(h.toasts.at(-1).msg, /100–599/);

  // 2. Empty query + active filters auto-upgrades to mode='global'
  h.getEl('traceModeSelect').value = 'auto';
  h.getEl('traceRangeSelect').value = '24h';
  h.getEl('traceOutcomeSelect').value = 'upstream_failed';
  h.getEl('traceStatusCodeInput').value = '429';
  h.getEl('traceModelFilterInput').value = 'gemini-2.5-pro';
  h.getEl('traceErrorKeywordInput').value = 'RESOURCE_EXHAUSTED';
  assert.equal(await h.ctx.runRecordTraceSearch(''), true);
  const gCall = h.traceCalls.at(-1);
  assert.equal(gCall.opts.mode, 'global');
  assert.equal(gCall.opts.range, '24h');
  assert.equal(gCall.opts.outcome, 'upstream_failed');
  assert.equal(gCall.opts.status_code, 429);
  assert.equal(gCall.opts.model, 'gemini-2.5-pro');
  assert.equal(gCall.opts.error_q, 'RESOURCE_EXHAUSTED');
  const gHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(gHtml.includes('全局条件检索汇总'));
  assert.ok(gHtml.includes('HTTP 429'));
  assert.ok(gHtml.includes('模型含「gemini-2.5-pro」'));
  assert.ok(gHtml.includes('错误含「RESOURCE_EXHAUSTED」'));

  // 3. Reset filters clears filter DOM and re-queries global
  h.ctx.resetRecordTraceFilters();
  await settle();
  assert.equal(h.getEl('traceRangeSelect').value, 'all');
  assert.equal(h.getEl('traceOutcomeSelect').value, '');
  assert.equal(h.getEl('traceStatusCodeInput').value, '');
  assert.equal(h.getEl('traceModelFilterInput').value, '');
  assert.equal(h.getEl('traceErrorKeywordInput').value, '');

  // 4. Node mode renders matched nodes, stats (including avg_first_ms), drills down to #8001, unblocks IP, and returning refreshes stale list
  h.ctx.openTraceQuery({ q: 'JP-', mode: 'node', range: '24h', status_code: '429' });
  await settle();
  const nCall = h.traceCalls.at(-1);
  assert.equal(nCall.q, 'JP-');
  assert.equal(nCall.opts.mode, 'node');
  assert.equal(nCall.opts.range, '24h');
  assert.equal(nCall.opts.status_code, 429);
  const nHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(nHtml.includes('出口节点诊断档案'));
  assert.ok(nHtml.includes('JP-01'));
  assert.ok(nHtml.includes('JP-02'));
  assert.ok(nHtml.includes('680 ms'));
  assert.ok(nHtml.includes('78.9%'), 'success rate excludes intercepted requests from denominator: 15/(20-1)=78.9%');

  // Drill down to #8001, unblock IP (marks backContext stale), then click back -> triggers refresh with restored filters
  h.getEl('traceResultContainer').dispatch('click', {
    target: { closest: sel => (sel === 'button[data-trace-drill-q]' ? { dataset: { traceDrillQ: '8001' } } : null) },
  });
  await settle();
  assert.ok(h.getEl('traceResultContainer').innerHTML.includes('返回查询列表'));

  h.getEl('traceResultContainer').dispatch('click', {
    target: { closest: sel => (sel === 'button[data-trace-unblock-ip]' ? { dataset: { traceUnblockIp: '203.0.113.88' } } : null) },
  });
  await settle();

  const callsBeforeBack = h.traceCalls.length;
  h.getEl('traceResultContainer').dispatch('click', {
    target: { closest: sel => (sel === 'button[data-trace-back-identity]' ? { dataset: { traceBackIdentity: '1' } } : null) },
  });
  await settle();
  assert.equal(h.traceCalls.length, callsBeforeBack + 1, 'stale backContext after IP unblock must refresh list on return');
  assert.equal(h.traceCalls.at(-1).q, 'JP-');
  assert.equal(h.traceCalls.at(-1).opts.mode, 'node');
  assert.equal(h.traceCalls.at(-1).opts.status_code, 429);
  assert.equal(h.getEl('traceStatusCodeInput').value, '429');

  // 5. Identity view renders recent Discord audit events section
  await h.ctx.runRecordTraceSearch('审计用户', { mode: 'nickname', range: 'all', statusCode: '' });
  await settle();
  const idEvHtml = h.getEl('traceResultContainer').innerHTML;
  assert.ok(idEvHtml.includes('近期 Discord 审计事件'));
  assert.ok(idEvHtml.includes('验证通过'));
  assert.ok(idEvHtml.includes('OAuth 成功'));
});
