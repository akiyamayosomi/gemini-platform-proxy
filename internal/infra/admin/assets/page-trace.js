// 记录追踪：统一运维排查中心，支持单条深度追踪（记录编号 / req_id）、IP/CIDR 四源全景、身份与项目、出口节点与全局条件组合检索

const recordTraceState = {
  loading: false,
  query: '',
  mode: 'auto',
  range: 'all',
  explicitRangeAll: false,
  fromTime: '',
  toTime: '',
  fromTs: 0,
  toTs: 0,
  outcome: '',
  onlyFailed: false,
  statusCode: '',
  model: '',
  errorQ: '',
  includeNoise: false,
  ipSectionTab: 'all',
  limit: 50,
  offset: 0,
  pendingQuery: '',
  pendingMode: '',
  pendingOpts: null,
  data: null,
  error: '',
  gen: 0,
  abort: null,
  backContext: null,
  payloadCache: new Map(),
  copyDelegateBound: false,
};

const TRACE_INTEGRITY_LABELS = {
  complete: '完整',
  length: '长度受限',
  content_filter: '内容拦截',
  tool_calls: '工具调用',
  empty: '空回复',
  incomplete: '未收尾',
  canceled: '已取消',
};

const TRACE_DISCORD_STATUS_LABELS = {
  active: { label: '正常', cls: 'pill-ok' },
  revoked: { label: '已吊销', cls: 'pill-gold' },
  denied: { label: '未通过', cls: 'pill-err' },
  banned: { label: '已拉黑', cls: 'pill-err' },
  expired: { label: '已过期', cls: 'pill-dim' },
};

const TRACE_DISCORD_EVENT_LABELS = {
  login: '验证通过',
  login_ok: '验证通过',
  login_success: '验证通过',
  oauth_login_ok: '验证通过',
  login_denied: '验证拒绝',
  login_failed: '验证失败',
  oauth_login_denied: '验证拒绝',
  logout: '退出登录',
  self_rotate: '作废旧代理密码',
  rotate_pass: '作废旧代理密码',
  admin_revoke: '后台要求重验',
  user_revoked: '后台要求重验',
  admin_ban: '后台拉黑',
  user_banned: '后台拉黑',
  admin_unban: '后台解除拉黑',
  user_unbanned: '后台解除拉黑',
  admin_note: '修改用户备注',
  admin_reset_projects: '清空项目计数',
  admin_refresh_user: '刷新用户状态',
  admin_refresh_demote: '刷新降级作废',
  admin_refresh_all: '全员刷新状态',
  admin_revoke_all: '全员代理密码失效',
  revoke_all: '全员代理密码失效',
  admin_apply_pass_ttl: '批量应用有效期',
  pass_rejected: '代理密码校验拒绝',
  project_limit_exceeded: '超出项目数上限',
  concurrent_limit_exceeded: '超出并发上限',
};

const TRACE_BLOCK_CAT_META = {
  auth: { label: '鉴权失败', cls: 'pill-gold' },
  discord: { label: 'Discord 拦截', cls: 'pill-blue' },
  ip_blacklist: { label: 'IP 黑名单', cls: 'pill-err' },
  probe: { label: '探测拦截', cls: 'pill-err' },
  rate_limit: { label: '全局并发', cls: 'pill-gold' },
  noise: { label: '噪音（404/405）', cls: 'pill-dim' },
};

const TRACE_RACE_OUTCOME_META = {
  win: { label: '胜出', cls: 'pill-ok' },
  success: { label: '成功', cls: 'pill-ok' },
  lost: { label: '落败', cls: 'pill-dim' },
  collect: { label: '收集', cls: 'pill-dim' },
  rate_limit: { label: '429 限流', cls: 'pill-gold' },
  '429': { label: '429 限流', cls: 'pill-gold' },
  timeout: { label: '超时', cls: 'pill-err' },
  error: { label: '失败', cls: 'pill-err' },
  canceled: { label: '已取消', cls: 'pill-dim' },
};

const TRACE_MODE_LABELS = {
  auto: '自动识别',
  record: '记录编号 / req_id',
  record_id: '记录编号',
  req_id: '请求 ID',
  ip: '来源 IP / 网段',
  project_id: '项目 ID',
  nickname: '昵称 / Discord ID',
  node: '出口节点',
  global: '全局条件筛选',
};

const TRACE_KIND_LABELS = {
  ip: 'IP / 网段四源全景',
  identity: '身份与项目查询',
  node: '出口节点请求查询',
  global: '全局条件筛选结果',
};

const TRACE_RANGE_LABELS = {
  all: '全部时间',
  '1h': '近 1 小时',
  '24h': '近 24 小时',
  '7d': '近 7 天',
  '30d': '近 30 天',
  custom: '自定义时间',
};

const TRACE_OUTCOME_LABELS = {
  '': '全部状态',
  failed: '仅失败',
  upstream_failed: '仅上游失败',
  intercepted: '仅请求非法',
  canceled: '仅取消 499',
};

const TRACE_MODE_PLACEHOLDERS = {
  auto: '输入 #记录编号、req_id、IP / CIDR、项目 ID、昵称或节点名（全局筛选可留空）…',
  record_id: '输入记录编号（如 #12345 或 12345）或 24 位 req_id…',
  ip: '输入单个 IPv4/IPv6（如 203.0.113.10）或 CIDR 网段（如 198.51.100.0/24）…',
  project_id: '输入 Google Cloud Project ID 或关键词…',
  nickname: '输入项目昵称、Discord 昵称、用户名或 Discord ID…',
  node: '输入出口节点名称或地址关键词（如 JP-01）…',
  global: '可留空；通过下方时间范围、状态、状态码、模型与错误词组合检索全站记录…',
};

const TRACE_LIST_KINDS = new Set(['ip', 'identity', 'node', 'global']);

function normalizeTraceUiMode(rawMode) {
  const m = String(rawMode || '').trim().toLowerCase();
  if (m === 'record' || m === 'record_id' || m === 'req_id') return 'record_id';
  if (m === 'ip' || m === 'project_id' || m === 'nickname' || m === 'node' || m === 'global') return m;
  return 'auto';
}

function resolveTraceRequestMode(uiMode, q) {
  const m = String(uiMode || '').trim().toLowerCase();
  if (m === 'ip' || m === 'project_id' || m === 'nickname' || m === 'node' || m === 'global' || m === 'req_id') {
    return m;
  }
  if (m === 'record' || m === 'record_id') {
    return /^#?\d+$/.test(String(q || '').trim()) ? 'record_id' : 'req_id';
  }
  return 'auto';
}

function traceDateTimeLocalFromUnix(sec) {
  if (typeof unixToAppDatetimeLocal === 'function') {
    return unixToAppDatetimeLocal(sec);
  }
  const n = Number(sec);
  if (!Number.isFinite(n) || n <= 0) return '';
  const d = new Date((n >= 1e12 ? n : n * 1000));
  if (Number.isNaN(d.getTime())) return '';
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  }).formatToParts(d);
  const m = Object.fromEntries(parts.map(p => [p.type, p.value]));
  const hr = m.hour === '24' ? '00' : m.hour;
  return `${m.year}-${m.month}-${m.day}T${hr}:${m.minute}`;
}

function traceParseDateTimeLocalToUnix(raw) {
  if (typeof appDatetimeLocalToUnix === 'function') {
    return appDatetimeLocalToUnix(raw);
  }
  const s = String(raw || '').trim();
  if (!s) return 0;
  const ms = Date.parse(s);
  if (!Number.isFinite(ms) || ms <= 0) return 0;
  return Math.floor(ms / 1000);
}

function traceFormatRate(success, total, intercepted = 0) {
  const s = Math.max(0, Number(success) || 0);
  const t = Math.max(0, Number(total) || 0);
  const ic = Math.max(0, Number(intercepted) || 0);
  const denom = Math.max(0, t - ic);
  if (denom <= 0) return '-';
  const rate = Math.min(100, (s / denom) * 100);
  return rate.toFixed(1) + '%';
}

function traceFormatDiscordEventType(rawType) {
  if (typeof formatDiscordEventType === 'function') {
    return formatDiscordEventType(rawType);
  }
  const key = String(rawType || '').trim();
  return TRACE_DISCORD_EVENT_LABELS[key] || key || '-';
}

function setPendingRecordTraceQuery(qOrOpts, mode) {
  if (qOrOpts && typeof qOrOpts === 'object') {
    const clean = Object.assign({}, qOrOpts);
    recordTraceState.pendingOpts = clean;
    recordTraceState.pendingQuery = String(clean.q ?? '').trim();
    recordTraceState.pendingMode = String(clean.mode ?? '').trim();
  } else {
    const q = String(qOrOpts ?? '').trim();
    const m = String(mode ?? '').trim();
    recordTraceState.pendingOpts = (q || m) ? { q, mode: m } : null;
    recordTraceState.pendingQuery = q;
    recordTraceState.pendingMode = m;
  }
  if (typeof window !== 'undefined') {
    window._pendingRecordTraceOpts = recordTraceState.pendingOpts;
    window._pendingRecordTraceQuery = recordTraceState.pendingQuery;
    window._pendingRecordTraceMode = recordTraceState.pendingMode;
  }
}

function syncTraceSearchControlsUI() {
  const uiMode = normalizeTraceUiMode(recordTraceState.mode);
  const modeSel = $('#traceModeSelect');
  if (modeSel) modeSel.value = uiMode;

  const input = $('#traceQueryInput');
  if (input) {
    input.placeholder = TRACE_MODE_PLACEHOLDERS[uiMode] || TRACE_MODE_PLACEHOLDERS.auto;
  }

  const rangeSel = $('#traceRangeSelect');
  if (rangeSel) rangeSel.value = recordTraceState.range || 'all';
  const customWrap = $('#traceCustomTimeWrap');
  if (customWrap && customWrap.classList) {
    customWrap.classList.toggle('hidden', recordTraceState.range !== 'custom');
  }
  const fromEl = $('#traceFromTime');
  if (fromEl) fromEl.value = recordTraceState.fromTime || '';
  const toEl = $('#traceToTime');
  if (toEl) toEl.value = recordTraceState.toTime || '';

  const outcomeSel = $('#traceOutcomeSelect');
  if (outcomeSel) {
    outcomeSel.value = recordTraceState.outcome || (recordTraceState.onlyFailed ? 'failed' : '');
  }
  const legacyFailedChk = $('#traceOnlyFailedCheck');
  if (legacyFailedChk) {
    legacyFailedChk.checked = !!(recordTraceState.onlyFailed || recordTraceState.outcome === 'failed');
  }
  const codeEl = $('#traceStatusCodeInput');
  if (codeEl) codeEl.value = recordTraceState.statusCode || '';
  const modelEl = $('#traceModelFilterInput');
  if (modelEl) modelEl.value = recordTraceState.model || '';
  const errEl = $('#traceErrorKeywordInput');
  if (errEl) errEl.value = recordTraceState.errorQ || '';
}

function readTraceFiltersFromDOM() {
  const rangeSel = $('#traceRangeSelect');
  const fromEl = $('#traceFromTime');
  const toEl = $('#traceToTime');
  const outcomeSel = $('#traceOutcomeSelect');
  const legacyFailedChk = $('#traceOnlyFailedCheck');
  const codeEl = $('#traceStatusCodeInput');
  const modelEl = $('#traceModelFilterInput');
  const errEl = $('#traceErrorKeywordInput');

  const range = rangeSel && rangeSel.value ? String(rangeSel.value).trim() : (recordTraceState.range || 'all');
  const fromTime = fromEl ? String(fromEl.value || '').trim() : (recordTraceState.fromTime || '');
  const toTime = toEl ? String(toEl.value || '').trim() : (recordTraceState.toTime || '');
  const fromTs = range === 'custom' ? traceParseDateTimeLocalToUnix(fromTime) : 0;
  const toTs = range === 'custom' ? traceParseDateTimeLocalToUnix(toTime) : 0;

  let outcome = outcomeSel ? String(outcomeSel.value || '').trim() : (recordTraceState.outcome || '');
  let onlyFailed = false;
  if (!outcome && legacyFailedChk && legacyFailedChk.checked) {
    onlyFailed = true;
    outcome = 'failed';
  } else if (outcome === 'failed') {
    onlyFailed = true;
  }

  const statusCode = codeEl ? String(codeEl.value ?? '').trim() : (recordTraceState.statusCode || '');
  const model = modelEl ? String(modelEl.value ?? '').trim() : (recordTraceState.model || '');
  const errorQ = errEl ? String(errEl.value ?? '').trim() : (recordTraceState.errorQ || '');

  return { range, fromTime, toTime, fromTs, toTs, outcome, onlyFailed, statusCode, model, errorQ };
}

function hasActiveTraceFilters(filters) {
  if (!filters) return false;
  return !!(
    (filters.range && filters.range !== 'all' && filters.range !== 'custom') ||
    (filters.fromTs > 0) ||
    (filters.toTs > 0) ||
    filters.outcome ||
    filters.onlyFailed ||
    filters.statusCode ||
    filters.model ||
    filters.errorQ
  );
}

function onTraceModeSelectChange() {
  const modeSel = $('#traceModeSelect');
  recordTraceState.mode = modeSel ? normalizeTraceUiMode(modeSel.value) : 'auto';
  syncTraceSearchControlsUI();
}

function onTraceRangeSelectChange() {
  const rangeSel = $('#traceRangeSelect');
  recordTraceState.range = rangeSel ? String(rangeSel.value || 'all') : 'all';
  recordTraceState.explicitRangeAll = (recordTraceState.range === 'all');
  if (recordTraceState.range !== 'custom') {
    recordTraceState.fromTime = '';
    recordTraceState.toTime = '';
    recordTraceState.fromTs = 0;
    recordTraceState.toTs = 0;
  }
  syncTraceSearchControlsUI();
  if (recordTraceState.range !== 'custom') {
    onTraceFilterChange();
  }
}

function onTraceFilterChange() {
  const f = readTraceFiltersFromDOM();
  recordTraceState.range = f.range;
  recordTraceState.fromTime = f.fromTime;
  recordTraceState.toTime = f.toTime;
  recordTraceState.fromTs = f.fromTs;
  recordTraceState.toTs = f.toTs;
  recordTraceState.outcome = f.outcome;
  recordTraceState.onlyFailed = f.onlyFailed;
  recordTraceState.statusCode = f.statusCode;
  recordTraceState.model = f.model;
  recordTraceState.errorQ = f.errorQ;

  if (recordTraceState.data && TRACE_LIST_KINDS.has(recordTraceState.data.kind)) {
    recordTraceState.offset = 0;
    runRecordTraceSearch(recordTraceState.query, {
      mode: recordTraceState.mode,
      offset: 0,
      limit: recordTraceState.limit,
    });
  }
}

