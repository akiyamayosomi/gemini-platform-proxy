// 公共服务：服务开关与密钥、公告与展示、项目路由状态、身份验证（Discord）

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

const DISCORD_SNOWFLAKE_RE = /^\d{17,20}$/;
const DISCORD_STATUS_META = {
  active: { label: '正常', pillClass: 'pill-ok' },
  revoked: { label: '已吊销', pillClass: 'pill-gold' },
  denied: { label: '未通过', pillClass: 'pill-err' },
  banned: { label: '已拉黑', pillClass: 'pill-err' },
  expired: { label: '已过期', pillClass: 'pill-dim' },
};
const DISCORD_DENY_REASON_LABELS = {
  not_in_guild: '不在目标社区',
  missing_role: '缺少所需身份组',
};
const DISCORD_EVENT_TYPE_LABELS = {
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

const discordAuthState = {
  usersLoading: false,
  eventsLoading: false,
  checking: false,
  q: '',
  status: '',
  sortBy: 'default',
  sortDir: 'desc',
  page: 1,
  limit: 20,
  total: 0,
  passEpoch: 1,
  defaultRefreshIntervalMs: 2000,
  summary: { total: 0, active: 0, revoked: 0, denied: 0, banned: 0, expired: 0, no_projects: 0, has_token_count: 0 },
  users: [],
  expandedUsers: new Set(),
  events: [],
  eventsLimit: 50,
  checkResult: null,
  usersAbort: null,
  eventsAbort: null,
  usersGen: 0,
  eventsGen: 0,
  refreshingUsers: new Set(),
  refreshAllRunning: false,
  refreshAllAbort: null,
  searchTimer: null,
  modalMode: '', // 'note' | 'ban'
  modalUserId: '',
  applyPassTTLDays: null,
  revokeAllArmed: false,
  redirectCustomized: false,
};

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

function stopDiscordAuthTasks() {
  discordAuthState.usersGen++;
  discordAuthState.eventsGen++;
  if (typeof clearTimeout === 'function' && discordAuthState.searchTimer) {
    clearTimeout(discordAuthState.searchTimer);
    discordAuthState.searchTimer = null;
  }
  if (discordAuthState.usersAbort) {
    try { discordAuthState.usersAbort.abort(); } catch (_) {}
    discordAuthState.usersAbort = null;
  }
  if (discordAuthState.eventsAbort) {
    try { discordAuthState.eventsAbort.abort(); } catch (_) {}
    discordAuthState.eventsAbort = null;
  }
  if (discordAuthState.refreshAllAbort) {
    try { discordAuthState.refreshAllAbort.abort(); } catch (_) {}
    discordAuthState.refreshAllAbort = null;
  }
}

function stopPublicRoutesPolling() {
  publicRoutesGeneration++;
  if (typeof clearTimeout === 'function') clearTimeout(publicRoutesTimer);
  publicRoutesTimer = null;
  if (publicRoutesAbort) {
    try { publicRoutesAbort.abort(); } catch (_) {}
    publicRoutesAbort = null;
  }
  stopDiscordAuthTasks();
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
  const next = (tab === 'display' || tab === 'routes' || tab === 'auth') ? tab : 'access';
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
    auth: '#publicTabAuth',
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
    if (next === 'auth') {
      refreshDiscordAuthPanels();
    }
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

const PUBLIC_ROTATION_MODES = ['random_start', 'random', 'sequential', 'continue'];

function normalizePublicRotationMode(raw) {
  const val = String(raw || '').trim();
  return PUBLIC_ROTATION_MODES.includes(val) ? val : 'sequential';
}

function defaultPublicServiceView(raw) {
  const ps = raw && typeof raw === 'object' ? raw : {};
  const defaultServerUrl = String(ps.default_server_url || '');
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
    status_success_rate_include_canceled: ps.status_success_rate_include_canceled !== undefined ? !!ps.status_success_rate_include_canceled : true,
    default_server_url: defaultServerUrl,
    public_key: String(ps.public_key || ''),
    discord_auth: defaultDiscordAuthView(ps.discord_auth, defaultServerUrl),
  };
}

function computeEffectiveDiscordRedirectUrl(customRedirect, defaultServerUrl) {
  const custom = String(customRedirect || '').trim();
  if (custom) return custom;
  const baseServer = String(defaultServerUrl || '').trim().replace(/\/+$/, '');
  if (baseServer) return baseServer + '/auth/discord/callback';
  const origin = (typeof window !== 'undefined' && window.location && window.location.origin)
    ? String(window.location.origin).replace(/\/+$/, '')
    : '';
  return origin ? (origin + '/auth/discord/callback') : '/auth/discord/callback';
}

function defaultDiscordAuthView(raw, defaultServerUrl) {
  const da = raw && typeof raw === 'object' ? raw : {};
  const toInt = (v, fallback, minVal) => {
    if (v === undefined || v === null || v === '') return fallback;
    const n = Number(v);
    if (!Number.isFinite(n)) return fallback;
    const i = Math.floor(n);
    return i < minVal ? fallback : i;
  };
  const normList = (arr) => Array.isArray(arr)
    ? arr.map(x => String(x || '').trim()).filter(Boolean)
    : [];
  const redirectUrl = String(da.redirect_url || '').trim();
  return {
    enabled: !!da.enabled,
    client_id: String(da.client_id || '').trim(),
    client_secret_configured: !!da.client_secret_configured,
    client_secret_mask: String(da.client_secret_mask || ''),
    redirect_url: redirectUrl,
    effective_redirect_url: String(da.effective_redirect_url || '').trim() || computeEffectiveDiscordRedirectUrl(redirectUrl, defaultServerUrl),
    guild_id: String(da.guild_id || '').trim(),
    allowed_role_ids: normList(da.allowed_role_ids),
    role_match_mode: da.role_match_mode === 'all' ? 'all' : 'any',
    require_on_status_page: !!da.require_on_status_page,
    require_on_nickname_binding: da.require_on_nickname_binding !== undefined ? !!da.require_on_nickname_binding : true,
    show_header_when_unauthenticated: da.show_header_when_unauthenticated !== undefined ? !!da.show_header_when_unauthenticated : true,
    pass_ttl_days: toInt(da.pass_ttl_days, 30, 0),
    session_ttl_days: toInt(da.session_ttl_days, 7, 1),
    allow_user_ids: normList(da.allow_user_ids),
    outbound_mode: da.outbound_mode === 'proxy' ? 'proxy' : 'direct',
    max_concurrent_per_user: toInt(da.max_concurrent_per_user, 0, 0),
    max_projects_per_user: toInt(da.max_projects_per_user, 0, 0),
    custom_notice: String(da.custom_notice || ''),
    pass_epoch: toInt(da.pass_epoch, 1, 1),
  };
}

function isValidDiscordSnowflake(id) {
  return DISCORD_SNOWFLAKE_RE.test(String(id || '').trim());
}

function parseDiscordSnowflakeList(raw, fieldLabel) {
  const parts = String(raw || '').split(/[\s,，;；]+/).map(s => s.trim()).filter(Boolean);
  const seen = new Set();
  const out = [];
  for (const item of parts) {
    if (!isValidDiscordSnowflake(item)) {
      throw Error(`${fieldLabel}中的「${item}」格式无效，须为 17–20 位纯数字 Snowflake`);
    }
    if (!seen.has(item)) {
      seen.add(item);
      out.push(item);
    }
  }
  return out;
}

function formatDiscordUnixTime(sec) {
  if (typeof formatAppDateTime === 'function') {
    return formatAppDateTime(sec, { withSeconds: false, unit: 'sec' });
  }
  const n = Number(sec);
  if (!Number.isFinite(n) || n <= 0) return '-';
  const d = new Date(n * 1000);
  if (Number.isNaN(d.getTime())) return '-';
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  }).formatToParts(d);
  const m = Object.fromEntries(parts.map(p => [p.type, p.value]));
  const hr = m.hour === '24' ? '00' : m.hour;
  return `${m.year}-${m.month}-${m.day} ${hr}:${m.minute}`;
}

function formatDiscordCostPair(usd, cny) {
  const fmt = (val, sym) => {
    const num = Number(val);
    if (!Number.isFinite(num)) return sym + '0.00';
    if (typeof formatCurrencyAmount === 'function') {
      const r = formatCurrencyAmount(num, sym);
      if (r && r.valid) return r.display;
    }
    return sym + num.toFixed(num > 0 && num < 0.01 ? 4 : 2);
  };
  return `${fmt(usd, '$')} / ${fmt(cny, '¥')}`;
}

function safeDiscordAvatarUrl(raw) {
  const s = String(raw || '').trim();
  if (!s) return '';
  try {
    const u = new URL(s);
    if (u.protocol !== 'https:') return '';
    return u.toString();
  } catch (_) {
    return '';
  }
}

function formatDiscordEventType(rawType) {
  const key = String(rawType || '').trim();
  if (!key) return '-';
  return DISCORD_EVENT_TYPE_LABELS[key] || key;
}

function syncDiscordEffectiveRedirectPreview() {
  const previewEl = $('#daEffectiveRedirectUrl');
  if (!previewEl) return;
  const customEl = $('#daRedirectUrl');
  const defaultServerEl = $('#pubDefaultServerURL');
  const custom = customEl ? String(customEl.value || '').trim() : '';
  const serverUrl = defaultServerEl ? String(defaultServerEl.value || '').trim() : '';
  const savedDa = (curPublicSettings.public_service && curPublicSettings.public_service.discord_auth) || {};
  if (!discordAuthState.redirectCustomized && !custom && !serverUrl && savedDa.effective_redirect_url) {
    previewEl.value = String(savedDa.effective_redirect_url);
    return;
  }
  previewEl.value = computeEffectiveDiscordRedirectUrl(custom, serverUrl);
}

function copyDiscordRedirectUrl(btn) {
  const el = $('#daEffectiveRedirectUrl');
  const val = el ? String(el.value || '').trim() : '';
  if (!val) {
    toast('当前没有可复制的回调地址', 'err');
    return;
  }
  if (typeof copyText === 'function') copyText(val, btn);
}

function toggleDiscordSecretVisibility() {
  const input = $('#daClientSecret');
  const btn = $('#btnDaSecretEye');
  if (!input || !btn) return;
  const show = input.type === 'password';
  input.type = show ? 'text' : 'password';
  btn.textContent = show ? '隐藏' : '显示';
  if (typeof btn.setAttribute === 'function') {
    btn.setAttribute('aria-pressed', show ? 'true' : 'false');
  }
}

function onDiscordClearSecretToggle() {
  const chk = $('#daClearClientSecret');
  const input = $('#daClientSecret');
  if (!chk || !input) return;
  if (chk.checked) {
    input.value = '';
    input.disabled = true;
  } else {
    input.disabled = false;
  }
}

function onDiscordSecretInput() {
  const chk = $('#daClearClientSecret');
  const input = $('#daClientSecret');
  if (chk && input && String(input.value || '').trim() !== '' && chk.checked) {
    chk.checked = false;
    input.disabled = false;
  }
}

function renderDiscordPassEpoch() {
  const el = $('#daPassEpochBadge');
  if (el) el.textContent = `全站批次 #${discordAuthState.passEpoch || 1}`;
}

function renderDiscordSecretStatus(configured, mask) {
  const el = $('#daSecretStatusText');
  if (!el) return;
  if (configured) {
    el.innerHTML = `已配置：<code class="font-mono">${esc(mask || '••••••••')}</code>（输入框留空表示保持原值）`;
  } else {
    el.textContent = '尚未配置 Client Secret';
  }
  const clearWrap = $('#daClearSecretWrap');
  if (clearWrap && clearWrap.classList) {
    clearWrap.classList.toggle('hidden', !configured);
  }
}

function renderDiscordCheckResult() {
  const box = $('#daCheckResult');
  if (!box) return;
  const res = discordAuthState.checkResult;
  if (!res) {
    if (box.classList) box.classList.add('hidden');
    box.innerHTML = '';
    return;
  }
  if (box.classList) {
    box.classList.remove('hidden');
    box.classList.toggle('is-ok', !!res.ok);
    box.classList.toggle('is-err', !res.ok);
  }
  const dirtyNote = (typeof window !== 'undefined' && window.hasUnsavedPublic)
    ? '<div class="desc mb-8">提示：自检基于服务端已保存配置执行；你当前还有未保存的表单修改，保存后请重新自检。</div>'
    : '';
  const checks = Array.isArray(res.checks) ? res.checks : [];
  const redirectHtml = res.effective_redirect_url
    ? `<div class="inline-controls-tight mb-8">
        <span class="desc">检测回调地址：</span>
        <code class="font-mono">${esc(res.effective_redirect_url)}</code>
        <button type="button" class="btn ghost btn-xs" data-da-action="copy-redirect-check" data-copy-text="${esc(res.effective_redirect_url)}">复制</button>
      </div>`
    : '';
  const rowsHtml = checks.length
    ? checks.map(item => `
        <div class="da-check-item">
          <span class="pill ${item.ok ? 'pill-ok' : 'pill-err'}">${item.ok ? '通过' : '失败'}</span>
          <div class="da-check-item-body">
            <div class="da-check-item-label">${esc(item.label || item.key || '检查项')}</div>
            <div class="da-check-item-msg">${esc(item.message || '')}</div>
          </div>
        </div>`).join('')
    : '<div class="desc">服务端未返回检查明细</div>';

  box.innerHTML = `
    <div class="da-check-head">
      <div class="inline-controls-tight">
        <span class="pill ${res.ok ? 'pill-ok' : 'pill-err'}">${res.ok ? '自检全部通过' : '存在异常项'}</span>
        <span class="desc">共 ${checks.length} 项检查</span>
      </div>
      <button type="button" class="btn ghost btn-xs" onclick="hideDiscordCheckResult()">收起</button>
    </div>
    ${dirtyNote}
    ${redirectHtml}
    <div class="da-check-list">${rowsHtml}</div>
  `;
}

function hideDiscordCheckResult() {
  discordAuthState.checkResult = null;
  renderDiscordCheckResult();
}

