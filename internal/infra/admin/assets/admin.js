let curPage = null;
const _runtimeModeState = {
  personal_gateway_enabled: true,
  public_service_enabled: false,
  status_page_enabled: false,
};

const PAGE_TITLES = {
  overview: '运行总览 · Gemini Platform Proxy',
  personal: '个人服务 · Gemini Platform Proxy',
  public: '公共服务 · Gemini Platform Proxy',
  engine: '转发与超时 · Gemini Platform Proxy',
  nodes: '节点与网络 · Gemini Platform Proxy',
  models: '模型与计价 · Gemini Platform Proxy',
  diagnostics: '日志与诊断 · Gemini Platform Proxy',
  system: '外观与安全 · Gemini Platform Proxy',
};

const LEGACY_PAGE_ALIASES = {
  keys: { page: 'personal', tab: 'keys' },
  express: { page: 'personal', tab: 'accounts' },
  fingerprint: { page: 'engine', tab: 'headers' },
  httplog: { page: 'diagnostics', tab: 'http' },
  logs: { page: 'diagnostics', tab: 'runtime' },
  appearance: { page: 'system', tab: 'appearance' },
  settings: { page: 'system', tab: 'security' },
};

function stopAllPageTasks() {
  if (typeof stopPublicRoutesPolling === 'function') stopPublicRoutesPolling();
  if (typeof stopMonitor === 'function') stopMonitor();
  if (typeof stopLogsPolling === 'function') stopLogsPolling();
  if (typeof stopNodeProgressPolling === 'function') stopNodeProgressPolling();
  if (typeof cancelProxyBatchTest === 'function') cancelProxyBatchTest();
  if (typeof closeColorPalette === 'function') closeColorPalette();
  if (typeof stopSystemTimezoneClock === 'function') stopSystemTimezoneClock();
}

function syncRuntimeModeUI(info) {
  if (!info || typeof info !== 'object') return;
  if (Object.prototype.hasOwnProperty.call(info, 'personal_gateway_enabled')) {
    _runtimeModeState.personal_gateway_enabled = info.personal_gateway_enabled !== false;
  }
  if (Object.prototype.hasOwnProperty.call(info, 'public_service_enabled')) {
    _runtimeModeState.public_service_enabled = !!info.public_service_enabled;
  }
  if (Object.prototype.hasOwnProperty.call(info, 'status_page_enabled')) {
    _runtimeModeState.status_page_enabled = !!info.status_page_enabled;
  }

  const personalOn = _runtimeModeState.personal_gateway_enabled;
  const pubOn = _runtimeModeState.public_service_enabled;

  let mode = 'standby';
  let label = '待机模式';
  let mobileLabel = '待机';
  if (personalOn && pubOn) {
    mode = 'dual';
    label = '个人服务 + 公共服务';
    mobileLabel = '个人 + 公共';
  } else if (personalOn) {
    mode = 'personal';
    label = '个人服务';
    mobileLabel = '个人服务';
  } else if (pubOn) {
    mode = 'arena';
    label = '公共服务';
    mobileLabel = '公共服务';
  }

  const sideBadge = $('#sidebarModeBadge');
  const sideLabel = $('#sidebarModeLabel');
  if (sideBadge) sideBadge.dataset.mode = mode;
  if (sideLabel) sideLabel.textContent = label;

  const mobBadge = $('#mobileModeBadge');
  if (mobBadge) {
    mobBadge.dataset.mode = mode;
    mobBadge.textContent = mobileLabel;
  }

  const navPersonalBadge = $('#navPersonalStateBadge');
  if (navPersonalBadge) {
    navPersonalBadge.textContent = personalOn ? '已开启' : '已关闭';
    navPersonalBadge.classList.toggle('on', personalOn);
  }

  const navBadge = $('#navPublicStateBadge');
  if (navBadge) {
    navBadge.textContent = pubOn ? '已开启' : '已关闭';
    navBadge.classList.toggle('on', pubOn);
  }

  if (info.version) {
    const verEl = $('#sidebarVersionText');
    if (verEl) verEl.textContent = '版本 ' + info.version;
  }
}

