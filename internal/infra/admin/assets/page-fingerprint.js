// 浏览器指纹配置与出站握手测试

let fpState = null;

if (typeof AdminDirty !== 'undefined') {
  AdminDirty.register('fingerprint', {
    isDirty: () => !!(typeof window !== 'undefined' && window.hasUnsavedFingerprint),
    clear: () => { if (typeof window !== 'undefined') window.hasUnsavedFingerprint = false; },
    save: () => saveFingerprint(),
    discard: () => loadFingerprint(),
    label: '请求头与指纹有未保存更改',
  });
}

function fpSyncDirtyBar() {
  if (typeof AdminDirty !== 'undefined') AdminDirty.syncBar('engine');
}

async function loadFingerprint() {
  try {
    const d = await API.fingerprint.get();
    const presets = Array.isArray(d.presets) ? d.presets : [];
    const defaultPreset = (presets[0] && presets[0].name) || 'chrome_158';
    fpState = {
      enabled: !!d.enabled,
      mode: d.mode === 'custom' ? 'custom' : 'preset',
      preset: d.preset || defaultPreset,
      custom: d.custom || '',
      tls: d.tls || {},
      locale: d.locale || 'zh-CN',
      locales: d.locales || ['zh-CN', 'en-US'],
      tlsProfiles: d.tls_profiles || [],
      presets,
      effective: d.effective || {},
    };
  } catch (e) {
    toast('加载浏览器指纹失败: ' + e.message, 'err');
    return;
  }

  const tlsModeEl = $('#fpTLSMode');
  if (tlsModeEl) tlsModeEl.value = fpState.tls.mode || 'follow';

  const singleEl = $('#fpTLSSingle');
  if (singleEl) {
    singleEl.innerHTML = fpState.tlsProfiles.map(p => `<option ${p === fpState.tls.profile ? 'selected' : ''}>${esc(p)}</option>`).join('');
  }

  const minEl = $('#fpTLSMin');
  const maxEl = $('#fpTLSMax');
  if (minEl) minEl.value = fpState.tls.min || '';
  if (maxEl) maxEl.value = fpState.tls.max || '';

  const listWrap = $('#fpTLSListWrap');
  if (listWrap) {
    listWrap.innerHTML = fpState.tlsProfiles.map(p => {
      const checked = (fpState.tls.pool || []).includes(p);
      return `<label class="desc cursor-pointer"><input type="checkbox" class="fp-tls-pool-item" value="${esc(p)}" ${checked ? 'checked' : ''} onchange="fpMarkDirty(); fpRenderTLSPool()"> ${esc(p)}</label>`;
    }).join('');
  }

  const locEl = $('#fpLocale');
  if (locEl) {
    locEl.innerHTML = fpState.locales.map(l => `<option ${l === fpState.locale ? 'selected' : ''}>${esc(l)}</option>`).join('');
  }

  const modeEl = $('#fpMode');
  if (modeEl) modeEl.value = fpState.mode;

  fpRenderTLSMode();
  fpRenderMode();
  fpRenderEffective();
  if (typeof window !== 'undefined') window.hasUnsavedFingerprint = false;
  fpSyncDirtyBar();
}

function fpMarkDirty() {
  if (typeof window !== 'undefined') window.hasUnsavedFingerprint = true;
  fpSyncDirtyBar();
  if (typeof syncEngineDirtyState === 'function') syncEngineDirtyState();
  clearTimeout(fpMarkDirty._t);
  fpMarkDirty._t = setTimeout(fpRenderEffective, 250);
}

function fpOnSourceModeChange() {
  const modeEl = $('#fpMode');
  if (fpState && modeEl) {
    fpState.mode = modeEl.value === 'custom' ? 'custom' : 'preset';
  }
  fpMarkDirty();
  fpRenderMode();
}

function fpCurrentTLSPolicy() {
  const pool = typeof document !== 'undefined' && typeof document.querySelectorAll === 'function'
    ? Array.from(document.querySelectorAll('.fp-tls-pool-item')).filter(cb => cb.checked).map(cb => cb.value)
    : [];
  const num = (sel) => {
    const el = $(sel);
    const v = parseInt(el ? el.value : '', 10);
    return isNaN(v) ? 0 : v;
  };
  const tlsModeEl = $('#fpTLSMode');
  const singleEl = $('#fpTLSSingle');
  return {
    mode: tlsModeEl ? tlsModeEl.value : 'follow',
    profile: singleEl ? singleEl.value : '',
    min: num('#fpTLSMin'),
    max: num('#fpTLSMax'),
    pool,
  };
}

