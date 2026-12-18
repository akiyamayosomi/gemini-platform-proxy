// 公共服务：服务开关与密钥、公告与展示、项目路由状态

const PUBLIC_STATUS_FIELDS = [
  {
    k: 'public_active_fields',
    label: '在途请求表列配置',
    choices: [
      ['request_adjusted', '请求调整'],
      ['thinking_strength', '思考强度'],
      ['id', '匿名编号'],
      ['model', '使用模型'],
      ['state', '状态'],
      ['elapsed_ms', '总时间'],
      ['first_ms', '总首字'],
      ['attempts', 'Express 尝试次数'],
      ['retries', 'Express 重试次数'],
      ['rate_limits', '累计 429'],
      ['upstream_active', '实际上游在途'],
      ['first_data', '收到首数据'],
      ['waiting', '等待首数据'],
      ['express_active', 'Express 在途'],
      ['prompt_tokens', '输入 Token'],
      ['output_tokens', '输出 Token'],
      ['tps', 'TPS'],
      ['total_tokens', '总 Token'],
      ['streaming', '流式请求'],
      ['anti_truncate', '抗截断'],
      ['continuation_triggered', '长解码续传'],
      ['continuation_segments', '续传段数'],
      ['cached_tokens', '缓存 Token'],
      ['thought_tokens', '思考 Token'],
      ['tool_input_tokens', '工具输入 Token'],
      ['usage_source', '用量来源'],
      ['cost', '花费'],
      ['exchange_rate', 'USD/CNY 汇率'],
      ['usage_metadata', '用量明细'],
      ['cost_details', '计价明细'],
      ['response_mode', '回应方式'],
      ['request_id', '请求 ID'],
      ['username', '用户ID'],
      ['api_key_name', '服务鉴权 Key 名称'],
      ['node_name', '节点名称'],
      ['requested_model', '原始请求模型'],
      ['channel', '渠道'],
      ['attempt_first_ms', '首字'],
      ['client_first_ms', '客户端首帧'],
      ['started_at', '发起时间'],
      ['express_project', '进行中的项目名'],
      ['express_group', '当前项目ID'],
      ['node_rate_limits', '当前节点连续 429'],
      ['http_status', '最近 HTTP 状态码'],
      ['finish_reason', '结束原因'],
      ['tracking', '已跟踪上游'],
      ['express_first_data', 'Express 首数据数'],
      ['success', '是否成功'],
      ['active_id', '在途序号'],
      ['record_id', '记录编号'],
      ['raw_status', '处理状态'],
      ['tried_nodes', '已尝试节点数'],
      ['pvp_attempts', '上游总尝试数（含重复节点）'],
      ['current_wait_ms', '排队时间'],
      ['family', '模型家族'],
      ['api_protocol', '接入协议'],
      ['priority_headers', '优先路由头'],
      ['search_grounding', '联网搜索'],
      ['thought_keepalive', '思考保活剥离'],
      ['signature_fallback', '缺签自动补齐'],
      ['queue_timeout_sec', '生效排队超时'],
      ['express_location', '命中地区'],
      ['credential_count', '轮询 Key 组数'],
      ['outbound_mode', '出站方式'],
      ['node_protocol', '节点协议'],
      ['brewing_ms', '思考酝酿耗时'],
      ['retry_wait_ms', '重试等待耗时'],
      ['cache_hit_rate', '缓存命中率'],
      ['uncached_prompt_tokens', '未缓存输入 Token'],
      ['thought_ratio', '思考 Token 占比'],
    ],
  },
  {
    k: 'public_history_fields',
    label: '近期历史表列配置',
    choices: [
      ['request_adjusted', '请求调整'],
      ['thinking_strength', '思考强度'],
      ['time', '完成时间'],
      ['model', '使用模型'],
      ['channel', '渠道'],
      ['result', '结果'],
      ['raw_status', '处理状态'],
      ['status', 'HTTP 状态码'],
      ['first_ms', '总首字'],
      ['attempt_first_ms', '首字'],
      ['total_ms', '总耗时'],
      ['prompt_tokens', '输入 Token'],
      ['output_tokens', '输出 Token'],
      ['tps', 'TPS'],
      ['total_tokens', '总 Token'],
      ['streaming', '流式请求'],
      ['anti_truncate', '抗截断'],
      ['continuation_triggered', '长解码续传'],
      ['continuation_segments', '续传段数'],
      ['cached_tokens', '缓存 Token'],
      ['thought_tokens', '思考 Token'],
      ['tool_input_tokens', '工具输入 Token'],
      ['usage_source', '用量来源'],
      ['cost', '花费'],
      ['exchange_rate', 'USD/CNY 汇率'],
      ['usage_metadata', '用量明细'],
      ['cost_details', '计价明细'],
      ['response_mode', '回应方式'],
      ['request_id', '请求 ID'],
      ['username', '用户ID'],
      ['api_key_name', '服务鉴权 Key 名称'],
      ['node_name', '节点名称'],
      ['requested_model', '原始请求模型'],
      ['client_first_ms', '客户端首帧'],
      ['record_id', '记录编号'],
      ['exact_time', '精确完成时间（秒）'],
      ['family', '模型家族'],
      ['output_ms', '输出耗时'],
      ['finish_reason', '结束原因'],
      ['integrity', '完整性'],
      ['error_reason', '详细错误'],
      ['anti_truncate_transport', '抗截断传输方式'],
      ['tool_transport_audit', '工具与项目识别记录'],
      ['node_address', '节点地址（不含凭据）'],
      ['success', '是否成功'],
      ['express_project', '响应项目名'],
      ['express_group', '当前项目ID'],
      ['credential_projects', '传入项目组列表'],
      ['tried_nodes', '已尝试节点数'],
      ['pvp_attempts', '上游总尝试数（含重复节点）'],
      ['rate_limits', '累计 429'],
      ['started_at', '发起时间'],
      ['api_protocol', '接入协议'],
      ['priority_headers', '优先路由头'],
      ['search_grounding', '联网搜索'],
      ['thought_keepalive', '思考保活剥离'],
      ['signature_fallback', '缺签自动补齐'],
      ['queue_timeout_sec', '生效排队超时'],
      ['express_location', '命中地区'],
      ['credential_count', '轮询 Key 组数'],
      ['outbound_mode', '出站方式'],
      ['node_protocol', '节点协议'],
      ['brewing_ms', '思考酝酿耗时'],
      ['retry_wait_ms', '重试等待耗时'],
      ['cache_hit_rate', '缓存命中率'],
      ['uncached_prompt_tokens', '未缓存输入 Token'],
      ['thought_ratio', '思考 Token 占比'],
    ],
  },
];

const COL_STUDIO_CATEGORIES = [
  {
    id: 'status',
    title: '基础信息与状态',
    fields: new Set([
      'id', 'active_id', 'time', 'exact_time', 'model', 'requested_model', 'family',
      'request_adjusted', 'thinking_strength', 'state', 'result', 'raw_status',
      'status', 'http_status', 'success', 'finish_reason', 'integrity', 'streaming', 'response_mode',
    ]),
  },
  {
    id: 'perf',
    title: '耗时与速率',
    fields: new Set([
      'first_ms', 'attempt_first_ms', 'client_first_ms', 'current_wait_ms',
      'brewing_ms', 'retry_wait_ms', 'elapsed_ms', 'total_ms', 'output_ms', 'tps', 'started_at',
    ]),
  },
  {
    id: 'usage',
    title: 'Token 与计费',
    fields: new Set([
      'prompt_tokens', 'uncached_prompt_tokens', 'output_tokens', 'total_tokens',
      'cached_tokens', 'cache_hit_rate', 'thought_tokens', 'thought_ratio',
      'tool_input_tokens', 'usage_source', 'cost', 'exchange_rate', 'usage_metadata', 'cost_details',
    ]),
  },
  {
    id: 'route',
    title: '协议与调度',
    fields: new Set([
      'api_protocol', 'priority_headers', 'search_grounding', 'thought_keepalive',
      'signature_fallback', 'queue_timeout_sec', 'express_location', 'credential_count',
      'outbound_mode', 'node_protocol',
    ]),
  },
];

