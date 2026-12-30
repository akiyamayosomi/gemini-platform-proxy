// 日志与诊断：运行日志、HTTP 日志、保留采集、记录追踪、拦截记录与 IP 黑名单

const DIAGNOSTICS_RETENTION_FIELDS = [
  {
    k: 'history_retention_days',
    label: '请求统计历史保留天数',
    type: 'number',
    min: 1,
    desc: '默认 90 天。公开状态页 72 小时图表需至少 3 天，30 天用量查询需至少 30 天。',
  },
  {
    k: 'runtime_log_retention_days',
    label: '运行日志保留天数',
    type: 'number',
    min: 1,
    max: 365,
    defaultVal: 7,
    desc: '按配置时区按日轮转归档 gpp-YYYY-MM-DD.log，到期自动清理。',
  },
  {
    k: 'http_log_retention_days',
    label: 'HTTP 日志保留天数',
    type: 'number',
    min: 1,
    desc: '默认 30 天，到期自动清理。',
  },
  {
    k: 'failure_diagnostic_retention_days',
    label: '失败诊断日志保留天数',
    type: 'number',
    min: 1,
    defaultVal: 3,
    desc: '默认 3 天，最小 1 天。',
  },
  {
    k: 'failure_diagnostic_max_kb',
    label: '单条失败诊断体积上限（KB）',
    type: 'number',
    min: 0,
    max: 1024,
    defaultVal: 64,
    desc: '默认 64 KB（范围 16–1024 KB），0 表示不限制；超限时自动折叠长对话/工具结构，优先保留核心错误与耗时信息。',
  },
  {
    k: 'http_log_body_cap_kb',
    label: 'HTTP 正文记录上限（KB）',
    type: 'number',
    min: 0,
    desc: '默认 64 KB，0 表示不截断。',
  },
  {
    k: 'http_log_enabled',
    label: '记录完整上游 HTTP 日志',
    type: 'bool',
    defaultVal: false,
    desc: '默认关闭。开启后记录完整 AI 上游请求（含请求头、请求正文与谷歌返回数据），仅管理员可见。',
  },
  {
    k: 'http_log_include_probe',
    label: '同时记录节点探活与测速日志',
    type: 'bool',
    defaultVal: false,
    desc: '仅在开启“记录完整上游 HTTP 日志”时生效。默认关闭以避免高频探活测速淹没 AI 上游日志。',
  },
  {
    k: 'http_log_redact_sensitive',
    label: '完整 HTTP 日志敏感信息脱敏',
    type: 'bool',
    defaultVal: true,
    desc: '开启时对请求头/URL 中的 API Key、Cookie 与凭据密文脱敏，同时完整保留请求正文与谷歌返回数据；关闭后将原样保存明文密钥，排查完请及时重新开启。',
  },
  {
    k: 'debug_mode',
    label: 'Debug 调试日志',
    type: 'bool',
    defaultVal: false,
    desc: '输出详细的路由选择与错误调试信息。',
  },
  {
    k: 'admin_api_log_enabled',
    label: 'Admin API 请求日志',
    type: 'bool',
    defaultVal: false,
    desc: '在运行日志中记录 /api/admin 访问请求（高频轮询接口除外）。',
  },
];

let curDiagnosticsTab = 'runtime';
let diagnosticsRetentionDirty = false;
let diagnosticsRetentionBound = false;
let lastLoadedFailureDiagMaxKB = 64;

function formatFreedBytes(bytes) {
  const n = Math.max(0, Number(bytes) || 0);
  if (n >= 1024 * 1024) {
    return (n / (1024 * 1024)).toFixed(2) + ' MB';
  }
  return (n / 1024).toFixed(1) + ' KB';
}

function markDiagnosticsDirty(flag = true) {
  diagnosticsRetentionDirty = !!flag;
  if (typeof window !== 'undefined') {
    window.hasUnsavedDiagnostics = diagnosticsRetentionDirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('diagnostics');
  }
}

function registerDiagnosticsDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('diagnostics', {
      isDirty: () => !!(diagnosticsRetentionDirty || (typeof window !== 'undefined' && window.hasUnsavedDiagnostics)),
      clear: () => {
        diagnosticsRetentionDirty = false;
        if (typeof window !== 'undefined') window.hasUnsavedDiagnostics = false;
      },
      save: () => saveDiagnosticsRetention(),
      discard: () => loadDiagnosticsRetention(),
      label: '日志与诊断有未保存更改',
    });
  }
}

function bindDiagnosticsRetentionListeners() {
  if (diagnosticsRetentionBound) return;
  const form = $('#diagRetentionForm');
  if (!form || typeof form.addEventListener !== 'function') return;
  diagnosticsRetentionBound = true;
  form.addEventListener('input', () => markDiagnosticsDirty(true));
  form.addEventListener('change', () => markDiagnosticsDirty(true));
}