function fpRenderTLSPool() {
  const el = $('#fpTLSPoolResolved');
  if (!el || !fpState) return;
  const policy = fpCurrentTLSPolicy();
  let pool = [];
  const all = fpState.tlsProfiles || [];
  const verOf = (n) => parseInt(String(n).replace('chrome_', ''), 10);
  switch (policy.mode) {
    case 'legacy':
      pool = ['chrome_144', 'chrome_146'];
      break;
    case 'single':
      pool = all.includes(policy.profile) ? [policy.profile] : [];
      break;
    case 'range': {
      const lo = Math.min(policy.min, policy.max);
      const hi = Math.max(policy.min, policy.max);
      pool = all.filter(p => { const v = verOf(p); return v >= lo && v <= hi; });
      break;
    }
    case 'list':
      pool = all.filter(p => policy.pool.includes(p));
      break;
    default: {
      const preset = fpState.presets.find(x => x.name === fpState.preset);
      pool = preset ? (preset.tls_pool || []) : [];
    }
  }
  el.textContent = pool.length
    ? `候选 uTLS 版本（新连接随机选取）: ${pool.join(', ')}`
    : '未匹配到候选版本，保存后自动回退为「跟随所选预设」。';
}

function fpRenderTLSMode() {
  const tlsModeEl = $('#fpTLSMode');
  const mode = tlsModeEl ? tlsModeEl.value : 'follow';
  const sWrap = $('#fpTLSSingleWrap');
  const rWrap = $('#fpTLSRangeWrap');
  const lWrap = $('#fpTLSListWrap');
  if (sWrap) sWrap.classList.toggle('hidden', mode !== 'single');
  if (rWrap) rWrap.classList.toggle('hidden', mode !== 'range');
  if (lWrap) lWrap.classList.toggle('hidden', mode !== 'list');
  fpRenderTLSPool();
}

function fpFilterCleanHeaders(headersObj) {
  return Object.entries(headersObj || {}).filter(([k]) => !String(k).toLowerCase().startsWith('x-browser-'));
}

function fpRenderMode() {
  if (!fpState) return;
  const presetArea = $('#fpPresetArea');
  const customArea = $('#fpCustomArea');
  if (!presetArea || !customArea) return;

  if (fpState.mode === 'custom') {
    presetArea.innerHTML = fpPresetPickerHtml();
    customArea.innerHTML = fpCustomAreaHtml();
    const ta = $('#fpCustomJson');
    if (ta) {
      ta.value = fpState.custom;
      ta.addEventListener('input', () => {
        fpState.custom = ta.value;
        fpMarkDirty();
      });
      if (!fpState.custom) ta.placeholder = fpCustomPlaceholder();
    }
  } else {
    customArea.innerHTML = '';
    presetArea.innerHTML = fpPresetCardsHtml();
  }
  fpRenderTLSPool();
}

function fpPresetPickerHtml() {
  const opts = fpState.presets.map(p => `<option ${p.name === fpState.preset ? 'selected' : ''}>${esc(p.name)}</option>`).join('');
  return `<div class="field mt-10">
    <label for="fpPresetSel">基础预设（未填写的请求头字段继承自此预设）</label>
    <select id="fpPresetSel" onchange="fpSelectPreset(this.value)">${opts}</select>
  </div>`;
}

function fpPresetCardsHtml() {
  if (!fpState.presets.length) {
    return '<div class="desc mt-8">暂无内置预设</div>';
  }
  const cards = fpState.presets.map((p, idx) => {
    const selected = fpState.preset === p.name;
    const radioId = 'fpPresetRadio_' + idx;
    const badge = p.verified
      ? '<span class="pill pill-ok">实测头集</span>'
      : '<span class="pill pill-dim">标准头集</span>';
    const rows = fpFilterCleanHeaders(p.headers)
      .map(([k, v]) => `<div class="fp-header-row"><span class="fp-header-key">${esc(k)}</span><span class="fp-header-val">${esc(v)}</span></div>`)
      .join('');
    return `
      <div class="field fp-preset-card${selected ? ' is-selected' : ''}" data-fp-preset="${esc(p.name)}" onclick="fpSelectPreset(this.dataset.fpPreset)">
        <div class="fp-preset-head">
          <div class="fp-preset-radio-wrap">
            <input type="radio" id="${radioId}" name="fpPreset" value="${esc(p.name)}" ${selected ? 'checked' : ''} onchange="fpSelectPreset(this.value)">
            <label for="${radioId}" class="fp-preset-name">${esc(p.name)}</label>
          </div>
          ${badge}
        </div>
        <div class="desc mt-6">对应 uTLS: ${esc((p.tls_pool || []).join(', '))}</div>
        <details class="mt-8" onclick="event.stopPropagation()">
          <summary class="desc cursor-pointer">查看请求头列表</summary>
          <div class="desc fp-headers-list">${rows}</div>
        </details>
      </div>`;
  }).join('');
  return `<div class="field-heading mt-8">内置 Chrome 预设</div>${cards}`;
}