const DEFAULT_COLUMN_WIDTH_HINTS = {
  username: 112,
  model: 126,
  requested_model: 126,
  family: 88,
  api_protocol: 88,
  priority_headers: 92,
  search_grounding: 84,
  thought_keepalive: 104,
  signature_fallback: 104,
  queue_timeout_sec: 104,
  express_location: 108,
  credential_count: 96,
  outbound_mode: 88,
  node_protocol: 92,
  brewing_ms: 104,
  retry_wait_ms: 104,
  started_at: 148,
  cache_hit_rate: 96,
  uncached_prompt_tokens: 116,
  thought_ratio: 108,
  node_name: 162,
  node_address: 162,
  state: 136,
  raw_status: 136,
};

let curPublicSettings = {};
let curPublicExpressSettings = { enabled: true, private_enabled: false, private_path: 'temp' };
let curPublicTab = 'access';
let publicRoutesTimer = null;
let publicRoutesAbort = null;
let publicRoutesGeneration = 0;
let publicRoutesRowsKey = null;

const colStudioState = {
  target: 'active', // 'active' | 'history'
  search: '',
  activeOrder: [],
  historyOrder: [],
  activeWidths: {},
  historyWidths: {},
  preservedExtraLayout: {},
  dragId: '',
};

function categorizePublicField(fieldId) {
  for (let i = 0; i < COL_STUDIO_CATEGORIES.length - 1; i++) {
    if (COL_STUDIO_CATEGORIES[i].fields.has(fieldId)) return COL_STUDIO_CATEGORIES[i].id;
  }
  return 'route';
}

function getFieldChoiceList(target) {
  const def = PUBLIC_STATUS_FIELDS.find(f => f.k === (target === 'history' ? 'public_history_fields' : 'public_active_fields'));
  return def ? def.choices : [];
}

function stopPublicRoutesPolling() {
  publicRoutesGeneration++;
  if (typeof clearTimeout === 'function') clearTimeout(publicRoutesTimer);
  publicRoutesTimer = null;
  if (publicRoutesAbort) {
    try { publicRoutesAbort.abort(); } catch (_) {}
    publicRoutesAbort = null;
  }
}

function publicRoutesPollAllowed() {
  const pageActive = (typeof curPage === 'undefined' || curPage === null || curPage === 'public');
  const hidden = typeof document !== 'undefined' && !!document.hidden;
  return pageActive && curPublicTab === 'routes' && !hidden;
}

async function pollPublicRoutes(generation) {
  if (generation !== publicRoutesGeneration || !publicRoutesPollAllowed()) return;
  if (!API.express || typeof API.express.status !== 'function') return;
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  publicRoutesAbort = controller;
  try {
    const data = await API.express.status(controller ? controller.signal : undefined);
    if (generation !== publicRoutesGeneration || !publicRoutesPollAllowed()) return;
    const rows = (data && data.projects) || [];
    const rowsKey = JSON.stringify(rows);
    const box = $('#exProjects');
    if (box && rowsKey !== publicRoutesRowsKey) {
      publicRoutesRowsKey = rowsKey;
      box.innerHTML = rows.length
        ? `<div class="table-wrap"><table class="stats-table"><thead><tr><th scope="col">用户ID</th><th scope="col">请求ID</th><th scope="col">当前／最后使用节点</th><th scope="col">是否在途</th></tr></thead><tbody>${rows.map(r => `<tr><td class="cell-ellipsis" title="${esc(r.project_id)}">${esc(r.project_id)}</td><td class="font-mono">${esc(r.request_id || '')}</td><td class="cell-ellipsis" title="${esc(r.node_name)}">${esc(r.node_name)}</td><td>${esc(r.active)}</td></tr>`).join('')}</tbody></table></div>`
        : '<p class="desc">尚无活跃出口路由记录</p>';
    }
  } catch (e) {
    if (e && e.name !== 'AbortError') toast(e.message, 'err');
  } finally {
    if (publicRoutesAbort === controller) publicRoutesAbort = null;
    if (generation === publicRoutesGeneration && publicRoutesPollAllowed() && typeof setTimeout === 'function') {
      publicRoutesTimer = setTimeout(() => pollPublicRoutes(generation), 1000);
    }
  }
}

function refreshPublicRoutes() {
  stopPublicRoutesPolling();
  publicRoutesRowsKey = null;
  pollPublicRoutes(publicRoutesGeneration);
}

function switchPublicTab(tab) {
  const next = (tab === 'display' || tab === 'routes') ? tab : 'access';
  curPublicTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-pubtab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.pubtab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    access: '#publicTabAccess',
    display: '#publicTabDisplay',
    routes: '#publicTabRoutes',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('public');
  }
  if (next === 'routes') {
    refreshPublicRoutes();
  } else {
    stopPublicRoutesPolling();
  }
}

function markPublicDirty(flag = true) {
  if (typeof window !== 'undefined') {
    window.hasUnsavedPublic = !!flag;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('public');
  }
}

function registerPublicDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('public', {
      isDirty: () => !!(typeof window !== 'undefined' && window.hasUnsavedPublic),
      clear: () => {
        if (typeof window !== 'undefined') window.hasUnsavedPublic = false;
      },
      save: () => savePublicService(),
      discard: () => loadPublicService(),
      label: '公共服务有未保存更改',
    });
  }
}

const PUBLIC_ROTATION_MODES = ['random_start', 'random', 'sequential'];

function normalizePublicRotationMode(raw) {
  const val = String(raw || '').trim();
  return PUBLIC_ROTATION_MODES.includes(val) ? val : 'sequential';
}

function defaultPublicServiceView(raw) {
  const ps = raw && typeof raw === 'object' ? raw : {};
  return {
    enabled: !!ps.enabled,
    mode: ps.mode === 'proxy' ? 'proxy' : 'direct',
    project_rotation: normalizePublicRotationMode(ps.project_rotation),
    express_gateway_enabled: ps.express_gateway_enabled !== undefined ? !!ps.express_gateway_enabled : true,
    status_page_enabled: ps.status_page_enabled !== undefined ? !!ps.status_page_enabled : true,
    personal_stats_enabled: ps.personal_stats_enabled !== undefined ? !!ps.personal_stats_enabled : true,
    credentials_page_enabled: ps.credentials_page_enabled !== undefined ? !!ps.credentials_page_enabled : true,
    nickname_binding_enabled: ps.nickname_binding_enabled !== undefined ? !!ps.nickname_binding_enabled : true,
    root_redirect_to_status: ps.root_redirect_to_status !== undefined ? !!ps.root_redirect_to_status : true,
    default_server_url: String(ps.default_server_url || ''),
    public_key: String(ps.public_key || ''),
  };
}

function copyPublicServiceKey(btn) {
  const el = $('#pubPublicKey');
  const val = el ? String(el.value || '').trim() : '';
  if (!val) {
    toast('当前尚未读取到有效公钥', 'err');
    return;
  }
  if (typeof copyText === 'function') copyText(val, btn);
}

