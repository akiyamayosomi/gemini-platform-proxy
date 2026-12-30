// 门外拦截记录：未鉴权及网关层拦截事件分类检索、折叠计数、清空与 IP 拉黑联动

const GATEWAY_BLOCK_CATEGORIES = [
  { key: 'auth', label: '鉴权失败', pillCls: 'pill-gold', tone: 'tone-gold' },
  { key: 'discord', label: 'Discord 拦截', pillCls: 'pill-blue', tone: '' },
  { key: 'ip_blacklist', label: 'IP 黑名单', pillCls: 'pill-err', tone: 'tone-err' },
  { key: 'probe', label: '探测拦截', pillCls: 'pill-err', tone: 'tone-err' },
  { key: 'rate_limit', label: '全局并发', pillCls: 'pill-gold', tone: 'tone-gold' },
  { key: 'noise', label: '噪音（404/405）', pillCls: 'pill-dim', tone: '' },
];

const GATEWAY_BLOCK_CAT_MAP = Object.fromEntries(GATEWAY_BLOCK_CATEGORIES.map(c => [c.key, c]));

const gatewayBlocksState = {
  loading: false,
  items: [],
  total: 0,
  counts: {
    auth: 0,
    discord: 0,
    ip_blacklist: 0,
    probe: 0,
    rate_limit: 0,
    noise: 0,
  },
  category: '',
  includeNoise: false,
  ip: '',
  q: '',
  limit: 50,
  offset: 0,
  gen: 0,
  abort: null,
  searchTimer: null,
  domMounted: false,
};

