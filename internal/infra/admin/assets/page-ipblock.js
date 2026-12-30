// IP 黑名单管理：规则维护、命中汇总与跨页快捷拉黑弹窗

const ipBlacklistState = {
  loading: false,
  items: [],
  summary: { total: 0, active: 0, expired: 0, total_hits: 0 },
  adminIP: '',
  q: '',
  status: 'all',
  gen: 0,
  abort: null,
  searchTimer: null,
  selfAlert: '',
  domMounted: false,
  quickModalOnDone: null,
  quickModalBound: false,
};

function isValidIPForQuickBlock(raw) {
  const s = String(raw || '').trim();
  if (!s || s === '-' || /[\s<>"'`\\]/.test(s)) return false;
  if (/^(?:\d{1,3}\.){3}\d{1,3}$/.test(s)) {
    const parts = s.split('.').map(Number);
    return parts.every(n => Number.isInteger(n) && n >= 0 && n <= 255);
  }
  if (s.includes(':') && /^[0-9a-fA-F:.]+$/.test(s) && s.length >= 2 && s.length <= 45) {
    return true;
  }
  return false;
}

function ipBlockFormatTime(sec) {
  if (typeof formatAppDateTime === 'function') {
    return formatAppDateTime(sec);
  }
  const n = Number(sec);
  if (!Number.isFinite(n) || n <= 0) return '-';
  const ms = n >= 1e12 ? n : n * 1000;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '-';
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
  }).formatToParts(d);
  const m = Object.fromEntries(parts.map(p => [p.type, p.value]));
  const hr = m.hour === '24' ? '00' : m.hour;
  return `${m.year}-${m.month}-${m.day} ${hr}:${m.minute}:${m.second}`;
}

function parseIPBlacklistTargets(raw) {
  const parts = String(raw || '')
    .split(/[\r\n,，;；]+/)
    .map(s => s.trim())
    .filter(Boolean);
  const seen = new Set();
  const out = [];
  for (const item of parts) {
    if (!seen.has(item)) {
      seen.add(item);
      out.push(item);
    }
  }
  return out;
}

function resolveIPBlockTTLSeconds(selectId, customInputId) {
  const sel = $(selectId);
  const raw = sel ? String(sel.value ?? '0').trim() : '0';
  if (raw === 'custom') {
    const input = $(customInputId);
    const hoursRaw = input ? String(input.value ?? '').trim() : '';
    const hours = Number(hoursRaw);
    if (!hoursRaw || !Number.isFinite(hours) || hours <= 0 || hours > 87600) {
      throw new Error('自定义有效期须为 0 以上且不超过 87600 的有效小时数');
    }
    return Math.max(60, Math.round(hours * 3600));
  }
  const sec = Number(raw);
  if (!Number.isFinite(sec) || sec < 0) return 0;
  return Math.round(sec);
}

function onIPBlockTtlSelectChange() {
  const sel = $('#ipBlockTtlSelect');
  const wrap = $('#ipBlockCustomHoursWrap');
  if (!wrap || !wrap.classList) return;
  const isCustom = !!(sel && sel.value === 'custom');
  wrap.classList.toggle('hidden', !isCustom);
}

function onQuickBlockTtlSelectChange() {
  const sel = $('#quickBlockIPTtlSelect');
  const wrap = $('#quickBlockIPCustomHoursWrap');
  if (!wrap || !wrap.classList) return;
  const isCustom = !!(sel && sel.value === 'custom');
  wrap.classList.toggle('hidden', !isCustom);
}

function buildIPBlockResultNotice(res, count = 1) {
  const stopped = Number(res && res.stopped_inflight) || 0;
  const matchesSelf = !!(res && res.matches_self);
  const base = count > 1 ? `已添加 ${count} 条 IP 黑名单规则` : '已加入 IP 黑名单';
  const stopPart = stopped > 0 ? `，已联动掐断 ${stopped} 个在途请求` : '';
  const selfPart = matchesSelf ? '；注意：该规则覆盖你当前 IP（管理后台不受影响，但公开页面/API 将受限）' : '';
  return {
    message: `${base}${stopPart}${selfPart}`,
    matchesSelf,
    stopped,
  };
}

