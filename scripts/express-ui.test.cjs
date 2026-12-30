const assert = require('node:assert/strict');
const { test } = require('node:test');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const engineSource = fs.readFileSync(path.join(assetsDir, 'page-engine.js'), 'utf8');
const personalSource = fs.readFileSync(path.join(assetsDir, 'page-personal.js'), 'utf8');
const settle = async () => { for (let i = 0; i < 8; i++) await new Promise(setImmediate); };

function makeAccountRow(opts = {}) {
  const maskedOrigin = opts.masked_origin || '';
  const maskedDisplay = opts.masked_display ? '1' : '0';
  return {
    dataset: { accountId: opts.id || '', hasKey: opts.has_key ? '1' : '0', maskedOrigin },
    classList: { contains: () => false },
    removed: false,
    remove() { this.removed = true; },
    querySelector(sel) {
      if (sel === '.ex-acc-enabled') return { checked: opts.disabled ? false : true };
      if (sel === '.ex-acc-name') return { value: opts.name || '' };
      if (sel === '.ex-acc-project') return { value: opts.project_id || '' };
      if (sel === '.ex-acc-key') {
        return {
          value: opts.api_key !== undefined ? opts.api_key : (opts.masked_display ? maskedOrigin : ''),
          dataset: { maskedDisplay, maskedOrigin },
        };
      }
      return null;
    },
  };
}

function parseRowsFromHtml(html) {
  const rows = [];
  for (const m of String(html || '').matchAll(/<tr\b([^>]*)>([\s\S]*?)<\/tr>/gi)) {
    const trAttrs = m[1];
    const inner = m[2];
    if (/ex-acc-empty/.test(trAttrs)) continue;
    const idMatch = trAttrs.match(/data-account-id="([^"]*)"/);
    const hasKeyMatch = trAttrs.match(/data-has-key="([^"]*)"/);
    const maskedOriginMatch = trAttrs.match(/data-masked-origin="([^"]*)"/);
    const enabled = /class="ex-acc-enabled"[^>]*checked/.test(inner);
    const nameMatch = inner.match(/class="ex-acc-name"[^>]*value="([^"]*)"/);
    const projMatch = inner.match(/class="ex-acc-project[^"]*"[^>]*value="([^"]*)"/);
    const keyMatch = inner.match(/class="ex-acc-key[^"]*"[^>]*value="([^"]*)"/);
    const maskedDispMatch = inner.match(/data-masked-display="([^"]*)"/);
    rows.push(makeAccountRow({
      id: idMatch ? idMatch[1] : '',
      has_key: hasKeyMatch ? hasKeyMatch[1] === '1' : false,
      masked_origin: maskedOriginMatch ? maskedOriginMatch[1] : '',
      masked_display: maskedDispMatch ? maskedDispMatch[1] === '1' : false,
      disabled: !enabled,
      name: nameMatch ? nameMatch[1] : '',
      project_id: projMatch ? projMatch[1] : '',
      api_key: keyMatch ? keyMatch[1] : '',
    }));
  }
  return rows;
}

