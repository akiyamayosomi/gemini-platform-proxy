const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const readAsset = name => fs.readFileSync(path.join(assetsDir, name), 'utf8');

const settle = async () => {
  for (let i = 0; i < 8; i++) await new Promise(setImmediate);
};

function makeFakeElement(tagName = 'div', id = '') {
  const classes = new Set();
  const attrs = {};
  const listeners = new Map();
  const el = {
    tagName: tagName.toUpperCase(),
    id,
    value: '',
    checked: false,
    disabled: false,
    textContent: '',
    title: '',
    type: '',
    colSpan: 1,
    scrollTop: 0,
    scrollHeight: 0,
    clientHeight: 0,
    offsetLeft: 20,
    offsetTop: 30,
    dataset: {},
    style: {
      cssText: '',
      _props: new Map(),
      setProperty(k, v) { this._props.set(k, v); },
      getPropertyValue(k) { return this._props.get(k) || ''; },
    },
    children: [],
    classList: {
      contains: c => classes.has(c),
      add: (...cs) => cs.forEach(c => classes.add(c)),
      remove: (...cs) => cs.forEach(c => classes.delete(c)),
      toggle(c, force) {
        if (force === undefined) {
          if (classes.has(c)) { classes.delete(c); return false; }
          classes.add(c); return true;
        }
        if (force) classes.add(c); else classes.delete(c);
        return !!force;
      },
    },
    set className(v) {
      classes.clear();
      String(v || '').split(/\s+/).filter(Boolean).forEach(c => classes.add(c));
    },
    get className() {
      return [...classes].join(' ');
    },
    _html: '',
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v ?? ''); },
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return attrs[k]; },
    hasAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k); },
    attributesMap: attrs,
    appendChild(child) {
      if (child && child._isFragment) {
        child.children.forEach(c => this.children.push(c));
      } else {
        this.children.push(child);
      }
      return child;
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) this.children.splice(idx, 1);
      return child;
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      if (listeners.has(type)) listeners.get(type).delete(fn);
    },
    dispatch(type, event = {}) {
      const ev = Object.assign({
        target: el,
        currentTarget: el,
        cancelable: true,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this.propagationStopped = true; },
      }, event);
      for (const fn of [...(listeners.get(type) || [])]) fn(ev);
      return ev;
    },
    listenerCount(type) {
      return listeners.has(type) ? listeners.get(type).size : 0;
    },
    contains(target) {
      if (target === el) return true;
      return this.children.some(c => c && typeof c.contains === 'function' && c.contains(target));
    },
    closest() { return null; },
    getBoundingClientRect() { return { left: 10, top: 20, right: 110, bottom: 120, width: 100, height: 100 }; },
    querySelectorAll() { return []; },
    click() { this.clicked = true; this.dispatch('click'); },
  };
  Object.defineProperty(el, 'textContent', {
    get() { return el._text || ''; },
    set(v) {
      el._text = String(v ?? '');
      if (el._text === '') el.children.length = 0;
    },
  });
  return el;
}

function makeMiniDOM() {
  const byId = new Map();
  const docListeners = new Map();
  const docEl = makeFakeElement('html');
  const body = makeFakeElement('body');
  const get = id => {
    if (!byId.has(id)) byId.set(id, makeFakeElement('div', id));
    return byId.get(id);
  };
  const customQueryAll = new Map();
  const document = {
    hidden: false,
    documentElement: docEl,
    body,
    getElementById: get,
    querySelector(sel) {
      if (sel.startsWith('#')) return get(sel.slice(1));
      if (sel === '.color-palette-container') return get('colorPaletteContainer');
      return null;
    },
    querySelectorAll(sel) {
      if (customQueryAll.has(sel)) return customQueryAll.get(sel);
      return [];
    },
    createElement(tag) { return makeFakeElement(tag); },
    createDocumentFragment() {
      return {
        _isFragment: true,
        children: [],
        appendChild(c) { this.children.push(c); return c; },
      };
    },
    createTextNode(text) { return { nodeType: 3, textContent: String(text) }; },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      if (docListeners.has(type)) docListeners.get(type).delete(fn);
    },
    dispatch(type, event = {}) {
      for (const fn of [...(docListeners.get(type) || [])]) fn(event);
    },
    listenerCount(type) {
      return docListeners.has(type) ? docListeners.get(type).size : 0;
    },
  };
  return { document, byId, get, customQueryAll, docListeners };
}

