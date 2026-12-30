// 外观与安全：界面样式、系统时区、后台访问路径与管理员密码

const SYSTEM_TIMEZONE_PRESETS = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Taipei',
  'Asia/Singapore',
  'Asia/Tokyo',
  'UTC',
  'Europe/London',
  'America/New_York',
  'America/Los_Angeles',
];
const SYSTEM_TIMEZONE_CUSTOM_VALUE = '__custom__';

let curSystemTab = 'appearance';
let curSavedAdminPath = '';
let curSavedTimezone = 'Asia/Shanghai';
let systemAdminPathDirty = false;
let systemTimezoneDirty = false;
let systemSecurityDirty = false;
let systemSecurityBound = false;
let systemTimezoneClockTimer = null;

function syncSystemSecurityDirtyState() {
  systemSecurityDirty = !!(systemAdminPathDirty || systemTimezoneDirty);
  if (typeof window !== 'undefined') {
    window.hasUnsavedSystem = systemSecurityDirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('system');
  }
}

function markSystemSecurityDirty(flag = true) {
  systemAdminPathDirty = !!flag;
  syncSystemSecurityDirtyState();
}

function markSystemTimezoneDirty(flag = true) {
  systemTimezoneDirty = !!flag;
  syncSystemSecurityDirtyState();
}

function validateSystemTimezoneName(tzName) {
  const clean = String(tzName ?? '').trim();
  if (!clean || clean.toLowerCase() === 'local') return false;
  if (typeof isValidAppTimezone === 'function') {
    return isValidAppTimezone(clean);
  }
  try {
    const dtf = new Intl.DateTimeFormat('en-US', { timeZone: clean });
    return !!(dtf && dtf.resolvedOptions && dtf.resolvedOptions().timeZone);
  } catch (_) {
    return false;
  }
}

function getSelectedSystemTimezoneValue() {
  const presetEl = $('#sysTimezonePreset');
  const customEl = $('#sysTimezoneCustom');
  const presetVal = presetEl ? String(presetEl.value || '').trim() : '';
  if (presetVal === SYSTEM_TIMEZONE_CUSTOM_VALUE) {
    return customEl ? String(customEl.value || '').trim() : '';
  }
  return presetVal || curSavedTimezone || 'Asia/Shanghai';
}

function formatTimezonePreviewClock(tzName) {
  const nowMs = Date.now();
  if (typeof formatAppDateTime === 'function') {
    return formatAppDateTime(nowMs, { timeZone: tzName, unit: 'ms' });
  }
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: tzName,
      year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
    }).formatToParts(new Date(nowMs));
    const m = Object.fromEntries(parts.map(p => [p.type, p.value]));
    const hr = m.hour === '24' ? '00' : m.hour;
    return `${m.year}-${m.month}-${m.day} ${hr}:${m.minute}:${m.second}`;
  } catch (_) {
    return '-';
  }
}

function formatTimezonePreviewOffset(tzName) {
  if (typeof computeTimezoneOffsetLabel === 'function') {
    return computeTimezoneOffsetLabel(tzName, Date.now());
  }
  try {
    const parts = new Intl.DateTimeFormat('en-US', {
      timeZone: tzName,
      timeZoneName: 'shortOffset',
    }).formatToParts(new Date());
    const p = parts.find(item => item.type === 'timeZoneName');
    const raw = p ? String(p.value || '').trim() : '';
    if (!raw || raw === 'GMT' || raw === 'UTC' || raw === 'GMT+0' || raw === 'GMT-0') return 'UTC';
    return raw.replace(/^GMT/i, 'UTC');
  } catch (_) {
    return '-';
  }
}