function syncHttpCaptureStatusBanner(httpLogEnabled) {
  const badge = $('#httpCaptureStateBadge');
  if (!badge) return;
  badge.textContent = httpLogEnabled ? '完整 HTTP 日志：已开启' : '完整 HTTP 日志：未开启（仅记录失败诊断）';
  if (badge.classList) {
    badge.classList.toggle('pill-ok', !!httpLogEnabled);
    badge.classList.toggle('pill-dim', !httpLogEnabled);
  }
}

async function loadDiagnosticsRetention() {
  bindDiagnosticsRetentionListeners();
  if (!API.settings || typeof API.settings.get !== 'function') return;
  try {
    const res = await API.settings.get();
    const s = (res && (res.settings || res)) || {};
    if (s.timezone && typeof setAppTimezone === 'function') {
      setAppTimezone(s.timezone, s.timezone_label);
    }
    if (s.failure_diagnostic_max_kb !== undefined && s.failure_diagnostic_max_kb !== null && Number.isFinite(Number(s.failure_diagnostic_max_kb))) {
      lastLoadedFailureDiagMaxKB = Math.trunc(Number(s.failure_diagnostic_max_kb));
    } else {
      lastLoadedFailureDiagMaxKB = 64;
    }
    for (const f of DIAGNOSTICS_RETENTION_FIELDS) {
      const el = $('#set_' + f.k);
      if (!el) continue;
      if (f.type === 'bool') {
        const val = s[f.k];
        el.checked = val !== undefined && val !== null ? !!val : !!f.defaultVal;
      } else {
        el.value = s[f.k] ?? (f.defaultVal !== undefined ? f.defaultVal : '');
      }
    }
    syncHttpCaptureStatusBanner(!!s.http_log_enabled);
    markDiagnosticsDirty(false);
  } catch (e) {
    toast('加载日志保留设置失败: ' + e.message, 'err');
  }
}

