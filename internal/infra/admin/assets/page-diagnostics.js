// 日志与诊断：运行日志、HTTP 日志与保留采集设置

const DIAGNOSTICS_RETENTION_FIELDS = [
  {
    k: 'history_retention_days',
    label: '请求统计历史保留天数',
    type: 'number',
    min: 1,
    desc: '默认 90 天。公开状态页 72 小时图表需至少 3 天，30 天用量查询需至少 30 天。',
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
    desc: '默认关闭。开启后记录每次上游请求的 URL、请求头/体与响应头/体（含敏感信息，仅管理员可见）。',
  },
  {
    k: 'debug_mode',
    label: 'Debug 调试日志',
    type: 'bool',
    desc: '输出详细的路由选择与错误调试信息。',
  },
  {
    k: 'admin_api_log_enabled',
    label: 'Admin API 请求日志',
    type: 'bool',
    desc: '在运行日志中记录 /api/admin 访问请求（高频轮询接口除外）。',
  },
];

let curDiagnosticsTab = 'runtime';
let diagnosticsRetentionDirty = false;
let diagnosticsRetentionBound = false;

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
    for (const f of DIAGNOSTICS_RETENTION_FIELDS) {
      const el = $('#set_' + f.k);
      if (!el) continue;
      if (f.type === 'bool') el.checked = !!s[f.k];
      else el.value = s[f.k] ?? (f.defaultVal !== undefined ? f.defaultVal : '');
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
        const num = raw === '' ? 0 : Number(raw);
        if (!Number.isSafeInteger(num)) {
          throw Error(`${f.label} 必须为整数`);
        }
        if (f.min !== undefined && num < f.min) {
          throw Error(`${f.label} 不能小于 ${f.min}`);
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

function switchDiagnosticsTab(tab) {
  const next = (tab === 'http' || tab === 'retention') ? tab : 'runtime';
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
    }
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('diagnostics');
  }
}

async function loadDiagnosticsCenter() {
  registerDiagnosticsDirtyHandler();
  bindDiagnosticsRetentionListeners();
  switchDiagnosticsTab(curDiagnosticsTab);
}

registerDiagnosticsDirtyHandler();
