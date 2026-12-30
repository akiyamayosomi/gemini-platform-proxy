// 运行总览：服务状态、在途请求监控与用量统计

let ovCurrentTab = 'monitor';
let ovLive = true;
let ovMonitorTimer = null;
let ovLivePromise = null;
let ovLiveController = null;
let ovGeneration = 0;
let ovRefreshAgain = false;
let ovForceResources = true;
let ovResourceAt = 0;
let ovInstance = null;
let ovRunRevision = null;
let ovHistoryDue = 0;
let ovHistoryPromise = null;
let ovHistoryController = null;
let ovHistoryKey = '';
let ovHistoryRequestSequence = 0;
let ovHistorySequence = 0;
let ovResetting = false;
const ovPollInterval = 1000;
let histPage = 1;
let histLimit = 20;
let ovHistoryRows = [];
let ovLastResources = null;
let ovLastPublic = null;
let ovLastViewers = 0;

// 统计分析视图状态（默认近 30 天）
let analyticsDays = 30;
let analyticsData = null;
let byNodeSort = { key: 'requests', desc: true };
let byNodePage = 1;
let byNodeLimit = 20;
let anaHideLocked = false;
let anaHideDisabled = false;
let ovNodeRows = [];

function trafficOriginBadge(r) {
  if (r && r.personal_direct === true) {
    return '<span class="pill pill-sm pill-blue" title="个人服务请求，不在公开状态页展示">个人服务</span>';
  }
  return '<span class="pill pill-sm pill-gold" title="公共服务请求">公共服务</span>';
}

function moneyCell(value, symbol = '$') {
  if (typeof renderCurrencyHtml === 'function') {
    return renderCurrencyHtml(value, symbol);
  }
  if (value == null || value === '' || !Number.isFinite(Number(value))) return '-';
  const n = Number(value);
  const abs = Math.abs(n);
  const sign = n < 0 ? '-' : '';
  const full = sign + symbol + (abs > 0 && abs < 0.000001 ? abs.toPrecision(3) : abs.toFixed(6));
  const disp = abs >= 100
    ? sign + symbol + abs.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    : sign + symbol + abs.toFixed(4).replace(/0+$/, '').replace(/\.$/, '.00');
  return `<span class="money-val" title="${esc(full)}">${esc(disp)}</span>`;
}

function respNodeLabel(name) {
  return name ? String(name).replace(/^(.*)（Express）$/, '[Express] $1') : '-';
}