test('nodes pagination slices in memory with zero network calls, tabs update aria-selected, and progress polling is non-overlapping and stoppable', async () => {
  const dom = makeMiniDOM();
  const tabBtns = ['pool', 'subs', 'proxy', 'policy'].map(name => {
    const b = makeFakeElement('button');
    b.dataset.ntab = name;
    if (name === 'pool') { b.classList.add('active'); b.setAttribute('aria-selected', 'true'); }
    else { b.setAttribute('aria-selected', 'false'); }
    return b;
  });
  dom.customQueryAll.set('[data-ntab]', tabBtns);

  const timers = new Map();
  let nextTimer = 0;
  let listCalls = 0;
  let progressCalls = 0;
  let settingsGetCalls = 0;
  let lastSignal = null;
  let pendingProgress = null;
  const confirms = [];
  const traceQueryCalls = [];

  const nodes75 = Array.from({ length: 75 }, (_, i) => ({
    name: `node-${i + 1}`,
    type: 'vless',
    raw_uri: `vless://id-${i + 1}@10.0.0.${(i % 250) + 1}:443#node-${i + 1}`,
    disabled: false,
    locked: i === 0,
  }));

  const context = vm.createContext({
    document: dom.document,
    console,
    URL,
    AbortController,
    Set,
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    $: sel => dom.document.querySelector(sel),
    esc: s => String(s ?? ''),
    _tmap: { vless: 'VLESS' },
    toast() {},
    openTraceQuery(opts) { traceQueryCalls.push(JSON.parse(JSON.stringify(opts))); },
    showConfirm(opts, onOk) { confirms.push(opts); return onOk && onOk(); },
    setTimeout(fn, ms) { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { throw new Error('setInterval must not be used in page-nodes-ui.js'); },
    API: {
      settings: { get: async () => { settingsGetCalls++; return { settings: {} }; } },
      proxyNodes: {
        list: async () => ({ nodes: [], health: {} }),
        batchDelete: async () => ({ ok: true }),
        deleteDisabled: async () => ({ deleted_count: 1 }),
      },
      nodes: {
        list: async () => { listCalls++; return { nodes: nodes75, health: {} }; },
        stats: async () => ({ stats: {}, updated_at: 1000 }),
        delete: async () => ({ ok: true }),
        batchDelete: async () => ({ ok: true }),
        testProgress: async (signal) => {
          progressCalls++;
          lastSignal = signal;
          if (pendingProgress) return pendingProgress;
          return { running: true, paused: false, done: progressCalls, total: 10, ok_count: progressCalls, fail_count: 0 };
        },
      },
    },
  });
  context.window = context;

  vm.runInContext(readAsset('page-nodes-api.js'), context);
  vm.runInContext(readAsset('page-nodes-ui.js'), context);

  // 1. 二级 Tab 切换同步 aria-selected 与面板 hidden
  context.switchNodesTab('subs');
  assert.equal(tabBtns[0].getAttribute('aria-selected'), 'false');
  assert.equal(tabBtns[1].getAttribute('aria-selected'), 'true');
  assert.equal(dom.get('nodesTabPool').classList.contains('hidden'), true);
  assert.equal(dom.get('nodesTabSubs').classList.contains('hidden'), false);
  assert.equal(dom.get('nodesTabProxy').classList.contains('hidden'), true);
  assert.equal(dom.get('nodesTabPolicy').classList.contains('hidden'), true);
  context.switchNodesTab('pool');

  // 2. 加载一次列表后，翻页应为纯内存切片（零网络请求）
  await context.loadNodes();
  await settle();
  assert.equal(listCalls, 1);
  assert.equal(settingsGetCalls, 0, 'loadNodes must not issue redundant API.settings.get');
  assert.equal(dom.get('nodesBody').children.length, 50);
  assert.equal(dom.get('nodesPageNumDisplay').textContent, '1 / 2');

  // 出口节点行操作区应含「查请求」快捷入口并跳 openTraceQuery({ q, mode: 'node' })
  const firstRowActionTd = dom.get('nodesBody').children[0].children.at(-1);
  const traceNodeBtn = firstRowActionTd.children.find(b => b.dataset && b.dataset.action === 'trace-node');
  assert.ok(traceNodeBtn, 'exit node row must include trace-node shortcut button');
  assert.equal(traceNodeBtn.textContent, '查请求');
  assert.equal(traceNodeBtn.dataset.nodeName, 'node-1');
  dom.get('nodesBody').dispatch('click', {
    target: {
      closest(sel) {
        if (sel === '[data-action]' || sel === 'button[data-action]') return traceNodeBtn;
        return null;
      },
    },
  });
  assert.deepEqual(traceQueryCalls, [{ q: 'node-1', mode: 'node' }]);

  // 跨页全选条使用 flex 布局，且跨页全选后同步更新 #selCount
  context.toggleSelectAllNodesCheckbox({ checked: true });
  assert.equal(dom.get('crossPageSelectBanner').style.display, 'flex');
  assert.equal(dom.get('selCount').textContent, '50');
  context.selectAllNodesAcrossPages();
  assert.equal(dom.get('crossPageSelectBanner').style.display, 'none');
  assert.equal(dom.get('selCount').textContent, '75');
  context.selectedNodeURIs.clear();

  context.changeNodePage(2);
  assert.equal(listCalls, 1, 'changing page must NOT trigger API.nodes.list');
  assert.equal(dom.get('nodesBody').children.length, 25);
  assert.equal(dom.get('nodesPageNumDisplay').textContent, '2 / 2');

  // 切换到第 4 子标签 policy 时才按需拉取测速自愈与 IPv6 设置
  context.switchNodesTab('policy');
  await settle();
  assert.equal(settingsGetCalls, 1, 'switching to policy tab lazily fetches settings once');
  assert.equal(dom.get('nodesTabPolicy').classList.contains('hidden'), false);
  assert.equal(dom.get('set_batch_test_concurrency').value, '16');
  assert.equal(dom.get('set_batch_test_connect_timeout_seconds').value, '5');
  assert.equal(dom.get('set_batch_test_timeout_seconds').value, '15');
  assert.equal(dom.get('set_health_disable_threshold').value, '3');
  context.switchNodesTab('pool');

  // 3. 测速进度非重叠轮询：页面隐藏时中止，切页 stopNodeProgressPolling 后回前台不复活
  let resolveSlow;
  pendingProgress = new Promise(r => { resolveSlow = r; });
  context.startTestProgressPolling();
  assert.equal(timers.size, 1);
  const [[tid, t]] = [...timers];
  timers.delete(tid);
  const pollRun = t.fn();
  assert.equal(progressCalls, 2); // 1 from loadNodes auxiliary + 1 from poll
  assert.equal(timers.size, 0, 'must not schedule next poll while request is in flight');

  dom.document.hidden = true;
  dom.document.dispatch('visibilitychange');
  assert.equal(lastSignal.aborted, true, 'hidden page must abort in-flight progress request');
  resolveSlow({ running: true, done: 2, total: 10 });
  await pollRun;
  await settle();
  assert.equal(timers.size, 0);

  // 回到前台恢复轮询
  pendingProgress = null;
  dom.document.hidden = false;
  dom.document.dispatch('visibilitychange');
  assert.equal(timers.size, 1, 'visible page should resume polling when still on nodes page');

  // 切页调用 stopNodeProgressPolling 后，彻底清理，再切回前台不复活
  context.stopNodeProgressPolling();
  assert.equal(timers.size, 0);
  dom.document.hidden = true;
  dom.document.dispatch('visibilitychange');
  dom.document.hidden = false;
  dom.document.dispatch('visibilitychange');
  assert.equal(timers.size, 0, 'stopped progress polling must stay stopped after visibility toggle');

  // 4. 删除操作走语义化 showConfirm 而非原生 confirm()
  context.delNode(nodes75[0].raw_uri);
  context.selectedNodeURIs.add(nodes75[1].raw_uri);
  context.batchDeleteSelectedNodes();
  context.deleteProxyNode('socks5://127.0.0.1:1080');
  context.deleteDisabledProxyNodes();
  await settle();
  assert.equal(confirms.length, 4);
  assert.ok(confirms.every(c => c && typeof c === 'object' && c.title && c.danger === true));
});

test('proxy batch test stops remaining batches immediately when cancelProxyBatchTest is called', async () => {
  const dom = makeMiniDOM();
  const batch1Resolvers = [];
  const tested = [];
  let loadNodesCalls = 0;

  const context = vm.createContext({
    document: dom.document,
    console,
    toast() {},
    loadNodes: async () => { loadNodesCalls++; },
    API: {
      proxyNodes: {
        test: async (uri) => {
          tested.push(uri);
          if (tested.length <= 5) {
            await new Promise(r => { batch1Resolvers.push(r); });
          }
          return { ok: true, elapsed_ms: 50 };
        },
      },
    },
  });
  context.window = context;
  context.lastProxyNodes = Array.from({ length: 8 }, (_, i) => ({ raw_uri: `socks5://127.0.0.1:${1080 + i}` }));

  vm.runInContext(readAsset('page-nodes-api.js'), context);

  const run = context.testAllProxyNodes();
  await settle();
  assert.equal(tested.length, 5, 'only first batch of 5 should start');
  assert.equal(dom.get('btnTestAllProxyNodes').disabled, true);

  context.cancelProxyBatchTest();
  assert.equal(dom.get('btnTestAllProxyNodes').disabled, false);
  batch1Resolvers.forEach(r => r());
  await run;
  await settle();

  assert.equal(tested.length, 5, 'remaining batch of 3 must not start after cancelProxyBatchTest');
  assert.equal(loadNodesCalls, 0, 'loadNodes must not run after cancellation');
});

test('page-subscriptions integrates AdminDirty when policy inputs change and clears after save', async () => {
  const dom = makeMiniDOM();
  const registered = {};
  let syncCalls = 0;
  const context = vm.createContext({
    document: dom.document,
    console,
    esc: s => String(s ?? ''),
    toast() {},
    showConfirm(opts, onOk) { return onOk && onOk(); },
    loadNodes: async () => {},
    startTestProgressPolling() {},
    AdminDirty: {
      register(page, handler) { registered[page] = handler; },
      syncBar() { syncCalls++; },
    },
    API: {
      subscriptions: {
        list: async () => ({
          sources: [],
          settings: { auto_refresh: false, daily_time: '04:00', enable_and_test: true, delete_threshold: 0, delete_mode: 'consecutive' },
          next_fetch: {},
        }),
      },
      settings: { put: async () => ({ ok: true }) },
    },
  });
  context.window = context;
  vm.runInContext(readAsset('page-subscriptions.js'), context);

  assert.ok(registered.nodes, 'subscriptions must register dirty handler for nodes page');
  await context.loadSubscriptions();
  assert.equal(registered.nodes.isDirty(), false);

  dom.get('subDailyTimeInput').value = '06:30';
  assert.equal(context.addSubscriptionDailyTime(), true);
  assert.equal(context.hasUnsavedSubscriptions, true);
  assert.equal(registered.nodes.isDirty(), true);
  assert.ok(syncCalls >= 2);

  await context.saveSubscriptionOptions();
  assert.equal(context.hasUnsavedSubscriptions, false);
  assert.equal(registered.nodes.isDirty(), false);
});

test('page-logs avoids repeated settings.get, uses API.logs.get with AbortController, filters client-side, and preserves upward scroll', async () => {
  const dom = makeMiniDOM();
  dom.get('autoRefreshLogsCheck').checked = true;
  const timers = new Map();
  let nextTimer = 0;
  let settingsGetCalls = 0;
  let logGetCalls = 0;
  let lastSignal = null;
  let logContent = [
    '2026/06/29 01:21:21 [Server] started ok',
    '2026/06/29 01:21:22 [WARN] 警告：延迟偏高',
    '2026/06/29 01:21:23 [ERROR] 上游连接失败 <script>xss</script>',
  ].join('\n');

  const context = vm.createContext({
    document: dom.document,
    console,
    AbortController,
    $: sel => dom.document.querySelector(sel),
    esc: s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])),
    toast() {},
    showConfirm(opts, onOk) { return onOk && onOk(); },
    setTimeout(fn, ms) { timers.set(++nextTimer, { fn, ms }); return nextTimer; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { throw new Error('setInterval must not be used in page-logs.js'); },
    fetch() { throw new Error('raw fetch must not be used in page-logs.js'); },
    API: {
      settings: {
        get: async () => { settingsGetCalls++; return { settings: {} }; },
        put: async () => { throw new Error('retired auto_refresh_logs must not call API.settings.put'); },
      },
      logs: {
        get: async (signal) => {
          logGetCalls++;
          lastSignal = signal;
          return { ok: true, content: logContent };
        },
        reset: async () => ({ ok: true }),
      },
    },
  });

  vm.runInContext(readAsset('page-logs.js'), context);

  // 首次进入：零 settings.get 开销，仅请求 1 次 logs.get
  const uiEl = dom.get('logContentUI');
  uiEl.scrollHeight = 800;
  uiEl.clientHeight = 400;
  uiEl.scrollTop = 0;
  await context.loadLogs();
  assert.equal(settingsGetCalls, 0);
  assert.equal(logGetCalls, 1);
  assert.equal(uiEl.scrollTop, 800, 'first render should scroll to bottom');
  assert.ok(dom.get('logUITbody').innerHTML.includes('&lt;script&gt;xss&lt;/script&gt;'));
  assert.ok(!dom.get('logUITbody').innerHTML.includes('<script>'));
  assert.equal(timers.size, 1);

  // 模拟用户向上滚动查看历史行
  uiEl.scrollTop = 120;
  logContent += '\n2026/06/29 01:21:26 [Server] new line arrived';

  // 触发 3s 自动刷新：不请求 settings.get，并保留当前滚动位置
  const [[tid, t]] = [...timers];
  timers.delete(tid);
  await t.fn();
  assert.equal(settingsGetCalls, 0, 'logs polling must NOT fetch API.settings.get()');
  assert.equal(logGetCalls, 2);
  assert.equal(uiEl.scrollTop, 120, 'auto-refresh must preserve scrollTop when user scrolled up');

  // 客户端即时过滤：按级别与关键字
  dom.get('logLevelFilter').value = 'error';
  context.filterRenderedLogs();
  assert.ok(dom.get('logUITbody').innerHTML.includes('ERRO'));
  assert.ok(!dom.get('logUITbody').innerHTML.includes('started ok'));

  dom.get('logLevelFilter').value = '';
  dom.get('logSearchInput').value = '延迟偏高';
  context.filterRenderedLogs();
  assert.ok(dom.get('logUITbody').innerHTML.includes('WARN'));
  assert.ok(!dom.get('logUITbody').innerHTML.includes('ERRO'));

  // stopLogsPolling 清理定时器和信号
  context.stopLogsPolling();
  assert.equal(timers.size, 0);
  assert.ok(lastSignal);
});