function ensureIPBlacklistDOM() {
  const panel = $('#diagTabIpBlock');
  if (!panel) return false;
  if (ipBlacklistState.domMounted && panel.dataset && panel.dataset.mounted === '1' && $('#ipBlockTableBox')) {
    return true;
  }
  ipBlacklistState.domMounted = true;
  if (panel.dataset) panel.dataset.mounted = '1';

  panel.innerHTML = `
    <div class="card glass mb-14px">
      <div class="ipblock-head-bar">
        <div>
          <h3 class="section-subtitle m-0">IP 黑名单管理</h3>
          <div class="desc mt-4px">支持单 IPv4 / IPv6 与 CIDR 网段封禁，生效后立即拦截公开页面与代理 API 并联动掐断在途请求。</div>
        </div>
        <div class="ipblock-admin-ip-chip" id="ipBlockAdminIPHint">
          <span class="desc">当前管理员来源 IP：</span>
          <code id="ipBlockAdminIPVal" class="font-mono">读取中…</code>
          <span class="pill pill-sm pill-ok">管理后台路径自动豁免防自锁</span>
        </div>
      </div>

      <div id="ipBlockSummaryBar" class="ipblock-summary-bar mt-12" role="group" aria-label="IP 黑名单统计汇总"></div>
      <div id="ipBlockSelfAlert" class="da-status-banner da-alert-err mt-12 hidden" role="alert" aria-live="assertive">
        <div class="da-refresh-progress-head">
          <span id="ipBlockSelfAlertText"></span>
          <button type="button" class="btn ghost btn-xs" onclick="dismissIPBlockSelfAlert()">关闭提示</button>
        </div>
      </div>
    </div>

    <div class="card glass mb-14px">
      <h3 class="section-subtitle">添加拉黑规则</h3>
      <form id="ipBlockAddForm" onsubmit="event.preventDefault(); submitIPBlockAddForm();">
        <div class="ipblock-form-grid">
          <div class="field m-0 ipblock-form-targets">
            <label for="ipBlockTargetsInput">目标 IP 或 CIDR 网段（支持换行 / 逗号输入多个）</label>
            <textarea id="ipBlockTargetsInput" rows="2" class="font-mono resize-v" autocomplete="off" spellcheck="false" placeholder="例如：&#10;203.0.113.10&#10;198.51.100.0/24, 2001:db8::/48"></textarea>
            <div class="desc">自动规范化格式；禁止拉黑回环地址或全网段（127.0.0.0/8、::1、0.0.0.0/0、::/0）。</div>
          </div>

          <div class="field m-0">
            <label for="ipBlockTtlSelect">有效期</label>
            <select id="ipBlockTtlSelect" onchange="onIPBlockTtlSelectChange()">
              <option value="0">永久</option>
              <option value="3600">1 小时</option>
              <option value="86400" selected>24 小时</option>
              <option value="604800">7 天</option>
              <option value="2592000">30 天</option>
              <option value="custom">自定义小时数</option>
            </select>
            <div id="ipBlockCustomHoursWrap" class="mt-8 hidden">
              <label for="ipBlockCustomHours" class="sr-only">自定义有效小时数</label>
              <input id="ipBlockCustomHours" type="number" min="0.5" max="87600" step="0.5" placeholder="输入小时数，如 12">
            </div>
          </div>

          <div class="field m-0">
            <label for="ipBlockNoteInput">备注（选填）</label>
            <input id="ipBlockNoteInput" type="text" maxlength="500" autocomplete="off" placeholder="例如：高频探测 / 恶意刷接口">
          </div>
        </div>
        <div class="toolbar m-0 mt-12 align-center">
          <button type="submit" class="btn danger btn-compact" id="btnIPBlockAdd">加入黑名单</button>
          <span class="desc" id="ipBlockAddFeedback" role="status" aria-live="polite"></span>
        </div>
      </form>
    </div>

    <div class="card glass">
      <div class="toolbar m-0 mb-12 flex-wrap gap-8 align-center">
        <div class="field-heading m-0">规则列表</div>
        <div class="ipblock-filter-bar ml-auto">
          <label for="ipBlockSearchInput" class="sr-only">搜索 IP、CIDR 或备注</label>
          <input id="ipBlockSearchInput" type="search" class="w-180" autocomplete="off" spellcheck="false" placeholder="搜索 IP / CIDR / 备注…" oninput="onIPBlockSearchInput(this.value)">
          <button type="button" class="btn ghost btn-compact" onclick="clearIPBlockSearch()">清除</button>
          <div class="filter-item-inline">
            <label for="ipBlockStatusFilter">状态</label>
            <select id="ipBlockStatusFilter" onchange="setIPBlockStatusFilter(this.value)">
              <option value="all">全部</option>
              <option value="active">生效中</option>
              <option value="expired">已过期</option>
            </select>
          </div>
          <button type="button" class="btn ghost btn-compact" id="btnIPBlockRefresh" onclick="loadIPBlacklist()">刷新列表</button>
        </div>
      </div>
      <div id="ipBlockTableBox"><p class="desc">正在加载 IP 黑名单…</p></div>
    </div>
  `;

  const searchInput = $('#ipBlockSearchInput');
  if (searchInput && typeof searchInput.addEventListener === 'function') {
    searchInput.addEventListener('keydown', (e) => {
      if (e && e.key === 'Enter' && !e.isComposing) {
        if (typeof e.preventDefault === 'function') e.preventDefault();
        if (typeof clearTimeout === 'function' && ipBlacklistState.searchTimer) {
          clearTimeout(ipBlacklistState.searchTimer);
          ipBlacklistState.searchTimer = null;
        }
        ipBlacklistState.q = String(searchInput.value || '').trim();
        loadIPBlacklist();
      }
    });
  }

  if (typeof panel.addEventListener === 'function') {
    panel.addEventListener('click', (e) => {
      const t = e && e.target;
      if (!t || typeof t.closest !== 'function') return;
      const filterBtn = t.closest('button[data-ipblock-status]');
      if (filterBtn && filterBtn.dataset) {
        setIPBlockStatusFilter(filterBtn.dataset.ipblockStatus || 'all');
        return;
      }
      const copyBtn = t.closest('button[data-ipblock-copy]');
      if (copyBtn && copyBtn.dataset) {
        const text = copyBtn.dataset.ipblockCopy;
        if (text && typeof copyText === 'function') copyText(text, copyBtn);
        return;
      }
      const traceBtn = t.closest('button[data-ipblock-trace]');
      if (traceBtn && traceBtn.dataset) {
        const target = traceBtn.dataset.ipblockTrace;
        if (target && typeof openTraceQuery === 'function') {
          openTraceQuery({ q: target, mode: 'ip' });
        }
        return;
      }
      const rmBtn = t.closest('button[data-ipblock-remove]');
      if (rmBtn && rmBtn.dataset) {
        const target = rmBtn.dataset.ipblockRemove;
        if (target) unblockIPWithConfirm(target);
      }
    });
  }

  return true;
}