function rotatePublicServiceKey() {
  const doRotate = async () => {
    const btn = $('#btnRotatePublicKey');
    if (btn) btn.disabled = true;
    try {
      const res = await API.publicService.rotateKey();
      const nextKey = String((res && res.public_key) || '').trim();
      const input = $('#pubPublicKey');
      if (input && nextKey) input.value = nextKey;
      if (!curPublicSettings.public_service || typeof curPublicSettings.public_service !== 'object') {
        curPublicSettings.public_service = {};
      }
      if (nextKey) curPublicSettings.public_service.public_key = nextKey;
      toast('密钥对已重新生成，原凭据包已失效', 'ok');
    } catch (e) {
      toast('重新生成密钥对失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
    } finally {
      if (btn) btn.disabled = false;
    }
  };

  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '重新生成密钥对',
      message: '重新生成后，基于当前公钥加密的 vxe1. 凭据包将失效，用户需在 /credentials 重新生成。确认继续吗？',
      confirmText: '确认生成',
      danger: true,
    }, doRotate);
    return;
  }
  return doRotate();
}

// 状态页表格列设置

function hydrateColStudioState(settings) {
  const s = settings && typeof settings === 'object' ? settings : {};
  const validActive = new Set(getFieldChoiceList('active').map(x => x[0]));
  const validHistory = new Set(getFieldChoiceList('history').map(x => x[0]));

  const rawActive = Array.isArray(s.public_active_fields) ? s.public_active_fields : [];
  const rawHistory = Array.isArray(s.public_history_fields) ? s.public_history_fields : [];

  colStudioState.activeOrder = [...new Set(rawActive.filter(id => validActive.has(id)))];
  colStudioState.historyOrder = [...new Set(rawHistory.filter(id => validHistory.has(id)))];

  const layout = s.public_table_layout && typeof s.public_table_layout === 'object' ? s.public_table_layout : {};
  colStudioState.activeWidths = Object.assign({}, layout.active_widths || {});
  colStudioState.historyWidths = Object.assign({}, layout.history_widths || {});
  colStudioState.preservedExtraLayout = {
    active_ellipsis: Object.assign({}, layout.active_ellipsis || {}),
    history_ellipsis: Object.assign({}, layout.history_ellipsis || {}),
    active_small_font: Object.assign({}, layout.active_small_font || {}),
    history_small_font: Object.assign({}, layout.history_small_font || {}),
  };
}

function getActiveStudioList() {
  return colStudioState.target === 'history' ? colStudioState.historyOrder : colStudioState.activeOrder;
}

function setActiveStudioList(nextArr) {
  if (colStudioState.target === 'history') colStudioState.historyOrder = nextArr;
  else colStudioState.activeOrder = nextArr;
}

function getActiveStudioWidths() {
  return colStudioState.target === 'history' ? colStudioState.historyWidths : colStudioState.activeWidths;
}

function switchColStudioTarget(target) {
  colStudioState.target = target === 'history' ? 'history' : 'active';
  renderColStudioContent();
}

function onColStudioSearch(val) {
  colStudioState.search = String(val || '').trim().toLowerCase();
  renderColStudioLibrary();
}

function colStudioAddField(id) {
  const list = getActiveStudioList();
  if (!list.includes(id)) {
    list.push(id);
    markPublicDirty(true);
    renderColStudioContent();
  }
}

function colStudioRemoveField(id) {
  const list = getActiveStudioList();
  const idx = list.indexOf(id);
  if (idx >= 0) {
    list.splice(idx, 1);
    markPublicDirty(true);
    renderColStudioContent();
  }
}

function colStudioStepField(id, delta) {
  const list = getActiveStudioList();
  const idx = list.indexOf(id);
  const next = idx + delta;
  if (idx < 0 || next < 0 || next >= list.length) return;
  [list[idx], list[next]] = [list[next], list[idx]];
  markPublicDirty(true);
  renderColStudioPreview();
  renderColStudioEnabledList();
}

function colStudioMoveFieldBefore(dragId, targetId) {
  if (!dragId || dragId === targetId) return;
  const list = getActiveStudioList();
  const fromIdx = list.indexOf(dragId);
  if (fromIdx < 0) return;
  list.splice(fromIdx, 1);
  if (!targetId) {
    list.push(dragId);
  } else {
    const toIdx = list.indexOf(targetId);
    if (toIdx < 0) list.push(dragId);
    else list.splice(toIdx, 0, dragId);
  }
  markPublicDirty(true);
  renderColStudioPreview();
  renderColStudioEnabledList();
}

function onColStudioWidthInput(id, rawVal) {
  const widths = getActiveStudioWidths();
  const trimmed = String(rawVal || '').trim();
  if (!trimmed) {
    delete widths[id];
  } else {
    const n = parseInt(trimmed, 10);
    if (Number.isFinite(n) && n > 0) widths[id] = n;
    else widths[id] = trimmed;
  }
  markPublicDirty(true);
  renderColStudioPreview();
}

function applyColStudioPreset(preset) {
  const presets = {
    recommended: {
      active: ['id', 'model', 'state', 'upstream_active', 'first_data', 'attempts', 'rate_limits', 'first_ms', 'elapsed_ms', 'prompt_tokens', 'output_tokens', 'cost'],
      history: ['time', 'model', 'result', 'first_ms', 'total_ms', 'prompt_tokens', 'output_tokens', 'cost', 'finish_reason'],
    },
    standard: {
      active: ['username', 'model', 'state', 'rate_limits', 'pvp_attempts', 'tried_nodes', 'node_name', 'current_wait_ms', 'first_ms', 'attempt_first_ms', 'elapsed_ms', 'prompt_tokens', 'output_tokens', 'cached_tokens', 'thought_tokens', 'cost', 'streaming', 'anti_truncate', 'record_id'],
      history: ['time', 'username', 'model', 'raw_status', 'rate_limits', 'pvp_attempts', 'tried_nodes', 'node_name', 'first_ms', 'attempt_first_ms', 'total_ms', 'prompt_tokens', 'output_tokens', 'cached_tokens', 'thought_tokens', 'cost', 'finish_reason', 'record_id', 'anti_truncate', 'streaming'],
    },
  };

  const target = colStudioState.target;
  const allIds = getFieldChoiceList(target).map(x => x[0]);
  if (preset === 'all') {
    setActiveStudioList(allIds.slice());
  } else if (preset === 'clear') {
    setActiveStudioList([]);
  } else if (presets[preset]) {
    const valid = new Set(allIds);
    setActiveStudioList((presets[preset][target] || []).filter(id => valid.has(id)));
  }
  markPublicDirty(true);
  renderColStudioContent();
}

function fillDefaultCredentialNotice() {
  const el = $('#set_public_credential_notice');
  if (!el || typeof getDefaultPublicNotice !== 'function') return;
  el.value = getDefaultPublicNotice();
  markPublicDirty(true);
  toast('已填入默认公告模板，保存后生效', 'ok');
}

function resetPublicTableLayout() {
  const rowH = $('#pubLayoutRowHeight');
  const ovMode = $('#pubLayoutOverflow');
  const shrink = $('#pubLayoutShrinkLong');
  if (rowH) rowH.value = '0';
  if (ovMode) ovMode.value = 'wrap3';
  if (shrink) shrink.checked = false;
  ['page_width', 'header_height', 'font_size', 'small_font_size', 'header_font_size', 'cell_padding'].forEach(k => {
    const el = $('#pubDim_' + k);
    if (el) el.value = '';
  });
  colStudioState.activeWidths = {};
  colStudioState.historyWidths = {};
  colStudioState.preservedExtraLayout = {
    active_ellipsis: {},
    history_ellipsis: {},
    active_small_font: {},
    history_small_font: {},
  };
  markPublicDirty(true);
  renderColStudioContent();
}

