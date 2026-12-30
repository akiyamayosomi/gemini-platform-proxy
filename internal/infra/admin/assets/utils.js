const DEFAULT_APP_TIMEZONE = 'Asia/Shanghai';
let _appTimezone = DEFAULT_APP_TIMEZONE;
let _appTimezoneLabel = 'UTC+8';
const _appTzPartsDtfCache = new Map();
const _appTzOffsetDtfCache = new Map();

function isValidAppTimezone(tzName) {
  const clean = String(tzName ?? '').trim();
  if (!clean || clean.toLowerCase() === 'local') return false;
  try {
    const dtf = new Intl.DateTimeFormat('en-US', { timeZone: clean });
    return !!(dtf && dtf.resolvedOptions && dtf.resolvedOptions().timeZone);
  } catch (_) {
    return false;
  }
}

function _getAppTzPartsDtf(tzName) {
  let dtf = _appTzPartsDtfCache.get(tzName);
  if (!dtf) {
    dtf = new Intl.DateTimeFormat('en-CA', {
      timeZone: tzName,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
    });
    _appTzPartsDtfCache.set(tzName, dtf);
  }
  return dtf;
}

function _formatOffsetMinutesLabel(offsetMin) {
  if (!Number.isFinite(offsetMin) || offsetMin === 0) return 'UTC';
  const sign = offsetMin > 0 ? '+' : '-';
  const abs = Math.abs(Math.round(offsetMin));
  const h = Math.floor(abs / 60);
  const m = abs % 60;
  if (m === 0) return `UTC${sign}${h}`;
  return `UTC${sign}${h}:${String(m).padStart(2, '0')}`;
}

function computeTimezoneOffsetLabel(tzName, dateOrMs) {
  const tz = isValidAppTimezone(tzName) ? String(tzName).trim() : DEFAULT_APP_TIMEZONE;
  const d = dateOrMs instanceof Date
    ? dateOrMs
    : (dateOrMs !== undefined && dateOrMs !== null ? new Date(normalizeAppTimestampMs(dateOrMs)) : new Date());
  const target = Number.isNaN(d.getTime()) ? new Date() : d;
  try {
    let dtf = _appTzOffsetDtfCache.get(tz);
    if (!dtf) {
      dtf = new Intl.DateTimeFormat('en-US', {
        timeZone: tz,
        timeZoneName: 'shortOffset',
      });
      _appTzOffsetDtfCache.set(tz, dtf);
    }
    const parts = dtf.formatToParts(target);
    const tzPart = parts.find(p => p.type === 'timeZoneName');
    const raw = tzPart ? String(tzPart.value || '').trim() : '';
    if (raw) {
      if (raw === 'GMT' || raw === 'UTC' || raw === 'GMT+0' || raw === 'GMT-0' || raw === 'UTC+0' || raw === 'UTC-0') {
        return 'UTC';
      }
      const m = raw.match(/^(?:GMT|UTC)([+-])(\d{1,2})(?::?(\d{2}))?$/i);
      if (m) {
        const sign = m[1];
        const hours = parseInt(m[2], 10);
        const mins = m[3] ? parseInt(m[3], 10) : 0;
        if (hours === 0 && mins === 0) return 'UTC';
        return mins > 0
          ? `UTC${sign}${hours}:${String(mins).padStart(2, '0')}`
          : `UTC${sign}${hours}`;
      }
    }
  } catch (_) {}
  try {
    const p = getAppDateParts(target.getTime(), { timeZone: tz, unit: 'ms' });
    if (p) {
      const wallUtc = Date.UTC(Number(p.year), Number(p.month) - 1, Number(p.day), Number(p.hour), Number(p.minute), Number(p.second));
      const diffMin = Math.round((wallUtc - Math.floor(target.getTime() / 1000) * 1000) / 60000);
      return _formatOffsetMinutesLabel(diffMin);
    }
  } catch (_) {}
  return tz === DEFAULT_APP_TIMEZONE ? 'UTC+8' : 'UTC';
}