function gbFormatTime(sec) {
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

function gbCategoryMeta(cat) {
  const key = String(cat || '').trim().toLowerCase();
  return GATEWAY_BLOCK_CAT_MAP[key] || { key, label: key || '未知', pillCls: 'pill-dim', tone: '' };
}

function gbHighValueTotal(counts) {
  const c = counts || {};
  return (Number(c.auth) || 0)
    + (Number(c.discord) || 0)
    + (Number(c.ip_blacklist) || 0)
    + (Number(c.probe) || 0)
    + (Number(c.rate_limit) || 0);
}

function ensureGatewayBlocksDOM() {
  const panel = $('#diagTabBlocks');
  if (!panel) return false;
  if (gatewayBlocksState.domMounted && panel.dataset && panel.dataset.mounted === '1' && $('#gbTableBox')) {
    return true;
  }
  gatewayBlocksState.domMounted = true;
  if (panel.dataset) panel.dataset.mounted = '1';

  panel.innerHTML = `
    <div class="card glass mb-14px">
      <div class="gb-head-bar">
        <div>
          <h3 class="section-subtitle m-0">门外拦截记录</h3>
          <div class="desc mt-4px">独立记录未鉴权或门外网关层拦截事件（不计入用量与状态页成功率）；同 IP、分类、错误码与路径在 60 秒内折叠合并计数，不落库原始密钥与请求体。</div>
        </div>
        <div class="inline-controls-tight flex-wrap">
          <button type="button" class="btn ghost btn-compact" id="btnGbRefresh" onclick="loadGatewayBlocks()">手动刷新</button>
          <button type="button" class="btn danger btn-compact hidden" id="btnGbClearCategory" onclick="clearGatewayBlocksCurrentCategory()">清空当前分类</button>
          <button type="button" class="btn danger btn-compact" id="btnGbClearAll" onclick="clearGatewayBlocks('')">清空全部</button>
        </div>
      </div>

      <div class="gb-chips-row mt-12">
        <div id="gbCategoryChips" class="da-summary-pills m-0" role="group" aria-label="按拦截分类筛选"></div>
        <label class="models-inline-check gb-noise-toggle" for="gbIncludeNoiseCheck">
          <input type="checkbox" id="gbIncludeNoiseCheck" onchange="toggleGatewayBlocksIncludeNoise(this.checked)">
          <span>显示噪音（404/405）</span>
          <strong id="gbNoiseCountBadge" class="font-mono">0</strong>
        </label>
      </div>
    </div>

    <div class="card glass">
      <div class="gb-filter-bar mb-12">
        <div class="gb-filter-input">
          <label for="gbFilterIP" class="sr-only">按来源 IP 过滤</label>
          <input id="gbFilterIP" type="search" class="font-mono" autocomplete="off" spellcheck="false" placeholder="按来源 IP 过滤…" oninput="onGatewayBlocksFilterInput()">
        </div>
        <div class="gb-filter-input gb-filter-keyword">
          <label for="gbFilterKeyword" class="sr-only">按路径、错误码或摘要过滤</label>
          <input id="gbFilterKeyword" type="search" autocomplete="off" spellcheck="false" placeholder="按路径 / 错误码 / 摘要搜索…" oninput="onGatewayBlocksFilterInput()">
        </div>
        <div class="inline-controls-tight">
          <button type="button" class="btn ghost btn-compact" onclick="applyGatewayBlocksFilters()">筛选</button>
          <button type="button" class="btn ghost btn-compact" onclick="resetGatewayBlocksFilters()">重置</button>
        </div>
      </div>

      <div id="gbTableBox"><p class="desc">正在加载门外拦截记录…</p></div>

      <div id="gbPaginationBar" class="pagination-bar mt-12">
        <div id="gbPaginationInfo" class="desc">共 0 条</div>
        <div class="flex-gap-11 align-center flex-wrap">
          <label for="gbLimitSelect" class="desc nowrap m-0">每页</label>
          <select id="gbLimitSelect" class="w-auto m-0" onchange="changeGatewayBlocksLimit(this.value)">
            <option value="20">20</option>
            <option value="50" selected>50</option>
            <option value="100">100</option>
          </select>
          <button type="button" class="btn ghost btn-compact" id="btnGbPageFirst" onclick="goGatewayBlocksPage(1)" disabled>首页</button>
          <button type="button" class="btn ghost btn-compact" id="btnGbPagePrev" onclick="goGatewayBlocksPage(gbCurrentPage() - 1)" disabled>上一页</button>
          <span id="gbPageNum" class="page-num-badge">1 / 1</span>
          <button type="button" class="btn ghost btn-compact" id="btnGbPageNext" onclick="goGatewayBlocksPage(gbCurrentPage() + 1)" disabled>下一页</button>
          <button type="button" class="btn ghost btn-compact" id="btnGbPageLast" onclick="goGatewayBlocksPage(gbTotalPages())" disabled>末页</button>
        </div>
      </div>
    </div>
  `;

  for (const sel of ['#gbFilterIP', '#gbFilterKeyword']) {
    const inp = $(sel);
    if (inp && typeof inp.addEventListener === 'function') {
      inp.addEventListener('keydown', (e) => {
        if (e && e.key === 'Enter' && !e.isComposing) {
          if (typeof e.preventDefault === 'function') e.preventDefault();
          applyGatewayBlocksFilters();
        }
      });
    }
  }

  if (typeof panel.addEventListener === 'function') {
    panel.addEventListener('click', (e) => {
      const t = e && e.target;
      if (!t || typeof t.closest !== 'function') return;
      const chipBtn = t.closest('button[data-gb-cat]');
      if (chipBtn && chipBtn.dataset) {
        setGatewayBlocksCategory(chipBtn.dataset.gbCat || '');
        return;
      }
      const copyBtn = t.closest('button[data-gb-copy]');
      if (copyBtn && copyBtn.dataset) {
        const text = copyBtn.dataset.gbCopy;
        if (text && typeof copyText === 'function') copyText(text, copyBtn);
        return;
      }
      const traceIpBtn = t.closest('button[data-gb-trace-ip]');
      if (traceIpBtn && traceIpBtn.dataset) {
        const ip = traceIpBtn.dataset.gbTraceIp;
        if (ip && typeof openTraceQuery === 'function') {
          openTraceQuery({ q: ip, mode: 'ip' });
        }
        return;
      }
      const blockBtn = t.closest('button[data-gb-block-ip]');
      if (blockBtn && blockBtn.dataset) {
        const ip = blockBtn.dataset.gbBlockIp;
        const note = blockBtn.dataset.gbBlockNote || '';
        if (ip && typeof openQuickBlockIPModal === 'function') {
          openQuickBlockIPModal(ip, note, () => loadGatewayBlocks());
        }
        return;
      }
      const unblockBtn = t.closest('button[data-gb-unblock-ip]');
      if (unblockBtn && unblockBtn.dataset) {
        const ip = unblockBtn.dataset.gbUnblockIp;
        if (ip) gbUnblockIP(ip);
      }
    });
  }

  return true;
}

function gbCurrentPage() {
  const limit = Math.max(1, Number(gatewayBlocksState.limit) || 50);
  return Math.floor((Number(gatewayBlocksState.offset) || 0) / limit) + 1;
}

function gbTotalPages() {
  const limit = Math.max(1, Number(gatewayBlocksState.limit) || 50);
  return Math.max(1, Math.ceil((Number(gatewayBlocksState.total) || 0) / limit));
}

function gbUnblockIP(targetIp) {
  const cleanIp = String(targetIp || '').trim();
  if (!cleanIp) return;
  if (typeof unblockIPWithConfirm === 'function') {
    unblockIPWithConfirm(cleanIp, () => loadGatewayBlocks());
    return;
  }
  if (!API.ipBlacklist || typeof API.ipBlacklist.remove !== 'function') {
    toast('IP 黑名单接口尚未就绪', 'err');
    return;
  }
  const doRemove = async () => {
    try {
      await API.ipBlacklist.remove(cleanIp);
      toast(`已解除拉黑：${cleanIp}`, 'ok');
      loadGatewayBlocks();
    } catch (e) {
      toast('解除拉黑失败: ' + ((e && e.message) || '未知错误'), 'err');
    }
  };
  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '解除 IP 拉黑',
      message: `确认解除对「${cleanIp}」的拉黑限制吗？`,
      confirmText: '确认解除',
      danger: false,
    }, doRemove);
    return;
  }
  doRemove();
}