function resetRecordTraceFilters() {
  recordTraceState.range = 'all';
  recordTraceState.explicitRangeAll = false;
  recordTraceState.fromTime = '';
  recordTraceState.toTime = '';
  recordTraceState.fromTs = 0;
  recordTraceState.toTs = 0;
  recordTraceState.outcome = '';
  recordTraceState.onlyFailed = false;
  recordTraceState.statusCode = '';
  recordTraceState.model = '';
  recordTraceState.errorQ = '';
  recordTraceState.includeNoise = false;
  recordTraceState.offset = 0;
  syncTraceSearchControlsUI();
  if (recordTraceState.data && TRACE_LIST_KINDS.has(recordTraceState.data.kind) && (recordTraceState.query || recordTraceState.mode === 'global')) {
    runRecordTraceSearch(recordTraceState.query, {
      mode: recordTraceState.mode,
      offset: 0,
      limit: recordTraceState.limit,
    });
  }
}

function setTraceIPSectionTab(tab) {
  const valid = ['all', 'active', 'records', 'blocks', 'discord'].includes(tab) ? tab : 'all';
  recordTraceState.ipSectionTab = valid;
  if (recordTraceState.data && recordTraceState.data.kind === 'ip') {
    renderRecordTraceResult();
  }
}

function toggleTraceIPIncludeNoise(checked) {
  recordTraceState.includeNoise = !!checked;
  if (recordTraceState.data && recordTraceState.data.kind === 'ip') {
    runRecordTraceSearch(recordTraceState.query, {
      mode: 'ip',
      includeNoise: recordTraceState.includeNoise,
      offset: recordTraceState.offset,
      limit: recordTraceState.limit,
    });
  }
}

function refreshActiveTraceAfterIPMutation() {
  if (recordTraceState.backContext) {
    recordTraceState.backContext.stale = true;
  }
  if (!recordTraceState.query && recordTraceState.mode !== 'global') return;
  if (recordTraceState.data && TRACE_LIST_KINDS.has(recordTraceState.data.kind)) {
    runRecordTraceSearch(recordTraceState.query, {
      mode: recordTraceState.mode,
      offset: recordTraceState.offset,
      limit: recordTraceState.limit,
      includeNoise: recordTraceState.includeNoise,
    });
    return;
  }
  runRecordTraceSearch(recordTraceState.query, {
    preserveBackContext: !!recordTraceState.backContext,
    forceMode: recordTraceState.data && recordTraceState.data.query ? recordTraceState.data.query.mode : undefined,
  });
}

function bindRecordTraceEvents() {
  if (recordTraceState.copyDelegateBound) return;
  const container = $('#traceResultContainer');
  if (!container || typeof container.addEventListener !== 'function') return;
  recordTraceState.copyDelegateBound = true;
  container.addEventListener('click', (e) => {
    const t = e && e.target;
    if (!t || typeof t.closest !== 'function') return;
    const backBtn = t.closest('button[data-trace-back-identity]');
    if (backBtn) {
      returnToIdentityTraceList();
      return;
    }
    const drillBtn = t.closest('button[data-trace-drill-q]');
    if (drillBtn && drillBtn.dataset) {
      const targetQ = String(drillBtn.dataset.traceDrillQ || '').trim();
      if (targetQ) drillDownRecordTrace(targetQ);
      return;
    }
    const ipTabBtn = t.closest('button[data-trace-ip-tab]');
    if (ipTabBtn && ipTabBtn.dataset) {
      setTraceIPSectionTab(ipTabBtn.dataset.traceIpTab || 'all');
      return;
    }
    const expandRangeBtn = t.closest('button[data-trace-expand-range]');
    if (expandRangeBtn && expandRangeBtn.dataset) {
      const nextRange = String(expandRangeBtn.dataset.traceExpandRange || 'all').trim();
      recordTraceState.range = nextRange;
      recordTraceState.explicitRangeAll = (nextRange === 'all');
      recordTraceState.offset = 0;
      syncTraceSearchControlsUI();
      runRecordTraceSearch(recordTraceState.query, {
        mode: recordTraceState.mode,
        range: nextRange,
        explicitRangeAll: nextRange === 'all',
        offset: 0,
        limit: recordTraceState.limit,
      });
      return;
    }
    const identityBtn = t.closest('button[data-trace-identity-q], button[data-trace-jump-q]');
    if (identityBtn && identityBtn.dataset) {
      const iq = String(identityBtn.dataset.traceIdentityQ || identityBtn.dataset.traceJumpQ || '').trim();
      const imode = String(identityBtn.dataset.traceIdentityMode || identityBtn.dataset.traceJumpMode || 'auto').trim();
      if (iq) {
        recordTraceState.backContext = null;
        recordTraceState.mode = normalizeTraceUiMode(imode);
        recordTraceState.offset = 0;
        recordTraceState.ipSectionTab = 'all';
        syncTraceSearchControlsUI();
        runRecordTraceSearch(iq, {
          mode: imode,
          offset: 0,
          limit: recordTraceState.limit,
        });
      }
      return;
    }
    const pageBtn = t.closest('button[data-trace-page]');
    if (pageBtn && pageBtn.dataset && !pageBtn.disabled) {
      const nextPage = Number(pageBtn.dataset.tracePage);
      if (Number.isFinite(nextPage) && nextPage >= 1) {
        goIdentityTracePage(nextPage);
      }
      return;
    }
    const copyBtn = t.closest('button[data-trace-copy-key]');
    if (copyBtn && copyBtn.dataset) {
      const key = copyBtn.dataset.traceCopyKey;
      const text = recordTraceState.payloadCache.get(key);
      if (text !== undefined && typeof copyText === 'function') {
        copyText(text, copyBtn);
      }
      return;
    }
    const copyDirectBtn = t.closest('button[data-trace-copy-text]');
    if (copyDirectBtn && copyDirectBtn.dataset) {
      const text = copyDirectBtn.dataset.traceCopyText;
      if (text && typeof copyText === 'function') {
        copyText(text, copyDirectBtn);
      }
      return;
    }
    const jumpBtn = t.closest('button[data-trace-discord-uid]');
    if (jumpBtn && jumpBtn.dataset) {
      const uid = jumpBtn.dataset.traceDiscordUid;
      if (uid && typeof openDiscordUserSearch === 'function') {
        openDiscordUserSearch(uid);
      }
      return;
    }
    const blockBtn = t.closest('button[data-trace-block-ip]');
    if (blockBtn && blockBtn.dataset) {
      const targetIp = blockBtn.dataset.traceBlockIp;
      const defaultNote = blockBtn.dataset.traceBlockNote || '';
      if (targetIp && typeof openQuickBlockIPModal === 'function') {
        openQuickBlockIPModal(targetIp, defaultNote, () => {
          refreshActiveTraceAfterIPMutation();
        });
      }
      return;
    }
    const unblockBtn = t.closest('button[data-trace-unblock-ip]');
    if (unblockBtn && unblockBtn.dataset) {
      const targetIp = unblockBtn.dataset.traceUnblockIp;
      if (targetIp) {
        traceUnblockClientIP(targetIp);
      }
    }
  });
  container.addEventListener('change', (e) => {
    const t = e && e.target;
    if (!t) return;
    if (t.id === 'traceIPIncludeNoiseCheck') {
      toggleTraceIPIncludeNoise(!!t.checked);
    }
  });
}

function traceResolveClientIP(data) {
  const idInfo = (data && data.identity && typeof data.identity === 'object') ? data.identity : {};
  const rec = data && data.record;
  const act = data && data.active;
  return String(idInfo.client_ip || (rec && rec.client_ip) || (act && act.client_ip) || '').trim();
}

