// Real end-to-end Chromium + compiled gemini-platform-proxy binary verification for:
// 1. Xray-core v26.11.9 pure Go 1.27 build (zero sing-box / zero build tags) & first-boot console banner
// 2. Unified Chinese suffix variants (-假流式, -抗截断, -搜索, -抗截断与搜索) + alias-only exposure (NanoBanana3, NanoBanana3-搜索)
// 3. Sidebar-bottom unified save bar, static mode pill, no sidebar change-pw btn, centered color palette, non-tinting specified theme color
// 4. Streamlined /credentials (no server card, focus-proof bullet mask, Google AI Studio /v1beta vs OpenAI /v1, /priority-yes|no, double-prefix route safety)
// 5. Public service direct/proxy mode toggle, legacy vx1. stream dual-output, & /status bottom-ordered model queue timeouts
const fs = require('node:fs');
const path = require('node:path');
const net = require('node:net');
const os = require('node:os');
const { spawn, execFileSync } = require('node:child_process');
const assert = require('node:assert/strict');

const repoRoot = path.resolve(__dirname, '..');
const delay = ms => new Promise(r => setTimeout(r, ms));

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
    srv.on('error', reject);
  });
}

async function main() {
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), 'gpp-e2e-admin-'));
  const cfgDir = path.join(workDir, 'config');
  fs.mkdirSync(cfgDir, { recursive: true });
  fs.copyFileSync(path.join(repoRoot, 'config', 'config.example.json'), path.join(cfgDir, 'config.json'));
  fs.copyFileSync(path.join(repoRoot, 'config', 'models.json'), path.join(cfgDir, 'models.json'));

  const binExt = process.platform === 'win32' ? '.exe' : '';
  const binPath = path.join(workDir, 'gemini-platform-proxy-e2e' + binExt);
  const goBin = process.env.GO_BIN || (process.platform === 'win32' ? 'C:\\Program Files\\Go\\bin\\go.exe' : 'go');

  console.log('Building gemini-platform-proxy binary (Go 1.27 + Xray-core, zero build tags)...');
  execFileSync(goBin, ['build', '-o', binPath, './cmd/gemini-platform-proxy'], {
    cwd: repoRoot,
    env: { ...process.env, GOTOOLCHAIN: 'auto' },
    stdio: 'inherit',
  });

  const port = await getFreePort();
  const baseURL = `http://127.0.0.1:${port}`;
  let gppProc = null;
  let chromeProc = null;
  let ws = null;
  let procOutput = '';
  const runtimeErrors = [];

  try {
    gppProc = spawn(binPath, [], {
      cwd: workDir,
      env: {
        ...process.env,
        GPP_CONFIG: path.join(cfgDir, 'config.json'),
        GPP_MODELS: path.join(cfgDir, 'models.json'),
        GPP_LISTEN_ADDR: `127.0.0.1:${port}`,
      },
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    gppProc.stdout.on('data', d => { procOutput += d.toString('utf8'); });
    gppProc.stderr.on('data', d => { procOutput += d.toString('utf8'); });

    let ready = false;
    for (let i = 0; i < 80; i++) {
      try {
        const r = await fetch(`${baseURL}/healthz`);
        if (r.status === 200) { ready = true; break; }
      } catch (_) {}
      await delay(100);
    }
    assert.equal(ready, true, 'gemini-platform-proxy server failed to become ready on /healthz');
    console.log('gemini-platform-proxy E2E instance ready at', baseURL);

    // 1. Verify Personal Direct Mode defaults & first-boot console banner
    assert.equal((await fetch(`${baseURL}/status`)).status, 404);
    assert.equal((await fetch(`${baseURL}/credentials`)).status, 404);

    const savedCfg = JSON.parse(fs.readFileSync(path.join(cfgDir, 'config.json'), 'utf8'));
    const adminPath = savedCfg.admin_path;
    assert.ok(adminPath && adminPath.length === 16);
    const adminPassword = fs.readFileSync(path.join(cfgDir, 'state', '.initial_admin_password'), 'utf8').trim();
    assert.equal(procOutput.includes('管理控制台访问信息'), true, 'console banner must show startup access header');
    assert.equal(procOutput.includes(`/${adminPath}/`) && procOutput.includes(adminPassword), true, 'console banner must print admin URL & password');

    // 2. Launch headless Chromium via CDP
    const profileDir = path.join(workDir, 'chrome-profile');
    fs.mkdirSync(profileDir, { recursive: true });
    const chromePath = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
    chromeProc = spawn(chromePath, [
      '--headless=new',
      '--disable-gpu',
      '--disable-extensions',
      '--no-first-run',
      '--remote-debugging-port=0',
      `--user-data-dir=${profileDir}`,
      'about:blank',
    ], { windowsHide: true, stdio: ['ignore', 'ignore', 'pipe'] });

    const portFile = path.join(profileDir, 'DevToolsActivePort');
    for (let i = 0; i < 100 && !fs.existsSync(portFile); i++) await delay(100);
    const debugPort = fs.readFileSync(portFile, 'utf8').split(/\r?\n/)[0];
    const target = (await (await fetch(`http://127.0.0.1:${debugPort}/json/list`)).json()).find(x => x.type === 'page');
    ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });

    let seq = 0;
    const pending = new Map();
    ws.onmessage = e => {
      const m = JSON.parse(e.data);
      if (pending.has(m.id)) {
        const [r, j] = pending.get(m.id);
        pending.delete(m.id);
        m.error ? j(m.error) : r(m.result);
      }
      if (m.method === 'Runtime.exceptionThrown') {
        runtimeErrors.push('Exception: ' + (m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text));
      }
      if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') {
        const txt = (m.params.args || []).map(a => a.value || a.description || '').join(' ');
        runtimeErrors.push('ConsoleError: ' + txt);
      }
      if (m.method === 'Log.entryAdded' && m.params.entry?.level === 'error') {
        const entry = m.params.entry;
        if (!String(entry.url || '').endsWith('/favicon.ico')) {
          runtimeErrors.push(`LogError [${entry.source}]: ${entry.text} (${entry.url || ''})`);
        }
      }
    };
    const send = (method, params = {}) => new Promise((r, j) => {
      const id = ++seq;
      const timer = setTimeout(() => { pending.delete(id); j(new Error('CDP timeout: ' + method)); }, 15000);
      pending.set(id, [v => { clearTimeout(timer); r(v); }, err => { clearTimeout(timer); j(err); }]);
      ws.send(JSON.stringify({ id, method, params }));
    });
    const evaluate = async expression => {
      const v = await send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
      if (v.exceptionDetails) throw new Error(v.exceptionDetails.exception?.description || v.exceptionDetails.text);
      return v.result.value;
    };

    await send('Runtime.enable');
    await send('Page.enable');
    await send('Log.enable');
    await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });

    const adminURL = `${baseURL}/${adminPath}/`;
    await send('Page.navigate', { url: adminURL });
    for (let i = 0; i < 80; i++) {
      if (await evaluate(`Boolean(document.getElementById('pw') && typeof login === 'function')`)) break;
      await delay(100);
    }

    await evaluate(`(() => {
      document.getElementById('pw').value = ${JSON.stringify(adminPassword)};
      return login();
    })()`);

    for (let i = 0; i < 60; i++) {
      if (await evaluate(`!document.getElementById('app').classList.contains('hidden') && Boolean(document.querySelector('#ovCards .card'))`)) break;
      await delay(100);
    }

    // Verify sidebar structure: static mode pill (no onclick/title), sidebar bottom save bar, zero page-save-bars
    const sidebarChecks = await evaluate(`({
      tag: document.getElementById('sidebarModeBadge').tagName,
      hasTitle: document.getElementById('sidebarModeBadge').hasAttribute('title'),
      hasOnclick: document.getElementById('sidebarModeBadge').hasAttribute('onclick'),
      hasSaveBar: Boolean(document.getElementById('sidebarSaveBar') && document.getElementById('sidebarSaveBtn')),
      pageSaveBars: document.querySelectorAll('.page-save-bar').length,
      sidebarPwBtn: Array.from(document.querySelectorAll('#adminSidebar .sidebar-foot button')).some(b => b.textContent.includes('密码')),
    })`);
    assert.notEqual(sidebarChecks.tag, 'BUTTON', 'sidebarModeBadge must be static non-button');
    assert.equal(sidebarChecks.hasTitle, false);
    assert.equal(sidebarChecks.hasOnclick, false);
    assert.equal(sidebarChecks.hasSaveBar, true);
    assert.equal(sidebarChecks.pageSaveBars, 0, 'top-right page-save-bars must be completely removed');
    assert.equal(sidebarChecks.sidebarPwBtn, false, 'sidebar change-password button must be removed');

    // 3. Visit all 8 hubs, verify suffix variants, centered palette & non-tinting specified color
    let personalKey = '';
    const hubs = ['overview', 'personal', 'public', 'engine', 'nodes', 'models', 'diagnostics', 'system'];
    for (const h of hubs) {
      await evaluate(`go(${JSON.stringify(h)}, true)`);
      await delay(180);
      assert.equal(await evaluate(`!document.getElementById('page-' + ${JSON.stringify(h)}).classList.contains('hidden')`), true);

      if (h === 'personal') {
        assert.equal(await evaluate(`document.getElementById('set_aggregate_stream') === null`), true, 'aggregate_stream toggle must be removed');
        assert.equal(await evaluate(`Boolean(document.getElementById('set_personal_send_priority_headers'))`), true, 'personal priority toggle must exist');
        await evaluate(`switchPersonalTab('keys')`);
        await delay(80);
        await evaluate(`(async () => {
          document.getElementById('kName').value = 'e2e-personal';
          generateKey();
          await addKey();
        })()`);
        await delay(150);
        personalKey = await evaluate(`document.getElementById('secretKeyPlainValue').textContent`);
        await evaluate(`closeSecretKeyModal()`);
        const serviceKeyMasked = await evaluate(`document.querySelector('#keysBody .masked').textContent.trim()`);
        assert.equal(serviceKeyMasked, personalKey.slice(0, 6) + '•'.repeat(20) + personalKey.slice(-4), `service key must use 20-bullet mask: ${serviceKeyMasked}`);

        // Verify tab button top edge is NOT clipped inside .ov-tabs scroll container!
        const tabGeom = await evaluate(`(() => {
          const barEl = document.querySelector('#page-personal .ov-tabs');
          const tabEl = document.querySelector('#page-personal .ov-tab');
          const bar = barEl.getBoundingClientRect();
          const tab = tabEl.getBoundingClientRect();
          return { barTop: bar.top, barH: bar.height, tabTop: tab.top, padTop: getComputedStyle(barEl).paddingTop, pageHidden: document.getElementById('page-personal').className };
        })()`);
        assert.ok(tabGeom.tabTop >= tabGeom.barTop + 2, `tab must have >=2px top headroom for hover lift: ${JSON.stringify(tabGeom)}`);

        await evaluate(`switchPersonalTab('access')`);
        await delay(60);
        assert.equal(await evaluate(`Boolean(document.getElementById('set_personal_outbound_mode') && document.getElementById('set_personal_project_rotation'))`), true, 'personal settings must include outbound mode and project rotation');

        const v1Json = await (await fetch(`${baseURL}/v1/models`, { headers: { Authorization: `Bearer ${personalKey}` } })).json();
        const modelIds = (v1Json.data || []).map(x => x.id);
        for (const expected of [
          'gemini-4-argon',
          'gemini-4-argon-假流式',
          'gemini-4-argon-抗截断',
          'gemini-4-argon-搜索',
          'gemini-4-argon-抗截断与搜索',
          'NanoBanana3',
          'NanoBanana3-搜索',
        ]) {
          assert.equal(modelIds.includes(expected), true, `/v1/models must expose ${expected}`);
        }
        assert.equal(modelIds.includes('gemini-nano-banana-3'), false, 'aliased model raw ID must stay hidden in /models list');
        assert.equal((await fetch(`${baseURL}/v1beta/v1beta/models`, { headers: { Authorization: `Bearer ${personalKey}` } })).status, 200, 'personal double /v1beta/v1beta/models must resolve cleanly');
        assert.equal((await fetch(`${baseURL}/v1/v1/models`, { headers: { Authorization: `Bearer ${personalKey}` } })).status, 200, 'personal double /v1/v1/models must resolve cleanly');

        // Verify personal account pool bullet mask (6 head + 20 bullets + 4 tail)
        await evaluate(`switchPersonalTab('accounts')`);
        await delay(80);
        await evaluate(`(async () => {
          toggleExpressBatchImport(true);
          document.getElementById('exBatchImportText').value = 'my-personal-proj,AIzaSyPersonalSecretKey9876';
          applyBatchImportExpressAccounts();
          await AdminDirty.save('personal');
        })()`);
        const personalMaskVal = await evaluate(`document.querySelector('#exRaceAccountsBody .ex-acc-key').value`);
        assert.equal(personalMaskVal, 'AIzaSy' + '•'.repeat(20) + '9876', `expected personal pool bullet mask, got: ${personalMaskVal}`);
      }
      if (h === 'engine') {
        await evaluate(`switchEngineTab('race')`);
        await delay(80);
        const cooldownDefault = await evaluate(`document.getElementById('exExitCooldown').value`);
        assert.equal(cooldownDefault, '60', 'default Express exit cooldown must be 60s');
        await evaluate(`switchEngineTab('limits')`);
        await delay(60);
        assert.equal(await evaluate(`document.getElementById('set_max_request_mb').value`), '128', 'default max_request_mb must be 128');
      }
      if (h === 'nodes') {
        await evaluate(`switchNodesTab('subs')`);
        await delay(80);
        await evaluate(`(async () => {
          document.getElementById('subDailyTimeInput').value = '08:30';
          addSubscriptionDailyTime();
          await AdminDirty.save('nodes');
        })()`);
        const timesText = await evaluate(`document.getElementById('subDailyTimesList').innerText`);
        assert.ok(timesText.includes('08:30') && timesText.includes('16:30'), `expected multiple daily times, got: ${timesText}`);
      }
      if (h === 'models') {
        // Set per-model queue timeout on gemini-4-argon and save via sidebar save button!
        await evaluate(`(async () => {
          selectModel('gemini-4-argon');
          const vsEl = document.getElementById('variant_anti_truncate_search');
          if (!vsEl) throw new Error('missing #variant_anti_truncate_search');
          vsEl.checked = false;
          onVariantSwitchChange();
          const el = document.getElementById('spec_express_attempt_wait_sec');
          el.value = '95';
          el.dispatchEvent(new Event('input', { bubbles: true }));
          el.dispatchEvent(new Event('change', { bubbles: true }));
          document.getElementById('sidebarSaveBtn').click();
        })()`);
        for (let i = 0; i < 40; i++) {
          if (await evaluate(`!AdminDirty.isDirty('models')`)) break;
          await delay(50);
        }
        const afterToggleModels = await (await fetch(`${baseURL}/v1/models`, { headers: { Authorization: `Bearer ${personalKey}` } })).json();
        const afterIds = (afterToggleModels.data || []).map(x => x.id);
        assert.equal(afterIds.includes('gemini-4-argon-抗截断与搜索'), false, 'disabling variant_anti_truncate_search must hide suffix from /v1/models');
        assert.equal(afterIds.includes('gemini-4-argon-抗截断'), true, 'other enabled suffixes must remain visible');
      }
      if (h === 'system') {
        await evaluate(`switchSystemTab('appearance')`);
        await delay(120);
        // Click "自定义主题色" -> palette must open centered in viewport and NOT tint --text-custom!
        const paletteState = await evaluate(`(() => {
          document.getElementById('btnColorSpecified').click();
          setFontColor('#ff2255');
          const p = document.getElementById('colorPaletteContainer');
          const r = p.getBoundingClientRect();
          const textCustom = document.documentElement.style.getPropertyValue('--text-custom').trim();
          return {
            shown: p.classList.contains('show'),
            centerXDiff: Math.abs((r.left + r.width / 2) - window.innerWidth / 2),
            centerYDiff: Math.abs((r.top + r.height / 2) - window.innerHeight / 2),
            textCustom,
          };
        })()`);
        assert.equal(paletteState.shown, true, 'clicking btnColorSpecified must open color palette');
        assert.ok(paletteState.centerXDiff <= 20 && paletteState.centerYDiff <= 20, `palette must open centered: ${JSON.stringify(paletteState)}`);
        assert.notEqual(paletteState.textCustom.toLowerCase(), '#ff2255', 'custom theme color must NOT tint body font color');
        await evaluate(`closeColorPalette()`);

        // Verify 2D wallpaper alignment (bg_position_x + bg_position)
        const posState = await evaluate(`(() => {
          const sx = document.getElementById('selBgPositionX');
          const sy = document.getElementById('selBgPosition');
          const sz = document.getElementById('sliderBgZoom');
          const ox = document.getElementById('sliderBgOffsetX');
          const oy = document.getElementById('sliderBgOffsetY');
          const cr = document.getElementById('sliderCardRadius');
          sx.value = 'left';
          sx.dispatchEvent(new Event('change', { bubbles: true }));
          sy.value = 'top';
          sy.dispatchEvent(new Event('change', { bubbles: true }));
          sz.value = '135';
          sz.dispatchEvent(new Event('input', { bubbles: true }));
          ox.value = '12';
          ox.dispatchEvent(new Event('input', { bubbles: true }));
          oy.value = '-8';
          oy.dispatchEvent(new Event('input', { bubbles: true }));
          cr.value = '26';
          cr.dispatchEvent(new Event('input', { bubbles: true }));
          const subRadius = getComputedStyle(document.querySelector('.slider-card-item')).borderRadius;
          return {
            posX: document.documentElement.style.getPropertyValue('--bg-pos-x').trim(),
            posY: document.documentElement.style.getPropertyValue('--bg-pos-y').trim(),
            zoom: document.documentElement.style.getPropertyValue('--bg-zoom').trim(),
            offX: document.documentElement.style.getPropertyValue('--bg-offset-x').trim(),
            offY: document.documentElement.style.getPropertyValue('--bg-offset-y').trim(),
            subRadius,
          };
        })()`);
        assert.equal(posState.posX, 'left');
        assert.equal(posState.posY, 'top');
        assert.equal(posState.zoom, '1.35');
        assert.equal(posState.offX, '12%');
        assert.equal(posState.offY, '-8%');
        assert.ok(parseFloat(posState.subRadius) > 16, `expected .slider-card-item borderRadius to scale with --radius=26px, got: ${posState.subRadius}`);
      }
    }

    // 4. Enable Public Service & switch outbound mode to "direct"
    await evaluate(`go('public', true)`);
    await delay(150);
    await evaluate(`(async () => {
      const cb = document.getElementById('pubEnabled');
      cb.checked = true;
      cb.dispatchEvent(new Event('change', { bubbles: true }));
      const modeSel = document.getElementById('pubOutboundMode');
      modeSel.value = 'direct';
      modeSel.dispatchEvent(new Event('change', { bubbles: true }));
      document.getElementById('sidebarSaveBtn').click();
    })()`);
    for (let i = 0; i < 40; i++) {
      if (await evaluate(`!AdminDirty.isDirty('public')`)) break;
      await delay(50);
    }

    // 5. Verify streamlined /credentials (no server/publicKey inputs, format /v1beta vs /v1, /priority-yes, double-prefix routing)
    await send('Page.navigate', { url: `${baseURL}/credentials` });
    for (let i = 0; i < 60; i++) {
      if (await evaluate(`Boolean(document.getElementById('format') && document.getElementById('priority') && document.getElementById('batchImportOpen'))`)) break;
      await delay(100);
    }
    assert.equal(await evaluate(`document.getElementById('server') === null && document.getElementById('publicKey') === null`), true, 'first server connection card must be removed');

    await evaluate(`(() => {
      document.getElementById('batchImportOpen').click();
      document.getElementById('batchImportText').value = 'e2e-proj-1,AQ.VisitorSecretKeyOne111';
      document.getElementById('batchImportConfirm').click();
      document.getElementById('format').value = 'gemini';
      document.getElementById('format').dispatchEvent(new Event('change', { bubbles: true }));
      document.getElementById('priority').value = 'yes';
      document.getElementById('builder').requestSubmit();
    })()`);
    for (let i = 0; i < 50; i++) {
      if (await evaluate(`document.getElementById('password').value.startsWith('vxe1.')`)) break;
      await delay(50);
    }
    // Verify /credentials key input ALWAYS keeps bullet mask on both blur AND focus (never reveals plain key)!
    const credMaskState = await evaluate(`(() => {
      const inp = document.querySelector('#accounts .google-key');
      const blurredVal = inp.value;
      inp.dispatchEvent(new Event('focus', { bubbles: true }));
      const focusedVal = inp.value;
      inp.dispatchEvent(new Event('blur', { bubbles: true }));
      const reblurredVal = inp.value;
      return { blurredVal, focusedVal, reblurredVal };
    })()`);
    assert.equal(credMaskState.blurredVal, 'AQ.Vis' + '•'.repeat(20) + 'e111');
    assert.equal(credMaskState.focusedVal, 'AQ.Vis' + '•'.repeat(20) + 'e111', 'focus must NOT reveal plain Google API Key');
    assert.equal(credMaskState.reblurredVal, 'AQ.Vis' + '•'.repeat(20) + 'e111');

    const geminiProxyURL = await evaluate(`document.getElementById('proxyURL').value`);
    const sealedBundle = await evaluate(`document.getElementById('password').value`);
    assert.equal(geminiProxyURL, `${baseURL}/express/yes/priority-yes/v1beta`);

    // Single AND double /v1beta prefix (client path concatenation) must both return 200!
    assert.equal((await fetch(`${geminiProxyURL}/models`, { headers: { Authorization: `Bearer ${sealedBundle}` } })).status, 200);
    assert.equal((await fetch(`${geminiProxyURL}/v1beta/models`, { headers: { Authorization: `Bearer ${sealedBundle}` } })).status, 200, 'double /v1beta/v1beta/models must also resolve cleanly');

    // Switch format to OpenAI -> URL ends with /v1 and guide updates
    await evaluate(`(() => {
      document.getElementById('format').value = 'openai';
      document.getElementById('format').dispatchEvent(new Event('change', { bubbles: true }));
      document.getElementById('priority').value = 'no';
      document.getElementById('builder').requestSubmit();
    })()`);
    for (let i = 0; i < 50; i++) {
      if ((await evaluate(`document.getElementById('proxyURL').value`)).endsWith('/v1')) break;
      await delay(50);
    }
    const openaiProxyURL = await evaluate(`document.getElementById('proxyURL').value`);
    assert.equal(openaiProxyURL, `${baseURL}/express/yes/priority-no/v1`);
    assert.equal((await fetch(`${openaiProxyURL}/models`, { headers: { Authorization: `Bearer ${sealedBundle}` } })).status, 200);
    assert.equal((await fetch(`${openaiProxyURL}/v1/models`, { headers: { Authorization: `Bearer ${sealedBundle}` } })).status, 200);

    // 6. Verify legacy vx1. stream outputs assistant guidance chunk FIRST then error frame!
    const legacyStreamRes = await fetch(`${baseURL}/express/yes/v1/chat/completions`, {
      method: 'POST',
      headers: { Authorization: 'Bearer vx1.legacyTokenPayload123456', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'gemini-4-argon', stream: true, messages: [{ role: 'user', content: 'hi' }] }),
    });
    const legacyStreamText = await legacyStreamRes.text();
    const contentIdx = legacyStreamText.indexOf('/credentials');
    const errorIdx = legacyStreamText.indexOf('"error"');
    assert.ok(contentIdx > -1 && errorIdx > contentIdx, 'legacy vx1. stream must emit /credentials guidance text before error frame');

    // 7. Verify /status shows "服务器直连" in load card and places queue timeouts at the VERY END of policy card!
    await send('Page.navigate', { url: `${baseURL}/status` });
    for (let i = 0; i < 40; i++) {
      if (await evaluate(`document.getElementById('policy').innerText.includes('gemini-4-argon')`)) break;
      await delay(100);
    }
    // Standard /status must auto-popup notice modal on first visit with "下次不再显示" checkbox!
    const statusNoticeState = await evaluate(`({
      open: !document.getElementById('noticeModal').hidden,
      hasDontShow: Boolean(document.getElementById('noticeDontShowAgain')),
    })`);
    assert.equal(statusNoticeState.open, true, '/status must auto-open notice modal on first visit');
    assert.equal(statusNoticeState.hasDontShow, true, '/status notice modal must include noticeDontShowAgain checkbox');
    await evaluate(`(() => {
      document.getElementById('noticeDontShowAgain').checked = true;
      document.getElementById('closeNoticeBtn').click();
    })()`);
    // Verify zero modal flash on reload after dismissing AND verify yesterday tabs!
    await evaluate(`(() => {
      document.getElementById('runScopeYesterday').click();
    })()`);
    assert.equal(await evaluate(`!document.getElementById('runYesterdayPanel').hidden && Boolean(document.getElementById('pRangeYesterday'))`), true, '/status must expose yesterday tabs in both overview and personal panels');

    const loadText = await evaluate(`document.getElementById('load').innerText`);
    assert.equal(loadText.includes('服务器直连'), true, `expected load card to display 服务器直连 in direct mode, got: ${loadText}`);
    const policyItems = await evaluate(`Array.from(document.querySelectorAll('#policy > div')).map(el => el.innerText.trim())`);
    assert.ok(policyItems.length >= 2);
    assert.ok(policyItems[policyItems.length - 2].startsWith('默认排队超时（仅流式）'), `second-to-last policy item must be default queue timeout, got: ${policyItems[policyItems.length - 2]}`);
    assert.ok(policyItems[policyItems.length - 1].startsWith('gemini-4-argon 排队超时（仅流式）：95 秒'), `last policy item must be per-model queue timeout, got: ${policyItems[policyItems.length - 1]}`);

    // 8. Hot-mount external private PVP edition (config/public_pages) without restarting server!
    const privateSrcDir = path.resolve(repoRoot, '../gpp-private-pages');
    if (fs.existsSync(path.join(privateSrcDir, 'public-status.html'))) {
      const extPagesDir = path.join(cfgDir, 'public_pages');
      fs.mkdirSync(extPagesDir, { recursive: true });
      for (const f of fs.readdirSync(privateSrcDir)) {
        if (f.endsWith('.html') || f.endsWith('.js') || f.endsWith('.css')) {
          fs.copyFileSync(path.join(privateSrcDir, f), path.join(extPagesDir, f));
        }
      }
      await send('Page.navigate', { url: `${baseURL}/status` });
      for (let i = 0; i < 40; i++) {
        if (await evaluate(`document.title.includes('PVP大厅 · Gemini Platform Proxy') && document.getElementById('policy').innerText.includes('gemini-4-argon')`)) break;
        await delay(100);
      }
      assert.equal(await evaluate(`document.getElementById('noticeModal').hidden`), true, 'dismissed notice modal must stay hidden without re-opening');
      assert.equal(await evaluate(`document.getElementById('policy').innerText.includes('v0.1.0')`), true, 'default binary version must be v0.1.0');
      await evaluate(`document.getElementById('runScopeYesterday').click()`);
      assert.equal(await evaluate(`document.getElementById('runYesterdayPanel').innerText.includes('昨日战况汇总')`), true, 'PVP /status must show 昨日战况汇总');
      assert.equal(await evaluate(`document.querySelector('h1').textContent.trim()`), 'PVP大厅 · Gemini Platform Proxy', 'external PVP /status must hot-override built-in page');
      assert.equal(await evaluate(`document.body.innerText.includes('🏆 胜者榜') && document.body.innerText.includes('🐢 坐牢榜')`), true, 'external PVP /status must render PVP leaderboards');

      await send('Page.navigate', { url: `${baseURL}/credentials` });
      for (let i = 0; i < 40; i++) {
        if (await evaluate(`document.title.includes('生成代理配置 · Gemini Platform Proxy') && Boolean(document.getElementById('format'))`)) break;
        await delay(100);
      }
      assert.equal(await evaluate(`document.body.innerText.includes('点击此处去PVP大厅') && !document.body.innerText.includes('Vertex Express Arena') && !document.body.innerText.includes('PVP观战大厅')`), true, 'external PVP /credentials must render updated PVP大厅 & Gemini Platform Proxy copy');
    }

    assert.deepEqual(runtimeErrors, [], 'Expected zero browser runtime/CSP/console errors, got:\n' + runtimeErrors.join('\n'));
    console.log('PASS: Full-stack Gemini Platform Proxy E2E verification succeeded with 0 errors!');
  } finally {
    try { ws?.close(); } catch (_) {}
    try { chromeProc?.kill(); } catch (_) {}
    try { gppProc?.kill(); } catch (_) {}
    await delay(300);
    try { fs.rmSync(workDir, { recursive: true, force: true }); } catch (_) {}
  }
}

main().catch(err => {
  console.error(err);
  process.exit(1);
});
