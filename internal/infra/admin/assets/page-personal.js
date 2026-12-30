// 个人服务（/v1 · /v1beta）：个人设置、服务密钥与个人项目池

let curPersonalTab = 'access';
let personalAccessDirty = false;
let personalAccountsDirty = false;
let personalGeneration = 0;
let currentPersonalOutboundMode = 'direct';
let personalOutboundExplicitlySet = false;

const PERSONAL_ROTATION_MODES = ['random_start', 'random', 'sequential', 'continue'];

function normalizePersonalRotationMode(raw) {
  const val = String(raw || '').trim();
  return PERSONAL_ROTATION_MODES.includes(val) ? val : 'sequential';
}

function syncPersonalDirtyState() {
  const dirty = !!(personalAccessDirty || personalAccountsDirty);
  if (typeof window !== 'undefined') {
    window.hasUnsavedPersonal = dirty;
    window.hasUnsavedExpress = personalAccountsDirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('personal');
  }
}

function markPersonalAccessDirty(flag = true) {
  personalAccessDirty = !!flag;
  syncPersonalDirtyState();
}

function markExpressRaceAccountsDirty(flag = true) {
  personalAccountsDirty = !!flag;
  syncPersonalDirtyState();
}

function registerPersonalDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('personal', {
      isDirty: () => !!(personalAccessDirty || personalAccountsDirty || (typeof window !== 'undefined' && window.hasUnsavedPersonal)),
      clear: () => {
        personalAccessDirty = false;
        personalAccountsDirty = false;
        if (typeof window !== 'undefined') {
          window.hasUnsavedPersonal = false;
          window.hasUnsavedExpress = false;
        }
      },
      save: async () => {
        const anyDirty = personalAccessDirty || personalAccountsDirty;
        if (personalAccessDirty || (!anyDirty && curPersonalTab !== 'accounts')) {
          const ok = await savePersonalAccessSettings();
          if (!ok) return false;
        }
        if (personalAccountsDirty || (!anyDirty && curPersonalTab === 'accounts')) {
          const ok = await saveExpressRaceAccounts();
          if (!ok) return false;
        }
        return true;
      },
      discard: () => loadPersonalCenter(),
      label: '个人服务有未保存更改',
    });
  }
}

function switchPersonalTab(tab) {
  const next = (tab === 'keys' || tab === 'accounts') ? tab : 'access';
  curPersonalTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-ptab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.ptab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    access: '#personalTabAccess',
    keys: '#personalTabKeys',
    accounts: '#personalTabAccounts',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('personal');
  }
}

function renderPersonalEndpointsGuide() {
  const box = $('#personalEndpointsGrid') || $('#keysQuickStart');
  if (!box) return;
  const origin = (typeof window !== 'undefined' && window.location && window.location.origin)
    ? window.location.origin
    : '';
  const openaiUrl = origin + '/v1';
  const geminiUrl = origin + '/v1beta';

  if (box.dataset && box.dataset.renderedOrigin === origin) return;
  if (box.dataset) box.dataset.renderedOrigin = origin;

  box.innerHTML = `
    <div class="endpoint-grid">
      <div class="endpoint-box">
        <div class="arena-sub-title">OpenAI 兼容接口</div>
        <div class="desc">适用于 ChatBox、Cherry Studio、Open WebUI、Cursor 等客户端，使用服务密钥鉴权。</div>
        <div class="endpoint-row">
          <code class="font-mono">${esc(openaiUrl)}</code>
          <button type="button" class="btn ghost btn-compact" data-copy-text="${esc(openaiUrl)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
        </div>
      </div>
      <div class="endpoint-box">
        <div class="arena-sub-title">Gemini 原生接口</div>
        <div class="desc">适用于 Google GenAI SDK 及原生 Gemini 协议客户端，使用服务密钥鉴权。</div>
        <div class="endpoint-row">
          <code class="font-mono">${esc(geminiUrl)}</code>
          <button type="button" class="btn ghost btn-compact" data-copy-text="${esc(geminiUrl)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
        </div>
      </div>
    </div>
    <div class="desc mt-12">
      除原生模型外，另提供附加功能后缀的模型：gemini-4-argon-抗截断、gemini-4-argon-假流式、gemini-4-argon-搜索、gemini-4-argon-抗截断与搜索。
    </div>
  `;
}