let _shellTransitionTimer = null;

let _appTimezoneSyncedFromServer = false;

async function syncAppTimezoneFromSettings() {
  if (_appTimezoneSyncedFromServer) return;
  if (typeof API === 'undefined' || !API.settings || typeof API.settings.get !== 'function') return;
  try {
    const res = await API.settings.get();
    const s = (res && (res.settings || res)) || {};
    if (s.timezone && typeof setAppTimezone === 'function') {
      setAppTimezone(s.timezone, s.timezone_label);
      _appTimezoneSyncedFromServer = true;
    }
  } catch (_) {}
}

function showApp() {
  if (_shellTransitionTimer) {
    clearTimeout(_shellTransitionTimer);
    _shellTransitionTimer = null;
  }
  const lg = $('#login');
  const app = $('#app');
  if (lg && !lg.classList.contains('hidden')) {
    lg.classList.add('out');
    _shellTransitionTimer = setTimeout(() => {
      _shellTransitionTimer = null;
      lg.classList.add('hidden');
    }, 360);
  }
  if (app) {
    app.classList.remove('hidden');
    requestAnimationFrame(() => app.classList.add('in'));
  }
  syncAppTimezoneFromSettings();
  go('overview', true);
}

function showLogin() {
  if (_shellTransitionTimer) {
    clearTimeout(_shellTransitionTimer);
    _shellTransitionTimer = null;
  }
  stopAllPageTasks();
  if (typeof AdminDirty !== 'undefined') AdminDirty.syncBar(null);
  const lg = $('#login');
  const app = $('#app');
  if (app && !app.classList.contains('hidden')) {
    app.classList.remove('in');
    _shellTransitionTimer = setTimeout(() => {
      _shellTransitionTimer = null;
      app.classList.add('hidden');
    }, 320);
  }
  if (lg) {
    lg.classList.remove('hidden', 'out');
  }
}