function renderColStudioTopBar() {
  const btnAct = $('#btnStudioTargetActive');
  const btnHist = $('#btnStudioTargetHistory');
  if (btnAct) {
    const isAct = colStudioState.target === 'active';
    btnAct.classList.toggle('ov-tab', isAct);
    btnAct.classList.toggle('active', isAct);
    btnAct.textContent = `在途请求表列配置 (${colStudioState.activeOrder.length})`;
  }
  if (btnHist) {
    const isHist = colStudioState.target === 'history';
    btnHist.classList.toggle('ov-tab', isHist);
    btnHist.classList.toggle('active', isHist);
    btnHist.textContent = `近期历史表列配置 (${colStudioState.historyOrder.length})`;
  }
}

function renderColStudioPreview() {
  const strip = $('#colStudioPreviewStrip');
  const titleEl = $('#colStudioPreviewTitle');
  if (!strip) return;
  const target = colStudioState.target;
  const choices = new Map(getFieldChoiceList(target));
  const list = getActiveStudioList();
  const widths = getActiveStudioWidths();

  if (titleEl) {
    titleEl.textContent = (target === 'history' ? '近期历史表' : '在途请求表') + `表头预览（共 ${list.length} 列）`;
  }

  if (!list.length) {
    strip.innerHTML = '<div class="desc">未选择显示列（保存后状态页将隐藏该表格）</div>';
    return;
  }

  strip.innerHTML = list.map(id => {
    const label = choices.get(id) || id;
    const w = widths[id];
    const wText = w ? `${w}px` : (DEFAULT_COLUMN_WIDTH_HINTS[id] ? `默认 ${DEFAULT_COLUMN_WIDTH_HINTS[id]}px` : '自适应');
    return `<div class="col-preview-th"><span>${esc(label)}</span><span class="col-preview-width">${esc(wText)}</span></div>`;
  }).join('');
}

function renderColStudioLibrary() {
  const box = $('#colStudioLibraryList');
  const countEl = $('#colStudioLibSummary');
  if (!box) return;
  const target = colStudioState.target;
  const enabledSet = new Set(getActiveStudioList());
  const q = colStudioState.search;
  const available = getFieldChoiceList(target).filter(([id, label]) => {
    if (enabledSet.has(id)) return false;
    if (!q) return true;
    return id.toLowerCase().includes(q) || label.toLowerCase().includes(q);
  });

  if (countEl) {
    countEl.textContent = `未启用 ${available.length} 项`;
  }

  if (!available.length) {
    box.innerHTML = `<div class="desc">${q ? '没有匹配搜索词的未启用字段' : '全部可选字段均已启用'}</div>`;
    return;
  }

  const groupsHtml = COL_STUDIO_CATEGORIES.map(cat => {
    const items = available.filter(([id]) => categorizePublicField(id) === cat.id);
    if (!items.length) return '';
    const rows = items.map(([id, label]) => `
      <div class="col-lib-item">
        <div class="min-w-0">
          <div class="col-active-name">${esc(label)}</div>
          <div class="col-active-id">${esc(id)}</div>
        </div>
        <button type="button" class="btn ghost btn-xs nowrap" onclick="colStudioAddField('${esc(id)}')">+ 添加</button>
      </div>`).join('');
    return `<div>
      <div class="col-cat-title">${esc(cat.title)} (${items.length})</div>
      <div class="col-cat-items">${rows}</div>
    </div>`;
  }).filter(Boolean).join('');

  box.innerHTML = groupsHtml;
}

function wireColStudioDragEvents(listEl) {
  if (!listEl || listEl._dragWired || typeof listEl.addEventListener !== 'function') return;
  listEl._dragWired = true;

  listEl.addEventListener('dragstart', (e) => {
    const item = e.target && e.target.closest ? e.target.closest('.col-active-item') : null;
    if (!item || !item.dataset.colId) return;
    colStudioState.dragId = item.dataset.colId;
    item.classList.add('is-dragging');
    if (e.dataTransfer) {
      e.dataTransfer.effectAllowed = 'move';
      try { e.dataTransfer.setData('text/plain', colStudioState.dragId); } catch (_) {}
    }
  });

  listEl.addEventListener('dragover', (e) => {
    if (!colStudioState.dragId) return;
    e.preventDefault();
    const item = e.target && e.target.closest ? e.target.closest('.col-active-item') : null;
    listEl.querySelectorAll('.col-active-item.is-drop-target').forEach(el => {
      if (el !== item) el.classList.remove('is-drop-target');
    });
    if (item && item.dataset.colId !== colStudioState.dragId) {
      item.classList.add('is-drop-target');
    }
  });

  listEl.addEventListener('drop', (e) => {
    if (!colStudioState.dragId) return;
    e.preventDefault();
    const dragId = colStudioState.dragId;
    colStudioState.dragId = '';
    const item = e.target && e.target.closest ? e.target.closest('.col-active-item') : null;
    const targetId = item && item.dataset ? item.dataset.colId : '';
    listEl.querySelectorAll('.is-dragging, .is-drop-target').forEach(el => {
      el.classList.remove('is-dragging', 'is-drop-target');
    });
    colStudioMoveFieldBefore(dragId, targetId);
  });

  listEl.addEventListener('dragend', () => {
    colStudioState.dragId = '';
    listEl.querySelectorAll('.is-dragging, .is-drop-target').forEach(el => {
      el.classList.remove('is-dragging', 'is-drop-target');
    });
  });
}

function renderColStudioEnabledList() {
  const box = $('#colStudioActiveList');
  const countEl = $('#colStudioActiveSummary');
  if (!box) return;
  wireColStudioDragEvents(box);

  const target = colStudioState.target;
  const choices = new Map(getFieldChoiceList(target));
  const list = getActiveStudioList();
  const widths = getActiveStudioWidths();

  if (countEl) {
    countEl.textContent = `已启用 ${list.length} 列`;
  }

  if (!list.length) {
    box.innerHTML = '<div class="desc">未启用任何列，可从左侧添加或使用上方预设。</div>';
    return;
  }

  box.innerHTML = list.map((id, idx) => {
    const label = choices.get(id) || id;
    const wVal = widths[id] != null ? widths[id] : '';
    const placeholder = DEFAULT_COLUMN_WIDTH_HINTS[id] ? String(DEFAULT_COLUMN_WIDTH_HINTS[id]) : '自适应';
    const wInputId = `colWidth_${target}_${id}`;
    return `<div class="col-active-item" draggable="true" data-col-id="${esc(id)}">
      <span class="col-drag-handle" aria-hidden="true" title="按住拖拽调整顺序">⋮⋮</span>
      <div class="col-active-meta">
        <span class="col-active-name" title="${esc(label)}">${esc(label)}</span>
        <span class="col-active-id">${esc(id)}</span>
      </div>
      <div class="col-width-box">
        <label for="${esc(wInputId)}" class="sr-only">${esc(label)} 列宽 (px)</label>
        <input id="${esc(wInputId)}" type="number" min="40" max="1200" class="col-width-input" value="${esc(wVal)}" placeholder="${esc(placeholder)}" oninput="onColStudioWidthInput('${esc(id)}', this.value)">
        <span class="desc">px</span>
      </div>
      <div class="inline-controls-tight">
        <button type="button" class="btn ghost btn-xs" aria-label="上移 ${esc(label)}" ${idx === 0 ? 'disabled' : ''} onclick="colStudioStepField('${esc(id)}', -1)">↑</button>
        <button type="button" class="btn ghost btn-xs" aria-label="下移 ${esc(label)}" ${idx === list.length - 1 ? 'disabled' : ''} onclick="colStudioStepField('${esc(id)}', 1)">↓</button>
        <button type="button" class="btn danger btn-xs" aria-label="移除 ${esc(label)}" onclick="colStudioRemoveField('${esc(id)}')">×</button>
      </div>
    </div>`;
  }).join('');
}