async function loadPersonalAccessSettings(generation) {
  renderPersonalEndpointsGuide();
  if (!API.settings || typeof API.settings.get !== 'function') return;
  try {
    const res = await API.settings.get();
    if (generation !== undefined && generation !== personalGeneration) return;
    const s = (res && (res.settings || res)) || {};
    const gwEl = $('#set_personal_gateway_enabled');
    if (gwEl) gwEl.checked = s.personal_gateway_enabled !== false;
    const prioEl = $('#set_personal_send_priority_headers');
    if (prioEl) prioEl.checked = s.personal_send_priority_headers === true;
    if (s.express_race_mode !== undefined && s.express_race_mode !== null && s.express_race_mode !== '') {
      currentPersonalOutboundMode = s.express_race_mode === 'proxy' ? 'proxy' : 'direct';
      personalOutboundExplicitlySet = true;
    }
    const outModeEl = $('#set_personal_outbound_mode');
    if (outModeEl) outModeEl.value = currentPersonalOutboundMode;
    const rotEl = $('#set_personal_project_rotation');
    if (rotEl) rotEl.value = normalizePersonalRotationMode(s.personal_project_rotation);
    markPersonalAccessDirty(false);
    if (typeof syncRuntimeModeUI === 'function') {
      syncRuntimeModeUI({ personal_gateway_enabled: s.personal_gateway_enabled !== false });
    }
  } catch (e) {
    toast('加载个人设置失败: ' + e.message, 'err');
  }
}

async function savePersonalAccessSettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const gwEl = $('#set_personal_gateway_enabled');
  const prioEl = $('#set_personal_send_priority_headers');
  const outModeEl = $('#set_personal_outbound_mode');
  const rotEl = $('#set_personal_project_rotation');
  const rawOutMode = outModeEl ? String(outModeEl.value || '').trim() : '';
  const outboundMode = rawOutMode === 'proxy' ? 'proxy' : (rawOutMode === 'direct' ? 'direct' : currentPersonalOutboundMode);
  const projectRotation = normalizePersonalRotationMode(rotEl ? rotEl.value : 'sequential');

  const payload = {
    personal_gateway_enabled: gwEl ? !!gwEl.checked : true,
    personal_send_priority_headers: prioEl ? !!prioEl.checked : false,
    express_race_mode: outboundMode,
    personal_project_rotation: projectRotation,
  };

  try {
    await API.settings.put(payload);
    currentPersonalOutboundMode = outboundMode;
    personalOutboundExplicitlySet = true;
    markPersonalAccessDirty(false);
    if (typeof syncRuntimeModeUI === 'function') {
      syncRuntimeModeUI({ personal_gateway_enabled: payload.personal_gateway_enabled });
    }
    toast('个人设置已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存个人设置失败: ' + e.message, 'err');
    return false;
  }
}

// Tab 2: 服务密钥

function formatGoogleKeyMask(rawKey) {
  const s = String(rawKey || '').trim();
  if (!s) return '';
  const chars = Array.from(s);
  const dots = '•'.repeat(20);
  if (chars.length >= 12) {
    return chars.slice(0, 6).join('') + dots + chars.slice(-4).join('');
  }
  if (chars.length >= 6) {
    return chars.slice(0, 2).join('') + dots + chars.slice(-2).join('');
  }
  return dots;
}

function maskKey(k) {
  return formatGoogleKeyMask(k);
}

function encodeBase64UrlBytes(bytes) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const b1 = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const b2 = i + 2 < bytes.length ? bytes[i + 2] : 0;
    const n = (b0 << 16) | (b1 << 8) | b2;
    out += alphabet[(n >>> 18) & 63];
    out += alphabet[(n >>> 12) & 63];
    if (i + 1 < bytes.length) out += alphabet[(n >>> 6) & 63];
    if (i + 2 < bytes.length) out += alphabet[n & 63];
  }
  return out;
}

