// 转发与超时：地区轮询与超时、请求限制、请求头与浏览器指纹

const ENGINE_LIMIT_FIELDS = [
  {
    k: 'max_concurrent',
    label: '最大在途请求数',
    min: 0,
    defaultVal: 64,
  },
  {
    k: 'request_total_timeout_seconds',
    label: '单请求总超时（秒）',
    min: 0,
    defaultVal: 0,
  },
  {
    k: 'max_request_mb',
    label: '单请求体上限（MB）',
    min: 1,
    defaultVal: 128,
  },
  {
    k: 'max_spill_mb',
    label: '内存缓冲阈值（MB）',
    min: 1,
    defaultVal: 1024,
  },
];

const UPSTREAM_HEADER_MODE_NOTES = {
  deepseek: '每次上游请求在 0.3.0-rc.1、0.3.0-alpha.1、0.2.2-rc.5 三个版本标识间随机轮换，并移除客户端多余请求头。',
  browser: '使用下方配置的 Chrome uTLS + Client Hints 发送请求头与 TLS ClientHello。',
  forward: '原样转发客户端发来的 User-Agent 与自定义请求头（仅移除逐跳代理头与冲突认证头）。',
  none: '仅发送 Content-Type、Host 与上游认证头，不附加额外客户端标识。',
};

let curEngineTab = 'race';
let engineRaceDirty = false;
let engineLimitsDirty = false;
let engineHeadersDirty = false;
let engineGeneration = 0;

function syncEngineDirtyState() {
  const fpDirty = !!(typeof window !== 'undefined' && window.hasUnsavedFingerprint);
  const dirty = !!(engineRaceDirty || engineLimitsDirty || engineHeadersDirty || fpDirty);
  if (typeof window !== 'undefined') {
    window.hasUnsavedEngine = dirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('engine');
  }
}

function markEngineRaceDirty(flag = true) {
  engineRaceDirty = !!flag;
  syncEngineDirtyState();
}

function markEngineLimitsDirty(flag = true) {
  engineLimitsDirty = !!flag;
  syncEngineDirtyState();
}

function markEngineHeadersDirty(flag = true) {
  engineHeadersDirty = !!flag;
  syncEngineDirtyState();
}

function syncOutboundHeaderModeUI() {
  const hdrEl = $('#exUpstreamHeaderMode');
  const mode = hdrEl ? String(hdrEl.value || 'forward') : 'forward';
  const noteEl = $('#exHeaderModeSummary');
  if (noteEl) {
    noteEl.textContent = UPSTREAM_HEADER_MODE_NOTES[mode] || UPSTREAM_HEADER_MODE_NOTES.forward;
  }
  const wb = $('#fpBrowserWorkbench');
  if (wb && wb.classList) {
    wb.classList.toggle('hidden', mode !== 'browser');
  }
}

function registerEngineDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('engine', {
      isDirty: () => !!(
        engineRaceDirty ||
        engineLimitsDirty ||
        engineHeadersDirty ||
        (typeof window !== 'undefined' && (window.hasUnsavedEngine || window.hasUnsavedFingerprint))
      ),
      clear: () => {
        engineRaceDirty = false;
        engineLimitsDirty = false;
        engineHeadersDirty = false;
        if (typeof window !== 'undefined') {
          window.hasUnsavedEngine = false;
          window.hasUnsavedFingerprint = false;
        }
      },
      save: async () => {
        const fpDirty = !!(typeof window !== 'undefined' && window.hasUnsavedFingerprint);
        const anyDirty = engineRaceDirty || engineLimitsDirty || engineHeadersDirty || fpDirty;
        if (engineRaceDirty || (!anyDirty && curEngineTab === 'race')) {
          const ok = await saveEngineRaceSettings();
          if (!ok) return false;
        }
        if (engineLimitsDirty || (!anyDirty && curEngineTab === 'limits')) {
          const ok = await saveEngineLimitsSettings();
          if (!ok) return false;
        }
        if (engineHeadersDirty || fpDirty || (!anyDirty && curEngineTab === 'headers')) {
          const ok = await saveEngineHeadersAndFingerprint();
          if (!ok) return false;
        }
        return true;
      },
      discard: () => loadEngineCenter(),
      label: '转发与超时有未保存更改',
    });
  }
}