function syncAppTimezoneHints() {
  if (typeof document === 'undefined' || typeof document.querySelectorAll !== 'function') return;
  const tz = getAppTimezone();
  const label = getAppTimezoneLabel();
  document.querySelectorAll('[data-app-tz-label]').forEach(el => {
    el.textContent = label;
  });
  document.querySelectorAll('[data-app-tz-name]').forEach(el => {
    el.textContent = tz;
  });
  document.querySelectorAll('[data-app-tz-summary]').forEach(el => {
    el.textContent = `${tz} · ${label}`;
  });
}

function setAppTimezone(tzName, tzLabel) {
  const raw = String(tzName ?? '').trim();
  const nextTz = raw === '' ? DEFAULT_APP_TIMEZONE : raw;
  if (!isValidAppTimezone(nextTz)) return false;
  _appTimezone = nextTz;
  const cleanLabel = String(tzLabel ?? '').trim();
  _appTimezoneLabel = cleanLabel || computeTimezoneOffsetLabel(nextTz);
  syncAppTimezoneHints();
  return true;
}

function getAppTimezone() {
  return _appTimezone || DEFAULT_APP_TIMEZONE;
}

function getAppTimezoneLabel(dateOrMs) {
  if (dateOrMs !== undefined && dateOrMs !== null) {
    return computeTimezoneOffsetLabel(getAppTimezone(), dateOrMs);
  }
  return _appTimezoneLabel || computeTimezoneOffsetLabel(getAppTimezone());
}

function normalizeAppTimestampMs(tsSecOrMs, unit) {
  if (tsSecOrMs instanceof Date) {
    const t = tsSecOrMs.getTime();
    return Number.isFinite(t) ? t : NaN;
  }
  if (tsSecOrMs === null || tsSecOrMs === undefined || tsSecOrMs === '') return NaN;
  let n = Number(tsSecOrMs);
  if (!Number.isFinite(n)) {
    if (typeof tsSecOrMs === 'string') {
      const parsed = Date.parse(tsSecOrMs);
      return Number.isFinite(parsed) ? parsed : NaN;
    }
    return NaN;
  }
  if (n <= 0) return NaN;
  if (unit === 'ms') return n;
  if (unit === 'sec') return n * 1000;
  return Math.abs(n) >= 1e12 ? n : n * 1000;
}

function getAppDateParts(tsSecOrMs, opts) {
  const o = typeof opts === 'string' ? { timeZone: opts } : (opts || {});
  const ms = normalizeAppTimestampMs(tsSecOrMs, o.unit);
  if (!Number.isFinite(ms)) return null;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return null;
  const tz = (o.timeZone && isValidAppTimezone(o.timeZone)) ? String(o.timeZone).trim() : getAppTimezone();
  try {
    const parts = _getAppTzPartsDtf(tz).formatToParts(d);
    const out = { year: '', month: '', day: '', hour: '', minute: '', second: '' };
    for (const p of parts) {
      if (p.type in out) out[p.type] = p.value;
    }
    if (out.hour === '24') out.hour = '00';
    return out;
  } catch (_) {
    const pad = v => String(v).padStart(2, '0');
    return {
      year: String(d.getUTCFullYear()).padStart(4, '0'),
      month: pad(d.getUTCMonth() + 1),
      day: pad(d.getUTCDate()),
      hour: pad(d.getUTCHours()),
      minute: pad(d.getUTCMinutes()),
      second: pad(d.getUTCSeconds()),
    };
  }
}

function formatAppDateTime(tsSecOrMs, opts) {
  const o = opts || {};
  const fallback = o.fallback !== undefined ? o.fallback : '-';
  const p = getAppDateParts(tsSecOrMs, o);
  if (!p) return fallback;
  const sep = o.separator !== undefined ? o.separator : ' ';
  const timeStr = o.withSeconds === false ? `${p.hour}:${p.minute}` : `${p.hour}:${p.minute}:${p.second}`;
  return `${p.year}-${p.month}-${p.day}${sep}${timeStr}`;
}

function formatAppDate(tsSecOrMs, opts) {
  const o = opts || {};
  const fallback = o.fallback !== undefined ? o.fallback : '-';
  const p = getAppDateParts(tsSecOrMs, o);
  if (!p) return fallback;
  return `${p.year}-${p.month}-${p.day}`;
}

