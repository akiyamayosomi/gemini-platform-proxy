const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const utilsSource = fs.readFileSync(path.join(assetsDir, 'utils.js'), 'utf8');
const source = fs.readFileSync(path.join(assetsDir, 'page-overview.js'), 'utf8');

const sample = (requests = 0) => ({
  run: { started_at: 1000, since: 1000, revision: requests + 1, requests, success: requests, errors: 0, total_tokens: requests * 3 },
  active: [],
  resources: { version: 'v1.0.0-test', keys: 1, nodes: 10, models: 4 },
});

const deferred = () => {
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return { promise, resolve };
};

const settle = async () => { for (let i = 0; i < 8; i++) await new Promise(setImmediate); };

function makeRichElement(tagName = 'div', id = '', registry = null) {
  const classes = new Set();
  const attrs = {};
  const el = {
    tagName: String(tagName || 'div').toUpperCase(),
    id,
    dataset: {},
    disabled: false,
    colSpan: 1,
    writes: 0,
    parentNode: null,
    children: [],
    _cells: null,
    classList: {
      contains: c => classes.has(c),
      add: (...cs) => cs.forEach(c => classes.add(c)),
      remove: (...cs) => cs.forEach(c => classes.delete(c)),
      toggle(c, value) {
        if (value === undefined) {
          if (classes.has(c)) { classes.delete(c); return false; }
          classes.add(c); return true;
        }
        if (value) classes.add(c); else classes.delete(c);
        return !!value;
      },
    },
    set className(v) {
      classes.clear();
      String(v || '').split(/\s+/).filter(Boolean).forEach(c => classes.add(c));
    },
    get className() {
      return [...classes].join(' ');
    },
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null; },
    removeAttribute(k) { delete attrs[k]; },
    appendChild(child) {
      if (child.parentNode && child.parentNode !== el) {
        child.parentNode.removeChild(child);
      }
      const existingIdx = el.children.indexOf(child);
      if (existingIdx >= 0) el.children.splice(existingIdx, 1);
      child.parentNode = el;
      el.children.push(child);
      return child;
    },
    insertBefore(newNode, refNode) {
      if (!refNode) return el.appendChild(newNode);
      const oldIdx = el.children.indexOf(newNode);
      if (oldIdx >= 0) el.children.splice(oldIdx, 1);
      const refIdx = el.children.indexOf(refNode);
      newNode.parentNode = el;
      if (refIdx < 0) el.children.push(newNode);
      else el.children.splice(refIdx, 0, newNode);
      return newNode;
    },
    moveBefore(movedNode, refNode) {
      return el.insertBefore(movedNode, refNode);
    },
    removeChild(child) {
      const idx = el.children.indexOf(child);
      if (idx >= 0) {
        el.children.splice(idx, 1);
        child.parentNode = null;
      }
      return child;
    },
    remove() {
      if (el.parentNode) el.parentNode.removeChild(el);
    },
    querySelector(sel) {
      return el.querySelectorAll(sel)[0] || null;
    },
    querySelectorAll(sel) {
      if (sel === 'tr[data-req-id]') {
        return el.children.filter(c => c.tagName === 'TR' && c.dataset && c.dataset.reqId !== undefined);
      }
      if (sel === 'tr[data-empty-row]') {
        return el.children.filter(c => c.tagName === 'TR' && c.dataset && c.dataset.emptyRow !== undefined);
      }
      if (sel === '.label' || sel === '.value' || sel === '.sub') {
        const cls = sel.slice(1);
        return el.children.filter(c => c.classList && c.classList.contains(cls));
      }
      return [];
    },
    _text: '',
    get textContent() {
      if (el.children.length > 0 && !el._text) {
        return el.children.map(c => c.textContent).join('');
      }
      return el._text;
    },
    set textContent(v) {
      el._text = String(v ?? '');
      el._html = el._text;
    },
    _html: '',
    get innerHTML() {
      if (el.children.length > 0) {
        return el.children.map(c => {
          const titleAttr = c.getAttribute && c.getAttribute('title') ? ` title="${c.getAttribute('title')}"` : '';
          const clsAttr = c.className ? ` class="${c.className}"` : '';
          const tag = (c.tagName || 'div').toLowerCase();
          return `<${tag}${clsAttr}${titleAttr}>${c.innerHTML}</${tag}>`;
        }).join('');
      }
      return el._html;
    },
    set innerHTML(value) {
      el._html = String(value ?? '');
      el._text = el._html;
      el.writes++;
      el.children = [];
      // Parse key nested elements created via template HTML so getElementById('#ovActiveTbody') etc. work seamlessly
      if (registry) {
        for (const m of el._html.matchAll(/<([a-z0-9]+)\b([^>]*)\bid="([^"]+)"([^>]*)>/gi)) {
          const subTag = m[1];
          const subId = m[3];
          const sub = registry(subId, subTag);
          if (subId === 'ovActiveTbody' && el._html.includes('data-empty-row="1"')) {
            const emptyTr = makeRichElement('tr', '', registry);
            emptyTr.dataset.emptyRow = '1';
            emptyTr._html = '<td colspan="14" class="active-empty-cell">暂无进行中的请求</td>';
            sub.appendChild(emptyTr);
          }
        }
        // Parse .stat card children so syncStatCardsGrid can reconcile in place
        if (el._html.trimStart().startsWith('<div class="card glass hoverable stat">')) {
          const cardBlocks = el._html.split('<div class="card glass hoverable stat">').slice(1);
          el.children = cardBlocks.map(block => {
            const cEl = makeRichElement('div', '', registry);
            cEl.className = 'card glass hoverable stat';
            const lMatch = block.match(/<div class="label">([\s\S]*?)<\/div>/);
            const vMatch = block.match(/<div class="value\s*([^"]*)">([\s\S]*?)<\/div>/);
            const sMatch = block.match(/<div class="sub">([\s\S]*?)<\/div>/);
            const lEl = makeRichElement('div', '', registry);
            lEl.className = 'label';
            lEl.innerHTML = lMatch ? lMatch[1] : '';
            cEl.appendChild(lEl);
            const vEl = makeRichElement('div', '', registry);
            vEl.className = ('value ' + (vMatch ? vMatch[1] : '')).trim();
            vEl.innerHTML = vMatch ? vMatch[2] : '';
            vEl._lastValHtml = vEl.innerHTML;
            cEl.appendChild(vEl);
            if (sMatch) {
              const sEl = makeRichElement('div', '', registry);
              sEl.className = 'sub';
              sEl.innerHTML = sMatch[1];
              sEl._lastSubHtml = sEl.innerHTML;
              cEl.appendChild(sEl);
            }
            return cEl;
          });
        }
      }
    },
  };
  return el;
}