function shortNodeAddr(uri) {
  if (!uri) return '';
  try {
    if (uri.startsWith('vmess://')) {
      const b64 = uri.slice(8).split(/[?#]/)[0];
      const b = atob(b64.replace(/-/g, '+').replace(/_/g, '/'));
      const info = JSON.parse(b);
      return (info.add || '') + (info.port ? ':' + info.port : '');
    }
    const u = new URL(uri);
    return u.hostname + (u.port ? ':' + u.port : '');
  } catch (_) {
    return '';
  }
}

function recordTokenCell(r, key) {
  return r.channel === 'express' && r.usage_source !== 'upstream' ? '-' : fmtNum(r[key]);
}

function usageCountCell(r, key) {
  return r.usage_source === 'upstream' ? fmtNum(r[key] || 0) : '-';
}

function historyJSONCell(value) {
  if (!value) return '-';
  let text;
  try { text = JSON.stringify(JSON.parse(value), null, 2); } catch (_) { return '-'; }
  return `<details><summary>查看</summary><pre class="json-preview-pre">${esc(text)}</pre></details>`;
}

function formatOverviewDateTime(sec) {
  if (typeof formatAppDateTime === 'function') return formatAppDateTime(sec);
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
  const map = Object.fromEntries(parts.map(p => [p.type, p.value]));
  const hr = map.hour === '24' ? '00' : map.hour;
  return `${map.year}-${map.month}-${map.day} ${hr}:${map.minute}:${map.second}`;
}

function formatOverviewClock(sec) {
  if (typeof formatAppTime === 'function') return formatAppTime(sec);
  const full = formatOverviewDateTime(sec);
  return full === '-' ? '-' : full.slice(11);
}

function resolveHistoryStartedAt(r) {
  const explicit = Number(r && r.started_at);
  if (Number.isFinite(explicit) && explicit > 0) return explicit;
  const ts = Number(r && r.ts);
  if (!Number.isFinite(ts) || ts <= 0) return 0;
  const elapsedSec = Math.round((Number(r && r.total_ms) || 0) / 1000);
  const derived = Math.max(0, ts - Math.max(0, elapsedSec));
  return derived <= ts ? derived : ts;
}

function clientIPCell(ip) {
  const cleanIp = String(ip || '').trim();
  if (!cleanIp) return '<span class="desc">-</span>';
  return `<button type="button" class="ov-ip-copy font-mono nowrap" data-copy-ip="${esc(cleanIp)}" title="点击复制来源 IP：${esc(cleanIp)}" onclick="if (typeof copyText === 'function') copyText(this.dataset.copyIp, this)">${esc(cleanIp)}</button>`;
}

function overviewUserCell(r) {
  const useId = String((r && r.useid) || '').trim();
  const apiKeyName = String((r && r.api_key_name) || '').trim();
  const rawId = useId || apiKeyName;
  const projNick = String((r && r.project_nickname) || '').trim();
  const dcDisplay = String((r && (r.discord_display_name || r.discord_username)) || '').trim();

  const titleParts = [];
  if (projNick) titleParts.push('项目昵称：' + projNick);
  if (dcDisplay) titleParts.push('Discord：' + dcDisplay);
  if (rawId) titleParts.push('标识：' + rawId);
  const fullTitle = titleParts.join(' | ') || '-';

  const makeTraceBtn = (labelHtml, queryVal, mode, cls, tip) => (
    `<button type="button" class="ov-user-trace-btn ${cls || ''}" data-trace-id-q="${esc(queryVal)}" data-trace-id-mode="${esc(mode)}" title="${esc(tip)}" onclick="if (typeof openIdentityTraceQuery === 'function') openIdentityTraceQuery(this.dataset.traceIdQ, this.dataset.traceIdMode)">${labelHtml}</button>`
  );

  if (!projNick && !dcDisplay) {
    if (useId) {
      return `<div class="ov-user-cell" title="${esc(fullTitle)}"><div class="ov-user-primary font-mono">${makeTraceBtn(esc(useId), useId, 'project_id', 'font-mono', '在记录追踪中检索项目 ' + useId)}</div></div>`;
    }
    return `<div class="ov-user-cell" title="${esc(fullTitle)}"><div class="ov-user-primary font-mono">${esc(rawId || '-')}</div></div>`;
  }

  let primaryHtml = '';
  const metaParts = [];
  if (projNick) {
    primaryHtml = `<div class="ov-user-primary">${makeTraceBtn(esc(projNick), projNick, 'nickname', '', '在记录追踪中检索昵称 ' + projNick)}</div>`;
    if (dcDisplay) {
      metaParts.push(makeTraceBtn(`<span class="ov-user-dc-tag">DC: ${esc(dcDisplay)}</span>`, dcDisplay, 'nickname', '', '在记录追踪中检索用户 ' + dcDisplay));
    }
    if (rawId && rawId !== projNick) {
      metaParts.push(useId
        ? makeTraceBtn(`<span class="ov-user-raw font-mono">${esc(rawId)}</span>`, useId, 'project_id', '', '在记录追踪中检索项目 ' + useId)
        : `<span class="ov-user-raw font-mono">${esc(rawId)}</span>`);
    }
  } else {
    primaryHtml = `<div class="ov-user-primary">${makeTraceBtn(`<span class="ov-user-dc-tag">DC: ${esc(dcDisplay)}</span>`, dcDisplay, 'nickname', '', '在记录追踪中检索用户 ' + dcDisplay)}</div>`;
    if (rawId && rawId !== dcDisplay) {
      metaParts.push(useId
        ? makeTraceBtn(`<span class="ov-user-raw font-mono">${esc(rawId)}</span>`, useId, 'project_id', '', '在记录追踪中检索项目 ' + useId)
        : `<span class="ov-user-raw font-mono">${esc(rawId)}</span>`);
    }
  }

  return `<div class="ov-user-cell" title="${esc(fullTitle)}">${primaryHtml}${metaParts.length ? `<div class="ov-user-meta">${metaParts.join('')}</div>` : ''}</div>`;
}

const HISTORY_COLUMNS_STORAGE_KEY = 'gpp-history-columns-v2';

const HISTORY_COLUMNS = [
  {
    id: 'time',
    label: '发起时间',
    cls: 'ov-col-time',
    show: true,
    cell: r => {
      const started = resolveHistoryStartedAt(r);
      const startedStr = formatOverviewDateTime(started);
      const finishedStr = formatOverviewDateTime(r.ts);
      const tip = `发起时间：${startedStr}\n完成时间：${finishedStr}`;
      return `<span class="nowrap font-mono" title="${esc(tip)}">${esc(startedStr)}</span>`;
    },
  },
  {
    id: 'record_id',
    label: '记录编号',
    cls: 'ov-col-record',
    show: true,
    cell: r => {
      const rid = Number(r.id);
      if (Number.isSafeInteger(rid) && rid > 0) {
        const reqHint = r.req_id ? `（${r.req_id}）` : '';
        return `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-q="${rid}" title="追踪记录 #${rid}${esc(reqHint)}" onclick="if (typeof openRecordTrace === 'function') openRecordTrace(this.dataset.traceQ)">#${rid}</button>`;
      }
      const reqId = String(r.req_id || '').trim();
      if (reqId) {
        return `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-q="${esc(reqId)}" title="追踪请求 ${esc(reqId)}" onclick="if (typeof openRecordTrace === 'function') openRecordTrace(this.dataset.traceQ)">${esc(reqId.slice(0, 8))}</button>`;
      }
      return '<span class="desc">-</span>';
    },
  },
  { id: 'origin', label: '流量归属', cls: 'ov-col-origin', show: true, cell: r => trafficOriginBadge(r) },
  { id: 'model', label: '模型', cls: 'ov-col-model', show: true, cell: r => modelCell(r.requested_model, r.model) },
  { id: 'user', label: '用户', cls: 'ov-col-user', show: true, cell: r => overviewUserCell(r) + projectDiscoveryCell(r) },
  { id: 'client_ip', label: '来源 IP', cls: 'ov-col-ip', show: true, cell: r => clientIPCell(r.client_ip) },
  {
    id: 'node',
    label: '响应节点',
    cls: 'ov-col-node',
    show: true,
    cell: r => {
      const nLabel = respNodeLabel(r.node_name);
      const addr = shortNodeAddr(r.node_uri);
      const tip = r.node_name
        ? (addr ? `${r.node_name} (${addr})` : r.node_name)
        : (addr || '');
      return `<div class="ov-node-name" title="${esc(tip)}">${esc(nLabel)}</div>`;
    },
  },
  {
    id: 'express_project',
    label: 'Express 项目组',
    cls: 'ov-col-detail',
    cell: r => {
      let a;
      try { a = JSON.parse(r.tool_transport_audit || 'null'); } catch (_) {}
      return a && a.last_express_project
        ? `<div class="ov-wrap-text" title="${esc((a.credential_projects || []).join(' / '))}">${esc(a.last_express_project)} · 第 ${esc(a.last_express_group)} 组</div>`
        : '-';
    },
  },
  { id: 'channel', label: '渠道', cls: 'ov-col-compact', cell: r => (r.channel === 'express' ? 'Express' : '-') },
  { id: 'response', label: '请求回应', cls: 'ov-col-compact', show: true, cell: r => responseModeCell(r.streaming, r.response_mode) },
  { id: 'anti', label: '抗截断', cls: 'ov-col-compact', show: true, cell: r => antiTruncateCell(r.anti_truncate) + toolTransportAuditCell(r) },
  { id: 'continuation', label: '长解码续传', cls: 'ov-col-compact', cell: r => (r.continuation_triggered ? `是 (${fmtNum(r.continuation_segments || 1)} 段)` : '-') },
  { id: 'io', label: '输入/输出', cls: 'ov-col-num', show: true, cell: r => `${recordTokenCell(r, 'prompt_tokens')} / ${recordTokenCell(r, 'candidates_tokens')}` },
  { id: 'input', label: '输入 Token', cls: 'ov-col-num', cell: r => recordTokenCell(r, 'prompt_tokens') },
  { id: 'output', label: '输出 Token', cls: 'ov-col-num', cell: r => recordTokenCell(r, 'candidates_tokens') },
  { id: 'cache', label: '缓存 Token', cls: 'ov-col-num', show: true, cell: r => usageCountCell(r, 'cached_tokens') },
  { id: 'thoughts', label: '思考 Token', cls: 'ov-col-num', show: true, cell: r => usageCountCell(r, 'thought_tokens') },
  { id: 'tool_input', label: '工具输入 Token', cls: 'ov-col-num', cell: r => usageCountCell(r, 'tool_input_tokens') },
  { id: 'tokens', label: '总 Token', cls: 'ov-col-num', cell: r => recordTokenCell(r, 'total_tokens') },
  { id: 'source', label: '用量来源', cls: 'ov-col-compact', cell: r => ({ upstream: '上游实报', unavailable: '未返回用量' }[r.usage_source] || '未标记') },
  { id: 'ttfb_total', label: '总首字', cls: 'ov-col-num', show: true, title: '请求发起至收到首数据（含重试等待）', cell: r => ttfbCell(r.upstream_ttfb_ms) },
  { id: 'ttfb', label: '首字', cls: 'ov-col-num', show: true, title: '响应尝试发起至收到首数据', cell: r => ttfbCell(r.attempt_ttfb_ms) },
  { id: 'elapsed', label: '总耗时', cls: 'ov-col-num', show: true, cell: r => (r.total_ms ? (r.total_ms / 1000).toFixed(2) + 's' : '-') },
  { id: 'cost', label: '花费 · USD / CNY', cls: 'ov-col-num', show: true, cell: r => `${moneyCell(r.cost_usd, '$')}<div class="desc">${moneyCell(r.cost_cny, '¥')}</div>` },
  { id: 'rate', label: 'USD/CNY 汇率', cls: 'ov-col-num', cell: r => (r.exchange_rate == null ? '-' : esc(Number(r.exchange_rate).toFixed(6))) },
  { id: 'usd', label: '花费 USD', cls: 'ov-col-num', cell: r => moneyCell(r.cost_usd, '$') },
  { id: 'cny', label: '花费 CNY', cls: 'ov-col-num', cell: r => moneyCell(r.cost_cny, '¥') },
  { id: 'usage', label: '用量明细', cls: 'ov-col-detail', cell: r => historyJSONCell(r.usage_metadata) },
  { id: 'price', label: '计价明细', cls: 'ov-col-detail', cell: r => historyJSONCell(r.cost_details) },
  {
    id: 'finish',
    label: '结束原因',
    cls: 'ov-col-detail',
    cell: r => {
      const txt = r.error_reason === 'downstream SSE write or flush failed' ? '传输中断' : (r.finish_reason || '-');
      return `<div class="ov-wrap-text" title="${esc(txt)}">${esc(txt)}</div>`;
    },
  },
  {
    id: 'error',
    label: '错误信息',
    cls: 'ov-col-detail',
    cell: r => {
      const txt = r.error_reason || '-';
      return `<div class="ov-wrap-text" title="${esc(txt)}">${esc(txt)}</div>`;
    },
  },
  {
    id: 'status',
    label: '状态',
    cls: 'ov-col-status',
    show: true,
    cell: r => {
      const st = statusCell(r);
      const cls = r.success ? 'req-status-ok' : (r.local_intercept ? 'req-status-pending' : 'req-status-err');
      return `<span class="${cls}" title="${esc(st.title)}">${esc(st.text)}</span>${integrityCell(r.integrity)}`;
    },
  },
];

let historyColumnPrefs = null;

function getHistoryColumnPrefs() {
  if (historyColumnPrefs) return historyColumnPrefs;
  let saved;
  try { saved = JSON.parse(localStorage.getItem(HISTORY_COLUMNS_STORAGE_KEY)); } catch (_) {}
  const ids = HISTORY_COLUMNS.map(c => c.id);
  const order = Array.isArray(saved && saved.order) ? [...new Set(saved.order.filter(id => ids.includes(id)))] : [];
  ids.forEach(id => { if (!order.includes(id)) order.push(id); });
  const hidden = Array.isArray(saved && saved.hidden)
    ? saved.hidden.filter(id => ids.includes(id))
    : HISTORY_COLUMNS.filter(c => !c.show).map(c => c.id);
  if (order.every(id => hidden.includes(id))) {
    const fallbackIdx = hidden.indexOf('time');
    hidden.splice(fallbackIdx >= 0 ? fallbackIdx : 0, 1);
  }
  historyColumnPrefs = { order, hidden };
  return historyColumnPrefs;
}

function saveHistoryColumnPrefs() {
  try { localStorage.setItem(HISTORY_COLUMNS_STORAGE_KEY, JSON.stringify(getHistoryColumnPrefs())); } catch (_) {}
  renderHistoryColumnControls();
  renderHistoryTable();
}

function visibleHistoryColumns() {
  const p = getHistoryColumnPrefs();
  return p.order.filter(id => !p.hidden.includes(id)).map(id => HISTORY_COLUMNS.find(c => c.id === id));
}

function renderHistoryColumnControls() {
  const box = $('#histColumns');
  if (!box) return;
  const p = getHistoryColumnPrefs();
  const items = p.order.map((id, index) => {
    const c = HISTORY_COLUMNS.find(col => col.id === id);
    return `<div class="col-pref-row">
      <label class="col-pref-label"><input type="checkbox" ${p.hidden.includes(id) ? '' : 'checked'} onchange="toggleHistoryColumn('${id}',this.checked)"> ${esc(c.label)}</label>
      <button class="btn ghost btn-row" type="button" aria-label="上移${esc(c.label)}" ${index === 0 ? 'disabled' : ''} onclick="stepHistoryColumn('${id}',-1)">↑</button>
      <button class="btn ghost btn-row" type="button" aria-label="下移${esc(c.label)}" ${index === p.order.length - 1 ? 'disabled' : ''} onclick="stepHistoryColumn('${id}',1)">↓</button>
    </div>`;
  }).join('');
  const details = box.querySelector ? box.querySelector('details') : null;
  const open = details && details.open ? ' open' : '';
  ovSetHTML(box, `<details${open}><summary class="details-summary">列设置 · 勾选显示/隐藏，支持拖动表头排序</summary><div class="httplog-cols-grid mt-8 mb-8">${items}</div><div class="flex-gap-11 align-center"><button class="btn ghost btn-compact" type="button" onclick="resetHistoryColumns()">恢复默认列</button><span class="desc">列偏好保存在当前浏览器</span></div></details>`);
}

function toggleHistoryColumn(id, show) {
  const p = getHistoryColumnPrefs();
  if (!p.order.includes(id)) return;
  if (!show && visibleHistoryColumns().length === 1) {
    toast('至少保留一列');
    renderHistoryColumnControls();
    return;
  }
  p.hidden = p.hidden.filter(x => x !== id);
  if (!show) p.hidden.push(id);
  saveHistoryColumnPrefs();
}

function stepHistoryColumn(id, step) {
  const p = getHistoryColumnPrefs();
  const index = p.order.indexOf(id);
  const next = index + step;
  if (index < 0 || next < 0 || next >= p.order.length) return;
  [p.order[index], p.order[next]] = [p.order[next], p.order[index]];
  saveHistoryColumnPrefs();
}

function moveHistoryColumn(id, target) {
  const p = getHistoryColumnPrefs();
  if (id === target || !p.order.includes(id) || !p.order.includes(target)) return;
  p.order.splice(p.order.indexOf(id), 1);
  p.order.splice(p.order.indexOf(target), 0, id);
  saveHistoryColumnPrefs();
}

function resetHistoryColumns() {
  try { localStorage.removeItem(HISTORY_COLUMNS_STORAGE_KEY); } catch (_) {}
  historyColumnPrefs = null;
  saveHistoryColumnPrefs();
}

function renderHistoryTable() {
  const box = $('#histTable');
  if (!box) return;
  if (!ovHistoryRows.length) {
    ovSetHTML(box, '<div class="desc">暂无记录</div>');
    return;
  }
  const cols = visibleHistoryColumns();
  const head = cols.map(c => `<th draggable="true" class="draggable-th nowrap ${c.cls || ''}" title="${esc(c.title || '拖动调整列顺序')}" ondragstart="event.dataTransfer.setData('text/plain','${c.id}')" ondragover="event.preventDefault()" ondrop="event.preventDefault();moveHistoryColumn(event.dataTransfer.getData('text/plain'),'${c.id}')">${esc(c.label)}</th>`).join('');
  const rows = ovHistoryRows.map(r => '<tr>' + cols.map(c => `<td class="${c.cls || ''}">${c.cell(r)}</td>`).join('') + '</tr>').join('');
  ovSetHTML(box, `<div class="table-wrap"><table class="stats-table history-req-table"><thead><tr>${head}</tr></thead><tbody>${rows}</tbody></table></div>`);
}

function card(label, value, cls, sub) {
  return `<div class="card glass hoverable stat"><div class="label">${label}</div><div class="value ${cls || ''}">${value}</div>${sub ? `<div class="sub">${sub}</div>` : ''}</div>`;
}

function ovSetHTML(box, html) {
  if (box && box._ovHTML !== html) {
    box.innerHTML = html;
    box._ovHTML = html;
  }
}

// syncStatCardsGrid 就地更新统计卡片内容。
function syncStatCardsGrid(box, items) {
  if (!box || !Array.isArray(items)) return;
  if (!box.querySelector || typeof document === 'undefined' || typeof document.createElement !== 'function') {
    ovSetHTML(box, items.map(it => card(it.label, it.value, it.cls, it.sub)).join(''));
    return;
  }
  const existing = Array.from(box.children);
  if (existing.length !== items.length) {
    box.innerHTML = items.map(it => card(it.label, it.value, it.cls, it.sub)).join('');
    return;
  }
  items.forEach((it, idx) => {
    const cardEl = existing[idx];
    const labelEl = cardEl.querySelector('.label');
    const valEl = cardEl.querySelector('.value');
    let subEl = cardEl.querySelector('.sub');
    if (labelEl && labelEl.innerHTML !== String(it.label)) labelEl.innerHTML = String(it.label);
    if (valEl) {
      const nextCls = 'value' + (it.cls ? ' ' + it.cls : '');
      if (valEl.className !== nextCls) valEl.className = nextCls;
      const vStr = String(it.value);
      if (valEl._lastValHtml !== vStr) {
        valEl.innerHTML = vStr;
        valEl._lastValHtml = vStr;
      }
    }
    const subStr = it.sub ? String(it.sub) : '';
    if (subStr) {
      if (!subEl) {
        subEl = document.createElement('div');
        subEl.className = 'sub';
        cardEl.appendChild(subEl);
      }
      if (subEl._lastSubHtml !== subStr) {
        subEl.innerHTML = subStr;
        subEl._lastSubHtml = subStr;
      }
    } else if (subEl) {
      subEl.remove();
    }
  });
}

async function loadOverview() {
  ovForceResources = true;
  showOvTab(ovCurrentTab);
  updateLiveButton();
  return refreshLiveOverview(true);
}

function renderDualTrackBanner(resources, lobbyViewers, publicInfo) {
  const box = $('#ovDualTrack');
  if (!box || !resources) return;
  const personalOn = resources.personal_gateway_enabled !== false;
  const publicOn = publicInfo && typeof publicInfo.enabled === 'boolean'
    ? publicInfo.enabled
    : !!resources.public_service_enabled;
  const statusOn = publicInfo && typeof publicInfo.status_page_enabled === 'boolean'
    ? publicInfo.status_page_enabled
    : !!resources.status_page_enabled;
  const credsOn = publicInfo && typeof publicInfo.credentials_page_enabled === 'boolean'
    ? publicInfo.credentials_page_enabled
    : (resources.credentials_page_enabled !== false);
  const enabledPools = Number(resources.personal_accounts_enabled ?? resources.personal_accounts_active ?? 0);
  const disabledPools = Number(resources.personal_accounts_disabled ?? 0);
  const totalPools = resources.personal_accounts_total != null
    ? Number(resources.personal_accounts_total)
    : (enabledPools + disabledPools);
  const keyCount = Number(resources.keys || 0);
  const viewers = Number.isInteger(lobbyViewers) ? lobbyViewers : 0;

  if (box.dataset && !box.dataset.mounted) {
    box.dataset.mounted = '1';
    box.innerHTML = `
      <div class="card glass track-card track-card-personal">
        <div class="track-head">
          <div>
            <div class="track-title">个人服务</div>
            <div class="desc mt-4px">/v1 与 /v1beta 个人 API</div>
          </div>
          <div class="track-badges">
            <span class="pill" id="ovTrackPersonalState"></span>
          </div>
        </div>
        <div class="track-metrics">
          <span>项目池：<strong id="ovTrackTotalPools">0</strong> 个（启用 <span id="ovTrackActivePools">0</span> / 禁用 <span id="ovTrackDisabledPools">0</span>）</span>
          <span>服务密钥：<strong id="ovTrackKeyCount">0</strong> 个</span>
        </div>
        <div class="track-actions">
          <button type="button" class="btn ghost btn-compact" onclick="if (typeof go === 'function') go('personal')">个人设置</button>
          <button type="button" class="btn ghost btn-compact" onclick="if (typeof go === 'function') go('personal', { tab: 'keys' })">服务密钥</button>
          <button type="button" class="btn ghost btn-compact" onclick="if (typeof go === 'function') go('personal', { tab: 'accounts' })">个人项目池</button>
        </div>
      </div>
      <div class="card glass track-card track-card-public">
        <div class="track-head">
          <div>
            <div class="track-title">公共服务</div>
            <div class="desc mt-4px">/express 公共 API</div>
          </div>
          <div class="track-badges">
            <span class="pill" id="ovTrackPublicState"></span>
          </div>
        </div>
        <div class="track-metrics">
          <span>状态页：<strong id="ovTrackStatusState"></strong></span>
          <span>凭据页：<strong id="ovTrackCredsState"></strong></span>
          <span>状态页在线：<strong id="ovTrackViewers">0</strong> 人</span>
        </div>
        <div class="track-actions">
          <a class="btn ghost btn-compact" href="/status" target="_blank" rel="noopener">打开 /status</a>
          <a class="btn ghost btn-compact" href="/credentials" target="_blank" rel="noopener">打开 /credentials</a>
          <button type="button" class="btn ghost btn-compact" onclick="if (typeof go === 'function') go('public')">公共服务设置</button>
        </div>
      </div>`;
  }

  const pState = $('#ovTrackPersonalState');
  if (pState) {
    pState.className = 'pill ' + (personalOn ? 'pill-ok' : 'pill-dim');
    pState.textContent = personalOn ? '已开启' : '已关闭';
  }
  const totalPoolEl = $('#ovTrackTotalPools');
  if (totalPoolEl) totalPoolEl.textContent = fmtNum(totalPools);
  const poolEl = $('#ovTrackActivePools');
  if (poolEl) poolEl.textContent = fmtNum(enabledPools);
  const disabledPoolEl = $('#ovTrackDisabledPools');
  if (disabledPoolEl) disabledPoolEl.textContent = fmtNum(disabledPools);
  const keyEl = $('#ovTrackKeyCount');
  if (keyEl) keyEl.textContent = fmtNum(keyCount);

  const pubState = $('#ovTrackPublicState');
  if (pubState) {
    pubState.className = 'pill ' + (publicOn ? 'pill-ok' : 'pill-dim');
    pubState.textContent = publicOn ? '已开启' : '已关闭';
  }
  const statusEl = $('#ovTrackStatusState');
  if (statusEl) {
    statusEl.textContent = (publicOn && statusOn) ? '已开启' : '已关闭';
  }
  const credsEl = $('#ovTrackCredsState');
  if (credsEl) credsEl.textContent = (publicOn && credsOn) ? '已开启' : '已关闭';
  const viewEl = $('#ovTrackViewers');
  if (viewEl) viewEl.textContent = fmtNum(viewers);
}

function renderRunCards(run, publicRun) {
  const box = $('#ovToday');
  if (!box || !run) return;
  const interceptedCnt = Number(run.intercepted || 0);
  const errSub = '其中手动取消 ' + fmtNum(run.canceled || 0) + ' 条'
    + (interceptedCnt > 0 ? ' · 另请求非法 ' + fmtNum(interceptedCnt) + ' 条' : '');
  syncStatCardsGrid(box, [
    { label: '请求数', value: esc(String(run.requests || 0)), cls: 'gold' },
    { label: '成功', value: esc(String(run.success || 0)), cls: 'green' },
    { label: '失败', value: esc(String(run.errors || 0)), cls: 'red', sub: errSub },
    {
      label: '统计花费 · USD',
      value: moneyCell(run.cost_usd, '$'),
      cls: 'gold',
      sub: `${moneyCell(run.cost_cny, '¥')} CNY · 人民币已换算 ${fmtNum(run.cny_requests || 0)} 条 · 已计价 ${fmtNum(run.priced_requests || 0)} 条，未计价 Express ${fmtNum(run.unpriced_express_requests || 0)} 条`,
    },
    { label: '成功率', value: esc(pct(run.success, run.requests)), cls: '' },
    { label: '输入 Tokens', value: esc(fmtNum(run.prompt_tokens)), cls: 'blue' },
    { label: '输出 Tokens', value: esc(fmtNum(run.candidates_tokens)), cls: 'blue' },
    { label: '总 Tokens', value: esc(fmtNum(run.total_tokens)), cls: 'blue' },
    { label: '缓存 Tokens', value: esc(fmtNum(run.cached_tokens)), cls: 'blue' },
    { label: '思考 Tokens', value: esc(fmtNum(run.thought_tokens)), cls: 'blue' },
    { label: '工具输入 Tokens', value: esc(fmtNum(run.tool_input_tokens)), cls: 'blue' },
    { label: '平均 TPS', value: esc(run.avg_tps == null ? '-' : Number(run.avg_tps).toFixed(2)), cls: '', sub: '成功请求总输出 Token ÷ 对应输出阶段耗时' },
    { label: '平均总耗时', value: esc(formatMs(run.avg_total_ms)), cls: '' },
    { label: '平均总首字', value: esc(formatMs(run.avg_upstream_ttfb_ms)), cls: '', sub: '请求发起至收到首数据，含重试等待' },
    { label: '平均首字', value: esc(formatMs(run.avg_attempt_ttfb_ms)), cls: '', sub: '单次尝试发起至收到首数据，不含重试等待' },
  ]);

  const since = $('#ovRunSince');
  if (since) {
    const totalReq = Number(run.requests || 0);
    const pubReq = publicRun && typeof publicRun === 'object'
      ? Number(publicRun.requests || 0)
      : totalReq;
    const stealthReq = Math.max(0, totalReq - pubReq);
    const sinceFormatted = run.since
      ? (typeof formatAppDateTime === 'function' ? formatAppDateTime(run.since, { unit: 'ms' }) : formatOverviewDateTime(run.since))
      : '';
    const sincePart = sinceFormatted && sinceFormatted !== '-'
      ? ' · 统计起点：' + sinceFormatted + ' · 重启后保留，重置不删除历史记录'
      : '';
    since.textContent = `累计 ${fmtNum(totalReq)} 次请求 · 公共服务 ${fmtNum(pubReq)} 次 · 个人服务 ${fmtNum(stealthReq)} 次${sincePart}`;
  }
}

async function executeResetRunStats() {
  if (ovResetting) return;
  ovResetting = true;
  const btn = $('#ovRunReset');
  if (btn) btn.disabled = true;
  stopTimers();
  try {
    const data = await API.stats.resetRun();
    renderRunCards(data.run, data.public_run);
    toast('已重置本栏统计，历史记录保留', 'ok');
  } catch (e) {
    toast('重置失败：' + e.message, 'err');
  } finally {
    ovResetting = false;
    if (btn) btn.disabled = false;
    scheduleOverviewPoll();
  }
}

function resetRunStats() {
  if (ovResetting) return;
  if (typeof showConfirm === 'function') {
    return new Promise((resolve) => {
      showConfirm({
        title: '重置运行概况',
        message: '确定重置「运行概况」栏的计数统计吗？此操作仅重置统计起点，不会删除历史请求记录。',
        confirmText: '确认重置',
        danger: true,
      }, async () => {
        await executeResetRunStats();
        resolve();
      }, () => resolve());
    });
  }
  return executeResetRunStats();
}

function showOvTab(name) {
  ovCurrentTab = name === 'summary' ? 'summary' : 'monitor';
  document.querySelectorAll('.ov-tabs > .ov-tab[data-ovtab]').forEach(b => {
    const active = b.dataset.ovtab === ovCurrentTab;
    b.classList.toggle('active', active);
    if (typeof b.setAttribute === 'function') b.setAttribute('aria-selected', active ? 'true' : 'false');
  });
  const monEl = $('#ovMonitor');
  const sumEl = $('#ovSummary');
  if (monEl) monEl.classList.toggle('hidden', ovCurrentTab !== 'monitor');
  if (sumEl) sumEl.classList.toggle('hidden', ovCurrentTab !== 'summary');

  if (ovCurrentTab === 'monitor') {
    startMonitor();
  } else {
    stopMonitor();
    initSummaryShell();
    loadAnalyticsSummary();
    scheduleOverviewPoll();
  }
}

// 子视图 1：请求实时监控

function overviewVisible() {
  const page = document.getElementById('page-overview');
  const app = document.getElementById('app');
  return !!page && !page.classList.contains('hidden') && !!app && !app.classList.contains('hidden');
}

function monitorVisible() {
  return overviewVisible() && ovCurrentTab === 'monitor';
}

function canPoll() {
  return ovLive && overviewVisible() && !document.hidden && !ovResetting;
}

function scheduleOverviewPoll() {
  if (ovMonitorTimer) clearTimeout(ovMonitorTimer);
  ovMonitorTimer = null;
  if (!canPoll()) return;
  ovMonitorTimer = setTimeout(() => {
    ovMonitorTimer = null;
    refreshLiveOverview();
  }, ovPollInterval);
}

async function refreshLiveOverview(force = false) {
  if (ovResetting || !overviewVisible() || document.hidden || (!force && !ovLive)) return;
  if (ovLivePromise) {
    if (force) ovRefreshAgain = true;
    return ovLivePromise;
  }
  if (ovMonitorTimer) clearTimeout(ovMonitorTimer);
  ovMonitorTimer = null;
  const generation = ovGeneration;
  const monitor = monitorVisible();
  const resources = ovForceResources || Date.now() - ovResourceAt >= 30000;
  const controller = new AbortController();
  ovLiveController = controller;
  const query = new URLSearchParams();
  if (resources) query.set('resources', '1');
  if (monitor) query.set('monitor', '1');

  ovLivePromise = (async () => {
    try {
      const data = await API.stats.live(query.toString(), controller.signal);
      if (generation !== ovGeneration || !overviewVisible() || document.hidden) return;
      const rawViewers = Number.isInteger(data.lobby_viewers) ? data.lobby_viewers : data.pvp_lobby_viewers;
      if (Number.isInteger(rawViewers)) {
        ovLastViewers = rawViewers;
      }
      const run = data.run;
      if (ovInstance !== null && ovInstance !== run.started_at) {
        ovHistoryDue = Date.now();
      }
      ovInstance = run.started_at;
      if (ovRunRevision !== run.revision) {
        if (!ovHistoryDue) ovHistoryDue = Date.now() + 3500;
        ovRunRevision = run.revision;
      }
      renderRunCards(run, data.public_run);
      if (data.public && typeof data.public === 'object') {
        ovLastPublic = data.public;
      }
      if (data.resources) {
        const r = data.resources;
        ovLastResources = r;
        if (typeof syncRuntimeModeUI === 'function') {
          syncRuntimeModeUI(r);
        }
        const personalOn = r.personal_gateway_enabled !== false;
        const publicOn = !!r.public_service_enabled;
        const gatewaySub = (personalOn ? '个人服务已开启' : '个人服务已关闭') +
          ' · ' + (publicOn ? '公共服务已开启' : '公共服务未开启');
        const verSub = r.status_page_enabled ? '公开状态页已开启' : '仅管理端可见';
        const nodesSub = `启用 ${fmtNum(r.nodes_enabled ?? 0)} / 禁用 ${fmtNum(r.nodes_disabled ?? 0)}`;
        syncStatCardsGrid($('#ovCards'), [
          { label: '服务状态', value: '运行中', cls: 'green', sub: esc(gatewaySub) },
          { label: '版本', value: esc(r.version || '-'), cls: 'blue', sub: esc(verSub) },
          { label: '模型列表', value: esc(String(r.models ?? 0)), cls: 'blue' },
          { label: '代理节点', value: esc(String(r.nodes ?? 0)), cls: '', sub: esc(nodesSub) },
        ]);
        ovResourceAt = Date.now();
        ovForceResources = false;
      }
      if (ovLastResources) {
        renderDualTrackBanner(ovLastResources, ovLastViewers, ovLastPublic);
      }
      if (monitor && monitorVisible()) {
        await loadActiveRequests(data);
        if (histPage === 1 && ovHistoryDue && Date.now() >= ovHistoryDue) {
          const due = ovHistoryDue;
          if (await loadHistoryRecords() && generation === ovGeneration && ovHistoryDue === due) ovHistoryDue = 0;
        }
      }
      updateLiveButton();
    } catch (e) {
      if (generation === ovGeneration && e.name !== 'AbortError') {
        const state = $('#ovLiveState');
        if (state) state.textContent = ovLive ? '刷新失败，1 秒后重试' : '手动刷新失败';
      }
    }
  })();
  try {
    await ovLivePromise;
  } finally {
    ovLivePromise = null;
    ovLiveController = null;
    const again = ovRefreshAgain;
    ovRefreshAgain = false;
    if (again && overviewVisible() && !document.hidden && !ovResetting) refreshLiveOverview(true);
    else scheduleOverviewPoll();
  }
}

function stopTimers() {
  if (ovMonitorTimer) clearTimeout(ovMonitorTimer);
  ovMonitorTimer = null;
  ovGeneration++;
  ovRefreshAgain = false;
  if (ovLiveController) ovLiveController.abort();
}

function stopMonitor() {
  stopTimers();
  ovHistorySequence++;
  if (ovHistoryController) ovHistoryController.abort();
}

function toggleMonitorLive() {
  ovLive = !ovLive;
  updateLiveButton();
  const modeHint = $('#ovActiveModeHint');
  if (modeHint) modeHint.textContent = ovLive ? '每 1 秒自动刷新' : '仅手动刷新';
  if (ovLive) refreshLiveOverview(true);
  else stopTimers();
}

function updateLiveButton() {
  const btn = $('#ovLiveBtn');
  if (btn) {
    btn.textContent = ovLive ? '暂停自动刷新' : '开启自动刷新';
    btn.classList.toggle('active', ovLive);
  }
  const state = $('#ovLiveState');
  if (state) state.textContent = ovLive ? '每 1 秒自动刷新' : '仅手动刷新';
}

if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) stopMonitor();
    else if (canPoll()) refreshLiveOverview(true);
  });
}