function traceUnblockClientIP(targetIp) {
  const cleanIp = String(targetIp || '').trim();
  if (!cleanIp) return;
  const onDone = () => {
    refreshActiveTraceAfterIPMutation();
  };
  if (typeof unblockIPWithConfirm === 'function') {
    unblockIPWithConfirm(cleanIp, onDone);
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
      onDone();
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

function onRecordTraceTabShown() {
  bindRecordTraceEvents();
  let pendingOpts = recordTraceState.pendingOpts;
  if (!pendingOpts && typeof window !== 'undefined' && window._pendingRecordTraceOpts) {
    pendingOpts = window._pendingRecordTraceOpts;
  }
  if (!pendingOpts) {
    let pending = recordTraceState.pendingQuery;
    let pendingMode = recordTraceState.pendingMode;
    if (!pending && typeof window !== 'undefined' && window._pendingRecordTraceQuery) {
      pending = String(window._pendingRecordTraceQuery).trim();
    }
    if (!pendingMode && typeof window !== 'undefined' && window._pendingRecordTraceMode) {
      pendingMode = String(window._pendingRecordTraceMode).trim();
    }
    if (pending || pendingMode) {
      pendingOpts = { q: pending, mode: pendingMode };
    }
  }

  recordTraceState.pendingOpts = null;
  recordTraceState.pendingQuery = '';
  recordTraceState.pendingMode = '';
  if (typeof window !== 'undefined') {
    window._pendingRecordTraceOpts = null;
    window._pendingRecordTraceQuery = '';
    window._pendingRecordTraceMode = '';
  }

  if (pendingOpts) {
    const q = String(pendingOpts.q ?? '').trim();
    const rawMode = String(pendingOpts.mode ?? '').trim();
    recordTraceState.backContext = null;
    recordTraceState.mode = rawMode ? normalizeTraceUiMode(rawMode) : 'auto';
    recordTraceState.range = pendingOpts.range ? String(pendingOpts.range) : ((pendingOpts.from_ts || pendingOpts.to_ts) ? 'custom' : 'all');
    recordTraceState.explicitRangeAll = (pendingOpts.range === 'all');
    recordTraceState.fromTs = Number(pendingOpts.from_ts) || 0;
    recordTraceState.toTs = Number(pendingOpts.to_ts) || 0;
    recordTraceState.fromTime = recordTraceState.fromTs > 0 ? traceDateTimeLocalFromUnix(recordTraceState.fromTs) : '';
    recordTraceState.toTime = recordTraceState.toTs > 0 ? traceDateTimeLocalFromUnix(recordTraceState.toTs) : '';
    recordTraceState.outcome = pendingOpts.outcome ? String(pendingOpts.outcome) : (pendingOpts.only_failed ? 'failed' : '');
    recordTraceState.onlyFailed = !!(pendingOpts.only_failed || recordTraceState.outcome === 'failed');
    recordTraceState.statusCode = pendingOpts.status_code != null ? String(pendingOpts.status_code).trim() : '';
    recordTraceState.model = pendingOpts.model ? String(pendingOpts.model).trim() : '';
    recordTraceState.errorQ = pendingOpts.error_q ? String(pendingOpts.error_q).trim() : '';
    recordTraceState.includeNoise = !!pendingOpts.include_noise;
    recordTraceState.ipSectionTab = 'all';
    recordTraceState.offset = Number(pendingOpts.offset) || 0;
    if (pendingOpts.limit) recordTraceState.limit = Number(pendingOpts.limit) || 50;

    syncTraceSearchControlsUI();
    const input = $('#traceQueryInput');
    if (input) input.value = q;

    runRecordTraceSearch(q, {
      mode: rawMode || 'auto',
      range: recordTraceState.range,
      explicitRangeAll: recordTraceState.explicitRangeAll,
      fromTs: recordTraceState.fromTs,
      toTs: recordTraceState.toTs,
      outcome: recordTraceState.outcome,
      onlyFailed: recordTraceState.onlyFailed,
      statusCode: recordTraceState.statusCode,
      model: recordTraceState.model,
      errorQ: recordTraceState.errorQ,
      includeNoise: recordTraceState.includeNoise,
      offset: recordTraceState.offset,
      limit: recordTraceState.limit,
    });
    return;
  }

  syncTraceSearchControlsUI();
  if (!recordTraceState.data && !recordTraceState.loading && !recordTraceState.error) {
    renderRecordTraceResult();
  }
}

function traceFmtTime(sec) {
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

function traceFmtMs(ms) {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0) return '-';
  if (n < 1000) return `${Math.round(n)} ms`;
  return `${(n / 1000).toFixed(2)}s (${Math.round(n)} ms)`;
}

function traceFmtShortMs(ms) {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0) return '-';
  if (n < 1000) return `${Math.round(n)} ms`;
  return `${(n / 1000).toFixed(2)}s`;
}

function traceFmtMoney(usd, cny, rate) {
  const fmtOne = (val, sym) => {
    if (val === null || val === undefined || val === '' || !Number.isFinite(Number(val))) return '-';
    if (typeof renderCurrencyHtml === 'function') return renderCurrencyHtml(val, sym);
    return esc(sym + Number(val).toFixed(4));
  };
  const usdHtml = fmtOne(usd, '$');
  const cnyHtml = fmtOne(cny, '¥');
  const ratePart = (rate !== null && rate !== undefined && Number.isFinite(Number(rate)))
    ? ` <span class="desc">（汇率 ${esc(Number(rate).toFixed(4))}）</span>`
    : '';
  return `${usdHtml} / ${cnyHtml}${ratePart}`;
}

function traceSafeNodeHost(uri) {
  const raw = String(uri || '').trim();
  if (!raw) return '';
  try {
    if (raw.startsWith('vmess://')) {
      const b64 = raw.slice(8).split(/[?#]/)[0];
      const decoded = typeof atob === 'function' ? atob(b64.replace(/-/g, '+').replace(/_/g, '/')) : '';
      const info = decoded ? JSON.parse(decoded) : null;
      return info && info.add ? (info.add + (info.port ? ':' + info.port : '')) : '';
    }
    const u = new URL(raw);
    return u.hostname + (u.port ? ':' + u.port : '');
  } catch (_) {
    return '';
  }
}

function traceResolveAuditMap(rec) {
  if (!rec || typeof rec !== 'object') return {};
  if (rec.audit_fields && typeof rec.audit_fields === 'object' && !Array.isArray(rec.audit_fields)) {
    return rec.audit_fields;
  }
  if (rec.tool_transport_audit && typeof rec.tool_transport_audit === 'string') {
    try {
      const parsed = JSON.parse(rec.tool_transport_audit);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) return parsed;
    } catch (_) {}
  }
  return {};
}

function traceCollectPolicyTags(rec, act, audit) {
  const tags = [];
  const src = rec || act || {};
  if (src.personal_direct === true) {
    tags.push({ text: '个人服务', cls: 'pill-blue' });
  } else if (src.personal_direct === false) {
    tags.push({ text: '公共服务', cls: 'pill-gold' });
  }
  if (src.local_intercept === true) {
    tags.push({ text: '未发往上游', cls: 'pill-gold' });
  }
  if (src.channel === 'express') {
    tags.push({ text: 'Express 通道', cls: 'pill-dim' });
  }
  if (audit.takeover_mode === true || (act && act.takeover_mode === true)) {
    tags.push({ text: '接管模式', cls: 'pill-gold' });
  }
  if (src.streaming === true) {
    tags.push({ text: '流式请求', cls: 'pill-dim' });
  } else if (src.streaming === false) {
    tags.push({ text: '非流式请求', cls: 'pill-dim' });
  }
  if (src.response_mode) {
    tags.push({ text: `回应：${src.response_mode}`, cls: 'pill-dim' });
  }
  if (src.anti_truncate) {
    const trans = src.anti_truncate_transport ? ` (${src.anti_truncate_transport})` : '';
    tags.push({ text: `抗截断${trans}`, cls: 'pill-blue' });
  }
  if (audit.enabled) {
    if (audit.restored) tags.push({ text: '工具正文已还原', cls: 'pill-ok' });
    else if (audit.plain_fallback) tags.push({ text: '普通正文回退', cls: 'pill-gold' });
    else if (audit.call_received) tags.push({ text: '收到工具未还原', cls: 'pill-err' });
  } else if (src.anti_truncate && audit.skip_reason) {
    tags.push({ text: `未注入工具 (${audit.skip_reason})`, cls: 'pill-dim' });
  }
  if (src.continuation_triggered) {
    tags.push({ text: `长解码续传 (${Number(src.continuation_segments) || 1} 段)`, cls: 'pill-blue' });
  }
  const thinking = audit.thinking_strength || (act && act.thinking_strength) || '';
  if (thinking) {
    tags.push({ text: `思考强度：${thinking}`, cls: 'pill-dim' });
  }
  if (audit.search_grounding || (act && act.search_grounding)) {
    tags.push({ text: '联网搜索', cls: 'pill-blue' });
  }
  if (audit.priority_headers === true || (act && act.priority_headers === true)) {
    tags.push({ text: 'Shared Priority', cls: 'pill-dim' });
  }
  if (audit.thought_keepalive || (act && act.thought_keepalive)) {
    tags.push({ text: '思考保活剥离', cls: 'pill-dim' });
  }
  if (audit.signature_fallback || (act && act.signature_fallback)) {
    tags.push({ text: '缺签自动补齐', cls: 'pill-dim' });
  }
  if (audit.outbound_mode || (act && act.outbound_mode)) {
    const m = audit.outbound_mode || (act && act.outbound_mode);
    tags.push({ text: `出站：${m === 'proxy' ? '代理池' : (m === 'direct' ? '直连' : m)}`, cls: 'pill-dim' });
  }
  if (audit.api_protocol || (act && act.api_protocol)) {
    tags.push({ text: `协议：${audit.api_protocol || act.api_protocol}`, cls: 'pill-dim' });
  }
  if (audit.last_express_project) {
    const grp = audit.last_express_group ? ` 第 ${audit.last_express_group} 组` : '';
    tags.push({ text: `Express 项目：${audit.last_express_project}${grp}`, cls: 'pill-dim' });
  }
  return tags;
}

function traceResolveRecordRowStatusBadge(rec) {
  if (!rec) return { label: '-', cls: 'pill-dim' };
  if (rec.local_intercept) {
    const code = Number(rec.status_code) || 0;
    return { label: code ? `请求非法 (${code})` : '请求非法', cls: 'pill-gold' };
  }
  if (rec.integrity === 'canceled' || Number(rec.status_code) === 499) {
    return { label: '已取消 (499)', cls: 'pill-dim' };
  }
  if (rec.success) {
    return { label: '成功', cls: 'pill-ok' };
  }
  const reason = String(rec.error_reason || '').toLowerCase();
  if (reason.includes('cancel') || reason.includes('取消')) {
    return { label: '已取消', cls: 'pill-dim' };
  }
  const code = Number(rec.status_code) || 0;
  return { label: code ? `失败 (${code})` : '失败', cls: 'pill-err' };
}

function traceResolveStatusBadge(data) {
  const rec = data && data.record;
  const act = data && data.active;
  if (data && data.in_flight && (!rec || (act && act.success === null))) {
    return { label: '进行中', cls: 'pill-blue' };
  }
  if (rec) {
    if (rec.local_intercept) return { label: '请求非法', cls: 'pill-gold' };
    if (rec.integrity === 'canceled') return { label: '已取消', cls: 'pill-dim' };
    if (rec.success) return { label: '成功', cls: 'pill-ok' };
    const reason = String(rec.error_reason || '').toLowerCase();
    if (reason.includes('cancel') || reason.includes('取消')) return { label: '已取消', cls: 'pill-dim' };
    return { label: '失败', cls: 'pill-err' };
  }
  if (act) {
    if (act.success === true) return { label: '成功', cls: 'pill-ok' };
    if (act.success === false) return { label: '失败', cls: 'pill-err' };
    return { label: '进行中', cls: 'pill-blue' };
  }
  return { label: '仅关联日志', cls: 'pill-dim' };
}

function traceRegisterCopyPayload(key, rawText) {
  recordTraceState.payloadCache.set(key, String(rawText ?? ''));
  return key;
}

function traceRenderBackToIdentityBar() {
  const back = recordTraceState.backContext;
  if (!back) return '';
  const limit = Math.max(1, Number(back.limit) || 50);
  const page = Math.floor((Number(back.offset) || 0) / limit) + 1;
  const total = Number(back.data && back.data.total) || 0;
  const kindLabel = TRACE_KIND_LABELS[back.data && back.data.kind] || '查询列表';
  const targetDesc = back.query ? `「${back.query}」的${kindLabel}` : kindLabel;
  return `<div class="card glass trace-back-bar mb-14px">
    <button type="button" class="btn ghost btn-compact" id="btnTraceBackToIdentity" data-trace-back-identity="1">← 返回查询列表</button>
    <span class="desc">返回${esc(targetDesc)}（第 ${esc(page)} 页，共 ${esc(total)} 条）</span>
  </div>`;
}

// ── 单条深度追踪视图（kind === 'single'） ─────────────────────────────────────

function traceRenderOverviewCard(data) {
  const rec = data.record;
  const act = data.active;
  const query = data.query || {};
  const audit = traceResolveAuditMap(rec);
  const status = traceResolveStatusBadge(data);

  const recordId = (rec && rec.id) || (act && act.record_id) || query.record_id || 0;
  const reqId = (rec && rec.req_id) || (act && act.req_id) || query.req_id || '';
  const ts = (rec && rec.ts) || (act && act.started_at) || 0;
  const startedAt = (rec && Number(rec.started_at) > 0)
    ? Number(rec.started_at)
    : ((act && Number(act.started_at) > 0)
      ? Number(act.started_at)
      : (rec && Number(rec.ts) > 0 ? Math.max(0, Math.round(Number(rec.ts) - Math.round((Number(rec.total_ms) || 0) / 1000))) : 0));
  const clientIP = traceResolveClientIP(data);
  const ipBlocked = !!(data && data.identity && data.identity.ip_blocked);

  const personalDirect = rec ? rec.personal_direct : (act ? act.personal_direct : null);
  const channelParts = [];
  if (personalDirect === true) channelParts.push('个人服务');
  else if (personalDirect === false) channelParts.push('公共服务');
  const rawChannel = (rec && rec.channel) || (act && act.channel) || '';
  if (rawChannel) channelParts.push(rawChannel === 'express' ? 'Express' : rawChannel);
  if (audit.takeover_mode === true || (act && act.takeover_mode === true)) channelParts.push('接管模式');
  const channelText = channelParts.length ? channelParts.join(' · ') : '-';

  const reqModel = (rec && rec.requested_model) || (act && act.raw_model) || '';
  const actualModel = (rec && rec.model) || (act && act.model) || '-';
  const modelText = (reqModel && reqModel !== actualModel) ? `${reqModel} -> ${actualModel}` : actualModel;

  const statusCode = (rec && rec.status_code) || (act && act.final_status) || 0;
  const errorReason = (rec && rec.error_reason) || (act && act.error_reason) || '';
  const finishReason = (rec && rec.finish_reason) || (act && act.finish_reason) || '';
  const integrityKey = (rec && rec.integrity) || '';
  const integrityText = integrityKey ? (TRACE_INTEGRITY_LABELS[integrityKey] || integrityKey) : '-';

  const totalMs = (rec && rec.total_ms) || (act && act.elapsed_ms) || 0;
  const ttfbMs = (rec && rec.ttfb_ms) || (act && act.ttfb_ms) || 0;
  const upstreamTtfbMs = (rec && rec.upstream_ttfb_ms) || (act && act.upstream_ttfb_ms) || 0;
  const attemptTtfbMs = (rec && rec.attempt_ttfb_ms) || (act && act.attempt_ttfb_ms) || 0;
  const outputMs = (rec && rec.output_ms) || 0;

  const promptTokens = (rec ? rec.prompt_tokens : (act ? act.prompt_tokens : 0)) || 0;
  const candTokens = (rec ? rec.candidates_tokens : (act ? act.candidates_tokens : 0)) || 0;
  const totalTokens = (rec ? rec.total_tokens : (act ? act.total_tokens : (promptTokens + candTokens))) || 0;
  const cachedTokens = (rec ? rec.cached_tokens : (act ? act.cached_tokens : 0)) || 0;
  const thoughtTokens = (rec ? rec.thought_tokens : (act ? act.thought_tokens : 0)) || 0;
  const toolInputTokens = (rec ? rec.tool_input_tokens : (act ? act.tool_input_tokens : 0)) || 0;
  const usageSourceMap = { upstream: '上游实报', unavailable: '未返回用量' };
  const usageSource = usageSourceMap[(rec && rec.usage_source) || (act && act.usage_source) || ''] || '未标记';

  const rateLimits = (rec ? rec.rate_limits : (act ? act.express_429 : 0)) || 0;
  const nodeName = (rec && rec.node_name) || (act && act.node_name) || '';
  const nodeHost = traceSafeNodeHost((rec && rec.node_uri) || '');
  const nodeDisplay = nodeName
    ? (nodeHost ? `${nodeName} (${nodeHost})` : nodeName)
    : (nodeHost || '直连 / 未记录');
  const nodeValHtml = nodeName
    ? `<div class="inline-controls-tight flex-wrap"><span>${esc(nodeDisplay)}</span><button type="button" class="btn ghost btn-xs" data-trace-jump-q="${esc(nodeName)}" data-trace-jump-mode="node">查此节点</button></div>`
    : esc(nodeDisplay);

  const tags = traceCollectPolicyTags(rec, act, audit);
  const tagsHtml = tags.length
    ? `<div class="trace-tags-row">${tags.map(t => `<span class="pill pill-sm ${esc(t.cls)}">${esc(t.text)}</span>`).join('')}</div>`
    : '';

  const inFlightNote = data.in_flight && act
    ? `<div class="da-status-banner mt-10">当前仍在途执行中：状态「${esc(act.status || '处理中')}」${act.express_attempts ? ` · 尝试 ${esc(act.express_attempts)} 次 · 429 ${esc(act.express_429 || 0)} 次` : ''}</div>`
    : '';

  const errorBanner = errorReason
    ? `<div class="trace-error-box mt-10"><strong>错误原因：</strong><span>${esc(errorReason)}</span></div>`
    : '';

  const noPrimaryNotice = (!rec && !act)
    ? '<div class="desc mt-10">未在请求统计表或在途快照中命中主记录（可能已超过统计保留期），以下展示匹配到的关联日志。</div>'
    : '';

  const timeValHtml = (startedAt > 0 && rec && Number(rec.ts) > 0 && startedAt !== Number(rec.ts))
    ? `${esc(traceFmtTime(startedAt))} <span class="desc">（完成 ${esc(traceFmtTime(rec.ts))}）</span>`
    : esc(traceFmtTime(startedAt || ts));

  const overviewIpValHtml = clientIP
    ? `<div class="inline-controls-tight flex-wrap">
        <code class="font-mono">${esc(clientIP)}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(clientIP)}">复制</button>
        <button type="button" class="btn ghost btn-xs" data-trace-jump-q="${esc(clientIP)}" data-trace-jump-mode="ip">追踪 IP</button>
        ${ipBlocked ? '<span class="pill pill-sm pill-err">已在黑名单</span>' : ''}
      </div>`
    : '<span class="desc">未记录</span>';

  const kvItems = [
    { label: '发起时间', value: timeValHtml },
    { label: '请求来源 IP', value: overviewIpValHtml },
    { label: '通道与模式', value: esc(channelText) },
    { label: '模型 / 请求模型', value: `<span class="font-mono">${esc(modelText)}</span>` },
    { label: 'HTTP 状态码', value: statusCode ? `<span class="font-mono">${esc(statusCode)}</span>` : '-' },
    { label: '结束原因', value: finishReason ? `<span class="font-mono">${esc(finishReason)}</span>` : '-' },
    { label: '完整性', value: esc(integrityText) },
    { label: '总耗时', value: esc(traceFmtMs(totalMs)) },
    { label: '客户端首字 / 上游总首字', value: `${esc(traceFmtMs(ttfbMs))} / ${esc(traceFmtMs(upstreamTtfbMs))}` },
    { label: '单次首字 / 输出耗时', value: `${esc(traceFmtMs(attemptTtfbMs))} / ${esc(traceFmtMs(outputMs))}` },
    { label: 'Token（输入 / 输出 / 总计）', value: `<span class="font-mono">${esc(promptTokens.toLocaleString())} / ${esc(candTokens.toLocaleString())} / ${esc(totalTokens.toLocaleString())}</span>` },
    { label: '细分 Token（缓存 / 思考 / 工具输入）', value: `<span class="font-mono">${esc(cachedTokens.toLocaleString())} / ${esc(thoughtTokens.toLocaleString())} / ${esc(toolInputTokens.toLocaleString())}</span> <span class="desc">(${esc(usageSource)})</span>` },
    { label: '费用（USD / CNY）', value: traceFmtMoney(rec ? rec.cost_usd : null, rec ? rec.cost_cny : null, rec ? rec.exchange_rate : null) },
    { label: '累计 429 次数', value: rateLimits > 0 ? `<span class="req-status-err font-mono">${esc(rateLimits)}</span>` : '<span class="font-mono">0</span>' },
    { label: '响应节点', value: nodeValHtml },
  ];

  return `<div class="card glass trace-section-card">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">请求总览</h3>
        ${recordId ? `<span class="pill pill-gold font-mono">#${esc(recordId)}</span>` : ''}
        <span class="pill ${esc(status.cls)}">${esc(status.label)}</span>
      </div>
      ${reqId ? `<div class="inline-controls-tight">
        <code class="font-mono trace-reqid-code">${esc(reqId)}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(reqId)}">复制 req_id</button>
      </div>` : ''}
    </div>
    ${noPrimaryNotice}
    ${inFlightNote}
    ${errorBanner}
    <div class="trace-kv-grid mt-12">
      ${kvItems.map(it => `<div class="trace-kv-item"><div class="trace-kv-label">${esc(it.label)}</div><div class="trace-kv-val">${it.value}</div></div>`).join('')}
    </div>
    ${tagsHtml}
  </div>`;
}

function traceRenderIdentityCard(data) {
  const idInfo = (data && data.identity && typeof data.identity === 'object') ? data.identity : {};
  const rec = data && data.record;
  const act = data && data.active;

  const discordUserId = String(idInfo.discord_user_id || (rec && rec.discord_user_id) || (act && act.discord_user_id) || '').trim();
  const du = (idInfo.discord_user && typeof idInfo.discord_user === 'object') ? idInfo.discord_user : null;
  const projectId = String(idInfo.project_id || (rec && rec.useid) || (act && act.useid) || '').trim();
  const projectNickname = String(idInfo.project_nickname || '').trim();
  const apiKeyName = String((rec && rec.api_key_name) || (act && act.api_key_name) || '').trim();
  const clientIP = traceResolveClientIP(data);
  const ipBlocked = !!idInfo.ip_blocked;
  const recordId = (rec && rec.id) || (act && act.record_id) || (data && data.query && data.query.record_id) || 0;
  const reqId = (rec && rec.req_id) || (act && act.req_id) || (data && data.query && data.query.req_id) || '';
  const blockNote = recordId ? `记录追踪 #${recordId}` : (reqId ? `记录追踪 ${reqId.slice(0, 12)}` : '记录追踪');

  let ipHtml = '<div class="desc">未记录来源 IP</div>';
  if (clientIP) {
    const actionBtn = ipBlocked
      ? `<span class="pill pill-sm pill-err">已在黑名单</span><button type="button" class="btn ghost btn-xs btn-tone-ok" data-trace-unblock-ip="${esc(clientIP)}">解除拉黑</button>`
      : `<button type="button" class="btn danger btn-xs" data-trace-block-ip="${esc(clientIP)}" data-trace-block-note="${esc(blockNote)}">拉黑此 IP</button>`;
    ipHtml = `<div class="trace-identity-detail">
      <div class="inline-controls-tight flex-wrap">
        <code class="font-mono trace-ip-code">${esc(clientIP)}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(clientIP)}">复制</button>
        <button type="button" class="btn ghost btn-xs" data-trace-jump-q="${esc(clientIP)}" data-trace-jump-mode="ip">IP 全景</button>
        ${actionBtn}
      </div>
      <div class="desc mt-6">${ipBlocked ? '该来源 IP 当前已被拉黑拦截，点击右侧按钮可解除限制。' : '点击「拉黑此 IP」将立即拦截该 IP 对公开页面与代理 API 的访问。'}</div>
    </div>`;
  }

  let discordHtml = '<div class="desc">未关联 Discord 账号</div>';
  if (du || discordUserId) {
    const uid = String((du && du.discord_user_id) || discordUserId);
    const displayName = du
      ? (du.guild_nick || du.global_name || du.username || uid)
      : uid;
    const username = du && du.username ? `@${du.username}` : '';
    const effStatus = du ? String(du.effective_status || du.status || '') : '';
    const stMeta = TRACE_DISCORD_STATUS_LABELS[effStatus] || (effStatus ? { label: effStatus, cls: 'pill-dim' } : null);
    const noteText = du && du.note ? String(du.note) : '';
    discordHtml = `<div class="trace-identity-detail">
      <div class="trace-identity-main-row">
        <strong>${esc(displayName)}</strong>
        ${username ? `<span class="desc">${esc(username)}</span>` : ''}
        ${stMeta ? `<span class="pill pill-sm ${esc(stMeta.cls)}">${esc(stMeta.label)}</span>` : ''}
      </div>
      <div class="inline-controls-tight mt-6 flex-wrap">
        <span class="desc">Discord ID：</span>
        <code class="font-mono">${esc(uid)}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(uid)}">复制 ID</button>
        <button type="button" class="btn ghost btn-xs" data-trace-discord-uid="${esc(uid)}">在 Discord 用户管理中搜索</button>
      </div>
      ${du ? `<div class="desc mt-6">验证时间：${esc(traceFmtTime(du.verified_at))} · 过期时间：${Number(du.expires_at) > 0 ? esc(traceFmtTime(du.expires_at)) : '永久 / 未设置'} · 最近活跃：${esc(traceFmtTime(du.last_seen_at))}</div>` : ''}
      ${noteText ? `<div class="desc mt-4px">管理员备注：${esc(noteText)}</div>` : ''}
    </div>`;
  }

  const projectHtml = `<div class="trace-identity-detail">
    <div class="inline-controls-tight flex-wrap">
      <span class="desc">Project ID：</span>
      ${projectId ? `<code class="font-mono">${esc(projectId)}</code><button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(projectId)}">复制</button><button type="button" class="btn ghost btn-xs" data-trace-identity-q="${esc(projectId)}" data-trace-identity-mode="project_id">查该项目全部请求</button>` : '<span class="desc">未记录</span>'}
    </div>
    <div class="mt-6">
      <span class="desc">绑定昵称：</span>
      ${projectNickname ? `<strong>${esc(projectNickname)}</strong>` : '<span class="desc">未绑定昵称</span>'}
    </div>
    ${apiKeyName ? `<div class="mt-6"><span class="desc">服务密钥：</span><code class="font-mono">${esc(apiKeyName)}</code></div>` : ''}
  </div>`;

  return `<div class="card glass trace-section-card mt-14px">
    <h3 class="section-subtitle mb-10">关联身份</h3>
    <div class="grid trace-identity-grid trace-identity-grid-3">
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">请求来源 IP</div>
        ${ipHtml}
      </div>
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">关联 Discord 账号</div>
        ${discordHtml}
      </div>
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">关联项目与密钥</div>
        ${projectHtml}
      </div>
    </div>
  </div>`;
}

function traceRenderCollapsiblePayload(label, rawText, cacheKey) {
  const str = String(rawText ?? '');
  const empty = !str.trim();
  const key = traceRegisterCopyPayload(cacheKey, str);
  const sizeHint = empty ? '空' : `${str.length.toLocaleString()} 字符`;
  return `<details class="trace-payload-details">
    <summary class="trace-payload-summary">
      <span>${esc(label)} <span class="desc">(${esc(sizeHint)})</span></span>
      ${empty ? '' : `<button type="button" class="btn ghost btn-xs" data-trace-copy-key="${esc(key)}" onclick="event.stopPropagation()">复制</button>`}
    </summary>
    <pre class="httplog-pre trace-pre">${esc(empty ? '(空)' : str)}</pre>
  </details>`;
}

function traceRenderHttpLogsCard(data) {
  const logs = Array.isArray(data && data.http_logs) ? data.http_logs : [];
  if (!logs.length) {
    return `<div class="card glass trace-section-card mt-14px">
      <div class="trace-card-head">
        <h3 class="section-subtitle m-0">上游 HTTP 与失败诊断日志 <span class="desc">(0 条)</span></h3>
      </div>
      <div class="desc mt-8">未找到关联的上游 HTTP 日志或自动失败诊断记录（可能未开启完整 HTTP 日志且未触发失败诊断，或已过保留期）。</div>
    </div>`;
  }

  const itemsHtml = logs.map((item, idx) => {
    const isDiag = item.is_diagnostic === true || item.scope === 'request-diagnostic';
    const scopeBadge = isDiag
      ? '<span class="pill pill-sm pill-gold">自动失败诊断</span>'
      : `<span class="pill pill-sm pill-dim">${esc(item.scope || '上游 HTTP')}</span>`;
    const okBadge = item.success
      ? '<span class="pill pill-sm pill-ok">成功</span>'
      : `<span class="pill pill-sm pill-err">失败${item.status_code ? ' (' + esc(item.status_code) + ')' : ''}</span>`;
    const nodeLabel = item.node_name || traceSafeNodeHost(item.node_uri) || '直连';
    const errParts = [];
    if (item.error) errParts.push(`传输错误：${item.error}`);
    if (item.response_error_type || item.response_error_message) {
      errParts.push(`业务错误：${[item.response_error_type, item.response_error_message].filter(Boolean).join(' · ')}`);
    }
    const errHtml = errParts.length
      ? `<div class="trace-error-box mt-8">${errParts.map(e => `<div>${esc(e)}</div>`).join('')}</div>`
      : '';

    const prefix = `http_${idx}_${item.id || idx}`;
    return `<div class="trace-http-item">
      <div class="trace-http-head">
        <div class="inline-controls-tight flex-wrap">
          <strong class="font-mono">#${esc(item.id || (idx + 1))}</strong>
          ${scopeBadge}
          ${okBadge}
          <span class="desc nowrap">${esc(traceFmtTime(item.ts))}</span>
          <span class="desc">节点：${esc(nodeLabel)}</span>
          ${item.peer_ip ? `<span class="desc font-mono">对端 IP：${esc(item.peer_ip)}</span>` : ''}
          <span class="desc">HTTP ${esc(item.status_code || '-')} · ${esc(item.http_version || '-')} · ${item.tcp_reused ? '复用连接' : '新建连接'} · ${esc(traceFmtMs(item.elapsed_ms))}</span>
        </div>
      </div>
      ${item.final_url ? `<div class="trace-http-url mt-6"><span class="desc">URL：</span><code class="font-mono">${esc(item.final_url)}</code></div>` : ''}
      ${errHtml}
      <div class="trace-payload-grid mt-8">
        ${traceRenderCollapsiblePayload('请求头', item.request_headers, prefix + '_req_h')}
        ${traceRenderCollapsiblePayload('响应头', item.response_headers, prefix + '_resp_h')}
        ${traceRenderCollapsiblePayload('请求体', item.request_body, prefix + '_req_b')}
        ${traceRenderCollapsiblePayload('响应体', item.response_body, prefix + '_resp_b')}
      </div>
    </div>`;
  }).join('');

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <h3 class="section-subtitle m-0">上游 HTTP 与失败诊断日志 <span class="label-gold">(${esc(logs.length)} 条)</span></h3>
      <span class="desc">请求与响应详情默认折叠，点击展开查看完整内容</span>
    </div>
    <div class="trace-http-list mt-12">${itemsHtml}</div>
  </div>`;
}

function traceRenderRaceLogsCard(data) {
  const logs = Array.isArray(data && data.race_logs) ? data.race_logs : [];
  if (!logs.length) {
    return `<div class="card glass trace-section-card mt-14px">
      <h3 class="section-subtitle m-0">竞速节点尝试记录 <span class="desc">(0 条)</span></h3>
      <div class="desc mt-8">无竞速节点尝试记录。</div>
    </div>`;
  }

  const rowsHtml = logs.map((r, idx) => {
    const outKey = String(r.outcome || '').toLowerCase();
    const meta = TRACE_RACE_OUTCOME_META[outKey] || { label: r.outcome || '-', cls: 'pill-dim' };
    const host = traceSafeNodeHost(r.node_uri);
    const nodeText = r.node_name || host || '-';
    return `<tr>
      <td class="font-mono">${idx + 1}</td>
      <td class="nowrap font-mono">${esc(traceFmtTime(r.ts))}</td>
      <td>
        <div>${esc(nodeText)}</div>
        ${host && r.node_name ? `<div class="desc font-mono">${esc(host)}</div>` : ''}
      </td>
      <td><span class="pill pill-sm ${esc(meta.cls)}">${esc(meta.label)}</span></td>
      <td class="nowrap font-mono">${esc(traceFmtMs(r.elapsed_ms))}</td>
    </tr>`;
  }).join('');

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <h3 class="section-subtitle m-0">竞速节点尝试记录 <span class="label-gold">(${esc(logs.length)} 条)</span></h3>
    </div>
    <div class="table-wrap mt-10">
      <table class="stats-table">
        <thead>
          <tr>
            <th scope="col">#</th>
            <th scope="col">时间</th>
            <th scope="col">候选节点</th>
            <th scope="col">结果</th>
            <th scope="col">耗时</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>
  </div>`;
}

function traceClassifyLogLine(text) {
  const s = String(text || '');
  if (s.includes('[ERRO]') || s.includes('ERROR') || s.includes('失败') || s.includes('错误')) return 'log-level-error';
  if (s.includes('[WARN]') || s.includes('WARN') || s.includes('警告')) return 'log-level-warn';
  return 'log-level-info';
}

function traceRenderRuntimeLogsCard(data) {
  const rl = (data && data.runtime_logs && typeof data.runtime_logs === 'object')
    ? data.runtime_logs
    : { matched: [], scanned_files: [], truncated: false, note: '' };
  const matched = Array.isArray(rl.matched) ? rl.matched : [];
  const scanned = Array.isArray(rl.scanned_files) ? rl.scanned_files : [];
  const truncated = !!rl.truncated;
  const note = String(rl.note || '').trim();

  const metaParts = [];
  if (scanned.length) metaParts.push(`已扫描文件：${scanned.join('、')}`);
  else metaParts.push('未发现可扫描的日志文件');
  if (note) metaParts.push(note);

  const allText = matched.map(m => `[${m.file || ''}:${m.line_number || 0}] ${m.text || ''}`).join('\n');
  const copyKey = matched.length ? traceRegisterCopyPayload('runtime_logs_all', allText) : '';

  const bodyHtml = matched.length
    ? `<div class="table-wrap trace-runtime-scroll mt-10">
        <table class="stats-table trace-runtime-table">
          <thead>
            <tr>
              <th scope="col">文件与行号</th>
              <th scope="col">日志原文</th>
            </tr>
          </thead>
          <tbody class="font-mono">
            ${matched.map(line => {
              const cls = traceClassifyLogLine(line.text);
              return `<tr>
                <td class="nowrap desc">${esc(line.file || '-')}:${esc(line.line_number || 0)}</td>
                <td class="trace-log-text ${cls}">${esc(line.text || '')}</td>
              </tr>`;
            }).join('')}
          </tbody>
        </table>
      </div>`
    : '<div class="desc mt-10">在已扫描的日志文件中未找到包含该请求的运行日志行。</div>';

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">关联运行日志原文 <span class="label-gold">(${esc(matched.length)} 行)</span></h3>
        ${truncated ? '<span class="pill pill-sm pill-gold">结果已截断</span>' : ''}
      </div>
      ${matched.length ? `<button type="button" class="btn ghost btn-xs" data-trace-copy-key="${esc(copyKey)}">复制全部日志行</button>` : ''}
    </div>
    <div class="desc mt-6">${esc(metaParts.join(' · '))}</div>
    ${bodyHtml}
  </div>`;
}

// ── 通用复用卡片（关联项目/Discord 芯片、在途表、分页历史表、Discord 审计表） ─

function traceRenderMatchedProjectsList(projects, allowProjectFilter = true) {
  if (!Array.isArray(projects) || !projects.length) {
    return '<div class="desc">未匹配到关联项目 ID</div>';
  }
  return `<div class="trace-chip-list">${projects.map(p => {
    const pid = typeof p === 'string' ? p : String((p && p.project_id) || '').trim();
    const nick = typeof p === 'object' && p ? String(p.nickname || '').trim() : '';
    return `<div class="trace-entity-chip">
      <div class="inline-controls-tight flex-wrap">
        ${nick ? `<strong class="da-proj-nick">${esc(nick)}</strong>` : ''}
        <code class="font-mono">${esc(pid || '-')}</code>
      </div>
      <div class="inline-controls-tight">
        ${pid ? `<button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(pid)}">复制</button>` : ''}
        ${pid && allowProjectFilter ? `<button type="button" class="btn ghost btn-xs" data-trace-identity-q="${esc(pid)}" data-trace-identity-mode="project_id">追踪项目</button>` : ''}
      </div>
    </div>`;
  }).join('')}</div>`;
}

function traceRenderMatchedDiscordUsersList(users, showTraceUserBtn = false) {
  if (!Array.isArray(users) || !users.length) {
    return '<div class="desc">未关联 Discord 用户</div>';
  }
  return `<div class="trace-user-list">${users.map(u => {
    const uid = String((u && u.discord_user_id) || '').trim();
    const displayName = String((u && (u.display_name || u.guild_nick || u.global_name || u.username)) || uid || '-');
    const username = u && u.username ? `@${u.username}` : '';
    const effStatus = u ? String(u.effective_status || u.status || '') : '';
    const stMeta = TRACE_DISCORD_STATUS_LABELS[effStatus] || (effStatus ? { label: effStatus, cls: 'pill-dim' } : null);
    const note = u && u.note ? String(u.note).trim() : '';
    return `<div class="trace-user-chip">
      <div class="trace-identity-main-row">
        <strong>${esc(displayName)}</strong>
        ${username ? `<span class="desc">${esc(username)}</span>` : ''}
        ${stMeta ? `<span class="pill pill-sm ${esc(stMeta.cls)}">${esc(stMeta.label)}</span>` : ''}
      </div>
      <div class="inline-controls-tight flex-wrap mt-4px">
        <code class="font-mono">${esc(uid)}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(uid)}">复制 ID</button>
        ${showTraceUserBtn && uid ? `<button type="button" class="btn ghost btn-xs" data-trace-identity-q="${esc(uid)}" data-trace-identity-mode="nickname">追踪用户</button>` : ''}
        ${uid ? `<button type="button" class="btn ghost btn-xs" data-trace-discord-uid="${esc(uid)}">跳转用户管理</button>` : ''}
      </div>
      ${note ? `<div class="desc mt-4px">备注：${esc(note)}</div>` : ''}
    </div>`;
  }).join('')}</div>`;
}

