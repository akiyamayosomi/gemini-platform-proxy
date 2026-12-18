// 外观设置、背景预设与调色板交互

const appearancePresetRegistry = {};
const activePaletteDragCleanups = new Set();

const DEFAULT_GLASS_METRICS = {
  veil_opacity: 67,
  card_opacity: 67,
  glass_blur: 0,
  bg_brightness: 100,
  bg_saturate: 100,
  bg_blur: 0,
  card_radius: 16,
  bg_zoom: 100,
  bg_offset_x: 0,
  bg_offset_y: 0,
  bg_size: 'cover',
  bg_position_x: 'center',
  bg_position: 'center',
};

function clampInt(val, min, max, fallback) {
  const n = parseInt(String(val ?? ''), 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function syncRangeControl(sliderEl, numVal, unitSuffix) {
  if (!sliderEl) return;
  sliderEl.value = String(numVal);
  if (sliderEl.style && typeof sliderEl.style.setProperty === 'function') {
    sliderEl.style.setProperty('--attr-min', sliderEl.min || '0');
    sliderEl.style.setProperty('--attr-max', sliderEl.max || '100');
    sliderEl.style.setProperty('--control-value', String(numVal));
  }
  if (typeof sliderEl.setAttribute === 'function') {
    sliderEl.setAttribute('aria-valuetext', String(numVal) + (unitSuffix || ''));
  }
}

function applyGlassMetricsToRoot(src) {
  const s = src && typeof src === 'object' ? src : {};
  const veil = clampInt(s.veil_opacity, 0, 90, DEFAULT_GLASS_METRICS.veil_opacity);
  const card = clampInt(s.card_opacity, 10, 95, DEFAULT_GLASS_METRICS.card_opacity);
  const blur = clampInt(s.glass_blur, 0, 40, DEFAULT_GLASS_METRICS.glass_blur);
  const bgBrightness = clampInt(s.bg_brightness, 20, 150, DEFAULT_GLASS_METRICS.bg_brightness);
  const bgSaturate = clampInt(s.bg_saturate, 0, 180, DEFAULT_GLASS_METRICS.bg_saturate);
  const bgBlur = clampInt(s.bg_blur, 0, 24, DEFAULT_GLASS_METRICS.bg_blur);
  const cardRadius = clampInt(s.card_radius, 8, 28, DEFAULT_GLASS_METRICS.card_radius);
  const bgZoom = clampInt(s.bg_zoom, 50, 250, DEFAULT_GLASS_METRICS.bg_zoom);
  const bgOffsetX = clampInt(s.bg_offset_x, -50, 50, DEFAULT_GLASS_METRICS.bg_offset_x);
  const bgOffsetY = clampInt(s.bg_offset_y, -50, 50, DEFAULT_GLASS_METRICS.bg_offset_y);
  const bgSize = s.bg_size === 'contain' ? 'contain' : 'cover';
  const bgPositionX = (s.bg_position_x === 'left' || s.bg_position_x === 'right') ? s.bg_position_x : 'center';
  const bgPosition = (s.bg_position === 'top' || s.bg_position === 'bottom') ? s.bg_position : 'center';

  currentAppearanceSettings.veil_opacity = veil;
  currentAppearanceSettings.card_opacity = card;
  currentAppearanceSettings.glass_blur = blur;
  currentAppearanceSettings.bg_brightness = bgBrightness;
  currentAppearanceSettings.bg_saturate = bgSaturate;
  currentAppearanceSettings.bg_blur = bgBlur;
  currentAppearanceSettings.card_radius = cardRadius;
  currentAppearanceSettings.bg_zoom = bgZoom;
  currentAppearanceSettings.bg_offset_x = bgOffsetX;
  currentAppearanceSettings.bg_offset_y = bgOffsetY;
  currentAppearanceSettings.bg_size = bgSize;
  currentAppearanceSettings.bg_position_x = bgPositionX;
  currentAppearanceSettings.bg_position = bgPosition;

  if (typeof document !== 'undefined' && document.documentElement && document.documentElement.style) {
    const rootStyle = document.documentElement.style;
    rootStyle.setProperty('--veil-alpha', (veil / 100).toFixed(2));
    rootStyle.setProperty('--card-alpha', (card / 100).toFixed(2));
    rootStyle.setProperty('--glass-blur', blur + 'px');
    rootStyle.setProperty('--bg-brightness', (bgBrightness / 100).toFixed(2));
    rootStyle.setProperty('--bg-saturate', (bgSaturate / 100).toFixed(2));
    rootStyle.setProperty('--bg-blur', bgBlur + 'px');
    rootStyle.setProperty('--bg-zoom', String(bgZoom / 100));
    rootStyle.setProperty('--bg-offset-x', bgOffsetX + '%');
    rootStyle.setProperty('--bg-offset-y', bgOffsetY + '%');
    rootStyle.setProperty('--bg-scale', ((bgZoom / 100) * (bgBlur > 0 ? 1.03 : 1)).toFixed(4));
    rootStyle.setProperty('--radius', cardRadius + 'px');
    rootStyle.setProperty('--bg-size', bgSize);
    rootStyle.setProperty('--bg-pos-x', bgPositionX);
    rootStyle.setProperty('--bg-pos-y', bgPosition);
    rootStyle.setProperty('--bg-pos', bgPositionX + ' ' + bgPosition);
  }

  const getEl = id => (typeof document !== 'undefined' && typeof document.getElementById === 'function') ? document.getElementById(id) : null;
  syncRangeControl(getEl('sliderVeilOpacity'), veil, '%');
  syncRangeControl(getEl('sliderCardOpacity'), card, '%');
  syncRangeControl(getEl('sliderGlassBlur'), blur, 'px');
  syncRangeControl(getEl('sliderBgBrightness'), bgBrightness, '%');
  syncRangeControl(getEl('sliderBgSaturate'), bgSaturate, '%');
  syncRangeControl(getEl('sliderBgBlur'), bgBlur, 'px');
  syncRangeControl(getEl('sliderCardRadius'), cardRadius, 'px');
  syncRangeControl(getEl('sliderBgZoom'), bgZoom, '%');
  syncRangeControl(getEl('sliderBgOffsetX'), bgOffsetX, '%');
  syncRangeControl(getEl('sliderBgOffsetY'), bgOffsetY, '%');

  const vEl = getEl('valVeilOpacity');
  const cEl = getEl('valCardOpacity');
  const bEl = getEl('valGlassBlur');
  const bbEl = getEl('valBgBrightness');
  const bsEl = getEl('valBgSaturate');
  const bblEl = getEl('valBgBlur');
  const crEl = getEl('valCardRadius');
  const bzEl = getEl('valBgZoom');
  const boxEl = getEl('valBgOffsetX');
  const boyEl = getEl('valBgOffsetY');
  if (vEl) vEl.textContent = veil + '%';
  if (cEl) cEl.textContent = card + '%';
  if (bEl) bEl.textContent = blur + 'px';
  if (bbEl) bbEl.textContent = bgBrightness + '%';
  if (bsEl) bsEl.textContent = bgSaturate + '%';
  if (bblEl) bblEl.textContent = bgBlur + 'px';
  if (crEl) crEl.textContent = cardRadius + 'px';
  if (bzEl) bzEl.textContent = bgZoom + '%';
  if (boxEl) boxEl.textContent = bgOffsetX + '%';
  if (boyEl) boyEl.textContent = bgOffsetY + '%';

  const sizeEl = getEl('selectBgSize');
  if (sizeEl) sizeEl.value = bgSize;
  const posXEl = getEl('selBgPositionX') || getEl('selectBgPositionX');
  if (posXEl) posXEl.value = bgPositionX;
  const posEl = getEl('selBgPosition') || getEl('selectBgPosition');
  if (posEl) posEl.value = bgPosition;

  return {
    veil_opacity: veil,
    card_opacity: card,
    glass_blur: blur,
    bg_brightness: bgBrightness,
    bg_saturate: bgSaturate,
    bg_blur: bgBlur,
    card_radius: cardRadius,
    bg_zoom: bgZoom,
    bg_offset_x: bgOffsetX,
    bg_offset_y: bgOffsetY,
    bg_size: bgSize,
    bg_position_x: bgPositionX,
    bg_position: bgPosition,
  };
}

function onGlassSliderInput() {
  const sVeil = $('#sliderVeilOpacity');
  const sCard = $('#sliderCardOpacity');
  const sBlur = $('#sliderGlassBlur');
  const sBright = $('#sliderBgBrightness');
  const sSat = $('#sliderBgSaturate');
  const sBgBlur = $('#sliderBgBlur');
  const sRadius = $('#sliderCardRadius');
  const sBgZoom = $('#sliderBgZoom');
  const sBgOffsetX = $('#sliderBgOffsetX');
  const sBgOffsetY = $('#sliderBgOffsetY');
  const sSize = $('#selectBgSize');
  const pickVal = (el, fallback) => (el && el.value !== undefined && el.value !== '') ? el.value : fallback;
  const pickFirstSel = (sels, fallback) => {
    for (const sel of sels) {
      const el = $(sel);
      if (el && el.value !== undefined && el.value !== '') return el.value;
    }
    return fallback;
  };
  const next = applyGlassMetricsToRoot({
    veil_opacity: pickVal(sVeil, currentAppearanceSettings.veil_opacity),
    card_opacity: pickVal(sCard, currentAppearanceSettings.card_opacity),
    glass_blur: pickVal(sBlur, currentAppearanceSettings.glass_blur),
    bg_brightness: pickVal(sBright, currentAppearanceSettings.bg_brightness),
    bg_saturate: pickVal(sSat, currentAppearanceSettings.bg_saturate),
    bg_blur: pickVal(sBgBlur, currentAppearanceSettings.bg_blur),
    card_radius: pickVal(sRadius, currentAppearanceSettings.card_radius),
    bg_zoom: pickVal(sBgZoom, currentAppearanceSettings.bg_zoom),
    bg_offset_x: pickVal(sBgOffsetX, currentAppearanceSettings.bg_offset_x),
    bg_offset_y: pickVal(sBgOffsetY, currentAppearanceSettings.bg_offset_y),
    bg_size: pickVal(sSize, currentAppearanceSettings.bg_size),
    bg_position_x: pickFirstSel(['#selBgPositionX', '#selectBgPositionX'], currentAppearanceSettings.bg_position_x),
    bg_position: pickFirstSel(['#selBgPosition', '#selectBgPosition'], currentAppearanceSettings.bg_position),
  });
  saveAppearanceSettings(next);
}

async function resetGlassMetrics() {
  const defaults = applyGlassMetricsToRoot(DEFAULT_GLASS_METRICS);
  try {
    await API.settings.put(defaults);
    toast('已恢复默认样式', 'ok');
  } catch (e) {
    toast('恢复默认失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
  }
}

function syncFontSizeControls(rawFontSize) {
  const num = clampInt(rawFontSize, 12, 18, 14);
  const pxStr = num + 'px';
  currentAppearanceSettings.font_size = pxStr;
  if (typeof document !== 'undefined' && document.documentElement && document.documentElement.style) {
    document.documentElement.style.setProperty('--base-font-size', pxStr);
  }
  const fsEl = typeof document !== 'undefined' ? document.getElementById('currentFontSize') : null;
  if (fsEl) fsEl.textContent = pxStr;
  syncRangeControl(typeof document !== 'undefined' ? document.getElementById('sliderFontSize') : null, num, 'px');
  return pxStr;
}

function onFontSizeSliderInput(val) {
  const pxStr = syncFontSizeControls(val);
  saveAppearanceSettings({ font_size: pxStr });
}

function applyBg(v) {
  if (!v) return;
  document.documentElement.style.setProperty('--bg-img', v);
  if (typeof applyThemeColorFromBg === 'function') applyThemeColorFromBg(v);
}

function isSafeCssBgValue(val) {
  const s = String(val || '').trim();
  if (!s || /[;{}<>\r\n]/.test(s)) return false;
  const lower = s.toLowerCase();
  if (lower.includes('javascript:') || lower.includes('vbscript:') || lower.includes('expression(')) return false;
  if (lower.startsWith('url(')) {
    if (lower.includes('data:')) return false;
    return /^url\(\s*(['"]?)[^'"()\s]+\1\s*\)$/i.test(s);
  }
  if (lower.startsWith('linear-gradient(')) {
    return /^linear-gradient\([0-9a-zA-Z#%,.\s()-]+\)$/i.test(s);
  }
  return /^(#[0-9a-fA-F]{3,8}|rgba?\([0-9.,\s%]+\)|hsla?\([0-9.,\s%deg]+\)|[a-zA-Z]+)$/.test(s);
}

function syncFontColorButtonsUI(type) {
  const bAdapt = document.getElementById('btnColorAdaptive');
  const bSpec = document.getElementById('btnColorSpecified');
  const isSpec = type === 'specified';
  if (bAdapt) {
    bAdapt.classList.toggle('active', !isSpec);
    if (typeof bAdapt.setAttribute === 'function') bAdapt.setAttribute('aria-pressed', !isSpec ? 'true' : 'false');
  }
  if (bSpec) {
    bSpec.classList.toggle('active', isSpec);
    if (typeof bSpec.setAttribute === 'function') bSpec.setAttribute('aria-pressed', isSpec ? 'true' : 'false');
  }
}

// initAppearanceFromAuth 在登录状态校验后同步字号、主题色与背景图片。
function initAppearanceFromAuth(authResp) {
  const res = authResp && typeof authResp === 'object' ? authResp : null;
  if (res) {
    currentAppearanceSettings = Object.assign({}, currentAppearanceSettings, res);
    applyGlassMetricsToRoot(res);
    if (res.font_size) {
      syncFontSizeControls(res.font_size);
    }
    if (res.font_color_type) {
      syncFontColorButtonsUI(res.font_color_type);
    }
    if (res.font_color) {
      const fcBox = document.getElementById('fontColorBox');
      if (fcBox) fcBox.style.backgroundColor = res.font_color;
      if (res.font_color_type === 'specified') {
        if (typeof applySpecifiedThemeColor === 'function') {
          applySpecifiedThemeColor(res.font_color);
        }
      }
    }
    if (res.background_image && !res.background_image.includes('url') && !res.background_image.includes('gradient')) {
      const bgBox = document.getElementById('bgColorBox');
      if (bgBox) bgBox.style.backgroundColor = res.background_image;
    }
    const bg = res.background_display || res.background_image;
    if (bg) {
      if (!(typeof matchesServerTheme === 'function' && matchesServerTheme(bg))) {
        applyBg(bg);
      }
      return;
    }
  }
  try {
    const saved = localStorage.getItem('gpp_bg');
    if (saved && !(typeof matchesServerTheme === 'function' && matchesServerTheme(saved))) {
      applyBg(saved);
    }
  } catch (_) {}
}

function adjustFontSize(delta) {
  let size = parseInt(currentAppearanceSettings.font_size || '14', 10);
  if (isNaN(size)) size = 14;
  size += delta;
  if (size < 12) size = 12;
  if (size > 18) size = 18;
  const newSize = syncFontSizeControls(size);
  saveAppearanceSettings({ font_size: newSize });
}

function setFontColorType(type, event) {
  currentAppearanceSettings.font_color_type = type;
  syncFontColorButtonsUI(type);
  if (type === 'adaptive') {
    if (activeColorTarget === 'font') {
      closeColorPalette();
    }
    const bg = currentAppearanceSettings.background_display ||
      currentAppearanceSettings.background_image ||
      document.documentElement.style.getPropertyValue('--bg-img').trim();
    if (bg && typeof applyThemeColorFromBg === 'function') applyThemeColorFromBg(bg);
    saveAppearanceSettings({ font_color_type: 'adaptive' });
  } else {
    const seedColor = currentAppearanceSettings.font_color || '#F0BD5C';
    currentAppearanceSettings.font_color = seedColor;
    const fcBox = $('#fontColorBox');
    if (fcBox) fcBox.style.backgroundColor = seedColor;
    if (typeof applySpecifiedThemeColor === 'function') {
      applySpecifiedThemeColor(seedColor);
    }
    setActiveColorTarget('font', -1, seedColor, event || true);
    saveAppearanceSettings({ font_color_type: 'specified', font_color: seedColor });
  }
}

function setFontColor(color) {
  currentAppearanceSettings.font_color = color;
  currentAppearanceSettings.font_color_type = 'specified';
  syncFontColorButtonsUI('specified');
  if (typeof applySpecifiedThemeColor === 'function') {
    applySpecifiedThemeColor(color);
  }
  saveAppearanceSettings({ font_color: color, font_color_type: 'specified' });
}

function bindAccessibleButtonKeys(el, onActivate) {
  el.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      onActivate(e);
    } else if (e.key === ' ') {
      e.preventDefault();
    }
  });
  el.addEventListener('keyup', (e) => {
    if (e.key === ' ') {
      e.preventDefault();
      onActivate(e);
    }
  });
}

function renderPresetThumbs(presets, containerId, curBg, defaultCanDelete) {
  const container = $('#' + containerId);
  if (!container) return;
  const safePresets = Array.isArray(presets) ? presets.slice() : [];
  appearancePresetRegistry[containerId] = safePresets;
  container.textContent = '';
  const frag = document.createDocumentFragment();

  safePresets.forEach((p, idx) => {
    const val = String(p.val || '');
    const canDel = !!(defaultCanDelete || p.canDel);
    const isActive = val === curBg;
    const thumb = document.createElement('div');
    thumb.className = 'thumb' + (isActive ? ' active' : '');
    thumb.setAttribute('role', 'button');
    thumb.setAttribute('tabindex', '0');
    thumb.setAttribute('aria-label', '应用背景预设：' + (p.name || '未命名'));
    thumb.setAttribute('aria-pressed', isActive ? 'true' : 'false');
    thumb.title = p.name || '';
    thumb.dataset.bgContainer = containerId;
    thumb.dataset.bgIndex = String(idx);

    if (isSafeCssBgValue(val)) {
      if (val.toLowerCase().startsWith('url(')) {
        thumb.style.backgroundImage = val;
      } else {
        thumb.style.background = val;
      }
    }

    const activate = () => {
      const list = appearancePresetRegistry[containerId] || [];
      const item = list[idx];
      if (item && item.val) setBgAndSync(item.val);
    };
    thumb.addEventListener('click', activate);
    bindAccessibleButtonKeys(thumb, activate);

    if (canDel) {
      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'del-btn';
      delBtn.title = p.canDel ? '删除图片' : '删除预设';
      delBtn.setAttribute('aria-label', '删除' + (p.name || '预设'));
      delBtn.textContent = '×';
      delBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        const list = appearancePresetRegistry[containerId] || [];
        const item = list[idx];
        if (item && item.val) deletePreset(item.val, e);
      });
      thumb.appendChild(delBtn);
    }

    frag.appendChild(thumb);
  });

  container.appendChild(frag);
}

async function loadAppearance() {
  try {
    const data = await API.settings.get();
    if (data) {
      currentAppearanceSettings = data.settings || data;
      applyGlassMetricsToRoot(currentAppearanceSettings);
      const displayBg = currentAppearanceSettings.background_display;
      if (displayBg && !(typeof matchesServerTheme === 'function' && matchesServerTheme(displayBg))) {
        applyBg(displayBg);
      }
    }
  } catch (_) {}

  applyGlassMetricsToRoot(currentAppearanceSettings);
  syncFontSizeControls(currentAppearanceSettings.font_size || '14px');

  const presetsImg = [
    { name: '默认', val: "url('background.jpg')" }
  ];
  const presetsColor = [
    { name: '克莱因蓝', val: '#002fa7' },
    { name: '暗夜紫', val: '#2e1065' },
    { name: '酒红', val: '#4c0519' },
    { name: '深海绿', val: '#064e3b' },
    { name: '极暗蓝', val: '#0f172a' },
    { name: '琥珀黄', val: '#78350f' },
    { name: '苍穹蓝', val: '#1e3a8a' },
    { name: '焦糖', val: '#7c2d12' },
    { name: '松石绿', val: '#0f766e' },
    { name: '莫兰迪粉', val: '#831843' },
    { name: '纯白', val: '#ffffff' },
    { name: '纯黑', val: '#000000' },
    { name: '银灰', val: '#f3f4f6' },
    { name: '暗灰', val: '#3f3f46' },
  ];

  const curBg = currentAppearanceSettings.background_image ||
    document.documentElement.style.getPropertyValue('--bg-img').trim() || '';

  const customRow = $('#customPresetsRow');
  if (Array.isArray(currentAppearanceSettings.custom_bg_presets) && currentAppearanceSettings.custom_bg_presets.length > 0) {
    const customPresets = currentAppearanceSettings.custom_bg_presets.map((val, i) => ({ name: '自定义' + (i + 1), val }));
    renderPresetThumbs(customPresets, 'presetsCustom', curBg, true);
    if (customRow) {
      customRow.classList.remove('hidden');
      customRow.style.display = '';
    }
  } else {
    renderPresetThumbs([], 'presetsCustom', curBg, true);
    if (customRow) {
      customRow.classList.add('hidden');
      customRow.style.display = '';
    }
  }

  try {
    const data = await API.appearance.listBgs();
    if (data && data.ok !== false && Array.isArray(data.files)) {
      data.files.forEach((f, i) => {
        presetsImg.push({ name: `自定义${i + 1}`, val: `url('/assets/${f}')`, canDel: true });
      });
    }
  } catch (_) {}

  if (curBg && !presetsImg.find(p => p.val === curBg) && !presetsColor.find(p => p.val === curBg)) {
    presetsImg.unshift({ name: '当前', val: curBg });
  }

  renderPresetThumbs(presetsImg, 'presets', curBg, false);
  renderPresetThumbs(presetsColor, 'presetsColor', curBg, false);

  syncFontColorButtonsUI(currentAppearanceSettings.font_color_type || 'adaptive');
  if (currentAppearanceSettings.font_color) {
    const box = $('#fontColorBox');
    if (box) box.style.backgroundColor = currentAppearanceSettings.font_color;
    if (currentAppearanceSettings.font_color_type === 'specified' && typeof applySpecifiedThemeColor === 'function') {
      applySpecifiedThemeColor(currentAppearanceSettings.font_color);
    }
  }
  if (curBg && !curBg.includes('url') && !curBg.includes('gradient')) {
    const bgBox = $('#bgColorBox');
    if (bgBox) bgBox.style.backgroundColor = curBg;
  }

  renderGradientStops(false);
  syncPaletteUI(currentAppearanceSettings.font_color || '#F0BD5C');
}

// 调色板与色彩转换

let activeColorTarget = null; // 'font', 'bg', 'gradient'
let activeColorIndex = -1;
let currentPaletteHex = '#002fa7';
let currentHSV = [0, 1, 1]; // h, s, v [0-1]
let gradientColors = ['#002fa7', '#2e1065'];

function hexToRgb(hex) {
  hex = String(hex || '').replace(/^#/, '');
  if (hex.length === 3) hex = hex.split('').map(c => c + c).join('');
  const num = parseInt(hex, 16);
  if (isNaN(num)) return [0, 0, 0];
  return [num >> 16, (num >> 8) & 255, num & 255];
}

function rgbToHexStr(r, g, b) {
  return '#' + [r, g, b].map(x => {
    const hex = x.toString(16);
    return hex.length === 1 ? '0' + hex : hex;
  }).join('').toUpperCase();
}

function rgbToHsv(r, g, b) {
  r /= 255; g /= 255; b /= 255;
  const max = Math.max(r, g, b), min = Math.min(r, g, b);
  const v = max;
  const d = max - min;
  const s = max === 0 ? 0 : d / max;
  let h = 0;
  if (max !== min) {
    switch (max) {
      case r: h = (g - b) / d + (g < b ? 6 : 0); break;
      case g: h = (b - r) / d + 2; break;
      case b: h = (r - g) / d + 4; break;
    }
    h /= 6;
  }
  return [h, s, v];
}

function hsvToRgb(h, s, v) {
  let r, g, b;
  const i = Math.floor(h * 6);
  const f = h * 6 - i;
  const p = v * (1 - s);
  const q = v * (1 - f * s);
  const t = v * (1 - (1 - f) * s);
  switch (i % 6) {
    case 0: r = v; g = t; b = p; break;
    case 1: r = q; g = v; b = p; break;
    case 2: r = p; g = v; b = t; break;
    case 3: r = p; g = q; b = v; break;
    case 4: r = t; g = p; b = v; break;
    case 5: r = v; g = p; b = q; break;
  }
  return [Math.round(r * 255), Math.round(g * 255), Math.round(b * 255)];
}

function stopAllPaletteDrags() {
  activePaletteDragCleanups.forEach(fn => {
    try { fn(); } catch (_) {}
  });
  activePaletteDragCleanups.clear();
}

function closeColorPalette() {
  stopAllPaletteDrags();
  const palette = $('#colorPaletteContainer') || document.querySelector('.color-palette-container');
  const wasOpen = !!(palette && palette.classList && palette.classList.contains('show'));
  if (palette && palette.classList) palette.classList.remove('show');
  if (wasOpen && activeColorTarget === 'bg' && currentPaletteHex) {
    setBgAndSync(currentPaletteHex);
  }
  document.querySelectorAll('.color-preview-box, .gradient-stop-box').forEach(el => {
    if (el.classList) el.classList.remove('active');
  });
  activeColorTarget = null;
}

function resetColorTarget() {
  if (activeColorTarget === 'bg') {
    currentPaletteHex = '#002fa7';
  } else if (activeColorTarget === 'font') {
    currentPaletteHex = '#F0BD5C';
  } else {
    currentPaletteHex = '#ffffff';
  }
  syncPaletteUI(currentPaletteHex);
  applyPaletteToTarget(currentPaletteHex);
}
if (typeof window !== 'undefined') window.resetColorTarget = resetColorTarget;

function setActiveColorTarget(target, index = -1, hexColor = null, event = null) {
  if (activeColorTarget === 'bg' && target !== 'bg' && currentPaletteHex) {
    setBgAndSync(currentPaletteHex);
  }

  activeColorTarget = target;
  activeColorIndex = index;

  if (!hexColor) {
    if (target === 'font') {
      hexColor = currentAppearanceSettings.font_color || '#F0BD5C';
    } else if (target === 'gradient') {
      hexColor = gradientColors[index] || '#FFFFFF';
    } else {
      hexColor = '#002fa7';
    }
  }

  currentPaletteHex = hexColor;
  const palette = $('#colorPaletteContainer') || document.querySelector('.color-palette-container');
  if (palette && event !== false) {
    palette.classList.add('show');
    const vw = (typeof window !== 'undefined' && Number(window.innerWidth) > 0) ? window.innerWidth : 1280;
    const vh = (typeof window !== 'undefined' && Number(window.innerHeight) > 0) ? window.innerHeight : 720;
    const paletteRect = typeof palette.getBoundingClientRect === 'function' ? palette.getBoundingClientRect() : null;
    const paletteWidth = (paletteRect && Number(paletteRect.width) > 0)
      ? paletteRect.width
      : (Number(palette.offsetWidth) > 0 ? palette.offsetWidth : 280);
    const paletteHeight = (paletteRect && Number(paletteRect.height) > 0)
      ? paletteRect.height
      : (Number(palette.offsetHeight) > 0 ? palette.offsetHeight : 380);
    const left = Math.max(16, Math.round((vw - paletteWidth) / 2));
    const top = Math.max(16, Math.round((vh - paletteHeight) / 2));
    if (palette.style) {
      palette.style.left = left + 'px';
      palette.style.top = top + 'px';
      palette.style.bottom = 'auto';
      palette.style.right = 'auto';
    }
  }

  const fcBox = $('#fontColorBox');
  const bgBox = $('#bgColorBox');
  if (fcBox) fcBox.classList.toggle('active', target === 'font');
  if (bgBox) bgBox.classList.toggle('active', target === 'bg');
  document.querySelectorAll('.gradient-stop-box').forEach((el, i) => {
    el.classList.toggle('active', target === 'gradient' && i === index);
  });

  syncPaletteUI(hexColor);
}

function applyPaletteToTarget(hex) {
  currentPaletteHex = hex;
  const preview = $('#palettePreview');
  if (preview) preview.style.backgroundColor = hex;

  if (activeColorTarget === 'font') {
    const fcBox = $('#fontColorBox');
    if (fcBox) fcBox.style.backgroundColor = hex;
    setFontColor(hex);
  } else if (activeColorTarget === 'gradient' && activeColorIndex >= 0) {
    gradientColors[activeColorIndex] = hex;
    renderGradientStops(false);
  } else if (activeColorTarget === 'bg') {
    const bgBox = $('#bgColorBox');
    if (bgBox) bgBox.style.backgroundColor = hex;
    applyBg(hex);
  }
}

function syncPaletteUI(hex) {
  const preview = $('#palettePreview');
  if (preview) preview.style.backgroundColor = hex;
  const hexInput = $('#hex-input');
  if (hexInput) hexInput.value = String(hex || '').toUpperCase();

  const [r, g, b] = hexToRgb(hex);
  const rEl = $('#rgb-r'), gEl = $('#rgb-g'), bEl = $('#rgb-b');
  if (rEl) rEl.value = r;
  if (gEl) gEl.value = g;
  if (bEl) bEl.value = b;

  const [h, s, v] = rgbToHsv(r, g, b);
  currentHSV = [h, s, v];

  const hh = $('#hsb-h'), hs = $('#hsb-s'), hb = $('#hsb-b');
  if (hh) hh.value = Math.round(h * 360);
  if (hs) hs.value = Math.round(s * 100);
  if (hb) hb.value = Math.round(v * 100);

  updatePickersUI();
}

function updatePickersUI() {
  const [h, s, v] = currentHSV;
  const [baseR, baseG, baseB] = hsvToRgb(h, 1, 1);
  const svEl = $('#svPanel');
  if (svEl) svEl.style.backgroundColor = rgbToHexStr(baseR, baseG, baseB);

  const svCursor = $('#svCursor');
  if (svCursor) {
    svCursor.style.left = (s * 100) + '%';
    svCursor.style.top = ((1 - v) * 100) + '%';
  }

  const hueCursor = $('#hueCursor');
  if (hueCursor) {
    hueCursor.style.left = (h * 100) + '%';
  }
}

function updateFromRGB() {
  let r = parseInt($('#rgb-r').value, 10) || 0;
  let g = parseInt($('#rgb-g').value, 10) || 0;
  let b = parseInt($('#rgb-b').value, 10) || 0;
  r = Math.max(0, Math.min(255, r));
  g = Math.max(0, Math.min(255, g));
  b = Math.max(0, Math.min(255, b));
  const hex = rgbToHexStr(r, g, b);
  syncPaletteUI(hex);
  applyPaletteToTarget(hex);
}

function updateFromHSB() {
  let h = parseInt($('#hsb-h').value, 10) || 0;
  let s = parseInt($('#hsb-s').value, 10) || 0;
  let v = parseInt($('#hsb-b').value, 10) || 0;
  h = Math.max(0, Math.min(360, h));
  s = Math.max(0, Math.min(100, s));
  v = Math.max(0, Math.min(100, v));
  const [r, g, b] = hsvToRgb(h / 360, s / 100, v / 100);
  const hex = rgbToHexStr(r, g, b);
  syncPaletteUI(hex);
  applyPaletteToTarget(hex);
}

function updateFromHEX() {
  const hex = ($('#hex-input').value || '').trim();
  if (/^#[0-9A-Fa-f]{6}$/.test(hex)) {
    syncPaletteUI(hex);
    applyPaletteToTarget(hex);
  }
}

async function activateEyeDropper() {
  if (typeof window === 'undefined' || !window.EyeDropper) {
    toast('您的浏览器不支持吸管工具', 'err');
    return;
  }
  try {
    const dropper = new window.EyeDropper();
    const result = await dropper.open();
    syncPaletteUI(result.sRGBHex);
    applyPaletteToTarget(result.sRGBHex);
  } catch (_) {}
}

if (typeof window !== 'undefined') {
  window.updateFromRGB = updateFromRGB;
  window.updateFromHSB = updateFromHSB;
  window.updateFromHEX = updateFromHEX;
  window.activateEyeDropper = activateEyeDropper;
}

// 拖拽期间绑定移动与释放事件，松开或关闭时移除。
function getPaletteClientXY(e) {
  if (e.touches && e.touches.length > 0) return { x: e.touches[0].clientX, y: e.touches[0].clientY };
  if (e.changedTouches && e.changedTouches.length > 0) return { x: e.changedTouches[0].clientX, y: e.changedTouches[0].clientY };
  return { x: e.clientX, y: e.clientY };
}

function bindTransientDrag(targetEl, handlers) {
  if (!targetEl || typeof targetEl.addEventListener !== 'function') return;
  const usePointer = typeof window !== 'undefined' && typeof window.PointerEvent === 'function';

  const beginDrag = (e, mode) => {
    if (handlers.shouldStart && !handlers.shouldStart(e)) return;
    if (handlers.onStart) handlers.onStart(e);
    if (e.cancelable !== false && typeof e.preventDefault === 'function') e.preventDefault();

    const moveEvt = mode === 'pointer' ? 'pointermove' : (mode === 'touch' ? 'touchmove' : 'mousemove');
    const upEvt = mode === 'pointer' ? 'pointerup' : (mode === 'touch' ? 'touchend' : 'mouseup');
    const cancelEvt = mode === 'pointer' ? 'pointercancel' : (mode === 'touch' ? 'touchcancel' : null);
    const moveOpts = mode === 'touch' ? { passive: false } : false;

    const onMove = (ev) => {
      if (handlers.onMove) handlers.onMove(ev);
      if (ev.cancelable !== false && typeof ev.preventDefault === 'function') ev.preventDefault();
    };
    const cleanup = () => {
      document.removeEventListener(moveEvt, onMove, moveOpts);
      document.removeEventListener(upEvt, onEnd);
      if (cancelEvt) document.removeEventListener(cancelEvt, onEnd);
      activePaletteDragCleanups.delete(cleanup);
    };
    const onEnd = () => {
      cleanup();
      if (handlers.onEnd) handlers.onEnd();
    };

    activePaletteDragCleanups.add(cleanup);
    document.addEventListener(moveEvt, onMove, moveOpts);
    document.addEventListener(upEvt, onEnd);
    if (cancelEvt) document.addEventListener(cancelEvt, onEnd);
  };

  if (usePointer) {
    targetEl.addEventListener('pointerdown', (e) => beginDrag(e, 'pointer'));
  } else {
    targetEl.addEventListener('mousedown', (e) => beginDrag(e, 'mouse'));
    targetEl.addEventListener('touchstart', (e) => beginDrag(e, 'touch'), { passive: false });
  }
}

(function initPaletteInteractions() {
  const svPanel = $('#svPanel');
  const hueSlider = $('#hueSlider');
  const palette = $('#colorPaletteContainer');

  if (svPanel) {
    const updateSV = (e) => {
      const rect = svPanel.getBoundingClientRect();
      if (!rect || !rect.width || !rect.height) return;
      const pos = getPaletteClientXY(e);
      const x = Math.max(0, Math.min(1, (pos.x - rect.left) / rect.width));
      const y = Math.max(0, Math.min(1, (pos.y - rect.top) / rect.height));
      currentHSV[1] = x;
      currentHSV[2] = 1 - y;
      const [r, g, b] = hsvToRgb(currentHSV[0], currentHSV[1], currentHSV[2]);
      const hex = rgbToHexStr(r, g, b);
      syncPaletteUI(hex);
      applyPaletteToTarget(hex);
    };
    bindTransientDrag(svPanel, { onStart: updateSV, onMove: updateSV });
  }

  if (hueSlider) {
    const updateHue = (e) => {
      const rect = hueSlider.getBoundingClientRect();
      if (!rect || !rect.width) return;
      const pos = getPaletteClientXY(e);
      currentHSV[0] = Math.max(0, Math.min(1, (pos.x - rect.left) / rect.width));
      const [r, g, b] = hsvToRgb(currentHSV[0], currentHSV[1], currentHSV[2]);
      const hex = rgbToHexStr(r, g, b);
      syncPaletteUI(hex);
      applyPaletteToTarget(hex);
    };
    bindTransientDrag(hueSlider, { onStart: updateHue, onMove: updateHue });
  }

  if (palette) {
    let dragOffsetX = 0;
    let dragOffsetY = 0;
    bindTransientDrag(palette, {
      shouldStart: (e) => {
        const t = e.target;
        if (t && typeof t.closest === 'function' && t.closest('button, input, .sv-panel, .hue-slider, .palette-preview, .input-row')) {
          return false;
        }
        return true;
      },
      onStart: (e) => {
        const pos = getPaletteClientXY(e);
        dragOffsetX = pos.x - (palette.offsetLeft || 0);
        dragOffsetY = pos.y - (palette.offsetTop || 0);
      },
      onMove: (e) => {
        const pos = getPaletteClientXY(e);
        palette.style.left = (pos.x - dragOffsetX) + 'px';
        palette.style.top = (pos.y - dragOffsetY) + 'px';
        palette.style.bottom = 'auto';
        palette.style.right = 'auto';
      },
    });
  }

  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
    document.addEventListener('click', (e) => {
      const p = $('#colorPaletteContainer') || document.querySelector('.color-palette-container');
      if (!p || !p.classList || !p.classList.contains('show')) return;
      const target = e.target;
      if (p.contains && p.contains(target)) return;
      if (target && typeof target.closest === 'function' && (
        target.closest('.color-preview-box') ||
        target.closest('.gradient-stop-box') ||
        target.closest('#btnColorSpecified') ||
        target.closest('[data-keep-palette]')
      )) {
        return;
      }
      closeColorPalette();
    });

    document.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape') return;
      const p = $('#colorPaletteContainer') || document.querySelector('.color-palette-container');
      if (p && p.classList && p.classList.contains('show')) {
        closeColorPalette();
      }
    });
  }
})();

function renderGradientStops(stealFocus = true) {
  const container = $('#gradientStops');
  if (!container) return;
  container.textContent = '';
  const frag = document.createDocumentFragment();

  gradientColors.forEach((c, i) => {
    const box = document.createElement('div');
    box.className = 'gradient-stop-box' + (activeColorTarget === 'gradient' && activeColorIndex === i ? ' active' : '');
    box.setAttribute('role', 'button');
    box.setAttribute('tabindex', '0');
    box.setAttribute('aria-label', '编辑渐变色标 ' + (i + 1) + '：' + c);
    box.title = '点击编辑色标';
    if (isSafeCssBgValue(c)) box.style.backgroundColor = c;

    const openEditor = (ev) => setActiveColorTarget('gradient', i, gradientColors[i], ev);
    box.addEventListener('click', openEditor);
    bindAccessibleButtonKeys(box, openEditor);

    if (gradientColors.length > 2) {
      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'del-btn';
      delBtn.setAttribute('aria-label', '删除渐变色标 ' + (i + 1));
      delBtn.textContent = '×';
      delBtn.addEventListener('click', (ev) => removeGradientStop(ev, i));
      box.appendChild(delBtn);
    }

    frag.appendChild(box);
  });

  container.appendChild(frag);

  if (stealFocus && gradientColors.length > 0) {
    setActiveColorTarget('gradient', gradientColors.length - 1, gradientColors[gradientColors.length - 1]);
  }
}

function removeGradientStop(e, index) {
  if (e && typeof e.stopPropagation === 'function') e.stopPropagation();
  if (gradientColors.length <= 2) return;
  gradientColors.splice(index, 1);
  if (activeColorTarget === 'gradient' && activeColorIndex === index) {
    activeColorTarget = null;
  } else if (activeColorIndex > index) {
    activeColorIndex--;
  }
  renderGradientStops(false);
}

function addGradientStop() {
  gradientColors.push('#ffffff');
  renderGradientStops(true);
}

function applyGradient() {
  if (gradientColors.length < 2) return;
  const gradStr = `linear-gradient(135deg, ${gradientColors.join(', ')})`;
  setBgAndSync(gradStr);
}

async function saveCustomPreset(type) {
  let val = '';
  if (type === 'color') {
    val = currentPaletteHex || '#002fa7';
  } else if (type === 'gradient') {
    if (gradientColors.length < 2) return;
    val = `linear-gradient(135deg, ${gradientColors.join(', ')})`;
  }
  if (!val) return;

  const customPresets = Array.isArray(currentAppearanceSettings.custom_bg_presets)
    ? currentAppearanceSettings.custom_bg_presets.slice()
    : [];
  if (!customPresets.includes(val)) {
    customPresets.unshift(val);
  }

  try {
    await API.settings.put({ custom_bg_presets: customPresets });
    currentAppearanceSettings.custom_bg_presets = customPresets;
    toast('已保存为自定义预设', 'ok');
    await loadAppearance();
  } catch (e) {
    toast('保存预设失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
  }
}