function renderColStudioContent() {
  renderColStudioTopBar();
  renderColStudioPreview();
  renderColStudioLibrary();
  renderColStudioEnabledList();
}

function buildPublicTableLayoutPayload() {
  const out = {
    active_widths: {},
    history_widths: {},
    active_ellipsis: Object.assign({}, colStudioState.preservedExtraLayout.active_ellipsis || {}),
    history_ellipsis: Object.assign({}, colStudioState.preservedExtraLayout.history_ellipsis || {}),
    active_small_font: Object.assign({}, colStudioState.preservedExtraLayout.active_small_font || {}),
    history_small_font: Object.assign({}, colStudioState.preservedExtraLayout.history_small_font || {}),
  };

  const rowH = $('#pubLayoutRowHeight');
  if (rowH && String(rowH.value || '').trim() !== '') {
    const n = Number(rowH.value);
    if (!Number.isSafeInteger(n) || n < -1) throw Error('全局行高须为有效整数');
    if (n !== 0) out.row_height = n;
  }

  const ovMode = $('#pubLayoutOverflow');
  if (ovMode && String(ovMode.value || '').trim() !== '') {
    out.overflow_mode = ovMode.value;
  }

  const shrink = $('#pubLayoutShrinkLong');
  if (shrink) out.shrink_long = !!shrink.checked;

  for (const k of ['page_width', 'header_height', 'font_size', 'small_font_size', 'header_font_size', 'cell_padding']) {
    const el = $('#pubDim_' + k);
    if (!el) continue;
    const raw = String(el.value || '').trim();
    if (!raw) continue;
    const val = Number(raw);
    if (!Number.isSafeInteger(val) || val < 1) {
      throw Error('表格全局尺寸参数须为正整数，留空使用默认值');
    }
    out[k] = val;
  }

  for (const [groupName, mapObj] of [['active_widths', colStudioState.activeWidths], ['history_widths', colStudioState.historyWidths]]) {
    Object.entries(mapObj || {}).forEach(([id, raw]) => {
      if (raw === '' || raw === null || raw === undefined) return;
      const val = Number(raw);
      if (!Number.isSafeInteger(val) || val < 1) {
        throw Error(`字段 ${id} 的列宽须为正整数（px），留空表示自适应`);
      }
      out[groupName][id] = val;
    });
  }

  return out;
}

function syncPublicControlStates() {
  const masterEl = $('#pubEnabled');
  const statusEl = $('#pubStatusPage');
  const credEl = $('#pubCredentialsPage');
  const masterOn = !!(masterEl && masterEl.checked);
  const statusOn = !!(statusEl && statusEl.checked);
  const credOn = !!(credEl && credEl.checked);

  const badge = $('#pubMasterBadge');
  if (badge) {
    badge.dataset.mode = masterOn ? 'arena' : 'standby';
    badge.textContent = masterOn ? '公共服务已开启' : '公共服务已关闭';
  }
  const offTip = $('#pubMasterOffTip');
  if (offTip) offTip.classList.toggle('hidden', masterOn);

  const cardRules = [
    ['pubCardExpress', !masterOn],
    ['pubCardStatus', !masterOn],
    ['pubCardPersonal', !masterOn || !statusOn],
    ['pubCardCreds', !masterOn],
    ['pubCardNick', !masterOn || !credOn],
  ];
  for (const [id, dim] of cardRules) {
    const el = $('#' + id);
    if (el && el.classList) el.classList.toggle('disabled-card', dim);
  }
}