function renderGatewayBlocksSummary() {
  const box = $('#gbCategoryChips');
  const counts = gatewayBlocksState.counts || {};
  const highValueSum = gbHighValueTotal(counts);
  const noiseCount = Number(counts.noise) || 0;
  const curCat = gatewayBlocksState.category || '';

  const noiseBadge = $('#gbNoiseCountBadge');
  if (noiseBadge) noiseBadge.textContent = noiseCount.toLocaleString();
  const noiseChk = $('#gbIncludeNoiseCheck');
  if (noiseChk) noiseChk.checked = !!gatewayBlocksState.includeNoise;

  const clearCatBtn = $('#btnGbClearCategory');
  if (clearCatBtn) {
    if (curCat) {
      const meta = gbCategoryMeta(curCat);
      clearCatBtn.textContent = `清空${meta.label}`;
      if (clearCatBtn.classList) clearCatBtn.classList.remove('hidden');
    } else if (clearCatBtn.classList) {
      clearCatBtn.classList.add('hidden');
    }
  }

  if (!box) return;
  const allLabel = gatewayBlocksState.includeNoise ? '全部（含噪音）' : '全部高价值';
  const allVal = gatewayBlocksState.includeNoise ? (highValueSum + noiseCount) : highValueSum;
  const pills = [
    { key: '', label: allLabel, val: allVal, tone: '' },
    ...GATEWAY_BLOCK_CATEGORIES
      .filter(c => c.key !== 'noise' || gatewayBlocksState.includeNoise)
      .map(c => ({ key: c.key, label: c.label, val: Number(counts[c.key]) || 0, tone: c.tone })),
  ];

  box.innerHTML = pills.map(p => {
    const active = curCat === p.key;
    return `<button type="button" class="da-summary-pill ${esc(p.tone)} ${active ? 'active' : ''}" data-gb-cat="${esc(p.key)}" aria-pressed="${active ? 'true' : 'false'}"><span>${esc(p.label)}</span><strong>${esc(p.val.toLocaleString())}</strong></button>`;
  }).join('');
}