function createWorkbenchHarness(opts = {}) {
  const elements = new Map();
  const calls = [];
  const toasts = [];
  const fpSavedFlags = [];
  let accountRows = opts.accountRows || null;

  const element = (id) => {
    if (!elements.has(id)) {
      const classes = new Set();
      const listeners = {};
      const el = {
        id,
        value: '',
        checked: false,
        disabled: false,
        textContent: '',
        html: '',
        writes: 0,
        dataset: {},
        classList: {
          contains: c => classes.has(c),
          add: c => classes.add(c),
          remove: c => classes.delete(c),
          toggle(c, v) {
            if (v === undefined) {
              if (classes.has(c)) classes.delete(c);
              else classes.add(c);
            } else if (v) classes.add(c);
            else classes.delete(c);
          },
        },
        get innerHTML() { return this.html; },
        set innerHTML(v) { this.html = v; this.writes++; },
        insertAdjacentHTML(pos, chunk) { this.html += chunk; this.writes++; },
        querySelector() { return null; },
        querySelectorAll(sel) {
          if (id === 'exRaceAccountsBody' && sel === 'tr') {
            return accountRows !== null ? accountRows : parseRowsFromHtml(this.html);
          }
          return [];
        },
        addEventListener(type, fn) { listeners[type] = fn; },
        dispatch(type, ev = {}) { if (listeners[type]) listeners[type](ev); },
        setAttribute() {},
        focus() {},
      };
      elements.set(id, el);
    }
    return elements.get(id);
  };

  const expressSettings = {
    stream_heartbeat_seconds: opts.streamHeartbeat ?? 5,
    ...(opts.exitCooldown !== undefined ? { exit_cooldown_seconds: opts.exitCooldown } : {}),
    winner_timeout_seconds: opts.winnerTimeout ?? 0,
    settings: {
      enabled: true,
      retry_interval_seconds: 3,
      switch_after_429: 3,
      attempt_wait_timeout_seconds: 600,
      stream_idle_timeout_seconds: 600,
      response_idle_timeout_seconds: 1200,
      ...(opts.settingsExitCooldown !== undefined ? { exit_cooldown_seconds: opts.settingsExitCooldown } : {}),
      ...(opts.headerMode !== undefined ? { upstream_header_mode: opts.headerMode } : {}),
      locations: opts.locations || ['global'],
    },
  };
  const globalSettings = Object.assign({
    personal_gateway_enabled: true,
    personal_send_priority_headers: false,
    stream_heartbeat_seconds: 5,
    max_concurrent: 64,
    request_total_timeout_seconds: 0,
    max_request_mb: 128,
    max_spill_mb: 1024,
  }, opts.globalSettings || {});

  const raceAccounts = opts.raceAccounts || {
    mode: 'proxy',
    accounts: [
      { id: 'acc-1', name: '主项目', project_id: 'proj-alpha', has_key: true, key_masked: 'AIzaSy••••••••••••••••••••8f2a', disabled: false },
    ],
  };

  const dirtyRegistrations = {};
  const AdminDirty = {
    register(page, h) { dirtyRegistrations[page] = h; },
    syncBar() {},
  };

  const raw = async (url, options = {}) => {
    calls.push({ url, options });
    if (url.endsWith('/express/race-accounts')) {
      if (options.method === 'PUT') return { ok: true };
      return raceAccounts;
    }
    if (url.endsWith('/express/settings')) {
      if (options.method === 'PUT') return { ok: true };
      return expressSettings;
    }
    if (url.endsWith('/admin/settings')) {
      if (options.method === 'PUT') return { ok: true };
      return { settings: globalSettings };
    }
    return { ok: true };
  };

  const windowObj = {
    location: { origin: 'https://example.test' },
    hasUnsavedPersonal: false,
    hasUnsavedEngine: false,
    hasUnsavedFingerprint: false,
    addEventListener() {},
  };

  const context = vm.createContext({
    console,
    document: {
      hidden: false,
      getElementById: element,
      querySelectorAll: () => [],
      addEventListener() {},
    },
    AbortController,
    window: windowObj,
    AdminDirty,
    loadFingerprint: async () => {},
    saveFingerprint: async (enabledFlag) => { fpSavedFlags.push(enabledFlag); return true; },
    esc: s => String(s ?? '').replace(/[&<>"']/g, '_'),
    $: s => element(s.startsWith('#') ? s.slice(1) : s),
    toast(msg, type) { toasts.push({ msg, type: type || 'info' }); },
    copyText() {},
    API: {
      raw,
      settings: {
        get: () => raw('/api/admin/settings'),
        put: (v) => raw('/api/admin/settings', { method: 'PUT', body: JSON.stringify({ settings: v }) }),
      },
      express: {
        getSettings: () => raw('/api/admin/express/settings'),
        putSettings: (v) => raw('/api/admin/express/settings', { method: 'PUT', body: JSON.stringify(v) }),
        getAccounts: () => raw('/api/admin/express/race-accounts'),
        putAccounts: (payload) => raw('/api/admin/express/race-accounts', { method: 'PUT', body: JSON.stringify(payload) }),
      },
      keys: {
        list: async () => ({ keys: [] }),
      },
    },
  });

  vm.runInContext(personalSource, context);
  vm.runInContext(engineSource, context);

  return {
    expressSettings,
    run: s => vm.runInContext(s, context),
    calls,
    fpSavedFlags,
    element,
    toasts,
    windowObj,
    dirtyRegistrations,
    setAccountRows: (rows) => { accountRows = rows; },
  };
}

test('engine polling tab loads/saves locations, stream_heartbeat_seconds, exit_cooldown_seconds (default 60, supports 0), forward header fallback, and winner_timeout_seconds', async () => {
  const h = createWorkbenchHarness({ locations: ['us', 'global'], streamHeartbeat: 5 });
  await h.run('loadEngineCenter()');
  await settle();

  assert.ok(h.dirtyRegistrations.engine, 'page-engine must register AdminDirty handler');
  assert.equal(h.element('exLocation').value, 'us\nglobal');
  assert.equal(h.element('exStreamHeartbeat').value, 5);
  assert.equal(h.element('exExitCooldown').value, 60, 'exit_cooldown_seconds defaults to 60 when omitted');
  assert.equal(h.element('exWinner').value, 0);
  assert.equal(h.element('exUpstreamHeaderMode').value, 'forward');
  assert.match(h.element('exHeaderModeSummary').textContent, /原样转发客户端/);

  h.element('exLocation').value = 'Global\nUS, europe-west1；global';
  h.element('exStreamHeartbeat').value = '10';
  h.element('exExitCooldown').value = '45';
  h.element('exWinner').value = '0';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), true);

  let saved = JSON.parse(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal(saved.location, 'global');
  assert.deepEqual(saved.locations, ['global', 'us', 'europe-west1']);
  assert.equal(saved.stream_heartbeat_seconds, 10);
  assert.equal(saved.exit_cooldown_seconds, 45);
  assert.equal(saved.winner_timeout_seconds, 0);
  assert.ok(!('carbon_attempt_wait_timeout_seconds' in saved), 'retired carbon wait timeout must not be sent');

  // 0 disables stream heartbeat and exit cooldown cleanly; negative / fractional values are rejected
  h.element('exStreamHeartbeat').value = '0';
  h.element('exExitCooldown').value = '0';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), true);
  saved = JSON.parse(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal(saved.stream_heartbeat_seconds, 0);
  assert.equal(saved.exit_cooldown_seconds, 0);

  h.element('exStreamHeartbeat').value = '-1';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  h.element('exStreamHeartbeat').value = '5';

  h.element('exExitCooldown').value = '-5';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  h.element('exExitCooldown').value = '1.5';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  h.element('exExitCooldown').value = '60';

  // Explicit 0 from backend is preserved instead of falling back to 60
  const hZeroCd = createWorkbenchHarness({ settingsExitCooldown: 0 });
  await hZeroCd.run('loadEngineCenter()');
  await settle();
  assert.equal(hZeroCd.element('exExitCooldown').value, 0);

  // Path-containing location rejected
  h.element('exStreamHeartbeat').value = '5';
  const beforeCount = h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').length;
  h.element('exLocation').value = 'global/other';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  assert.equal(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').length, beforeCount);
});

test('engine headers tab supports all 4 upstream_header_mode options and links browser mode to Chrome fingerprint workbench', async () => {
  const h = createWorkbenchHarness({ headerMode: 'deepseek' });
  await h.run('loadEngineCenter()');
  await settle();

  // Default deepseek hides browser workbench and shows 3-version summary
  assert.equal(h.element('fpBrowserWorkbench').classList.contains('hidden'), true);
  assert.match(h.element('exHeaderModeSummary').textContent, /0\.3\.0-rc\.1.*0\.3\.0-alpha\.1.*0\.2\.2-rc\.5/);

  // Switching to 'browser' expands #fpBrowserWorkbench and saves browser_fingerprint_enabled = true
  h.element('exUpstreamHeaderMode').value = 'browser';
  h.element('exUpstreamHeaderMode').dispatch('change');
  assert.equal(h.element('fpBrowserWorkbench').classList.contains('hidden'), false);
  assert.match(h.element('exHeaderModeSummary').textContent, /uTLS \+ Client Hints/);
  assert.equal(await h.run('saveEngineHeadersAndFingerprint()'), true);
  assert.equal(h.fpSavedFlags.at(-1), true);
  let hdrSaved = JSON.parse(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal(hdrSaved.upstream_header_mode, 'browser');

  // Switching to 'forward' or 'none' collapses browser workbench and syncs browser_fingerprint_enabled = false
  for (const mode of ['forward', 'none']) {
    h.element('exUpstreamHeaderMode').value = mode;
    h.element('exUpstreamHeaderMode').dispatch('change');
    assert.equal(h.element('fpBrowserWorkbench').classList.contains('hidden'), true);
    assert.equal(await h.run('saveEngineHeadersAndFingerprint()'), true);
    assert.equal(h.fpSavedFlags.at(-1), false);
    hdrSaved = JSON.parse(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').at(-1).options.body);
    assert.equal(hdrSaved.upstream_header_mode, mode);
  }
});

test('engine limits tab loads, validates, and saves the 4 concurrency & boundary settings (retired max_n removed)', async () => {
  const h = createWorkbenchHarness();
  await h.run('loadEngineCenter()');
  await settle();

  assert.equal(h.element('set_max_concurrent').value, 64);
  assert.equal(h.element('set_request_total_timeout_seconds').value, 0);
  assert.equal(h.element('set_max_request_mb').value, 128);
  assert.equal(h.element('set_max_spill_mb').value, 1024);

  h.element('set_max_concurrent').value = '128';
  h.element('set_request_total_timeout_seconds').value = '0';
  h.element('set_max_request_mb').value = '64';
  h.element('set_max_spill_mb').value = '1024';
  assert.equal(await h.run('saveEngineLimitsSettings()'), true);

  const putReq = JSON.parse(h.calls.filter(c => c.url.endsWith('/admin/settings') && c.options.method === 'PUT').at(-1).options.body);
  assert.deepEqual(putReq.settings, {
    max_concurrent: 128,
    request_total_timeout_seconds: 0,
    max_request_mb: 64,
    max_spill_mb: 1024,
  });
  assert.ok(!('max_n' in putReq.settings), 'retired max_n must not be saved');

  h.element('set_max_request_mb').value = '0';
  assert.equal(await h.run('saveEngineLimitsSettings()'), false);
});

test('personal managed race-accounts displays 20-bullet exposed mask, restores origin mask on empty blur, blocks bullet/dot mask paste, and blocks all 7 misplaced secret prefixes', async () => {
  const h = createWorkbenchHarness();
  await h.run('loadPersonalCenter()');
  await settle();

  // Verify unified formatGoogleKeyMask rule (consistent between utils.js & page-personal.js)
  const dots20 = '•'.repeat(20);
  assert.equal(h.run("formatGoogleKeyMask('')"), '');
  assert.equal(h.run("formatGoogleKeyMask('short')"), dots20);
  assert.equal(h.run("formatGoogleKeyMask('abcdef')"), 'ab' + dots20 + 'ef');
  assert.equal(h.run("formatGoogleKeyMask('AIzaSy1234568f2a')"), 'AIzaSy' + dots20 + '8f2a');
  assert.equal(h.run("formatGoogleKeyMask('AQ.Ab8RN69999xYz')"), 'AQ.Ab8' + dots20 + '9xYz');
  assert.equal(h.run("maskKey('sk-abcdef1234569876')"), 'sk-abc' + dots20 + '9876');

  assert.equal(h.element('set_personal_outbound_mode').value, 'proxy');
  assert.equal(h.element('set_personal_project_rotation').value, 'sequential');
  assert.equal(h.element('set_personal_send_priority_headers').checked, false);

  // When neither settings nor raceAccounts specifies mode or priority headers, defaults to direct / sequential / false
  const hDefaults = createWorkbenchHarness({ globalSettings: { personal_send_priority_headers: undefined }, raceAccounts: { accounts: [] } });
  await hDefaults.run('loadPersonalCenter()');
  await settle();
  assert.equal(hDefaults.element('set_personal_outbound_mode').value, 'direct');
  assert.equal(hDefaults.element('set_personal_project_rotation').value, 'sequential');
  assert.equal(hDefaults.element('set_personal_send_priority_headers').checked, false);
  const tbodyHtml = h.element('exRaceAccountsBody').html;
  assert.ok(tbodyHtml.includes('proj-alpha'));
  assert.ok(tbodyHtml.includes('type="text"'));
  assert.ok(tbodyHtml.includes(`value="AIzaSy${dots20}8f2a"`), 'saved account row displays 20-bullet exposed mask directly in value');
  assert.ok(tbodyHtml.includes('data-masked-display="1"'));
  assert.ok(tbodyHtml.includes('placeholder="输入 Google API Key"'));
  assert.ok(!tbodyHtml.includes('ex-acc-key-hint'), 'verbose hint below key input must be removed');
  assert.ok(!tbodyHtml.includes('留空保留原密钥'), 'verbose placeholder must be removed');

  // Check admin.html table header is clean "Google API Key" and engine wait timeout links to go('models')
  const adminHtml = fs.readFileSync(path.join(assetsDir, 'admin.html'), 'utf8');
  assert.ok(adminHtml.includes('<th scope="col">Google API Key</th>'));
  assert.ok(adminHtml.includes('<th scope="col">密钥</th>'));
  assert.ok(!adminHtml.includes('<th scope="col">密钥掩码</th>'));
  assert.ok(!adminHtml.includes('id="exRaceMode"'));
  assert.ok(!adminHtml.includes('Google API Key（脱敏保护）'));
  assert.ok(adminHtml.includes('<label for="exWaitTimeout">默认排队超时（秒，仅流式生效）</label>'));
  assert.ok(adminHtml.includes('（若用户设置了 /cs+时间，则以用户设置的超时为准）'));
  assert.ok(adminHtml.includes('<label for="set_max_concurrent">最大在途请求数</label>'));
  assert.ok(adminHtml.includes('默认 128 MB。'));
  assert.ok(adminHtml.includes('onclick="go(\'models\')">模型与计价</button>'));

  // Focus & empty-blur UX: focusing unmodified mask selects it; blurring after clearing restores dataset.maskedOrigin
  let selectedCount = 0;
  const mockKeyInput = {
    value: `AIzaSy${dots20}8f2a`,
    dataset: { maskedDisplay: '1', maskedOrigin: `AIzaSy${dots20}8f2a` },
    classList: { contains: c => c === 'ex-acc-key' },
    select() { selectedCount++; },
  };
  h.element('exAccountsForm').dispatch('focusin', { target: mockKeyInput });
  assert.equal(selectedCount, 1);
  mockKeyInput.value = '';
  h.element('exAccountsForm').dispatch('input', { target: mockKeyInput });
  assert.equal(mockKeyInput.dataset.maskedDisplay, '0');
  h.element('exAccountsForm').dispatch('focusout', { target: mockKeyInput });
  assert.equal(mockKeyInput.value, `AIzaSy${dots20}8f2a`);
  assert.equal(mockKeyInput.dataset.maskedDisplay, '1');

  // 1. Saving parsed rows directly without editing masked row sends api_key: "" so backend preserves original secret
  assert.equal(await h.run('saveExpressRaceAccounts({preventDefault(){}})'), true);
  let savedPayload = JSON.parse(h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal(savedPayload.accounts.length, 1);
  assert.equal(savedPayload.accounts[0].id, 'acc-1');
  assert.equal(savedPayload.accounts[0].api_key, '', 'untouched masked input must submit empty api_key');

  // 2. Editing masked row to a new key submits the new plaintext key; clearing masked row still preserves original key
  h.setAccountRows([
    makeAccountRow({ id: 'acc-1', name: '主项目', project_id: 'proj-alpha', api_key: 'AQ.ReplacedNewSecretKey', has_key: true, masked_origin: `AIzaSy${dots20}8f2a`, masked_display: false, disabled: false }),
    makeAccountRow({ id: 'acc-2', name: '保留组', project_id: 'proj-keep', api_key: `AIzaSy${dots20}8888`, has_key: true, masked_origin: `AIzaSy${dots20}8888`, masked_display: true, disabled: false }),
    makeAccountRow({ id: '', name: '备用组', project_id: 'proj-beta', api_key: 'AIzaNewKey123456', has_key: false, disabled: false }),
    makeAccountRow({ id: '', name: '禁用组', project_id: 'proj-disabled', api_key: '', has_key: false, disabled: true }),
  ]);
  assert.equal(await h.run('saveExpressRaceAccounts({preventDefault(){}})'), true);
  assert.equal(h.windowObj.hasUnsavedPersonal, false);

  savedPayload = JSON.parse(h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal('enabled' in savedPayload, false, 'retired enabled field must be omitted from race-accounts payload');
  assert.equal('mode' in savedPayload, false, 'outbound mode moved to personal settings');
  assert.equal(savedPayload.accounts.length, 4);
  assert.equal(savedPayload.accounts[0].api_key, 'AQ.ReplacedNewSecretKey', 'edited row replaces secret');
  assert.equal(savedPayload.accounts[1].api_key, '', 'unmodified masked row keeps original secret');
  assert.equal(savedPayload.accounts[2].api_key, 'AIzaNewKey123456');

  // 3. Pasting damaged/different mask containing '•' or '·' into new or edited row is immediately rejected
  for (const badMaskedKey of [`AIzaSy${dots20}9999`, 'AIza····9999']) {
    const beforePut = h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').length;
    h.setAccountRows([
      makeAccountRow({ id: 'acc-1', name: '误粘掩码', project_id: 'proj-alpha', api_key: badMaskedKey, has_key: true, masked_origin: `AIzaSy${dots20}8f2a`, masked_display: false, disabled: false }),
    ]);
    assert.equal(await h.run('saveExpressRaceAccounts({preventDefault(){}})'), false);
    assert.equal(h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').length, beforePut);
  }

  // Reject all 7 misplaced prefixes: AIza, AQ., vxe1., vpub1., vpriv1., vx1., sk-
  for (const badId of [
    'AIzaDummyFakeKey123',
    'AQ.DummyFakeExpressKey',
    'vxe1.sealedBundle123',
    'vpub1.publicKey123',
    'vpriv1.privateKey123',
    'vx1.eyJ2IjoxfQ',
    'sk-service-secret',
  ]) {
    const before = h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').length;
    h.setAccountRows([
      makeAccountRow({ id: '', name: '误填组', project_id: badId, api_key: 'some-key', disabled: false }),
    ]);
    const ok = await h.run('saveExpressRaceAccounts({preventDefault(){}})');
    assert.equal(ok, false, `should reject misplaced key prefix in project_id: ${badId}`);
    assert.equal(h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').length, before);
  }
  assert.doesNotMatch(engineSource, /[\u{1F300}-\u{1FAFF}]/u, 'page-engine.js must not contain emoji');
});

test('personal accounts batch text import deduplicates project_id,key pairs and reports exact line errors when key is placed on the left', async () => {
  const h = createWorkbenchHarness({
    raceAccounts: { mode: 'proxy', accounts: [] },
  });
  await h.run('loadPersonalCenter()');
  await settle();

  // 1. Misplaced API key on line 2 must fail with explicit line number & anti-swap message
  const badBatch = [
    'my-project-01,AIzaSyValidKey001',
    'AIzaSySwappedKey002,my-project-02',
  ].join('\n');
  assert.equal(h.run(`applyBatchImportExpressAccounts(${JSON.stringify(badBatch)})`), false);
  assert.match(h.element('exBatchImportErr').textContent, /第 2 行.*逗号左侧/);

  // 2. Full-width Chinese comma rejected with helpful hint
  assert.equal(h.run(`applyBatchImportExpressAccounts('proj-cn，AIzaKey')`), false);
  assert.match(h.element('exBatchImportErr').textContent, /中文逗号/);

  // 3. Valid multi-line batch trims blank lines, deduplicates identical project_id+key pairs, and appends rows
  const validBatch = [
    '',
    '  gcp-prod-01 , AIzaSyKeyOne  ',
    'gcp-prod-02,AQ.Ab8RN6KeyTwo',
    'gcp-prod-01,AIzaSyKeyOne',
    '  ',
  ].join('\n');
  assert.equal(h.run(`applyBatchImportExpressAccounts(${JSON.stringify(validBatch)})`), true);
  assert.equal(h.element('exBatchImportErr').textContent, '');
  assert.equal(h.windowObj.hasUnsavedPersonal, true);

  // Re-importing one existing + one new only appends the new pair
  assert.equal(h.run(`applyBatchImportExpressAccounts('gcp-prod-01,AIzaSyKeyOne\\ngcp-prod-03,AIzaSyKeyThree')`), true);

  assert.equal(await h.run('saveExpressRaceAccounts()'), true);
  const putBody = JSON.parse(h.calls.filter(c => c.url.endsWith('/race-accounts') && c.options.method === 'PUT').at(-1).options.body);
  assert.deepEqual(
    putBody.accounts.map(a => [a.project_id, a.api_key, a.disabled]),
    [
      ['gcp-prod-01', 'AIzaSyKeyOne', false],
      ['gcp-prod-02', 'AQ.Ab8RN6KeyTwo', false],
      ['gcp-prod-03', 'AIzaSyKeyThree', false],
    ],
  );
});

test('engine exit node selection & exploration strategy loads defaults, validates rank3 >= rank2 and bounds, preserves 0/false, and hot-saves', async () => {
  const h = createWorkbenchHarness();
  await h.run('loadEngineCenter()');
  await settle();

  assert.equal(h.element('exExitExplorationInterval').value, 5);
  assert.equal(h.element('exExitSuccessWindowHours').value, 168);
  assert.equal(h.element('exExitRank2Threshold').value, 3);
  assert.equal(h.element('exExitRank3Threshold').value, 10);
  assert.equal(h.element('exExitAllowBorrowCooling').checked, true);

  // Valid custom values including 0 (disable exploration) and false (forbid borrowing cooling)
  h.element('exExitExplorationInterval').value = '0';
  h.element('exExitSuccessWindowHours').value = '24';
  h.element('exExitRank2Threshold').value = '5';
  h.element('exExitRank3Threshold').value = '15';
  h.element('exExitAllowBorrowCooling').checked = false;
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), true);
  const saved = JSON.parse(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').at(-1).options.body);
  assert.equal(saved.exit_exploration_interval, 0);
  assert.equal(saved.exit_success_window_hours, 24);
  assert.equal(saved.exit_rank2_threshold, 5);
  assert.equal(saved.exit_rank3_threshold, 15);
  assert.equal(saved.exit_allow_borrow_cooling, false);
  assert.match(h.toasts.at(-1).msg, /热生效/);

  // Validation: rank3 < rank2 must fail with clear error toast
  const putCountBefore = h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').length;
  h.element('exExitRank2Threshold').value = '12';
  h.element('exExitRank3Threshold').value = '8';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  assert.equal(h.toasts.at(-1).type, 'err');
  assert.match(h.toasts.at(-1).msg, /高级节点晋升门槛不能小于中级节点晋升门槛/);

  // Validation: out-of-range exploration interval & window hours rejected
  h.element('exExitRank3Threshold').value = '20';
  h.element('exExitExplorationInterval').value = '1001';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  h.element('exExitExplorationInterval').value = '5';
  h.element('exExitSuccessWindowHours').value = '0';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  h.element('exExitSuccessWindowHours').value = '721';
  assert.equal(await h.run('saveEngineRaceSettings({preventDefault(){}})'), false);
  assert.equal(h.calls.filter(c => c.url.endsWith('/express/settings') && c.options.method === 'PUT').length, putCountBefore);

  // Explicit 0 and false from server are preserved on reload
  const hZero = createWorkbenchHarness();
  hZero.expressSettings.settings.exit_exploration_interval = 0;
  hZero.expressSettings.settings.exit_success_window_hours = 48;
  hZero.expressSettings.settings.exit_rank2_threshold = 4;
  hZero.expressSettings.settings.exit_rank3_threshold = 12;
  hZero.expressSettings.settings.exit_allow_borrow_cooling = false;
  await hZero.run('loadEngineCenter()');
  await settle();
  assert.equal(hZero.element('exExitExplorationInterval').value, 0);
  assert.equal(hZero.element('exExitSuccessWindowHours').value, 48);
  assert.equal(hZero.element('exExitRank2Threshold').value, 4);
  assert.equal(hZero.element('exExitRank3Threshold').value, 12);
  assert.equal(hZero.element('exExitAllowBorrowCooling').checked, false);

  const adminHtml = fs.readFileSync(path.join(assetsDir, 'admin.html'), 'utf8');
  assert.ok(adminHtml.includes('出口节点选取与探索策略'));
  assert.ok(adminHtml.includes('保存后平滑热生效，不中断在途请求'));
  assert.ok(adminHtml.includes('id="exExitExplorationInterval"'));
  assert.ok(adminHtml.includes('id="exExitSuccessWindowHours"'));
  assert.ok(adminHtml.includes('id="exExitRank2Threshold"'));
  assert.ok(adminHtml.includes('id="exExitRank3Threshold"'));
  assert.ok(adminHtml.includes('id="exExitAllowBorrowCooling"'));
});