// ensurePublicDOM 首次进入时初始化页面节点，后续切页就地更新表单值。
function ensurePublicDOM() {
  const root = $('#page-public');
  if (!root) return;
  if (root.dataset && root.dataset.mounted === '1' && $('#publicServiceForm')) return;
  if (root.dataset) root.dataset.mounted = '1';

  const origin = (typeof window !== 'undefined' && window.location && window.location.origin) ? window.location.origin : '';
  const expressUrl = origin + '/express/yes';
  const statusUrl = origin + '/status';
  const credsUrl = origin + '/credentials';

  root.innerHTML = `
    <div class="page-head">
      <div>
        <h2>公共服务</h2>
        <div class="hint">管理 /express API、/status 状态页和 /credentials 凭据生成页。</div>
      </div>
    </div>

    <div class="ov-tabs models-tabs" role="tablist" aria-label="公共服务子视图">
      <button type="button" class="btn ghost ov-tab models-tab active" data-pubtab="access" role="tab" aria-selected="true" onclick="switchPublicTab('access')">服务开关与密钥</button>
      <button type="button" class="btn ghost ov-tab models-tab" data-pubtab="display" role="tab" aria-selected="false" onclick="switchPublicTab('display')">公告与展示</button>
      <button type="button" class="btn ghost ov-tab models-tab" data-pubtab="routes" role="tab" aria-selected="false" onclick="switchPublicTab('routes')">项目路由状态</button>
    </div>

    <div id="publicServiceForm">
      <div id="publicTabAccess" class="models-tab-panel">
        <div class="card glass arena-hero-card">
          <div class="field bool m-0">
            <div class="min-w-0">
              <div class="toolbar m-0 gap-8 align-center">
                <label for="pubEnabled" class="m-0 pub-master-title">启用公共服务</label>
                <span class="mode-pill" id="pubMasterBadge" data-mode="standby">公共服务已关闭</span>
              </div>
              <div class="desc mt-10">控制 /express API、/status 状态页和 /credentials 凭据生成页启用状态</div>
            </div>
            <label class="toggle">
              <input type="checkbox" id="pubEnabled">
              <span class="track"></span>
            </label>
          </div>
          <div class="divider"></div>
          <div class="grid grid-2">
            <div class="field m-0">
              <label for="pubOutboundMode">是否启用代理池</label>
              <select id="pubOutboundMode">
                <option value="proxy">代理池</option>
                <option value="direct">直连</option>
              </select>
            </div>
            <div class="field m-0">
              <label for="pubProjectRotation">项目轮询方式</label>
              <select id="pubProjectRotation">
                <option value="random_start">随机起点以后顺序</option>
                <option value="random">随机</option>
                <option value="sequential">顺序</option>
              </select>
            </div>
          </div>
        </div>

        <div class="card glass pubkey-card mt-18">
          <div class="toolbar m-0 mb-12 flex-wrap gap-8 align-center">
            <div>
              <h3 class="section-subtitle m-0">凭据加密公钥（vpub1.）</h3>
              <div class="desc mt-4px">用户在 /credentials 页面基于公钥将 Google 项目与 API Key 加密为 vxe1. 凭据包来调用 /express API。</div>
            </div>
            <button type="button" class="btn danger ml-auto" id="btnRotatePublicKey" onclick="rotatePublicServiceKey()">重新生成密钥对</button>
          </div>

          <div class="field">
            <label for="pubPublicKey">当前公钥</label>
            <div class="pubkey-row">
              <input id="pubPublicKey" type="text" class="font-mono" readonly placeholder="服务端自动初始化 vpub1. 公钥">
              <button type="button" class="btn ghost btn-compact" id="btnCopyPublicKey" onclick="copyPublicServiceKey(this)">复制公钥</button>
            </div>
          </div>

          <div class="field m-0 mt-14px">
            <label for="pubDefaultServerURL">默认服务地址</label>
            <input id="pubDefaultServerURL" type="url" class="font-mono" placeholder="留空使用当前访问域名，如 https://example.com">
            <div class="desc">须为 http:// 或 https:// 根地址（不含路径或参数）。</div>
          </div>
        </div>

        <div class="card glass mt-18">
          <div class="section-subtitle">子功能开关</div>
          <p id="pubMasterOffTip" class="desc mb-12">公共服务未开启，以下功能暂不对外生效。</p>

          <div class="toggle-stack">
            <div id="pubCardExpress" class="toggle-row-item">
              <div class="toggle-row-body">
                <label for="pubExpressGateway" class="arena-sub-title">1. API（/express）</label>
                <div class="desc mt-4px">是否启用 API。</div>
                <div class="toggle-row-extra">
                  <div class="inline-controls-tight">
                    <code class="font-mono">${esc(expressUrl)}</code>
                    <button type="button" class="btn ghost btn-xs" data-copy-text="${esc(expressUrl)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
                  </div>
                </div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubExpressGateway"><span class="track"></span></label>
            </div>

            <div id="pubCardStatus" class="toggle-row-item">
              <div class="toggle-row-body">
                <label for="pubStatusPage" class="arena-sub-title">2. 公开状态页（/status）</label>
                <div class="desc mt-4px">展示公共服务的在途请求、成功率趋势、排行榜与近期记录。</div>
                <div class="toggle-row-extra">
                  <div class="inline-controls-tight">
                    <code class="font-mono">${esc(statusUrl)}</code>
                    <a class="btn ghost btn-xs" href="/status" target="_blank" rel="noopener">打开</a>
                    <button type="button" class="btn ghost btn-xs" data-copy-text="${esc(statusUrl)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
                    <label class="models-inline-check" for="pubRootRedirect">
                      <input type="checkbox" id="pubRootRedirect">
                      <span>访问根路径 / 时自动跳转至 /status</span>
                    </label>
                  </div>
                </div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubStatusPage"><span class="track"></span></label>
            </div>

            <div id="pubCardPersonal" class="toggle-row-item">
              <div class="toggle-row-body">
                <label for="pubPersonalStats" class="arena-sub-title">3. 用户用量查询（/status/personal）</label>
                <div class="desc mt-4px">允许用户在状态页按 Project ID 或昵称查询近期用量（需开启状态页）。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubPersonalStats"><span class="track"></span></label>
            </div>

            <div id="pubCardCreds" class="toggle-row-item">
              <div class="toggle-row-body">
                <label for="pubCredentialsPage" class="arena-sub-title">4. 凭据生成页（/credentials）</label>
                <div class="desc mt-4px">供用户在浏览器本地加密生成 vxe1. 凭据包与接入地址。</div>
                <div class="toggle-row-extra">
                  <div class="inline-controls-tight">
                    <code class="font-mono">${esc(credsUrl)}</code>
                    <a class="btn ghost btn-xs" href="/credentials" target="_blank" rel="noopener">打开</a>
                    <button type="button" class="btn ghost btn-xs" data-copy-text="${esc(credsUrl)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
                  </div>
                </div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubCredentialsPage"><span class="track"></span></label>
            </div>

            <div id="pubCardNick" class="toggle-row-item">
              <div class="toggle-row-body">
                <label for="pubNicknameBinding" class="arena-sub-title">5. 项目昵称绑定（POST /credentials）</label>
                <div class="desc mt-4px">允许用户验证项目有效性后绑定状态页展示昵称（需开启凭据生成页）。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubNicknameBinding"><span class="track"></span></label>
            </div>
          </div>

          <div class="divider"></div>
          <div class="section-subtitle">独立访问路径</div>
          <div class="toggle-stack">
            <div class="field bool">
              <div class="min-w-0">
                <label for="exPrivateEnabled">启用独立访问路径</label>
                <div class="desc mt-4px">不受公共服务总开关限制，供临时调用、调试或紧急情况使用。</div>
              </div>
              <label class="toggle"><input id="exPrivateEnabled" type="checkbox"><span class="track"></span></label>
            </div>
          </div>
          <div class="field m-0 mt-14px">
            <label for="exPrivatePath">路径名称</label>
            <input id="exPrivatePath" type="text" class="font-mono" maxlength="64" pattern="[-A-Za-z0-9_]+">
            <div class="desc">调用地址为 <code>${esc(origin)}/路径名称/yes</code>，仅限 1–64 位字母、数字、下划线或连字符。</div>
          </div>
        </div>
      </div>

      <div id="publicTabDisplay" class="models-tab-panel hidden">
        <div class="card glass mb-18">
          <div class="settings-section-title">公告与展示设置</div>
          <div class="toggle-stack mb-18">
            <div class="field bool">
              <div class="min-w-0">
                <label for="set_public_lobby_notice_enabled">显示状态页广播</label>
                <div class="desc mt-4px">关闭后隐藏广播栏，保留已填内容。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="set_public_lobby_notice_enabled"><span class="track"></span></label>
            </div>
            <div class="field bool">
              <div class="min-w-0">
                <label for="set_public_pause_when_unfocused">状态页失焦时暂停刷新</label>
                <div class="desc mt-4px">用户切出标签页时暂停轮询，切回后自动恢复。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="set_public_pause_when_unfocused"><span class="track"></span></label>
            </div>
          </div>

          <div class="field">
            <label for="set_public_lobby_notice">广播内容</label>
            <textarea id="set_public_lobby_notice" rows="4" class="resize-v"></textarea>
            <div class="desc">显示在 /status 页面顶部广播栏，支持多行文本与链接，留空不显示。</div>
          </div>
          <div class="field">
            <div class="slider-label-row mb-4">
              <label for="set_public_credential_notice" class="m-0">公告</label>
              <button type="button" class="btn ghost btn-xs" onclick="fillDefaultCredentialNotice()">填入默认公告模板</button>
            </div>
            <textarea id="set_public_credential_notice" rows="4" class="resize-v"></textarea>
            <div class="desc">在 /status 与 /credentials 页面弹窗展示的说明内容。</div>
          </div>
          <div class="field m-0">
            <label for="set_public_node_name_filter">公开节点名过滤词</label>
            <textarea id="set_public_node_name_filter" rows="3" class="resize-v"></textarea>
            <div class="desc">每行填写一段需要从公开状态页节点名称中剥离的文字，仅影响公开页面展示。</div>
          </div>
        </div>

        <div class="card glass">
          <div class="toolbar m-0 mb-8 flex-wrap gap-8 align-center">
            <div>
              <h3 class="section-subtitle m-0">状态页表格列设置</h3>
              <div class="desc mt-4px">选择 /status 页面表格显示的列、调整顺序与列宽。未选中的列不会下发到前端。</div>
            </div>
            <button type="button" class="btn ghost btn-compact ml-auto" onclick="resetPublicTableLayout()">恢复默认尺寸</button>
          </div>

          <div id="set_public_table_layout">
            <div class="pub-layout-grid">
              <div class="field m-0">
                <label for="pubLayoutRowHeight">全局行高</label>
                <select id="pubLayoutRowHeight">
                  <option value="0">默认（69 px）</option>
                  <option value="52">紧凑（52 px）</option>
                  <option value="69">三行（69 px）</option>
                  <option value="86">宽松（86 px）</option>
                  <option value="-1">自适应内容</option>
                </select>
              </div>
              <div class="field m-0">
                <label for="pubLayoutOverflow">过长内容显示</label>
                <select id="pubLayoutOverflow">
                  <option value="wrap3">自动换行</option>
                  <option value="ellipsis3">三行省略号</option>
                  <option value="ellipsis1">单行省略号</option>
                  <option value="scroll">单元格内滚动</option>
                </select>
              </div>
              <div class="field m-0">
                <label for="pubDim_page_width">页面最大宽度 (px)</label>
                <input id="pubDim_page_width" type="number" min="1" placeholder="1400" class="pub-layout-num">
              </div>
              <div class="field m-0">
                <label for="pubDim_font_size">表格正文字号 (px)</label>
                <input id="pubDim_font_size" type="number" min="1" placeholder="13" class="pub-layout-num">
              </div>
              <div class="field m-0">
                <label for="pubDim_header_font_size">表头字号 (px)</label>
                <input id="pubDim_header_font_size" type="number" min="1" placeholder="13" class="pub-layout-num">
              </div>
              <div class="field m-0">
                <label for="pubDim_cell_padding">单元格内边距 (px)</label>
                <input id="pubDim_cell_padding" type="number" min="1" placeholder="13" class="pub-layout-num">
              </div>
              <div class="field m-0">
                <label for="pubDim_header_height">表头高度 (px)</label>
                <input id="pubDim_header_height" type="number" min="1" placeholder="60" class="pub-layout-num">
              </div>
              <input id="pubDim_small_font_size" type="hidden">
            </div>

            <div class="toggle-stack mb-12">
              <div class="field bool">
                <div class="min-w-0">
                  <label for="pubLayoutShrinkLong">超长字段自动缩小字号</label>
                </div>
                <label class="toggle"><input type="checkbox" id="pubLayoutShrinkLong"><span class="track"></span></label>
              </div>
            </div>
          </div>

          <div class="col-studio">
            <div class="col-studio-top">
              <div class="inline-controls-tight" role="group" aria-label="编辑目标表格切换">
                <button type="button" class="btn ghost btn-compact ov-tab active" id="btnStudioTargetActive" onclick="switchColStudioTarget('active')">在途请求表列配置</button>
                <button type="button" class="btn ghost btn-compact" id="btnStudioTargetHistory" onclick="switchColStudioTarget('history')">近期历史表列配置</button>
              </div>
              <div class="inline-controls-tight">
                <span class="desc">预设：</span>
                <button type="button" class="btn ghost btn-compact" onclick="applyColStudioPreset('recommended')">推荐</button>
                <button type="button" class="btn ghost btn-compact" onclick="applyColStudioPreset('standard')">完整</button>
                <button type="button" class="btn ghost btn-compact" onclick="applyColStudioPreset('all')">全选</button>
                <button type="button" class="btn danger btn-compact" onclick="applyColStudioPreset('clear')">清空</button>
              </div>
            </div>

            <div class="col-studio-preview-box">
              <div class="desc" id="colStudioPreviewTitle">表头预览</div>
              <div class="col-studio-preview-strip" id="colStudioPreviewStrip"></div>
            </div>

            <div class="col-studio-workbench">
              <div class="col-studio-pane">
                <div class="slider-label-row">
                  <span class="arena-sub-title">可选列</span>
                  <span class="desc" id="colStudioLibSummary"></span>
                </div>
                <div>
                  <label for="colStudioSearch" class="sr-only">搜索可选字段</label>
                  <input type="search" id="colStudioSearch" placeholder="搜索字段中文名或 ID…" oninput="onColStudioSearch(this.value)">
                </div>
                <div class="col-studio-scroll" id="colStudioLibraryList"></div>
              </div>

              <div class="col-studio-pane">
                <div class="slider-label-row">
                  <span class="arena-sub-title">已显示列（拖拽 ⋮⋮ 排序）</span>
                  <span class="label-gold" id="colStudioActiveSummary"></span>
                </div>
                <div class="desc">列宽留空则自动适应。</div>
                <div class="col-active-list" id="colStudioActiveList"></div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div id="publicTabRoutes" class="models-tab-panel hidden">
      <div class="card glass">
        <div class="toolbar m-0 mb-12 align-center">
          <div>
            <h3 class="section-subtitle m-0">项目路由状态</h3>
            <div class="desc mt-4px">显示当前公共服务各项目绑定的出口节点与在途请求数（本页可见时每秒刷新）。</div>
          </div>
          <button type="button" class="btn ghost btn-compact ml-auto" onclick="refreshPublicRoutes()">刷新</button>
        </div>
        <div id="exProjects"><p class="desc">正在读取项目路由状态…</p></div>
      </div>
    </div>
  `;

  const formEl = $('#publicServiceForm');
  if (formEl && typeof formEl.addEventListener === 'function') {
    const isSearchOnly = (ev) => !!(ev && ev.target && ev.target.id === 'colStudioSearch');
    formEl.addEventListener('input', (ev) => {
      if (!isSearchOnly(ev)) markPublicDirty(true);
    });
    formEl.addEventListener('change', (ev) => {
      if (isSearchOnly(ev)) return;
      syncPublicControlStates();
      markPublicDirty(true);
    });
  }
}