function formatAppTime(tsSecOrMs, opts) {
  const o = opts || {};
  const fallback = o.fallback !== undefined ? o.fallback : '-';
  const p = getAppDateParts(tsSecOrMs, o);
  if (!p) return fallback;
  return o.withSeconds === false ? `${p.hour}:${p.minute}` : `${p.hour}:${p.minute}:${p.second}`;
}

function unixToAppDatetimeLocal(sec, opts) {
  const o = opts || {};
  const p = getAppDateParts(sec, { timeZone: o.timeZone, unit: o.unit });
  if (!p) return '';
  return o.withSeconds
    ? `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}:${p.second}`
    : `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`;
}

function appDatetimeLocalToUnix(val, opts) {
  const raw = String(val ?? '').trim();
  if (!raw) return 0;
  const m = raw.match(/^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2})(?::(\d{2}))?$/);
  if (!m) return 0;
  const year = parseInt(m[1], 10);
  const month = parseInt(m[2], 10);
  const day = parseInt(m[3], 10);
  const hour = parseInt(m[4], 10);
  const minute = parseInt(m[5], 10);
  const second = m[6] !== undefined ? parseInt(m[6], 10) : 0;
  if (month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || second > 59) {
    return 0;
  }
  const targetWallUtcMs = Date.UTC(year, month - 1, day, hour, minute, second);
  const check = new Date(targetWallUtcMs);
  if (
    check.getUTCFullYear() !== year ||
    check.getUTCMonth() !== month - 1 ||
    check.getUTCDate() !== day
  ) {
    return 0;
  }

  const tz = (opts && opts.timeZone && isValidAppTimezone(opts.timeZone))
    ? String(opts.timeZone).trim()
    : getAppTimezone();

  const wallUtcMsAt = (epochMs) => {
    const p = getAppDateParts(epochMs, { timeZone: tz, unit: 'ms' });
    if (!p) return NaN;
    return Date.UTC(
      parseInt(p.year, 10),
      parseInt(p.month, 10) - 1,
      parseInt(p.day, 10),
      parseInt(p.hour, 10),
      parseInt(p.minute, 10),
      parseInt(p.second, 10),
    );
  };

  let guess = targetWallUtcMs;
  const visited = [];
  for (let i = 0; i < 4; i++) {
    const wall = wallUtcMsAt(guess);
    if (!Number.isFinite(wall)) return 0;
    const off = wall - guess;
    const next = targetWallUtcMs - off;
    visited.push({ epoch: guess, wall });
    if (next === guess) break;
    guess = next;
  }

  const finalWall = wallUtcMsAt(guess);
  if (finalWall === targetWallUtcMs) {
    // 夏令时回拨存在两个合法 UTC 时刻时，优先返回较早的一次以保持确定性。
    for (const stepMs of [3600000, 1800000]) {
      const earlier = guess - stepMs;
      if (wallUtcMsAt(earlier) === targetWallUtcMs) {
        guess = earlier;
        break;
      }
    }
    return Math.floor(guess / 1000);
  }

  // 夏令时春跳间隙（本地墙钟不存在）：优先落在跳跃后的时刻。
  visited.push({ epoch: guess, wall: finalWall });
  const afterGap = visited.find(v => v.wall > targetWallUtcMs);
  const chosen = afterGap ? afterGap.epoch : guess;
  return Number.isFinite(chosen) ? Math.floor(chosen / 1000) : 0;
}

function $(s) { return document.querySelector(s); }
function $$(s) { return Array.from(document.querySelectorAll(s)); }

function toast(msg, type) {
  const t = $('#toast');
  if (!t) return;
  t.textContent = msg;
  t.classList.remove('toast-ok', 'toast-err');
  if (type === 'ok' || type === false) t.classList.add('toast-ok');
  if (type === 'err' || type === true) t.classList.add('toast-err');
  t.classList.add('show');
  clearTimeout(t._hideTimer);
  t._hideTimer = setTimeout(() => t.classList.remove('show'), (type === 'err' || type === true) ? 4000 : 2100);
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
  }[c]));
}