test('page-httplog exports json or csv according to #httpLogExportFormat and uses structured reset confirm', async () => {
  const dom = makeMiniDOM();
  dom.get('httpLogSuccess').value = '0';
  dom.get('httpLogScope').value = 'express';
  const clickedLinks = [];
  const origCreate = dom.document.createElement.bind(dom.document);
  dom.document.createElement = tag => {
    const el = origCreate(tag);
    if (tag === 'a') {
      el.click = () => clickedLinks.push(el.href);
    }
    return el;
  };
  const confirms = [];
  let resetCalls = 0;

  const context = vm.createContext({
    document: dom.document,
    console,
    URLSearchParams,
    localStorage: { getItem: () => null, setItem() {} },
    $: sel => dom.document.querySelector(sel),
    esc: s => String(s ?? ''),
    toast() {},
    openTraceQuery(opts) { traceQueryCalls.push(JSON.parse(JSON.stringify(opts))); },
    showConfirm(opts, onOk) { confirms.push(opts); return onOk && onOk(); },
    API: {
      httpLog: {
        list: async () => ({ items: [], total: 0 }),
        exportUrl: qs => '/api/admin/http-log/export' + (qs ? '?' + qs : ''),
        reset: async () => { resetCalls++; return { ok: true }; },
      },
    },
  });

  vm.runInContext(readAsset('utils.js'), context);
  context.toast = () => {};
  context.showConfirm = (opts, onOk) => { confirms.push(opts); return onOk && onOk(); };
  vm.runInContext(readAsset('page-httplog.js'), context);

  // 验证 HTTP 日志时间与 datetime-local 筛选严格按服务端配置时区换算
  context.setAppTimezone('Asia/Kolkata');
  const expectedUtc = Math.floor(Date.UTC(2026, 6, 15, 12, 30, 0) / 1000);
  assert.equal(context.fmtHTTPTime(expectedUtc), '2026-07-15 18:00:00');
  assert.equal(context.datetimeLocalToUnix('2026-07-15T18:00'), expectedUtc);

  dom.get('httpLogExportFormat').value = 'csv';
  context.httpLogExport();
  dom.get('httpLogExportFormat').value = 'json';
  context.httpLogExport();

  assert.equal(clickedLinks[0], '/api/admin/http-log/export?success=0&scope=express&format=csv');
  assert.equal(clickedLinks[1], '/api/admin/http-log/export?success=0&scope=express&format=json');

  await context.resetHTTPLog();
  assert.equal(resetCalls, 1);
  assert.equal(confirms.length, 1);
  assert.equal(confirms[0].title, '清空 HTTP 诊断日志');
  assert.equal(confirms[0].danger, true);
});

test('page-fingerprint integrates AdminDirty without registering duplicate beforeunload listeners', async () => {
  const dom = makeMiniDOM();
  let beforeUnloadAdded = 0;
  let syncCalls = 0;
  const registered = {};

  const context = vm.createContext({
    document: dom.document,
    console,
    $: sel => dom.document.querySelector(sel),
    esc: s => String(s ?? ''),
    toast() {},
    setTimeout(fn) { fn(); return 1; },
    clearTimeout() {},
    AdminDirty: {
      register(page, handler) { registered[page] = handler; },
      syncBar() { syncCalls++; },
    },
    API: {
      fingerprint: {
        get: async () => ({
          enabled: true,
          mode: 'preset',
          preset: 'chrome_150',
          tls: { mode: 'follow' },
          locale: 'zh-CN',
          locales: ['zh-CN', 'en-US'],
          tls_profiles: ['chrome_144', 'chrome_150'],
          presets: [{ name: 'chrome_150', verified: true, tls_pool: ['chrome_150'], headers: { 'user-agent': 'Chrome/150' } }],
          effective: { active: true, source: 'preset', name: 'chrome_150', tls_pool: ['chrome_150'], ua: 'Chrome/150', verified: true },
        }),
      },
      settings: { put: async () => ({ ok: true }) },
    },
  });
  context.window = context;
  context.addEventListener = (type) => { if (type === 'beforeunload') beforeUnloadAdded++; };

  const fpSrc = readAsset('page-fingerprint.js');
  assert.ok(!fpSrc.includes('reCAPTCHA'), 'fingerprint page must not contain leftover reCAPTCHA text');
  vm.runInContext(fpSrc, context);

  assert.ok(registered.fingerprint, 'fingerprint must register with AdminDirty');
  await context.loadFingerprint();
  assert.equal(beforeUnloadAdded, 0, 'page-fingerprint must not add duplicate beforeunload listener');
  assert.equal(registered.fingerprint.isDirty(), false);

  context.fpMarkDirty();
  assert.equal(registered.fingerprint.isDirty(), true);
  assert.ok(syncCalls >= 2);

  await context.saveFingerprint();
  assert.equal(registered.fingerprint.isDirty(), false);
});