function dismissIPBlockSelfAlert() {
  ipBlacklistState.selfAlert = '';
  renderIPBlockSelfAlert();
}

function renderIPBlockSelfAlert() {
  const box = $('#ipBlockSelfAlert');
  const txt = $('#ipBlockSelfAlertText');
  if (!box) return;
  const msg = String(ipBlacklistState.selfAlert || '').trim();
  if (txt) txt.textContent = msg;
  if (box.classList) box.classList.toggle('hidden', !msg);
}

function renderIPBlacklistSummary() {
  const adminEl = $('#ipBlockAdminIPVal');
  if (adminEl) {
    adminEl.textContent = ipBlacklistState.adminIP || '未识别';
  }
  const bar = $('#ipBlockSummaryBar');
  if (!bar) return;
  const s = ipBlacklistState.summary || { total: 0, active: 0, expired: 0, total_hits: 0 };
  const cur = ipBlacklistState.status || 'all';
  const pills = [
    { key: 'all', label: '总规则数', val: Number(s.total) || 0, tone: '', clickable: true },
    { key: 'active', label: '生效中', val: Number(s.active) || 0, tone: 'tone-err', clickable: true },
    { key: 'expired', label: '已过期', val: Number(s.expired) || 0, tone: '', clickable: true },
    { key: '', label: '累计拦截次数', val: Number(s.total_hits) || 0, tone: 'tone-gold', clickable: false },
  ];
  bar.innerHTML = pills.map(p => {
    if (!p.clickable) {
      return `<div class="ipblock-stat-chip ${p.tone}"><span>${esc(p.label)}</span><strong>${esc(p.val.toLocaleString())}</strong></div>`;
    }
    const active = cur === p.key;
    return `<button type="button" class="da-summary-pill ${p.tone} ${active ? 'active' : ''}" data-ipblock-status="${esc(p.key)}" aria-pressed="${active ? 'true' : 'false'}"><span>${esc(p.label)}</span><strong>${esc(p.val.toLocaleString())}</strong></button>`;
  }).join('');
}

