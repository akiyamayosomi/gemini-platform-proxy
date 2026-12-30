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

function createGatewayBlocksHarness(listResponder, clearResponder) {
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

  const listCalls = [];
  const clearCalls = [];
  const toasts = [];
  const copied = [];
  const confirms = [];
  const quickBlockCalls = [];
  const unblockCalls = [];
  const traceQueryCalls = [];

  const ctx = vm.createContext({
    $: getEl,
    document: {
      querySelectorAll: sel => (sel === '[data-dtab]' ? dTabs : []),
    },
    window: {},
    AbortController,
    esc: escapeHTML,
    setTimeout: fn => { fn(); return 1; },
    clearTimeout() {},
    toast: (msg, type) => toasts.push({ msg, type: type || 'info' }),
    copyText: text => copied.push(text),
    showConfirm: (opts, onOk) => { confirms.push(opts); if (onOk) onOk(); },
    openQuickBlockIPModal: (ip, note, onDone) => { quickBlockCalls.push({ ip, note, onDone }); },
    unblockIPWithConfirm: (ip, onDone) => { unblockCalls.push({ ip, onDone }); if (onDone) onDone(ip); },
    setPendingRecordTraceQuery: (opts) => { traceQueryCalls.push(JSON.parse(JSON.stringify(opts))); },
    loadLogs: () => {},
    stopLogsPolling: () => {},
    loadHTTPLog: () => {},
    AdminDirty: { register() {}, syncBar() {} },
    API: {
      settings: { get: async () => ({ settings: {} }), put: async () => ({ ok: true }) },
      gatewayBlocks: {
        list: async (params, signal) => {
          listCalls.push({ params: JSON.parse(JSON.stringify(params)), signal });
          return listResponder(params, signal);
        },
        clear: async (category) => {
          clearCalls.push(category);
          return clearResponder ? clearResponder(category) : { ok: true, category, deleted: 5 };
        },
      },
    },
  });
  ctx.window = ctx;

  vm.runInContext(readAsset('page-gateway-blocks.js'), ctx);
  vm.runInContext(readAsset('page-diagnostics.js'), ctx);
  return { ctx, getEl, dTabs, listCalls, clearCalls, toasts, copied, confirms, quickBlockCalls, unblockCalls, traceQueryCalls };
}