async function login() {
  const errEl = $('#loginErr');
  const btn = $('#loginSubmitBtn');
  if (errEl) errEl.textContent = '';
  if (btn) btn.disabled = true;
  try {
    await API.login($('#pw').value);
    $('#pw').value = '';
    showApp();
  } catch (e) {
    if (errEl) errEl.textContent = e.message || '密码错误或登录失败';
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function logout() {
  stopAllPageTasks();
  try { await API.logout(); } catch (_) {}
  showLogin();
}

const LOADERS = {
  overview: () => typeof loadOverview === 'function' && loadOverview(),
  personal: () => typeof loadPersonalCenter === 'function' && loadPersonalCenter(),
  public: () => typeof loadPublicService === 'function' && loadPublicService(),
  engine: () => typeof loadEngineCenter === 'function' && loadEngineCenter(),
  models: () => typeof loadModels === 'function' && loadModels(),
  nodes: () => typeof loadNodes === 'function' && loadNodes(),
  diagnostics: () => typeof loadDiagnosticsCenter === 'function' && loadDiagnosticsCenter(),
  system: () => typeof loadSystemCenter === 'function' && loadSystemCenter(),
};

const TAB_SWITCHERS = {
  personal: tab => typeof switchPersonalTab === 'function' && switchPersonalTab(tab),
  public: tab => typeof switchPublicTab === 'function' && switchPublicTab(tab),
  engine: tab => typeof switchEngineTab === 'function' && switchEngineTab(tab),
  nodes: tab => typeof switchNodesTab === 'function' && switchNodesTab(tab),
  models: tab => typeof switchModelsTab === 'function' && switchModelsTab(tab),
  diagnostics: tab => typeof switchDiagnosticsTab === 'function' && switchDiagnosticsTab(tab),
  system: tab => typeof switchSystemTab === 'function' && switchSystemTab(tab),
};

function resolveNavigationTarget(rawPage, instantOrOpts) {
  const isObj = instantOrOpts && typeof instantOrOpts === 'object';
  const instant = isObj ? !!instantOrOpts.instant : !!instantOrOpts;
  let targetPage = String(rawPage || '').trim();
  let targetTab = isObj && instantOrOpts.tab ? String(instantOrOpts.tab) : '';

  if (Object.prototype.hasOwnProperty.call(LEGACY_PAGE_ALIASES, targetPage)) {
    const mapped = LEGACY_PAGE_ALIASES[targetPage];
    targetPage = mapped.page;
    if (!targetTab) targetTab = mapped.tab;
  }
  if (!targetPage || !$('#page-' + targetPage)) {
    targetPage = 'overview';
    targetTab = '';
  }
  return { page: targetPage, tab: targetTab, instant };
}

function go(rawPage, instantOrOpts) {
  const resolved = resolveNavigationTarget(rawPage, instantOrOpts);
  const page = resolved.page;
  const targetTab = resolved.tab;
  const instant = resolved.instant;

  if (curPage && curPage !== page && typeof AdminDirty !== 'undefined' && AdminDirty.isDirty(curPage)) {
    showConfirm({
      title: '未保存更改',
      message: '当前页面有未保存的更改，离开后将丢失。确认离开吗？',
      confirmText: '放弃并离开',
      danger: true,
    }, () => {
      AdminDirty.clear(curPage);
      go(page, { instant, tab: targetTab });
    });
    return;
  }

  if (typeof document !== 'undefined') {
    document.title = PAGE_TITLES[page] || '管理控制台 · Gemini Platform Proxy';
  }

  if (curPage === page && targetTab && TAB_SWITCHERS[page]) {
    TAB_SWITCHERS[page](targetTab);
    return;
  }

  if (curPage && curPage !== page) {
    stopAllPageTasks();
  }

  $$('nav button[data-page]').forEach(b => {
    const active = b.dataset.page === page;
    b.classList.toggle('active', active);
    if (active) b.setAttribute('aria-current', 'page');
    else b.removeAttribute('aria-current');
  });

  const next = $('#page-' + page);
  curPage = page;
  void instant;

  $$('main section').forEach(s => {
    if (s !== next) s.classList.add('hidden');
  });
  if (targetTab && TAB_SWITCHERS[page]) {
    TAB_SWITCHERS[page](targetTab);
  }
  if (next) next.classList.remove('hidden');
  const scroller = $('.main-content');
  if (scroller) scroller.scrollTop = 0;
  if (typeof AdminDirty !== 'undefined') AdminDirty.syncBar(page);
  if (LOADERS[page]) LOADERS[page]();
}

function toggleMenu() {
  const side = $('#adminSidebar') || $('aside');
  const overlay = $('#menuOverlay');
  const btn = $('#menuBtn');
  if (!side) return;
  const open = side.classList.toggle('open');
  if (overlay) overlay.classList.toggle('open', open);
  if (btn) btn.setAttribute('aria-expanded', open ? 'true' : 'false');
}

function closeMenu() {
  const side = $('#adminSidebar') || $('aside');
  const overlay = $('#menuOverlay');
  const btn = $('#menuBtn');
  if (side) side.classList.remove('open');
  if (overlay) overlay.classList.remove('open');
  if (btn) btn.setAttribute('aria-expanded', 'false');
}

function showChangePasswordModal() {
  const dlg = $('#changePasswordModal');
  if (!dlg) return;
  $('#oldPwInput').value = '';
  $('#newPwInput').value = '';
  $('#confirmPwInput').value = '';
  $('#changePwErr').textContent = '';
  if (typeof dlg.showModal === 'function') {
    if (!dlg.open) dlg.showModal();
  } else {
    dlg.classList.remove('hidden');
  }
}

function closeChangePasswordModal() {
  const dlg = $('#changePasswordModal');
  if (!dlg) return;
  if (typeof dlg.close === 'function') {
    if (dlg.open) dlg.close();
  } else {
    dlg.classList.add('hidden');
  }
}

async function submitChangePassword() {
  const oldPw = $('#oldPwInput').value;
  const newPw = $('#newPwInput').value;
  const confirmPw = $('#confirmPwInput').value;
  const errEl = $('#changePwErr');

  if (!oldPw) { errEl.textContent = '请输入当前密码'; return; }
  if (newPw.length < 6) { errEl.textContent = '新密码长度至少需要 6 个字符'; return; }
  if (newPw !== confirmPw) { errEl.textContent = '两次输入的新密码不一致'; return; }

  errEl.textContent = '';
  try {
    await API.changePassword(oldPw, newPw);
    closeChangePasswordModal();
    toast('密码修改成功，请使用新密码重新登录', 'ok');
    setTimeout(() => { logout(); }, 1000);
  } catch (e) {
    errEl.textContent = e.message || '修改密码失败';
  }
}

(function wireShellEvents() {
  const loginForm = $('#loginForm');
  if (loginForm) {
    loginForm.addEventListener('submit', (e) => {
      e.preventDefault();
      login();
    });
  } else {
    const pw = $('#pw');
    if (pw) pw.addEventListener('keydown', (e) => { if (e.key === 'Enter') login(); });
  }

  const pwToggle = $('#pwToggleBtn');
  if (pwToggle) {
    pwToggle.addEventListener('click', () => {
      const pw = $('#pw');
      if (!pw) return;
      const show = pw.type === 'password';
      pw.type = show ? 'text' : 'password';
      pwToggle.textContent = show ? '隐' : '显';
      pwToggle.setAttribute('aria-pressed', show ? 'true' : 'false');
    });
  }

  const menuBtn = $('#menuBtn');
  if (menuBtn) menuBtn.addEventListener('click', toggleMenu);

  $$('nav button[data-page]').forEach(b => {
    b.addEventListener('click', () => {
      closeMenu();
      go(b.dataset.page);
    });
  });

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') closeMenu();
    if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S')) {
      const app = $('#app');
      if (!app || app.classList.contains('hidden')) return;
      if (document.querySelector('dialog[open]')) return;
      if (
        curPage &&
        typeof AdminDirty !== 'undefined' &&
        AdminDirty._handlers &&
        AdminDirty._handlers[curPage] &&
        (typeof AdminDirty.shouldShowBar !== 'function' || AdminDirty.shouldShowBar(curPage) || AdminDirty.isDirty(curPage))
      ) {
        e.preventDefault();
        AdminDirty.save(curPage);
      }
    }
  });

  document.addEventListener('click', (e) => {
    const target = e.target && e.target.closest
      ? e.target.closest('#sidebarSaveBtn, #sidebarDiscardBtn, [data-dirty-save], [data-dirty-discard]')
      : null;
    if (!target || typeof AdminDirty === 'undefined') return;
    const page = curPage;
    if (!page) return;
    if (target.id === 'sidebarSaveBtn' || target.hasAttribute('data-dirty-save')) {
      AdminDirty.save(page);
    } else if (target.id === 'sidebarDiscardBtn' || target.hasAttribute('data-dirty-discard')) {
      AdminDirty.discard(page);
    }
  });

  window.addEventListener('beforeunload', (e) => {
    if (typeof AdminDirty !== 'undefined' && AdminDirty.anyDirty()) {
      e.preventDefault();
      e.returnValue = '';
    }
  });
})();

(async () => {
  try {
    const r = await API.checkAuth();
    if (r && r.timezone && typeof setAppTimezone === 'function') {
      setAppTimezone(r.timezone, r.timezone_label);
      _appTimezoneSyncedFromServer = true;
    }
    if (typeof initAppearanceFromAuth === 'function') initAppearanceFromAuth(r);
    if (r.authenticated) {
      showApp();
    } else {
      showLogin();
    }
  } catch (_) {
    showLogin();
  }
})();