function renderIPBlacklistTable() {
  const box = $('#ipBlockTableBox');
  if (!box) return;
  const items = Array.isArray(ipBlacklistState.items) ? ipBlacklistState.items : [];
  if (ipBlacklistState.loading && !items.length) {
    box.innerHTML = '<p class="desc">正在加载 IP 黑名单…</p>';
    return;
  }
  if (!items.length) {
    const emptyTip = (ipBlacklistState.q || ipBlacklistState.status !== 'all')
      ? '没有匹配当前搜索或筛选条件的黑名单规则。'
      : '当前尚无 IP 黑名单规则。';
    box.innerHTML = `<p class="desc">${esc(emptyTip)}</p>`;
    return;
  }

  const rowsHtml = items.map(item => {
    const target = String(item.target || '');
    const isCidr = !!item.is_cidr;
    const isActive = item.active !== undefined
      ? !!item.active
      : (!(Number(item.expires_at) > 0) || Number(item.expires_at) * 1000 > Date.now());
    const typePill = isCidr
      ? '<span class="pill pill-sm pill-blue">CIDR 网段</span>'
      : '<span class="pill pill-sm pill-dim">单 IP</span>';
    const statusPill = isActive
      ? '<span class="pill pill-sm pill-err">生效中</span>'
      : '<span class="pill pill-sm pill-dim">已过期</span>';
    const expText = Number(item.expires_at) > 0 ? ipBlockFormatTime(item.expires_at) : '永久';
    const hitCount = Number(item.hit_count) || 0;
    const lastHitText = Number(item.last_hit_at) > 0 ? ipBlockFormatTime(item.last_hit_at) : '暂无命中';
    const noteText = String(item.note || '').trim();
    const createdText = Number(item.created_at) > 0 ? ipBlockFormatTime(item.created_at) : '-';
    return `<tr>
      <td class="nowrap">
        <div class="inline-controls-tight">
          <code class="font-mono">${esc(target)}</code>
          <button type="button" class="btn ghost btn-xs" data-ipblock-copy="${esc(target)}">复制</button>
          <button type="button" class="btn ghost btn-xs" data-ipblock-trace="${esc(target)}" title="在记录追踪中检索该 IP / 网段全景">追踪 IP</button>
        </div>
      </td>
      <td class="nowrap">${typePill}</td>
      <td class="nowrap">${statusPill}</td>
      <td class="nowrap font-mono" title="创建时间：${esc(createdText)}">${esc(expText)}</td>
      <td class="nowrap">
        <div class="font-mono">${esc(hitCount.toLocaleString())} 次</div>
        <div class="desc">最近：${esc(lastHitText)}</div>
      </td>
      <td class="ipblock-note-cell">${noteText ? esc(noteText) : '<span class="desc">-</span>'}</td>
      <td class="nowrap text-right">
        <button type="button" class="btn ghost btn-row btn-tone-ok" data-ipblock-remove="${esc(target)}">解除拉黑</button>
      </td>
    </tr>`;
  }).join('');

  box.innerHTML = `<div class="table-wrap" tabindex="0" role="region" aria-label="IP 黑名单规则列表">
    <table class="stats-table ipblock-table">
      <thead>
        <tr>
          <th scope="col">目标 IP / CIDR</th>
          <th scope="col">类型</th>
          <th scope="col">状态</th>
          <th scope="col">到期时间</th>
          <th scope="col">命中统计</th>
          <th scope="col">备注</th>
          <th scope="col" class="text-right">操作</th>
        </tr>
      </thead>
      <tbody>${rowsHtml}</tbody>
    </table>
  </div>`;
}

function buildIPBlacklistQueryString() {
  const parts = [];
  if (ipBlacklistState.q) parts.push('q=' + encodeURIComponent(ipBlacklistState.q));
  if (ipBlacklistState.status && ipBlacklistState.status !== 'all') {
    parts.push('status=' + encodeURIComponent(ipBlacklistState.status));
  }
  return parts.join('&');
}