async function runDiscordAuthCheck() {
  if (!API.discordAuth || typeof API.discordAuth.check !== 'function') return;
  if (discordAuthState.checking) return;
  discordAuthState.checking = true;
  const btn = $('#btnDaCheck');
  const oldLabel = btn ? btn.textContent : '';
  if (btn) {
    btn.disabled = true;
    btn.textContent = '自检中…';
  }
  try {
    const res = await API.discordAuth.check();
    discordAuthState.checkResult = res || { ok: false, checks: [] };
    if (res && res.effective_redirect_url) {
      const previewEl = $('#daEffectiveRedirectUrl');
      if (previewEl && !discordAuthState.redirectCustomized) {
        previewEl.value = String(res.effective_redirect_url);
      }
    }
    renderDiscordCheckResult();
    toast(res && res.ok ? '配置与连通性自检通过' : '自检发现异常项，请查看明细', res && res.ok ? 'ok' : 'err');
  } catch (e) {
    discordAuthState.checkResult = {
      ok: false,
      checks: [{ key: 'request_error', label: '自检请求失败', ok: false, message: (e && e.message) || '未知错误' }],
    };
    renderDiscordCheckResult();
    toast('自检失败: ' + ((e && e.message) || '未知错误'), 'err');
  } finally {
    discordAuthState.checking = false;
    if (btn) {
      btn.disabled = false;
      btn.textContent = oldLabel || '配置与连通性自检';
    }
  }
}

function syncDiscordRevokeAllModalUI() {
  const chk = $('#daRevokeAllCheck');
  const btn = $('#daRevokeAllSubmitBtn');
  const hint = $('#daRevokeAllArmHint');
  const checked = !!(chk && chk.checked);
  if (!checked) discordAuthState.revokeAllArmed = false;
  if (btn) {
    btn.disabled = !checked;
    btn.textContent = discordAuthState.revokeAllArmed
      ? '再次点击立即执行全员失效'
      : '确认继续（需二次点击）';
    if (btn.classList) btn.classList.toggle('is-armed', !!discordAuthState.revokeAllArmed);
  }
  if (hint) {
    if (!checked) {
      hint.textContent = '请先勾选上方确认项，然后连续两次点击红色按钮以执行操作。';
    } else if (!discordAuthState.revokeAllArmed) {
      hint.textContent = '已解锁按钮：请点击下方按钮进入二次确认状态。';
    } else {
      hint.textContent = '已进入最终确认状态：再次点击下方按钮将立刻作废全站所有用户的代理密码！';
    }
  }
}

function onDiscordRevokeAllCheckChange() {
  discordAuthState.revokeAllArmed = false;
  syncDiscordRevokeAllModalUI();
}

function closeDiscordRevokeAllModal() {
  discordAuthState.revokeAllArmed = false;
  const chk = $('#daRevokeAllCheck');
  if (chk) chk.checked = false;
  syncDiscordRevokeAllModalUI();
  const dlg = $('#daRevokeAllModal');
  if (!dlg) return;
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else if (dlg.classList) {
    dlg.classList.add('hidden');
  }
}

async function executeDiscordRevokeAll() {
  if (!API.discordAuth || typeof API.discordAuth.revokeAll !== 'function') return;
  const btn = $('#btnDaRevokeAll');
  const submitBtn = $('#daRevokeAllSubmitBtn');
  if (btn) btn.disabled = true;
  if (submitBtn) submitBtn.disabled = true;
  try {
    const res = await API.discordAuth.revokeAll();
    const nextEpoch = Number(res && res.pass_epoch);
    if (Number.isFinite(nextEpoch) && nextEpoch >= 1) {
      discordAuthState.passEpoch = Math.floor(nextEpoch);
      if (curPublicSettings.public_service && curPublicSettings.public_service.discord_auth) {
        curPublicSettings.public_service.discord_auth.pass_epoch = discordAuthState.passEpoch;
      }
      renderDiscordPassEpoch();
    }
    closeDiscordRevokeAllModal();
    const stoppedCnt = Number(res && res.stopped_inflight) || 0;
    const stopSuffix = stoppedCnt > 0 ? `，并已中止 ${stoppedCnt} 个在途请求` : '';
    toast(`已使全员旧代理密码失效，当前全站批次 #${discordAuthState.passEpoch}${stopSuffix}`, 'ok');
    refreshDiscordAuthPanels();
  } catch (e) {
    discordAuthState.revokeAllArmed = false;
    syncDiscordRevokeAllModalUI();
    toast('全员代理密码失效操作失败: ' + ((e && e.message) || '未知错误'), 'err');
  } finally {
    if (btn) btn.disabled = false;
  }
}

function submitDiscordRevokeAllModal() {
  const chk = $('#daRevokeAllCheck');
  if (!chk || !chk.checked) {
    syncDiscordRevokeAllModalUI();
    return;
  }
  if (!discordAuthState.revokeAllArmed) {
    discordAuthState.revokeAllArmed = true;
    syncDiscordRevokeAllModalUI();
    return;
  }
  return executeDiscordRevokeAll();
}

function revokeAllDiscordPasses() {
  if (!API.discordAuth || typeof API.discordAuth.revokeAll !== 'function') return;
  const dlg = $('#daRevokeAllModal');
  if (dlg) {
    discordAuthState.revokeAllArmed = false;
    const chk = $('#daRevokeAllCheck');
    if (chk) chk.checked = false;
    syncDiscordRevokeAllModalUI();
    if (typeof dlg.showModal === 'function') {
      if (!dlg.open) dlg.showModal();
    } else if (dlg.classList) {
      dlg.classList.remove('hidden');
    }
    return;
  }

  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '全员代理密码失效',
      message: '确认递增全站代理密码批次（pass_epoch）吗？当前所有已生成的 vxe1. 代理密码将立刻失效，用户需重新前往 /credentials 验证并重新生成。',
      confirmText: '确认全员失效',
      danger: true,
    }, () => executeDiscordRevokeAll());
    return;
  }
  return executeDiscordRevokeAll();
}

function buildDiscordUsersQueryString() {
  const parts = [];
  if (discordAuthState.q) parts.push('q=' + encodeURIComponent(discordAuthState.q));
  if (discordAuthState.status) parts.push('status=' + encodeURIComponent(discordAuthState.status));
  const sortBy = String(discordAuthState.sortBy || 'default');
  const sortDir = discordAuthState.sortDir === 'asc' ? 'asc' : 'desc';
  if (sortBy && sortBy !== 'default') {
    parts.push('sort_by=' + encodeURIComponent(sortBy));
    parts.push('sort_dir=' + encodeURIComponent(sortDir));
  } else if (sortDir === 'asc') {
    parts.push('sort_by=default');
    parts.push('sort_dir=asc');
  }
  parts.push('page=' + encodeURIComponent(discordAuthState.page));
  parts.push('limit=' + encodeURIComponent(discordAuthState.limit));
  return parts.join('&');
}

function renderDiscordUsersSummary() {
  const box = $('#daUsersSummary');
  if (!box) return;
  const s = discordAuthState.summary || { total: 0, active: 0, revoked: 0, denied: 0, banned: 0, expired: 0, no_projects: 0 };
  const cur = discordAuthState.status || '';
  const items = [
    { key: '', label: '全部', val: s.total || 0, tone: '' },
    { key: 'active', label: '正常', val: s.active || 0, tone: 'tone-ok' },
    { key: 'revoked', label: '已吊销', val: s.revoked || 0, tone: 'tone-gold' },
    { key: 'denied', label: '未通过', val: s.denied || 0, tone: 'tone-err' },
    { key: 'banned', label: '已拉黑', val: s.banned || 0, tone: 'tone-err' },
    { key: 'expired', label: '已过期', val: s.expired || 0, tone: '' },
    { key: 'no_projects', label: '无项目', val: s.no_projects || 0, tone: '' },
  ];
  box.innerHTML = items.map(it => {
    const active = cur === it.key;
    return `<button type="button" class="da-summary-pill ${it.tone} ${active ? 'active' : ''}" data-da-summary-status="${esc(it.key)}" aria-pressed="${active ? 'true' : 'false'}"><span>${esc(it.label)}</span><strong>${esc(it.val)}</strong></button>`;
  }).join('');
}

