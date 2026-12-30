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
    open: false,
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
    showModal() { this.open = true; },
    close() { this.open = false; if (listeners.close) listeners.close(); },
    scrollIntoView() {},
  };
}

function createIPBlockHarness(handlers = {}) {
  const elements = new Map();
  const getEl = (sel) => {
    const id = sel.startsWith('#') ? sel.slice(1) : sel;
    if (!elements.has(id)) elements.set(id, makeFakeElement(id));
    return elements.get(id);
  };
  const dTabs = ['runtime', 'http', 'retention', 'trace', 'ipblock'].map(name => {
    const b = makeFakeElement('dtab_' + name);
    b.dataset = { dtab: name };
    return b;
  });

  const listCalls = [];
  const addCalls = [];
  const removeCalls = [];
  const toasts = [];
  const confirms = [];
  const copied = [];
  const traceQueryCalls = [];
  const timers = new Map();
  let nextTimer = 0;
  let logStops = 0;

  let listResponder = handlers.list || (async () => ({
    ok: true,
    admin_ip: '198.51.100.88',
    summary: { total: 2, active: 1, expired: 1, total_hits: 37 },
    items: [
      {
        target: '203.0.113.10',
        is_cidr: false,
        note: '<script>scanner</script>',
        expires_at: 0,
        active: true,
        hit_count: 35,
        last_hit_at: 1735100000,
        created_at: 1735000000,
      },
      {
        target: '198.51.100.0/24',
        is_cidr: true,
        note: '临时网段封禁',
        expires_at: 1700000000,
        active: false,
        hit_count: 2,
        last_hit_at: 1699990000,
        created_at: 1699900000,
      },
    ],
  }));

  let addResponder = handlers.add || (async (payload) => ({
    ok: true,
    item: { target: payload.target || (payload.targets && payload.targets[0]) || '' },
    items: [],
    stopped_inflight: 3,
    matches_self: false,
    admin_ip: '198.51.100.88',
  }));

  let removeResponder = handlers.remove || (async (target) => ({ ok: true, target, deleted: true }));

  const ctx = vm.createContext({
    $: getEl,
    document: {
      querySelectorAll: sel => (sel === '[data-dtab]' ? dTabs : []),
      body: { appendChild() {} },
    },
    window: {},
    AbortController,
    esc: escapeHTML,
    setTimeout(fn, ms) { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout(id) { timers.delete(id); },
    toast: (msg, type) => toasts.push({ msg, type: type || 'info' }),
    copyText: (text) => copied.push(text),
    setPendingRecordTraceQuery: (opts) => traceQueryCalls.push(JSON.parse(JSON.stringify(opts))),
    showConfirm: (opts, onOk) => { confirms.push({ opts, onOk }); },
    loadLogs: () => {},
    stopLogsPolling: () => { logStops++; },
    loadHTTPLog: () => {},
    AdminDirty: { register() {}, syncBar() {} },
    API: {
      settings: { get: async () => ({ settings: {} }), put: async () => ({ ok: true }) },
      ipBlacklist: {
        list: async (qs, signal) => {
          listCalls.push({ qs, signal });
          return listResponder(qs, signal);
        },
        add: async (payload) => {
          const copy = JSON.parse(JSON.stringify(payload));
          addCalls.push(copy);
          return addResponder(copy);
        },
        remove: async (target) => {
          removeCalls.push(target);
          return removeResponder(target);
        },
      },
    },
  });
  ctx.window = ctx;

  vm.runInContext(readAsset('page-ipblock.js'), ctx);
  vm.runInContext(readAsset('page-diagnostics.js'), ctx);

  return {
    ctx,
    getEl,
    dTabs,
    listCalls,
    addCalls,
    removeCalls,
    toasts,
    confirms,
    copied,
    traceQueryCalls,
    timers,
    getLogStops: () => logStops,
    setListResponder: fn => { listResponder = fn; },
    setAddResponder: fn => { addResponder = fn; },
    setRemoveResponder: fn => { removeResponder = fn; },
  };
}

test('API.ipBlacklist list/add/remove conform to /api/admin/ip-blacklist contract', async () => {
  const calls = [];
  const ctx = vm.createContext({
    fetch: async (url, opts) => {
      calls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true, items: [] }),
      };
    },
  });
  vm.runInContext(readAsset('api.js'), ctx);
  const api = vm.runInContext('API', ctx);

  await api.ipBlacklist.list('q=1.2.3.4&status=active');
  await api.ipBlacklist.add({ target: '1.2.3.4', note: 'abuse', ttl_seconds: 3600 });
  await api.ipBlacklist.remove('198.51.100.0/24');

  assert.equal(calls.length, 3);
  assert.equal(calls[0].url, '/api/admin/ip-blacklist?q=1.2.3.4&status=active');
  assert.equal(calls[1].url, '/api/admin/ip-blacklist');
  assert.equal(calls[1].opts.method, 'POST');
  assert.deepEqual(JSON.parse(calls[1].opts.body), { target: '1.2.3.4', note: 'abuse', ttl_seconds: 3600 });
  assert.equal(calls[2].url, '/api/admin/ip-blacklist?target=198.51.100.0%2F24');
  assert.equal(calls[2].opts.method, 'DELETE');
  assert.deepEqual(JSON.parse(calls[2].opts.body), { target: '198.51.100.0/24' });
});

