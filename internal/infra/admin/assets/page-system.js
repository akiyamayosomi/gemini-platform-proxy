// 外观与安全：界面样式、后台访问路径与管理员密码

let curSystemTab = 'appearance';
let curSavedAdminPath = '';
let systemSecurityDirty = false;
let systemSecurityBound = false;

function markSystemSecurityDirty(flag = true) {
  systemSecurityDirty = !!flag;
  if (typeof window !== 'undefined') {
    window.hasUnsavedSystem = systemSecurityDirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('system');
  }
}

function registerSystemDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('system', {
      isDirty: () => !!(systemSecurityDirty || (typeof window !== 'undefined' && window.hasUnsavedSystem)),
      clear: () => {
        systemSecurityDirty = false;
        if (typeof window !== 'undefined') window.hasUnsavedSystem = false;
      },
      save: () => {
        if (systemSecurityDirty || curSystemTab === 'security') {
          return saveAdminPath();
        }
        if (typeof flushAppearanceSettings === 'function') {
          return flushAppearanceSettings();
        }
        return true;
      },
      discard: async () => {
        await loadSystemSecurity();
        if (typeof loadAppearance === 'function') await loadAppearance();
      },
      label: '后台访问路径有未保存更改',
    });
  }
}

function detectAdminPathFromLocation() {
  if (typeof window === 'undefined' || !window.location || !window.location.pathname) return '';
  const seg = String(window.location.pathname).split('/').filter(Boolean)[0] || '';
  return /^[A-Za-z0-9]{16}$/.test(seg) ? seg : '';
}

function updateAdminPathPreview() {
  const input = $('#sysAdminPath');
  const preview = $('#sysAdminPathPreview');
  if (!preview) return;
  const origin = (typeof window !== 'undefined' && window.location && window.location.origin)
    ? window.location.origin
    : '';
  const val = input ? String(input.value || '').trim() : '';
  preview.textContent = val ? `${origin}/${val}/` : `${origin}/(16位路径)/`;
}

function generateRandomAdminPath() {
  const alphabet = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789';
  let out = '';
  const cryptoObj = typeof crypto !== 'undefined'
    ? crypto
    : (typeof globalThis !== 'undefined' && globalThis.crypto ? globalThis.crypto : null);
  if (cryptoObj && typeof cryptoObj.getRandomValues === 'function') {
    const bytes = new Uint8Array(32);
    while (out.length < 16) {
      cryptoObj.getRandomValues(bytes);
      for (let i = 0; i < bytes.length && out.length < 16; i++) {
        if (bytes[i] < 248) {
          out += alphabet[bytes[i] % 62];
        }
      }
    }
  } else {
    for (let i = 0; i < 16; i++) {
      out += alphabet[Math.floor(Math.random() * alphabet.length)];
    }
  }
  const input = $('#sysAdminPath');
  if (input) input.value = out;
  updateAdminPathPreview();
  markSystemSecurityDirty(out !== curSavedAdminPath);
  return out;
}

function copyAdminPathUrl(btn) {
  const preview = $('#sysAdminPathPreview');
  const url = preview ? String(preview.textContent || '').trim() : '';
  if (!url) return;
  if (typeof copyText === 'function') copyText(url, btn);
}

function bindSystemSecurityListeners() {
  if (systemSecurityBound) return;
  const input = $('#sysAdminPath');
  if (!input || typeof input.addEventListener !== 'function') return;
  systemSecurityBound = true;
  input.addEventListener('input', () => {
    updateAdminPathPreview();
    markSystemSecurityDirty(String(input.value || '').trim() !== curSavedAdminPath);
  });
}

async function loadSystemSecurity() {
  bindSystemSecurityListeners();
  let pathVal = detectAdminPathFromLocation();
  if (API.settings && typeof API.settings.get === 'function') {
    try {
      const res = await API.settings.get();
      const s = (res && (res.settings || res)) || {};
      if (typeof s.admin_path === 'string' && s.admin_path.trim()) {
        pathVal = s.admin_path.trim();
      }
    } catch (_) {}
  }
  curSavedAdminPath = pathVal;
  const input = $('#sysAdminPath');
  if (input) input.value = pathVal;
  updateAdminPathPreview();
  markSystemSecurityDirty(false);
}

function navigateToNewAdminPath(newPath) {
  const targetUrl = '/' + newPath + '/';
  if (typeof window !== 'undefined' && window.location) {
    if (typeof window.location.assign === 'function') {
      window.location.assign(targetUrl);
    } else {
      window.location.href = targetUrl;
    }
  }
}

async function saveAdminPath(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const input = $('#sysAdminPath');
  const nextPath = input ? String(input.value || '').trim() : '';
  if (!/^[A-Za-z0-9]{16}$/.test(nextPath)) {
    toast('后台访问路径必须为 16 位英文字母或数字', 'err');
    return false;
  }
  if (curSavedAdminPath && nextPath === curSavedAdminPath) {
    markSystemSecurityDirty(false);
    toast('后台访问路径未变更', 'ok');
    return true;
  }

  const executeSave = async () => {
    try {
      await API.settings.put({ admin_path: nextPath });
      curSavedAdminPath = nextPath;
      markSystemSecurityDirty(false);
      toast('后台访问路径已更新，正在跳转…', 'ok');
      navigateToNewAdminPath(nextPath);
      return true;
    } catch (e) {
      toast('修改后台访问路径失败: ' + e.message, 'err');
      return false;
    }
  };

  if (typeof showConfirm === 'function') {
    return new Promise((resolve) => {
      showConfirm({
        title: '修改后台访问路径',
        message: `确认将后台访问路径修改为 /${nextPath}/ 吗？保存后原路径立即失效，浏览器将自动跳转至新地址。`,
        confirmText: '确认修改并跳转',
        danger: true,
      }, async () => {
        resolve(await executeSave());
      }, () => resolve(false));
    });
  }
  return executeSave();
}

function switchSystemTab(tab) {
  const next = tab === 'security' ? 'security' : 'appearance';
  if (curSystemTab === 'appearance' && next !== 'appearance' && typeof closeColorPalette === 'function') {
    closeColorPalette();
  }
  curSystemTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-stab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.stab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    appearance: '#systemTabAppearance',
    security: '#systemTabSecurity',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (next === 'security') {
    loadSystemSecurity();
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('system');
  }
}

async function loadSystemCenter() {
  registerSystemDirtyHandler();
  bindSystemSecurityListeners();
  switchSystemTab(curSystemTab);
  if (typeof loadAppearance === 'function') {
    await loadAppearance();
  }
  if (curSystemTab === 'security') {
    await loadSystemSecurity();
  }
}

registerSystemDirtyHandler();