function syncPublicFormValues() {
  const ps = defaultPublicServiceView(curPublicSettings.public_service);

  const setChk = (sel, val) => { const el = $(sel); if (el) el.checked = !!val; };
  const setVal = (sel, val) => { const el = $(sel); if (el) el.value = val != null ? String(val) : ''; };

  setChk('#pubEnabled', ps.enabled);
  setVal('#pubOutboundMode', ps.mode);
  setVal('#pubProjectRotation', ps.project_rotation);
  setVal('#pubPublicKey', ps.public_key);
  setVal('#pubDefaultServerURL', ps.default_server_url);
  setChk('#pubExpressGateway', ps.express_gateway_enabled);
  setChk('#pubStatusPage', ps.status_page_enabled);
  setChk('#pubRootRedirect', ps.root_redirect_to_status);
  setChk('#pubPersonalStats', ps.personal_stats_enabled);
  setChk('#pubCredentialsPage', ps.credentials_page_enabled);
  setChk('#pubNicknameBinding', ps.nickname_binding_enabled);

  setChk('#exPrivateEnabled', curPublicExpressSettings.private_enabled);
  setVal('#exPrivatePath', curPublicExpressSettings.private_path || 'temp');

  setChk('#set_public_lobby_notice_enabled', curPublicSettings.public_lobby_notice_enabled);
  setChk('#set_public_pause_when_unfocused', curPublicSettings.public_pause_when_unfocused);
  setVal('#set_public_lobby_notice', curPublicSettings.public_lobby_notice ?? '');
  setVal('#set_public_credential_notice', curPublicSettings.public_credential_notice ?? '');
  setVal('#set_public_node_name_filter', curPublicSettings.public_node_name_filter ?? '');

  const layout = curPublicSettings.public_table_layout && typeof curPublicSettings.public_table_layout === 'object'
    ? curPublicSettings.public_table_layout
    : {};
  const rowHEl = $('#pubLayoutRowHeight');
  if (rowHEl) {
    const hVal = layout.row_height || 0;
    if (
      rowHEl.options &&
      typeof document !== 'undefined' &&
      typeof document.createElement === 'function' &&
      typeof rowHEl.appendChild === 'function' &&
      !Array.from(rowHEl.options).some(o => Number(o.value) === Number(hVal))
    ) {
      const opt = document.createElement('option');
      opt.value = String(hVal);
      opt.textContent = `自定义（${hVal} px）`;
      rowHEl.appendChild(opt);
    }
    rowHEl.value = String(hVal);
  }
  setVal('#pubLayoutOverflow', layout.overflow_mode || 'wrap3');
  setChk('#pubLayoutShrinkLong', !!layout.shrink_long);

  for (const k of ['page_width', 'header_height', 'font_size', 'small_font_size', 'header_font_size', 'cell_padding']) {
    setVal('#pubDim_' + k, layout[k] > 0 ? layout[k] : '');
  }

  hydrateColStudioState(curPublicSettings);
  renderColStudioContent();
  syncPublicControlStates();
}