async function loadIPBlacklist() {
  ensureIPBlacklistDOM();
  renderIPBlockSelfAlert();
  if (!API.ipBlacklist || typeof API.ipBlacklist.list !== 'function') return false;
  const gen = ++ipBlacklistState.gen;
  if (ipBlacklistState.abort) {
    try { ipBlacklistState.abort.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  ipBlacklistState.abort = controller;
  ipBlacklistState.loading = true;

  const btn = $('#btnIPBlockRefresh');
  if (btn) btn.disabled = true;

  try {
    const data = await API.ipBlacklist.list(buildIPBlacklistQueryString(), controller ? controller.signal : undefined);
    if (gen !== ipBlacklistState.gen) return false;
    ipBlacklistState.items = Array.isArray(data && data.items) ? data.items : [];
    ipBlacklistState.adminIP = String((data && data.admin_ip) || '').trim();
    const s = (data && data.summary && typeof data.summary === 'object') ? data.summary : {};
    ipBlacklistState.summary = {
      total: Number(s.total) || 0,
      active: Number(s.active) || 0,
      expired: Number(s.expired) || 0,
      total_hits: Number(s.total_hits) || 0,
    };
    renderIPBlacklistSummary();
    renderIPBlacklistTable();
    return true;
  } catch (e) {
    if (e && e.name === 'AbortError') return false;
    if (gen !== ipBlacklistState.gen) return false;
    toast('加载 IP 黑名单失败: ' + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    if (ipBlacklistState.abort === controller) ipBlacklistState.abort = null;
    if (gen === ipBlacklistState.gen) {
      ipBlacklistState.loading = false;
      if (btn) btn.disabled = false;
    }
  }
}

function onIPBlockSearchInput(val) {
  ipBlacklistState.q = String(val || '').trim();
  if (typeof clearTimeout === 'function' && ipBlacklistState.searchTimer) {
    clearTimeout(ipBlacklistState.searchTimer);
    ipBlacklistState.searchTimer = null;
  }
  if (typeof setTimeout === 'function') {
    ipBlacklistState.searchTimer = setTimeout(() => {
      ipBlacklistState.searchTimer = null;
      loadIPBlacklist();
    }, 260);
  } else {
    loadIPBlacklist();
  }
}

function clearIPBlockSearch() {
  const input = $('#ipBlockSearchInput');
  if (input) input.value = '';
  ipBlacklistState.q = '';
  if (typeof clearTimeout === 'function' && ipBlacklistState.searchTimer) {
    clearTimeout(ipBlacklistState.searchTimer);
    ipBlacklistState.searchTimer = null;
  }
  loadIPBlacklist();
}

function setIPBlockStatusFilter(status) {
  const next = (status === 'active' || status === 'expired') ? status : 'all';
  ipBlacklistState.status = next;
  const sel = $('#ipBlockStatusFilter');
  if (sel) sel.value = next;
  renderIPBlacklistSummary();
  loadIPBlacklist();
}

async function submitIPBlockAddForm() {
  if (!API.ipBlacklist || typeof API.ipBlacklist.add !== 'function') {
    toast('IP 黑名单接口尚未就绪', 'err');
    return false;
  }
  const targetsEl = $('#ipBlockTargetsInput');
  const noteEl = $('#ipBlockNoteInput');
  const feedbackEl = $('#ipBlockAddFeedback');
  const btn = $('#btnIPBlockAdd');

  const targets = parseIPBlacklistTargets(targetsEl ? targetsEl.value : '');
  if (!targets.length) {
    toast('请至少输入一个目标 IP 或 CIDR 网段', 'err');
    return false;
  }
  let ttlSeconds = 0;
  try {
    ttlSeconds = resolveIPBlockTTLSeconds('#ipBlockTtlSelect', '#ipBlockCustomHours');
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }
  const note = noteEl ? String(noteEl.value || '').trim() : '';
  const payload = targets.length === 1
    ? { target: targets[0], note, ttl_seconds: ttlSeconds }
    : { targets, note, ttl_seconds: ttlSeconds };

  if (btn) btn.disabled = true;
  if (feedbackEl) feedbackEl.textContent = '正在提交…';

  try {
    const res = await API.ipBlacklist.add(payload);
    if (res && res.admin_ip) ipBlacklistState.adminIP = String(res.admin_ip).trim();
    const info = buildIPBlockResultNotice(res, targets.length);
    if (info.matchesSelf) {
      ipBlacklistState.selfAlert = '该规则覆盖你当前 IP（管理后台不受影响，但公开页面/API 将受限）'
        + (info.stopped > 0 ? `；同时已联动掐断 ${info.stopped} 个在途请求。` : '。');
      renderIPBlockSelfAlert();
    }
    toast(info.message, 'ok');
    if (targetsEl) targetsEl.value = '';
    if (noteEl) noteEl.value = '';
    if (feedbackEl) {
      feedbackEl.textContent = info.stopped > 0 ? `已联动掐断 ${info.stopped} 个在途请求` : '规则已生效';
    }
    await loadIPBlacklist();
    return true;
  } catch (e) {
    const errMsg = '添加 IP 黑名单失败: ' + ((e && e.message) || '未知错误');
    if (feedbackEl) feedbackEl.textContent = errMsg;
    toast(errMsg, 'err');
    return false;
  } finally {
    if (btn) btn.disabled = false;
  }
}

function unblockIPWithConfirm(target, onDone) {
  const cleanTarget = String(target || '').trim();
  if (!cleanTarget || !API.ipBlacklist || typeof API.ipBlacklist.remove !== 'function') return;
  const doRemove = async () => {
    try {
      await API.ipBlacklist.remove(cleanTarget);
      toast(`已解除拉黑：${cleanTarget}`, 'ok');
      if (ipBlacklistState.domMounted && $('#ipBlockTableBox')) {
        await loadIPBlacklist();
      }
      if (typeof onDone === 'function') onDone(cleanTarget);
      return true;
    } catch (e) {
      toast('解除拉黑失败: ' + ((e && e.message) || '未知错误'), 'err');
      return false;
    }
  };
  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '解除 IP 拉黑',
      message: `确认解除对「${cleanTarget}」的拉黑限制吗？解除后该来源将立即恢复访问。`,
      confirmText: '确认解除',
      danger: false,
    }, doRemove);
    return;
  }
  return doRemove();
}