test('diagnostics blocks tab loads gateway block events, renders category chips, noise toggle, folded hit_count, IP quick-block/unblock, filters, pagination and clear confirmation', async () => {
  const sampleItems = [
    {
      id: 101,
      ts: 1735100000,
      last_ts: 1735100050,
      category: 'auth',
      error_code: 'invalid_api_key',
      status_code: 401,
      method: 'POST',
      path: '/v1/chat/completions?<xss>',
      client_ip: '203.0.113.9',
      ip_blocked: false,
      summary: '缺少或无效的服务密钥 <script>alert(1)</script>',
      hit_count: 7,
    },
    {
      id: 102,
      ts: 1735100020,
      last_ts: 1735100020,
      category: 'probe',
      error_code: 'probe_blocked',
      status_code: 403,
      method: 'GET',
      path: '/v1/dashboard/billing/credit_grants',
      client_ip: '198.51.100.77',
      ip_blocked: true,
      summary: '外部探测查额度已拦截',
      hit_count: 1,
    },
  ];
  const sampleCounts = {
    auth: 12,
    discord: 3,
    ip_blacklist: 4,
    probe: 6,
    rate_limit: 2,
    noise: 45,
  };

  const h = createGatewayBlocksHarness(async (params) => ({
    ok: true,
    items: sampleItems,
    total: 80,
    counts: sampleCounts,
    limit: params.limit || 50,
    offset: params.offset || 0,
  }));

  // 1. Switching diagnostics tab to 'blocks' mounts DOM and fetches default high-value view (include_noise=false)
  h.ctx.switchDiagnosticsTab('blocks');
  await settle();
  assert.equal(h.getEl('diagTabBlocks').classList.contains('hidden'), false);
  assert.equal(h.dTabs[4].getAttribute('aria-selected'), 'true');
  assert.equal(h.listCalls.length, 1);
  assert.equal(h.listCalls[0].params.category, '');
  assert.equal(h.listCalls[0].params.include_noise, false);

  // Category chips display high-value total (12+3+4+6+2 = 27) and hide noise chip until toggled
  const chipsHtml = h.getEl('gbCategoryChips').innerHTML;
  assert.ok(chipsHtml.includes('全部高价值'));
  assert.ok(chipsHtml.includes('27'));
  assert.ok(chipsHtml.includes('鉴权失败'));
  assert.ok(chipsHtml.includes('Discord 拦截'));
  assert.ok(chipsHtml.includes('IP 黑名单'));
  assert.ok(chipsHtml.includes('探测拦截'));
  assert.ok(chipsHtml.includes('全局并发'));
  assert.ok(!chipsHtml.includes('data-gb-cat="noise"'), 'noise chip stays hidden while includeNoise is false');
  assert.equal(h.getEl('gbNoiseCountBadge').textContent, '45');
  assert.equal(h.getEl('btnGbClearCategory').classList.contains('hidden'), true);

  // Table safely escapes XSS, shows folded hit_count ×7, and IP block/unblock controls
  const tableHtml = h.getEl('gbTableBox').innerHTML;
  assert.ok(!tableHtml.includes('<xss>'));
  assert.ok(tableHtml.includes('&lt;xss&gt;'));
  assert.ok(!tableHtml.includes('<script>alert(1)</script>'));
  assert.ok(tableHtml.includes('&lt;script&gt;alert(1)&lt;/script&gt;'));
  assert.ok(tableHtml.includes('×7'), 'folded hit_count > 1 must render folded badge');
  assert.ok(tableHtml.includes('data-gb-trace-ip="203.0.113.9"'));
  assert.ok(tableHtml.includes('追踪 IP'));
  assert.ok(tableHtml.includes('data-gb-block-ip="203.0.113.9"'));
  assert.ok(tableHtml.includes('data-gb-unblock-ip="198.51.100.77"'));
  assert.ok(tableHtml.includes('已拉黑'));

  // 2. Enabling noise toggle shows noise chip and re-fetches with include_noise=true
  h.ctx.toggleGatewayBlocksIncludeNoise(true);
  await settle();
  assert.equal(h.listCalls.at(-1).params.include_noise, true);
  assert.ok(h.getEl('gbCategoryChips').innerHTML.includes('data-gb-cat="noise"'));
  assert.ok(h.getEl('gbCategoryChips').innerHTML.includes('全部（含噪音）'));
  assert.ok(h.getEl('gbCategoryChips').innerHTML.includes('72'));

  // 3. Selecting noise category then turning off noise resets category back to high-value ''
  h.ctx.setGatewayBlocksCategory('noise');
  await settle();
  assert.equal(h.listCalls.at(-1).params.category, 'noise');
  assert.equal(h.getEl('btnGbClearCategory').classList.contains('hidden'), false);
  assert.equal(h.getEl('btnGbClearCategory').textContent, '清空噪音（404/405）');

  h.ctx.toggleGatewayBlocksIncludeNoise(false);
  await settle();
  assert.equal(h.listCalls.at(-1).params.category, '');
  assert.equal(h.listCalls.at(-1).params.include_noise, false);

  // 4. Filtering by IP, keyword & paginating
  h.getEl('gbFilterIP').value = '203.0.113.9';
  h.getEl('gbFilterKeyword').value = 'invalid_api_key';
  h.ctx.applyGatewayBlocksFilters();
  await settle();
  assert.equal(h.listCalls.at(-1).params.ip, '203.0.113.9');
  assert.equal(h.listCalls.at(-1).params.q, 'invalid_api_key');

  h.ctx.goGatewayBlocksPage(2);
  await settle();
  assert.equal(h.listCalls.at(-1).params.offset, 50);

  // 5. Clicking quick-block & unblock triggers modals/callbacks and refreshes table
  const listBeforeBlock = h.listCalls.length;
  h.getEl('diagTabBlocks').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-gb-block-ip]') {
          return { dataset: { gbBlockIp: '203.0.113.9', gbBlockNote: '门外拦截：鉴权失败' } };
        }
        return null;
      },
    },
  });
  assert.equal(h.quickBlockCalls.length, 1);
  assert.equal(h.quickBlockCalls[0].ip, '203.0.113.9');
  h.quickBlockCalls[0].onDone();
  await settle();
  assert.equal(h.listCalls.length, listBeforeBlock + 1);

  h.getEl('diagTabBlocks').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-gb-unblock-ip]') {
          return { dataset: { gbUnblockIp: '198.51.100.77' } };
        }
        return null;
      },
    },
  });
  await settle();
  assert.equal(h.unblockCalls.length, 1);
  assert.equal(h.unblockCalls[0].ip, '198.51.100.77');

  h.getEl('diagTabBlocks').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-gb-trace-ip]') {
          return { dataset: { gbTraceIp: '203.0.113.9' } };
        }
        return null;
      },
    },
  });
  assert.deepEqual(h.traceQueryCalls, [{ q: '203.0.113.9', mode: 'ip' }]);
  assert.equal(h.getEl('diagTabTrace').classList.contains('hidden'), false);
  h.ctx.switchDiagnosticsTab('blocks');
  await settle();

  // 6. Clear by category and clear all require dangerous confirmation
  h.ctx.setGatewayBlocksCategory('auth');
  await settle();
  h.ctx.clearGatewayBlocksCurrentCategory();
  await settle();
  assert.equal(h.clearCalls.at(-1), 'auth');
  assert.equal(h.confirms.at(-1).danger, true);

  h.ctx.clearGatewayBlocks('');
  await settle();
  assert.equal(h.clearCalls.at(-1), '');

  // Static hygiene checks
  const blocksSrc = readAsset('page-gateway-blocks.js');
  const adminHtml = readAsset('admin.html');
  assert.ok(adminHtml.includes('data-dtab="blocks"'));
  assert.ok(adminHtml.includes('id="diagTabBlocks"'));
  assert.ok(adminHtml.includes('<script src="page-gateway-blocks.js"></script>'));
  assert.ok(!blocksSrc.includes('傻瓜'));
  assert.ok(!blocksSrc.includes('本地拦截'));
  assert.doesNotMatch(blocksSrc, /[\u{1F300}-\u{1FAFF}]/u, 'page-gateway-blocks.js must not contain emoji');
});