function switchEngineTab(tab) {
  const next = (tab === 'limits' || tab === 'headers') ? tab : 'race';
  curEngineTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-etab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.etab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    race: '#engineTabRace',
    limits: '#engineTabLimits',
    headers: '#engineTabHeaders',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('engine');
  }
}

async function loadEngineExpressAndLimits(generation) {
  let exRes = null;
  let sysRes = null;
  try {
    const tasks = [
      API.express && typeof API.express.getSettings === 'function' ? API.express.getSettings() : Promise.resolve(null),
      API.settings && typeof API.settings.get === 'function' ? API.settings.get() : Promise.resolve(null),
    ];
    [exRes, sysRes] = await Promise.all(tasks);
  } catch (e) {
    toast('加载转发与超时设置失败: ' + e.message, 'err');
    return;
  }
  if (generation !== undefined && generation !== engineGeneration) return;

  const sys = (sysRes && (sysRes.settings || sysRes)) || {};
  if (exRes) {
    const s = exRes.settings || {};
    const winner = exRes.winner_timeout_seconds ?? s.winner_timeout_seconds ?? 0;
    const heartbeat = exRes.stream_heartbeat_seconds ?? s.stream_heartbeat_seconds ?? sys.stream_heartbeat_seconds ?? 5;
    const exitCooldown = exRes.exit_cooldown_seconds ?? s.exit_cooldown_seconds ?? 60;

    const locEl = $('#exLocation');
    if (locEl) {
      locEl.value = Array.isArray(s.locations) && s.locations.length ? s.locations.join('\n') : (s.location || 'global');
    }
    const winEl = $('#exWinner');
    if (winEl) winEl.value = winner;
    const hbEl = $('#exStreamHeartbeat');
    if (hbEl) hbEl.value = heartbeat;
    const cdEl = $('#exExitCooldown');
    if (cdEl) cdEl.value = exitCooldown;

    const hdrEl = $('#exUpstreamHeaderMode');
    if (hdrEl) {
      const validModes = ['deepseek', 'browser', 'forward', 'none'];
      const rawMode = s.upstream_header_mode || 'forward';
      hdrEl.value = validModes.includes(rawMode) ? rawMode : 'forward';
    }
    syncOutboundHeaderModeUI();

    for (const [id, key, defVal] of [
      ['exRetry', 'retry_interval_seconds', 3],
      ['exThreshold', 'switch_after_429', 3],
      ['exWaitTimeout', 'attempt_wait_timeout_seconds', 600],
      ['exStreamIdle', 'stream_idle_timeout_seconds', 600],
      ['exResponseIdle', 'response_idle_timeout_seconds', 1200],
    ]) {
      const el = $('#' + id);
      if (el) el.value = s[key] !== undefined ? s[key] : defVal;
    }
  }

  for (const f of ENGINE_LIMIT_FIELDS) {
    const el = $('#set_' + f.k);
    if (el) el.value = sys[f.k] ?? f.defaultVal ?? '';
  }

  markEngineRaceDirty(false);
  markEngineLimitsDirty(false);
  markEngineHeadersDirty(false);
}

async function saveEngineRaceSettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  try {
    const locRaw = $('#exLocation') ? $('#exLocation').value : '';
    const locations = [...new Set(String(locRaw || '').toLowerCase().split(/[\s,;，；]+/).filter(Boolean))];
    if (!locations.length) locations.push('global');
    if (locations.some(location => !(/^[a-z][a-z0-9-]*$/).test(location))) {
      throw Error('location 列表格式无效，请每行填写一个合法地区标识（如 global、us-central1）');
    }
    const body = {
      location: locations[0],
      locations,
    };
    for (const [id, key] of [
      ['exRetry', 'retry_interval_seconds'],
      ['exThreshold', 'switch_after_429'],
      ['exWaitTimeout', 'attempt_wait_timeout_seconds'],
      ['exStreamIdle', 'stream_idle_timeout_seconds'],
      ['exResponseIdle', 'response_idle_timeout_seconds'],
    ]) {
      const el = $('#' + id);
      const n = Number(el ? el.value : NaN);
      if (!Number.isSafeInteger(n) || n < 1) throw Error('重试间隔、429 阈值与各超时秒数须输入正整数');
      body[key] = n;
    }

    const hbEl = $('#exStreamHeartbeat');
    const rawHb = hbEl ? String(hbEl.value ?? '').trim() : '5';
    const streamHb = rawHb === '' ? 0 : Number(rawHb);
    if (!Number.isSafeInteger(streamHb) || streamHb < 0) {
      throw Error('流式心跳间隔请输入非负整数（0 表示关闭）');
    }
    body.stream_heartbeat_seconds = streamHb;

    const cdEl = $('#exExitCooldown');
    const rawCd = cdEl ? String(cdEl.value ?? '').trim() : '60';
    const exitCooldown = rawCd === '' ? 60 : Number(rawCd);
    if (!Number.isSafeInteger(exitCooldown) || exitCooldown < 0) {
      throw Error('出口节点冷却时间请输入非负整数（0 表示不冷却）');
    }
    body.exit_cooldown_seconds = exitCooldown;

    const winner = Number($('#exWinner') ? $('#exWinner').value : NaN);
    if (!Number.isSafeInteger(winner) || winner < 0) {
      throw Error('首包响应后流式总超时请输入非负整数（0 表示不限）');
    }
    body.winner_timeout_seconds = winner;

    await API.express.putSettings(body);
    markEngineRaceDirty(false);
    toast('轮询与超时设置已保存', 'ok');
    return true;
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }
}