test('page-appearance avoids PAGE_CACHE crash, prevents XSS in presets, leaks zero document mousemove listeners, and skips re-extraction on server theme hit', async () => {
  const dom = makeMiniDOM();
  let themeExtractions = 0;
  let serverThemeMatch = true;
  let deletedFile = null;
  let syncedBg = null;
  const confirms = [];

  const context = vm.createContext({
    document: dom.document,
    console,
    FormData: class FakeFormData { append() {} },
    DEFAULT_BG: "url('background.jpg')",
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    $: sel => dom.document.querySelector(sel),
    toast() {},
    openTraceQuery(opts) { traceQueryCalls.push(JSON.parse(JSON.stringify(opts))); },
    showConfirm(opts, onOk) { confirms.push(opts); return onOk && onOk(); },
    setTimeout(fn) { return 1; },
    clearTimeout() {},
    matchesServerTheme: () => serverThemeMatch,
    applyThemeColorFromBg: () => { themeExtractions++; },
    fetch() { throw new Error('raw fetch must not be used in appearance modules'); },
    API: {
      settings: {
        get: async () => ({
          settings: {
            background_image: "url('background.jpg')",
            background_display: "url('background.jpg')",
            font_size: '15px',
            font_color_type: 'adaptive',
            custom_bg_presets: ['"\' onclick="alert(1)', '#112233'],
          },
        }),
        put: async (v) => { if (v.background_image) syncedBg = v.background_image; return { ok: true }; },
      },
      appearance: {
        listBgs: async () => ({ ok: true, files: ['background12345.webp'] }),
        uploadBg: async () => ({ ok: true, url: "url('/assets/background999.png')" }),
        deleteBg: async (filename) => { deletedFile = filename; return { ok: true }; },
      },
    },
  });
  context.window = context;

  const uiSrc = readAsset('page-appearance-ui.js');
  const apiSrc = readAsset('page-appearance-api.js');
  assert.ok(!uiSrc.includes('PAGE_CACHE'), 'PAGE_CACHE reference must be completely removed');

  vm.runInContext(apiSrc, context);
  vm.runInContext(uiSrc, context);

  // 1. 脚本加载时 document 上绝不能有常驻 mousemove/touchmove/pointermove 监听器
  assert.equal(dom.document.listenerCount('mousemove'), 0, 'must not attach permanent document mousemove listeners');
  assert.equal(dom.document.listenerCount('touchmove'), 0, 'must not attach permanent document touchmove listeners');
  assert.equal(dom.document.listenerCount('pointermove'), 0, 'must not attach permanent document pointermove listeners');

  // 2. initAppearanceFromAuth 命中 matchesServerTheme 时跳过重复取色，未命中时才取色
  context.initAppearanceFromAuth({
    font_size: '16px',
    font_color_type: 'adaptive',
    background_display: "url('background.jpg')",
  });
  assert.equal(dom.get('currentFontSize').textContent, '16px');
  assert.equal(themeExtractions, 0, 'server-computed theme must skip redundant canvas extraction');

  serverThemeMatch = false;
  context.initAppearanceFromAuth({ background_image: 'https://cdn.example.com/bg.jpg' });
  assert.equal(themeExtractions, 1, 'non-matching external theme should trigger extraction');

  // 3. loadAppearance 正常执行（不抛 PAGE_CACHE ReferenceError），并安全渲染预设与键盘可访问性
  serverThemeMatch = true;
  await context.loadAppearance();
  const customThumbs = dom.get('presetsCustom').children;
  assert.equal(customThumbs.length, 2);
  assert.equal(customThumbs[0].getAttribute('role'), 'button');
  assert.equal(customThumbs[0].getAttribute('tabindex'), '0');
  assert.equal(customThumbs[0].hasAttribute('onclick'), false, 'thumb must not use inline onclick attribute');
  assert.equal(customThumbs[0].style.background, undefined, 'malicious CSS background value must be blocked');
  assert.equal(customThumbs[1].style.background, '#112233');

  // 4. 删除 webp 背景图走 API.appearance.deleteBg + showConfirm
  context.deletePreset("url('/assets/background12345.webp')");
  await settle();
  assert.equal(deletedFile, 'background12345.webp');
  assert.equal(confirms.length, 1);
  assert.equal(confirms[0].danger, true);

  // 5. 拖拽期间才挂载 document mousemove，松手及 closeColorPalette 立即卸载
  const svPanel = dom.get('svPanel');
  const palette = dom.get('colorPaletteContainer');
  palette.classList.add('show');
  svPanel.dispatch('mousedown', { clientX: 50, clientY: 50 });
  assert.equal(dom.document.listenerCount('mousemove'), 1, 'mousemove should attach during active drag');
  dom.document.dispatch('mouseup');
  assert.equal(dom.document.listenerCount('mousemove'), 0, 'mousemove must detach immediately on mouseup');

  // 拖拽中途按 Escape 关闭调色板也能彻底清理监听并隐藏面板
  svPanel.dispatch('mousedown', { clientX: 60, clientY: 60 });
  assert.equal(dom.document.listenerCount('mousemove'), 1);
  dom.document.dispatch('keydown', { key: 'Escape' });
  assert.equal(palette.classList.contains('show'), false);
  assert.equal(dom.document.listenerCount('mousemove'), 0, 'closeColorPalette must clean up active drag listeners');

  // 6. applyBgUrl 拦截 javascript: 协议，允许正常 https 链接
  dom.get('bgUrl').value = 'javascript:alert(1)';
  context.applyBgUrl();
  assert.equal(syncedBg, null);

  dom.get('bgUrl').value = "https://example.com/a'b.png";
  context.applyBgUrl();
  await settle();
  assert.equal(syncedBg, "url('https://example.com/a%27b.png')");
});

test('diagnostics and system hubs stop background log polling and close color palette when switching sub-tabs', async () => {
  const dom = makeMiniDOM();
  const dTabs = ['runtime', 'http', 'retention'].map(name => {
    const b = makeFakeElement('button');
    b.dataset.dtab = name;
    return b;
  });
  const sTabs = ['appearance', 'security'].map(name => {
    const b = makeFakeElement('button');
    b.dataset.stab = name;
    return b;
  });
  dom.customQueryAll.set('[data-dtab]', dTabs);
  dom.customQueryAll.set('[data-stab]', sTabs);

  let logStops = 0;
  let logLoads = 0;
  let httpLoads = 0;
  let paletteCloses = 0;

  const context = vm.createContext({
    document: dom.document,
    window: { location: { origin: 'https://admin.example.test', pathname: '/AbCdEfGh12345678/' } },
    $: sel => dom.document.querySelector(sel),
    esc: String,
    toast() {},
    AdminDirty: { register() {}, syncBar() {} },
    loadLogs: () => { logLoads++; },
    stopLogsPolling: () => { logStops++; },
    loadHTTPLog: () => { httpLoads++; },
    loadAppearance: async () => {},
    closeColorPalette: () => { paletteCloses++; },
    API: {
      settings: {
        get: async () => ({ settings: { http_log_enabled: true, admin_path: 'AbCdEfGh12345678' } }),
        put: async () => ({ ok: true }),
      },
    },
  });

  vm.runInContext(readAsset('page-diagnostics.js'), context);
  vm.runInContext(readAsset('page-system.js'), context);

  await context.loadDiagnosticsCenter();
  assert.equal(logLoads, 1);
  assert.equal(dom.get('diagTabRuntime').classList.contains('hidden'), false);

  context.switchDiagnosticsTab('http');
  await settle();
  assert.equal(logStops, 1, 'leaving runtime tab must stop log polling immediately');
  assert.equal(httpLoads, 1);
  assert.equal(dom.get('httpCaptureStateBadge').textContent, '完整 HTTP 日志：已开启');

  await context.loadSystemCenter();
  assert.equal(dom.get('systemTabAppearance').classList.contains('hidden'), false);
  context.switchSystemTab('security');
  await settle();
  assert.equal(paletteCloses, 1, 'leaving appearance sub-tab must automatically close color palette');
  assert.equal(dom.get('systemTabSecurity').classList.contains('hidden'), false);
});