function renderDiscordUsersTable() {
  const box = $('#daUsersTableBox');
  const pagInfo = $('#daUsersPaginationInfo');
  const pagNum = $('#daUsersPageNum');
  if (!box) return;

  const users = Array.isArray(discordAuthState.users) ? discordAuthState.users : [];
  const total = Number(discordAuthState.total) || 0;
  const limit = Number(discordAuthState.limit) || 20;
  const totalPages = Math.max(1, Math.ceil(total / limit));
  const curPageNum = Math.min(Math.max(1, discordAuthState.page), totalPages);
  discordAuthState.page = curPageNum;

  const savedDa = (curPublicSettings && curPublicSettings.public_service && curPublicSettings.public_service.discord_auth) || {};
  const maxProjectsCfg = (() => {
    const savedV = Number(savedDa.max_projects_per_user);
    if (Number.isFinite(savedV) && savedV > 0) return Math.floor(savedV);
    const el = $('#daMaxProjects');
    const v = el ? Number(el.value) : 0;
    return Number.isFinite(v) && v > 0 ? Math.floor(v) : 0;
  })();
  const maxConcurrentCfg = (() => {
    const savedV = Number(savedDa.max_concurrent_per_user);
    if (Number.isFinite(savedV) && savedV > 0) return Math.floor(savedV);
    const el = $('#daMaxConcurrent');
    const v = el ? Number(el.value) : 0;
    return Number.isFinite(v) && v > 0 ? Math.floor(v) : 0;
  })();

  if (discordAuthState.usersLoading && !users.length) {
    box.innerHTML = '<p class="desc">正在加载用户列表…</p>';
  } else if (!users.length) {
    const emptyTip = (discordAuthState.q || discordAuthState.status)
      ? '没有匹配当前搜索或筛选条件的用户。'
      : '尚无 Discord 用户记录。';
    box.innerHTML = `<p class="desc">${esc(emptyTip)}</p>`;
  } else {
    const rowsHtml = users.map(u => {
      const uid = String(u.discord_user_id || '');
      const displayName = String(u.display_name || u.guild_nick || u.global_name || u.username || uid);
      const username = String(u.username || '');
      const effStatus = String(u.effective_status || u.status || 'active');
      const statusMeta = DISCORD_STATUS_META[effStatus] || { label: effStatus, pillClass: 'pill-dim' };
      const isBanned = effStatus === 'banned' || u.status === 'banned';
      const isDenied = effStatus === 'denied' || u.status === 'denied';
      const avatarUrl = safeDiscordAvatarUrl(u.avatar_url);
      const initial = esc((displayName || 'D').slice(0, 1).toUpperCase());
      const avatarHtml = avatarUrl
        ? `<img class="da-avatar" src="${esc(avatarUrl)}" alt="" loading="lazy">`
        : `<span class="da-avatar-fallback" aria-hidden="true">${initial}</span>`;

      const projects = Array.isArray(u.projects) ? u.projects : [];
      const projCount = Number.isFinite(Number(u.project_count)) ? Number(u.project_count) : projects.length;
      const hitProjectLimit = maxProjectsCfg > 0 && projCount >= maxProjectsCfg;
      const isProjectWarn = projCount >= 10 || hitProjectLimit;
      const projCountText = maxProjectsCfg > 0 ? `${projCount} / ${maxProjectsCfg}` : `${projCount}`;
      const projWarnTag = hitProjectLimit ? '已达上限' : (projCount >= 10 ? '偏多' : '');
      const expanded = discordAuthState.expandedUsers.has(uid);

      const activeConc = Number(u.active_concurrent) || 0;
      const concText = maxConcurrentCfg > 0 ? `${activeConc} / ${maxConcurrentCfg}` : `${activeConc}`;
      const concPill = activeConc > 0
        ? `<span class="pill pill-blue">在途 ${esc(concText)}</span>`
        : `<span class="pill pill-dim">空闲 0</span>`;

      const expText = Number(u.expires_at) > 0
        ? formatDiscordUnixTime(u.expires_at)
        : (effStatus === 'active' ? '永久有效' : '-');
      const verifiedText = formatDiscordUnixTime(u.verified_at);
      const lastSeenText = Number(u.last_seen_at) > 0 ? formatDiscordUnixTime(u.last_seen_at) : '暂无调用';

      const passIssuedTs = Number(u.pass_issued_at) > 0
        ? Number(u.pass_issued_at)
        : (effStatus === 'active' || effStatus === 'expired' ? Number(u.verified_at) : 0);
      let statusSubHtml = '';
      if (isDenied) {
        const denyLabel = DISCORD_DENY_REASON_LABELS[String(u.deny_reason || '').trim()] || '';
        statusSubHtml = denyLabel
          ? `<div class="desc mt-4px">${esc(denyLabel)}</div>`
          : '<div class="desc mt-4px">代理密码未生效</div>';
      } else if ((effStatus === 'active' || effStatus === 'expired') && passIssuedTs > 0) {
        statusSubHtml = `<div class="desc mt-4px da-pass-issued-line">代理密码起效于 ${esc(formatDiscordUnixTime(passIssuedTs))}</div>`;
      } else {
        statusSubHtml = '<div class="desc mt-4px">代理密码未生效</div>';
      }

      const noteText = String(u.note || '').trim();
      const noteHtml = noteText
        ? `<span title="${esc(noteText)}">${esc(noteText)}</span>`
        : '<span class="desc">-</span>';

      const handleLine = username && username !== displayName
        ? `<div class="da-user-handle">@${esc(username)}</div>`
        : (username ? `<div class="da-user-handle">@${esc(username)}</div>` : '');

      const nicknames = Array.isArray(u.nicknames)
        ? [...new Set(u.nicknames.map(n => String(n || '').trim()).filter(Boolean))]
        : [];
      let nicknamesHtml = '';
      if (nicknames.length) {
        const visibleNicks = nicknames.slice(0, 2);
        const hiddenCount = nicknames.length - visibleNicks.length;
        const allNickTitle = '关联昵称：' + nicknames.join('、');
        nicknamesHtml = `<div class="da-user-nicknames" title="${esc(allNickTitle)}">${visibleNicks.map(n => `<span class="da-nick-pill" title="${esc(n)}">${esc(n)}</span>`).join('')}${hiddenCount > 0 ? `<span class="da-nick-pill is-more" title="${esc(allNickTitle)}">+${esc(hiddenCount)}</span>` : ''}</div>`;
      }

      const isRefreshing = discordAuthState.refreshingUsers.has(uid);
      const noTokenHint = u.has_oauth_token === false ? ' title="暂无可刷新凭据，需用户重新登录一次"' : '';
      const refreshBtn = `<button type="button" class="btn ghost btn-row" data-da-action="refresh-user" data-uid="${esc(uid)}"${isRefreshing ? ' disabled' : noTokenHint}>${isRefreshing ? '刷新中…' : '刷新状态'}</button>`;

      const revokeBtnDisabled = isDenied || isBanned;
      const revokeBtnTitle = isBanned ? '已拉黑用户请先解除拉黑' : (isDenied ? '未通过用户无生效中的代理密码' : '');
      const revokeBtn = `<button type="button" class="btn ghost btn-row" data-da-action="revoke" data-uid="${esc(uid)}"${revokeBtnDisabled ? ` disabled title="${esc(revokeBtnTitle)}"` : ''}>要求重验</button>`;

      const resetProjBtn = `<button type="button" class="btn ghost btn-row" data-da-action="reset-projects" data-uid="${esc(uid)}"${projCount <= 0 ? ' disabled title="暂无已记录的关联项目"' : ''}>清空项目计数</button>`;

      const banBtn = isBanned
        ? `<button type="button" class="btn ghost btn-row btn-tone-ok" data-da-action="unban" data-uid="${esc(uid)}">解除拉黑</button>`
        : `<button type="button" class="btn danger btn-row" data-da-action="ban" data-uid="${esc(uid)}">拉黑</button>`;

      let expandRowHtml = '';
      if (expanded) {
        const projItemsHtml = projects.length
          ? `<div class="da-proj-list">${projects.map(p => {
              const pid = String(p.project_id || '');
              const pNick = String(p.nickname || '').trim();
              const reqCnt = Number(p.request_count) || 0;
              const seenTxt = formatDiscordUnixTime(p.last_seen_at || p.first_seen_at);
              const projLabelHtml = pNick
                ? `<span class="da-proj-label" title="${esc(`${pNick} (${pid})`)}"><strong class="da-proj-nick">${esc(pNick)}</strong> (<code class="font-mono">${esc(pid)}</code>)</span>`
                : `<code class="font-mono">${esc(pid)}</code>`;
              return `<div class="da-proj-chip">
                ${projLabelHtml}
                <span class="desc">${esc(reqCnt)} 次 · ${esc(seenTxt)}</span>
                <button type="button" class="btn ghost btn-xs" data-da-action="trace-project" data-project-id="${esc(pid)}" title="在记录追踪中检索此项目">追踪</button>
                <button type="button" class="btn ghost btn-xs" data-da-action="copy-project" data-project-id="${esc(pid)}">复制</button>
              </div>`;
            }).join('')}</div>`
          : '<div class="desc">暂无关联项目记录</div>';
        expandRowHtml = `<tr class="da-proj-expand-row">
          <td colspan="7">
            <div class="da-proj-expand-box">
              <div class="inline-controls-tight">
                <strong>${esc(displayName)}</strong>
                <span class="desc">关联项目明细（共 ${esc(projCount)} 个）</span>
              </div>
              ${projItemsHtml}
            </div>
          </td>
        </tr>`;
      }

      return `<tr>
        <td data-label="Discord 用户">
          <div class="da-user-cell">
            ${avatarHtml}
            <div class="da-user-info">
              <div class="da-user-name" title="${esc(displayName)}">${esc(displayName)}</div>
              ${handleLine}
              <div class="da-user-id-row">
                <code class="font-mono">${esc(uid)}</code>
                <button type="button" class="btn ghost btn-xs" data-da-action="copy-id" data-uid="${esc(uid)}">复制 ID</button>
              </div>
              ${nicknamesHtml}
            </div>
          </div>
        </td>
        <td data-label="状态">
          <div><span class="pill ${esc(statusMeta.pillClass)}">${esc(statusMeta.label)}</span></div>
          ${statusSubHtml}
        </td>
        <td data-label="关联项目">
          <button type="button" class="da-proj-btn ${isProjectWarn ? 'is-warn' : ''}" data-da-action="toggle-projects" data-uid="${esc(uid)}" aria-expanded="${expanded ? 'true' : 'false'}">
            <span>${esc(projCountText)} 个项目</span>
            ${projWarnTag ? `<span class="pill pill-sm pill-err">${esc(projWarnTag)}</span>` : ''}
            <span>${expanded ? '收起' : '展开'}</span>
          </button>
        </td>
        <td data-label="用量与在途并发">
          <div class="da-metric-line"><span class="da-metric-label">24h</span>${esc(u.requests_24h || 0)} 次 · ${esc(formatDiscordCostPair(u.cost_usd_24h, u.cost_cny_24h))}</div>
          <div class="da-metric-line"><span class="da-metric-label">累计</span>${esc(u.total_requests || 0)} 次 · ${esc(formatDiscordCostPair(u.total_cost_usd, u.total_cost_cny))}</div>
          <div class="mt-4px">${concPill}</div>
        </td>
        <td data-label="时间记录" class="da-time-cell">
          <div><span class="da-metric-label">验证</span>${esc(verifiedText)}</div>
          <div><span class="da-metric-label">过期</span>${esc(expText)}</div>
          <div><span class="da-metric-label">活跃</span>${esc(lastSeenText)}</div>
        </td>
        <td data-label="备注" class="da-note-cell">${noteHtml}</td>
        <td data-label="操作">
          <div class="da-action-group">
            <button type="button" class="btn ghost btn-row" data-da-action="trace-user" data-uid="${esc(uid)}" data-trace-q="${esc(username || displayName)}" title="在记录追踪中检索此用户的请求记录">追踪</button>
            ${refreshBtn}
            ${revokeBtn}
            ${banBtn}
            <button type="button" class="btn ghost btn-row" data-da-action="note" data-uid="${esc(uid)}">备注</button>
            ${resetProjBtn}
          </div>
        </td>
      </tr>${expandRowHtml}`;
    }).join('');

    box.innerHTML = `<div class="table-wrap da-users-table-wrap" tabindex="0" role="region" aria-label="Discord 用户列表">
      <table class="stats-table da-users-table">
        <thead>
          <tr>
            <th scope="col">Discord 用户</th>
            <th scope="col">状态</th>
            <th scope="col">关联项目</th>
            <th scope="col">24h / 累计用量与并发</th>
            <th scope="col">验证 / 过期 / 活跃</th>
            <th scope="col">备注</th>
            <th scope="col" class="text-right">操作</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>`;
  }

  if (pagInfo) {
    pagInfo.textContent = `共 ${total} 位用户，当前第 ${curPageNum} / ${totalPages} 页`;
  }
  if (pagNum) {
    pagNum.textContent = `${curPageNum} / ${totalPages}`;
  }
  const setDisabled = (sel, disabled) => { const el = $(sel); if (el) el.disabled = !!disabled; };
  setDisabled('#btnDaPageFirst', curPageNum <= 1);
  setDisabled('#btnDaPagePrev', curPageNum <= 1);
  setDisabled('#btnDaPageNext', curPageNum >= totalPages);
  setDisabled('#btnDaPageLast', curPageNum >= totalPages);
}