test('diagnostics ipblock tab renders summary, admin IP self-lock exemption notice, escaped table, filters, multi-target add with matches_self alert, and remove confirmation', async () => {
  const h = createIPBlockHarness();

  h.ctx.switchDiagnosticsTab('ipblock');
  await settle();

  assert.equal(h.dTabs[4].getAttribute('aria-selected'), 'true');
  assert.equal(h.getEl('diagTabIpBlock').classList.contains('hidden'), false);
  assert.equal(h.getEl('diagTabRuntime').classList.contains('hidden'), true);
  assert.ok(h.getLogStops() >= 1, 'switching to ipblock tab must stop runtime log polling');
  assert.equal(h.listCalls.length, 1);

  const panelHtml = h.getEl('diagTabIpBlock').innerHTML;
  assert.ok(panelHtml.includes('管理后台路径自动豁免防自锁'));
  assert.equal(h.getEl('ipBlockAdminIPVal').textContent, '198.51.100.88');

  const summaryHtml = h.getEl('ipBlockSummaryBar').innerHTML;
  assert.match(summaryHtml, /总规则数.*2/);
  assert.match(summaryHtml, /生效中.*1/);
  assert.match(summaryHtml, /已过期.*1/);
  assert.match(summaryHtml, /累计拦截次数.*37/);

  const tableHtml = h.getEl('ipBlockTableBox').innerHTML;
  assert.ok(tableHtml.includes('203.0.113.10'));
  assert.ok(tableHtml.includes('data-ipblock-trace="203.0.113.10"'));
  assert.ok(tableHtml.includes('data-ipblock-trace="198.51.100.0/24"'));
  assert.ok(tableHtml.includes('追踪 IP'));
  assert.ok(tableHtml.includes('单 IP'));
  assert.ok(tableHtml.includes('生效中'));
  assert.ok(tableHtml.includes('永久'));
  assert.ok(tableHtml.includes('198.51.100.0/24'));
  assert.ok(tableHtml.includes('CIDR 网段'));
  assert.ok(tableHtml.includes('已过期'));
  assert.ok(!tableHtml.includes('<script>scanner</script>'), 'note must be HTML-escaped');
  assert.ok(tableHtml.includes('&lt;script&gt;scanner&lt;/script&gt;'));

  // Filter & search
  h.ctx.setIPBlockStatusFilter('active');
  await settle();
  assert.equal(h.listCalls.at(-1).qs, 'status=active');

  h.ctx.onIPBlockSearchInput('203.0.113');
  for (const [, t] of h.timers) t.fn();
  await settle();
  assert.equal(h.listCalls.at(-1).qs, 'q=203.0.113&status=active');

  // Batch add with custom hours + matches_self alert + stopped_inflight
  h.setAddResponder(async () => ({
    ok: true,
    items: [{ target: '198.51.100.88' }, { target: '203.0.113.0/24' }],
    stopped_inflight: 4,
    matches_self: true,
    admin_ip: '198.51.100.88',
  }));
  h.getEl('ipBlockTargetsInput').value = '198.51.100.88, 203.0.113.0/24\n198.51.100.88';
  h.getEl('ipBlockTtlSelect').value = 'custom';
  h.ctx.onIPBlockTtlSelectChange();
  assert.equal(h.getEl('ipBlockCustomHoursWrap').classList.contains('hidden'), false);
  h.getEl('ipBlockCustomHours').value = '12';
  h.getEl('ipBlockNoteInput').value = '测试自检';

  assert.equal(await h.ctx.submitIPBlockAddForm(), true);
  assert.deepEqual(h.addCalls[0], {
    targets: ['198.51.100.88', '203.0.113.0/24'],
    note: '测试自检',
    ttl_seconds: 43200,
  });
  assert.equal(h.getEl('ipBlockSelfAlert').classList.contains('hidden'), false);
  assert.ok(h.getEl('ipBlockSelfAlertText').textContent.includes('该规则覆盖你当前 IP（管理后台不受影响，但公开页面/API 将受限）'));
  assert.ok(h.toasts.at(-1).msg.includes('已联动掐断 4 个在途请求'));

  // Trace IP shortcut triggers openTraceQuery({ q, mode: 'ip' }) for both single IP and CIDR
  h.getEl('diagTabIpBlock').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-ipblock-trace]') {
          return { dataset: { ipblockTrace: '198.51.100.0/24' } };
        }
        return null;
      },
    },
  });
  assert.deepEqual(h.traceQueryCalls, [{ q: '198.51.100.0/24', mode: 'ip' }]);
  assert.equal(h.getEl('diagTabTrace').classList.contains('hidden'), false);
  h.ctx.switchDiagnosticsTab('ipblock');
  await settle();

  // Remove via table delegation triggers confirmation then calls API.ipBlacklist.remove
  h.getEl('diagTabIpBlock').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === 'button[data-ipblock-remove]') {
          return { dataset: { ipblockRemove: '203.0.113.10' } };
        }
        return null;
      },
    },
  });
  assert.equal(h.confirms.length, 1);
  await h.confirms[0].onOk();
  assert.deepEqual(h.removeCalls, ['203.0.113.10']);
});