function copyText(text, el) {
  const done = () => {
    if (el) {
      const old = el.textContent;
      el.textContent = '已复制';
      setTimeout(() => { el.textContent = old; }, 1200);
    }
    toast('已复制到剪贴板', 'ok');
  };
  if (typeof navigator !== 'undefined' && navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(String(text)).then(done).catch(() => fallbackCopy(String(text), done));
  } else {
    fallbackCopy(String(text), done);
  }
}

function fallbackCopy(text, done) {
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    document.execCommand('copy');
    document.body.removeChild(ta);
    done();
  } catch (_) {
    toast('复制失败，请手动复制', 'err');
  }
}

const _tmap = {
  vless: 'VLESS',
  vmess: 'VMess',
  trojan: 'Trojan',
  ss: 'Shadowsocks',
  shadowsocks: 'Shadowsocks',
  hysteria2: 'Hysteria2',
  hy2: 'Hysteria2',
  tuic: 'TUIC',
  socks: 'SOCKS',
  socks5: 'SOCKS5',
  http: 'HTTP',
};
const DEFAULT_BG = "url('background.jpg')";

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

// formatCurrencyAmount 格式化金额展示并提供 6 位精确悬停值：
// - abs >= 100: 保留 2 位小数 + 千分位分隔，如 $29,854.63
// - 1 <= abs < 100: 最多 4 位小数（去尾零，最少 2 位）
// - 0 < abs < 1: 保留最多 6 位有效小数
function formatCurrencyAmount(val, symbol = '$') {
  if (val === null || val === undefined || val === '' || !Number.isFinite(Number(val))) {
    return { display: '-', full: '', valid: false };
  }
  const n = Number(val);
  const abs = Math.abs(n);
  const sign = n < 0 ? '-' : '';
  const sym = symbol || '';
  const fullNum = (abs > 0 && abs < 0.000001) ? abs.toPrecision(3) : abs.toFixed(6);
  const full = sign + sym + fullNum;

  if (abs === 0) {
    return { display: sym + '0.00', full: sym + '0.000000', valid: true };
  }
  if (abs >= 100) {
    const formatted = abs.toLocaleString('en-US', {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    });
    return { display: sign + sym + formatted, full, valid: true };
  }
  if (abs >= 1) {
    let trimmed = abs.toFixed(4).replace(/0+$/, '');
    const dot = trimmed.indexOf('.');
    if (dot < 0) trimmed += '.00';
    else if (trimmed.length - dot - 1 < 2) trimmed = trimmed.padEnd(dot + 3, '0');
    return { display: sign + sym + trimmed, full, valid: true };
  }
  if (abs < 0.000001) {
    return { display: sign + sym + abs.toPrecision(3), full, valid: true };
  }
  let small = abs.toFixed(6).replace(/0+$/, '');
  const dot = small.indexOf('.');
  if (dot < 0) small += '.00';
  else if (small.length - dot - 1 < 2) small = small.padEnd(dot + 3, '0');
  return { display: sign + sym + small, full, valid: true };
}

function renderCurrencyHtml(val, symbol = '$') {
  const res = formatCurrencyAmount(val, symbol);
  if (!res.valid) return '-';
  return `<span class="money-val" title="${esc(res.full)}">${esc(res.display)}</span>`;
}