test('appearance glass & background sliders (veil/card/blur/brightness/saturate/bg_blur/radius/size/dual-axis bg_position_x & bg_position), 16MB upload limit, centered palette, and specified theme palette without text tinting', async () => {
  const dom = makeMiniDOM();
  dom.get('sliderVeilOpacity').min = '0';
  dom.get('sliderVeilOpacity').max = '90';
  dom.get('sliderCardOpacity').min = '10';
  dom.get('sliderCardOpacity').max = '95';
  dom.get('sliderGlassBlur').min = '0';
  dom.get('sliderGlassBlur').max = '40';
  dom.get('sliderBgBrightness').min = '20';
  dom.get('sliderBgBrightness').max = '150';
  dom.get('sliderBgSaturate').min = '0';
  dom.get('sliderBgSaturate').max = '180';
  dom.get('sliderBgBlur').min = '0';
  dom.get('sliderBgBlur').max = '24';
  dom.get('sliderCardRadius').min = '0';
  dom.get('sliderCardRadius').max = '32';
  dom.get('sliderBgZoom').min = '10';
  dom.get('sliderBgZoom').max = '500';
  dom.get('sliderBgOffsetX').min = '-100';
  dom.get('sliderBgOffsetX').max = '100';
  dom.get('sliderBgOffsetY').min = '-100';
  dom.get('sliderBgOffsetY').max = '100';
  dom.get('sliderBgFocusX').min = '0';
  dom.get('sliderBgFocusX').max = '100';
  dom.get('sliderBgFocusY').min = '0';
  dom.get('sliderBgFocusY').max = '100';
  dom.get('sliderMobileBgFocusX').min = '0';
  dom.get('sliderMobileBgFocusX').max = '100';
  dom.get('sliderMobileBgFocusY').min = '0';
  dom.get('sliderMobileBgFocusY').max = '100';
  dom.get('sliderMobileBgZoom').min = '10';
  dom.get('sliderMobileBgZoom').max = '500';
  dom.get('sliderMobileBgOffsetX').min = '-100';
  dom.get('sliderMobileBgOffsetX').max = '100';
  dom.get('sliderMobileBgOffsetY').min = '-100';
  dom.get('sliderMobileBgOffsetY').max = '100';
  dom.get('sliderFontSize').min = '12';
  dom.get('sliderFontSize').max = '18';

  const putPayloads = [];
  const toasts = [];
  let uploadedCount = 0;
  let pendingTimerFn = null;

  const context = vm.createContext({
    document: dom.document,
    console,
    FormData: class FakeFormData { append() {} },
    DEFAULT_BG: "url('background.jpg')",
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    $: sel => dom.document.querySelector(sel),
    toast(msg, type) { toasts.push({ msg, type }); },
    showConfirm(opts, onOk) { return onOk && onOk(); },
    setTimeout(fn) { pendingTimerFn = fn; return 1; },
    clearTimeout() { pendingTimerFn = null; },
    innerWidth: 1440,
    innerHeight: 900,
    matchesServerTheme: () => true,
    API: {
      settings: {
        get: async () => ({ settings: { veil_opacity: 67, card_opacity: 67, glass_blur: 0, card_radius: 16, font_size: '14px' } }),
        put: async (v) => { putPayloads.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
      },
      appearance: {
        listBgs: async () => ({ ok: true, files: [] }),
        uploadBg: async () => { uploadedCount++; return { ok: true, url: "url('/assets/background-12mb.webp')" }; },
      },
    },
  });
  context.window = context;

  vm.runInContext(readAsset('page-appearance-api.js'), context);
  vm.runInContext(readAsset('appearance-theme.js'), context);
  vm.runInContext(readAsset('page-appearance-ui.js'), context);

  // 1. initAppearanceFromAuth applies all 13 appearance metrics (including bg_zoom, bg_offset_x, bg_offset_y, dual-axis bg_position_x & bg_position) & specified theme seed without tinting --text-custom
  context.initAppearanceFromAuth({
    veil_opacity: 25,
    card_opacity: 60,
    glass_blur: 20,
    bg_brightness: 85,
    bg_saturate: 120,
    bg_blur: 6,
    card_radius: 22,
    bg_zoom: 125,
    bg_offset_x: -15,
    bg_offset_y: 20,
    bg_size: 'contain',
    bg_position_x: 'left',
    bg_position: 'top',
    font_size: '15px',
    font_color_type: 'specified',
    font_color: '#3b82f6',
  });
  const rootStyle = dom.document.documentElement.style;
  assert.equal(rootStyle.getPropertyValue('--veil-alpha'), '0.25');
  assert.equal(rootStyle.getPropertyValue('--card-alpha'), '0.60');
  assert.equal(rootStyle.getPropertyValue('--glass-blur'), '20px');
  assert.equal(rootStyle.getPropertyValue('--bg-brightness'), '0.85');
  assert.equal(rootStyle.getPropertyValue('--bg-saturate'), '1.20');
  assert.equal(rootStyle.getPropertyValue('--bg-blur'), '6px');
  assert.equal(rootStyle.getPropertyValue('--bg-zoom'), '1.25');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-x'), '-15%');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-y'), '20%');
  assert.equal(rootStyle.getPropertyValue('--bg-scale'), '1.2875');
  assert.equal(rootStyle.getPropertyValue('--radius'), '22px');
  assert.equal(rootStyle.getPropertyValue('--bg-size'), 'contain');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-x'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-y'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos'), '0% 0%');
  assert.equal(dom.get('sliderBgFocusX').value, '0');
  assert.equal(dom.get('sliderBgFocusY').value, '0');
  assert.equal(dom.get('valBgFocusX').textContent, '0%');
  assert.equal(dom.get('valBgFocusY').textContent, '0%');
  assert.equal(dom.get('selBgPositionX').value, 'left');
  assert.equal(dom.get('selBgPosition').value, 'top');
  assert.equal(rootStyle.getPropertyValue('--base-font-size'), '15px');
  assert.equal(rootStyle.getPropertyValue('--text-custom'), '#f6f1e9', 'specified theme color must NEVER tint --text-custom');
  assert.ok(rootStyle.getPropertyValue('--gold'), 'specified theme color derives --gold via HSL palette');
  assert.equal(dom.get('valVeilOpacity').textContent, '25%');
  assert.equal(dom.get('valCardOpacity').textContent, '60%');
  assert.equal(dom.get('valGlassBlur').textContent, '20px');
  assert.equal(dom.get('valBgBrightness').textContent, '85%');
  assert.equal(dom.get('valBgSaturate').textContent, '120%');
  assert.equal(dom.get('valBgBlur').textContent, '6px');
  assert.equal(dom.get('valCardRadius').textContent, '22px');
  assert.equal(dom.get('valBgZoom').textContent, '125%');
  assert.equal(dom.get('valBgOffsetX').textContent, '-15%');
  assert.equal(dom.get('valBgOffsetY').textContent, '20%');
  assert.equal(dom.get('sliderVeilOpacity').getAttribute('aria-valuetext'), '25%');
  assert.equal(dom.get('sliderVeilOpacity').style.getPropertyValue('--control-value'), '25');

  // 2. Dragging sliders updates CSS variables immediately and queues debounced save
  dom.get('sliderVeilOpacity').value = '10';
  dom.get('sliderCardOpacity').value = '35';
  dom.get('sliderGlassBlur').value = '8';
  dom.get('sliderBgBrightness').value = '110';
  dom.get('sliderBgSaturate').value = '90';
  dom.get('sliderBgBlur').value = '4';
  dom.get('sliderCardRadius').value = '16';
  dom.get('sliderBgZoom').value = '150';
  dom.get('sliderBgOffsetX').value = '12';
  dom.get('sliderBgOffsetY').value = '-25';
  dom.get('selectBgSize').value = 'contain';
  dom.get('sliderBgFocusX').value = '100';
  dom.get('sliderBgFocusY').value = '100';
  context.onGlassSliderInput();
  assert.equal(rootStyle.getPropertyValue('--veil-alpha'), '0.10');
  assert.equal(rootStyle.getPropertyValue('--card-alpha'), '0.35');
  assert.equal(rootStyle.getPropertyValue('--glass-blur'), '8px');
  assert.equal(rootStyle.getPropertyValue('--bg-brightness'), '1.10');
  assert.equal(rootStyle.getPropertyValue('--bg-saturate'), '0.90');
  assert.equal(rootStyle.getPropertyValue('--bg-blur'), '4px');
  assert.equal(rootStyle.getPropertyValue('--bg-zoom'), '1.5');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-x'), '12%');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-y'), '-25%');
  assert.equal(rootStyle.getPropertyValue('--bg-scale'), '1.5450');
  assert.equal(rootStyle.getPropertyValue('--radius'), '16px');
  assert.equal(rootStyle.getPropertyValue('--bg-size'), 'contain');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-x'), '100%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-y'), '100%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos'), '100% 100%');
  assert.equal(dom.get('valVeilOpacity').textContent, '10%');
  assert.equal(dom.get('valCardOpacity').textContent, '35%');
  assert.equal(dom.get('valGlassBlur').textContent, '8px');
  assert.equal(dom.get('valBgZoom').textContent, '150%');
  assert.equal(dom.get('valBgOffsetX').textContent, '12%');
  assert.equal(dom.get('valBgOffsetY').textContent, '-25%');
  assert.ok(pendingTimerFn, 'slider input should schedule debounced settings.put');
  await pendingTimerFn();
  assert.deepEqual(putPayloads.at(-1), {
    veil_opacity: 10,
    card_opacity: 35,
    glass_blur: 8,
    bg_brightness: 110,
    bg_saturate: 90,
    bg_blur: 4,
    card_radius: 16,
    bg_zoom: 150,
    bg_offset_x: 12,
    bg_offset_y: -25,
    bg_size: 'contain',
    bg_position_x: 'right',
    bg_position: 'bottom',
    bg_focus_x: 100,
    bg_focus_y: 100,
    mobile_bg_custom: false,
    mobile_bg_size: 'cover',
    mobile_bg_focus_x: 0,
    mobile_bg_focus_y: 0,
    mobile_bg_zoom: 100,
    mobile_bg_offset_x: 0,
    mobile_bg_offset_y: 0,
  });

  // 3. resetGlassMetrics restores all defaults (including focus 50%/50% and mobile defaults) and persists immediately
  await context.resetGlassMetrics();
  assert.equal(rootStyle.getPropertyValue('--veil-alpha'), '0.67');
  assert.equal(rootStyle.getPropertyValue('--card-alpha'), '0.67');
  assert.equal(rootStyle.getPropertyValue('--glass-blur'), '0px');
  assert.equal(rootStyle.getPropertyValue('--bg-brightness'), '1.00');
  assert.equal(rootStyle.getPropertyValue('--bg-saturate'), '1.00');
  assert.equal(rootStyle.getPropertyValue('--bg-blur'), '0px');
  assert.equal(rootStyle.getPropertyValue('--bg-zoom'), '1');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-x'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-y'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-scale'), '1.0000');
  assert.equal(rootStyle.getPropertyValue('--radius'), '16px');
  assert.equal(rootStyle.getPropertyValue('--bg-size'), 'cover');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-x'), '50%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos-y'), '50%');
  assert.equal(rootStyle.getPropertyValue('--bg-pos'), '50% 50%');
  assert.equal(dom.get('sliderBgFocusX').value, '50');
  assert.equal(dom.get('sliderBgFocusY').value, '50');
  assert.equal(dom.get('selBgPositionX').value, 'center');
  assert.equal(dom.get('selBgPosition').value, 'center');
  assert.deepEqual(putPayloads.at(-1), {
    veil_opacity: 67,
    card_opacity: 67,
    glass_blur: 0,
    bg_brightness: 100,
    bg_saturate: 100,
    bg_blur: 0,
    card_radius: 16,
    bg_zoom: 100,
    bg_offset_x: 0,
    bg_offset_y: 0,
    bg_size: 'cover',
    bg_position_x: 'center',
    bg_position: 'center',
    bg_focus_x: 50,
    bg_focus_y: 50,
    mobile_bg_custom: false,
    mobile_bg_size: 'cover',
    mobile_bg_focus_x: 50,
    mobile_bg_focus_y: 50,
    mobile_bg_zoom: 100,
    mobile_bg_offset_x: 0,
    mobile_bg_offset_y: 0,
  });

  // 4. Clicking "自定义主题色" (setFontColorType('specified')) immediately opens palette centered in viewport
  const palette = dom.get('colorPaletteContainer');
  palette.getBoundingClientRect = () => ({ width: 280, height: 380 });
  context.closeColorPalette();
  assert.equal(palette.classList.contains('show'), false);

  context.setFontColorType('specified');
  assert.equal(palette.classList.contains('show'), true, 'setFontColorType("specified") must immediately open palette');
  assert.equal(palette.style.left, '580px', 'centered left = Math.round((1440 - 280) / 2)');
  assert.equal(palette.style.top, '260px', 'centered top = Math.round((900 - 380) / 2)');

  context.setFontColor('#10b981');
  assert.equal(rootStyle.getPropertyValue('--text-custom'), '#f6f1e9', 'setFontColor must keep high-contrast readable text');

  // 5. Local wallpaper upload enforces 16MB limit (allows 12MB, blocks 17MB)
  await context.uploadBg({ target: { value: '12mb.webp', files: [{ size: 12 * 1024 * 1024 }] } });
  assert.equal(uploadedCount, 1, '12MB wallpaper must be accepted under 16MB limit');
  await context.uploadBg({ target: { value: '17mb.png', files: [{ size: 17 * 1024 * 1024 }] } });
  assert.equal(uploadedCount, 1, '17MB wallpaper must be rejected');
  assert.ok(toasts.some(t => t.type === 'err' && t.msg.includes('16MB')));

  // 6. flushAppearanceSettings flushes current state immediately on Ctrl+S / sidebar save
  context.onFontSizeSliderInput('17');
  assert.equal(rootStyle.getPropertyValue('--base-font-size'), '17px');
  await context.flushAppearanceSettings();
  assert.equal(putPayloads.at(-1).font_size, '17px');
});