function generateKey() {
  let sk = 'sk-';
  const cryptoObj = typeof crypto !== 'undefined'
    ? crypto
    : (typeof globalThis !== 'undefined' && globalThis.crypto ? globalThis.crypto : null);

  if (cryptoObj && typeof cryptoObj.getRandomValues === 'function') {
    const bytes = new Uint8Array(36);
    cryptoObj.getRandomValues(bytes);
    sk += encodeBase64UrlBytes(bytes);
  } else {
    const chars = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';
    for (let i = 0; i < 48; i++) {
      sk += chars.charAt(Math.floor(Math.random() * chars.length));
    }
  }

  const input = typeof document !== 'undefined' && document.getElementById
    ? document.getElementById('kKey')
    : $('#kKey');
  if (input) input.value = sk;
  return sk;
}

async function loadKeys() {
  renderPersonalEndpointsGuide();
  if (!API.keys || typeof API.keys.list !== 'function') return;
  let d;
  try {
    d = await API.keys.list();
  } catch (e) {
    toast('加载服务密钥列表失败: ' + e.message, 'err');
    return;
  }
  const keys = (d && Array.isArray(d.keys)) ? d.keys : [];
  const tbody = (typeof document !== 'undefined' && document.getElementById)
    ? document.getElementById('keysBody')
    : $('#keysBody');
  if (!tbody) return;
  tbody.textContent = '';

  if (!keys.length) {
    if (!document || typeof document.createElement !== 'function') {
      tbody.innerHTML = '<tr><td colspan="4" class="table-empty-cell">暂无密钥</td></tr>';
      return;
    }
    const tr = document.createElement('tr');
    const td = document.createElement('td');
    td.colSpan = 4;
    td.className = 'table-empty-cell';
    td.textContent = '暂无密钥';
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  keys.forEach((k) => {
    const tr = document.createElement('tr');

    const nameTd = document.createElement('td');
    nameTd.className = 'font-mono';
    nameTd.textContent = k.name || '';
    tr.appendChild(nameTd);

    const keyTd = document.createElement('td');
    keyTd.className = 'key-cell';
    const maskedSpan = document.createElement('span');
    maskedSpan.className = 'masked font-mono';
    maskedSpan.textContent = k.key_masked || maskKey(k.key || '');
    keyTd.appendChild(maskedSpan);
    tr.appendChild(keyTd);

    const descTd = document.createElement('td');
    descTd.className = 'desc';
    descTd.textContent = k.description || '—';
    tr.appendChild(descTd);

    const actionTd = document.createElement('td');
    actionTd.className = 'text-right';
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'btn danger btn-compact';
    delBtn.textContent = '删除';
    delBtn.onclick = () => delKey(k.name);
    actionTd.appendChild(delBtn);
    tr.appendChild(actionTd);

    tbody.appendChild(tr);
  });
}

async function addKey() {
  const getById = id => (typeof document !== 'undefined' && document.getElementById)
    ? document.getElementById(id)
    : $('#' + id);
  const nameInput = getById('kName');
  const keyInput = getById('kKey');
  const descInput = getById('kDesc');

  const name = nameInput ? nameInput.value.trim() : '';
  const key = keyInput ? keyInput.value.trim() : '';
  const desc = descInput ? descInput.value.trim() : '';

  if (!name) {
    toast('请填写密钥名称', 'err');
    return false;
  }

  let res;
  try {
    res = await API.keys.add(name, key, desc);
  } catch (e) {
    toast(e.message || '创建密钥失败', 'err');
    return false;
  }

  const plainKey = (res && res.key) || key;
  if (nameInput) nameInput.value = '';
  if (keyInput) keyInput.value = '';
  if (descInput) descInput.value = '';

  await loadKeys();
  if (plainKey && typeof showSecretKeyModal === 'function') {
    showSecretKeyModal(name, plainKey);
  }
  toast('密钥已创建，请复制保存', 'ok');
  return true;
}

function delKey(name) {
  const doDelete = async () => {
    try {
      await API.keys.del(name);
      await loadKeys();
      toast('密钥已撤销并删除', 'ok');
    } catch (e) {
      toast(e.message || '删除密钥失败', 'err');
    }
  };

  showConfirm({
    title: '删除密钥',
    message: '确定删除密钥「' + name + '」吗？删除后使用此密钥的客户端将无法继续访问。',
    confirmText: '确认删除',
    danger: true,
  }, doDelete);
}

// Tab 3: 个人项目池

function looksLikeMisplacedKeyInProjectID(projectId) {
  const trimmed = String(projectId || '').trim();
  if (!trimmed) return false;
  if (trimmed.startsWith('AIza')) return true;
  const lower = trimmed.toLowerCase();
  return lower.startsWith('aq.')
    || lower.startsWith('vxe1.')
    || lower.startsWith('vpub1.')
    || lower.startsWith('vpriv1.')
    || lower.startsWith('vx1.')
    || lower.startsWith('sk-');
}

function renderExpressAccountRowHtml(acc = {}) {
  const id = String(acc.id || '');
  const hasKey = !!(acc.has_key || acc.api_key_configured);
  const plainKey = String(acc.api_key || '');
  const masked = String(acc.key_masked || (hasKey ? (plainKey ? formatGoogleKeyMask(plainKey) : '•'.repeat(20)) : ''));
  const isMaskedDisplay = hasKey && !plainKey;
  const displayVal = isMaskedDisplay ? masked : plainKey;
  const enabled = !acc.disabled;

  return `<tr data-account-id="${esc(id)}" data-has-key="${hasKey ? '1' : '0'}" data-masked-origin="${esc(isMaskedDisplay ? masked : '')}">
    <td class="th-center">
      <input type="checkbox" class="ex-acc-enabled" aria-label="启用项目组" ${enabled ? 'checked' : ''}>
    </td>
    <td>
      <input type="text" class="ex-acc-name" value="${esc(acc.name || '')}" placeholder="例如 主项目 1" aria-label="备注名">
    </td>
    <td>
      <input type="text" class="ex-acc-project font-mono" value="${esc(acc.project_id || '')}" placeholder="my-gcp-project-id" spellcheck="false" autocomplete="off" autocorrect="off" autocapitalize="none" aria-label="Google Cloud Project ID">
    </td>
    <td>
      <input type="text" class="ex-acc-key font-mono" value="${esc(displayVal)}" data-masked-display="${isMaskedDisplay ? '1' : '0'}" data-masked-origin="${esc(isMaskedDisplay ? masked : '')}" placeholder="输入 Google API Key" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false" aria-label="Google API Key">
    </td>
    <td class="text-right">
      <button type="button" class="btn ghost btn-compact" onclick="removeExpressRaceAccountRow(this)">删除</button>
    </td>
  </tr>`;
}

function addExpressRaceAccountRow(acc = {}) {
  const tbody = $('#exRaceAccountsBody');
  if (!tbody) return;
  const emptyRow = tbody.querySelector && tbody.querySelector('tr.ex-acc-empty');
  if (emptyRow && typeof emptyRow.remove === 'function') emptyRow.remove();
  if (typeof tbody.insertAdjacentHTML === 'function') {
    tbody.insertAdjacentHTML('beforeend', renderExpressAccountRowHtml(acc));
  } else {
    tbody.innerHTML = (tbody.innerHTML || '') + renderExpressAccountRowHtml(acc);
  }
  markExpressRaceAccountsDirty(true);
}

function removeExpressRaceAccountRow(btn) {
  const tr = btn && typeof btn.closest === 'function' ? btn.closest('tr') : null;
  if (tr && typeof tr.remove === 'function') {
    tr.remove();
  }
  const tbody = $('#exRaceAccountsBody');
  if (tbody && tbody.querySelectorAll && tbody.querySelectorAll('tr').length === 0) {
    renderExpressRaceAccountsTable([]);
  }
  markExpressRaceAccountsDirty(true);
}

function toggleExpressBatchImport(forceOpen) {
  const panel = $('#exBatchImportPanel');
  if (!panel) return;
  const open = typeof forceOpen === 'boolean' ? forceOpen : panel.classList.contains('hidden');
  panel.classList.toggle('hidden', !open);
  const errEl = $('#exBatchImportErr');
  if (errEl) errEl.textContent = '';
  if (open) {
    const ta = $('#exBatchImportText');
    if (ta && typeof ta.focus === 'function') ta.focus();
  }
}

function applyBatchImportExpressAccounts(rawTextArg) {
  const ta = $('#exBatchImportText');
  const errEl = $('#exBatchImportErr');
  if (errEl) errEl.textContent = '';

  const rawText = String(rawTextArg !== undefined ? rawTextArg : (ta ? ta.value : ''));
  const lines = rawText.split(/\r?\n/);
  const parsedItems = [];

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const lineNo = i + 1;
    const commaIdx = line.indexOf(',');
    if (commaIdx < 0) {
      const msg = line.includes('，')
        ? `第 ${lineNo} 行使用了中文逗号，请改用英文逗号分隔：project_id,key`
        : `第 ${lineNo} 行格式无效，请按 project_id,key 格式每行填写一组`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }

    const projectId = line.slice(0, commaIdx).trim();
    const apiKey = line.slice(commaIdx + 1).trim();

    if (looksLikeMisplacedKeyInProjectID(projectId)) {
      const msg = `第 ${lineNo} 行疑似将 API Key（${projectId.slice(0, 8)}…）填在了逗号左侧！请按 project_id,key 顺序填写`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }
    if (!projectId || /\s/.test(projectId)) {
      const msg = `第 ${lineNo} 行的 Google Cloud Project ID 不能为空且不能包含空格`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }
    if (!apiKey || /\s/.test(apiKey)) {
      const msg = `第 ${lineNo} 行的 Google API Key 不能为空且不能包含空格`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }
    if (apiKey.includes(',')) {
      const msg = `第 ${lineNo} 行包含多个英文逗号，请确保每行仅有一组 project_id,key`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }
    if (apiKey.includes('•') || apiKey.includes('·') || /[^\x21-\x7e]/.test(apiKey)) {
      const msg = `第 ${lineNo} 行的 Google API Key 包含脱敏掩码或非法字符，请填入完整密钥`;
      if (errEl) errEl.textContent = msg;
      else toast(msg, 'err');
      return false;
    }

    parsedItems.push({ project_id: projectId, api_key: apiKey });
  }

  if (!parsedItems.length) {
    const msg = '请粘贴至少一行 project_id,key 格式的项目组';
    if (errEl) errEl.textContent = msg;
    else toast(msg, 'err');
    return false;
  }

  const seenPairs = new Set();
  const tbody = $('#exRaceAccountsBody');
  if (tbody && typeof tbody.querySelectorAll === 'function') {
    Array.from(tbody.querySelectorAll('tr')).forEach(tr => {
      if (tr.classList && tr.classList.contains('ex-acc-empty')) return;
      const projEl = tr.querySelector('.ex-acc-project');
      const keyEl = tr.querySelector('.ex-acc-key');
      const p = String((projEl && projEl.value) || '').trim();
      const k = String((keyEl && keyEl.value) || '').trim();
      const maskedVal = String((keyEl && keyEl.dataset && keyEl.dataset.maskedOrigin) || (tr.dataset && tr.dataset.maskedOrigin) || '').trim();
      const isMasked = !!(keyEl && keyEl.dataset && keyEl.dataset.maskedDisplay === '1' && k === maskedVal);
      if (p && k && !isMasked) seenPairs.add(p + '\0' + k);
    });
  }

  let added = 0;
  let skipped = 0;
  parsedItems.forEach(item => {
    const pairKey = item.project_id + '\0' + item.api_key;
    if (seenPairs.has(pairKey)) {
      skipped++;
      return;
    }
    seenPairs.add(pairKey);
    addExpressRaceAccountRow({
      name: '',
      project_id: item.project_id,
      api_key: item.api_key,
      disabled: false,
    });
    added++;
  });

  if (ta) ta.value = '';
  toggleExpressBatchImport(false);
  markExpressRaceAccountsDirty(true);
  toast(
    added > 0
      ? `已导入 ${added} 组项目${skipped > 0 ? `（跳过重复 ${skipped} 组）` : ''}，保存后生效`
      : `全部 ${skipped} 组已存在于列表中，未重复添加`,
    added > 0 ? 'ok' : undefined,
  );
  return true;
}