async function saveEngineLimitsSettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const out = {};
  try {
    for (const f of ENGINE_LIMIT_FIELDS) {
      const el = $('#set_' + f.k);
      if (!el) continue;
      const raw = String(el.value ?? '').trim();
      const num = raw === '' ? 0 : Number(raw);
      if (!Number.isSafeInteger(num)) {
        throw Error(`${f.label} 必须为整数`);
      }
      if (f.min !== undefined && num < f.min) {
        throw Error(`${f.label} 不能小于 ${f.min}`);
      }
      out[f.k] = num;
    }
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  try {
    await API.settings.put(out);
    markEngineLimitsDirty(false);
    toast('请求限制已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存请求限制失败: ' + e.message, 'err');
    return false;
  }
}

async function saveEngineHeadersAndFingerprint(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  try {
    const hdrEl = $('#exUpstreamHeaderMode');
    const mode = (hdrEl && hdrEl.value) ? hdrEl.value : 'forward';
    if (hdrEl && API.express && typeof API.express.putSettings === 'function') {
      await API.express.putSettings({ upstream_header_mode: mode });
      markEngineHeadersDirty(false);
    }
    if (typeof saveFingerprint === 'function') {
      const ok = await saveFingerprint(mode === 'browser');
      if (ok === false) return false;
    }
    toast('请求头与指纹设置已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存请求头与指纹设置失败: ' + e.message, 'err');
    return false;
  }
}

function bindEngineFormListeners() {
  const raceForm = $('#engineRaceForm');
  if (raceForm && !raceForm._engineBound) {
    raceForm._engineBound = true;
    raceForm.onsubmit = saveEngineRaceSettings;
    if (typeof raceForm.addEventListener === 'function') {
      raceForm.addEventListener('input', () => markEngineRaceDirty(true));
      raceForm.addEventListener('change', () => markEngineRaceDirty(true));
    }
  }
  const limitsForm = $('#engineLimitsForm');
  if (limitsForm && !limitsForm._engineBound) {
    limitsForm._engineBound = true;
    limitsForm.onsubmit = saveEngineLimitsSettings;
    if (typeof limitsForm.addEventListener === 'function') {
      limitsForm.addEventListener('input', () => markEngineLimitsDirty(true));
      limitsForm.addEventListener('change', () => markEngineLimitsDirty(true));
    }
  }
  const hdrEl = $('#exUpstreamHeaderMode');
  if (hdrEl && !hdrEl._engineBound && typeof hdrEl.addEventListener === 'function') {
    hdrEl._engineBound = true;
    hdrEl.addEventListener('change', () => {
      syncOutboundHeaderModeUI();
      markEngineHeadersDirty(true);
    });
  }
}

async function loadEngineCenter() {
  registerEngineDirtyHandler();
  const generation = ++engineGeneration;
  engineRaceDirty = false;
  engineLimitsDirty = false;
  engineHeadersDirty = false;
  if (typeof window !== 'undefined') window.hasUnsavedFingerprint = false;
  syncEngineDirtyState();
  bindEngineFormListeners();
  switchEngineTab(curEngineTab);

  const tasks = [loadEngineExpressAndLimits(generation)];
  if (typeof loadFingerprint === 'function') {
    tasks.push(loadFingerprint());
  }
  await Promise.all(tasks);
}

registerEngineDirtyHandler();