async function loadDiscordAuthUsers() {
  if (!API.discordAuth || typeof API.discordAuth.users !== 'function') return;
  const gen = ++discordAuthState.usersGen;
  if (discordAuthState.usersAbort) {
    try { discordAuthState.usersAbort.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  discordAuthState.usersAbort = controller;
  discordAuthState.usersLoading = true;

  const btn = $('#btnDaUsersRefresh');
  if (btn) btn.disabled = true;

  try {
    const data = await API.discordAuth.users(buildDiscordUsersQueryString(), controller ? controller.signal : undefined);
    if (gen !== discordAuthState.usersGen) return;
    discordAuthState.users = Array.isArray(data && data.users) ? data.users : [];
    discordAuthState.total = Number(data && data.total) || 0;
    if (Number.isFinite(Number(data && data.page)) && Number(data.page) >= 1) {
      discordAuthState.page = Math.floor(Number(data.page));
    }
    if (Number.isFinite(Number(data && data.limit)) && Number(data.limit) >= 1) {
      discordAuthState.limit = Math.floor(Number(data.limit));
    }
    if (Number.isFinite(Number(data && data.pass_epoch)) && Number(data.pass_epoch) >= 1) {
      discordAuthState.passEpoch = Math.floor(Number(data.pass_epoch));
      renderDiscordPassEpoch();
    }
    if (Number.isFinite(Number(data && data.default_refresh_interval_ms))) {
      const ms = Math.round(Number(data.default_refresh_interval_ms));
      if (ms >= 500 && ms <= 30000) discordAuthState.defaultRefreshIntervalMs = ms;
    }
    if (data && data.summary && typeof data.summary === 'object') {
      const hasTokenCount = data.summary.has_token_count !== undefined && data.summary.has_token_count !== null && Number.isFinite(Number(data.summary.has_token_count))
        ? Math.max(0, Math.floor(Number(data.summary.has_token_count)))
        : discordAuthState.users.filter(u => u && u.has_oauth_token === true).length;
      discordAuthState.summary = {
        total: Number(data.summary.total) || 0,
        active: Number(data.summary.active) || 0,
        revoked: Number(data.summary.revoked) || 0,
        denied: Number(data.summary.denied) || 0,
        banned: Number(data.summary.banned) || 0,
        expired: Number(data.summary.expired) || 0,
        no_projects: Number(data.summary.no_projects) || 0,
        has_token_count: hasTokenCount,
      };
    }
    renderDiscordUsersSummary();
    renderDiscordUsersTable();
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    if (gen !== discordAuthState.usersGen) return;
    toast('加载 Discord 用户列表失败: ' + ((e && e.message) || '未知错误'), 'err');
  } finally {
    if (discordAuthState.usersAbort === controller) discordAuthState.usersAbort = null;
    if (gen === discordAuthState.usersGen) {
      discordAuthState.usersLoading = false;
      if (btn) btn.disabled = false;
    }
  }
}

function isValidDiscordAuditIP(raw) {
  const s = String(raw || '').trim();
  if (!s || s === '-' || /[\s<>"'`\\]/.test(s)) return false;
  if (/^(?:\d{1,3}\.){3}\d{1,3}$/.test(s)) {
    const parts = s.split('.').map(Number);
    return parts.every(n => Number.isInteger(n) && n >= 0 && n <= 255);
  }
  return s.includes(':') && /^[0-9a-fA-F:.]+$/.test(s) && s.length >= 2 && s.length <= 45;
}

function renderDiscordAuthEvents() {
  const box = $('#daEventsBox');
  if (!box) return;
  const events = Array.isArray(discordAuthState.events) ? discordAuthState.events : [];
  if (discordAuthState.eventsLoading && !events.length) {
    box.innerHTML = '<p class="desc">正在加载认证审计日志…</p>';
    return;
  }
  if (!events.length) {
    box.innerHTML = '<p class="desc">近期暂无认证审计日志记录。</p>';
    return;
  }
  const rowsHtml = events.map(ev => {
    const uid = String(ev.discord_user_id || '');
    const uname = String(ev.username || '');
    const userLabel = uname && uid
      ? `${esc(uname)} <span class="desc font-mono">(${esc(uid)})</span>`
      : (uname ? esc(uname) : (uid ? `<code class="font-mono">${esc(uid)}</code>` : '<span class="desc">-</span>'));
    const ok = !!ev.success;
    const reasonHtml = ev.reason_code ? `<code class="font-mono">${esc(ev.reason_code)}</code>` : '<span class="desc">-</span>';
    const rawIp = String(ev.ip || '').trim();
    const blockNote = `Discord 审计：${formatDiscordEventType(ev.event_type)}${uname ? ' (' + uname + ')' : ''}`;
    const ipCellHtml = rawIp
      ? (isValidDiscordAuditIP(rawIp)
        ? `<div class="inline-controls-tight da-event-ip-cell"><span class="font-mono">${esc(rawIp)}</span><button type="button" class="btn ghost btn-xs" data-da-action="trace-ip" data-ip="${esc(rawIp)}" title="在记录追踪中检索该 IP 全景">追踪 IP</button><button type="button" class="btn ghost btn-xs btn-tone-err" data-da-action="quick-block-ip" data-ip="${esc(rawIp)}" data-note="${esc(blockNote)}">拉黑</button></div>`
        : `<span class="font-mono">${esc(rawIp)}</span>`)
      : '<span class="desc">-</span>';
    return `<tr>
      <td class="nowrap font-mono">${esc(formatDiscordUnixTime(ev.ts))}</td>
      <td>${userLabel}</td>
      <td class="nowrap">${esc(formatDiscordEventType(ev.event_type))}</td>
      <td class="nowrap"><span class="pill ${ok ? 'pill-ok' : 'pill-err'}">${ok ? '成功' : '失败'}</span></td>
      <td class="nowrap">${reasonHtml}</td>
      <td class="da-event-detail">${ev.detail ? esc(ev.detail) : '<span class="desc">-</span>'}</td>
      <td class="nowrap">${ipCellHtml}</td>
    </tr>`;
  }).join('');

  box.innerHTML = `<div class="table-wrap" tabindex="0" role="region" aria-label="近期 Discord 认证审计日志">
    <table class="stats-table da-events-table">
      <thead>
        <tr>
          <th scope="col">时间</th>
          <th scope="col">Discord 用户</th>
          <th scope="col">事件类型</th>
          <th scope="col">结果</th>
          <th scope="col">原因码</th>
          <th scope="col">详情</th>
          <th scope="col">来源 IP</th>
        </tr>
      </thead>
      <tbody>${rowsHtml}</tbody>
    </table>
  </div>`;
}

async function loadDiscordAuthEvents() {
  if (!API.discordAuth || typeof API.discordAuth.events !== 'function') return;
  const gen = ++discordAuthState.eventsGen;
  if (discordAuthState.eventsAbort) {
    try { discordAuthState.eventsAbort.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  discordAuthState.eventsAbort = controller;
  discordAuthState.eventsLoading = true;

  const btn = $('#btnDaEventsRefresh');
  if (btn) btn.disabled = true;

  try {
    const data = await API.discordAuth.events(discordAuthState.eventsLimit || 50, controller ? controller.signal : undefined);
    if (gen !== discordAuthState.eventsGen) return;
    discordAuthState.events = Array.isArray(data && data.events) ? data.events : [];
    renderDiscordAuthEvents();
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    if (gen !== discordAuthState.eventsGen) return;
    toast('加载认证审计日志失败: ' + ((e && e.message) || '未知错误'), 'err');
  } finally {
    if (discordAuthState.eventsAbort === controller) discordAuthState.eventsAbort = null;
    if (gen === discordAuthState.eventsGen) {
      discordAuthState.eventsLoading = false;
      if (btn) btn.disabled = false;
    }
  }
}

function refreshDiscordAuthPanels() {
  loadDiscordAuthUsers();
  loadDiscordAuthEvents();
}

const DISCORD_USER_SORT_FIELDS = new Set([
  'default',
  'last_seen',
  'verified_at',
  'pass_issued_at',
  'expires_at',
  'project_count',
  'requests_24h',
  'cost_24h',
  'total_requests',
  'total_cost',
  'active_concurrent',
]);

function setDiscordUserStatusFilter(status) {
  const next = ['active', 'revoked', 'denied', 'banned', 'expired', 'no_projects'].includes(status) ? status : '';
  discordAuthState.status = next;
  discordAuthState.page = 1;
  const sel = $('#daUserStatusFilter');
  if (sel) sel.value = next;
  renderDiscordUsersSummary();
  loadDiscordAuthUsers();
}

function syncDiscordSortDirButton() {
  const btn = $('#btnDaUserSortDir');
  if (!btn) return;
  const isAsc = discordAuthState.sortDir === 'asc';
  btn.textContent = isAsc ? '↑ 升序' : '↓ 降序';
  if (typeof btn.setAttribute === 'function') {
    btn.setAttribute('aria-label', isAsc ? '当前升序，点击切换为降序' : '当前降序，点击切换为升序');
  }
}

function onDiscordUserSortByChange(val) {
  const next = DISCORD_USER_SORT_FIELDS.has(val) ? val : 'default';
  discordAuthState.sortBy = next;
  discordAuthState.page = 1;
  const sel = $('#daUserSortBy');
  if (sel) sel.value = next;
  loadDiscordAuthUsers();
}

function toggleDiscordUserSortDir() {
  discordAuthState.sortDir = discordAuthState.sortDir === 'asc' ? 'desc' : 'asc';
  discordAuthState.page = 1;
  syncDiscordSortDirButton();
  loadDiscordAuthUsers();
}

function openDiscordApplyPassTTLModal() {
  if (!API.discordAuth || typeof API.discordAuth.applyPassTTL !== 'function') return;
  const input = $('#daPassTtlDays');
  const raw = input ? String(input.value ?? '').trim() : '';
  if (!raw || !/^\d+$/.test(raw)) {
    toast('代理密码有效期必须是 0 到 3650 之间的整数', 'err');
    return;
  }
  const days = Number(raw);
  if (!Number.isFinite(days) || days < 0 || days > 3650) {
    toast('代理密码有效期须在 0 到 3650 天之间', 'err');
    return;
  }
  discordAuthState.applyPassTTLDays = days;
  const label = days === 0 ? '永久有效（0 天）' : `${days} 天`;
  const msg = days === 0
    ? '将把代理密码有效期保存为「永久有效（0 天）」，并立即清除所有现有正常及已过期用户的过期限制（原已过期用户的代理密码将立刻恢复可用）。已吊销、已拉黑与未通过用户不受影响。'
    : `将把代理密码有效期保存为「${days} 天」，并立即按每位用户上次验证/续期时间重算所有现有正常及已过期用户的到期时间。若缩短了有效期，超出 ${days} 天未重验的用户将立刻变为已过期并需重新验证续期（续期后原代理密码可继续生效）。已吊销、已拉黑与未通过用户不受影响。`;

  const dlg = $('#daApplyTTLModal');
  if (dlg) {
    const descEl = $('#daApplyTTLDesc');
    const targetEl = $('#daApplyTTLTarget');
    if (targetEl) targetEl.textContent = label;
    if (descEl) descEl.textContent = msg;
    if (typeof dlg.showModal === 'function') {
      if (!dlg.open) dlg.showModal();
    } else if (dlg.classList) {
      dlg.classList.remove('hidden');
    }
    return;
  }

  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '代理密码有效期即刻生效',
      message: msg,
      confirmText: '确认保存并即刻生效',
    }, () => executeDiscordApplyPassTTL(days));
    return;
  }
  return executeDiscordApplyPassTTL(days);
}

function closeDiscordApplyPassTTLModal() {
  const dlg = $('#daApplyTTLModal');
  if (dlg) {
    if (typeof dlg.close === 'function' && dlg.open) dlg.close();
    else if (dlg.classList) dlg.classList.add('hidden');
  }
  discordAuthState.applyPassTTLDays = null;
}

async function executeDiscordApplyPassTTL(days) {
  if (!API.discordAuth || typeof API.discordAuth.applyPassTTL !== 'function') return false;
  const submitBtn = $('#daApplyTTLSubmitBtn');
  const triggerBtn = $('#btnDaApplyPassTTL');
  if (submitBtn) submitBtn.disabled = true;
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    const res = await API.discordAuth.applyPassTTL(days);
    const savedDays = Number.isFinite(Number(res && res.pass_ttl_days)) ? Number(res.pass_ttl_days) : days;
    if (!curPublicSettings.public_service || typeof curPublicSettings.public_service !== 'object') {
      curPublicSettings.public_service = {};
    }
    if (!curPublicSettings.public_service.discord_auth || typeof curPublicSettings.public_service.discord_auth !== 'object') {
      curPublicSettings.public_service.discord_auth = {};
    }
    curPublicSettings.public_service.discord_auth.pass_ttl_days = savedDays;
    const input = $('#daPassTtlDays');
    if (input) input.value = String(savedDays);
    closeDiscordApplyPassTTLModal();
    const label = savedDays === 0 ? '永久有效' : `${savedDays} 天`;
    const updated = Number(res && res.updated) || 0;
    const active = Number(res && res.active) || 0;
    const expired = Number(res && res.expired) || 0;
    toast(`代理密码有效期已设为 ${label} 并即刻生效：共更新 ${updated} 位用户（有效 ${active}、已过期 ${expired}）`, 'ok');
    refreshDiscordAuthPanels();
    return true;
  } catch (e) {
    toast('应用代理密码有效期失败: ' + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    if (submitBtn) submitBtn.disabled = false;
    if (triggerBtn) triggerBtn.disabled = false;
  }
}

async function submitDiscordApplyPassTTLModal() {
  const days = discordAuthState.applyPassTTLDays;
  if (days === null || days === undefined) {
    closeDiscordApplyPassTTLModal();
    return false;
  }
  return executeDiscordApplyPassTTL(days);
}

function onDiscordUserSearchInput(val) {
  discordAuthState.q = String(val || '').trim();
  discordAuthState.page = 1;
  if (typeof clearTimeout === 'function' && discordAuthState.searchTimer) {
    clearTimeout(discordAuthState.searchTimer);
    discordAuthState.searchTimer = null;
  }
  if (typeof setTimeout === 'function') {
    discordAuthState.searchTimer = setTimeout(() => {
      discordAuthState.searchTimer = null;
      loadDiscordAuthUsers();
    }, 280);
  } else {
    loadDiscordAuthUsers();
  }
}

function clearDiscordUserSearch() {
  const input = $('#daUserSearch');
  if (input) input.value = '';
  discordAuthState.q = '';
  discordAuthState.page = 1;
  if (typeof clearTimeout === 'function' && discordAuthState.searchTimer) {
    clearTimeout(discordAuthState.searchTimer);
    discordAuthState.searchTimer = null;
  }
  loadDiscordAuthUsers();
}

function changeDiscordUsersPage(nextPage) {
  const totalPages = Math.max(1, Math.ceil((discordAuthState.total || 0) / (discordAuthState.limit || 20)));
  const clamped = Math.min(Math.max(1, Math.floor(Number(nextPage) || 1)), totalPages);
  if (clamped === discordAuthState.page) return;
  discordAuthState.page = clamped;
  loadDiscordAuthUsers();
}

function onDiscordEventsLimitChange(rawVal) {
  const n = Math.floor(Number(rawVal) || 50);
  discordAuthState.eventsLimit = Math.min(Math.max(10, n), 500);
  loadDiscordAuthEvents();
}

function toggleDiscordUserProjects(uid) {
  const id = String(uid || '');
  if (!id) return;
  if (discordAuthState.expandedUsers.has(id)) discordAuthState.expandedUsers.delete(id);
  else discordAuthState.expandedUsers.add(id);
  renderDiscordUsersTable();
}

function findDiscordUserById(uid) {
  const id = String(uid || '');
  return (discordAuthState.users || []).find(u => String(u.discord_user_id || '') === id) || null;
}

const DISCORD_REFRESH_OUTCOME_LABELS = {
  updated: '已更新',
  demoted: '资格失效已降级',
  recovered_eligible: '符合要求待重登',
  no_token: '缺少可刷新凭据',
  revoked_grant: '授权已撤销',
  failed: '刷新失败',
};

function formatDiscordSingleRefreshToast(label, res) {
  const outcome = String((res && res.outcome) || '').trim();
  const stopped = Number(res && res.stopped_inflight) || 0;
  const stopSuffix = stopped > 0 ? `，并已中止 ${stopped} 个在途请求` : '';
  if (outcome === 'demoted') {
    const denyLabel = DISCORD_DENY_REASON_LABELS[String((res && res.deny_reason) || '').trim()] || '';
    const reasonPart = denyLabel ? `（${denyLabel}）` : '';
    return {
      type: 'ok',
      msg: `「${label}」资格失效${reasonPart}，已降级为未通过${stopSuffix}`,
    };
  }
  if (outcome === 'recovered_eligible') {
    return {
      type: 'ok',
      msg: `「${label}」符合社区与身份组要求，已更新资料并等待用户重登验证`,
    };
  }
  if (outcome === 'updated') {
    return {
      type: 'ok',
      msg: `「${label}」${(res && res.message) || '已更新最新资料与社区状态'}`,
    };
  }
  if (outcome === 'no_token') {
    return {
      type: 'err',
      msg: `「${label}」缺少可刷新凭据，需用户重新登录一次`,
    };
  }
  if (outcome === 'revoked_grant') {
    return {
      type: 'err',
      msg: `「${label}」授权已撤销，已清除失效凭据`,
    };
  }
  return {
    type: 'err',
    msg: `刷新「${label}」状态失败: ${(res && res.message) || '未知错误'}`,
  };
}

async function refreshDiscordUser(uid) {
  const id = String(uid || '').trim();
  if (!id || !API.discordAuth || typeof API.discordAuth.refreshUser !== 'function') return false;
  if (discordAuthState.refreshingUsers.has(id)) return false;

  const u = findDiscordUserById(id);
  const label = u ? (u.display_name || u.username || id) : id;
  discordAuthState.refreshingUsers.add(id);
  renderDiscordUsersTable();

  try {
    const res = await API.discordAuth.refreshUser(id);
    if (res && res.user && typeof res.user === 'object') {
      const idx = (discordAuthState.users || []).findIndex(item => String(item.discord_user_id || '') === id);
      if (idx >= 0) discordAuthState.users[idx] = res.user;
    }
    const notice = formatDiscordSingleRefreshToast(label, res);
    toast(notice.msg, notice.type);
    refreshDiscordAuthPanels();
    return true;
  } catch (e) {
    toast(`刷新「${label}」状态失败: ` + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    discordAuthState.refreshingUsers.delete(id);
    renderDiscordUsersTable();
  }
}

function updateDiscordRefreshAllProgressUI(visible, text, pct, detail) {
  const box = $('#daRefreshAllProgress');
  const textEl = $('#daRefreshAllText');
  const fillEl = $('#daRefreshAllFill');
  const detailEl = $('#daRefreshAllDetail');
  if (box && box.classList) box.classList.toggle('hidden', !visible);
  if (textEl && text !== undefined) textEl.textContent = text;
  if (fillEl && fillEl.style && pct !== undefined) {
    const clamped = Math.max(0, Math.min(100, Number(pct) || 0));
    fillEl.style.width = clamped + '%';
  }
  if (detailEl && detail !== undefined) detailEl.textContent = detail;
}

function dismissDiscordRefreshAllAlert() {
  const box = $('#daRefreshAllRateLimitAlert');
  const txt = $('#daRefreshAllRateLimitText');
  if (txt) txt.textContent = '';
  if (box && box.classList) box.classList.add('hidden');
}

function showDiscordRefreshAllRateLimitAlert(msg) {
  const box = $('#daRefreshAllRateLimitAlert');
  const txt = $('#daRefreshAllRateLimitText');
  if (txt) txt.textContent = String(msg || '');
  if (box && box.classList) box.classList.remove('hidden');
}

function formatDiscordDurationEstimate(totalSeconds) {
  const sec = Math.max(0, Math.ceil(Number(totalSeconds) || 0));
  if (sec < 60) return `约 ${sec} 秒`;
  const mins = Math.floor(sec / 60);
  const rem = sec % 60;
  return rem > 0 ? `约 ${mins} 分 ${rem} 秒` : `约 ${mins} 分钟`;
}

function updateDiscordRefreshAllEstimate() {
  const s = discordAuthState.summary || {};
  const totalUsers = Number(s.total) || 0;
  const tokenUsers = Number(s.has_token_count) || 0;
  const totalEl = $('#daRefreshAllTotalCount');
  const tokenEl = $('#daRefreshAllTokenCount');
  const inputEl = $('#daRefreshAllIntervalSec');
  const estEl = $('#daRefreshAllEstimate');
  const errEl = $('#daRefreshAllError');
  const submitBtn = $('#daRefreshAllSubmitBtn');

  if (totalEl) totalEl.textContent = String(totalUsers);
  if (tokenEl) tokenEl.textContent = String(tokenUsers);

  const raw = inputEl ? String(inputEl.value ?? '').trim() : String((discordAuthState.defaultRefreshIntervalMs || 2000) / 1000);
  const sec = Number(raw);
  const valid = raw !== '' && Number.isFinite(sec) && sec >= 0.5 && sec <= 30;
  if (!valid) {
    if (errEl) errEl.textContent = '查询间隔须在 0.5 到 30 秒之间';
    if (estEl) estEl.textContent = '预计总耗时：请输入有效间隔（0.5–30 秒）';
    if (submitBtn) submitBtn.disabled = true;
    return null;
  }

  if (errEl) errEl.textContent = '';
  if (submitBtn) submitBtn.disabled = false;
  if (estEl) {
    if (tokenUsers <= 0) {
      estEl.textContent = '预计总耗时：约 0 秒（当前无持有可刷新凭据的用户，将直接跳过 Discord API 请求）';
    } else {
      const estSec = tokenUsers * (sec + 0.6);
      estEl.textContent = `预计总耗时：${formatDiscordDurationEstimate(estSec)}（按 ${tokenUsers} 位持凭据用户 × (${sec}s 间隔 + 0.6s 请求耗时) 估算）`;
    }
  }
  return sec;
}

function openDiscordRefreshAllModal() {
  if (!API.discordAuth || typeof API.discordAuth.refreshAll !== 'function') return;
  if (discordAuthState.refreshAllRunning) return;
  const defaultSec = Math.max(0.5, Math.min(30, (Number(discordAuthState.defaultRefreshIntervalMs) || 2000) / 1000));
  const inputEl = $('#daRefreshAllIntervalSec');
  if (inputEl) inputEl.value = String(defaultSec);
  updateDiscordRefreshAllEstimate();

  const dlg = $('#daRefreshAllModal');
  if (dlg) {
    if (typeof dlg.showModal === 'function') {
      if (!dlg.open) dlg.showModal();
    } else if (dlg.classList) {
      dlg.classList.remove('hidden');
    }
    return;
  }
  return refreshAllDiscordUsers(Math.round(defaultSec * 1000));
}

function closeDiscordRefreshAllModal() {
  const dlg = $('#daRefreshAllModal');
  if (!dlg) return;
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else if (dlg.classList) {
    dlg.classList.add('hidden');
  }
}

function submitDiscordRefreshAllModal() {
  const sec = updateDiscordRefreshAllEstimate();
  if (sec === null) return false;
  closeDiscordRefreshAllModal();
  return refreshAllDiscordUsers(Math.round(sec * 1000));
}

function formatDiscordRefreshAllSummaryToast(summary) {
  const s = summary && typeof summary === 'object' ? summary : {};
  const total = Number(s.total) || 0;
  const processed = Number(s.processed) || 0;
  if (total === 0) return '暂无需要刷新的 Discord 用户';
  const parts = [];
  if (Number(s.updated) > 0) parts.push(`已更新 ${Number(s.updated)}`);
  if (Number(s.demoted) > 0) {
    const stopped = Number(s.stopped_inflight) || 0;
    parts.push(`降级 ${Number(s.demoted)}${stopped > 0 ? `（中止 ${stopped} 个在途请求）` : ''}`);
  }
  if (Number(s.recovered_eligible) > 0) parts.push(`符合要求待重登 ${Number(s.recovered_eligible)}`);
  if (Number(s.no_token) > 0) parts.push(`无凭据 ${Number(s.no_token)}`);
  if (Number(s.revoked_grant) > 0) parts.push(`授权已撤销 ${Number(s.revoked_grant)}`);
  if (Number(s.failed) > 0) parts.push(`失败 ${Number(s.failed)}`);
  let prefix = `全员状态刷新完成（共 ${total} 人）`;
  if (s.aborted_rate_limit) {
    prefix = `触发 Discord 限流保护，已自动中止全员刷新（已处理 ${processed} / ${total}）`;
  } else if (s.cancelled) {
    prefix = `已取消全员刷新（已处理 ${processed} / ${total}）`;
  }
  return parts.length ? `${prefix}：${parts.join('，')}` : prefix;
}

function cancelRefreshAllDiscordUsers() {
  if (discordAuthState.refreshAllAbort) {
    try { discordAuthState.refreshAllAbort.abort(); } catch (_) {}
  }
}

async function refreshAllDiscordUsers(intervalMs) {
  if (!API.discordAuth || typeof API.discordAuth.refreshAll !== 'function') return false;
  if (discordAuthState.refreshAllRunning) return false;

  discordAuthState.refreshAllRunning = true;
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  discordAuthState.refreshAllAbort = controller;
  dismissDiscordRefreshAllAlert();

  const btn = $('#btnDaRefreshAll');
  const oldText = btn ? btn.textContent : '';
  if (btn) {
    btn.disabled = true;
    btn.textContent = '刷新中…';
  }
  updateDiscordRefreshAllProgressUI(true, '正在发起全员状态刷新…', 0, '');

  let finalSummary = null;
  try {
    const doneRes = await API.discordAuth.refreshAll((ev) => {
      if (!ev || typeof ev !== 'object') return;
      if (ev.type === 'progress') {
        const done = Number(ev.done) || 0;
        const total = Number(ev.total) || 0;
        const pct = total > 0 ? Math.round((done * 100) / total) : 0;
        const who = String(ev.username || ev.discord_user_id || '');
        const outcomeLabel = DISCORD_REFRESH_OUTCOME_LABELS[String(ev.outcome || '')] || String(ev.outcome || '');
        const detail = who ? `最近处理：${who}${outcomeLabel ? ' · ' + outcomeLabel : ''}` : '';
        updateDiscordRefreshAllProgressUI(true, `正在刷新 ${done} / ${total}…`, pct, detail);
      } else if (ev.type === 'done' && ev.summary) {
        finalSummary = ev.summary;
        updateDiscordRefreshAllProgressUI(true, '全员刷新完成，正在更新列表…', 100, '');
      }
    }, controller ? controller.signal : undefined, intervalMs);
    if (!finalSummary && doneRes && doneRes.summary) {
      finalSummary = doneRes.summary;
    }
    const toastMsg = finalSummary
      ? formatDiscordRefreshAllSummaryToast(finalSummary)
      : '全员状态刷新已完成';
    const isRateLimitAbort = !!(finalSummary && finalSummary.aborted_rate_limit);
    if (isRateLimitAbort) {
      showDiscordRefreshAllRateLimitAlert(`${toastMsg}。建议调大查询间隔或稍后重试，避免触发 Discord 持续限流。`);
    }
    const isErrToast = isRateLimitAbort || (finalSummary && Number(finalSummary.failed) > 0 && Number(finalSummary.updated) === 0 && Number(finalSummary.demoted) === 0);
    toast(toastMsg, isErrToast ? 'err' : 'ok');
    return true;
  } catch (e) {
    if (e && e.name === 'AbortError') {
      toast('已取消全员状态刷新', 'ok');
      return false;
    }
    toast('全员状态刷新失败: ' + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    if (discordAuthState.refreshAllAbort === controller) {
      discordAuthState.refreshAllAbort = null;
    }
    discordAuthState.refreshAllRunning = false;
    if (btn) {
      btn.disabled = false;
      btn.textContent = oldText || '刷新全部状态';
    }
    updateDiscordRefreshAllProgressUI(false, '', 0, '');
    refreshDiscordAuthPanels();
  }
}

function revokeDiscordUser(uid) {
  if (!uid || !API.discordAuth || typeof API.discordAuth.revokeUser !== 'function') return;
  const u = findDiscordUserById(uid);
  const label = u ? (u.display_name || u.username || uid) : uid;
  const doRevoke = async () => {
    try {
      const res = await API.discordAuth.revokeUser(uid);
      const stoppedCnt = Number(res && res.stopped_inflight) || 0;
      const stopSuffix = stoppedCnt > 0 ? `，并已中止 ${stoppedCnt} 个在途请求` : '';
      toast(`已要求「${label}」重验并作废其旧代理密码${stopSuffix}`, 'ok');
      refreshDiscordAuthPanels();
    } catch (e) {
      toast('要求重验失败: ' + ((e && e.message) || '未知错误'), 'err');
    }
  };
  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '要求重验',
      message: `确认作废「${label}」（${uid}）的当前代理密码、立即中止其全部在途请求，并要求其重新验证 Discord 身份吗？`,
      confirmText: '确认要求重验',
      danger: true,
    }, doRevoke);
    return;
  }
  return doRevoke();
}

function unbanDiscordUser(uid) {
  if (!uid || !API.discordAuth || typeof API.discordAuth.banUser !== 'function') return;
  const u = findDiscordUserById(uid);
  const label = u ? (u.display_name || u.username || uid) : uid;
  const doUnban = async () => {
    try {
      await API.discordAuth.banUser(uid, false);
      toast(`已解除「${label}」拉黑，状态已置为待重验`, 'ok');
      refreshDiscordAuthPanels();
    } catch (e) {
      toast('解除拉黑失败: ' + ((e && e.message) || '未知错误'), 'err');
    }
  };
  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '解除拉黑',
      message: `确认解除「${label}」（${uid}）的拉黑状态吗？解封后其状态将置为「已吊销」，需重新完成 Discord 验证才可恢复使用。`,
      confirmText: '确认解封',
      danger: false,
    }, doUnban);
    return;
  }
  return doUnban();
}