async function saveDiagnosticsRetention(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const out = {};
  try {
    for (const f of DIAGNOSTICS_RETENTION_FIELDS) {
      const el = $('#set_' + f.k);
      if (!el) continue;
      if (f.type === 'bool') {
        out[f.k] = !!el.checked;
      } else {
        const raw = String(el.value ?? '').trim();
        const num = raw === '' ? (f.defaultVal !== undefined ? f.defaultVal : 0) : Number(raw);
        if (!Number.isSafeInteger(num)) {
          throw Error(`${f.label} 必须为整数`);
        }
        if (f.min !== undefined && num < f.min) {
          throw Error(`${f.label} 不能小于 ${f.min}`);
        }
        if (f.max !== undefined && num > f.max) {
          throw Error(`${f.label} 不能大于 ${f.max}`);
        }
        if (f.k === 'failure_diagnostic_max_kb' && num > 0 && num < 16) {
          throw Error(`${f.label} 须为 0（不限制）或 16–1024 之间的整数`);
        }
        out[f.k] = num;
      }
    }
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  try {
    await API.settings.put(out);
    if (out.failure_diagnostic_max_kb !== undefined) {
      lastLoadedFailureDiagMaxKB = out.failure_diagnostic_max_kb;
    }
    syncHttpCaptureStatusBanner(!!out.http_log_enabled);
    markDiagnosticsDirty(false);
    toast('日志保留与采集设置已保存', 'ok');
    await loadDiagnosticsRetention();
    return true;
  } catch (e) {
    toast('保存日志保留与采集设置失败: ' + e.message, 'err');
    return false;
  }
}

function resolveCurrentFailureDiagMaxKB() {
  const el = $('#set_failure_diagnostic_max_kb');
  if (el && String(el.value ?? '').trim() !== '') {
    const n = Number(String(el.value).trim());
    return Number.isSafeInteger(n) ? n : NaN;
  }
  return lastLoadedFailureDiagMaxKB;
}

async function pruneOversizedDiagnostics() {
  const pruneFn = (API.httpLogs && typeof API.httpLogs.pruneOversizedDiagnostics === 'function')
    ? API.httpLogs.pruneOversizedDiagnostics.bind(API.httpLogs)
    : (API.httpLog && typeof API.httpLog.pruneOversizedDiagnostics === 'function'
      ? API.httpLog.pruneOversizedDiagnostics.bind(API.httpLog)
      : null);
  if (!pruneFn) {
    toast('清理超限诊断接口尚未就绪', 'err');
    return false;
  }

  const maxKB = resolveCurrentFailureDiagMaxKB();
  if (!Number.isSafeInteger(maxKB) || maxKB <= 0) {
    toast('当前单条失败诊断体积上限设为不限制（0），请先设置 16–1024 KB 的正数上限后再执行清理', 'err');
    return false;
  }
  if (maxKB < 16 || maxKB > 1024) {
    toast('单条失败诊断体积上限须在 16–1024 KB 之间', 'err');
    return false;
  }

  const executePrune = async () => {
    const btn = $('#btnPruneOversizedDiagnostics');
    if (btn) btn.disabled = true;
    try {
      const res = await pruneFn(maxKB);
      const deleted = Number(res && res.deleted) || 0;
      const freedBytes = Number(res && res.freed_bytes) || 0;
      if (deleted > 0) {
        toast(`已清理 ${deleted} 条超限失败诊断记录，释放 ${formatFreedBytes(freedBytes)}`, 'ok');
      } else {
        toast(`未发现超过 ${maxKB} KB 的历史失败诊断记录`, 'ok');
      }
      return true;
    } catch (e) {
      toast('清理超限诊断负载失败: ' + ((e && e.message) || '未知错误'), 'err');
      return false;
    } finally {
      if (btn) btn.disabled = false;
    }
  };

  if (typeof showConfirm === 'function') {
    return new Promise((resolve) => {
      showConfirm({
        title: '清理超限诊断负载',
        message: `确认清理体积超过 ${maxKB} KB 的历史失败诊断记录吗？此操作将直接删除超过该上限的历史失败诊断条目且不可恢复。`,
        confirmText: '确认清理',
        danger: true,
      }, async () => {
        resolve(await executePrune());
      }, () => resolve(false));
    });
  }
  return executePrune();
}

function switchDiagnosticsTab(tab) {
  const next = (tab === 'http' || tab === 'retention' || tab === 'trace' || tab === 'blocks' || tab === 'ipblock') ? tab : 'runtime';
  curDiagnosticsTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-dtab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.dtab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    runtime: '#diagTabRuntime',
    http: '#diagTabHttp',
    retention: '#diagTabRetention',
    trace: '#diagTabTrace',
    blocks: '#diagTabBlocks',
    ipblock: '#diagTabIpBlock',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });

  if (next === 'runtime') {
    if (typeof loadLogs === 'function') loadLogs();
  } else {
    if (typeof stopLogsPolling === 'function') stopLogsPolling();
    if (next === 'http') {
      if (typeof loadHTTPLog === 'function') loadHTTPLog();
      loadDiagnosticsRetention();
    } else if (next === 'retention') {
      loadDiagnosticsRetention();
    } else if (next === 'trace') {
      if (typeof onRecordTraceTabShown === 'function') onRecordTraceTabShown();
    } else if (next === 'blocks') {
      if (typeof loadGatewayBlocks === 'function') loadGatewayBlocks();
    } else if (next === 'ipblock') {
      if (typeof loadIPBlacklist === 'function') loadIPBlacklist();
    }
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('diagnostics');
  }
}

function openTraceQuery(optsOrQuery) {
  const opts = (optsOrQuery && typeof optsOrQuery === 'object')
    ? Object.assign({}, optsOrQuery)
    : { q: String(optsOrQuery ?? '').trim() };
  if (typeof setPendingRecordTraceQuery === 'function') {
    setPendingRecordTraceQuery(opts);
  } else if (typeof window !== 'undefined') {
    window._pendingRecordTraceOpts = opts;
    window._pendingRecordTraceQuery = String(opts.q ?? '').trim();
    window._pendingRecordTraceMode = String(opts.mode ?? '').trim();
  }
  curDiagnosticsTab = 'trace';
  if (typeof go === 'function') {
    if (typeof curPage !== 'undefined' && curPage === 'diagnostics') {
      switchDiagnosticsTab('trace');
    } else {
      go('diagnostics', { tab: 'trace' });
    }
  } else {
    switchDiagnosticsTab('trace');
  }
}

function openRecordTrace(idOrReqId, mode) {
  const query = String(idOrReqId ?? '').trim();
  const normMode = String(mode ?? '').trim();
  return openTraceQuery({ q: query, mode: normMode });
}

function openIdentityTraceQuery(q, mode = 'auto') {
  const validModes = ['auto', 'record', 'record_id', 'req_id', 'project_id', 'nickname', 'ip', 'node', 'global'];
  const normMode = validModes.includes(mode) ? mode : 'auto';
  return openTraceQuery({ q: String(q ?? '').trim(), mode: normMode });
}

async function loadDiagnosticsCenter() {
  registerDiagnosticsDirtyHandler();
  bindDiagnosticsRetentionListeners();
  switchDiagnosticsTab(curDiagnosticsTab);
}

registerDiagnosticsDirtyHandler();