function traceRenderActiveRequestsCard(data, opts = {}) {
  const list = Array.isArray(data && data.active_requests) ? data.active_requests : [];
  if (!list.length && !opts.showEmpty) return '';
  const title = opts.title || '当前匹配到的在途请求';

  let bodyHtml = '<div class="desc mt-8">当前没有匹配到的在途请求。</div>';
  if (list.length) {
    const rowsHtml = list.map(a => {
      const rid = Number(a.record_id);
      const reqId = String(a.req_id || '').trim();
      const drillTarget = (Number.isSafeInteger(rid) && rid > 0) ? String(rid) : reqId;
      const idBtn = (Number.isSafeInteger(rid) && rid > 0)
        ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-drill-q="${esc(drillTarget)}">#${esc(rid)}</button>`
        : (reqId ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-drill-q="${esc(reqId)}">${esc(reqId.slice(0, 10))}</button>` : '<span class="desc">-</span>');

      const rawModel = String(a.raw_model || '').trim();
      const model = String(a.model || '-').trim();
      const modelHtml = (rawModel && rawModel !== model)
        ? `<div class="font-mono">${esc(rawModel)}</div><div class="desc font-mono">→ ${esc(model)}</div>`
        : `<span class="font-mono">${esc(model)}</span>`;

      const nick = String(a.project_nickname || '').trim();
      const dc = String(a.discord_display_name || a.discord_username || '').trim();
      const uid = String(a.useid || '').trim();
      const userParts = [];
      if (nick) userParts.push(`<strong>${esc(nick)}</strong>`);
      if (dc) userParts.push(`<span class="desc">DC: ${esc(dc)}</span>`);
      if (uid) userParts.push(`<code class="font-mono">${esc(uid)}</code>`);
      const userHtml = userParts.length ? userParts.join('<br>') : '<span class="desc">-</span>';

      const ip = String(a.client_ip || '').trim();
      const ipHtml = ip
        ? `<div class="inline-controls-tight"><code class="font-mono">${esc(ip)}</code>${a.ip_blocked ? '<span class="pill pill-sm pill-err">已拉黑</span>' : ''}</div>`
        : '<span class="desc">-</span>';

      const statusBadge = a.success === null
        ? '<span class="pill pill-sm pill-blue">进行中</span>'
        : (a.success ? '<span class="pill pill-sm pill-ok">成功</span>' : '<span class="pill pill-sm pill-err">失败</span>');
      const extraInfo = [
        a.status ? String(a.status) : '',
        a.express_attempts ? `尝试 ${a.express_attempts} · 429 ${a.express_429 || 0}` : '',
      ].filter(Boolean).join(' · ');

      return `<tr>
        <td class="nowrap">${idBtn}</td>
        <td class="nowrap font-mono">${esc(traceFmtTime(a.started_at))}</td>
        <td>${modelHtml}</td>
        <td>${userHtml}</td>
        <td class="nowrap">${ipHtml}</td>
        <td>${esc(a.node_name || '-')}</td>
        <td class="nowrap font-mono">${esc(traceFmtShortMs(a.elapsed_ms))}</td>
        <td>
          ${statusBadge}
          ${extraInfo ? `<div class="desc mt-4px">${esc(extraInfo)}</div>` : ''}
        </td>
      </tr>`;
    }).join('');

    bodyHtml = `<div class="table-wrap mt-10">
      <table class="stats-table trace-identity-table">
        <thead>
          <tr>
            <th scope="col">记录编号</th>
            <th scope="col">发起时间</th>
            <th scope="col">模型</th>
            <th scope="col">项目 / 用户</th>
            <th scope="col">来源 IP</th>
            <th scope="col">节点</th>
            <th scope="col">已用耗时</th>
            <th scope="col">状态</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>`;
  }

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">${esc(title)} <span class="label-gold">(${esc(list.length)} 条)</span></h3>
      </div>
      <span class="desc">点击记录编号原地钻取深度追踪</span>
    </div>
    ${bodyHtml}
  </div>`;
}

function traceRenderRecordsTableCard(data, opts = {}) {
  const records = Array.isArray(data && data.records) ? data.records : [];
  const total = Number(data && data.total) || 0;
  const limit = Math.max(1, Number(data && data.limit) || recordTraceState.limit || 50);
  const offset = Math.max(0, Number(data && data.offset) || 0);
  const curPageNum = Math.floor(offset / limit) + 1;
  const totalPages = Math.max(1, Math.ceil(total / limit));
  const q = (data && data.query) || {};
  const outcomeKey = String(q.outcome || (q.only_failed ? 'failed' : '')).trim();
  const title = opts.title || '关联请求历史';
  const showUserCol = !!opts.showUserCol;
  const showNodeCol = !!opts.showNodeCol;

  let tableHtml = '';
  if (!records.length) {
    tableHtml = `<div class="desc mt-10">${outcomeKey ? '在当前筛选条件下暂无匹配的请求记录。' : '暂无匹配的历史请求记录。'}</div>`;
  } else {
    const rowsHtml = records.map(r => {
      const rid = Number(r.id);
      const reqId = String(r.req_id || '').trim();
      const drillTarget = (Number.isSafeInteger(rid) && rid > 0) ? String(rid) : reqId;
      const idBtn = (Number.isSafeInteger(rid) && rid > 0)
        ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-drill-q="${esc(drillTarget)}" title="钻取查看记录 #${esc(rid)} 完整诊断">#${esc(rid)}</button>`
        : (reqId ? `<button type="button" class="btn-inline-link font-mono nowrap" data-trace-drill-q="${esc(reqId)}" title="钻取查看请求 ${esc(reqId)}">${esc(reqId.slice(0, 10))}</button>` : '<span class="desc">-</span>');

      const started = Number(r.started_at) > 0
        ? Number(r.started_at)
        : (Number(r.ts) > 0 ? Math.max(0, Math.round(Number(r.ts) - Math.round((Number(r.total_ms) || 0) / 1000))) : 0);
      const reqModel = String(r.requested_model || '').trim();
      const model = String(r.model || '-').trim();
      const modelHtml = (reqModel && reqModel !== model)
        ? `<div class="font-mono">${esc(reqModel)}</div><div class="desc font-mono">→ ${esc(model)}</div>`
        : `<span class="font-mono">${esc(model)}</span>`;

      const badge = traceResolveRecordRowStatusBadge(r);
      const errText = String(r.error_reason || '').trim();
      const errHtml = errText
        ? `<div class="trace-err-summary" title="${esc(errText)}">${esc(errText)}</div>`
        : '<span class="desc">-</span>';

      const ip = String(r.client_ip || '').trim();
      const ipHtml = ip
        ? `<div class="inline-controls-tight">
            <button type="button" class="btn-inline-link font-mono" data-trace-jump-q="${esc(ip)}" data-trace-jump-mode="ip" title="追踪 IP ${esc(ip)}">${esc(ip)}</button>
            <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(ip)}">复制</button>
            ${r.ip_blocked ? '<span class="pill pill-sm pill-err">已拉黑</span>' : ''}
          </div>`
        : '<span class="desc">-</span>';

      let userTd = '';
      if (showUserCol) {
        const nick = String(r.project_nickname || '').trim();
        const dc = String(r.discord_display_name || r.discord_username || '').trim();
        const useId = String(r.useid || '').trim();
        const parts = [];
        if (nick) parts.push(`<button type="button" class="btn-inline-link" data-trace-jump-q="${esc(nick)}" data-trace-jump-mode="nickname">${esc(nick)}</button>`);
        if (dc) parts.push(`<span class="desc">DC: ${esc(dc)}</span>`);
        if (useId) parts.push(`<button type="button" class="btn-inline-link font-mono desc" data-trace-jump-q="${esc(useId)}" data-trace-jump-mode="project_id">${esc(useId)}</button>`);
        userTd = `<td>${parts.length ? parts.join('<br>') : '<span class="desc">-</span>'}</td>`;
      }

      let nodeTd = '';
      if (showNodeCol) {
        const nName = String(r.node_name || '').trim();
        nodeTd = nName
          ? `<td><button type="button" class="btn-inline-link" data-trace-jump-q="${esc(nName)}" data-trace-jump-mode="node">${esc(nName)}</button></td>`
          : '<td><span class="desc">-</span></td>';
      }

      return `<tr>
        <td class="nowrap">${idBtn}</td>
        <td class="nowrap font-mono" title="完成时间：${esc(traceFmtTime(r.ts))}">${esc(traceFmtTime(started))}</td>
        <td>${modelHtml}</td>
        ${userTd}
        ${nodeTd}
        <td class="nowrap"><span class="pill pill-sm ${esc(badge.cls)}">${esc(badge.label)}</span></td>
        <td>${errHtml}</td>
        <td class="nowrap">${ipHtml}</td>
        <td class="nowrap font-mono">${esc(traceFmtShortMs(r.total_ms))}</td>
      </tr>`;
    }).join('');

    tableHtml = `<div class="table-wrap mt-10">
      <table class="stats-table trace-identity-table">
        <thead>
          <tr>
            <th scope="col">#记录编号</th>
            <th scope="col">发起时间</th>
            <th scope="col">模型</th>
            ${showUserCol ? '<th scope="col">项目 / 用户</th>' : ''}
            ${showNodeCol ? '<th scope="col">响应节点</th>' : ''}
            <th scope="col">状态</th>
            <th scope="col">错误摘要</th>
            <th scope="col">来源 IP</th>
            <th scope="col">耗时</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>`;
  }

  const outcomeBadge = outcomeKey
    ? `<span class="pill pill-sm pill-err">${esc(TRACE_OUTCOME_LABELS[outcomeKey] || outcomeKey)}</span>`
    : '';

  const paginationHtml = total > 0
    ? `<div class="pagination-bar mt-12">
        <div class="desc">共 ${esc(total)} 条${outcomeKey ? `（${esc(TRACE_OUTCOME_LABELS[outcomeKey] || outcomeKey)}）` : ''}，当前第 ${esc(curPageNum)} / ${esc(totalPages)} 页</div>
        <div class="flex-gap-11 align-center">
          <button type="button" class="btn ghost btn-compact" data-trace-page="1" ${curPageNum <= 1 ? 'disabled' : ''}>首页</button>
          <button type="button" class="btn ghost btn-compact" data-trace-page="${esc(curPageNum - 1)}" ${curPageNum <= 1 ? 'disabled' : ''}>上一页</button>
          <span class="page-num-badge">${esc(curPageNum)} / ${esc(totalPages)}</span>
          <button type="button" class="btn ghost btn-compact" data-trace-page="${esc(curPageNum + 1)}" ${curPageNum >= totalPages ? 'disabled' : ''}>下一页</button>
          <button type="button" class="btn ghost btn-compact" data-trace-page="${esc(totalPages)}" ${curPageNum >= totalPages ? 'disabled' : ''}>末页</button>
        </div>
      </div>`
    : '';

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">${esc(title)} <span class="label-gold">(${esc(total)} 条)</span></h3>
        ${outcomeBadge}
      </div>
      <span class="desc">点击任意 #记录编号原地钻取查看单条深度追踪</span>
    </div>
    ${tableHtml}
    ${paginationHtml}
  </div>`;
}

function traceRenderDiscordEventsCard(events, totalCount, opts = {}) {
  const list = Array.isArray(events) ? events : [];
  const total = Number(totalCount) > list.length ? Number(totalCount) : list.length;
  if (!list.length && !opts.showEmpty) return '';
  const title = opts.title || '近期 Discord 认证审计事件';

  let bodyHtml = '<div class="desc mt-8">暂无关联的 Discord 认证审计事件。</div>';
  if (list.length) {
    const rowsHtml = list.map(ev => {
      const uid = String(ev.discord_user_id || '').trim();
      const uname = String(ev.username || '').trim();
      const ok = !!ev.success;
      const reason = String(ev.reason_code || '').trim();
      const detail = String(ev.detail || '').trim();
      const ip = String(ev.ip || '').trim();
      const userCell = (uname || uid)
        ? `<div class="inline-controls-tight flex-wrap">
            ${uname ? `<strong>${esc(uname)}</strong>` : ''}
            ${uid ? `<code class="font-mono">${esc(uid)}</code><button type="button" class="btn ghost btn-xs" data-trace-discord-uid="${esc(uid)}">用户管理</button>` : ''}
          </div>`
        : '<span class="desc">-</span>';
      const ipCell = ip
        ? `<button type="button" class="btn-inline-link font-mono" data-trace-jump-q="${esc(ip)}" data-trace-jump-mode="ip">${esc(ip)}</button>`
        : '<span class="desc">-</span>';
      return `<tr>
        <td class="nowrap font-mono">${esc(traceFmtTime(ev.ts))}</td>
        <td class="nowrap">${esc(traceFormatDiscordEventType(ev.event_type))}</td>
        <td class="nowrap">
          <span class="pill pill-sm ${ok ? 'pill-ok' : 'pill-err'}">${ok ? '成功' : '失败'}</span>
          ${reason ? `<div class="mt-4px"><code class="font-mono">${esc(reason)}</code></div>` : ''}
        </td>
        <td>${userCell}</td>
        <td class="nowrap">${ipCell}</td>
        <td class="gb-summary-cell">${detail ? esc(detail) : '<span class="desc">-</span>'}</td>
      </tr>`;
    }).join('');

    bodyHtml = `<div class="table-wrap mt-10">
      <table class="stats-table trace-identity-table">
        <thead>
          <tr>
            <th scope="col">时间</th>
            <th scope="col">事件类型</th>
            <th scope="col">结果 / 原因</th>
            <th scope="col">关联用户</th>
            <th scope="col">来源 IP</th>
            <th scope="col">详情</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>`;
  }

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">${esc(title)} <span class="label-gold">(${esc(total)} 条)</span></h3>
      </div>
      ${total > list.length ? `<span class="desc">展示最新 ${esc(list.length)} 条</span>` : ''}
    </div>
    ${bodyHtml}
  </div>`;
}

// ── IP / CIDR 四源全景视图（kind === 'ip'） ───────────────────────────────────

function traceRenderIPSummaryCard(data) {
  const s = (data && data.ip_summary && typeof data.ip_summary === 'object') ? data.ip_summary : {};
  const q = (data && data.query) || {};
  const target = String(s.target || q.raw || recordTraceState.query || '').trim();
  const isCidr = !!s.is_cidr;
  const blocked = !!s.blocked;
  const rules = Array.isArray(s.blacklist_rules) ? s.blacklist_rules : [];
  const effRange = String(s.effective_range || q.effective_range || '').trim();
  const effRangeLabel = TRACE_RANGE_LABELS[effRange] || effRange;
  const stats = (s.stats && typeof s.stats === 'object') ? s.stats : {};
  const projects = Array.isArray(s.matched_projects) ? s.matched_projects : [];
  const users = Array.isArray(s.matched_discord_users) ? s.matched_discord_users : [];
  const activeCount = Array.isArray(data && data.active_requests) ? data.active_requests.length : 0;
  const blockTotal = Number(s.block_total) || (Array.isArray(data && data.gateway_blocks) ? data.gateway_blocks.length : 0);
  const discordTotal = Number(s.discord_event_total) || (Array.isArray(data && data.discord_events) ? data.discord_events.length : 0);

  const total = Number(stats.total) || 0;
  const success = Number(stats.success) || 0;
  const errors = Number(stats.errors) || 0;
  const canceled = Number(stats.canceled) || 0;
  const intercepted = Number(stats.intercepted) || 0;
  const total429 = Number(stats.total_429) || 0;
  const rateText = traceFormatRate(success, total, intercepted);

  const blockNote = `IP 全景追踪：${target}`;
  const activeRules = rules.filter(r => r && r.active !== false);
  const exactUnblockTarget = (!isCidr && activeRules.length === 1 && activeRules[0].target)
    ? String(activeRules[0].target)
    : target;
  const blockActionHtml = blocked
    ? `<span class="pill pill-sm pill-err">黑名单生效中</span><button type="button" class="btn ghost btn-compact btn-tone-ok" data-trace-unblock-ip="${esc(exactUnblockTarget)}">解除拉黑</button>`
    : `<span class="pill pill-sm pill-ok">未在黑名单</span><button type="button" class="btn danger btn-compact" data-trace-block-ip="${esc(target)}" data-trace-block-note="${esc(blockNote)}">拉黑此${isCidr ? '网段' : ' IP'}</button>`;

  const expandAllBtnHtml = (isCidr && effRange === '7d' && !q.range)
    ? '<button type="button" class="btn ghost btn-xs" data-trace-expand-range="all">扩展至全部时间</button>'
    : '';

  const recentIPs = Array.isArray(s.recent_ips) ? s.recent_ips : [];
  const cidrActiveIPsHtml = (isCidr && recentIPs.length)
    ? `<div class="trace-node-chips mt-10">
        <span class="desc">网段内近期活跃 IP（${esc(recentIPs.length)}）：</span>
        ${recentIPs.map(entry => {
          const ip = typeof entry === 'string' ? entry : String((entry && entry.ip) || '').trim();
          const isBlk = typeof entry === 'object' && entry ? !!entry.blocked : false;
          if (!ip) return '';
          return `<button type="button" class="pill pill-sm ${isBlk ? 'pill-err' : 'pill-blue'} trace-node-chip-btn font-mono" data-trace-jump-q="${esc(ip)}" data-trace-jump-mode="ip" title="切换到单 IP 全景追踪">${esc(ip)}${isBlk ? ' · 已拉黑' : ''}</button>`;
        }).join('')}
      </div>`
    : '';

  const emptyMsgHtml = (!data.found && data.message)
    ? `<div class="desc mt-10">${esc(data.message)}</div>`
    : '';

  const rulesHtml = rules.length
    ? `<div class="trace-blacklist-rules mt-10">
        <div class="trace-kv-label mb-6">命中的黑名单规则（${esc(rules.length)} 条）</div>
        <div class="trace-chip-list">
          ${rules.map(rule => {
            const rt = String(rule.target || '');
            const expTxt = Number(rule.expires_at) > 0 ? traceFmtTime(rule.expires_at) : '永久';
            const hits = Number(rule.hit_count) || 0;
            const rNote = String(rule.note || '').trim();
            return `<div class="trace-entity-chip">
              <div class="inline-controls-tight flex-wrap">
                <code class="font-mono">${esc(rt)}</code>
                <span class="pill pill-sm ${rule.active === false ? 'pill-dim' : 'pill-err'}">${rule.active === false ? '已过期' : '生效中'}</span>
                <span class="desc">到期：${esc(expTxt)}</span>
                <span class="desc">命中：${esc(hits.toLocaleString())} 次</span>
                ${rNote ? `<span class="desc">备注：${esc(rNote)}</span>` : ''}
              </div>
              <button type="button" class="btn ghost btn-xs btn-tone-ok" data-trace-unblock-ip="${esc(rt)}">解除此规则</button>
            </div>`;
          }).join('')}
        </div>
      </div>`
    : '';

  const truncatedNotice = stats.truncated_scan
    ? '<div class="da-status-banner mt-10">CIDR 网段扫描已达安全行数上限（仅展示最新扫描窗口内的命中与统计），建议缩小时间范围以获取完整明细。</div>'
    : '';

  const statItems = [
    { label: '业务请求', val: total.toLocaleString(), cls: '' },
    { label: '成功率', val: rateText, cls: 'tone-ok' },
    { label: '失败', val: errors.toLocaleString(), cls: errors > 0 ? 'tone-err' : '' },
    { label: '已取消 499', val: canceled.toLocaleString(), cls: '' },
    { label: '请求非法', val: intercepted.toLocaleString(), cls: intercepted > 0 ? 'tone-gold' : '' },
    { label: '累计 429', val: total429.toLocaleString(), cls: total429 > 0 ? 'tone-err' : '' },
    { label: '门外拦截', val: blockTotal.toLocaleString(), cls: blockTotal > 0 ? 'tone-err' : '' },
    { label: 'Discord 事件', val: discordTotal.toLocaleString(), cls: '' },
    { label: '当前在途', val: activeCount.toLocaleString(), cls: activeCount > 0 ? 'tone-gold' : '' },
  ];

  return `<div class="card glass trace-section-card">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">IP / 网段四源全景档案</h3>
        <code class="font-mono trace-ip-code">${esc(target || '-')}</code>
        <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(target)}">复制</button>
        <span class="pill pill-sm ${isCidr ? 'pill-blue' : 'pill-dim'}">${isCidr ? 'CIDR 网段' : '单 IP'}</span>
        ${effRangeLabel ? `<span class="pill pill-sm pill-gold">生效时间窗：${esc(effRangeLabel)}</span>` : ''}
        ${expandAllBtnHtml}
      </div>
      <div class="inline-controls-tight flex-wrap">
        ${blockActionHtml}
      </div>
    </div>
    ${emptyMsgHtml}
    ${truncatedNotice}
    ${rulesHtml}
    ${cidrActiveIPsHtml}
    <div class="trace-identity-stats-bar mt-12">
      ${statItems.map(it => `<div class="trace-stat-pill ${esc(it.cls)}"><span>${esc(it.label)}</span><strong>${esc(it.val)}</strong></div>`).join('')}
    </div>
    <div class="grid trace-identity-grid trace-identity-grid-2 mt-12">
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">反查关联项目（${esc(projects.length)}）</div>
        ${traceRenderMatchedProjectsList(projects, true)}
      </div>
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">反查关联 Discord 用户（${esc(users.length)}）</div>
        ${traceRenderMatchedDiscordUsersList(users, true)}
      </div>
    </div>
  </div>`;
}

function traceRenderIPSectionTabs(data) {
  const s = (data && data.ip_summary) || {};
  const activeCount = Array.isArray(data && data.active_requests) ? data.active_requests.length : 0;
  const recordTotal = Number(data && data.total) || 0;
  const blockTotal = Number(s.block_total) || (Array.isArray(data && data.gateway_blocks) ? data.gateway_blocks.length : 0);
  const discordTotal = Number(s.discord_event_total) || (Array.isArray(data && data.discord_events) ? data.discord_events.length : 0);
  const cur = recordTraceState.ipSectionTab || 'all';
  const tabs = [
    { key: 'all', label: '全部四源' },
    { key: 'active', label: `在途请求 (${activeCount})` },
    { key: 'records', label: `业务历史 (${recordTotal})` },
    { key: 'blocks', label: `门外拦截 (${blockTotal})` },
    { key: 'discord', label: `Discord 审计 (${discordTotal})` },
  ];
  return `<div class="trace-ip-subtabs mt-14px" role="tablist" aria-label="IP 全景数据分区">
    ${tabs.map(t => `<button type="button" class="btn ghost btn-compact ov-tab${cur === t.key ? ' active' : ''}" role="tab" aria-selected="${cur === t.key ? 'true' : 'false'}" data-trace-ip-tab="${esc(t.key)}">${esc(t.label)}</button>`).join('')}
  </div>`;
}

function traceRenderIPGatewayBlocksCard(data) {
  const s = (data && data.ip_summary) || {};
  const blocks = Array.isArray(data && data.gateway_blocks) ? data.gateway_blocks : [];
  const isCidr = !!s.is_cidr;
  const counts = (s.block_counts && typeof s.block_counts === 'object') ? s.block_counts : {};
  const total = Number(s.block_total) || blocks.length;
  const includeNoise = !!(recordTraceState.includeNoise || (data && data.query && data.query.include_noise));

  const catSummaryHtml = Object.keys(TRACE_BLOCK_CAT_META).map(k => {
    const val = Number(counts[k]) || 0;
    if (k === 'noise' && !includeNoise && val === 0) return '';
    const meta = TRACE_BLOCK_CAT_META[k];
    return `<span class="pill pill-sm ${esc(meta.cls)}">${esc(meta.label)} ${esc(val)}</span>`;
  }).filter(Boolean).join('');

  let bodyHtml = '<div class="desc mt-10">当前时间窗内暂无匹配该来源的门外拦截记录。</div>';
  if (blocks.length) {
    const rowsHtml = blocks.map(ev => {
      const catKey = String(ev.category || '').toLowerCase();
      const meta = TRACE_BLOCK_CAT_META[catKey] || { label: catKey || '未知', cls: 'pill-dim' };
      const lastTs = Number(ev.last_ts) || Number(ev.ts) || 0;
      const firstTs = Number(ev.ts) || lastTs;
      const hits = Math.max(1, Number(ev.hit_count) || 1);
      const statusCode = Number(ev.status_code) || 0;
      const errCode = String(ev.error_code || '').trim();
      const method = String(ev.method || '-').toUpperCase();
      const reqPath = String(ev.path || '-');
      const summary = String(ev.summary || '').trim();
      const hitHtml = hits > 1
        ? `<span class="pill pill-sm pill-gold font-mono" title="60 秒同源折叠累计命中 ${esc(hits)} 次">×${esc(hits.toLocaleString())}</span>`
        : '<span class="desc font-mono">1</span>';
      const evIp = String(ev.client_ip || '').trim();
      const ipTd = isCidr
        ? `<td class="nowrap">${evIp ? `<button type="button" class="btn-inline-link font-mono" data-trace-jump-q="${esc(evIp)}" data-trace-jump-mode="ip">${esc(evIp)}</button>` : '<span class="desc">-</span>'}</td>`
        : '';
      return `<tr>
        <td class="nowrap font-mono">
          <div>${esc(traceFmtTime(lastTs))}</div>
          ${hits > 1 && firstTs !== lastTs ? `<div class="desc">首次 ${esc(traceFmtTime(firstTs).slice(11))}</div>` : ''}
        </td>
        <td class="nowrap"><span class="pill pill-sm ${esc(meta.cls)}">${esc(meta.label)}</span></td>
        ${ipTd}
        <td class="nowrap">
          <span class="pill pill-sm ${statusCode === 403 || statusCode === 429 ? 'pill-err' : (statusCode === 401 ? 'pill-gold' : 'pill-dim')} font-mono">${esc(statusCode || '-')}</span>
          ${errCode ? `<div class="mt-4px"><code class="font-mono">${esc(errCode)}</code></div>` : ''}
        </td>
        <td class="gb-path-cell">
          <span class="pill pill-sm pill-dim font-mono">${esc(method)}</span>
          <code class="font-mono gb-path-code">${esc(reqPath)}</code>
        </td>
        <td class="nowrap">${hitHtml}</td>
        <td class="gb-summary-cell">${summary ? esc(summary) : '<span class="desc">-</span>'}</td>
      </tr>`;
    }).join('');

    bodyHtml = `<div class="table-wrap mt-10">
      <table class="stats-table gb-table">
        <thead>
          <tr>
            <th scope="col">最近命中时间</th>
            <th scope="col">分类</th>
            ${isCidr ? '<th scope="col">来源 IP</th>' : ''}
            <th scope="col">状态码 / 错误码</th>
            <th scope="col">方法与路径</th>
            <th scope="col">命中次数</th>
            <th scope="col">脱敏摘要</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>`;
  }

  return `<div class="card glass trace-section-card mt-14px">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">门外拦截记录 <span class="label-gold">(${esc(total)} 条)</span></h3>
        ${catSummaryHtml}
      </div>
      <label class="models-inline-check gb-noise-toggle" for="traceIPIncludeNoiseCheck">
        <input type="checkbox" id="traceIPIncludeNoiseCheck" ${includeNoise ? 'checked' : ''}>
        <span>显示噪音（404/405）</span>
      </label>
    </div>
    ${bodyHtml}
  </div>`;
}

// ── 身份与项目视图（kind === 'identity'） ─────────────────────────────────────

function traceRenderIdentitySummaryCard(data) {
  const summary = (data && data.identity_summary && typeof data.identity_summary === 'object')
    ? data.identity_summary
    : {};
  const projects = Array.isArray(summary.matched_projects) ? summary.matched_projects : [];
  const users = Array.isArray(summary.matched_discord_users) ? summary.matched_discord_users : [];
  const ips = Array.isArray(summary.recent_ips) ? summary.recent_ips : [];
  const stats = (summary.stats && typeof summary.stats === 'object') ? summary.stats : {};

  const total = Number(stats.total) || 0;
  const success = Number(stats.success) || 0;
  const errors = Number(stats.errors) || 0;
  const canceled = Number(stats.canceled) || 0;
  const intercepted = Number(stats.intercepted) || 0;
  const total429 = Number(stats.total_429) || 0;

  const statItems = [
    { label: '匹配请求总数', val: total.toLocaleString(), cls: '' },
    { label: '成功', val: success.toLocaleString(), cls: 'tone-ok' },
    { label: '失败', val: errors.toLocaleString(), cls: errors > 0 ? 'tone-err' : '' },
    { label: '已取消（499）', val: canceled.toLocaleString(), cls: '' },
    { label: '请求非法', val: intercepted.toLocaleString(), cls: intercepted > 0 ? 'tone-gold' : '' },
    { label: '累计 429', val: total429.toLocaleString(), cls: total429 > 0 ? 'tone-err' : '' },
  ];

  const queryLabel = String((data && data.query && data.query.raw) || recordTraceState.query || '').trim();
  const ipsHtml = ips.length
    ? `<div class="trace-chip-list">${ips.map(entry => {
        const ip = typeof entry === 'string' ? entry : String((entry && entry.ip) || '').trim();
        const blocked = typeof entry === 'object' && entry ? !!entry.blocked : false;
        if (!ip) return '';
        const note = `身份追踪：${queryLabel || ip}`;
        const actionHtml = blocked
          ? `<span class="pill pill-sm pill-err">已拉黑</span><button type="button" class="btn ghost btn-xs btn-tone-ok" data-trace-unblock-ip="${esc(ip)}">解除拉黑</button>`
          : `<button type="button" class="btn danger btn-xs" data-trace-block-ip="${esc(ip)}" data-trace-block-note="${esc(note)}">拉黑</button>`;
        return `<div class="trace-entity-chip">
          <code class="font-mono">${esc(ip)}</code>
          <div class="inline-controls-tight">
            <button type="button" class="btn ghost btn-xs" data-trace-copy-text="${esc(ip)}">复制</button>
            <button type="button" class="btn ghost btn-xs" data-trace-jump-q="${esc(ip)}" data-trace-jump-mode="ip">追踪 IP</button>
            ${actionHtml}
          </div>
        </div>`;
      }).join('')}</div>`
    : '<div class="desc">暂无近期来源 IP 记录</div>';

  return `<div class="card glass trace-section-card">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">身份与项目档案汇总</h3>
        <span class="pill pill-sm pill-blue">${esc(projects.length)} 个项目</span>
        <span class="pill pill-sm pill-gold">${esc(users.length)} 位用户</span>
        <span class="pill pill-sm pill-dim">${esc(ips.length)} 个近期 IP</span>
      </div>
    </div>

    <div class="trace-identity-stats-bar mt-12">
      ${statItems.map(it => `<div class="trace-stat-pill ${esc(it.cls)}"><span>${esc(it.label)}</span><strong>${esc(it.val)}</strong></div>`).join('')}
    </div>

    <div class="grid trace-identity-grid trace-identity-grid-3 mt-12">
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">命中的项目与昵称</div>
        ${traceRenderMatchedProjectsList(projects, projects.length > 1)}
      </div>
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">关联 Discord 用户</div>
        ${traceRenderMatchedDiscordUsersList(users, false)}
      </div>
      <div class="trace-subbox">
        <div class="trace-kv-label mb-6">近期来源 IP</div>
        ${ipsHtml}
      </div>
    </div>
  </div>`;
}

// ── 出口节点视图（kind === 'node'）与全局条件视图（kind === 'global'） ────────

function traceRenderNodeSummaryCard(data) {
  const s = (data && data.node_summary && typeof data.node_summary === 'object') ? data.node_summary : {};
  const keyword = String(s.keyword || (data && data.query && data.query.raw) || recordTraceState.query || '').trim();
  const matchedNodes = Array.isArray(s.matched_nodes) ? s.matched_nodes : [];
  const stats = (s.stats && typeof s.stats === 'object') ? s.stats : {};

  const total = Number(stats.total) || 0;
  const success = Number(stats.success) || 0;
  const errors = Number(stats.errors) || 0;
  const canceled = Number(stats.canceled) || 0;
  const intercepted = Number(stats.intercepted) || 0;
  const total429 = Number(stats.total_429) || 0;
  const avgFirstMs = Number(stats.avg_first_ms) || 0;
  const rateText = traceFormatRate(success, total, intercepted);

  const statItems = [
    { label: '总请求', val: total.toLocaleString(), cls: '' },
    { label: '成功率', val: rateText, cls: 'tone-ok' },
    { label: '成功 / 失败', val: `${success.toLocaleString()} / ${errors.toLocaleString()}`, cls: errors > 0 ? 'tone-err' : '' },
    { label: '累计 429', val: total429.toLocaleString(), cls: total429 > 0 ? 'tone-err' : '' },
    { label: '平均首字耗时', val: traceFmtShortMs(avgFirstMs), cls: '' },
    { label: '请求非法', val: intercepted.toLocaleString(), cls: intercepted > 0 ? 'tone-gold' : '' },
    { label: '已取消 499', val: canceled.toLocaleString(), cls: '' },
  ];

  const nodesHtml = matchedNodes.length
    ? `<div class="trace-node-chips mt-10">
        <span class="desc">匹配节点（${esc(matchedNodes.length)}）：</span>
        ${matchedNodes.map(name => `<button type="button" class="pill pill-sm pill-blue trace-node-chip-btn" data-trace-jump-q="${esc(name)}" data-trace-jump-mode="node">${esc(name)}</button>`).join('')}
      </div>`
    : '';

  const emptyMsgHtml = (!data.found && data.message)
    ? `<div class="desc mt-10">${esc(data.message)}</div>`
    : '';

  return `<div class="card glass trace-section-card">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">出口节点诊断档案</h3>
        ${keyword ? `<code class="font-mono trace-ip-code">${esc(keyword)}</code>` : ''}
        <span class="pill pill-sm pill-blue">${esc(matchedNodes.length)} 个匹配节点</span>
      </div>
    </div>
    ${emptyMsgHtml}
    <div class="trace-identity-stats-bar mt-12">
      ${statItems.map(it => `<div class="trace-stat-pill ${esc(it.cls)}"><span>${esc(it.label)}</span><strong>${esc(it.val)}</strong></div>`).join('')}
    </div>
    ${nodesHtml}
  </div>`;
}

function traceRenderGlobalSummaryCard(data) {
  const s = (data && data.global_summary && typeof data.global_summary === 'object') ? data.global_summary : {};
  const stats = (s.stats && typeof s.stats === 'object') ? s.stats : {};
  const q = (data && data.query) || {};

  const total = Number(stats.total) || 0;
  const success = Number(stats.success) || 0;
  const errors = Number(stats.errors) || 0;
  const canceled = Number(stats.canceled) || 0;
  const intercepted = Number(stats.intercepted) || 0;
  const total429 = Number(stats.total_429) || 0;
  const avgFirstMs = Number(stats.avg_first_ms) || 0;
  const rateText = traceFormatRate(success, total, intercepted);

  const condTags = [];
  const effRange = String(q.effective_range || q.range || recordTraceState.range || '').trim();
  if (effRange && effRange !== 'all') condTags.push(`时间：${TRACE_RANGE_LABELS[effRange] || effRange}`);
  if (q.from_ts || q.to_ts) condTags.push(`区间：${traceFmtTime(q.from_ts)} ~ ${traceFmtTime(q.to_ts)}`);
  const outKey = String(q.outcome || (q.only_failed ? 'failed' : '')).trim();
  if (outKey) condTags.push(`结果：${TRACE_OUTCOME_LABELS[outKey] || outKey}`);
  if (q.status_code) condTags.push(`HTTP ${q.status_code}`);
  if (q.model) condTags.push(`模型含「${q.model}」`);
  if (q.error_q) condTags.push(`错误含「${q.error_q}」`);

  const statItems = [
    { label: '匹配请求总数', val: total.toLocaleString(), cls: '' },
    { label: '成功率', val: rateText, cls: 'tone-ok' },
    { label: '成功 / 失败', val: `${success.toLocaleString()} / ${errors.toLocaleString()}`, cls: errors > 0 ? 'tone-err' : '' },
    { label: '请求非法', val: intercepted.toLocaleString(), cls: intercepted > 0 ? 'tone-gold' : '' },
    { label: '已取消 499', val: canceled.toLocaleString(), cls: '' },
    { label: '累计 429', val: total429.toLocaleString(), cls: total429 > 0 ? 'tone-err' : '' },
    { label: '平均首字耗时', val: traceFmtShortMs(avgFirstMs), cls: '' },
  ];

  const emptyMsgHtml = (!data.found && data.message)
    ? `<div class="desc mt-10">${esc(data.message)}</div>`
    : '';

  return `<div class="card glass trace-section-card">
    <div class="trace-card-head">
      <div class="trace-head-title-row">
        <h3 class="section-subtitle m-0">全局条件检索汇总</h3>
        ${condTags.map(t => `<span class="pill pill-sm pill-gold">${esc(t)}</span>`).join('')}
      </div>
    </div>
    ${emptyMsgHtml}
    <div class="trace-identity-stats-bar mt-12">
      ${statItems.map(it => `<div class="trace-stat-pill ${esc(it.cls)}"><span>${esc(it.label)}</span><strong>${esc(it.val)}</strong></div>`).join('')}
    </div>
  </div>`;
}

// ── 主渲染与状态同步 ──────────────────────────────────────────────────────────

function syncTraceCopyJsonButton() {
  const btn = $('#btnTraceCopyJson');
  if (!btn) return;
  const d = recordTraceState.data;
  if (!d) {
    btn.disabled = true;
    return;
  }
  if (TRACE_LIST_KINDS.has(d.kind)) {
    const hasAnyList = !!(
      d.found ||
      (Array.isArray(d.records) && d.records.length) ||
      (Array.isArray(d.active_requests) && d.active_requests.length) ||
      (Array.isArray(d.gateway_blocks) && d.gateway_blocks.length) ||
      (Array.isArray(d.discord_events) && d.discord_events.length)
    );
    btn.disabled = !hasAnyList;
    return;
  }
  const hasAny = !!(d.found || (Array.isArray(d.http_logs) && d.http_logs.length) || (Array.isArray(d.race_logs) && d.race_logs.length) || (d.runtime_logs && Array.isArray(d.runtime_logs.matched) && d.runtime_logs.matched.length));
  btn.disabled = !hasAny;
}

function renderRecordTraceResult() {
  bindRecordTraceEvents();
  recordTraceState.payloadCache.clear();
  const box = $('#traceResultContainer');
  const statusEl = $('#traceStatusBanner');
  syncTraceCopyJsonButton();

  if (statusEl) {
    if (recordTraceState.loading) {
      statusEl.textContent = recordTraceState.query
        ? `正在追踪「${recordTraceState.query}」…`
        : '正在按筛选条件检索全局记录…';
      if (statusEl.classList) statusEl.classList.remove('hidden', 'req-status-err');
    } else if (recordTraceState.error) {
      statusEl.textContent = recordTraceState.error;
      if (statusEl.classList) {
        statusEl.classList.remove('hidden');
        statusEl.classList.add('req-status-err');
      }
    } else if (recordTraceState.data && recordTraceState.data.query) {
      const q = recordTraceState.data.query;
      const modeLabel = TRACE_MODE_LABELS[q.mode] || TRACE_KIND_LABELS[recordTraceState.data.kind] || q.mode || '自动识别';
      const parts = [];
      if (q.raw || recordTraceState.query) parts.push(q.raw || recordTraceState.query);
      const effRange = q.effective_range || q.range;
      if (effRange && effRange !== 'all') parts.push(TRACE_RANGE_LABELS[effRange] || effRange);
      const outKey = q.outcome || (q.only_failed ? 'failed' : '');
      if (outKey) parts.push(TRACE_OUTCOME_LABELS[outKey] || outKey);
      if (q.status_code) parts.push(`HTTP ${q.status_code}`);
      if (q.model) parts.push(`模型:${q.model}`);
      if (q.error_q) parts.push(`错误:${q.error_q}`);
      statusEl.textContent = `查询方式：${modeLabel}${parts.length ? `（${parts.join(' · ')}）` : ''}`;
      if (statusEl.classList) statusEl.classList.remove('hidden', 'req-status-err');
    } else {
      statusEl.textContent = '';
      if (statusEl.classList) statusEl.classList.add('hidden');
    }
  }

  if (!box) return;
  if (recordTraceState.loading) {
    box.innerHTML = `${traceRenderBackToIdentityBar()}<div class="card glass"><div class="desc">正在检索数据库、在途快照、门外拦截、Discord 审计与运行日志文件…</div></div>`;
    return;
  }
  if (recordTraceState.error) {
    box.innerHTML = `${traceRenderBackToIdentityBar()}<div class="card glass"><div class="req-status-err">${esc(recordTraceState.error)}</div></div>`;
    return;
  }
  const d = recordTraceState.data;
  if (!d) {
    box.innerHTML = `<div class="card glass trace-empty-card">
      <div class="field-heading">输入记录编号、请求 ID、IP / 网段、项目 ID、昵称或节点名开始追踪</div>
      <div class="desc">支持输入 <code>#12345</code>、24 位 <code>req_id</code>、IPv4/IPv6 或 CIDR 网段（如 <code>203.0.113.10</code>、<code>198.51.100.0/24</code>）、Google Cloud Project ID、项目或 Discord 昵称、出口节点名；也可留空关键词，直接使用下方组合筛选条执行全站异常检索。</div>
    </div>`;
    return;
  }

  if (d.kind === 'ip') {
    const tab = recordTraceState.ipSectionTab || 'all';
    const sections = [
      traceRenderIPSummaryCard(d),
      traceRenderIPSectionTabs(d),
    ];
    if (tab === 'all' || tab === 'active') {
      sections.push(traceRenderActiveRequestsCard(d, { title: '当前匹配到的在途请求', showEmpty: tab === 'active' }));
    }
    if (tab === 'all' || tab === 'records') {
      sections.push(traceRenderRecordsTableCard(d, { title: '业务请求历史', showUserCol: true, showNodeCol: true }));
    }
    if (tab === 'all' || tab === 'blocks') {
      sections.push(traceRenderIPGatewayBlocksCard(d));
    }
    if (tab === 'all' || tab === 'discord') {
      sections.push(traceRenderDiscordEventsCard(d.discord_events, d.ip_summary && d.ip_summary.discord_event_total, { title: 'Discord 认证审计事件', showEmpty: true }));
    }
    box.innerHTML = sections.join('');
    return;
  }

  if (d.kind === 'identity') {
    const hasRecords = Array.isArray(d.records) && d.records.length > 0;
    const hasActive = Array.isArray(d.active_requests) && d.active_requests.length > 0;
    const hasDiscordEvs = Array.isArray(d.discord_events) && d.discord_events.length > 0;
    const sum = d.identity_summary || {};
    const hasEntities = (Array.isArray(sum.matched_projects) && sum.matched_projects.length > 0)
      || (Array.isArray(sum.matched_discord_users) && sum.matched_discord_users.length > 0);
    if (!d.found && !hasRecords && !hasActive && !hasEntities && !hasDiscordEvs) {
      const msg = String(d.message || '').trim() || `未找到与「${recordTraceState.query}」匹配的项目、用户或请求记录。`;
      box.innerHTML = `<div class="card glass trace-empty-card">
        <div class="field-heading">未查到相关身份或请求记录</div>
        <div class="desc">${esc(msg)}</div>
      </div>`;
      return;
    }
    const showDiscordCard = hasDiscordEvs
      || Number(d.discord_event_total) > 0
      || (Array.isArray(sum.matched_discord_users) && sum.matched_discord_users.length > 0);
    box.innerHTML = [
      traceRenderIdentitySummaryCard(d),
      traceRenderActiveRequestsCard(d, { title: '当前匹配到的在途请求', showEmpty: false }),
      traceRenderRecordsTableCard(d, { title: '关联请求历史', showUserCol: false, showNodeCol: false }),
      showDiscordCard ? traceRenderDiscordEventsCard(d.discord_events, d.discord_event_total, { title: '近期 Discord 审计事件', showEmpty: true }) : '',
    ].join('');
    return;
  }

  if (d.kind === 'node') {
    box.innerHTML = [
      traceRenderNodeSummaryCard(d),
      traceRenderActiveRequestsCard(d, { title: '当前命中该节点的在途请求', showEmpty: false }),
      traceRenderRecordsTableCard(d, { title: '出口节点请求历史', showUserCol: true, showNodeCol: true }),
    ].join('');
    return;
  }

  if (d.kind === 'global') {
    box.innerHTML = [
      traceRenderGlobalSummaryCard(d),
      traceRenderActiveRequestsCard(d, { title: '匹配筛选条件的在途请求', showEmpty: false }),
      traceRenderRecordsTableCard(d, { title: '全局条件匹配记录', showUserCol: true, showNodeCol: true }),
    ].join('');
    return;
  }

  const hasAux = (Array.isArray(d.http_logs) && d.http_logs.length > 0)
    || (Array.isArray(d.race_logs) && d.race_logs.length > 0)
    || (d.runtime_logs && Array.isArray(d.runtime_logs.matched) && d.runtime_logs.matched.length > 0);
  if (!d.found && !hasAux) {
    const msg = String(d.message || '').trim() || `未找到与「${recordTraceState.query}」匹配的请求记录、HTTP 诊断日志或运行日志。`;
    const scanned = (d.runtime_logs && Array.isArray(d.runtime_logs.scanned_files) && d.runtime_logs.scanned_files.length)
      ? `<div class="desc mt-8">已扫描日志文件：${esc(d.runtime_logs.scanned_files.join('、'))}</div>`
      : '';
    box.innerHTML = `${traceRenderBackToIdentityBar()}<div class="card glass trace-empty-card">
      <div class="field-heading">未查到相关记录</div>
      <div class="desc">${esc(msg)}</div>
      ${scanned}
    </div>`;
    return;
  }

  box.innerHTML = [
    traceRenderBackToIdentityBar(),
    traceRenderOverviewCard(d),
    traceRenderIdentityCard(d),
    traceRenderHttpLogsCard(d),
    traceRenderRaceLogsCard(d),
    traceRenderRuntimeLogsCard(d),
  ].join('');
}

// ── 钻取、返回、分页与查询执行 ────────────────────────────────────────────────

function drillDownRecordTrace(targetQ) {
  const cleanTarget = String(targetQ || '').trim();
  if (!cleanTarget) return false;
  if (recordTraceState.data && TRACE_LIST_KINDS.has(recordTraceState.data.kind)) {
    recordTraceState.backContext = {
      query: recordTraceState.query,
      mode: recordTraceState.mode,
      range: recordTraceState.range,
      explicitRangeAll: recordTraceState.explicitRangeAll,
      fromTime: recordTraceState.fromTime,
      toTime: recordTraceState.toTime,
      fromTs: recordTraceState.fromTs,
      toTs: recordTraceState.toTs,
      outcome: recordTraceState.outcome,
      onlyFailed: recordTraceState.onlyFailed,
      statusCode: recordTraceState.statusCode,
      model: recordTraceState.model,
      errorQ: recordTraceState.errorQ,
      includeNoise: recordTraceState.includeNoise,
      ipSectionTab: recordTraceState.ipSectionTab,
      limit: recordTraceState.limit,
      offset: recordTraceState.offset,
      data: recordTraceState.data,
      stale: false,
    };
  }
  const forceMode = /^#?\d+$/.test(cleanTarget) ? 'record_id' : 'req_id';
  return runRecordTraceSearch(cleanTarget, {
    preserveBackContext: true,
    forceMode,
  });
}

function returnToIdentityTraceList() {
  const back = recordTraceState.backContext;
  if (!back) return false;
  recordTraceState.backContext = null;
  recordTraceState.query = back.query;
  recordTraceState.mode = normalizeTraceUiMode(back.mode);
  recordTraceState.range = back.range || 'all';
  recordTraceState.explicitRangeAll = !!back.explicitRangeAll;
  recordTraceState.fromTime = back.fromTime || '';
  recordTraceState.toTime = back.toTime || '';
  recordTraceState.fromTs = Number(back.fromTs) || 0;
  recordTraceState.toTs = Number(back.toTs) || 0;
  recordTraceState.outcome = back.outcome || '';
  recordTraceState.onlyFailed = !!back.onlyFailed;
  recordTraceState.statusCode = back.statusCode || '';
  recordTraceState.model = back.model || '';
  recordTraceState.errorQ = back.errorQ || '';
  recordTraceState.includeNoise = !!back.includeNoise;
  recordTraceState.ipSectionTab = back.ipSectionTab || 'all';
  recordTraceState.limit = back.limit || 50;
  recordTraceState.offset = back.offset || 0;
  recordTraceState.error = '';

  const input = $('#traceQueryInput');
  if (input) input.value = back.query;
  syncTraceSearchControlsUI();

  if (back.stale) {
    return runRecordTraceSearch(back.query, {
      mode: back.mode,
      range: back.range,
      explicitRangeAll: back.explicitRangeAll,
      fromTs: back.fromTs,
      toTs: back.toTs,
      outcome: back.outcome,
      onlyFailed: back.onlyFailed,
      statusCode: back.statusCode,
      model: back.model,
      errorQ: back.errorQ,
      includeNoise: back.includeNoise,
      limit: back.limit,
      offset: back.offset,
    });
  }
  recordTraceState.data = back.data;
  recordTraceState.loading = false;
  renderRecordTraceResult();
  return true;
}

function goIdentityTracePage(page) {
  const total = Number(recordTraceState.data && recordTraceState.data.total) || 0;
  const limit = Math.max(1, Number(recordTraceState.data && recordTraceState.data.limit) || Number(recordTraceState.limit) || 50);
  const totalPages = Math.max(1, Math.ceil(total / limit));
  const clamped = Math.min(Math.max(1, Math.floor(Number(page) || 1)), totalPages);
  const nextOffset = (clamped - 1) * limit;
  if (nextOffset === recordTraceState.offset && recordTraceState.data && TRACE_LIST_KINDS.has(recordTraceState.data.kind)) {
    return false;
  }
  recordTraceState.limit = limit;
  recordTraceState.offset = nextOffset;
  return runRecordTraceSearch(recordTraceState.query, {
    mode: recordTraceState.mode,
    limit,
    offset: nextOffset,
  });
}

async function runRecordTraceSearch(explicitQuery, opts = {}) {
  if (explicitQuery && typeof explicitQuery === 'object') {
    opts = explicitQuery;
    explicitQuery = opts.q !== undefined ? opts.q : '';
  }
  const input = $('#traceQueryInput');
  const raw = explicitQuery !== undefined ? String(explicitQuery) : (input ? String(input.value || '') : '');
  const q = raw.trim();
  if (input && explicitQuery !== undefined) input.value = q;

  const modeSel = $('#traceModeSelect');
  const domFilters = readTraceFiltersFromDOM();
  const uiMode = opts.mode !== undefined
    ? normalizeTraceUiMode(opts.mode)
    : (modeSel && modeSel.value ? normalizeTraceUiMode(modeSel.value) : recordTraceState.mode);

  const range = opts.range !== undefined ? String(opts.range || 'all') : domFilters.range;
  const explicitRangeAll = opts.explicitRangeAll !== undefined
    ? !!opts.explicitRangeAll
    : (opts.range === 'all' ? true : recordTraceState.explicitRangeAll);
  const fromTs = opts.fromTs !== undefined ? Number(opts.fromTs) || 0 : domFilters.fromTs;
  const toTs = opts.toTs !== undefined ? Number(opts.toTs) || 0 : domFilters.toTs;
  const outcome = opts.outcome !== undefined ? String(opts.outcome || '') : domFilters.outcome;
  const onlyFailed = opts.onlyFailed !== undefined ? !!opts.onlyFailed : (domFilters.onlyFailed || outcome === 'failed');
  const statusCode = opts.statusCode !== undefined ? String(opts.statusCode || '').trim() : domFilters.statusCode;
  const model = opts.model !== undefined ? String(opts.model || '').trim() : domFilters.model;
  const errorQ = opts.errorQ !== undefined ? String(opts.errorQ || '').trim() : domFilters.errorQ;
  const includeNoise = opts.includeNoise !== undefined ? !!opts.includeNoise : !!recordTraceState.includeNoise;
  const limit = opts.limit !== undefined ? Number(opts.limit) || 50 : (recordTraceState.limit || 50);
  const offset = opts.offset !== undefined ? Math.max(0, Number(opts.offset) || 0) : 0;

  if (range === 'custom' && fromTs > 0 && toTs > 0 && fromTs > toTs) {
    toast('自定义起始时间不能晚于结束时间', 'err');
    return false;
  }
  if (statusCode !== '') {
    const codeNum = Number(statusCode);
    if (!Number.isSafeInteger(codeNum) || codeNum < 100 || codeNum > 599) {
      toast('HTTP 状态码须为 100–599 之间的整数', 'err');
      return false;
    }
  }

  const effectiveFilters = { range, fromTs, toTs, outcome, onlyFailed, statusCode, model, errorQ };
  const filtersActive = hasActiveTraceFilters(effectiveFilters);

  if (!q && uiMode !== 'global' && !filtersActive) {
    toast('请输入查询关键词，或选择「全局条件筛选」并设置筛选条件', 'err');
    return false;
  }
  if (!API.records || typeof API.records.trace !== 'function') {
    toast('记录追踪接口尚未就绪', 'err');
    return false;
  }

  let reqMode = opts.forceMode || resolveTraceRequestMode(opts.mode !== undefined ? opts.mode : uiMode, q);
  if (!q && reqMode === 'auto' && filtersActive) {
    reqMode = 'global';
  }

  if (!opts.preserveBackContext) {
    recordTraceState.backContext = null;
    recordTraceState.mode = (!q && reqMode === 'global') ? 'global' : uiMode;
    recordTraceState.range = range;
    recordTraceState.explicitRangeAll = (range === 'all') && explicitRangeAll;
    recordTraceState.fromTs = fromTs;
    recordTraceState.toTs = toTs;
    recordTraceState.fromTime = domFilters.fromTime || (fromTs > 0 ? traceDateTimeLocalFromUnix(fromTs) : '');
    recordTraceState.toTime = domFilters.toTime || (toTs > 0 ? traceDateTimeLocalFromUnix(toTs) : '');
    recordTraceState.outcome = outcome;
    recordTraceState.onlyFailed = onlyFailed;
    recordTraceState.statusCode = statusCode;
    recordTraceState.model = model;
    recordTraceState.errorQ = errorQ;
    recordTraceState.includeNoise = includeNoise;
    recordTraceState.limit = limit;
    recordTraceState.offset = offset;
    if (reqMode !== 'ip') recordTraceState.ipSectionTab = 'all';
    syncTraceSearchControlsUI();
  }

  const gen = ++recordTraceState.gen;
  if (recordTraceState.abort) {
    try { recordTraceState.abort.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  recordTraceState.abort = controller;
  recordTraceState.query = q;
  recordTraceState.loading = true;
  recordTraceState.error = '';

  const btn = $('#btnTraceSearch');
  if (btn) btn.disabled = true;
  renderRecordTraceResult();

  const traceOpts = {
    mode: reqMode,
    limit,
    offset,
    signal: controller ? controller.signal : undefined,
  };
  if (range && range !== 'all' && range !== 'custom') traceOpts.range = range;
  else if (range === 'all' && explicitRangeAll) traceOpts.range = 'all';
  if (range === 'custom') {
    if (fromTs > 0) traceOpts.from_ts = fromTs;
    if (toTs > 0) traceOpts.to_ts = toTs;
  }
  if (outcome) traceOpts.outcome = outcome;
  if (onlyFailed) traceOpts.only_failed = true;
  if (statusCode) traceOpts.status_code = Number(statusCode);
  if (model) traceOpts.model = model;
  if (errorQ) traceOpts.error_q = errorQ;
  if (reqMode === 'ip' || includeNoise) traceOpts.include_noise = includeNoise;

  try {
    const res = await API.records.trace(q, traceOpts, controller ? controller.signal : undefined);
    if (gen !== recordTraceState.gen) return false;
    recordTraceState.data = res || { ok: true, found: false };
    recordTraceState.loading = false;
    renderRecordTraceResult();
    return true;
  } catch (e) {
    if (e && e.name === 'AbortError') return false;
    if (gen !== recordTraceState.gen) return false;
    recordTraceState.loading = false;
    recordTraceState.data = null;
    recordTraceState.error = '记录追踪查询失败: ' + ((e && e.message) || '未知错误');
    renderRecordTraceResult();
    toast(recordTraceState.error, 'err');
    return false;
  } finally {
    if (recordTraceState.abort === controller) recordTraceState.abort = null;
    if (gen === recordTraceState.gen && btn) btn.disabled = false;
  }
}

function clearRecordTrace() {
  recordTraceState.gen++;
  if (recordTraceState.abort) {
    try { recordTraceState.abort.abort(); } catch (_) {}
    recordTraceState.abort = null;
  }
  recordTraceState.loading = false;
  recordTraceState.query = '';
  recordTraceState.mode = 'auto';
  recordTraceState.range = 'all';
  recordTraceState.explicitRangeAll = false;
  recordTraceState.fromTime = '';
  recordTraceState.toTime = '';
  recordTraceState.fromTs = 0;
  recordTraceState.toTs = 0;
  recordTraceState.outcome = '';
  recordTraceState.onlyFailed = false;
  recordTraceState.statusCode = '';
  recordTraceState.model = '';
  recordTraceState.errorQ = '';
  recordTraceState.includeNoise = false;
  recordTraceState.ipSectionTab = 'all';
  recordTraceState.offset = 0;
  recordTraceState.backContext = null;
  recordTraceState.data = null;
  recordTraceState.error = '';
  recordTraceState.payloadCache.clear();
  const input = $('#traceQueryInput');
  if (input) input.value = '';
  syncTraceSearchControlsUI();
  renderRecordTraceResult();
}

function copyRecordTraceSummaryJSON(btn) {
  if (!recordTraceState.data) {
    toast('暂无可复制的追踪摘要', 'err');
    return false;
  }
  const jsonText = JSON.stringify(recordTraceState.data, null, 2);
  if (typeof copyText === 'function') {
    copyText(jsonText, btn);
    return true;
  }
  return false;
}