function resetDiscordUserProjects(uid) {
  if (!uid || !API.discordAuth || typeof API.discordAuth.resetProjects !== 'function') return;
  const u = findDiscordUserById(uid);
  const label = u ? (u.display_name || u.username || uid) : uid;
  const doReset = async () => {
    try {
      await API.discordAuth.resetProjects(uid);
      discordAuthState.expandedUsers.delete(String(uid));
      toast(`已清空「${label}」的关联项目计数`, 'ok');
      refreshDiscordAuthPanels();
    } catch (e) {
      toast('清空项目计数失败: ' + ((e && e.message) || '未知错误'), 'err');
    }
  };
  if (typeof showConfirm === 'function') {
    showConfirm({
      title: '清空项目计数',
      message: `确认清空「${label}」（${uid}）已记录的关联项目列表与计数吗？后续请求会按新项目重新计数。`,
      confirmText: '确认清空',
      danger: true,
    }, doReset);
    return;
  }
  return doReset();
}

function openDiscordUserModal(mode, uid) {
  const u = findDiscordUserById(uid);
  const label = u ? (u.display_name || u.username || uid) : uid;
  discordAuthState.modalMode = mode;
  discordAuthState.modalUserId = String(uid || '');

  const dlg = $('#daUserModal');
  const titleEl = $('#daUserModalTitle');
  const descEl = $('#daUserModalDesc');
  const metaEl = $('#daUserModalMeta');
  const inputLabel = $('#daModalNoteLabel');
  const inputEl = $('#daModalNoteInput');
  const okBtn = $('#daModalSubmitBtn');

  if (titleEl) titleEl.textContent = mode === 'ban' ? '拉黑 Discord 用户' : '编辑用户备注';
  if (descEl) {
    descEl.textContent = mode === 'ban'
      ? '拉黑后将立即作废该用户全部通行证，并禁止其再次通过 Discord 验证。'
      : '备注仅后台管理员可见，支持在用户列表搜索框中按备注检索。';
  }
  if (metaEl) {
    metaEl.innerHTML = `<strong>${esc(label)}</strong> <span class="desc font-mono">(${esc(uid)})</span>`;
  }
  if (inputLabel) inputLabel.textContent = mode === 'ban' ? '拉黑原因 / 备注（选填，留空则保留原备注）' : '管理员备注';
  if (inputEl) {
    inputEl.value = mode === 'ban' ? '' : ((u && u.note) ? String(u.note) : '');
    inputEl.placeholder = mode === 'ban'
      ? (u && u.note ? `留空保留当前备注：${String(u.note)}` : '选填拉黑原因…')
      : '输入备注说明…';
  }
  if (okBtn) {
    okBtn.textContent = mode === 'ban' ? '确认拉黑' : '保存备注';
    if (okBtn.classList) okBtn.classList.toggle('danger', mode === 'ban');
  }

  if (dlg) {
    if (typeof dlg.showModal === 'function') {
      if (!dlg.open) dlg.showModal();
    } else if (dlg.classList) {
      dlg.classList.remove('hidden');
    }
  }
}

function openDiscordNoteDialog(uid) {
  openDiscordUserModal('note', uid);
}

function openDiscordBanDialog(uid) {
  openDiscordUserModal('ban', uid);
}

function closeDiscordUserModal() {
  const dlg = $('#daUserModal');
  discordAuthState.modalMode = '';
  discordAuthState.modalUserId = '';
  if (!dlg) return;
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else if (dlg.classList) {
    dlg.classList.add('hidden');
  }
}