function updateSystemTimezonePreview() {
  const presetEl = $('#sysTimezonePreset');
  const customWrap = $('#sysTimezoneCustomWrap');
  const previewTimeEl = $('#sysTimezonePreviewTime');
  const previewOffsetEl = $('#sysTimezonePreviewOffset');
  const errEl = $('#sysTimezoneError');
  const saveBtn = $('#btnSaveSystemTimezone');

  const isCustom = !!(presetEl && presetEl.value === SYSTEM_TIMEZONE_CUSTOM_VALUE);
  if (customWrap && customWrap.classList) {
    customWrap.classList.toggle('hidden', !isCustom);
  }

  const candidate = getSelectedSystemTimezoneValue();
  const valid = validateSystemTimezoneName(candidate);

  if (valid) {
    if (previewTimeEl) previewTimeEl.textContent = formatTimezonePreviewClock(candidate);
    if (previewOffsetEl) {
      previewOffsetEl.textContent = formatTimezonePreviewOffset(candidate);
      if (previewOffsetEl.classList) {
        previewOffsetEl.classList.add('pill-ok');
        previewOffsetEl.classList.remove('pill-err', 'pill-dim');
      }
    }
    if (errEl) errEl.textContent = '';
    if (saveBtn) saveBtn.disabled = false;
  } else {
    if (previewTimeEl) previewTimeEl.textContent = '无效时区';
    if (previewOffsetEl) {
      previewOffsetEl.textContent = '非法';
      if (previewOffsetEl.classList) {
        previewOffsetEl.classList.add('pill-err');
        previewOffsetEl.classList.remove('pill-ok', 'pill-dim');
      }
    }
    if (errEl) {
      errEl.textContent = !candidate
        ? '请输入合法的 IANA 时区名称（例如 Asia/Shanghai、Europe/Berlin、America/New_York）'
        : `时区「${candidate}」无效，请输入合法的 IANA 时区名（禁止使用 Local）`;
    }
    if (saveBtn) saveBtn.disabled = true;
  }
  return valid;
}

function stopSystemTimezoneClock() {
  if (systemTimezoneClockTimer) {
    clearTimeout(systemTimezoneClockTimer);
    systemTimezoneClockTimer = null;
  }
}

function startSystemTimezoneClock() {
  stopSystemTimezoneClock();
  if (typeof setTimeout !== 'function') return;
  const panel = $('#systemTabSecurity');
  if (panel && panel.classList && panel.classList.contains('hidden')) return;
  if (curSystemTab !== 'security') return;
  if (typeof document !== 'undefined' && document.hidden) return;
  const schedule = () => {
    if (curSystemTab !== 'security') {
      stopSystemTimezoneClock();
      return;
    }
    const secPanel = $('#systemTabSecurity');
    if (secPanel && secPanel.classList && secPanel.classList.contains('hidden')) {
      stopSystemTimezoneClock();
      return;
    }
    updateSystemTimezonePreview();
    systemTimezoneClockTimer = setTimeout(schedule, 1000);
  };
  systemTimezoneClockTimer = setTimeout(schedule, 1000);
}

function applySystemTimezoneControls(tzName) {
  const clean = validateSystemTimezoneName(tzName) ? String(tzName).trim() : 'Asia/Shanghai';
  curSavedTimezone = clean;
  const presetEl = $('#sysTimezonePreset');
  const customEl = $('#sysTimezoneCustom');
  if (presetEl) {
    if (SYSTEM_TIMEZONE_PRESETS.includes(clean)) {
      presetEl.value = clean;
      if (customEl) customEl.value = '';
    } else {
      presetEl.value = SYSTEM_TIMEZONE_CUSTOM_VALUE;
      if (customEl) customEl.value = clean;
    }
  }
  updateSystemTimezonePreview();
  markSystemTimezoneDirty(false);
}

async function saveSystemTimezone(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const nextTz = getSelectedSystemTimezoneValue();
  if (!validateSystemTimezoneName(nextTz)) {
    updateSystemTimezonePreview();
    toast('请输入合法的 IANA 时区名称', 'err');
    return false;
  }
  if (curSavedTimezone && nextTz === curSavedTimezone) {
    markSystemTimezoneDirty(false);
    if (typeof setAppTimezone === 'function') {
      setAppTimezone(nextTz);
    }
    toast('系统时区未变更', 'ok');
    return true;
  }
  const btn = $('#btnSaveSystemTimezone');
  if (btn) btn.disabled = true;
  try {
    const res = await API.settings.put({ timezone: nextTz });
    const resolvedTz = (res && typeof res.timezone === 'string' && res.timezone.trim()) ? res.timezone.trim() : nextTz;
    const resolvedLabel = (res && typeof res.timezone_label === 'string' && res.timezone_label.trim()) ? res.timezone_label.trim() : '';
    curSavedTimezone = resolvedTz;
    if (typeof setAppTimezone === 'function') {
      setAppTimezone(resolvedTz, resolvedLabel);
    }
    applySystemTimezoneControls(resolvedTz);
    const displayLabel = resolvedLabel || formatTimezonePreviewOffset(resolvedTz);
    toast(`系统时区已更新为 ${resolvedTz}（${displayLabel}），并已立即生效`, 'ok');
    return true;
  } catch (e) {
    toast('保存系统时区失败: ' + ((e && e.message) || '未知错误'), 'err');
    return false;
  } finally {
    updateSystemTimezonePreview();
  }
}

function registerSystemDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('system', {
      isDirty: () => !!(systemSecurityDirty || (typeof window !== 'undefined' && window.hasUnsavedSystem)),
      clear: () => {
        systemAdminPathDirty = false;
        systemTimezoneDirty = false;
        systemSecurityDirty = false;
        if (typeof window !== 'undefined') window.hasUnsavedSystem = false;
      },
      save: async () => {
        const tzChanged = !!(systemTimezoneDirty || (curSystemTab === 'security' && getSelectedSystemTimezoneValue() !== curSavedTimezone));
        const inputEl = $('#sysAdminPath');
        const pathChanged = !!(systemAdminPathDirty || (curSystemTab === 'security' && inputEl && String(inputEl.value || '').trim() !== curSavedAdminPath));
        if (tzChanged) {
          const okTz = await saveSystemTimezone();
          if (!okTz) return false;
        }
        if (pathChanged) {
          return saveAdminPath();
        }
        if (tzChanged) {
          return true;
        }
        if (curSystemTab === 'security') {
          toast('常规与安全设置未变更', 'ok');
          return true;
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
      label: '常规与安全有未保存更改',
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
  const presetEl = $('#sysTimezonePreset');
  const customEl = $('#sysTimezoneCustom');
  if (!input && !presetEl) return;
  systemSecurityBound = true;
  if (input && typeof input.addEventListener === 'function') {
    input.addEventListener('input', () => {
      updateAdminPathPreview();
      markSystemSecurityDirty(String(input.value || '').trim() !== curSavedAdminPath);
    });
  }
  const onTimezoneInput = () => {
    updateSystemTimezonePreview();
    markSystemTimezoneDirty(getSelectedSystemTimezoneValue() !== curSavedTimezone);
  };
  if (presetEl && typeof presetEl.addEventListener === 'function') {
    presetEl.addEventListener('change', onTimezoneInput);
  }
  if (customEl && typeof customEl.addEventListener === 'function') {
    customEl.addEventListener('input', onTimezoneInput);
  }
}

async function loadSystemSecurity() {
  bindSystemSecurityListeners();
  let pathVal = detectAdminPathFromLocation();
  let tzVal = typeof getAppTimezone === 'function' ? getAppTimezone() : 'Asia/Shanghai';
  let tzLabel = '';
  if (API.settings && typeof API.settings.get === 'function') {
    try {
      const res = await API.settings.get();
      const s = (res && (res.settings || res)) || {};
      if (typeof s.admin_path === 'string' && s.admin_path.trim()) {
        pathVal = s.admin_path.trim();
      }
      if (typeof s.timezone === 'string' && s.timezone.trim()) {
        tzVal = s.timezone.trim();
      }
      if (typeof s.timezone_label === 'string' && s.timezone_label.trim()) {
        tzLabel = s.timezone_label.trim();
      }
    } catch (_) {}
  }
  if (typeof setAppTimezone === 'function') {
    setAppTimezone(tzVal, tzLabel);
  }
  curSavedAdminPath = pathVal;
  const input = $('#sysAdminPath');
  if (input) input.value = pathVal;
  updateAdminPathPreview();
  applySystemTimezoneControls(tzVal);
  systemAdminPathDirty = false;
  systemTimezoneDirty = false;
  syncSystemSecurityDirtyState();
  startSystemTimezoneClock();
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
  if (next !== 'security') {
    stopSystemTimezoneClock();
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
  let securityPromise = null;
  if (next === 'security') {
    securityPromise = loadSystemSecurity();
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('system');
  }
  return securityPromise;
}

async function loadSystemCenter() {
  registerSystemDirtyHandler();
  bindSystemSecurityListeners();
  const securityPromise = switchSystemTab(curSystemTab);
  if (typeof loadAppearance === 'function') {
    await loadAppearance();
  }
  if (securityPromise && typeof securityPromise.then === 'function') {
    await securityPromise;
  }
}

registerSystemDirtyHandler();