function renderGatewayBlocksTable() {
  const box = $('#gbTableBox');
  const pagInfo = $('#gbPaginationInfo');
  const pagNum = $('#gbPageNum');
  const items = Array.isArray(gatewayBlocksState.items) ? gatewayBlocksState.items : [];
  const total = Number(gatewayBlocksState.total) || 0;
  const curPageNum = gbCurrentPage();
  const totalPages = gbTotalPages();

  if (box) {
    if (gatewayBlocksState.loading && !items.length) {
      box.innerHTML = '<p class="desc">正在加载门外拦截记录…</p>';
    } else if (!items.length) {
      const hasFilter = !!(gatewayBlocksState.category || gatewayBlocksState.ip || gatewayBlocksState.q);
      const emptyTip = hasFilter
        ? '没有匹配当前筛选条件的门外拦截记录。'
        : (gatewayBlocksState.includeNoise ? '当前暂无门外拦截记录。' : '当前暂无高价值门外拦截记录（可勾选「显示噪音（404/405）」查看常规 404/405 记录）。');
      box.innerHTML = `<p class="desc">${esc(emptyTip)}</p>`;
    } else {
      const rowsHtml = items.map(ev => {
        const meta = gbCategoryMeta(ev.category);
        const lastTs = Number(ev.last_ts) || Number(ev.ts) || 0;
        const firstTs = Number(ev.ts) || lastTs;
        const hits = Math.max(1, Number(ev.hit_count) || 1);
        const timeTip = hits > 1 && firstTs !== lastTs
          ? `首次命中：${gbFormatTime(firstTs)}\n最近命中：${gbFormatTime(lastTs)}`
          : `命中时间：${gbFormatTime(lastTs)}`;
        const statusCode = Number(ev.status_code) || 0;
        const statusCls = statusCode === 403 || statusCode === 429 ? 'pill-err' : (statusCode === 401 ? 'pill-gold' : 'pill-dim');
        const errCode = String(ev.error_code || '').trim();
        const method = String(ev.method || '-').toUpperCase();
        const reqPath = String(ev.path || '-');
        const ip = String(ev.client_ip || '').trim();
        const blocked = !!ev.ip_blocked;
        const blockNote = `门外拦截：${meta.label}${errCode ? ' (' + errCode + ')' : ''}`;

        let ipCellHtml = '<span class="desc">-</span>';
        if (ip) {
          const opBtn = blocked
            ? `<span class="pill pill-sm pill-err">已拉黑</span><button type="button" class="btn ghost btn-xs btn-tone-ok" data-gb-unblock-ip="${esc(ip)}">解封</button>`
            : `<button type="button" class="btn danger btn-xs" data-gb-block-ip="${esc(ip)}" data-gb-block-note="${esc(blockNote)}">拉黑</button>`;
          ipCellHtml = `<div class="inline-controls-tight gb-ip-cell">
            <code class="font-mono">${esc(ip)}</code>
            <button type="button" class="btn ghost btn-xs" data-gb-copy="${esc(ip)}">复制</button>
            <button type="button" class="btn ghost btn-xs" data-gb-trace-ip="${esc(ip)}" title="在记录追踪中检索该 IP 全景">追踪 IP</button>
            ${opBtn}
          </div>`;
        }

        const hitHtml = hits > 1
          ? `<span class="pill pill-sm pill-gold font-mono" title="60 秒同源折叠累计命中 ${esc(hits)} 次">×${esc(hits.toLocaleString())}</span>`
          : '<span class="desc font-mono">1</span>';

        const summaryText = String(ev.summary || '').trim();
        return `<tr>
          <td class="nowrap font-mono" title="${esc(timeTip)}">
            <div>${esc(gbFormatTime(lastTs))}</div>
            ${hits > 1 && firstTs !== lastTs ? `<div class="desc">首次 ${esc(gbFormatTime(firstTs).slice(11))}</div>` : ''}
          </td>
          <td class="nowrap"><span class="pill pill-sm ${esc(meta.pillCls)}">${esc(meta.label)}</span></td>
          <td class="nowrap">
            <span class="pill pill-sm ${esc(statusCls)} font-mono">${esc(statusCode || '-')}</span>
            ${errCode ? `<div class="mt-4px"><code class="font-mono">${esc(errCode)}</code></div>` : ''}
          </td>
          <td class="gb-path-cell">
            <span class="pill pill-sm pill-dim font-mono">${esc(method)}</span>
            <code class="font-mono gb-path-code" title="${esc(reqPath)}">${esc(reqPath)}</code>
          </td>
          <td class="nowrap">${ipCellHtml}</td>
          <td class="nowrap">${hitHtml}</td>
          <td class="gb-summary-cell">${summaryText ? esc(summaryText) : '<span class="desc">-</span>'}</td>
        </tr>`;
      }).join('');

      box.innerHTML = `<div class="table-wrap" tabindex="0" role="region" aria-label="门外拦截记录列表">
        <table class="stats-table gb-table">
          <thead>
            <tr>
              <th scope="col">最近命中时间</th>
              <th scope="col">分类</th>
              <th scope="col">状态码 / 错误码</th>
              <th scope="col">方法与路径</th>
              <th scope="col">来源 IP</th>
              <th scope="col">命中次数</th>
              <th scope="col">脱敏摘要</th>
            </tr>
          </thead>
          <tbody>${rowsHtml}</tbody>
        </table>
      </div>`;
    }
  }

  if (pagInfo) pagInfo.textContent = `共 ${total} 条，当前第 ${curPageNum} / ${totalPages} 页`;
  if (pagNum) pagNum.textContent = `${curPageNum} / ${totalPages}`;
  const setDisabled = (sel, flag) => { const el = $(sel); if (el) el.disabled = !!flag; };
  setDisabled('#btnGbPageFirst', curPageNum <= 1);
  setDisabled('#btnGbPagePrev', curPageNum <= 1);
  setDisabled('#btnGbPageNext', curPageNum >= totalPages);
  setDisabled('#btnGbPageLast', curPageNum >= totalPages);
}