function renderExpressRaceAccountsTable(accounts) {
  const tbody = $('#exRaceAccountsBody');
  if (!tbody) return;
  const rows = Array.isArray(accounts) ? accounts : [];
  if (!rows.length) {
    tbody.innerHTML = '<tr class="ex-acc-empty"><td colspan="5" class="table-empty-cell">暂无项目组，点击右上角「批量导入」或「+ 添加项目组」添加。</td></tr>';
    return;
  }
  tbody.innerHTML = rows.map(renderExpressAccountRowHtml).join('');
}

async function loadExpressRaceAccounts(generation) {
  if (!API.express || typeof API.express.getAccounts !== 'function') return;
  try {
    const data = await API.express.getAccounts();
    if (generation !== undefined && generation !== personalGeneration) return;
    if (data && (data.mode === 'direct' || data.mode === 'proxy') && !personalOutboundExplicitlySet) {
      currentPersonalOutboundMode = data.mode;
      const outModeEl = $('#set_personal_outbound_mode');
      if (outModeEl && !personalAccessDirty) outModeEl.value = currentPersonalOutboundMode;
    }
    renderExpressRaceAccountsTable(data.accounts || []);
    markExpressRaceAccountsDirty(false);
  } catch (e) {
    toast('加载个人项目池失败: ' + e.message, 'err');
  }
}