async function submitDiscordUserModal() {
  const mode = discordAuthState.modalMode;
  const uid = discordAuthState.modalUserId;
  if (!mode || !uid) return false;
  const inputEl = $('#daModalNoteInput');
  const note = inputEl ? String(inputEl.value || '').trim() : '';
  const okBtn = $('#daModalSubmitBtn');
  if (okBtn) okBtn.disabled = true;
  try {
    if (mode === 'ban') {
      if (!API.discordAuth || typeof API.discordAuth.banUser !== 'function') return false;
      const res = await API.discordAuth.banUser(uid, true, note !== '' ? note : undefined);
      const stoppedCnt = Number(res && res.stopped_inflight) || 0;
      const stopSuffix = stoppedCnt > 0 ? `，并已中止 ${stoppedCnt} 个在途请求` : '';
      toast(`已拉黑该用户并作废其全部代理密码${stopSuffix}`, 'ok');
    } else {
      if (!API.discordAuth || typeof API.discordAuth.setNote !== 'function') return false;
      await API.discordAuth.setNote(uid, note);
      toast('用户备注已保存', 'ok');
    }
    closeDiscordUserModal();
    refreshDiscordAuthPanels();
    return true;
  } catch (e) {
    toast((mode === 'ban' ? '拉黑失败: ' : '保存备注失败: ') + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    if (okBtn) okBtn.disabled = false;
  }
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
  const daEl = $('#daEnabled');
  const masterOn = !!(masterEl && masterEl.checked);
  const statusOn = !!(statusEl && statusEl.checked);
  const credOn = !!(credEl && credEl.checked);
  const daOn = !!(daEl && daEl.checked);

  const badge = $('#pubMasterBadge');
  if (badge) {
    badge.dataset.mode = masterOn ? 'arena' : 'standby';
    badge.textContent = masterOn ? '公共服务已开启' : '公共服务已关闭';
  }
  const offTip = $('#pubMasterOffTip');
  if (offTip && offTip.classList) offTip.classList.toggle('hidden', masterOn);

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

  const daBadge = $('#daStatusBadge');
  if (daBadge) {
    if (masterOn && daOn) {
      daBadge.dataset.mode = 'arena';
      daBadge.textContent = '验证已开启';
    } else if (!masterOn && daOn) {
      daBadge.dataset.mode = 'dual';
      daBadge.textContent = '待公共服务开启后生效';
    } else {
      daBadge.dataset.mode = 'standby';
      daBadge.textContent = '验证已关闭';
    }
  }
  const daNotice = $('#daDisabledNotice');
  if (daNotice) {
    if (!masterOn) {
      if (daNotice.classList) daNotice.classList.remove('hidden');
      daNotice.textContent = '公共服务总开关当前已关闭，Discord 身份验证暂不对外生效；你仍可在此预先编辑并保存全部配置。';
    } else if (!daOn) {
      if (daNotice.classList) daNotice.classList.remove('hidden');
      daNotice.textContent = 'Discord 身份验证当前已关闭，所有已填写配置均会被安全保留，可预先编辑保存，开启上方开关后即可生效。';
    } else if (daNotice.classList) {
      daNotice.classList.add('hidden');
    }
  }
  const daCfgCard = $('#daConfigCard');
  if (daCfgCard && daCfgCard.classList) {
    daCfgCard.classList.toggle('is-dimmed', !masterOn || !daOn);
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
      <button type="button" class="btn ghost ov-tab models-tab" data-pubtab="auth" role="tab" aria-selected="false" onclick="switchPublicTab('auth')">身份验证（Discord）</button>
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
                <option value="continue">继续（从上次尝试的下一个开始顺序轮询）</option>
              </select>
              <div class="desc">默认顺序。「继续」模式按凭据组接续上次最后尝试项目的下一个继续轮询。</div>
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
            <div class="field bool">
              <div class="min-w-0">
                <label for="pubStatusSuccessRateIncludeCanceled">状态页成功率计入已取消请求（499）</label>
                <div class="desc mt-4px">默认开启。开启后 /status 显示「成功率（含取消）」，关闭后显示「成功率（不含取消）」并从分母剔除 499 取消请求；未发往上游的「请求非法」均不计入成功率分母。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="pubStatusSuccessRateIncludeCanceled" checked><span class="track"></span></label>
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

      <div id="publicTabAuth" class="models-tab-panel hidden" role="tabpanel" aria-label="身份验证（Discord）">
        <div class="card glass arena-hero-card">
          <div class="field bool m-0">
            <div class="min-w-0">
              <div class="toolbar m-0 gap-8 align-center flex-wrap">
                <label for="daEnabled" class="m-0 pub-master-title">启用 Discord 社区身份验证</label>
                <span class="mode-pill" id="daStatusBadge" data-mode="standby">验证已关闭</span>
                <span class="da-epoch-badge" id="daPassEpochBadge">全站批次 #1</span>
              </div>
              <div class="desc mt-10">开启后，用户须先完成 Discord OAuth2 社区身份校验，方可在 /credentials 获取公钥并生成受保护的 vxe1. 代理密码。</div>
            </div>
            <label class="toggle">
              <input type="checkbox" id="daEnabled">
              <span class="track"></span>
            </label>
          </div>
          <div id="daDisabledNotice" class="da-status-banner hidden"></div>
          <div class="divider"></div>
          <div class="da-ops-bar" data-no-dirty="1">
            <div class="desc">运维工具：检查当前已保存配置与 Discord API 连通性，或一键使全员旧代理密码失效。</div>
            <div class="inline-controls-tight">
              <button type="button" class="btn ghost btn-compact" id="btnDaCheck" onclick="runDiscordAuthCheck()">配置与连通性自检</button>
              <button type="button" class="btn danger btn-compact" id="btnDaRevokeAll" onclick="revokeAllDiscordPasses()">全员代理密码失效</button>
            </div>
          </div>
          <div id="daCheckResult" class="da-check-result hidden" data-no-dirty="1" role="status" aria-live="polite"></div>
        </div>

        <div class="card glass mt-18">
          <details class="da-details">
            <summary class="da-details-summary">配置指引：如何创建 Discord OAuth2 应用并获取服务器 / 身份组 ID（无需拉 Bot）</summary>
            <ol class="da-guide-steps">
              <li>前往 Discord Developer Portal（<code>https://discord.com/developers/applications</code>），点击 <strong>New Application</strong> 创建一个应用。</li>
              <li>进入左侧 <strong>OAuth2</strong> 页面，复制 <strong>Client ID</strong>；点击 <strong>Reset Secret</strong> 生成并复制 <strong>Client Secret</strong>（仅展示一次），分别填入下方表单。</li>
              <li>在 OAuth2 页面的 <strong>Redirects</strong> 栏点击 <strong>Add Redirect</strong>，粘贴下方展示的「当前生效回调地址（只读预览）」，保存更改。</li>
              <li>在 Discord 客户端打开「用户设置 -&gt; 高级 -&gt; 开发者模式」，右键目标服务器点击「复制服务器 ID」，右键允许的身份组点击「复制身份组 ID」（17–20 位纯数字）。</li>
              <li>点击左下角「保存更改」后，建议先点击上方「配置与连通性自检」，确认全部通过后再开启总开关。</li>
            </ol>
            <div class="da-guide-note">本功能仅使用纯 OAuth2 用户授权（<code>identify</code> 与 <code>guilds.members.read</code>），完全无需创建或邀请 Bot 加入你的 Discord 服务器。</div>
          </details>
        </div>

        <div class="card glass da-config-card mt-18" id="daConfigCard">
          <div class="settings-section-title">OAuth2 应用凭据与回调</div>
          <div class="grid grid-2">
            <div class="field m-0">
              <label for="daClientId">Client ID</label>
              <input id="daClientId" type="text" class="font-mono" inputmode="numeric" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="例如 123456789012345678">
              <div class="desc">Discord Application 的 17–20 位数字 ID。</div>
            </div>
            <div class="field m-0">
              <label for="daClientSecret">Client Secret</label>
              <div class="da-secret-wrap">
                <input id="daClientSecret" type="password" class="font-mono" autocomplete="new-password" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="留空表示保持已保存的原值" oninput="onDiscordSecretInput()">
                <button type="button" class="btn ghost btn-compact nowrap" id="btnDaSecretEye" aria-pressed="false" onclick="toggleDiscordSecretVisibility()">显示</button>
              </div>
              <div class="da-secret-meta">
                <span class="desc" id="daSecretStatusText">尚未配置 Client Secret</span>
                <label class="models-inline-check hidden" id="daClearSecretWrap" for="daClearClientSecret">
                  <input type="checkbox" id="daClearClientSecret" onchange="onDiscordClearSecretToggle()">
                  <span>清空已保存 Secret</span>
                </label>
              </div>
            </div>
            <div class="field m-0">
              <label for="daRedirectUrl">自定义回调地址 Redirect URL（选填）</label>
              <input id="daRedirectUrl" type="url" class="font-mono" autocomplete="off" spellcheck="false" placeholder="留空将自动按默认服务地址或当前域名推导">
              <div class="desc">须与 Discord Developer Portal 中配置的重定向地址完全一致（推荐 HTTPS）。</div>
            </div>
            <div class="field m-0">
              <label for="daOutboundMode">Discord API 出站方式</label>
              <select id="daOutboundMode">
                <option value="direct">直连</option>
                <option value="proxy">走代理池</option>
              </select>
              <div class="desc">调用 Discord OAuth2 接口时的出站链路，默认直连。</div>
            </div>
          </div>

          <div class="field m-0 mt-14px">
            <label for="daEffectiveRedirectUrl">当前生效回调地址（只读预览，复制到 Discord Developer Portal）</label>
            <div class="pubkey-row">
              <input id="daEffectiveRedirectUrl" type="text" class="font-mono" readonly placeholder="自动推导 /auth/discord/callback">
              <button type="button" class="btn ghost btn-compact" id="btnCopyDaRedirect" onclick="copyDiscordRedirectUrl(this)">复制回调地址</button>
            </div>
          </div>

          <div class="settings-section-title">服务器与身份组门禁</div>
          <div class="grid grid-2">
            <div class="field m-0">
              <label for="daGuildId">目标服务器 ID（Guild ID）</label>
              <input id="daGuildId" type="text" class="font-mono" inputmode="numeric" autocomplete="off" spellcheck="false" placeholder="留空则不限制特定服务器">
              <div class="desc">填写 17–20 位服务器 ID 后，用户须已加入该服务器。</div>
            </div>
            <div class="field m-0">
              <label for="daRoleMatchMode">身份组匹配方式</label>
              <select id="daRoleMatchMode">
                <option value="any">任意满足（拥有下方任一身份组即可）</option>
                <option value="all">全部满足（须同时拥有全部指定身份组）</option>
              </select>
              <div class="desc">仅在配置了允许的身份组列表时生效。</div>
            </div>
            <div class="field m-0">
              <label for="daAllowedRoleIds">允许的身份组 ID 列表</label>
              <textarea id="daAllowedRoleIds" rows="3" class="font-mono resize-v" spellcheck="false" placeholder="每行一个或用英文逗号分隔，如：&#10;123456789012345678"></textarea>
              <div class="desc">仅限 17–20 位纯数字 Snowflake；留空表示只要在目标服务器内即可通过。</div>
            </div>
            <div class="field m-0">
              <label for="daAllowUserIds">特例放行用户白名单（Allow User IDs）</label>
              <textarea id="daAllowUserIds" rows="3" class="font-mono resize-v" spellcheck="false" placeholder="每行一个或用英文逗号分隔 17–20 位 Discord 用户 ID"></textarea>
              <div class="desc">白名单用户即使不在目标服务器或无指定身份组也可直接放行（仍受拉黑状态约束）。</div>
            </div>
          </div>

          <div class="settings-section-title">适用范围、有效期与风控限额</div>
          <div class="toggle-stack mb-18">
            <div class="field bool">
              <div class="min-w-0">
                <label for="daRequireOnStatusPage">公开状态页（/status）同样启用 Discord 门禁</label>
                <div class="desc mt-4px">开启后，未通过 Discord 验证的用户访问 /status 时将看到验证门禁卡片，/status/data 与 /status/personal 返回 401。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="daRequireOnStatusPage"><span class="track"></span></label>
            </div>
            <div class="field bool">
              <div class="min-w-0">
                <label for="daRequireOnNicknameBinding">项目昵称绑定（POST /credentials）同样校验 Discord 身份</label>
                <div class="desc mt-4px">默认开启，绑定或修改项目展示昵称时叠加验证 Discord 身份并记录归属用户 ID。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="daRequireOnNicknameBinding" checked><span class="track"></span></label>
            </div>
            <div class="field bool">
              <div class="min-w-0">
                <label for="daShowHeaderWhenUnauthenticated">未登录时显示页面顶部栏</label>
                <div class="desc mt-4px">关闭后，未完成 Discord 验证的用户访问状态页或凭据页时不显示顶部导航与公告栏，仅居中显示登录验证卡片；若状态页同时开启验证，未登录访问 /credentials 会自动跳转至 /status 并在登录后返回原页面。</div>
              </div>
              <label class="toggle"><input type="checkbox" id="daShowHeaderWhenUnauthenticated" checked><span class="track"></span></label>
            </div>
          </div>

          <div class="grid grid-2">
            <div class="field m-0">
              <label for="daPassTtlDays">代理密码有效期（天）</label>
              <div class="da-ttl-wrap">
                <input id="daPassTtlDays" type="number" min="0" max="3650" step="1" value="30">
                <button type="button" class="btn ghost btn-compact nowrap" id="btnDaApplyPassTTL" onclick="openDiscordApplyPassTTLModal()">即刻生效</button>
              </div>
              <div class="desc">默认 30 天，填 0 表示永久有效（上限 3650 天）。仅保存设置时只影响新验证/续期的代理密码；点击「即刻生效」会保存并按各用户上次验证时间立即重算现有用户到期时间。</div>
            </div>
            <div class="field m-0">
              <label for="daSessionTtlDays">浏览器登录会话有效期（天）</label>
              <input id="daSessionTtlDays" type="number" min="1" max="365" step="1" value="7">
              <div class="desc">默认 7 天（范围 1–365 天）。</div>
            </div>
            <div class="field m-0">
              <label for="daMaxConcurrent">单用户最大在途并发数</label>
              <input id="daMaxConcurrent" type="number" min="0" step="1" value="0">
              <div class="desc">超过上限返回 429，0 表示不限制。</div>
            </div>
            <div class="field m-0">
              <label for="daMaxProjects">单用户最大关联项目数</label>
              <input id="daMaxProjects" type="number" min="0" step="1" value="0">
              <div class="desc">防止多人共享同一通行证；超过上限返回 403，0 表示不限制。</div>
            </div>
          </div>

          <div class="field m-0 mt-14px">
            <label for="daCustomNotice">门禁页自定义说明文字（选填）</label>
            <textarea id="daCustomNotice" rows="3" class="resize-v" placeholder="例如：仅限社区正式成员使用，请先加入 Discord 服务器并领取对应身份组后再登录验证。"></textarea>
            <div class="desc">展示在 /credentials 与 /status 身份验证门禁卡片中，留空使用默认引导说明。</div>
          </div>
        </div>

        <div class="card glass mt-18" data-no-dirty="1">
          <div class="toolbar m-0 mb-12 flex-wrap gap-8 align-center">
            <div>
              <h3 class="section-subtitle m-0">用户管理</h3>
              <div class="desc mt-4px">查看所有参与过 Discord 验证的用户（含未通过身份校验的用户）、关联项目与昵称、用量与并发，支持刷新最新状态、要求重验、拉黑解封、备注和清空项目计数。</div>
            </div>
            <div class="inline-controls-tight ml-auto">
              <button type="button" class="btn ghost btn-compact" id="btnDaRefreshAll" onclick="openDiscordRefreshAllModal()">刷新全部状态</button>
              <button type="button" class="btn ghost btn-compact" id="btnDaUsersRefresh" onclick="loadDiscordAuthUsers()">刷新列表</button>
            </div>
          </div>

          <div id="daRefreshAllProgress" class="da-refresh-progress hidden" role="status" aria-live="polite">
            <div class="da-refresh-progress-head">
              <span id="daRefreshAllText" class="da-refresh-progress-text">正在准备全员刷新…</span>
              <button type="button" class="btn ghost btn-xs" id="btnDaRefreshAllCancel" onclick="cancelRefreshAllDiscordUsers()">取消</button>
            </div>
            <div class="progress-track">
              <div id="daRefreshAllFill" class="progress-fill"></div>
            </div>
            <div id="daRefreshAllDetail" class="desc"></div>
          </div>

          <div id="daRefreshAllRateLimitAlert" class="da-status-banner da-alert-err hidden" role="alert" aria-live="assertive">
            <div class="da-refresh-progress-head">
              <span id="daRefreshAllRateLimitText"></span>
              <button type="button" class="btn ghost btn-xs" onclick="dismissDiscordRefreshAllAlert()">关闭提示</button>
            </div>
          </div>

          <div id="daUsersSummary" class="da-summary-pills" role="group" aria-label="按用户状态筛选"></div>

          <search>
            <div class="da-users-filter">
              <div class="da-users-filter-search">
                <label for="daUserSearch" class="sr-only">搜索用户</label>
                <input id="daUserSearch" type="search" placeholder="搜索用户名 / 服务器昵称 / 关联项目昵称 / Discord ID / 备注 / Project ID…" autocomplete="off" spellcheck="false" oninput="onDiscordUserSearchInput(this.value)">
              </div>
              <button type="button" class="btn ghost btn-compact" onclick="clearDiscordUserSearch()">清除</button>
              <div class="filter-item-inline">
                <label for="daUserStatusFilter">状态</label>
                <select id="daUserStatusFilter" onchange="setDiscordUserStatusFilter(this.value)">
                  <option value="">全部</option>
                  <option value="active">正常</option>
                  <option value="revoked">已吊销</option>
                  <option value="denied">未通过</option>
                  <option value="banned">已拉黑</option>
                  <option value="expired">已过期</option>
                  <option value="no_projects">无项目</option>
                </select>
              </div>
              <div class="filter-item-inline da-sort-inline">
                <label for="daUserSortBy">排序</label>
                <select id="daUserSortBy" onchange="onDiscordUserSortByChange(this.value)">
                  <option value="default">默认（最近活跃）</option>
                  <option value="last_seen">最近调用时间</option>
                  <option value="verified_at">最近验证时间</option>
                  <option value="pass_issued_at">代理密码起效时间</option>
                  <option value="expires_at">代理密码到期时间</option>
                  <option value="project_count">关联项目数</option>
                  <option value="requests_24h">24h 请求数</option>
                  <option value="cost_24h">24h 花费</option>
                  <option value="total_requests">累计请求数</option>
                  <option value="total_cost">累计花费</option>
                  <option value="active_concurrent">当前并发</option>
                </select>
                <button type="button" class="btn ghost btn-compact nowrap" id="btnDaUserSortDir" onclick="toggleDiscordUserSortDir()" title="切换升序 / 降序">↓ 降序</button>
              </div>
            </div>
          </search>

          <div id="daUsersTableBox"><p class="desc">切换到本标签页后将自动加载用户列表。</p></div>

          <div class="pagination-bar" id="daUsersPagination">
            <div id="daUsersPaginationInfo" class="desc">共 0 位用户</div>
            <div class="flex-gap-11 align-center">
              <button type="button" class="btn ghost btn-compact" id="btnDaPageFirst" onclick="changeDiscordUsersPage(1)" disabled>首页</button>
              <button type="button" class="btn ghost btn-compact" id="btnDaPagePrev" onclick="changeDiscordUsersPage(discordAuthState.page - 1)" disabled>上一页</button>
              <span id="daUsersPageNum" class="page-num-badge">1 / 1</span>
              <button type="button" class="btn ghost btn-compact" id="btnDaPageNext" onclick="changeDiscordUsersPage(discordAuthState.page + 1)" disabled>下一页</button>
              <button type="button" class="btn ghost btn-compact" id="btnDaPageLast" onclick="changeDiscordUsersPage(Math.max(1, Math.ceil((discordAuthState.total || 0) / (discordAuthState.limit || 20))))" disabled>末页</button>
            </div>
          </div>
        </div>

        <div class="card glass mt-18" data-no-dirty="1">
          <details class="da-details" open>
            <summary class="da-details-summary">近期认证审计日志</summary>
            <div class="toolbar m-0 mt-12 mb-12 flex-wrap gap-8 align-center">
              <span class="desc">记录近期 OAuth2 验证结果、通行证自助重置及后台处置操作。</span>
              <div class="inline-controls-tight ml-auto">
                <div class="filter-item-inline">
                  <label for="daEventsLimit">显示条数</label>
                  <select id="daEventsLimit" onchange="onDiscordEventsLimitChange(this.value)">
                    <option value="20">20 条</option>
                    <option value="50" selected>50 条</option>
                    <option value="100">100 条</option>
                    <option value="200">200 条</option>
                  </select>
                </div>
                <button type="button" class="btn ghost btn-compact" id="btnDaEventsRefresh" onclick="loadDiscordAuthEvents()">刷新日志</button>
              </div>
            </div>
            <div id="daEventsBox"><p class="desc">切换到本标签页后将自动加载近期认证审计日志。</p></div>
          </details>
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

    <dialog id="daUserModal" class="admin-dialog glass" closedby="any" aria-labelledby="daUserModalTitle" data-no-dirty="1">
      <form id="daUserModalForm" onsubmit="event.preventDefault(); submitDiscordUserModal();">
        <h1 id="daUserModalTitle" class="dialog-title">编辑用户备注</h1>
        <p id="daUserModalDesc" class="dialog-desc"></p>
        <div id="daUserModalMeta" class="da-modal-user-meta"></div>
        <div class="field m-0">
          <label for="daModalNoteInput" id="daModalNoteLabel">管理员备注</label>
          <textarea id="daModalNoteInput" rows="3" class="resize-v" maxlength="500" placeholder="输入备注说明…"></textarea>
        </div>
        <div class="dialog-actions">
          <button type="button" class="btn ghost" onclick="closeDiscordUserModal()">取消</button>
          <button type="submit" class="btn" id="daModalSubmitBtn">保存</button>
        </div>
      </form>
    </dialog>

    <dialog id="daApplyTTLModal" class="admin-dialog glass" closedby="any" aria-labelledby="daApplyTTLTitle" data-no-dirty="1">
      <form id="daApplyTTLForm" onsubmit="event.preventDefault(); submitDiscordApplyPassTTLModal();">
        <h1 id="daApplyTTLTitle" class="dialog-title">代理密码有效期即刻生效</h1>
        <div class="da-modal-user-meta">目标有效期：<strong id="daApplyTTLTarget">30 天</strong></div>
        <p id="daApplyTTLDesc" class="dialog-desc"></p>
        <div class="dialog-actions">
          <button type="button" class="btn ghost" onclick="closeDiscordApplyPassTTLModal()">取消</button>
          <button type="submit" class="btn" id="daApplyTTLSubmitBtn">确认保存并即刻生效</button>
        </div>
      </form>
    </dialog>

    <dialog id="daRevokeAllModal" class="admin-dialog glass" closedby="any" aria-labelledby="daRevokeAllTitle" data-no-dirty="1">
      <form id="daRevokeAllForm" onsubmit="event.preventDefault(); submitDiscordRevokeAllModal();">
        <h1 id="daRevokeAllTitle" class="dialog-title">全员代理密码失效</h1>
        <p class="dialog-desc da-revoke-all-warn">高危操作：该操作会立即递增全站代理密码批次（pass_epoch）并中止全部关联用户的在途请求，当前所有用户配置在客户端中的 <code>vxe1.</code> 代理密码将全部立刻失效，所有人均须重新登录 Discord 并重新生成代理密码。</p>
        <label class="da-revoke-all-check" for="daRevokeAllCheck">
          <input type="checkbox" id="daRevokeAllCheck" onchange="onDiscordRevokeAllCheckChange()">
          <span>我已确认此操作会立即使全站所有用户的代理密码失效</span>
        </label>
        <p id="daRevokeAllArmHint" class="desc mt-10"></p>
        <div class="dialog-actions">
          <button type="button" class="btn ghost" onclick="closeDiscordRevokeAllModal()">取消</button>
          <button type="submit" class="btn danger" id="daRevokeAllSubmitBtn" disabled>确认继续（需二次点击）</button>
        </div>
      </form>
    </dialog>

    <dialog id="daRefreshAllModal" class="admin-dialog glass" closedby="any" aria-labelledby="daRefreshAllModalTitle" data-no-dirty="1">
      <form id="daRefreshAllForm" onsubmit="event.preventDefault(); submitDiscordRefreshAllModal();">
        <h1 id="daRefreshAllModalTitle" class="dialog-title">全员刷新 Discord 状态</h1>
        <div class="da-modal-user-meta da-refresh-all-stats">
          <div>当前总用户数：<strong id="daRefreshAllTotalCount">0</strong> 人</div>
          <div>持有可刷新凭据：<strong id="daRefreshAllTokenCount">0</strong> 人（无凭据用户会自动跳过）</div>
        </div>
        <p class="dialog-desc da-revoke-all-warn">限流风险提示：若只需核验个别用户，建议使用列表行内的「刷新状态」按钮，更安全快捷。高频全员刷新可能触发 Discord API 限流（429），甚至影响正常用户登录验证；刷新期间可随时点击取消，遇到连续限流时服务端也会自动中止保护。</p>
        <div class="field m-0 mt-14px">
          <label for="daRefreshAllIntervalSec">用户间查询间隔（秒）</label>
          <input id="daRefreshAllIntervalSec" type="number" min="0.5" max="30" step="0.5" value="2" oninput="updateDiscordRefreshAllEstimate()" onchange="updateDiscordRefreshAllEstimate()">
          <div class="desc">允许 0.5–30 秒（步进 0.5 秒），默认 2 秒。</div>
        </div>
        <div id="daRefreshAllEstimate" class="da-refresh-all-estimate mt-10" role="status" aria-live="polite"></div>
        <div id="daRefreshAllError" class="err m-0 mt-8" role="alert"></div>
        <div class="dialog-actions">
          <button type="button" class="btn ghost" onclick="closeDiscordRefreshAllModal()">取消</button>
          <button type="submit" class="btn" id="daRefreshAllSubmitBtn">确认开始刷新</button>
        </div>
      </form>
    </dialog>
  `;

  const NON_DIRTY_IDS = new Set([
    'colStudioSearch',
    'daUserSearch',
    'daUserStatusFilter',
    'daUserSortBy',
    'daEventsLimit',
    'daModalNoteInput',
    'daRevokeAllCheck',
    'daRefreshAllIntervalSec',
  ]);
  const isNonDirtyEvent = (ev) => {
    const t = ev && ev.target;
    if (!t) return false;
    if (t.id && NON_DIRTY_IDS.has(t.id)) return true;
    if (typeof t.closest === 'function' && t.closest('[data-no-dirty]')) return true;
    return false;
  };

  const formEl = $('#publicServiceForm');
  if (formEl && typeof formEl.addEventListener === 'function') {
    formEl.addEventListener('input', (ev) => {
      if (isNonDirtyEvent(ev)) return;
      if (ev && ev.target && (ev.target.id === 'daRedirectUrl' || ev.target.id === 'pubDefaultServerURL')) {
        discordAuthState.redirectCustomized = true;
        syncDiscordEffectiveRedirectPreview();
      }
      markPublicDirty(true);
    });
    formEl.addEventListener('change', (ev) => {
      if (isNonDirtyEvent(ev)) return;
      if (ev && ev.target && (ev.target.id === 'daRedirectUrl' || ev.target.id === 'pubDefaultServerURL')) {
        discordAuthState.redirectCustomized = true;
        syncDiscordEffectiveRedirectPreview();
      }
      syncPublicControlStates();
      markPublicDirty(true);
    });
  }

  const searchInput = $('#daUserSearch');
  if (searchInput && typeof searchInput.addEventListener === 'function') {
    searchInput.addEventListener('keydown', (e) => {
      if (e && e.key === 'Enter' && !e.isComposing) {
        if (typeof e.preventDefault === 'function') e.preventDefault();
        if (typeof clearTimeout === 'function' && discordAuthState.searchTimer) {
          clearTimeout(discordAuthState.searchTimer);
          discordAuthState.searchTimer = null;
        }
        discordAuthState.q = String(searchInput.value || '').trim();
        discordAuthState.page = 1;
        loadDiscordAuthUsers();
      }
    });
  }

  const authPanel = $('#publicTabAuth');
  if (authPanel && typeof authPanel.addEventListener === 'function') {
    authPanel.addEventListener('click', (e) => {
      const t = e && e.target;
      if (!t || typeof t.closest !== 'function') return;
      const summaryBtn = t.closest('button[data-da-summary-status]');
      if (summaryBtn && summaryBtn.dataset) {
        setDiscordUserStatusFilter(summaryBtn.dataset.daSummaryStatus || '');
        return;
      }
      const actionBtn = t.closest('button[data-da-action]');
      if (!actionBtn || !actionBtn.dataset) return;
      const action = actionBtn.dataset.daAction;
      const uid = actionBtn.dataset.uid || '';
      if (action === 'copy-id') {
        if (typeof copyText === 'function' && uid) copyText(uid, actionBtn);
      } else if (action === 'copy-project') {
        const pid = actionBtn.dataset.projectId || '';
        if (typeof copyText === 'function' && pid) copyText(pid, actionBtn);
      } else if (action === 'trace-project') {
        const pid = actionBtn.dataset.projectId || '';
        if (pid && typeof openIdentityTraceQuery === 'function') {
          openIdentityTraceQuery(pid, 'project_id');
        }
      } else if (action === 'trace-user') {
        const traceQ = actionBtn.dataset.traceQ || uid || '';
        if (traceQ && typeof openIdentityTraceQuery === 'function') {
          openIdentityTraceQuery(traceQ, 'nickname');
        }
      } else if (action === 'copy-redirect-check') {
        const text = actionBtn.dataset.copyText || '';
        if (typeof copyText === 'function' && text) copyText(text, actionBtn);
      } else if (action === 'toggle-projects') {
        toggleDiscordUserProjects(uid);
      } else if (action === 'refresh-user') {
        refreshDiscordUser(uid);
      } else if (action === 'revoke') {
        revokeDiscordUser(uid);
      } else if (action === 'ban') {
        openDiscordBanDialog(uid);
      } else if (action === 'unban') {
        unbanDiscordUser(uid);
      } else if (action === 'note') {
        openDiscordNoteDialog(uid);
      } else if (action === 'reset-projects') {
        resetDiscordUserProjects(uid);
      } else if (action === 'trace-ip') {
        const targetIp = actionBtn.dataset.ip || '';
        if (targetIp && typeof openTraceQuery === 'function') {
          openTraceQuery({ q: targetIp, mode: 'ip' });
        }
      } else if (action === 'quick-block-ip') {
        const targetIp = actionBtn.dataset.ip || '';
        const defaultNote = actionBtn.dataset.note || '';
        if (targetIp && typeof openQuickBlockIPModal === 'function') {
          openQuickBlockIPModal(targetIp, defaultNote);
        }
      }
    });
  }

  const applyTTLModal = $('#daApplyTTLModal');
  if (applyTTLModal && typeof applyTTLModal.addEventListener === 'function') {
    applyTTLModal.addEventListener('close', () => {
      discordAuthState.applyPassTTLDays = null;
    });
  }
  syncDiscordSortDirButton();

  const userModal = $('#daUserModal');
  if (userModal && typeof userModal.addEventListener === 'function') {
    userModal.addEventListener('close', () => {
      discordAuthState.modalMode = '';
      discordAuthState.modalUserId = '';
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
  setChk('#pubStatusSuccessRateIncludeCanceled', ps.status_success_rate_include_canceled);
  setChk('#pubPersonalStats', ps.personal_stats_enabled);
  setChk('#pubCredentialsPage', ps.credentials_page_enabled);
  setChk('#pubNicknameBinding', ps.nickname_binding_enabled);

  const da = ps.discord_auth;
  discordAuthState.passEpoch = da.pass_epoch;
  discordAuthState.redirectCustomized = false;
  setChk('#daEnabled', da.enabled);
  setVal('#daClientId', da.client_id);
  const secretInput = $('#daClientSecret');
  if (secretInput) {
    secretInput.value = '';
    secretInput.disabled = false;
    secretInput.type = 'password';
  }
  const secretEye = $('#btnDaSecretEye');
  if (secretEye) {
    secretEye.textContent = '显示';
    if (typeof secretEye.setAttribute === 'function') secretEye.setAttribute('aria-pressed', 'false');
  }
  setChk('#daClearClientSecret', false);
  renderDiscordSecretStatus(da.client_secret_configured, da.client_secret_mask);
  setVal('#daRedirectUrl', da.redirect_url);
  setVal('#daEffectiveRedirectUrl', da.effective_redirect_url);
  setVal('#daOutboundMode', da.outbound_mode);
  setVal('#daGuildId', da.guild_id);
  setVal('#daRoleMatchMode', da.role_match_mode);
  setVal('#daAllowedRoleIds', (da.allowed_role_ids || []).join('\n'));
  setVal('#daAllowUserIds', (da.allow_user_ids || []).join('\n'));
  setChk('#daRequireOnStatusPage', da.require_on_status_page);
  setChk('#daRequireOnNicknameBinding', da.require_on_nickname_binding);
  setChk('#daShowHeaderWhenUnauthenticated', da.show_header_when_unauthenticated);
  setVal('#daPassTtlDays', da.pass_ttl_days);
  setVal('#daSessionTtlDays', da.session_ttl_days);
  setVal('#daMaxConcurrent', da.max_concurrent_per_user);
  setVal('#daMaxProjects', da.max_projects_per_user);
  setVal('#daCustomNotice', da.custom_notice);
  renderDiscordPassEpoch();
  renderDiscordUsersSummary();
  setVal('#daUserSearch', discordAuthState.q || '');
  setVal('#daUserStatusFilter', discordAuthState.status || '');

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
  function openDiscordUserSearch(query) {
  const q = String(query ?? '').trim();
  discordAuthState.q = q;
  discordAuthState.status = '';
  discordAuthState.page = 1;
  curPublicTab = 'auth';
  if (typeof go === 'function') {
    if (typeof curPage !== 'undefined' && curPage === 'public') {
      ensurePublicDOM();
      const input = $('#daUserSearch');
      if (input) input.value = q;
      const statusSel = $('#daUserStatusFilter');
      if (statusSel) statusSel.value = '';
      switchPublicTab('auth');
    } else {
      go('public', { tab: 'auth' });
    }
  } else {
    ensurePublicDOM();
    const input = $('#daUserSearch');
    if (input) input.value = q;
    const statusSel = $('#daUserStatusFilter');
    if (statusSel) statusSel.value = '';
    switchPublicTab('auth');
  }
}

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
  if (curPublicSettings.timezone && typeof setAppTimezone === 'function') {
    setAppTimezone(curPublicSettings.timezone, curPublicSettings.timezone_label);
  }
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

function buildDiscordAuthPayload(defaultServerUrl) {
  const prevDa = defaultDiscordAuthView(
    curPublicSettings.public_service && curPublicSettings.public_service.discord_auth,
    defaultServerUrl,
  );
  const readChecked = (sel, fallback) => {
    const el = $(sel);
    return el ? !!el.checked : fallback;
  };
  const readTrimmed = (sel, fallback) => {
    const el = $(sel);
    return el ? String(el.value ?? '').trim() : fallback;
  };
  const readRaw = (sel, fallback) => {
    const el = $(sel);
    return el ? String(el.value ?? '') : fallback;
  };
  const readInt = (sel, fallback, minVal, maxVal, label) => {
    const el = $(sel);
    const raw = el ? String(el.value ?? '').trim() : '';
    if (raw === '') return fallback;
    const n = Number(raw);
    if (!Number.isSafeInteger(n) || n < minVal || (maxVal !== null && n > maxVal)) {
      const rangeTip = maxVal !== null ? `${minVal}–${maxVal}` : `不小于 ${minVal}`;
      throw Error(`${label}须为整数（范围 ${rangeTip}）`);
    }
    return n;
  };

  const enabled = readChecked('#daEnabled', prevDa.enabled);
  const clientId = readTrimmed('#daClientId', prevDa.client_id);
  const clearSecret = readChecked('#daClearClientSecret', false);
  const newSecret = clearSecret ? '' : readTrimmed('#daClientSecret', '');
  const redirectUrl = readTrimmed('#daRedirectUrl', prevDa.redirect_url);
  const guildId = readTrimmed('#daGuildId', prevDa.guild_id);
  const rawRoleMode = readTrimmed('#daRoleMatchMode', prevDa.role_match_mode);
  const roleMatchMode = rawRoleMode === 'all' ? 'all' : 'any';
  const rawOutbound = readTrimmed('#daOutboundMode', prevDa.outbound_mode);
  const outboundMode = rawOutbound === 'proxy' ? 'proxy' : 'direct';

  if (clientId && !isValidDiscordSnowflake(clientId)) {
    throw Error('Discord Client ID 格式无效，须为 17–20 位纯数字 Snowflake');
  }
  if (guildId && !isValidDiscordSnowflake(guildId)) {
    throw Error('目标服务器 ID（Guild ID）格式无效，须为 17–20 位纯数字 Snowflake');
  }
  if (redirectUrl) {
    if (/[\x00-\x1f\x7f]/.test(redirectUrl)) {
      throw Error('回调地址 Redirect URL 不能包含控制字符');
    }
    let parsedRedirect;
    try {
      parsedRedirect = new URL(redirectUrl);
    } catch (_) {
      throw Error('回调地址 Redirect URL 须为合法的 http:// 或 https:// 地址');
    }
    if ((parsedRedirect.protocol !== 'http:' && parsedRedirect.protocol !== 'https:') || !parsedRedirect.host) {
      throw Error('回调地址 Redirect URL 须为合法的 http:// 或 https:// 地址');
    }
  }

  const allowedRoleIds = parseDiscordSnowflakeList(readRaw('#daAllowedRoleIds', prevDa.allowed_role_ids.join('\n')), '允许的身份组 ID ');
  const allowUserIds = parseDiscordSnowflakeList(readRaw('#daAllowUserIds', prevDa.allow_user_ids.join('\n')), '特例放行用户白名单 ');

  const passTtlDays = readInt('#daPassTtlDays', prevDa.pass_ttl_days, 0, 3650, '通行证有效期');
  const sessionTtlDays = readInt('#daSessionTtlDays', prevDa.session_ttl_days, 1, 365, '浏览器登录会话有效期');
  const maxConcurrent = readInt('#daMaxConcurrent', prevDa.max_concurrent_per_user, 0, null, '单用户最大在途并发数');
  const maxProjects = readInt('#daMaxProjects', prevDa.max_projects_per_user, 0, null, '单用户最大关联项目数');

  if (enabled) {
    if (!clientId) {
      throw Error('启用 Discord 身份验证前须填写 Client ID');
    }
    const willHaveSecret = !clearSecret && (prevDa.client_secret_configured || newSecret !== '');
    if (!willHaveSecret) {
      throw Error('启用 Discord 身份验证前须配置 Client Secret');
    }
  }

  const payload = {
    enabled,
    client_id: clientId,
    redirect_url: redirectUrl,
    guild_id: guildId,
    allowed_role_ids: allowedRoleIds,
    role_match_mode: roleMatchMode,
    require_on_status_page: readChecked('#daRequireOnStatusPage', prevDa.require_on_status_page),
    require_on_nickname_binding: readChecked('#daRequireOnNicknameBinding', prevDa.require_on_nickname_binding),
    show_header_when_unauthenticated: readChecked('#daShowHeaderWhenUnauthenticated', prevDa.show_header_when_unauthenticated),
    pass_ttl_days: passTtlDays,
    session_ttl_days: sessionTtlDays,
    allow_user_ids: allowUserIds,
    outbound_mode: outboundMode,
    max_concurrent_per_user: maxConcurrent,
    max_projects_per_user: maxProjects,
    custom_notice: readRaw('#daCustomNotice', prevDa.custom_notice),
  };
  if (clearSecret) {
    payload.clear_client_secret = true;
  } else if (newSecret !== '') {
    payload.client_secret = newSecret;
  }

  return {
    payload,
    nextSecretConfigured: clearSecret ? false : (prevDa.client_secret_configured || newSecret !== ''),
    nextSecretMask: clearSecret ? '' : (newSecret !== '' ? (typeof maskKey === 'function' ? maskKey(newSecret) : '••••••••') : prevDa.client_secret_mask),
    effectiveRedirectUrl: computeEffectiveDiscordRedirectUrl(redirectUrl, defaultServerUrl),
    passEpoch: discordAuthState.passEpoch || prevDa.pass_epoch || 1,
  };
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
  let daBuilt;
  try {
    prefill = validatePublicPrefillInputs(
      readValue('#pubDefaultServerURL', ''),
      readValue('#exPrivatePath', curPublicExpressSettings.private_path || 'temp'),
    );
    daBuilt = buildDiscordAuthPayload(prefill.serverUrl);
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
    status_success_rate_include_canceled: readChecked('#pubStatusSuccessRateIncludeCanceled', true),
    default_server_url: prefill.serverUrl,
    discord_auth: daBuilt.payload,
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

  let putRes = null;
  try {
    putRes = await API.settings.put(out);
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
  const persistedDa = Object.assign({}, daBuilt.payload, {
    client_secret_configured: daBuilt.nextSecretConfigured,
    client_secret_mask: daBuilt.nextSecretMask,
    effective_redirect_url: daBuilt.effectiveRedirectUrl,
    pass_epoch: daBuilt.passEpoch,
  });
  delete persistedDa.client_secret;
  delete persistedDa.clear_client_secret;

  if (putRes && putRes.settings && putRes.settings.public_service && putRes.settings.public_service.discord_auth) {
    Object.assign(persistedDa, putRes.settings.public_service.discord_auth);
  }

  curPublicSettings = Object.assign({}, curPublicSettings, out, {
    public_service: Object.assign({ public_key: prevPubKey }, pubService, { discord_auth: persistedDa }),
  });
  curPublicExpressSettings = {
    enabled: pubService.express_gateway_enabled,
    private_enabled: privateEnabled,
    private_path: prefill.privatePath,
  };

  const secretInput = $('#daClientSecret');
  if (secretInput) {
    secretInput.value = '';
    secretInput.disabled = false;
    secretInput.type = 'password';
  }
  const secretEye = $('#btnDaSecretEye');
  if (secretEye) {
    secretEye.textContent = '显示';
    if (typeof secretEye.setAttribute === 'function') secretEye.setAttribute('aria-pressed', 'false');
  }
  const clearChk = $('#daClearClientSecret');
  if (clearChk) clearChk.checked = false;
  renderDiscordSecretStatus(persistedDa.client_secret_configured, persistedDa.client_secret_mask);
  const effEl = $('#daEffectiveRedirectUrl');
  if (effEl) effEl.value = persistedDa.effective_redirect_url;
  discordAuthState.redirectCustomized = false;
  markPublicDirty(false);
  if (discordAuthState.checkResult) renderDiscordCheckResult();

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

function openDiscordUserSearch(query) {
  const q = String(query ?? '').trim();
  discordAuthState.q = q;
  discordAuthState.status = '';
  discordAuthState.page = 1;
  curPublicTab = 'auth';
  if (typeof go === 'function') {
    if (typeof curPage !== 'undefined' && curPage === 'public') {
      ensurePublicDOM();
      const input = $('#daUserSearch');
      if (input) input.value = q;
      const statusSel = $('#daUserStatusFilter');
      if (statusSel) statusSel.value = '';
      switchPublicTab('auth');
    } else {
      go('public', { tab: 'auth' });
    }
  } else {
    ensurePublicDOM();
    const input = $('#daUserSearch');
    if (input) input.value = q;
    const statusSel = $('#daUserStatusFilter');
    if (statusSel) statusSel.value = '';
    switchPublicTab('auth');
  }
}

registerPublicDirtyHandler();