function startMonitor() {
  initMonitorShell();
  loadHistoryRecords();
  scheduleOverviewPoll();
  updateLiveButton();
}

function initMonitorShell() {
  const box = $('#ovMonitor');
  if (!box || (box.dataset && box.dataset.inited)) return;
  if (box.dataset) box.dataset.inited = '1';
  box.innerHTML = `
    <div id="ovActive">
      <div class="card glass" id="ovActiveCard">
        <div class="field-heading">当前在途请求 <span class="label-gold" id="ovActiveCount">(0)</span> <span class="desc" id="ovActiveModeHint">${ovLive ? '每 1 秒自动刷新' : '仅手动刷新'}</span></div>
        <div class="table-wrap">
          <table class="stats-table active-req-table" aria-label="当前在途请求列表">
            <thead>
              <tr>
                <th scope="col" class="ov-col-action">操作</th>
                <th scope="col" class="ov-col-time">发起时间</th>
                <th scope="col" class="ov-col-record">记录编号</th>
                <th scope="col" class="ov-col-origin">流量归属</th>
                <th scope="col" class="ov-col-model">模型</th>
                <th scope="col" class="ov-col-user">用户</th>
                <th scope="col" class="ov-col-ip">来源 IP</th>
                <th scope="col" class="ov-col-node">响应节点</th>
                <th scope="col" class="ov-col-compact">请求回应</th>
                <th scope="col" class="ov-col-compact">抗截断</th>
                <th scope="col" class="ov-col-num">输入/输出</th>
                <th scope="col" class="ov-col-num" title="请求发起至收到首数据，含重试等待">总首字</th>
                <th scope="col" class="ov-col-num" title="响应尝试发起至收到首数据">首字</th>
                <th scope="col" class="ov-col-num">已用</th>
                <th scope="col" class="ov-col-status">状态</th>
              </tr>
            </thead>
            <tbody id="ovActiveTbody">
              <tr data-empty-row="1"><td colspan="15" class="active-empty-cell">暂无进行中的请求</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
    <div class="card glass" id="histCard">
      <div class="req-toolbar">
        <div class="field-heading m-0">历史请求 <span class="label-gold">(时间倒序)</span></div>
        <div class="inline-controls">
          <label for="histLimitSelect" class="desc nowrap m-0">每页</label>
          <select id="histLimitSelect" onchange="changeHistLimit(this.value)" class="w-auto m-0">
            ${[20, 50, 100].map(n => `<option value="${n}" ${n === histLimit ? 'selected' : ''}>${n}</option>`).join('')}
          </select>
          <span class="desc nowrap">条</span>
          <span class="desc nowrap" id="histTotal"></span>
          <button type="button" class="btn ghost btn-row" onclick="goHistPage(histPage-1)">上一页</button>
          <span class="desc" id="histPageInfo"></span>
          <button type="button" class="btn ghost btn-row" onclick="goHistPage(histPage+1)">下一页</button>
        </div>
      </div>
      <div id="histColumns"></div>
      <div id="histTable"></div>
    </div>`;
  updateLiveButton();
}