function harness(handlers = {}) {
  const elements = new Map();
  function element(id, tag = 'div') {
    const cleanId = String(id).replace(/^#/, '');
    if (elements.has(cleanId)) return elements.get(cleanId);
    const el = makeRichElement(tag, cleanId, element);
    elements.set(cleanId, el);
    return el;
  }
  const listeners = {};
  const timers = new Map();
  const calls = [];
  const statsGetCalls = [];
  let nextTimer = 0;
  let inflight = 0;
  let maxInflight = 0;

  const tabs = [
    makeRichElement('button', 'ovtab_monitor'),
    makeRichElement('button', 'ovtab_summary'),
  ];
  tabs[0].dataset.ovtab = 'monitor';
  tabs[0].classList.add('active');
  tabs[0].setAttribute('aria-selected', 'true');
  tabs[1].dataset.ovtab = 'summary';
  tabs[1].setAttribute('aria-selected', 'false');

  const document = {
    hidden: false,
    getElementById: id => element(id),
    createElement: tag => makeRichElement(tag, '', element),
    querySelector: sel => (sel.startsWith('#') ? element(sel.slice(1)) : null),
    querySelectorAll: sel => (sel.includes('data-ovtab') ? tabs : []),
    addEventListener(type, fn) { listeners[type] = fn; },
  };
  const storage = handlers.storage || new Map();
  const toasts = [];
  const confirms = [];
  const syncedModes = [];

  const context = vm.createContext({
    document,
    window: {},
    console,
    URLSearchParams,
    URL,
    AbortController,
    localStorage: {
      getItem: k => storage.get(k) ?? null,
      setItem: (k, v) => storage.set(k, v),
      removeItem: k => storage.delete(k),
    },
    setTimeout(fn, delay) {
      if (!handlers.allowShortTimeout) {
        assert.ok(delay >= 1000, 'no automatic refresh below one second');
      }
      timers.set(++nextTimer, { fn, delay });
      return nextTimer;
    },
    clearTimeout(id) { timers.delete(id); },
    API: {
      stats: {
        async live(qs, signal) {
          calls.push({ qs, signal });
          inflight++;
          maxInflight = Math.max(maxInflight, inflight);
          try {
            return await (handlers.live ? handlers.live(qs, signal, calls.length) : sample());
          } finally {
            inflight--;
          }
        },
        records: handlers.records || (async () => ({ items: [], total: 0 })),
        resetRun: handlers.resetRun || (async () => ({ run: sample().run })),
        reset: handlers.reset || (async () => ({ ok: true })),
        stopRequest: handlers.stopRequest || (async () => ({ stopped: true })),
        get: handlers.get || (async (days) => {
          statsGetCalls.push(days);
          throw Error('heavy historical statistics must not be polled during live monitor');
        }),
      },
      nodes: handlers.nodes || {
        lock: async () => ({ ok: true }),
        batchEnable: async () => ({ ok: true }),
        batchDisable: async () => ({ ok: true }),
      },
    },
  });
  context.window = context;

  vm.runInContext(utilsSource, context);
  // Override $, toast, showConfirm, syncRuntimeModeUI after utils.js to capture test assertions cleanly
  context.$ = selector => element(selector.slice(1));
  context.toast = (msg, type) => { toasts.push({ msg, type: type || 'info' }); };
  context.showConfirm = (opts, onOk) => { confirms.push(opts); return onOk && onOk(); };
  context.syncRuntimeModeUI = info => { syncedModes.push(info); };

  vm.runInContext(source, context);
  return {
    run: code => vm.runInContext(code, context),
    ctx: context,
    element,
    tabs,
    document,
    calls,
    statsGetCalls,
    toasts,
    confirms,
    syncedModes,
    timers,
    maxInflight: () => maxInflight,
    visibility: () => listeners.visibilitychange(),
    async tick() {
      assert.equal(timers.size, 1);
      const [id, timer] = [...timers][0];
      timers.delete(id);
      timer.fn();
      await settle();
    },
  };
}

test('history columns move, add, hide and persist locally under v2 key without new API calls', () => {
  const storage = new Map();
  const h = harness({ storage });
  h.run(`ovHistoryRows=[{id:101,req_id:'r',node_name:'old（Express）',node_uri:'vless://uuid@hk.node.example.com:8443?security=tls#HK',ts:1735100020,started_at:1735100010,total_ms:10000,client_ip:'203.0.113.9',project_nickname:'星海',discord_display_name:'小梅',useid:'proj-star',success:true,channel:'express',usage_source:'upstream',cost_usd:0.1,cost_cny:0.7,cached_tokens:12,thought_tokens:3}];renderHistoryTable()`);
  const tableHtml = h.element('histTable').innerHTML;
  assert.ok(tableHtml.includes('[Express] old'));
  assert.ok(tableHtml.includes('title="old（Express） (hk.node.example.com:8443)"'), 'node address must stay only in hover title');
  assert.ok(!tableHtml.includes('>hk.node.example.com:8443<'), 'history node cell must not render subline host text');
  assert.ok(!tableHtml.includes('vless://uuid@'), 'must not dump raw secret URI directly into cell text');
  assert.ok(tableHtml.includes('history-req-table'));
  assert.ok(tableHtml.includes('>发起时间</th>'));
  assert.ok(tableHtml.includes('>来源 IP</th>'));
  assert.ok(!tableHtml.includes('>请求 ID</th>'), 'request ID column must be removed from history table');
  assert.ok(tableHtml.includes('203.0.113.9'));
  assert.ok(!tableHtml.includes('拉黑'), 'history table IP column must NEVER render block button');
  assert.ok(tableHtml.includes('星海') && tableHtml.includes('DC: 小梅') && tableHtml.includes('proj-star'));
  assert.ok(tableHtml.includes('title="$0.100000"'));
  assert.ok(tableHtml.includes('>$0.10<'));

  h.run("toggleHistoryColumn('cost',false);toggleHistoryColumn('usage',true);moveHistoryColumn('usage','time')");
  assert.ok(!h.element('histTable').innerHTML.includes('>花费 · USD / CNY</th>'));
  const ids = JSON.parse(h.run('JSON.stringify(visibleHistoryColumns().map(c=>c.id))'));
  assert.equal(ids[0], 'usage');
  assert.equal(storage.has('gpp-history-columns-v2'), true);

  const restored = harness({ storage });
  assert.equal(JSON.parse(restored.run('JSON.stringify(visibleHistoryColumns().map(c=>c.id))'))[0], 'usage');
  restored.run('resetHistoryColumns()');
  assert.equal(JSON.parse(storage.get('gpp-history-columns-v2')).order[0], 'time');
  assert.ok(restored.run("visibleHistoryColumns().some(c=>c.id==='cost')"));
  assert.ok(restored.run("visibleHistoryColumns().some(c=>c.id==='client_ip')"));
  assert.equal(h.calls.length, 0);
});

test('formatCurrencyAmount formats >=100 with 2-decimal commas + 6-decimal title, 1..100 up to 4 decimals, and <1 up to 6 decimals', () => {
  const h = harness();
  const big = h.ctx.formatCurrencyAmount(29854.632541, '$');
  assert.equal(big.display, '$29,854.63');
  assert.equal(big.full, '$29854.632541');

  const midTrim = h.ctx.formatCurrencyAmount(12.34, '$');
  assert.equal(midTrim.display, '$12.34');
  assert.equal(midTrim.full, '$12.340000');

  const mid4 = h.ctx.formatCurrencyAmount(12.3456, '¥');
  assert.equal(mid4.display, '¥12.3456');
  assert.equal(mid4.full, '¥12.345600');

  const small = h.ctx.formatCurrencyAmount(0.00142, '$');
  assert.equal(small.display, '$0.00142');
  assert.equal(small.full, '$0.001420');

  assert.equal(h.run("moneyCell(null, '$')"), '-');
  assert.equal(h.run("moneyCell(29854.632541, '$')"), '<span class="money-val" title="$29854.632541">$29,854.63</span>');
  assert.equal(h.run("moneyCell(0, '$')"), '<span class="money-val" title="$0.000000">$0.00</span>');

  h.run('renderRunCards({requests:3,success:1,errors:2,canceled:1,cost_usd:29854.632541,cost_cny:214953.354295,priced_requests:1,unpriced_express_requests:1})');
  const html = h.element('ovToday').innerHTML;
  assert.ok(html.includes('其中手动取消 1 条'));
  assert.ok(html.includes('$29,854.63') && html.includes('title="$29854.632541"'));
  assert.ok(html.includes('¥214,953.35') && html.includes('title="¥214953.354295"'));
  assert.equal(h.run("recordTokenCell({channel:'express',usage_source:'unavailable',prompt_tokens:0},'prompt_tokens')"), '-');
});

test('active requests reconcile in-place by data-req-id keeping identical <tr> and <button> references across 1s ticks', async () => {
  const h = harness();
  await h.run(`loadActiveRequests({
    active: [{
      req_id: 'req-live-001',
      node_name: 'LA 2（Express）',
      raw_model: 'gemini-4-carbon',
      model: 'gemini-4-carbon',
      upstream_ttfb_ms: 12000,
      attempt_ttfb_ms: 800,
      prompt_tokens: 100,
      candidates_tokens: 20,
      elapsed_ms: 1000,
      success: null
    }]
  })`);

  const shellWritesAfterInit = h.element('ovMonitor').writes;
  const tbody = h.element('ovActiveTbody');
  assert.equal(tbody.children.length, 1);
  const tr1 = tbody.children[0];
  const stopBtn1 = tr1._cells.action.children[0];
  assert.equal(tr1.dataset.reqId, 'req-live-001');
  assert.equal(tr1._cells.node.textContent, '[Express] LA 2');
  assert.equal(tr1._cells.ttfb_total.textContent, '12.00s');
  assert.equal(tr1._cells.ttfb.textContent, '0.80s');
  assert.equal(tr1._cells.elapsed.textContent, '1.0s');

  // Tick 2: r1 updates elapsed_ms & output tokens, r2 arrives
  await h.run(`loadActiveRequests({
    active: [
      {
        req_id: 'req-live-001',
        node_name: 'LA 2（Express）',
        raw_model: 'gemini-4-carbon',
        model: 'gemini-4-carbon',
        upstream_ttfb_ms: 12000,
        attempt_ttfb_ms: 800,
        prompt_tokens: 100,
        candidates_tokens: 85,
        elapsed_ms: 2000,
        success: null
      },
      {
        req_id: 'req-live-002',
        node_name: 'Tokyo 1（Express）',
        model: 'gemini-4-argon',
        prompt_tokens: 50,
        candidates_tokens: 10,
        elapsed_ms: 500,
        success: null
      }
    ]
  })`);

  assert.equal(h.element('ovMonitor').writes, shellWritesAfterInit, 'monitor shell must never rebuild');
  assert.equal(tbody.children.length, 2);
  assert.strictEqual(tbody.children[0], tr1, 'existing <tr> reference for req-live-001 must remain identical');
  assert.strictEqual(tbody.children[0]._cells.action.children[0], stopBtn1, 'action button reference must remain untouched');
  assert.equal(tr1._cells.elapsed.textContent, '2.0s');
  assert.equal(tr1._cells.io.textContent, '100 / 85');
  const tr2 = tbody.children[1];
  assert.equal(tr2.dataset.reqId, 'req-live-002');

  // Tick 3: r1 finishes, only r2 remains -> r1 removed, tr2 reference preserved
  await h.run(`loadActiveRequests({
    active: [{
      req_id: 'req-live-002',
      node_name: 'Tokyo 1（Express）',
      model: 'gemini-4-argon',
      prompt_tokens: 50,
      candidates_tokens: 40,
      elapsed_ms: 1500,
      success: null
    }]
  })`);
  assert.equal(tbody.children.length, 1);
  assert.strictEqual(tbody.children[0], tr2, 'remaining <tr> reference for req-live-002 must stay intact');
  assert.equal(tr2._cells.elapsed.textContent, '1.5s');
  assert.equal(h.run('ttfbCell(undefined)'), '-');
});

test('one lightweight poll per one second, unchanged cards reconcile in-place without rebuilding .card.glass', async () => {
  const h = harness();
  await h.run('loadOverview()');
  assert.equal(h.calls.length, 1);
  assert.ok(h.calls[0].qs.includes('resources=1'));
  assert.ok(!new URLSearchParams(h.calls[0].qs).has('rt'));
  const cardsHtml = h.element('ovCards').innerHTML;
  assert.ok(cardsHtml.includes('v1.0.0-test'));
  assert.ok(cardsHtml.indexOf('服务状态') < cardsHtml.indexOf('版本'));

  const todayCardWrites = h.element('ovToday').writes;
  const firstStatCardRef = h.element('ovToday').children[0];
  await h.tick();
  assert.equal(h.calls.length, 2);
  assert.ok(!h.calls[1].qs.includes('resources=1'));
  assert.equal(h.element('ovToday').writes, todayCardWrites, 'stat grid container innerHTML must not be rewritten on poll');
  assert.strictEqual(h.element('ovToday').children[0], firstStatCardRef, '.card.glass element reference stays stable');
});

test('slow polls cannot overlap, including repeated manual refresh', async () => {
  const pending = deferred();
  const h = harness({ live: (qs, signal, count) => (count === 1 ? pending.promise : sample()) });
  const first = h.run('refreshLiveOverview(true)');
  const second = h.run('refreshLiveOverview(true)');
  assert.equal(h.calls.length, 1);
  assert.equal(h.timers.size, 0);
  pending.resolve(sample());
  await Promise.all([first, second]);
  await settle();
  assert.equal(h.maxInflight(), 1);
  assert.equal(h.timers.size, 1);
});

test('manual-only mode fetches on demand without scheduling another poll', async () => {
  const h = harness();
  await h.run('loadOverview()');
  h.run('toggleMonitorLive()');
  assert.equal(h.timers.size, 0);
  await h.run('loadOverview()');
  assert.equal(h.calls.length, 2);
  assert.equal(h.timers.size, 0);
  assert.equal(h.element('ovLiveState').textContent, '仅手动刷新');
});

test('hidden page aborts the poll and discards its late response', async () => {
  const pending = deferred();
  const h = harness({ live: () => pending.promise });
  const request = h.run('refreshLiveOverview(true)');
  h.document.hidden = true;
  h.visibility();
  assert.ok(h.calls[0].signal.aborted);
  pending.resolve(sample(99));
  await request;
  assert.equal(h.element('ovToday').writes, 0);
  assert.equal(h.timers.size, 0);
  h.run('ovLive = false');
  h.document.hidden = false;
  h.visibility();
  assert.equal(h.calls.length, 1, 'returning to a paused tab must not resume polling');
});

test('reset cannot be overwritten by a snapshot captured before reset', async () => {
  const pending = deferred();
  const h = harness({ live: () => pending.promise });
  const old = h.run('refreshLiveOverview(true)');
  await h.run('resetRunStats()');
  const afterReset = h.element('ovToday').innerHTML;
  pending.resolve(sample(12345));
  await old;
  assert.equal(h.element('ovToday').innerHTML, afterReset);
  assert.ok(!afterReset.includes('12345'));
  assert.equal(h.element('ovRunReset').disabled, false);
});

test('a process restart schedules a history reload', async () => {
  const h = harness({
    live: () => ({ ...sample(), run: { ...sample().run, started_at: 2000 } }),
    get: async () => ({ all: {}, by_model: [], by_key: [], by_node: [], history: [] }),
  });
  h.run("ovInstance = 1000; ovCurrentTab = 'summary'");
  await h.run('refreshLiveOverview(true)');
  assert.ok(h.run('ovHistoryDue') > 0);
});

test('history requests coalesce and stale pagination cannot overwrite the selected page', async () => {
  const pending = deferred();
  let requests = 0;
  let active = 0;
  let peak = 0;
  const h = harness({
    records: async () => {
      requests++;
      active++;
      peak = Math.max(peak, active);
      try {
        return await (requests === 1 ? pending.promise : { items: [], total: 40 });
      } finally {
        active--;
      }
    },
  });
  const first = h.run('loadHistoryRecords()');
  const same = h.run('loadHistoryRecords()');
  assert.equal(requests, 1);
  h.run('goHistPage(2)');
  h.run('goHistPage(3)');
  pending.resolve({ items: [], total: 999 });
  await Promise.all([first, same]);
  await settle();
  assert.equal(peak, 1);
  assert.equal(requests, 2);
  assert.equal(h.element('histTotal').textContent, '共 40 条');
});

test('overview renders dual-track banner without retired pool flag, and renders new 3-module analytics summary via API.stats.get(days)', async () => {
  const lockCalls = [];
  const disableCalls = [];
  let publicOutboundMode = 'proxy';
  const h = harness({
    live: async () => ({
      pvp_lobby_viewers: 7,
      run: { started_at: 1000, since: 1000, revision: 5, requests: 25, success: 24, errors: 1, total_tokens: 500 },
      public_run: { requests: 18, success: 17, errors: 1 },
      public: { enabled: true, mode: publicOutboundMode, status_page_enabled: true, credentials_page_enabled: true },
      active: [
        { req_id: 'req-personal-1', personal_direct: true, model: 'gemini-4-argon', elapsed_ms: 1200, success: null },
        { req_id: 'req-public-2', personal_direct: false, model: 'gemini-4-carbon', elapsed_ms: 2500, success: null },
      ],
      resources: {
        version: 'v3.0.0',
        keys: 2,
        nodes: 16,
        nodes_enabled: 12,
        nodes_disabled: 4,
        models: 6,
        personal_gateway_enabled: true,
        public_service_enabled: true,
        public_service_mode: publicOutboundMode,
        status_page_enabled: true,
        prefill_public_key: true,
        personal_accounts_total: 6,
        personal_accounts_enabled: 4,
        personal_accounts_active: 4,
        personal_accounts_disabled: 2,
      },
    }),
    records: async () => ({
      total: 2,
      items: [
        { req_id: 'hist-p1', ts: 1000, personal_direct: true, success: true, model: 'gemini-4-argon' },
        { req_id: 'hist-pub2', ts: 1001, personal_direct: false, success: true, model: 'gemini-4-carbon' },
      ],
    }),
    get: async (days) => ({
      all: { requests: 1200, success: 1150, errors: 50, total_tokens: 980000, cost_usd: 158.456789, cost_cny: 1140.888888 },
      today: { requests: 80, success: 78, errors: 2, rate_limits: 5, avg_upstream_ttfb_ms: 1450, total_tokens: 60000, cost_usd: 12.5, cost_cny: 90 },
      history: [
        { date: '2026-12-12', requests: 50, success: 48, errors: 2, rate_limits: 4, total_tokens: 40000, cost_usd: 8.2, cost_cny: 59.04, avg_upstream_ttfb_ms: 1300 },
        { date: '2026-12-13', requests: 80, success: 78, errors: 2, rate_limits: 5, total_tokens: 60000, cost_usd: 12.5, cost_cny: 90, avg_upstream_ttfb_ms: 1450 },
      ],
      by_model: [
        { name: 'gemini-4-carbon', requests: 90, success: 86, errors: 4, rate_limits: 7, avg_upstream_ttfb_ms: 1620, usage_source: 'upstream', total_tokens: 75000, cost_usd: 18.2, cost_cny: 131.04 },
      ],
      by_key: [
        { name: 'desktop-main', requests: 85, success: 83, usage_source: 'upstream', total_tokens: 70000, cost_usd: 16.5 },
        { name: '公共共享', requests: 45, success: 43, usage_source: 'upstream', total_tokens: 30000, cost_usd: 4.2 },
      ],
      by_node: [
        { name: 'Tokyo-Premium-01', raw_uri: 'vless://u1@jp1.example.com:443#JP1', requests: 70, success: 69, errors: 1, rate_limits: 3, avg_upstream_ttfb_ms: 980, usage_source: 'upstream', total_tokens: 52000, locked: false, disabled: false },
        { name: 'US-West-02', raw_uri: 'vless://u2@us2.example.com:443#US2', requests: 60, success: 57, errors: 3, rate_limits: 6, avg_upstream_ttfb_ms: 1400, usage_source: 'upstream', total_tokens: 48000, locked: true, disabled: false },
      ],
    }),
    nodes: {
      lock: async (uris, flag) => { lockCalls.push({ uris, flag }); return { ok: true }; },
      batchDisable: async (uris) => { disableCalls.push(uris); return { ok: true }; },
      batchEnable: async () => ({ ok: true }),
    },
  });

  await h.run('loadOverview()');
  await settle();

  assert.equal(h.syncedModes.length, 1);
  assert.equal(h.element('ovTrackTotalPools').textContent, '6');
  assert.equal(h.element('ovTrackActivePools').textContent, '4');
  assert.equal(h.element('ovTrackDisabledPools').textContent, '2');
  assert.equal(h.element('ovTrackKeyCount').textContent, '2');
  assert.equal(h.element('ovTrackViewers').textContent, '7');

  const dualHtml = h.element('ovDualTrack').innerHTML;
  assert.ok(dualHtml.includes('个人服务') && dualHtml.includes('/v1 与 /v1beta 个人 API'));
  assert.ok(dualHtml.includes('公共服务') && dualHtml.includes('/express 公共 API'));
  assert.ok(dualHtml.includes('个人设置') && dualHtml.includes('服务密钥') && dualHtml.includes('个人项目池'));
  assert.ok(dualHtml.includes('状态页在线：'));
  assert.ok(!dualHtml.includes('不公开展示'));
  assert.ok(!dualHtml.includes('公钥加密凭据'));
  assert.ok(!dualHtml.includes('出站：'));
  assert.ok(!dualHtml.includes('池未开启'));

  const cardsHtml = h.element('ovCards').innerHTML;
  assert.ok(cardsHtml.includes('个人服务已开启 · 公共服务已开启'));
  assert.ok(!cardsHtml.includes('代理池轮换'));
  assert.ok(!cardsHtml.includes('API 密钥'));
  assert.ok(cardsHtml.includes('模型列表'));
  assert.ok(cardsHtml.includes('启用 12 / 禁用 4'));

  publicOutboundMode = 'direct';
  await h.run('loadOverview()');
  await settle();
  assert.ok(!h.element('ovCards').innerHTML.includes('本机直连'));

  const runSubtitle = h.element('ovRunSince').textContent;
  assert.ok(runSubtitle.includes('累计 25 次请求 · 公共服务 18 次 · 个人服务 7 次'));

  const activeHtml = h.element('ovActiveTbody').innerHTML;
  assert.ok(activeHtml.includes('个人服务'));
  assert.ok(activeHtml.includes('公共服务'));

  // Switch to new 3-module Analytics tab
  h.run("showOvTab('summary')");
  await settle();
  assert.equal(h.tabs[0].getAttribute('aria-selected'), 'false');
  assert.equal(h.tabs[1].getAttribute('aria-selected'), 'true');

  // Switch window to 7 days and verify API.stats.get(7) + all 3 modules
  h.run('setAnalyticsDays(7)');
  await settle();
  assert.ok(h.element('ovAnaTrendModule').innerHTML.includes('流量与成功率趋势'));
  assert.ok(h.element('ovAnaTrendModule').innerHTML.includes('上游 429 限流'));
  assert.ok(h.element('ovAnaModelsModule').innerHTML.includes('模型用量与花费'));
  assert.ok(h.element('ovAnaModelsModule').innerHTML.includes('gemini-4-carbon'));
  assert.ok(h.element('ovAnaKeysModule').innerHTML.includes('密钥与通道占比'));
  assert.ok(h.element('ovAnaKeysModule').innerHTML.includes('desktop-main'));
  assert.ok(h.element('ovAnaNodesModule').innerHTML.includes('出口节点排行'));
  assert.ok(h.element('ovAnaNodesModule').innerHTML.includes('jp1.example.com:443'));

  // Inline node lock & disable controls in module 3
  await h.run('ovToggleNodeLocked(0, false)');
  await h.run('ovToggleNodeDisabled(0, false)');
  assert.deepEqual(JSON.parse(JSON.stringify(lockCalls[0])), { uris: ['vless://u1@jp1.example.com:443#JP1'], flag: true });
  assert.deepEqual(JSON.parse(JSON.stringify(disableCalls[0])), ['vless://u1@jp1.example.com:443#JP1']);

  await h.run('resetRunStats()');
  await h.run('resetStats()');
  assert.equal(h.confirms.length, 2);
  assert.ok(h.confirms.every(c => c && typeof c === 'object' && c.danger === true));
  assert.ok(!/[🔒❄⚠🖧🏁📈]/.test(source), 'page-overview.js should not contain flashy emojis');
  assert.ok(!source.includes('API.stats.racing'), 'deprecated API.stats.racing must never be called');
});

test('overview active and history tables expose started_at, client_ip (copy-only, no block button), layered user identity, trace jumps, and adaptive CSS', async () => {
  const h = harness();
  const traced = [];
  h.ctx.openRecordTrace = q => traced.push(q);

  h.run(`ovHistoryRows=[
    { id: 12345, req_id: 'abcdef0123456789abcdef01', ts: 1735100030, total_ms: 10000, client_ip: '198.51.100.7', project_nickname: '<星河>', discord_display_name: '阿梅', useid: 'proj-a', node_name: 'JP-01', node_uri: 'vless://secret@jp01.test:443', success: true, model: 'gemini-2.5-pro' },
    { id: 0, req_id: '<xss>"req', ts: 1735100040, started_at: 1735100035, client_ip: '', discord_username: 'bob_dc', useid: 'proj-b', success: false, status_code: 500, model: 'gemini-2.5-pro' }
  ]; renderHistoryTable();`);
  const histHtml = h.element('histTable').innerHTML;
  assert.ok(histHtml.includes('>#12345</button>'), 'history table must show clickable #record_id button');
  assert.ok(histHtml.includes('openRecordTrace('), 'history record button must invoke openRecordTrace');
  assert.ok(histHtml.includes('data-trace-q="12345"'));
  assert.ok(!histHtml.includes('<xss>'), 'history req_id fallback must be HTML-escaped');
  assert.ok(histHtml.includes('&lt;xss&gt;'));
  assert.ok(!histHtml.includes('<星河>'), 'project nickname must be HTML-escaped');
  assert.ok(histHtml.includes('&lt;星河&gt;'));
  assert.ok(histHtml.includes('DC: 阿梅'));
  assert.ok(histHtml.includes('DC: bob_dc'));
  assert.ok(histHtml.includes('198.51.100.7'));
  assert.ok(histHtml.includes('data-copy-ip="198.51.100.7"'));
  assert.ok(!histHtml.includes('openQuickBlockIPModal') && !histHtml.includes('拉黑'), 'history table must not place block button beside IP');
  assert.ok(histHtml.includes('发起时间：') && histHtml.includes('完成时间：'));
  assert.ok(!histHtml.includes('>jp01.test:443<'), 'history node column must omit subline address');

  await h.run(`loadActiveRequests({
    active: [{
      record_id: 98765,
      req_id: 'live0123456789abcdef0123',
      started_at: 1735100123,
      client_ip: '2001:db8::42',
      project_nickname: '实时昵称',
      discord_display_name: '林小梅',
      useid: 'proj-live',
      node_name: 'SG-01（Express）',
      model: 'gemini-2.5-pro',
      elapsed_ms: 1500,
      success: null
    }]
  })`);
  const shellHtml = h.element('ovMonitor').innerHTML;
  assert.ok(shellHtml.includes('>发起时间</th>'));
  assert.ok(shellHtml.includes('>来源 IP</th>'));
  assert.ok(!shellHtml.includes('>请求 ID</th>'), 'active table must remove req_id column');
  assert.ok(!shellHtml.includes('>首数据</th>'), 'active table must remove progress/首数据 column');

  const tr = h.element('ovActiveTbody').children[0];
  assert.equal('req_id' in tr._cells, false);
  assert.equal('progress' in tr._cells, false);
  assert.match(tr._cells.started_at.textContent, /^\d{2}:\d{2}:\d{2}$/);
  assert.ok(tr._cells.started_at.getAttribute('title').includes('发起时间：'));
  assert.ok(tr._cells.record_id.innerHTML.includes('>#98765</button>'), 'active table must show clickable #record_id button');
  assert.ok(tr._cells.record_id.innerHTML.includes('openRecordTrace('));
  assert.ok(tr._cells.user.innerHTML.includes('实时昵称'));
  assert.ok(tr._cells.user.innerHTML.includes('DC: 林小梅'));
  assert.ok(tr._cells.user.innerHTML.includes('proj-live'));
  assert.ok(tr._cells.client_ip.innerHTML.includes('2001:db8::42'));
  assert.ok(tr._cells.client_ip.innerHTML.includes('data-copy-ip="2001:db8::42"'));
  assert.ok(!tr._cells.client_ip.innerHTML.includes('拉黑'), 'active table IP column must NEVER render block button');
  assert.equal(tr._cells.node.textContent, '[Express] SG-01');
  assert.equal(traced.length, 0);

  // Static CSS audit for admin-modern.css: table-layout: auto, zero nth-child fixed widths, zero !important
  const modernCss = fs.readFileSync(path.join(assetsDir, 'admin-modern.css'), 'utf8');
  assert.ok(modernCss.includes('.active-req-table,\n.history-req-table {\n  table-layout: auto;'));
  assert.ok(!modernCss.includes('.active-req-table th:nth-child('), 'legacy hardcoded nth-child column widths must be removed');
  for (const cls of ['.ov-col-action', '.ov-col-time', '.ov-col-record', '.ov-col-origin', '.ov-col-model', '.ov-col-user', '.ov-col-ip', '.ov-col-node', '.ov-col-compact', '.ov-col-num', '.ov-col-status']) {
    assert.ok(modernCss.includes(cls), `admin-modern.css must define semantic column class ${cls}`);
  }
  assert.equal((modernCss.match(/!important/gi) || []).length, 0, 'admin-modern.css must contain zero !important');

  // Verify user cell exposes identity trace triggers (project_id & nickname) and local_intercept renders 请求非法
  assert.ok(histHtml.includes('openIdentityTraceQuery('), 'history user cell must provide one-click identity trace trigger');
  assert.ok(histHtml.includes('data-trace-id-mode="nickname"'));
  assert.ok(histHtml.includes('data-trace-id-mode="project_id"'));
  assert.ok(tr._cells.user.innerHTML.includes('openIdentityTraceQuery('), 'active user cell must provide one-click identity trace trigger');

  h.run(`ovHistoryRows=[{ id: 300, ts: 1735100050, useid: 'proj-bad', success: false, local_intercept: true, status_code: 400, error_reason: 'HTTP 400 | 参数非法', model: 'gemini-2.5-pro' }]; renderHistoryTable();`);
  const interceptHtml = h.element('histTable').innerHTML;
  assert.ok(interceptHtml.includes('请求非法 (400)'));
  assert.ok(!interceptHtml.includes('本地拦截'));
});