// 跨页快捷拉黑弹窗（供记录追踪与 Discord 审计日志一键调用）

function ensureQuickBlockIPDialog() {
  let dlg = $('#quickBlockIPDialog');
  if (!dlg && typeof document !== 'undefined' && typeof document.createElement === 'function' && document.body && typeof document.body.appendChild === 'function') {
    dlg = document.createElement('dialog');
    dlg.id = 'quickBlockIPDialog';
    dlg.className = 'admin-dialog glass';
    if (typeof dlg.setAttribute === 'function') {
      dlg.setAttribute('aria-labelledby', 'quickBlockIPTitle');
    }
    dlg.innerHTML = `
      <form id="quickBlockIPForm" onsubmit="event.preventDefault(); submitQuickBlockIPModal();">
        <h1 id="quickBlockIPTitle" class="dialog-title">快捷拉黑来源 IP</h1>
        <p class="dialog-desc">拉黑后将立即拦截该 IP 对公开页面与代理 API 的访问，并联动掐断其在途请求；管理后台路径自动豁免防自锁。</p>
        <div class="field">
          <label for="quickBlockIPTarget">目标 IP / CIDR</label>
          <input id="quickBlockIPTarget" type="text" class="font-mono" autocomplete="off" spellcheck="false" required>
        </div>
        <div class="field">
          <label for="quickBlockIPTtlSelect">拉黑时长</label>
          <select id="quickBlockIPTtlSelect" onchange="onQuickBlockTtlSelectChange()">
            <option value="0">永久</option>
            <option value="3600">1 小时</option>
            <option value="86400" selected>24 小时</option>
            <option value="604800">7 天</option>
            <option value="2592000">30 天</option>
            <option value="custom">自定义小时数</option>
          </select>
          <div id="quickBlockIPCustomHoursWrap" class="mt-8 hidden">
            <label for="quickBlockIPCustomHours" class="sr-only">自定义有效小时数</label>
            <input id="quickBlockIPCustomHours" type="number" min="0.5" max="87600" step="0.5" placeholder="输入小时数，如 12">
          </div>
        </div>
        <div class="field m-0">
          <label for="quickBlockIPNote">备注（选填）</label>
          <input id="quickBlockIPNote" type="text" maxlength="500" autocomplete="off" placeholder="输入拉黑原因或备注…">
        </div>
        <div id="quickBlockIPError" class="err mt-8" role="alert"></div>
        <div class="dialog-actions">
          <button type="button" class="btn ghost" onclick="closeQuickBlockIPModal()">取消</button>
          <button type="submit" class="btn danger" id="quickBlockIPSubmitBtn">确认拉黑</button>
        </div>
      </form>
    `;
    document.body.appendChild(dlg);
  }
  if (dlg && !ipBlacklistState.quickModalBound && typeof dlg.addEventListener === 'function') {
    ipBlacklistState.quickModalBound = true;
    dlg.addEventListener('close', () => {
      ipBlacklistState.quickModalOnDone = null;
    });
  }
  return dlg;
}