test('openQuickBlockIPModal works cross-page with custom duration, self-match warning, and onDone callback', async () => {
  const h = createIPBlockHarness({
    add: async () => ({ ok: true, stopped_inflight: 2, matches_self: true, admin_ip: '203.0.113.99' }),
  });
  const doneResults = [];

  assert.equal(h.ctx.openQuickBlockIPModal('203.0.113.99', '来自记录追踪 #88', res => doneResults.push(res)), true);
  assert.equal(h.getEl('quickBlockIPDialog').open, true);
  assert.equal(h.getEl('quickBlockIPTarget').value, '203.0.113.99');
  assert.equal(h.getEl('quickBlockIPNote').value, '来自记录追踪 #88');

  // Invalid custom hours keeps dialog open and shows error
  h.getEl('quickBlockIPTtlSelect').value = 'custom';
  h.ctx.onQuickBlockTtlSelectChange();
  h.getEl('quickBlockIPCustomHours').value = '-5';
  assert.equal(await h.ctx.submitQuickBlockIPModal(), false);
  assert.equal(h.addCalls.length, 0);
  assert.ok(h.getEl('quickBlockIPError').textContent.includes('有效小时数'));

  // Valid TTL submits, closes dialog, toasts self-match + stopped count, and fires onDone
  h.getEl('quickBlockIPTtlSelect').value = '3600';
  h.ctx.onQuickBlockTtlSelectChange();
  assert.equal(await h.ctx.submitQuickBlockIPModal(), true);
  assert.deepEqual(h.addCalls[0], {
    target: '203.0.113.99',
    note: '来自记录追踪 #88',
    ttl_seconds: 3600,
  });
  assert.equal(h.getEl('quickBlockIPDialog').open, false);
  assert.equal(doneResults.length, 1);
  assert.ok(h.toasts.at(-1).msg.includes('该规则覆盖你当前 IP（管理后台不受影响，但公开页面/API 将受限）'));
  assert.ok(h.toasts.at(-1).msg.includes('已联动掐断 2 个在途请求'));

  // Static checks on admin.html, pages.css, and page-ipblock.js
  const adminHtml = readAsset('admin.html');
  const pagesCss = readAsset('pages.css');
  const ipblockSrc = readAsset('page-ipblock.js');
  assert.ok(adminHtml.includes('data-dtab="ipblock"'));
  assert.ok(adminHtml.includes('id="diagTabIpBlock"'));
  assert.ok(adminHtml.includes('id="quickBlockIPDialog"'));
  assert.ok(adminHtml.includes('<script src="page-ipblock.js"></script>'));
  assert.equal((pagesCss.match(/!important/gi) || []).length, 0, 'pages.css must contain zero !important');
  assert.ok(!ipblockSrc.includes('傻瓜'));
  assert.doesNotMatch(ipblockSrc, /[\u{1F300}-\u{1FAFF}]/u, 'page-ipblock.js must not contain emoji');
});