async function loadPublicService() {
  registerPublicDirtyHandler();
  stopPublicRoutesPolling();
  publicRoutesRowsKey = null;
  ensurePublicDOM();

  let res;
  let exRes;
  try {
    const tasks = [API.settings.get()];
    if (API.express && typeof API.express.getSettings === 'function') {
      tasks.push(API.express.getSettings().catch(() => null));
    }
    [res, exRes] = await Promise.all(tasks);
  } catch (e) {
    toast('加载公共服务配置失败: ' + e.message, 'err');
    return;
  }

  curPublicSettings = res.settings || res || {};
  if (exRes && exRes.settings) {
    curPublicExpressSettings = {
      enabled: !!exRes.settings.enabled,
      private_enabled: !!exRes.settings.private_enabled,
      private_path: exRes.settings.private_path || 'temp',
    };
  }

  syncPublicFormValues();
  switchPublicTab(curPublicTab);
  markPublicDirty(false);

  const ps = defaultPublicServiceView(curPublicSettings.public_service);
  if (typeof syncRuntimeModeUI === 'function') {
    syncRuntimeModeUI({
      public_service_enabled: ps.enabled,
      status_page_enabled: ps.enabled && ps.status_page_enabled,
    });
  }
}

function validatePublicPrefillInputs(serverUrl, privatePath) {
  const trimmedUrl = String(serverUrl || '').trim();
  if (/[\x00-\x1f\x7f]/.test(trimmedUrl)) {
    throw Error('默认服务地址不能包含控制字符');
  }
  let normalizedUrl = '';
  if (trimmedUrl !== '') {
    let parsed;
    try {
      parsed = new URL(trimmedUrl);
    } catch (_) {
      throw Error('默认服务地址须为合法的 http:// 或 https:// 根地址');
    }
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host || parsed.username || parsed.password || parsed.search || parsed.hash || (parsed.pathname && parsed.pathname !== '/')) {
      throw Error('默认服务地址须为合法的 http:// 或 https:// 根地址');
    }
    normalizedUrl = trimmedUrl.replace(/\/+$/, '');
  }

  const trimmedPath = String(privatePath || '').trim() || 'temp';
  if (!/^[-A-Za-z0-9_]{1,64}$/.test(trimmedPath)) {
    throw Error('私用入口路径应为 1–64 位字母、数字、下划线或连字符');
  }
  return { serverUrl: normalizedUrl, privatePath: trimmedPath };
}

async function savePublicService() {
  const readChecked = (sel, fallback) => {
    const el = $(sel);
    return el ? !!el.checked : fallback;
  };
  const readValue = (sel, fallback) => {
    const el = $(sel);
    return el ? String(el.value ?? '') : fallback;
  };

  let prefill;
  try {
    prefill = validatePublicPrefillInputs(
      readValue('#pubDefaultServerURL', ''),
      readValue('#exPrivatePath', curPublicExpressSettings.private_path || 'temp'),
    );
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  const fallbackMode = (curPublicSettings.public_service && curPublicSettings.public_service.mode === 'proxy') ? 'proxy' : 'direct';
  const rawMode = readValue('#pubOutboundMode', fallbackMode).trim();
  const fallbackRotation = normalizePublicRotationMode(curPublicSettings.public_service && curPublicSettings.public_service.project_rotation);
  const rawRotation = readValue('#pubProjectRotation', fallbackRotation).trim();
  const pubService = {
    enabled: readChecked('#pubEnabled', false),
    mode: rawMode === 'proxy' ? 'proxy' : (rawMode === 'direct' ? 'direct' : fallbackMode),
    project_rotation: normalizePublicRotationMode(rawRotation),
    express_gateway_enabled: readChecked('#pubExpressGateway', true),
    status_page_enabled: readChecked('#pubStatusPage', true),
    personal_stats_enabled: readChecked('#pubPersonalStats', true),
    credentials_page_enabled: readChecked('#pubCredentialsPage', true),
    nickname_binding_enabled: readChecked('#pubNicknameBinding', true),
    root_redirect_to_status: readChecked('#pubRootRedirect', true),
    default_server_url: prefill.serverUrl,
  };
  const privateEnabled = readChecked('#exPrivateEnabled', curPublicExpressSettings.private_enabled);

  const out = {
    public_service: pubService,
    public_active_fields: colStudioState.activeOrder.slice(),
    public_history_fields: colStudioState.historyOrder.slice(),
  };

  const pauseEl = $('#set_public_pause_when_unfocused');
  if (pauseEl) out.public_pause_when_unfocused = !!pauseEl.checked;
  const lobbyEnabledEl = $('#set_public_lobby_notice_enabled');
  if (lobbyEnabledEl) out.public_lobby_notice_enabled = !!lobbyEnabledEl.checked;
  const lobbyNoticeEl = $('#set_public_lobby_notice');
  if (lobbyNoticeEl) out.public_lobby_notice = lobbyNoticeEl.value;
  const credNoticeEl = $('#set_public_credential_notice');
  if (credNoticeEl) out.public_credential_notice = credNoticeEl.value;
  const filterEl = $('#set_public_node_name_filter');
  if (filterEl) out.public_node_name_filter = filterEl.value;

  try {
    out.public_table_layout = buildPublicTableLayoutPayload();
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  try {
    await API.settings.put(out);
    if (API.express && typeof API.express.putSettings === 'function') {
      await API.express.putSettings({
        enabled: pubService.express_gateway_enabled,
        private_enabled: privateEnabled,
        private_path: prefill.privatePath,
      });
    }
  } catch (e) {
    toast('保存公共服务设置失败: ' + e.message, 'err');
    return false;
  }

  const prevPubKey = (curPublicSettings.public_service && curPublicSettings.public_service.public_key) || '';
  curPublicSettings = Object.assign({}, curPublicSettings, out, {
    public_service: Object.assign({ public_key: prevPubKey }, pubService),
  });
  curPublicExpressSettings = {
    enabled: pubService.express_gateway_enabled,
    private_enabled: privateEnabled,
    private_path: prefill.privatePath,
  };
  markPublicDirty(false);

  if (typeof syncRuntimeModeUI === 'function') {
    syncRuntimeModeUI({
      public_service_enabled: pubService.enabled,
      status_page_enabled: pubService.enabled && pubService.status_page_enabled,
    });
  }

  toast('公共服务设置已保存', 'ok');
  return true;
}

if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('visibilitychange', () => {
    if (typeof curPage !== 'undefined' && curPage !== null && curPage !== 'public') return;
    if (curPublicTab !== 'routes') return;
    stopPublicRoutesPolling();
    if (!document.hidden) pollPublicRoutes(publicRoutesGeneration);
  });
}

registerPublicDirtyHandler();