test('API.fingerprint.verify and verifyOutboundFingerprint display TLS version, ALPN, cipher suite, and sanitized headers', async () => {
  const fetchCalls = [];
  const apiCtx = vm.createContext({
    fetch: async (url, opts) => {
      fetchCalls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true, mode: 'browser' }),
      };
    },
  });
  vm.runInContext(readAsset('api.js'), apiCtx);
  await vm.runInContext('API.fingerprint.verify()', apiCtx);
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/admin/fingerprint/verify');
  assert.equal(fetchCalls[0].opts.method, 'POST');

  const dom = makeMiniDOM();
  const context = vm.createContext({
    document: dom.document,
    console,
    $: sel => dom.document.querySelector(sel),
    esc: s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])),
    toast() {},
    setTimeout(fn) { fn(); return 1; },
    clearTimeout() {},
    AdminDirty: {
      register() {},
      syncBar() {},
      isDirty: () => true,
    },
    API: {
      fingerprint: {
        get: async () => ({
          enabled: true,
          mode: 'preset',
          preset: 'chrome_158',
          tls: { mode: 'follow' },
          locale: 'zh-CN',
          locales: ['zh-CN', 'en-US'],
          tls_profiles: ['chrome_158'],
          presets: [{
            name: 'chrome_158',
            verified: true,
            tls_pool: ['chrome_158'],
            headers: {
              'User-Agent': 'Chrome/158',
              'x-browser-validation': 'legacy-should-be-hidden',
            },
          }],
          effective: { active: true, source: 'preset', name: 'chrome_158', tls_pool: ['chrome_158'], ua: 'Chrome/158' },
        }),
        verify: async () => ({
          ok: true,
          mode: 'browser',
          tls_version: 'TLS 1.3',
          alpn: 'h2',
          cipher_suite: 'TLS_AES_128_GCM_SHA256',
          headers: {
            'User-Agent': 'Mozilla/5.0 Chrome/158.0.0.0 <xss>',
            'Sec-CH-UA': '"Google Chrome";v="158"',
            'x-browser-channel': 'obsolete',
          },
        }),
      },
      settings: { put: async () => ({ ok: true }) },
    },
  });
  context.window = context;

  vm.runInContext(readAsset('page-fingerprint.js'), context);
  await context.loadFingerprint();
  assert.ok(!dom.get('fpPresetArea').innerHTML.includes('x-browser-validation'), 'obsolete x-browser-* headers must be stripped from preset preview');

  await context.verifyOutboundFingerprint();
  const resultHtml = dom.get('fpVerifyResult').innerHTML;
  assert.match(resultHtml, /本地握手验证通过/);
  assert.match(resultHtml, /TLS 1\.3/);
  assert.match(resultHtml, />h2</);
  assert.match(resultHtml, /TLS_AES_128_GCM_SHA256/);
  assert.match(resultHtml, /Sec-CH-UA/);
  assert.match(resultHtml, /&lt;xss&gt;/, 'verified header values must be HTML-escaped');
  assert.ok(!resultHtml.includes('x-browser-channel'), 'obsolete x-browser-* headers must be omitted');
  assert.equal(dom.get('btnVerifyFingerprint').disabled, false);
});