// showConfirm 打开确认对话框，支持字符串或配置对象参数：
// showConfirm({ title, message, confirmText, cancelText, danger }, onOk, onCancel)
function showConfirm(msgOrOpts, onOk, onCancel) {
  const opts = typeof msgOrOpts === 'object' && msgOrOpts !== null
    ? msgOrOpts
    : { title: '请确认操作', message: String(msgOrOpts || ''), confirmText: '确认', cancelText: '取消', danger: true };

  const dlg = $('#confirmDialog') || $('#confirmModal');
  const titleEl = $('#confirmDialogTitle');
  const textEl = $('#confirmModalText');
  const okBtn = $('#confirmOkBtn');
  const cancelBtn = $('#confirmCancelBtn');

  if (!dlg || !okBtn || !cancelBtn) {
    if (onOk) onOk();
    return;
  }

  if (titleEl) titleEl.textContent = opts.title || '请确认操作';
  if (textEl) textEl.textContent = opts.message || '';
  okBtn.textContent = opts.confirmText || '确认';
  cancelBtn.textContent = opts.cancelText || '取消';
  okBtn.classList.toggle('danger', opts.danger !== false);

  let settled = false;
  const closeDialog = () => {
    okBtn.onclick = null;
    cancelBtn.onclick = null;
    dlg.oncancel = null;
    if (typeof dlg.close === 'function') {
      if (dlg.open) dlg.close();
    } else {
      dlg.classList.add('hidden');
    }
  };

  okBtn.onclick = () => {
    if (settled) return;
    settled = true;
    closeDialog();
    if (onOk) onOk();
  };
  cancelBtn.onclick = () => {
    if (settled) return;
    settled = true;
    closeDialog();
    if (onCancel) onCancel();
  };
  dlg.oncancel = () => {
    if (settled) return;
    settled = true;
    okBtn.onclick = null;
    cancelBtn.onclick = null;
    if (onCancel) onCancel();
  };

  if (typeof dlg.showModal === 'function') {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.classList.remove('hidden');
  }
}

function showSecretKeyModal(name, plainKey) {
  const dlg = $('#secretKeyDialog');
  const nameEl = $('#secretKeyNameLabel');
  const valEl = $('#secretKeyPlainValue');
  const copyBtn = $('#secretKeyCopyBtn');
  if (!dlg || !valEl) return;
  if (nameEl) nameEl.textContent = '密钥名称：' + (name || '');
  valEl.textContent = plainKey || '';
  if (copyBtn) {
    copyBtn.onclick = () => copyText(plainKey || '', copyBtn);
  }
  if (typeof dlg.showModal === 'function') {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.classList.remove('hidden');
  }
}

function closeSecretKeyModal() {
  const dlg = $('#secretKeyDialog');
  if (!dlg) return;
  const valEl = $('#secretKeyPlainValue');
  if (valEl) valEl.textContent = '';
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else {
    dlg.classList.add('hidden');
  }
}

// AdminDirty 管理各页面的未保存状态与侧栏保存栏。
const PAGE_DIRTY_LABELS = {
  personal: '个人服务有未保存更改',
  public: '公共服务有未保存更改',
  engine: '转发与超时有未保存更改',
  nodes: '节点与网络有未保存更改',
  models: '模型与计价有未保存更改',
  diagnostics: '日志与诊断有未保存更改',
  system: '外观与安全有未保存更改',
};