function readExpressRaceAccountRows() {
  const tbody = $('#exRaceAccountsBody');
  if (!tbody || typeof tbody.querySelectorAll !== 'function') return [];
  const rows = Array.from(tbody.querySelectorAll('tr')).filter(tr => !(tr.classList && tr.classList.contains('ex-acc-empty')));
  const accounts = [];
  for (let i = 0; i < rows.length; i++) {
    const tr = rows[i];
    const id = String((tr.dataset && tr.dataset.accountId) || '').trim();
    const hasKey = !!(tr.dataset && tr.dataset.hasKey === '1');
    const enabledEl = tr.querySelector('.ex-acc-enabled');
    const nameEl = tr.querySelector('.ex-acc-name');
    const projEl = tr.querySelector('.ex-acc-project');
    const keyEl = tr.querySelector('.ex-acc-key');

    const disabled = enabledEl ? !enabledEl.checked : false;
    const name = String((nameEl && nameEl.value) || '').trim();
    const project_id = String((projEl && projEl.value) || '').trim();
    const rawKey = String((keyEl && keyEl.value) || '').trim();
    const maskedVal = String(
      (keyEl && keyEl.dataset && keyEl.dataset.maskedOrigin) ||
      (tr.dataset && tr.dataset.maskedOrigin) ||
      ''
    ).trim();
    const isUnchangedMask = hasKey && (
      rawKey === '' ||
      (maskedVal !== '' && rawKey === maskedVal) ||
      (keyEl && keyEl.dataset && keyEl.dataset.maskedDisplay === '1' && rawKey === maskedVal)
    );
    const api_key = isUnchangedMask ? '' : rawKey;

    if (!id && !name && !project_id && !api_key) {
      continue;
    }

    const rowIdx = accounts.length + 1;
    if (looksLikeMisplacedKeyInProjectID(project_id)) {
      throw Error(`第 ${rowIdx} 组的项目 ID 疑似误填了密钥或凭据（如 AIza / AQ. / vxe1. / vpub1. / vpriv1. / vx1. / sk-），请填写 Google Cloud Project ID`);
    }
    if (!project_id || /\s/.test(project_id)) {
      throw Error(`第 ${rowIdx} 组的 Google Cloud Project ID 不能为空且不能包含空格`);
    }
    if (!isUnchangedMask && api_key !== '' && (api_key.includes('•') || api_key.includes('·') || /[^\x21-\x7e]/.test(api_key))) {
      throw Error(`第 ${rowIdx} 组的 Google API Key 包含脱敏掩码或非法字符，请清空该框后重新填入完整密钥`);
    }
    if (!disabled && !api_key && !hasKey) {
      throw Error(`第 ${rowIdx} 组已启用但未填写 Google API Key`);
    }

    accounts.push({
      id,
      name,
      project_id,
      api_key,
      disabled,
    });
  }
  return accounts;
}