function fpSelectPreset(name) {
  if (!fpState) return;
  if (fpState.preset !== name) {
    fpState.preset = name;
    fpMarkDirty();
  }
  if (fpState.mode === 'custom') {
    fpRenderTLSPool();
    return;
  }
  fpRenderMode();
}

function fpCustomAreaHtml() {
  return `
    <div class="field-heading mt-8">自定义请求头 JSON</div>
    <div class="desc mb-8">仅填写需要覆盖的字段，未填字段继承上方基础预设；未知字段在保存时报错。</div>
    <label for="fpCustomJson" class="sr-only">自定义请求头 JSON</label>
    <textarea id="fpCustomJson" rows="10" spellcheck="false" class="fp-custom-textarea font-mono"></textarea>
    <div class="flex-gap-11 mt-10">
      <button type="button" class="btn ghost btn-compact" onclick="fpImportPresetToCustom()">填入当前预设内容</button>
    </div>`;
}

function fpCustomPlaceholder() {
  return JSON.stringify({
    user_agent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36',
    sec_ch_ua: '"Chromium";v="158", "Google Chrome";v="158", "Not_A Brand";v="24"',
    accept_language: 'zh-CN,zh;q=0.9,en;q=0.8',
  }, null, 2);
}

function fpImportPresetToCustom() {
  if (!fpState) return;
  const p = fpState.presets.find(x => x.name === fpState.preset) || fpState.presets[0];
  if (!p) return;
  const cleanObj = {};
  fpFilterCleanHeaders(p.headers).forEach(([k, v]) => { cleanObj[k] = v; });
  const ta = $('#fpCustomJson');
  const serialized = JSON.stringify(cleanObj, null, 2);
  if (ta) ta.value = serialized;
  fpState.custom = serialized;
  fpMarkDirty();
  toast('已填入预设 ' + p.name + '，保存后生效');
}

async function saveFingerprint(forceEnabledFlag) {
  if (!fpState) return true;
  const hdrEl = $('#exUpstreamHeaderMode');
  const isBrowserMode = forceEnabledFlag !== undefined
    ? !!forceEnabledFlag
    : ((hdrEl && hdrEl.value) ? hdrEl.value === 'browser' : fpState.enabled);

  const tlsModeEl = $('#fpTLSMode');
  const locEl = $('#fpLocale');
  const modeEl = $('#fpMode');

  const out = {
    browser_fingerprint_enabled: isBrowserMode,
    browser_fingerprint_tls_mode: tlsModeEl ? tlsModeEl.value : (fpState.tls.mode || 'follow'),
    browser_fingerprint_locale: locEl ? locEl.value : fpState.locale,
    browser_fingerprint_mode: modeEl ? modeEl.value : fpState.mode,
    browser_fingerprint_preset: fpState.preset,
  };
  const tls = fpCurrentTLSPolicy();
  if (tls.mode === 'single') out.browser_fingerprint_tls_profile = tls.profile;
  if (tls.mode === 'range') {
    out.browser_fingerprint_tls_min = tls.min;
    out.browser_fingerprint_tls_max = tls.max;
  }
  if (tls.mode === 'list') out.browser_fingerprint_tls_pool = tls.pool;
  if (out.browser_fingerprint_mode === 'custom') {
    const ta = $('#fpCustomJson');
    out.browser_fingerprint_custom = ta ? ta.value : fpState.custom;
  }

  try {
    await API.settings.put(out);
  } catch (e) {
    toast('保存浏览器指纹失败: ' + e.message, 'err');
    return false;
  }
  if (typeof window !== 'undefined') window.hasUnsavedFingerprint = false;
  fpSyncDirtyBar();
  if (typeof syncEngineDirtyState === 'function') syncEngineDirtyState();
  await loadFingerprint();
  return true;
}