function modelCell(requested, actual) {
  const req = requested || '';
  const act = actual || '-';
  if (!req || req === act) {
    return `<div class="ov-model-main" title="${esc(act)}">${esc(act)}</div>`;
  }
  return `<div class="ov-model-main" title="${esc(req + ' -> ' + act)}">${esc(req)}</div><div class="req-model-actual ov-model-actual" title="${esc(act)}">→ ${esc(act)}</div>`;
}

function responseModeCell(streaming, mode) {
  const req = streaming ? '流式' : '非流式';
  const badgeCls = streaming ? 's' : 'n';
  const badge = `<span class="req-stream-badge ${badgeCls}">${req}</span>`;
  const m = mode || '';
  if (!m || (m === '增量' && streaming) || (m === '单次' && !streaming)) return badge;
  return `${badge}→<span class="req-mode-tag">${esc(m)}</span>`;
}

function ttfbCell(ms) {
  return ms > 0 ? esc((ms / 1000).toFixed(2) + 's') : '-';
}

function projectDiscoveryCell(row) {
  let audit;
  try { audit = JSON.parse(row.tool_transport_audit || 'null'); } catch (_) {}
  const found = audit && audit.project_discoveries;
  if (!Array.isArray(found) || !found.length) return '';
  const description = found.map(d => `传入 ${d.supplied_project} · 识别 ${d.discovered_project} · 实际 ${d.effective_project} · HTTP ${d.status}${d.corrected ? ' · 已纠正请求路径' : ' · 保留原请求项目'}`).join('\n');
  return `<div class="desc" title="${esc(description)}"><span class="req-status-err">[提示]</span> 发现上游项目 ID <details><summary>查看记录</summary>${found.map(d => `<div>${esc(d.supplied_project)} → ${esc(d.discovered_project)}（${d.status}，${d.corrected ? '已纠正' : '保留原项目'}）</div>`).join('')}</details></div>`;
}