function openQuickBlockIPModal(ip, defaultNote, onDone) {
  const cleanIP = String(ip || '').trim();
  if (!cleanIP) {
    toast('未获取到有效的来源 IP', 'err');
    return false;
  }
  const dlg = ensureQuickBlockIPDialog();
  ipBlacklistState.quickModalOnDone = typeof onDone === 'function' ? onDone : null;

  const targetEl = $('#quickBlockIPTarget');
  const ttlEl = $('#quickBlockIPTtlSelect');
  const customHoursEl = $('#quickBlockIPCustomHours');
  const customWrapEl = $('#quickBlockIPCustomHoursWrap');
  const noteEl = $('#quickBlockIPNote');
  const errEl = $('#quickBlockIPError');

  if (targetEl) targetEl.value = cleanIP;
  if (ttlEl) ttlEl.value = '86400';
  if (customHoursEl) customHoursEl.value = '';
  if (customWrapEl && customWrapEl.classList) customWrapEl.classList.add('hidden');
  if (noteEl) noteEl.value = String(defaultNote || '').trim();
  if (errEl) errEl.textContent = '';

  if (dlg) {
    if (typeof dlg.showModal === 'function') {
      if (!dlg.open) dlg.showModal();
    } else if (dlg.classList) {
      dlg.classList.remove('hidden');
    }
    return true;
  }
  return false;
}

function closeQuickBlockIPModal() {
  const dlg = $('#quickBlockIPDialog');
  ipBlacklistState.quickModalOnDone = null;
  if (!dlg) return;
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else if (dlg.classList) {
    dlg.classList.add('hidden');
  }
}

async function submitQuickBlockIPModal() {
  if (!API.ipBlacklist || typeof API.ipBlacklist.add !== 'function') {
    toast('IP 黑名单接口尚未就绪', 'err');
    return false;
  }
  const targetEl = $('#quickBlockIPTarget');
  const noteEl = $('#quickBlockIPNote');
  const errEl = $('#quickBlockIPError');
  const submitBtn = $('#quickBlockIPSubmitBtn');

  const target = targetEl ? String(targetEl.value || '').trim() : '';
  if (!target) {
    if (errEl) errEl.textContent = '请输入目标 IP 或 CIDR 网段';
    return false;
  }
  let ttlSeconds = 0;
  try {
    ttlSeconds = resolveIPBlockTTLSeconds('#quickBlockIPTtlSelect', '#quickBlockIPCustomHours');
  } catch (e) {
    if (errEl) errEl.textContent = e.message;
    return false;
  }
  const note = noteEl ? String(noteEl.value || '').trim() : '';
  if (errEl) errEl.textContent = '';
  if (submitBtn) submitBtn.disabled = true;

  const doneCb = ipBlacklistState.quickModalOnDone;
  try {
    const res = await API.ipBlacklist.add({ target, note, ttl_seconds: ttlSeconds });
    if (res && res.admin_ip) ipBlacklistState.adminIP = String(res.admin_ip).trim();
    const info = buildIPBlockResultNotice(res, 1);
    if (info.matchesSelf) {
      ipBlacklistState.selfAlert = '该规则覆盖你当前 IP（管理后台不受影响，但公开页面/API 将受限）'
        + (info.stopped > 0 ? `；同时已联动掐断 ${info.stopped} 个在途请求。` : '。');
      renderIPBlockSelfAlert();
    }
    toast(info.message, 'ok');
    closeQuickBlockIPModal();
    if (ipBlacklistState.domMounted && $('#ipBlockTableBox')) {
      loadIPBlacklist();
    }
    if (typeof doneCb === 'function') doneCb(res);
    return true;
  } catch (e) {
    const msg = (e && e.message) || '未知错误';
    if (errEl) errEl.textContent = '拉黑失败: ' + msg;
    toast('拉黑失败: ' + msg, 'err');
    return false;
  } finally {
    if (submitBtn) submitBtn.disabled = false;
  }
}