test('dual-layer appearance defaults: DEFAULT_GLASS_METRICS uses 67/67/0/16 while 4 background transforms reset to 100/0/0/cover', async () => {
  const dom = makeMiniDOM();
  const putPayloads = [];
  const context = vm.createContext({
    document: dom.document,
    console,
    FormData: class FakeFormData { append() {} },
    DEFAULT_BG: "url('background.jpg')",
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    $: sel => dom.document.querySelector(sel),
    toast() {},
    showConfirm(opts, onOk) { return onOk && onOk(); },
    setTimeout() { return 1; },
    clearTimeout() {},
    matchesServerTheme: () => true,
    API: {
      settings: {
        get: async () => ({ settings: {} }),
        put: async (v) => { putPayloads.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
      },
      appearance: { listBgs: async () => ({ ok: true, files: [] }) },
    },
  });
  context.window = context;
  vm.runInContext(readAsset('page-appearance-api.js'), context);
  vm.runInContext(readAsset('appearance-theme.js'), context);
  vm.runInContext(readAsset('page-appearance-ui.js'), context);

  const defaultMetrics = JSON.parse(vm.runInContext('JSON.stringify(DEFAULT_GLASS_METRICS)', context));
  assert.deepEqual(defaultMetrics, {
    veil_opacity: 67,
    card_opacity: 67,
    glass_blur: 0,
    bg_brightness: 100,
    bg_saturate: 100,
    bg_blur: 0,
    card_radius: 16,
    bg_zoom: 100,
    bg_offset_x: 0,
    bg_offset_y: 0,
    bg_size: 'cover',
    bg_position_x: 'center',
    bg_position: 'center',
    bg_focus_x: 50,
    bg_focus_y: 50,
    mobile_bg_custom: false,
    mobile_bg_size: 'cover',
    mobile_bg_focus_x: 50,
    mobile_bg_focus_y: 50,
    mobile_bg_zoom: 100,
    mobile_bg_offset_x: 0,
    mobile_bg_offset_y: 0,
  });

  // Simulate initial production preset for built-in wallpaper
  context.initAppearanceFromAuth({
    veil_opacity: 67,
    card_opacity: 67,
    glass_blur: 0,
    card_radius: 16,
    bg_zoom: 200,
    bg_offset_x: 9,
    bg_offset_y: 8,
    bg_size: 'contain',
    bg_focus_x: 50,
    bg_focus_y: 50,
    mobile_bg_custom: true,
    mobile_bg_size: 'cover',
    mobile_bg_focus_x: 44,
    mobile_bg_focus_y: 44,
    mobile_bg_zoom: 167,
    mobile_bg_offset_x: 1,
    mobile_bg_offset_y: 0,
  });
  const rootStyle = dom.document.documentElement.style;
  assert.equal(rootStyle.getPropertyValue('--bg-zoom'), '2');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-x'), '9%');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-y'), '8%');
  assert.equal(rootStyle.getPropertyValue('--bg-size'), 'contain');
  assert.equal(dom.get('inputMobileBgFocusX').value, '44');
  assert.equal(dom.get('inputMobileBgZoom').value, '167');

  // Clicking resetGlassMetrics() restores 67/67/0/16 AND resets desktop/mobile transforms to neutral defaults
  await context.resetGlassMetrics();
  assert.equal(rootStyle.getPropertyValue('--veil-alpha'), '0.67');
  assert.equal(rootStyle.getPropertyValue('--card-alpha'), '0.67');
  assert.equal(rootStyle.getPropertyValue('--glass-blur'), '0px');
  assert.equal(rootStyle.getPropertyValue('--radius'), '16px');
  assert.equal(rootStyle.getPropertyValue('--bg-zoom'), '1');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-x'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-offset-y'), '0%');
  assert.equal(rootStyle.getPropertyValue('--bg-size'), 'cover');
  assert.equal(putPayloads.at(-1).veil_opacity, 67);
  assert.equal(putPayloads.at(-1).card_opacity, 67);
  assert.equal(putPayloads.at(-1).glass_blur, 0);
  assert.equal(putPayloads.at(-1).card_radius, 16);
  assert.equal(putPayloads.at(-1).bg_zoom, 100);
  assert.equal(putPayloads.at(-1).bg_offset_x, 0);
  assert.equal(putPayloads.at(-1).bg_offset_y, 0);
  assert.equal(putPayloads.at(-1).bg_size, 'cover');
  assert.equal(putPayloads.at(-1).bg_focus_x, 50);
  assert.equal(putPayloads.at(-1).bg_focus_y, 50);
  assert.equal(putPayloads.at(-1).mobile_bg_custom, false);
  assert.equal(putPayloads.at(-1).mobile_bg_size, 'cover');
  assert.equal(putPayloads.at(-1).mobile_bg_focus_x, 50);
  assert.equal(putPayloads.at(-1).mobile_bg_focus_y, 50);
  assert.equal(putPayloads.at(-1).mobile_bg_zoom, 100);
  assert.equal(putPayloads.at(-1).mobile_bg_offset_x, 0);
  assert.equal(putPayloads.at(-1).mobile_bg_offset_y, 0);

  // Verify applySharedAppearanceVars fallback when slider fields are omitted
  const sharedStyle = {};
  context.applySharedAppearanceVars({ setProperty: (k, v) => { sharedStyle[k] = v; } }, {});
  assert.equal(sharedStyle['--veil-alpha'], '0.67');
  assert.equal(sharedStyle['--card-alpha'], '0.67');
  assert.equal(sharedStyle['--glass-blur'], '0px');
  assert.equal(sharedStyle['--radius'], '16px');
});