async function saveExpressRaceAccounts(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  try {
    const accounts = readExpressRaceAccountRows();

    await API.express.putAccounts({ accounts });
    markExpressRaceAccountsDirty(false);
    toast('个人项目池已保存', 'ok');
    await loadExpressRaceAccounts(personalGeneration);
    return true;
  } catch (e) {
    toast(e.message || '保存个人项目池失败', 'err');
    return false;
  }
}

function bindPersonalFormListeners() {
  const accessForm = $('#personalAccessForm');
  if (accessForm && !accessForm._personalBound && typeof accessForm.addEventListener === 'function') {
    accessForm._personalBound = true;
    accessForm.addEventListener('input', () => markPersonalAccessDirty(true));
    accessForm.addEventListener('change', () => markPersonalAccessDirty(true));
  }
  const accForm = $('#exAccountsForm');
  if (accForm && !accForm._personalBound) {
    accForm._personalBound = true;
    accForm.onsubmit = saveExpressRaceAccounts;
    if (typeof accForm.addEventListener === 'function') {
      const shouldIgnoreBatchDraft = (ev) => {
        const t = ev && ev.target;
        return !!(t && t.id === 'exBatchImportText');
      };
      accForm.addEventListener('input', (ev) => {
        const t = ev && ev.target;
        if (t && t.classList && t.classList.contains('ex-acc-key') && t.dataset) {
          const origMask = String(t.dataset.maskedOrigin || '').trim();
          t.dataset.maskedDisplay = (origMask && String(t.value || '').trim() === origMask) ? '1' : '0';
        }
        if (!shouldIgnoreBatchDraft(ev)) markExpressRaceAccountsDirty(true);
      });
      accForm.addEventListener('change', (ev) => {
        if (!shouldIgnoreBatchDraft(ev)) markExpressRaceAccountsDirty(true);
      });
      accForm.addEventListener('focusin', (ev) => {
        const t = ev && ev.target;
        if (
          t &&
          t.classList &&
          t.classList.contains('ex-acc-key') &&
          t.dataset &&
          t.dataset.maskedDisplay === '1' &&
          String(t.value || '').trim() === String(t.dataset.maskedOrigin || '').trim()
        ) {
          if (typeof t.select === 'function') {
            try { t.select(); } catch (_) {}
          }
        }
      });
      accForm.addEventListener('focusout', (ev) => {
        const t = ev && ev.target;
        if (t && t.classList && t.classList.contains('ex-acc-key') && t.dataset) {
          const origMask = String(t.dataset.maskedOrigin || '').trim();
          if (origMask && String(t.value || '').trim() === '') {
            t.value = origMask;
            t.dataset.maskedDisplay = '1';
          }
        }
      });
    }
  }
}

async function loadPersonalCenter() {
  registerPersonalDirtyHandler();
  const generation = ++personalGeneration;
  personalAccessDirty = false;
  personalAccountsDirty = false;
  currentPersonalOutboundMode = 'direct';
  personalOutboundExplicitlySet = false;
  syncPersonalDirtyState();
  bindPersonalFormListeners();
  switchPersonalTab(curPersonalTab);

  await Promise.all([
    loadPersonalAccessSettings(generation),
    loadKeys(),
    loadExpressRaceAccounts(generation),
  ]);
}

registerPersonalDirtyHandler();