async function loadGatewayBlocks() {
  ensureGatewayBlocksDOM();
  renderGatewayBlocksSummary();
  if (!API.gatewayBlocks || typeof API.gatewayBlocks.list !== 'function') {
    toast('拦截记录接口尚未就绪', 'err');
    return false;
  }

  const gen = ++gatewayBlocksState.gen;
  if (gatewayBlocksState.abort) {
    try { gatewayBlocksState.abort.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  gatewayBlocksState.abort = controller;
  gatewayBlocksState.loading = true;

  const btn = $('#btnGbRefresh');
  if (btn) btn.disabled = true;

  const params = {
    category: gatewayBlocksState.category,
    include_noise: gatewayBlocksState.includeNoise || gatewayBlocksState.category === 'noise',
    ip: gatewayBlocksState.ip,
    q: gatewayBlocksState.q,
    limit: gatewayBlocksState.limit,
    offset: gatewayBlocksState.offset,
  };

  try {
    const res = await API.gatewayBlocks.list(params, controller ? controller.signal : undefined);
    if (gen !== gatewayBlocksState.gen) return false;
    gatewayBlocksState.items = Array.isArray(res && res.items) ? res.items : [];
    gatewayBlocksState.total = Number(res && res.total) || 0;
    const rawCounts = (res && res.counts && typeof res.counts === 'object') ? res.counts : {};
    gatewayBlocksState.counts = {
      auth: Number(rawCounts.auth) || 0,
      discord: Number(rawCounts.discord) || 0,
      ip_blacklist: Number(rawCounts.ip_blacklist) || 0,
      probe: Number(rawCounts.probe) || 0,
      rate_limit: Number(rawCounts.rate_limit) || 0,
      noise: Number(rawCounts.noise) || 0,
    };
    renderGatewayBlocksSummary();
    renderGatewayBlocksTable();
    return true;
  } catch (e) {
    if (e && e.name === 'AbortError') return false;
    if (gen !== gatewayBlocksState.gen) return false;
    toast('加载拦截记录失败: ' + ((e && e.message) || '未知错误'), 'err');
    renderGatewayBlocksTable();
    return false;
  } finally {
    if (gatewayBlocksState.abort === controller) gatewayBlocksState.abort = null;
    if (gen === gatewayBlocksState.gen) {
      gatewayBlocksState.loading = false;
      if (btn) btn.disabled = false;
    }
  }
}

function setGatewayBlocksCategory(category) {
  const clean = String(category || '').trim().toLowerCase();
  const valid = clean === '' || Object.prototype.hasOwnProperty.call(GATEWAY_BLOCK_CAT_MAP, clean);
  gatewayBlocksState.category = valid ? clean : '';
  if (gatewayBlocksState.category === 'noise') {
    gatewayBlocksState.includeNoise = true;
  }
  gatewayBlocksState.offset = 0;
  renderGatewayBlocksSummary();
  loadGatewayBlocks();
}

function toggleGatewayBlocksIncludeNoise(checked) {
  gatewayBlocksState.includeNoise = !!checked;
  if (!gatewayBlocksState.includeNoise && gatewayBlocksState.category === 'noise') {
    gatewayBlocksState.category = '';
  }
  gatewayBlocksState.offset = 0;
  renderGatewayBlocksSummary();
  loadGatewayBlocks();
}

function onGatewayBlocksFilterInput() {
  if (typeof clearTimeout === 'function' && gatewayBlocksState.searchTimer) {
    clearTimeout(gatewayBlocksState.searchTimer);
    gatewayBlocksState.searchTimer = null;
  }
  if (typeof setTimeout === 'function') {
    gatewayBlocksState.searchTimer = setTimeout(() => {
      gatewayBlocksState.searchTimer = null;
      applyGatewayBlocksFilters();
    }, 280);
  } else {
    applyGatewayBlocksFilters();
  }
}

function applyGatewayBlocksFilters() {
  if (typeof clearTimeout === 'function' && gatewayBlocksState.searchTimer) {
    clearTimeout(gatewayBlocksState.searchTimer);
    gatewayBlocksState.searchTimer = null;
  }
  const ipEl = $('#gbFilterIP');
  const qEl = $('#gbFilterKeyword');
  gatewayBlocksState.ip = ipEl ? String(ipEl.value || '').trim() : '';
  gatewayBlocksState.q = qEl ? String(qEl.value || '').trim() : '';
  gatewayBlocksState.offset = 0;
  loadGatewayBlocks();
}

function resetGatewayBlocksFilters() {
  if (typeof clearTimeout === 'function' && gatewayBlocksState.searchTimer) {
    clearTimeout(gatewayBlocksState.searchTimer);
    gatewayBlocksState.searchTimer = null;
  }
  const ipEl = $('#gbFilterIP');
  const qEl = $('#gbFilterKeyword');
  if (ipEl) ipEl.value = '';
  if (qEl) qEl.value = '';
  gatewayBlocksState.ip = '';
  gatewayBlocksState.q = '';
  gatewayBlocksState.category = '';
  gatewayBlocksState.offset = 0;
  renderGatewayBlocksSummary();
  loadGatewayBlocks();
}

function changeGatewayBlocksLimit(rawLimit) {
  const n = Math.floor(Number(rawLimit) || 50);
  gatewayBlocksState.limit = [20, 50, 100].includes(n) ? n : 50;
  gatewayBlocksState.offset = 0;
  loadGatewayBlocks();
}

function goGatewayBlocksPage(page) {
  const totalPages = gbTotalPages();
  const clamped = Math.min(Math.max(1, Math.floor(Number(page) || 1)), totalPages);
  const nextOffset = (clamped - 1) * (gatewayBlocksState.limit || 50);
  if (nextOffset === gatewayBlocksState.offset) return;
  gatewayBlocksState.offset = nextOffset;
  loadGatewayBlocks();
}

function clearGatewayBlocksCurrentCategory() {
  return clearGatewayBlocks(gatewayBlocksState.category || '');
}

function clearGatewayBlocks(category) {
  if (!API.gatewayBlocks || typeof API.gatewayBlocks.clear !== 'function') {
    toast('拦截记录接口尚未就绪', 'err');
    return;
  }
  const cleanCat = String(category || '').trim().toLowerCase();
  const meta = cleanCat ? gbCategoryMeta(cleanCat) : null;
  const title = meta ? `清空「${meta.label}」拦截记录` : '清空全部门外拦截记录';
  const message = meta
    ? `确认清空全部「${meta.label}」分类的门外拦截记录吗？此操作不会影响 IP 黑名单规则与请求用量统计。`
    : '确认清空所有分类（含噪音）的门外拦截记录吗？此操作不会影响 IP 黑名单规则与请求用量统计。';

  const doClear = async () => {
    try {
      const res = await API.gatewayBlocks.clear(cleanCat);
      const deleted = Number(res && res.deleted) || 0;
      toast(meta ? `已清空「${meta.label}」拦截记录（共 ${deleted} 条）` : `已清空全部门外拦截记录（共 ${deleted} 条）`, 'ok');
      gatewayBlocksState.offset = 0;
      await loadGatewayBlocks();
      return true;
    } catch (e) {
      toast('清空拦截记录失败: ' + ((e && e.message) || '未知错误'), 'err');
      return false;
    }
  };

  if (typeof showConfirm === 'function') {
    showConfirm({
      title,
      message,
      confirmText: '确认清空',
      danger: true,
    }, doClear);
    return;
  }
  return doClear();
}