function toolTransportAuditCell(row) {
  let audit;
  try { audit = JSON.parse(row.tool_transport_audit || 'null'); } catch (_) {}
  if (!audit) return row.anti_truncate_transport ? '<div class="desc">工具传输</div>' : '';
  if (!audit.enabled) {
    if (!row.anti_truncate) return '';
    const reasons = {
      builtin_tools: '请求使用内置工具',
      structured_output: '请求要求结构化输出',
      explicit_none: '客户端关闭了工具调用',
      named_function: '客户端指定了调用函数',
      model_filter: '模型不在启用清单',
      unsupported_model_family: '此模型类型不支持',
      unsupported_model: '模型不支持工具',
      name_generation_failed: '工具名生成失败',
      disabled: '全局关闭',
    };
    return '<div class="desc" title="' + esc(reasons[audit.skip_reason] || '请求与工具封装不兼容') + '">未注入工具</div>';
  }
  const label = audit.restored
    ? '正文已还原'
    : audit.plain_fallback
      ? '普通正文回退'
      : audit.call_received
        ? '收到工具，未还原正文'
        : '未收到可交付工具响应';
  const details = [label, audit.native_arguments ? '原生参数流' : '普通参数流'];
  if (audit.arguments_complete === false) details.push('参数未完整结束');
  if (audit.continuation) details.push('仅追加续写');
  return '<div class="desc" title="' + esc(details.join(' · ')) + '">' + esc(label) + '</div>';
}

function antiTruncateCell(on) {
  return on ? '<span class="req-anti-tag">抗截断</span>' : '<span class="desc">-</span>';
}

function integrityLabel(outcome) {
  const map = {
    complete: '完整',
    length: '长度受限',
    content_filter: '内容拦截',
    tool_calls: '工具调用',
    empty: '空回复',
    incomplete: '未收尾',
    canceled: '已取消',
  };
  return map[outcome] || '';
}

function truncationLabel(finishReason) {
  const fr = (finishReason || '').trim().toUpperCase();
  if (fr === 'MAX_TOKENS') return '输出上限截断';
  if (fr === 'MALFORMED_FUNCTION_CALL') return '工具调用畸形';
  return '';
}

function statusCell(r) {
  const label = r.success ? truncationLabel(r.finish_reason) : '';
  const text = r.local_intercept
    ? '请求非法' + (r.status_code ? ' (' + r.status_code + ')' : '')
    : (r.success ? '成功' + (label ? '(' + label + ')' : '') : '失败 (' + r.status_code + ')');
  const title = [r.error_reason || '', r.finish_reason || ''].filter(Boolean).join(' | ');
  return { text, title };
}

function upstreamProgressCell(p) {
  if (!p || !p.tracking) return '<span class="desc">准备上游</span>';
  const count = key => Math.max(0, Number(p[key]) || 0);
  const title = '仅统计仍在处理的模型上游尝试；首数据是成功 HTTP 响应体字节，失败、完成或取消后扣除。';
  return `<div title="${esc(title)}"><strong>已收首数据 ${fmtNum(count('first_data'))}</strong><div class="desc">处理中 ${fmtNum(count('active'))} · 待首包 ${fmtNum(count('waiting'))}</div></div>`;
}

const ACTIVE_COL_KEYS = [
  'action', 'started_at', 'record_id', 'origin', 'model', 'user', 'client_ip', 'node',
  'response', 'anti', 'io', 'ttfb_total', 'ttfb', 'elapsed', 'status',
];

const ACTIVE_COL_CLASSES = {
  action: 'ov-col-action',
  started_at: 'ov-col-time',
  record_id: 'ov-col-record',
  origin: 'ov-col-origin',
  model: 'ov-col-model',
  user: 'ov-col-user',
  client_ip: 'ov-col-ip',
  node: 'ov-col-node',
  response: 'ov-col-compact',
  anti: 'ov-col-compact',
  io: 'ov-col-num',
  ttfb_total: 'ov-col-num',
  ttfb: 'ov-col-num',
  elapsed: 'ov-col-num',
  status: 'ov-col-status',
};

