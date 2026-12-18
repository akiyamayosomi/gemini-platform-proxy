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