const AdminDirty = {
  _handlers: {},
  _savingPage: null,
  register(page, handler) {
    this._handlers[page] = handler;
  },
  isDirty(page) {
    if (typeof window !== 'undefined') {
      if (page === 'models' && window.hasUnsavedModels) return true;
    }
    const w = typeof window !== 'undefined' ? window : {};
    if (page === 'personal' && (w.hasUnsavedPersonal || w.hasUnsavedExpress)) return true;
    if (page === 'public' && w.hasUnsavedPublic) return true;
    if (page === 'engine' && (w.hasUnsavedEngine || w.hasUnsavedFingerprint)) return true;
    if (page === 'nodes' && (w.hasUnsavedSubscriptions || w.hasUnsavedNodePolicy)) return true;
    if (page === 'diagnostics' && w.hasUnsavedDiagnostics) return true;
    if (page === 'system' && w.hasUnsavedSystem) return true;
    if (page === 'express' && w.hasUnsavedExpress) return true;
    if (page === 'settings' && w.hasUnsavedSettings) return true;
    if (page === 'fingerprint' && w.hasUnsavedFingerprint) return true;
    const h = this._handlers[page];
    return !!(h && typeof h.isDirty === 'function' && h.isDirty());
  },
  anyDirty() {
    const pages = new Set([
      'personal', 'public', 'engine', 'nodes', 'models', 'diagnostics', 'system',
      ...Object.keys(this._handlers),
    ]);
    return Array.from(pages).some(p => this.isDirty(p));
  },
  clear(page) {
    const w = typeof window !== 'undefined' ? window : null;
    if (w) {
      if (page === 'personal') { w.hasUnsavedPersonal = false; w.hasUnsavedExpress = false; }
      if (page === 'public') w.hasUnsavedPublic = false;
      if (page === 'engine') { w.hasUnsavedEngine = false; w.hasUnsavedFingerprint = false; }
      if (page === 'nodes') { w.hasUnsavedSubscriptions = false; w.hasUnsavedNodePolicy = false; }
      if (page === 'models') w.hasUnsavedModels = false;
      if (page === 'diagnostics') w.hasUnsavedDiagnostics = false;
      if (page === 'system') w.hasUnsavedSystem = false;
      if (page === 'express') w.hasUnsavedExpress = false;
      if (page === 'settings') w.hasUnsavedSettings = false;
      if (page === 'fingerprint') w.hasUnsavedFingerprint = false;
    }
    const h = this._handlers[page];
    if (h && typeof h.clear === 'function') h.clear();
    this.syncBar();
  },
  shouldShowBar(page) {
    if (!page || page === 'overview') return false;
    const dirty = this.isDirty(page);
    if (page === 'nodes') {
      const tab = typeof curNodesTab === 'string' ? curNodesTab : 'pool';
      return tab === 'subs' || tab === 'policy' || dirty;
    }
    if (page === 'diagnostics') {
      const tab = typeof curDiagnosticsTab === 'string' ? curDiagnosticsTab : 'runtime';
      return tab === 'retention' || dirty;
    }
    return ['personal', 'public', 'engine', 'models', 'system'].includes(page) || !!this._handlers[page];
  },
  async save(targetPage) {
    const page = targetPage || (typeof curPage === 'string' ? curPage : null);
    if (!page || this._savingPage === page) return false;
    const h = this._handlers[page];
    if (!h || typeof h.save !== 'function') return false;
    this._savingPage = page;
    this.syncBar(page);
    try {
      const ok = await h.save();
      return ok !== false;
    } finally {
      this._savingPage = null;
      this.syncBar(page);
    }
  },
  async discard(targetPage) {
    const page = targetPage || (typeof curPage === 'string' ? curPage : null);
    if (!page) return;
    const h = this._handlers[page];
    this.clear(page);
    if (h && typeof h.discard === 'function') {
      await h.discard();
    }
    this.syncBar(page);
  },
  syncBar(activePage) {
    if (typeof document === 'undefined') return;
    const getById = id => (typeof document.getElementById === 'function' ? document.getElementById(id) : null) || $('#'.concat(id));
    const page = activePage !== undefined ? activePage : (typeof curPage === 'string' ? curPage : null);
    const editable = !!(page && this.shouldShowBar(page));
    const dirty = !!(page && this.isDirty(page));
    const saving = !!(page && this._savingPage === page);
    const handler = page ? this._handlers[page] : null;

    const sideBar = getById('sidebarSaveBar');
    if (sideBar && sideBar.classList) {
      sideBar.classList.toggle('is-dirty', dirty);
      sideBar.classList.toggle('is-readonly', !editable && !dirty);
    }

    const hintEl = getById('sidebarDirtyHint');
    const hintTextEl = getById('sidebarDirtyText');
    let statusText = '本页无需手动保存';
    if (saving) {
      statusText = '正在保存…';
    } else if (dirty) {
      statusText = (handler && handler.label) || PAGE_DIRTY_LABELS[page] || '未保存更改';
    } else if (editable) {
      statusText = '无未保存更改';
    }
    if (hintEl && hintEl.classList) {
      hintEl.classList.toggle('is-dirty', dirty);
    }
    if (hintTextEl) {
      hintTextEl.textContent = statusText;
    } else if (hintEl) {
      hintEl.textContent = statusText;
    }

    const saveBtn = getById('sidebarSaveBtn');
    if (saveBtn) {
      saveBtn.disabled = (!editable && !dirty) || saving;
      saveBtn.textContent = saving ? '保存中…' : '保存更改';
    }
    const discardBtn = getById('sidebarDiscardBtn');
    if (discardBtn) {
      discardBtn.disabled = !dirty || saving;
    }

    const mobileDot = getById('mobileDirtyDot');
    if (mobileDot && mobileDot.classList) {
      mobileDot.classList.toggle('hidden', !this.anyDirty());
    }
  },
};