function buildActiveCellDescriptors(a) {
  const statusCls = a.success === null ? 'req-status-pending' : (a.success ? 'req-status-ok' : 'req-status-err');
  const statusTxt = a.success === null ? '处理中' : (a.success ? '成功' : '失败');
  const nodeTxt = respNodeLabel(a.node_name);
  const reqId = String(a.req_id || '');
  const recordId = Number(a.record_id);
  const hasRecordId = Number.isSafeInteger(recordId) && recordId > 0;
  const recordIdHtml = hasRecordId
    ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-q="${recordId}" title="追踪在途记录 #${recordId}${reqId ? '（' + esc(reqId) + '）' : ''}" onclick="if (typeof openRecordTrace === 'function') openRecordTrace(this.dataset.traceQ)">#${recordId}</button>`
    : (reqId
      ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-q="${esc(reqId)}" title="追踪在途请求 ${esc(reqId)}" onclick="if (typeof openRecordTrace === 'function') openRecordTrace(this.dataset.traceQ)">${esc(reqId.slice(0, 8))}</button>`
      : '<span class="desc">-</span>');
  const startedClock = formatOverviewClock(a.started_at);
  const startedFull = formatOverviewDateTime(a.started_at);
  const statusHtml = `${statusTxt}`
    + (a.express_attempts ? `<div class="desc ov-wrap-text" title="${esc(`Express 组 ${a.express_group || '1'} · ${a.express_project || ''} · 尝试 ${a.express_attempts} · 429 ${a.express_429 || 0}（当前节点 ${a.express_node_429 || 0}）`)}">组 ${esc(a.express_group || '1')} · 尝试 ${a.express_attempts} · 429 ${a.express_429 || 0}</div>` : '')
    + (a.continuation_triggered ? `<div class="desc">续传 · 第 ${fmtNum(a.continuation_segments || 1)} 段</div>` : '')
    + (a.status ? `<div class="desc ov-wrap-text" title="${esc(a.status)}">${esc(a.status)}</div>` : '');

  return {
    started_at: { text: startedClock, title: startedFull !== '-' ? `发起时间：${startedFull}` : '', cls: `${ACTIVE_COL_CLASSES.started_at} font-mono` },
    record_id: { html: recordIdHtml, cls: ACTIVE_COL_CLASSES.record_id },
    origin: { html: trafficOriginBadge(a), cls: ACTIVE_COL_CLASSES.origin },
    model: { html: modelCell(a.raw_model, a.model), cls: ACTIVE_COL_CLASSES.model },
    user: { html: overviewUserCell(a), cls: ACTIVE_COL_CLASSES.user },
    client_ip: { html: clientIPCell(a.client_ip), cls: ACTIVE_COL_CLASSES.client_ip },
    node: { text: nodeTxt, title: a.node_name || nodeTxt, cls: ACTIVE_COL_CLASSES.node },
    response: { html: responseModeCell(a.streaming, a.response_mode), cls: ACTIVE_COL_CLASSES.response },
    anti: { html: antiTruncateCell(a.anti_truncate), cls: ACTIVE_COL_CLASSES.anti },
    io: { text: `${fmtNum(a.prompt_tokens)} / ${fmtNum(a.candidates_tokens)}`, cls: ACTIVE_COL_CLASSES.io },
    ttfb_total: { text: a.upstream_ttfb_ms > 0 ? (a.upstream_ttfb_ms / 1000).toFixed(2) + 's' : '-', cls: ACTIVE_COL_CLASSES.ttfb_total },
    ttfb: { text: a.attempt_ttfb_ms > 0 ? (a.attempt_ttfb_ms / 1000).toFixed(2) + 's' : '-', cls: ACTIVE_COL_CLASSES.ttfb },
    elapsed: { text: ((Number(a.elapsed_ms) || 0) / 1000).toFixed(1) + 's', cls: ACTIVE_COL_CLASSES.elapsed },
    status: { html: statusHtml, cls: `${ACTIVE_COL_CLASSES.status} ${statusCls}` },
  };
}

function updateActiveRowInPlace(tr, a) {
  const descMap = buildActiveCellDescriptors(a);
  for (const col of ACTIVE_COL_KEYS) {
    if (col === 'action') continue;
    const td = tr._cells && tr._cells[col];
    const spec = descMap[col];
    if (!td || !spec) continue;
    const nextCls = spec.cls || '';
    if (td.className !== nextCls) td.className = nextCls;
    const nextTitle = spec.title || '';
    if ((td.getAttribute('title') || '') !== nextTitle) {
      if (nextTitle) td.setAttribute('title', nextTitle);
      else td.removeAttribute('title');
    }
    if (spec.html !== undefined) {
      if (td._sig !== spec.html) {
        td.innerHTML = spec.html;
        td._sig = spec.html;
      }
    } else if (td._sig !== spec.text) {
      td.textContent = spec.text;
      td._sig = spec.text;
    }
  }
}

function createActiveRequestRow(a) {
  const reqId = String(a.req_id || '');
  const tr = document.createElement('tr');
  tr.className = 'req-live-row';
  tr.dataset.reqId = reqId;
  tr._cells = {};

  for (const col of ACTIVE_COL_KEYS) {
    const td = document.createElement('td');
    td.dataset.col = col;
    if (ACTIVE_COL_CLASSES[col]) td.className = ACTIVE_COL_CLASSES[col];
    if (col === 'action') {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn ghost btn-xs btn-tone-err nowrap';
      btn.textContent = '强制停止';
      btn.onclick = () => stopActiveRequest(reqId, btn);
      td.appendChild(btn);
    }
    tr._cells[col] = td;
    tr.appendChild(td);
  }
  updateActiveRowInPlace(tr, a);
  return tr;
}

// loadActiveRequests 按 data-req-id 增量更新在途请求表格行。
async function loadActiveRequests(data) {
  if (!data) return refreshLiveOverview(true);
  initMonitorShell();
  const list = (data && data.active) || [];

  const countEl = $('#ovActiveCount');
  if (countEl) {
    const nextCount = `(${list.length})`;
    if (countEl.textContent !== nextCount) countEl.textContent = nextCount;
  }
  const hintEl = $('#ovActiveModeHint');
  if (hintEl) {
    const nextHint = ovLive ? '每 1 秒自动刷新' : '仅手动刷新';
    if (hintEl.textContent !== nextHint) hintEl.textContent = nextHint;
  }

  const tbody = $('#ovActiveTbody');
  if (!tbody || typeof document === 'undefined' || typeof document.createElement !== 'function') {
    const fallbackBox = $('#ovActive');
    if (fallbackBox) {
      ovSetHTML(fallbackBox, `<div class="card glass"><div class="field-heading">当前在途请求 (${list.length})</div></div>`);
    }
    return;
  }

  if (!list.length) {
    Array.from(tbody.querySelectorAll('tr[data-req-id]')).forEach(tr => tr.remove());
    if (!tbody.querySelector('tr[data-empty-row]')) {
      const emptyTr = document.createElement('tr');
      emptyTr.dataset.emptyRow = '1';
      const td = document.createElement('td');
      td.colSpan = ACTIVE_COL_KEYS.length;
      td.className = 'active-empty-cell';
      td.textContent = '暂无进行中的请求';
      emptyTr.appendChild(td);
      tbody.appendChild(emptyTr);
    }
    return;
  }

  const emptyRow = tbody.querySelector('tr[data-empty-row]');
  if (emptyRow) emptyRow.remove();

  const existingMap = new Map();
  Array.from(tbody.querySelectorAll('tr[data-req-id]')).forEach(tr => {
    existingMap.set(tr.dataset.reqId, tr);
  });

  const activeIds = new Set(list.map((a, idx) => String(a.req_id || ('idx-' + idx))));
  existingMap.forEach((tr, id) => {
    if (!activeIds.has(id)) {
      tr.remove();
      existingMap.delete(id);
    }
  });

  const canMoveBefore = typeof tbody.moveBefore === 'function';
  list.forEach((a, idx) => {
    const id = String(a.req_id || ('idx-' + idx));
    let tr = existingMap.get(id);
    if (!tr) {
      tr = createActiveRequestRow(Object.assign({}, a, { req_id: id }));
      existingMap.set(id, tr);
    } else {
      updateActiveRowInPlace(tr, a);
    }
    const currentAtIdx = tbody.children[idx] || null;
    if (currentAtIdx !== tr) {
      if (canMoveBefore && tr.parentNode === tbody) {
        tbody.moveBefore(tr, currentAtIdx);
      } else {
        tbody.insertBefore(tr, currentAtIdx);
      }
    }
  });
}

async function stopActiveRequest(reqId, btn) {
  if (!reqId) return;
  if (btn) { btn.disabled = true; btn.textContent = '停止中'; }
  try {
    const res = await API.stats.stopRequest(reqId);
    toast(res && res.stopped ? '已强制停止请求 ' + String(reqId).slice(0, 12) : '该请求已结束');
    loadActiveRequests();
  } catch (e) {
    toast('停止失败: ' + e.message, 'err');
    if (btn) { btn.disabled = false; btn.textContent = '强制停止'; }
  }
}

async function loadHistoryRecords() {
  const key = histPage + ':' + histLimit;
  if (ovHistoryPromise) {
    if (ovHistoryKey === key && ovHistoryRequestSequence === ovHistorySequence) return ovHistoryPromise;
    await ovHistoryPromise;
    if (!monitorVisible() || document.hidden) return false;
    return loadHistoryRecords();
  }
  const sequence = ++ovHistorySequence;
  const page = histPage;
  const limit = histLimit;
  const box = $('#histTable');
  if (!box || !monitorVisible() || document.hidden) return false;
  ovHistoryKey = key;
  ovHistoryRequestSequence = sequence;
  const controller = new AbortController();
  ovHistoryController = controller;
  ovHistoryPromise = fetchHistoryRecords(box, page, limit, sequence, controller.signal);
  try { return await ovHistoryPromise; }
  finally { ovHistoryPromise = null; ovHistoryController = null; }
}

async function fetchHistoryRecords(box, page, limit, sequence, signal) {
  let data;
  try {
    data = await API.stats.records('page=' + page + '&limit=' + limit, signal);
  } catch (e) {
    if (sequence === ovHistorySequence && monitorVisible()) {
      ovSetHTML(box, '<div class="desc">历史记录加载失败: ' + esc(e.message) + '</div>');
    }
    return false;
  }
  if (sequence !== ovHistorySequence || histPage !== page || histLimit !== limit || !monitorVisible() || document.hidden) return false;
  const items = (data && data.items) || [];
  const total = (data && data.total) || 0;
  const totalPages = Math.max(1, Math.ceil(total / histLimit));
  if (histPage > totalPages) histPage = totalPages;
  const totalEl = $('#histTotal');
  if (totalEl) totalEl.textContent = '共 ' + total + ' 条';
  const infoEl = $('#histPageInfo');
  if (infoEl) infoEl.textContent = histPage + ' / ' + totalPages;

  ovHistoryRows = items;
  renderHistoryColumnControls();
  renderHistoryTable();
  return true;
}

function integrityCell(integrity) {
  const label = integrityLabel(integrity);
  if (!label || label === '完整') return '';
  return '<div class="integrity-note">' + esc(label) + '</div>';
}

function changeHistLimit(v) {
  ovHistorySequence++;
  histLimit = Number(v);
  histPage = 1;
  loadHistoryRecords();
}

function goHistPage(p) {
  if (p < 1) return;
  ovHistorySequence++;
  histPage = p;
  loadHistoryRecords();
}

// 子视图 2：统计分析

const ANALYTICS_WINDOWS = [
  { days: 1, label: '今日' },
  { days: 7, label: '近 7 天' },
  { days: 30, label: '近 30 天' },
  { days: 90, label: '近 90 天' },
];

function initSummaryShell() {
  const box = $('#ovSummary');
  if (!box || (box.dataset && box.dataset.inited)) return;
  if (box.dataset) box.dataset.inited = '1';
  box.innerHTML = `
    <div class="card glass">
      <div class="analytics-window-bar">
        <div>
          <div class="field-heading m-0">统计时间范围</div>
        </div>
        <div class="inline-controls">
          <div class="window-pills" id="ovAnaWindowPills"></div>
          <button type="button" class="btn ghost btn-compact" onclick="loadAnalyticsSummary()">刷新数据</button>
          <button type="button" class="btn danger btn-compact" onclick="resetStats()">清空统计</button>
        </div>
      </div>
    </div>
    <div class="card glass" id="ovAnaTrendModule">
      <div class="desc">正在加载趋势与概览数据…</div>
    </div>
    <div class="grid grid-2" id="ovAnaDistributionGrid">
      <div class="card glass" id="ovAnaModelsModule"><div class="desc">正在加载模型性能…</div></div>
      <div class="card glass" id="ovAnaKeysModule"><div class="desc">正在加载密钥分布…</div></div>
    </div>
    <div class="card glass" id="ovAnaNodesModule">
      <div class="desc">正在加载出口节点排行…</div>
    </div>`;
  syncAnalyticsWindowPills();
}

function syncAnalyticsWindowPills() {
  const wrap = $('#ovAnaWindowPills');
  if (!wrap) return;
  wrap.innerHTML = ANALYTICS_WINDOWS.map(w => (
    `<button type="button" class="btn ghost btn-compact ${w.days === analyticsDays ? 'ov-tab active' : ''}" onclick="setAnalyticsDays(${w.days})">${w.label}</button>`
  )).join('');
}

function setAnalyticsDays(days) {
  analyticsDays = [1, 7, 14, 30, 90].includes(Number(days)) ? Number(days) : 30;
  byNodePage = 1;
  syncAnalyticsWindowPills();
  loadAnalyticsSummary();
}

async function loadAnalyticsSummary() {
  initSummaryShell();
  syncAnalyticsWindowPills();
  let d;
  try {
    d = await API.stats.get(analyticsDays);
  } catch (e) {
    const mod = $('#ovAnaTrendModule');
    if (mod) mod.innerHTML = `<div class="field-heading">统计分析</div><div class="desc error">统计加载失败: ${esc(e.message)}</div>`;
    return;
  }
  analyticsData = d || {};
  ovNodeRows = Array.isArray(analyticsData.by_node) ? analyticsData.by_node.slice() : [];
  renderAnalyticsTrendModule();
  renderAnalyticsModelsAndKeysModule();
  renderAnalyticsNodesModule();
}

function computeWindowSummary(d) {
  if (d && d.window_summary && typeof d.window_summary === 'object') {
    return d.window_summary;
  }
  if (analyticsDays === 1 && d.today && typeof d.today === 'object') {
    return d.today;
  }
  const hist = Array.isArray(d.history) ? d.history : [];
  if (hist.length) {
    const sum = {
      requests: 0,
      success: 0,
      errors: 0,
      rate_limits: 0,
      total_tokens: 0,
      cost_usd: 0,
      cost_cny: 0,
      avg_upstream_ttfb_ms: 0,
    };
    let ttfbWeighted = 0;
    let ttfbWeight = 0;
    hist.forEach(p => {
      const req = Number(p.requests || 0);
      sum.requests += req;
      sum.success += Number(p.success || 0);
      sum.errors += Number(p.errors || 0);
      sum.rate_limits += Number(p.rate_limits || 0);
      sum.total_tokens += Number(p.total_tokens || 0);
      sum.cost_usd += Number(p.cost_usd || 0);
      sum.cost_cny += Number(p.cost_cny || 0);
      if (p.avg_upstream_ttfb_ms > 0 && req > 0) {
        ttfbWeighted += Number(p.avg_upstream_ttfb_ms) * req;
        ttfbWeight += req;
      }
    });
    if (ttfbWeight > 0) sum.avg_upstream_ttfb_ms = ttfbWeighted / ttfbWeight;
    return sum;
  }
  return d.all || {};
}

function renderAnalyticsTrendModule() {
  const box = $('#ovAnaTrendModule');
  if (!box || !analyticsData) return;
  const winObj = ANALYTICS_WINDOWS.find(w => w.days === analyticsDays);
  const winLabel = winObj ? winObj.label : `近 ${analyticsDays} 天`;
  const wSum = computeWindowSummary(analyticsData);
  const all = analyticsData.all || {};
  const hist = Array.isArray(analyticsData.history) ? analyticsData.history : [];

  const totalRateLimits = wSum.rate_limits != null
    ? wSum.rate_limits
    : (Array.isArray(analyticsData.by_model) ? analyticsData.by_model.reduce((s, m) => s + Number(m.rate_limits || 0), 0) : 0);

  const kpiCards = [
    card(`${winLabel}请求数`, esc(fmtNum(wSum.requests || 0)), 'gold', `历史总累计 ${fmtNum(all.requests || 0)} 次`),
    card(`${winLabel}成功率`, esc(pct(wSum.success || 0, wSum.requests || 0)), 'green', `成功 ${fmtNum(wSum.success || 0)} · 失败 ${fmtNum(wSum.errors || 0)}`),
    card('上游 429 限流', esc(fmtNum(totalRateLimits)), totalRateLimits > 0 ? 'red' : '', '触发节点冷却或切换计数'),
    card('平均总首字', esc(formatMs(wSum.avg_upstream_ttfb_ms || all.avg_upstream_ttfb_ms)), 'blue', '请求发起至收到上游首包'),
    card(`${winLabel}总 Tokens`, esc(fmtNum(wSum.total_tokens || 0)), 'blue', `累计 ${fmtNum(all.total_tokens || 0)}`),
    card(`${winLabel}花费估算`, moneyCell(wSum.cost_usd ?? all.cost_usd, '$'), 'gold', `${moneyCell(wSum.cost_cny ?? all.cost_cny, '¥')} CNY`),
  ].join('');

  let chartHtml = '<div class="desc mt-12">当前时间窗口暂无分日趋势记录</div>';
  if (hist.length) {
    const maxReq = Math.max(1, ...hist.map(p => Number(p.requests || 0)));
    const max429 = Math.max(1, ...hist.map(p => Number(p.rate_limits || 0)));
    const isHourly = Number(analyticsData.bucket) === 3600;
    const bars = hist.map(p => {
      const req = Number(p.requests || 0);
      const succ = Number(p.success || 0);
      const errs = Number(p.errors || 0);
      const rl = Number(p.rate_limits || 0);
      const d = p.date ? p.date.slice(5) : (() => {
        const parts = typeof getAppDateParts === 'function'
          ? getAppDateParts(p.ts || 0, { unit: 'sec' })
          : (() => {
            const dt = new Date((p.ts || 0) * 1000);
            if (Number.isNaN(dt.getTime())) return null;
            const ps = new Intl.DateTimeFormat('en-CA', {
              timeZone: 'Asia/Shanghai',
              month: '2-digit', day: '2-digit', hour: '2-digit', hourCycle: 'h23',
            }).formatToParts(dt);
            const m = Object.fromEntries(ps.map(x => [x.type, x.value]));
            return { month: m.month, day: m.day, hour: m.hour === '24' ? '00' : m.hour };
          })();
        if (!parts) return '-';
        if (isHourly) {
          return `${parts.hour}:00`;
        }
        return `${Number(parts.month)}/${Number(parts.day)}`;
      })();
      const hReq = req > 0 ? Math.round((req / maxReq) * 82) + 4 : 2;
      const h429 = rl > 0 ? Math.round((rl / Math.max(maxReq, max429)) * 82) + 4 : 0;
      const rate = pct(succ, req);
      const rateCls = req ? (succ / req >= 0.9 ? 'req-status-ok' : (succ / req >= 0.5 ? '' : 'req-status-err')) : '';
      const tip = `${d}: 请求 ${req} 次 | 成功 ${succ} | 失败 ${errs} | 成功率 ${rate} | 429 限流 ${rl} 次 | Tokens ${fmtNum(p.total_tokens || 0)}`;
      return `<div class="trend-col" title="${esc(tip)}">
        <div class="trend-rate ${rateCls}">${req ? rate : '-'}</div>
        <div class="bar-wrap">
          <div class="bar bar-req" style="height:${hReq}%"></div>
          ${h429 > 0 ? `<div class="bar bar-429" style="height:${h429}%"></div>` : ''}
        </div>
        <div class="trend-label">${esc(d)}</div>
      </div>`;
    }).join('');
    chartHtml = `<div class="trend-chart">${bars}</div>`;
  }

  box.innerHTML = `
    <div class="req-toolbar mb-8">
      <div class="field-heading m-0">流量与成功率趋势 <span class="label-gold">(${esc(winLabel)})</span></div>
      <div class="trend-legend">
        <span><i class="legend-dot is-req"></i>请求量</span>
        <span><i class="legend-dot is-429"></i>上游 429 限流</span>
        <span>柱顶百分比 = 当期成功率</span>
      </div>
    </div>
    <div class="grid stats stats-compact mb-12">${kpiCards}</div>
    ${chartHtml}`;
}

function renderAnalyticsModelsAndKeysModule() {
  const modelsBox = $('#ovAnaModelsModule');
  const keysBox = $('#ovAnaKeysModule');
  if (!analyticsData) return;

  if (modelsBox) {
    const models = Array.isArray(analyticsData.by_model) ? analyticsData.by_model : [];
    if (!models.length) {
      modelsBox.innerHTML = `<div class="field-heading">模型用量与花费</div><div class="desc">所选时间范围内暂无模型调用记录</div>`;
    } else {
      const rows = models.map(m => `<tr>
        <td class="ov-cell-name font-mono" title="${esc(m.name || '-')}">${esc(m.name || '-')}</td>
        <td>${fmtNum(m.requests || 0)}</td>
        <td class="${(m.requests && m.success / m.requests >= 0.9) ? 'green' : ''}">${pct(m.success || 0, m.requests || 0)}</td>
        <td class="${m.rate_limits > 0 ? 'red' : ''}">${fmtNum(m.rate_limits || 0)}</td>
        <td>${formatMs(m.avg_upstream_ttfb_ms)}</td>
        <td>${recordTokenCell(m, 'total_tokens')}</td>
        <td>${moneyCell(m.cost_usd, '$')}<div class="desc">${moneyCell(m.cost_cny, '¥')}</div></td>
      </tr>`).join('');
      modelsBox.innerHTML = `
        <div class="field-heading">模型用量与花费</div>
        <div class="table-wrap">
          <table class="stats-table">
            <thead>
              <tr>
                <th scope="col">模型名称</th>
                <th scope="col">请求</th>
                <th scope="col">成功率</th>
                <th scope="col">429</th>
                <th scope="col">平均首字</th>
                <th scope="col">Tokens</th>
                <th scope="col">花费</th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>`;
    }
  }

  if (keysBox) {
    const keys = Array.isArray(analyticsData.by_key) ? analyticsData.by_key : [];
    if (!keys.length) {
      keysBox.innerHTML = `<div class="field-heading">密钥与通道占比</div><div class="desc">所选时间范围内暂无统计数据</div>`;
    } else {
      const totalReqs = Math.max(1, keys.reduce((s, k) => s + Number(k.requests || 0), 0));
      const rows = keys.map(k => {
        const req = Number(k.requests || 0);
        const share = Math.round((req / totalReqs) * 100);
        const rawName = String(k.name || '公共服务');
        const isPublic = rawName.includes('公共') || rawName.includes('公开') || rawName.toLowerCase().includes('public') || rawName === '-';
        const badge = isPublic
          ? '<span class="pill pill-sm pill-gold pill-mr">公共</span>'
          : '<span class="pill pill-sm pill-blue pill-mr">个人</span>';
        return `<tr>
          <td class="ov-cell-name" title="${esc(rawName)}">${badge}${esc(rawName)}</td>
          <td>
            <div>${fmtNum(req)} <span class="desc">(${share}%)</span></div>
            <div class="key-share-track"><div class="key-share-fill" style="width:${Math.max(2, share)}%"></div></div>
          </td>
          <td>${pct(k.success || 0, req)}</td>
          <td>${recordTokenCell(k, 'total_tokens')}</td>
          <td>${moneyCell(k.cost_usd, '$')}</td>
        </tr>`;
      }).join('');
      keysBox.innerHTML = `
        <div class="field-heading">密钥与通道占比</div>
        <div class="table-wrap">
          <table class="stats-table">
            <thead>
              <tr>
                <th scope="col">密钥 / 接入通道</th>
                <th scope="col">调用占比</th>
                <th scope="col">成功率</th>
                <th scope="col">Tokens</th>
                <th scope="col">花费 USD</th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
        </div>`;
    }
  }
}

function nodeSortVal(r, key) {
  if (key === 'success_rate') {
    return r.requests ? (r.success / r.requests) : 0;
  }
  if (key === 'avg_ttfb') {
    return Number(r.avg_upstream_ttfb_ms || 0);
  }
  return Number(r[key] || 0);
}

function getFilteredSortedNodeRows() {
  let rows = (ovNodeRows || []).slice();
  if (anaHideLocked) rows = rows.filter(r => !r.locked);
  if (anaHideDisabled) rows = rows.filter(r => !r.disabled);
  const { key, desc } = byNodeSort;
  rows.sort((a, b) => {
    const va = nodeSortVal(a, key);
    const vb = nodeSortVal(b, key);
    if (va !== vb) return desc ? vb - va : va - vb;
    return (b.requests || 0) - (a.requests || 0);
  });
  return rows;
}

function sortByNode(key) {
  if (byNodeSort.key === key) {
    byNodeSort.desc = !byNodeSort.desc;
  } else {
    byNodeSort.key = key;
    byNodeSort.desc = true;
  }
  byNodePage = 1;
  renderAnalyticsNodesModule();
}

function setAnaNodeHide(kind, checked) {
  if (kind === 'locked') anaHideLocked = !!checked;
  else anaHideDisabled = !!checked;
  byNodePage = 1;
  renderAnalyticsNodesModule();
}

function renderOverviewNodeAddrCell(rawUri) {
  const addr = shortNodeAddr(rawUri);
  return addr
    ? `<div class="cell-ellipsis" title="${esc(addr)}"><code class="node-addr-code">${esc(addr)}</code></div>`
    : '<span class="desc">-</span>';
}

function renderOverviewNodeBadges(r) {
  return (r.locked ? ' <span class="pill pill-sm pill-gap pill-gold" title="已防删">防删</span>' : '') +
    (r.disabled ? ' <span class="integrity-note">(已禁用)</span>' : '');
}

function renderOverviewNodeActions(idx, r) {
  const canAct = !!r.raw_uri;
  const disabledAttr = canAct ? '' : 'disabled title="无法定位节点 URI"';
  const dimCls = canAct ? '' : ' btn-tone-dim';
  const lockBtn = r.locked
    ? `<button type="button" class="btn ghost btn-row btn-tone-gold" ${canAct ? '' : 'disabled'} onclick="ovToggleNodeLocked(${idx}, true)">解除防删</button>`
    : `<button type="button" class="btn ghost btn-row${dimCls}" ${disabledAttr} onclick="ovToggleNodeLocked(${idx}, false)">防删</button>`;
  const enBtn = r.disabled
    ? `<button type="button" class="btn ghost btn-row btn-tone-ok" ${canAct ? '' : 'disabled'} onclick="ovToggleNodeDisabled(${idx}, true)">启用</button>`
    : `<button type="button" class="btn ghost btn-row${dimCls}" ${disabledAttr} onclick="ovToggleNodeDisabled(${idx}, false)">禁用</button>`;
  return `${lockBtn} ${enBtn}`;
}

function renderAnalyticsNodesModule() {
  const box = $('#ovAnaNodesModule');
  if (!box) return;
  const allFiltered = getFilteredSortedNodeRows();
  const totalCount = (ovNodeRows || []).length;
  const hiddenCount = totalCount - allFiltered.length;

  const toolbarHtml = `
    <div class="req-toolbar">
      <div class="field-heading m-0">出口节点排行 <span class="desc">点击列头可排序</span></div>
      <div class="inline-controls">
        <label class="desc inline-check-label">
          <input type="checkbox" ${anaHideLocked ? 'checked' : ''} onchange="setAnaNodeHide('locked', this.checked)">隐藏防删
        </label>
        <label class="desc inline-check-label">
          <input type="checkbox" ${anaHideDisabled ? 'checked' : ''} onchange="setAnaNodeHide('disabled', this.checked)">隐藏禁用
        </label>
      </div>
    </div>`;

  if (!allFiltered.length) {
    box.innerHTML = `${toolbarHtml}<div class="desc">${totalCount ? '所有节点均已被当前过滤条件隐藏' : '选定时间窗口内暂无出口节点承载记录'}</div>`;
    return;
  }

  const totalPages = Math.max(1, Math.ceil(allFiltered.length / byNodeLimit));
  if (byNodePage > totalPages) byNodePage = totalPages;
  const start = (byNodePage - 1) * byNodeLimit;
  const pageRows = allFiltered.slice(start, start + byNodeLimit);

  const arrow = k => (byNodeSort.key === k ? (byNodeSort.desc ? ' ↓' : ' ↑') : '');
  const th = (label, k) => `<th scope="col" class="sortable nowrap" onclick="sortByNode('${k}')" title="点击排序">${label}${arrow(k)}</th>`;

  const body = pageRows.map((r, i) => {
    const idx = start + i;
    const nameHtml = r.name ? esc(r.name) : '<span class="desc">直连 / 未归属</span>';
    const hoverTitle = r.name || shortNodeAddr(r.raw_uri) || '';
    return `<tr>
      <td class="ov-cell-name" title="${esc(hoverTitle)}">${nameHtml}${renderOverviewNodeBadges(r)}</td>
      <td>${renderOverviewNodeAddrCell(r.raw_uri)}</td>
      <td>${fmtNum(r.requests || 0)}</td>
      <td class="green">${fmtNum(r.success || 0)}</td>
      <td class="red">${fmtNum(r.errors || 0)}</td>
      <td class="${r.rate_limits > 0 ? 'red' : ''}">${fmtNum(r.rate_limits || 0)}</td>
      <td>${pct(r.success || 0, r.requests || 0)}</td>
      <td>${formatMs(r.avg_upstream_ttfb_ms)}</td>
      <td>${recordTokenCell(r, 'total_tokens')}</td>
      <td class="nowrap">${renderOverviewNodeActions(idx, r)}</td>
    </tr>`;
  }).join('');

  box.innerHTML = `
    ${toolbarHtml}
    <div class="req-toolbar justify-end">
      <label for="byNodeLimitSelect" class="desc nowrap m-0">每页</label>
      <select id="byNodeLimitSelect" onchange="changeByNodeLimit(this.value)" class="w-auto m-0">
        ${[10, 20, 50, 100].map(n => `<option value="${n}" ${n === byNodeLimit ? 'selected' : ''}>${n}</option>`).join('')}
      </select>
      <span class="desc nowrap">条 · 共 ${totalCount} 个节点${hiddenCount > 0 ? `（已隐藏 ${hiddenCount}）` : ''}</span>
      <button type="button" class="btn ghost btn-row" onclick="goByNodePage(byNodePage-1)">上一页</button>
      <span class="desc">${byNodePage} / ${totalPages}</span>
      <button type="button" class="btn ghost btn-row" onclick="goByNodePage(byNodePage+1)">下一页</button>
    </div>
    <div class="table-wrap">
      <table class="stats-table">
        <thead>
          <tr>
            <th scope="col">节点名称</th>
            <th scope="col">节点地址</th>
            ${th('承载请求', 'requests')}
            ${th('成功', 'success')}
            ${th('失败', 'errors')}
            ${th('429', 'rate_limits')}
            ${th('成功率', 'success_rate')}
            ${th('平均首字', 'avg_ttfb')}
            <th scope="col">Tokens</th>
            <th scope="col">管控操作</th>
          </tr>
        </thead>
        <tbody>${body}</tbody>
      </table>
    </div>`;
}

async function ovToggleNodeLocked(idx, locked) {
  const row = getFilteredSortedNodeRows()[idx];
  if (!row || !row.raw_uri) return;
  try {
    await API.nodes.lock([row.raw_uri], !locked);
    toast(!locked ? '已添加防删锁' : '已解除防删锁', 'ok');
    row.locked = !locked;
    renderAnalyticsNodesModule();
  } catch (e) {
    toast('操作失败: ' + e.message, 'err');
  }
}

async function ovToggleNodeDisabled(idx, disabled) {
  const row = getFilteredSortedNodeRows()[idx];
  if (!row || !row.raw_uri) return;
  try {
    if (disabled) {
      await API.nodes.batchEnable([row.raw_uri]);
      toast('已启用该节点', 'ok');
    } else {
      await API.nodes.batchDisable([row.raw_uri]);
      toast('已禁用该节点', 'ok');
    }
    row.disabled = !disabled;
    renderAnalyticsNodesModule();
  } catch (e) {
    toast('操作失败: ' + e.message, 'err');
  }
}

function changeByNodeLimit(v) {
  byNodeLimit = Number(v);
  byNodePage = 1;
  renderAnalyticsNodesModule();
}

function goByNodePage(p) {
  if (p < 1) return;
  byNodePage = p;
  renderAnalyticsNodesModule();
}

function formatMs(ms) {
  return ms ? (Number(ms) / 1000).toFixed(2) + 's' : '-';
}

function fmtNum(n) {
  n = Number(n || 0);
  if (n >= 1e9) return (n / 1e9).toFixed(2) + 'B';
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}

function pct(a, b) {
  if (!b) return '0%';
  return Math.round((a / b) * 100) + '%';
}

async function resetStats() {
  showConfirm({
    title: '清空全部统计记录',
    message: '确定清空全部历史请求与用量统计记录吗？此操作不可恢复。',
    confirmText: '确认清空',
    danger: true,
  }, async () => {
    try {
      await API.stats.reset();
      toast('已清空统计', 'ok');
      if (ovCurrentTab === 'summary') loadAnalyticsSummary();
      loadOverview();
    } catch (e) {
      toast('清空失败: ' + e.message, 'err');
    }
  });
}