function fpRenderEffective() {
  const el = $('#fpEffective');
  if (!el || !fpState) return;
  const e = fpState.effective || {};
  const src = (e.source || fpState.mode) === 'custom' ? '自定义 JSON' : '内置预设';
  const name = e.name || fpState.preset || '-';
  const pool = Array.isArray(e.tls_pool) && e.tls_pool.length ? e.tls_pool.join(', ') : '跟随预设';
  const uaMatch = String(e.ua || '').match(/Chrome\/(\d+)/);
  const chromeVer = uaMatch ? `Chrome/${uaMatch[1]}` : '预设 UA';
  const dirtyNote = (typeof window !== 'undefined' && window.hasUnsavedFingerprint)
    ? ' · （有未保存更改）'
    : '';
  el.textContent = `来源：${src}（${name}） · uTLS：${pool} · UA：${chromeVer}${dirtyNote}`;
}

function normalizeVerifyHeaders(rawHeaders) {
  if (!rawHeaders) return [];
  if (Array.isArray(rawHeaders)) {
    return rawHeaders.map(item => {
      if (Array.isArray(item)) return [String(item[0] || ''), String(item[1] ?? '')];
      if (item && typeof item === 'object') {
        const k = item.name || item.key || '';
        const v = Array.isArray(item.value) ? item.value.join(', ') : String(item.value ?? '');
        return [String(k), v];
      }
      return ['', String(item)];
    }).filter(([k]) => k && !k.toLowerCase().startsWith('x-browser-'));
  }
  if (typeof rawHeaders === 'object') {
    return Object.entries(rawHeaders)
      .filter(([k]) => !k.toLowerCase().startsWith('x-browser-'))
      .map(([k, v]) => [k, Array.isArray(v) ? v.join(', ') : String(v ?? '')]);
  }
  return [];
}

async function verifyOutboundFingerprint() {
  const btn = $('#btnVerifyFingerprint');
  const box = $('#fpVerifyResult');
  if (!box || !API.fingerprint || typeof API.fingerprint.verify !== 'function') return;

  if (btn) {
    btn.disabled = true;
    btn.textContent = '测试中…';
  }
  box.innerHTML = '<div class="desc">正在测试出站握手…</div>';

  try {
    const res = await API.fingerprint.verify();
    const hasUnsaved = typeof AdminDirty !== 'undefined' && AdminDirty.isDirty('engine');
    const modeLabels = {
      deepseek: 'Deepseek Harness',
      browser: '浏览器指纹 (uTLS + Client Hints)',
      forward: '透传客户端请求头',
      none: '仅必要请求头',
    };
    const modeStr = modeLabels[res.mode] || res.mode || '-';
    const headerRows = normalizeVerifyHeaders(res.headers);
    const headersHtml = headerRows.length
      ? headerRows.map(([k, v]) => `<div class="fp-header-row"><span class="fp-header-key">${esc(k)}</span><span class="fp-header-val">${esc(v)}</span></div>`).join('')
      : '<div class="desc">（无附加请求头）</div>';

    box.innerHTML = `
      <div class="inline-controls mb-8">
        <span class="pill pill-ok">本地握手验证通过</span>
        <span class="desc">当前模式：<strong>${esc(modeStr)}</strong></span>
        ${hasUnsaved ? '<span class="pill pill-gold">当前有未保存修改，测试结果反映已保存配置</span>' : ''}
      </div>
      <div class="fp-verify-grid">
        <div class="fp-verify-item">
          <div class="desc">TLS 版本</div>
          <div class="fp-verify-val">${esc(res.tls_version || '-')}</div>
        </div>
        <div class="fp-verify-item">
          <div class="desc">ALPN 协议</div>
          <div class="fp-verify-val">${esc(res.alpn || '-')}</div>
        </div>
        <div class="fp-verify-item">
          <div class="desc">加密套件</div>
          <div class="fp-verify-val">${esc(res.cipher_suite || '-')}</div>
        </div>
      </div>
      <div class="fp-mode-note mt-12">
        <div class="field-heading">实际发出的 HTTP 请求头（共 ${headerRows.length} 项）</div>
        <div class="fp-headers-list">${headersHtml}</div>
      </div>`;
    toast('出站握手测试完成', 'ok');
  } catch (e) {
    box.innerHTML = `<div class="desc error">出站握手测试失败：${esc(e.message || '未知错误')}</div>`;
    toast('出站握手测试失败: ' + e.message, 'err');
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = '测试出站握手';
    }
  }
}