test('background focus previewer, crosshair drag, quick presets, and mobile #gppMobileBgOverride dynamic media style', async () => {
  const dom = makeMiniDOM();
  dom.document.head = makeFakeElement('head');
  const styleNodes = new Map();
  const origGetById = dom.document.getElementById;
  dom.document.getElementById = (id) => {
    if (id === 'gppMobileBgOverride') return styleNodes.get(id) || null;
    return origGetById(id);
  };
  const origCreate = dom.document.createElement;
  dom.document.createElement = (tag) => {
    const el = origCreate(tag);
    if (tag === 'style') {
      const origAppend = dom.document.head.appendChild.bind(dom.document.head);
      dom.document.head.appendChild = (child) => {
        if (child && child.id) styleNodes.set(child.id, child);
        return origAppend(child);
      };
    }
    return el;
  };

  const previewCanvas = dom.get('bgPreviewCanvas');
  previewCanvas.getBoundingClientRect = () => ({ left: 100, top: 50, width: 200, height: 100 });
  const putPayloads = [];
  let pendingTimerFn = null;

  const context = vm.createContext({
    document: dom.document,
    console,
    DEFAULT_BG: "url('background.jpg')",
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    $: sel => dom.document.querySelector(sel),
    toast() {},
    showConfirm(opts, onOk) { return onOk && onOk(); },
    setTimeout(fn) { pendingTimerFn = fn; return 1; },
    clearTimeout() { pendingTimerFn = null; },
    matchesServerTheme: () => true,
    API: {
      settings: {
        get: async () => ({ settings: {} }),
        put: async (v) => { putPayloads.push(JSON.parse(JSON.stringify(v))); return { ok: true }; },
      },
      appearance: { listBgs: async () => ({ ok: true, files: [] }) },
    },
  });
  context.window = context;

  vm.runInContext(readAsset('page-appearance-api.js'), context);
  vm.runInContext(readAsset('appearance-theme.js'), context);
  vm.runInContext(readAsset('page-appearance-ui.js'), context);

  // 1. 零常驻 mousemove 监听
  assert.equal(dom.document.listenerCount('mousemove'), 0);

  // 2. 桌面宽屏画幅点击/拖动十字准星更新 bg_focus_x / bg_focus_y
  context.setBgPreviewAspect('desktop');
  assert.equal(previewCanvas.dataset.aspect, 'desktop');
  previewCanvas.dispatch('mousedown', { clientX: 160, clientY: 75 }); // x=30%, y=25%
  assert.equal(dom.document.listenerCount('mousemove'), 1);
  assert.equal(dom.get('sliderBgFocusX').value, '30');
  assert.equal(dom.get('sliderBgFocusY').value, '25');
  assert.equal(dom.get('bgPreviewCrosshair').style.left, '30%');
  assert.equal(dom.get('bgPreviewCrosshair').style.top, '25%');
  assert.equal(dom.get('bgPreviewCoordReadout').textContent, '焦点 30% × 25%');
  dom.document.dispatch('mouseup');
  assert.equal(dom.document.listenerCount('mousemove'), 0);

  // 3. 快捷点位按钮 & 一键复制桌面参数到窄屏
  context.setBgFocusPreset('desktop', 'x', 0);
  assert.equal(dom.get('sliderBgFocusX').value, '0');
  assert.equal(dom.document.documentElement.style.getPropertyValue('--bg-pos-x'), '0%');
  context.copyDesktopBgToMobile();
  assert.equal(dom.get('sliderMobileBgFocusX').value, '0');
  assert.equal(dom.get('sliderMobileBgFocusY').value, '25');

  // 4. 开启窄屏独立参数并在手机竖屏（9:19.5）画幅拖动十字准星：
  //    仅更新 mobile_bg_focus_x/y，并动态写入 #gppMobileBgOverride 媒体查询规则
  dom.get('chkMobileBgCustom').checked = true;
  dom.get('selectMobileBgSize').value = 'cover';
  dom.get('sliderMobileBgZoom').value = '135';
  dom.get('sliderMobileBgOffsetX').value = '-6';
  dom.get('sliderMobileBgOffsetY').value = '8';
  context.onGlassSliderInput();

  context.setBgPreviewAspect('mobile');
  assert.equal(previewCanvas.dataset.aspect, 'mobile');
  assert.equal(dom.get('bgPreviewTargetBadge').textContent, '当前编辑：窄屏/移动端独立焦点');
  previewCanvas.dispatch('mousedown', { clientX: 240, clientY: 110 }); // x=70%, y=60%
  dom.document.dispatch('mouseup');
  assert.equal(dom.get('sliderMobileBgFocusX').value, '70');
  assert.equal(dom.get('sliderMobileBgFocusY').value, '60');
  assert.equal(dom.get('sliderBgFocusX').value, '0', '窄屏独立编辑不得覆盖桌面水平焦点');

  const overrideStyle = styleNodes.get('gppMobileBgOverride');
  assert.ok(overrideStyle, '应动态创建 #gppMobileBgOverride 样式标签');
  assert.ok(overrideStyle.textContent.includes('@media (max-width: 650px), (max-aspect-ratio: 1/1)'));
  assert.ok(overrideStyle.textContent.includes('--bg-pos-x:70%;--bg-pos-y:60%;--bg-pos:70% 60%'));
  assert.ok(overrideStyle.textContent.includes('--bg-zoom:1.35;--bg-scale:1.3500;--bg-offset-x:-6%;--bg-offset-y:8%'));

  // 5. 关闭窄屏独立开关后清空 #gppMobileBgOverride，预览退回沿用桌面焦点
  dom.get('chkMobileBgCustom').checked = false;
  context.onGlassSliderInput();
  assert.equal(overrideStyle.textContent, '');
  assert.equal(dom.get('bgPreviewTargetBadge').textContent, '当前预览：沿用桌面端焦点');
  assert.ok(pendingTimerFn);
  await pendingTimerFn();
  assert.equal(putPayloads.at(-1).mobile_bg_custom, false);
  assert.equal(putPayloads.at(-1).mobile_bg_focus_x, 70);
  assert.equal(putPayloads.at(-1).mobile_bg_focus_y, 60);

  // 6. applySharedAppearanceVars 兼容仅提供旧字段 bg_position_x / bg_position，并支持扩展范围与 0.1% 精细精度
  const shared = {};
  context.applySharedAppearanceVars({ setProperty: (k, v) => { shared[k] = v; } }, {
    bg_position_x: 'right',
    bg_position: 'top',
  });
  assert.equal(shared['--bg-pos-x'], '100%');
  assert.equal(shared['--bg-pos-y'], '0%');
  assert.equal(shared['--bg-pos'], '100% 0%');

  const fineShared = {};
  context.applySharedAppearanceVars({ setProperty: (k, v) => { fineShared[k] = v; } }, {
    card_radius: 0,
    bg_zoom: 500,
    bg_offset_x: -99.5,
    bg_offset_y: 88.34,
    bg_focus_x: 44.3,
    bg_focus_y: 50.0,
    mobile_bg_custom: true,
    mobile_bg_size: 'cover',
    mobile_bg_focus_x: 44.3,
    mobile_bg_focus_y: 12.7,
    mobile_bg_zoom: 10,
    mobile_bg_offset_x: -75.5,
    mobile_bg_offset_y: 91.2,
  });
  assert.equal(fineShared['--radius'], '0px');
  assert.equal(fineShared['--bg-zoom'], '5');
  assert.equal(fineShared['--bg-offset-x'], '-99.5%');
  assert.equal(fineShared['--bg-offset-y'], '88.3%');
  assert.equal(fineShared['--bg-pos-x'], '44.3%');
  assert.equal(fineShared['--bg-pos-y'], '50%');
  assert.equal(fineShared['--bg-pos'], '44.3% 50%');
  assert.ok(overrideStyle.textContent.includes('--bg-pos-x:44.3%;--bg-pos-y:12.7%;--bg-pos:44.3% 12.7%'));
  assert.ok(overrideStyle.textContent.includes('--bg-zoom:0.10;--bg-scale:0.1000;--bg-offset-x:-75.5%;--bg-offset-y:91.2%'));

  // 7. 紧凑数字微调输入框双向联动、越界归位、以及取景预览框拖拽/方向键 0.1% 精度
  context.setBgPreviewAspect('desktop');
  const numFocusX = dom.get('inputBgFocusX');
  numFocusX.value = '44.3';
  context.onGlassNumberInput('bg_focus_x', numFocusX);
  assert.equal(dom.get('sliderBgFocusX').value, '44.3');
  assert.equal(dom.get('valBgFocusX').textContent, '44.3%');
  assert.equal(dom.document.documentElement.style.getPropertyValue('--bg-pos-x'), '44.3%');
  assert.equal(dom.get('bgPreviewCrosshair').style.left, '44.3%');

  const numOffsetX = dom.get('inputBgOffsetX');
  numOffsetX.value = '-';
  context.onGlassNumberInput('bg_offset_x', numOffsetX);
  assert.equal(numOffsetX.value, '-', '输入负号中间态时不应打断输入框');
  numOffsetX.value = '150';
  context.onGlassNumberCommit('bg_offset_x', numOffsetX);
  assert.equal(numOffsetX.value, '100', '失焦提交超界值应归位至 100');
  assert.equal(dom.get('sliderBgOffsetX').value, '100');

  const numRadius = dom.get('inputCardRadius');
  numRadius.value = '0';
  context.onGlassNumberCommit('card_radius', numRadius);
  assert.equal(dom.document.documentElement.style.getPropertyValue('--radius'), '0px');
  assert.equal(dom.get('sliderCardRadius').value, '0');

  // 预览画布拖拽保留 1 位小数（left=100, width=200 => 188.6 -> 44.3%; top=50, height=100 => 94.3 -> 44.3%）
  previewCanvas.dispatch('mousedown', { clientX: 188.6, clientY: 94.3 });
  dom.document.dispatch('mouseup');
  assert.equal(dom.get('sliderBgFocusX').value, '44.3');
  assert.equal(dom.get('sliderBgFocusY').value, '44.3');
  assert.equal(dom.get('inputBgFocusX').value, '44.3');
  assert.equal(dom.get('bgPreviewCoordReadout').textContent, '焦点 44.3% × 44.3%');

  // 预览画布方向键 0.1% 精细微调 & Shift+方向键 1% 微调
  previewCanvas.dispatch('keydown', { key: 'ArrowRight', shiftKey: false });
  assert.equal(dom.get('sliderBgFocusX').value, '44.4');
  previewCanvas.dispatch('keydown', { key: 'ArrowDown', shiftKey: true });
  assert.equal(dom.get('sliderBgFocusY').value, '45.3');
  await pendingTimerFn();
  assert.equal(putPayloads.at(-1).bg_focus_x, 44.4);
  assert.equal(putPayloads.at(-1).bg_focus_y, 45.3);
  assert.equal(putPayloads.at(-1).card_radius, 0);
});
