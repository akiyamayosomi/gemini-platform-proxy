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
  bg_focus_x: 50,
  bg_focus_y: 50,
  mobile_bg_custom: false,
  mobile_bg_size: 'cover',
  mobile_bg_focus_x: 50,
  mobile_bg_focus_y: 50,
  mobile_bg_zoom: 100,
  mobile_bg_offset_x: 0,
  mobile_bg_offset_y: 0,
};

let currentBgPreviewAspect = 'desktop';

const GLASS_NUMBER_FIELD_SPECS = {
  card_radius: { sliderId: 'sliderCardRadius', inputId: 'inputCardRadius', valId: 'valCardRadius', min: 0, max: 32, decimals: 0, unit: 'px' },
  bg_zoom: { sliderId: 'sliderBgZoom', inputId: 'inputBgZoom', valId: 'valBgZoom', min: 10, max: 500, decimals: 0, unit: '%' },
  bg_offset_x: { sliderId: 'sliderBgOffsetX', inputId: 'inputBgOffsetX', valId: 'valBgOffsetX', min: -100, max: 100, decimals: 1, unit: '%' },
  bg_offset_y: { sliderId: 'sliderBgOffsetY', inputId: 'inputBgOffsetY', valId: 'valBgOffsetY', min: -100, max: 100, decimals: 1, unit: '%' },
  bg_focus_x: { sliderId: 'sliderBgFocusX', inputId: 'inputBgFocusX', valId: 'valBgFocusX', min: 0, max: 100, decimals: 1, unit: '%' },
  bg_focus_y: { sliderId: 'sliderBgFocusY', inputId: 'inputBgFocusY', valId: 'valBgFocusY', min: 0, max: 100, decimals: 1, unit: '%' },
  mobile_bg_focus_x: { sliderId: 'sliderMobileBgFocusX', inputId: 'inputMobileBgFocusX', valId: 'valMobileBgFocusX', min: 0, max: 100, decimals: 1, unit: '%' },
  mobile_bg_focus_y: { sliderId: 'sliderMobileBgFocusY', inputId: 'inputMobileBgFocusY', valId: 'valMobileBgFocusY', min: 0, max: 100, decimals: 1, unit: '%' },
  mobile_bg_zoom: { sliderId: 'sliderMobileBgZoom', inputId: 'inputMobileBgZoom', valId: 'valMobileBgZoom', min: 10, max: 500, decimals: 0, unit: '%' },
  mobile_bg_offset_x: { sliderId: 'sliderMobileBgOffsetX', inputId: 'inputMobileBgOffsetX', valId: 'valMobileBgOffsetX', min: -100, max: 100, decimals: 1, unit: '%' },
  mobile_bg_offset_y: { sliderId: 'sliderMobileBgOffsetY', inputId: 'inputMobileBgOffsetY', valId: 'valMobileBgOffsetY', min: -100, max: 100, decimals: 1, unit: '%' },
};

function clampInt(val, min, max, fallback) {
  const n = parseInt(String(val ?? ''), 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function clampFloat(val, min, max, fallback, decimals = 1) {
  if (val === undefined || val === null || val === '') return fallback;
  const n = Number(String(val).trim());
  if (!Number.isFinite(n)) return fallback;
  const clamped = Math.max(min, Math.min(max, n));
  const factor = Math.pow(10, decimals);
  const rounded = Math.round(clamped * factor) / factor;
  return Object.is(rounded, -0) ? 0 : rounded;
}

function mapLegacyPosXToFocus(posX, fallback = 50) {
  if (typeof legacyBgPosXToFocus === 'function') return legacyBgPosXToFocus(posX, fallback);
  if (posX === 'left') return 0;
  if (posX === 'right') return 100;
  if (posX === 'center') return 50;
  return fallback;
}

function mapLegacyPosYToFocus(posY, fallback = 50) {
  if (typeof legacyBgPosYToFocus === 'function') return legacyBgPosYToFocus(posY, fallback);
  if (posY === 'top') return 0;
  if (posY === 'bottom') return 100;
  if (posY === 'center') return 50;
  return fallback;
}

function mapFocusToLegacyPosX(focusX) {
  if (typeof bgFocusToLegacyPosX === 'function') return bgFocusToLegacyPosX(focusX);
  if (focusX <= 25) return 'left';
  if (focusX >= 75) return 'right';
  return 'center';
}

function mapFocusToLegacyPosY(focusY) {
  if (typeof bgFocusToLegacyPosY === 'function') return bgFocusToLegacyPosY(focusY);
  if (focusY <= 25) return 'top';
  if (focusY >= 75) return 'bottom';
  return 'center';
}

function resolveFocusPercent(rawFocus, rawLegacyPos, legacyMapper, fallback) {
  if (rawFocus !== undefined && rawFocus !== null && rawFocus !== '') {
    const n = Number(String(rawFocus).trim());
    if (Number.isFinite(n)) return clampFloat(n, 0, 100, fallback, 1);
  }
  if (rawLegacyPos !== undefined && rawLegacyPos !== null && rawLegacyPos !== '') {
    return clampFloat(legacyMapper(rawLegacyPos, fallback), 0, 100, fallback, 1);
  }
  return clampFloat(fallback, 0, 100, 50, 1);
}

function syncFocusPresetButtons(presetKey, value) {
  if (typeof document === 'undefined' || typeof document.querySelectorAll !== 'function') return;
  const targetNum = Number(value);
  document.querySelectorAll(`[data-focus-preset="${presetKey}"]`).forEach(btn => {
    const btnVal = btn.dataset ? Number(btn.dataset.focusVal) : NaN;
    const active = Number.isFinite(targetNum) && Number.isFinite(btnVal) && Math.abs(btnVal - targetNum) < 1e-6;
    if (btn.classList) btn.classList.toggle('is-active', !!active);
    if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-pressed', active ? 'true' : 'false');
  });
}

function isPreviewEditingMobile() {
  return currentBgPreviewAspect !== 'desktop' && !!currentAppearanceSettings.mobile_bg_custom;
}

function updateBgPreview() {
  if (typeof document === 'undefined' || typeof document.getElementById !== 'function') return;
  const frame = document.getElementById('bgPreviewCanvas');
  const bgLayer = document.getElementById('bgPreviewBgLayer');
  const crosshair = document.getElementById('bgPreviewCrosshair');
  const coordEl = document.getElementById('bgPreviewCoordReadout');
  const badgeEl = document.getElementById('bgPreviewTargetBadge');
  const hintEl = document.getElementById('bgPreviewHint');

  const isMob = isPreviewEditingMobile();
  const s = currentAppearanceSettings || DEFAULT_GLASS_METRICS;
  const focusX = clampFloat(isMob ? s.mobile_bg_focus_x : s.bg_focus_x, 0, 100, 50, 1);
  const focusY = clampFloat(isMob ? s.mobile_bg_focus_y : s.bg_focus_y, 0, 100, 50, 1);
  const size = (isMob ? s.mobile_bg_size : s.bg_size) === 'contain' ? 'contain' : 'cover';
  const zoom = clampInt(isMob ? s.mobile_bg_zoom : s.bg_zoom, 10, 500, 100);
  const offsetX = clampFloat(isMob ? s.mobile_bg_offset_x : s.bg_offset_x, -100, 100, 0, 1);
  const offsetY = clampFloat(isMob ? s.mobile_bg_offset_y : s.bg_offset_y, -100, 100, 0, 1);
  const bgBlur = clampInt(s.bg_blur, 0, 24, DEFAULT_GLASS_METRICS.bg_blur);
  const bgBright = clampInt(s.bg_brightness, 20, 150, DEFAULT_GLASS_METRICS.bg_brightness);
  const bgSat = clampInt(s.bg_saturate, 0, 180, DEFAULT_GLASS_METRICS.bg_saturate);
  const veil = clampInt(s.veil_opacity, 0, 90, DEFAULT_GLASS_METRICS.veil_opacity);
  const scale = ((zoom / 100) * (bgBlur > 0 ? 1.03 : 1)).toFixed(4);

  const rootBg = (document.documentElement && document.documentElement.style && typeof document.documentElement.style.getPropertyValue === 'function')
    ? document.documentElement.style.getPropertyValue('--bg-img').trim()
    : '';
  const bgVal = String(s.background_display || s.background_image || rootBg || '').trim();

  if (frame) {
    if (frame.dataset) frame.dataset.aspect = currentBgPreviewAspect;
    if (frame.style && typeof frame.style.setProperty === 'function') {
      if (bgVal && isSafeCssBgValue(bgVal)) {
        frame.style.setProperty('--preview-bg-img', bgVal);
      }
      frame.style.setProperty('--preview-size', size);
      frame.style.setProperty('--preview-pos-x', focusX + '%');
      frame.style.setProperty('--preview-pos-y', focusY + '%');
      frame.style.setProperty('--preview-offset-x', offsetX + '%');
      frame.style.setProperty('--preview-offset-y', offsetY + '%');
      frame.style.setProperty('--preview-scale', scale);
      frame.style.setProperty('--preview-brightness', (bgBright / 100).toFixed(2));
      frame.style.setProperty('--preview-saturate', (bgSat / 100).toFixed(2));
      frame.style.setProperty('--preview-blur', bgBlur + 'px');
      frame.style.setProperty('--preview-veil-alpha', (veil / 100).toFixed(2));
    }
  }

  if (bgLayer && bgLayer.style) {
    const lowerBg = bgVal.toLowerCase();
    const isSolid = !!bgVal && !lowerBg.includes('url(') && !lowerBg.includes('gradient(') && isSafeCssBgValue(bgVal);
    if (isSolid) {
      bgLayer.style.backgroundImage = 'none';
      bgLayer.style.backgroundColor = bgVal;
    } else {
      bgLayer.style.backgroundImage = '';
      bgLayer.style.backgroundColor = '#140f0b';
    }
  }

  if (crosshair && crosshair.style) {
    crosshair.style.left = focusX + '%';
    crosshair.style.top = focusY + '%';
  }
  if (coordEl) {
    coordEl.textContent = `焦点 ${focusX}% × ${focusY}%`;
  }
  if (badgeEl) {
    if (currentBgPreviewAspect === 'desktop') {
      badgeEl.textContent = '当前编辑：桌面端焦点';
      badgeEl.className = 'pill pill-gold';
    } else if (isMob) {
      badgeEl.textContent = '当前编辑：窄屏/移动端独立焦点';
      badgeEl.className = 'pill pill-blue';
    } else {
      badgeEl.textContent = '当前预览：沿用桌面端焦点';
      badgeEl.className = 'pill pill-dim';
    }
  }
  if (hintEl) {
    const aspectLabel = currentBgPreviewAspect === 'desktop'
      ? '宽屏（16:9）'
      : (currentBgPreviewAspect === 'narrow' ? '窄窗口（4:5）' : '手机竖屏（9:19.5）');
    if (isMob) {
      hintEl.textContent = `在${aspectLabel}画幅点击或拖动十字准星将实时更新窄屏/移动端独立焦点（仅视口 ≤ 650px 或竖屏生效）。`;
    } else if (currentBgPreviewAspect !== 'desktop') {
      hintEl.textContent = `当前未开启窄屏独立参数，${aspectLabel}画幅直接沿用桌面端焦点；拖动十字准星将同步调整桌面端焦点。`;
    } else {
      hintEl.textContent = `在${aspectLabel}画幅点击或拖动十字准星将实时更新桌面端水平与垂直焦点。`;
    }
  }
}

function setBgPreviewAspect(aspect) {
  const next = (aspect === 'narrow' || aspect === 'mobile') ? aspect : 'desktop';
  currentBgPreviewAspect = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-preview-aspect]').forEach(btn => {
      const active = btn.dataset && btn.dataset.previewAspect === next;
      if (btn.classList) btn.classList.toggle('active', !!active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
  }
  updateBgPreview();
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

function applyGlassMetricsToRoot(src, opts) {
  const s = src && typeof src === 'object' ? src : {};
  const skipInputId = opts && opts.skipInputId ? String(opts.skipInputId) : '';
  const veil = clampInt(s.veil_opacity, 0, 90, DEFAULT_GLASS_METRICS.veil_opacity);
  const card = clampInt(s.card_opacity, 10, 95, DEFAULT_GLASS_METRICS.card_opacity);
  const blur = clampInt(s.glass_blur, 0, 40, DEFAULT_GLASS_METRICS.glass_blur);
  const bgBrightness = clampInt(s.bg_brightness, 20, 150, DEFAULT_GLASS_METRICS.bg_brightness);
  const bgSaturate = clampInt(s.bg_saturate, 0, 180, DEFAULT_GLASS_METRICS.bg_saturate);
  const bgBlur = clampInt(s.bg_blur, 0, 24, DEFAULT_GLASS_METRICS.bg_blur);
  const cardRadius = clampInt(s.card_radius, 0, 32, DEFAULT_GLASS_METRICS.card_radius);
  const bgZoom = clampInt(s.bg_zoom, 10, 500, DEFAULT_GLASS_METRICS.bg_zoom);
  const bgOffsetX = clampFloat(s.bg_offset_x, -100, 100, DEFAULT_GLASS_METRICS.bg_offset_x, 1);
  const bgOffsetY = clampFloat(s.bg_offset_y, -100, 100, DEFAULT_GLASS_METRICS.bg_offset_y, 1);
  const bgSize = s.bg_size === 'contain' ? 'contain' : 'cover';

  const bgFocusX = resolveFocusPercent(s.bg_focus_x, s.bg_position_x, mapLegacyPosXToFocus, DEFAULT_GLASS_METRICS.bg_focus_x);
  const bgFocusY = resolveFocusPercent(s.bg_focus_y, s.bg_position, mapLegacyPosYToFocus, DEFAULT_GLASS_METRICS.bg_focus_y);
  const bgPositionX = (s.bg_position_x === 'left' || s.bg_position_x === 'right' || s.bg_position_x === 'center') && s.bg_focus_x === undefined
    ? s.bg_position_x
    : mapFocusToLegacyPosX(bgFocusX);
  const bgPosition = (s.bg_position === 'top' || s.bg_position === 'bottom' || s.bg_position === 'center') && s.bg_focus_y === undefined
    ? s.bg_position
    : mapFocusToLegacyPosY(bgFocusY);

  const mobileBgCustom = s.mobile_bg_custom === true;
  const mobileBgSize = s.mobile_bg_size === 'contain' ? 'contain' : 'cover';
  const mobileBgFocusX = clampFloat(s.mobile_bg_focus_x, 0, 100, bgFocusX, 1);
  const mobileBgFocusY = clampFloat(s.mobile_bg_focus_y, 0, 100, bgFocusY, 1);
  const mobileBgZoom = clampInt(s.mobile_bg_zoom, 10, 500, DEFAULT_GLASS_METRICS.mobile_bg_zoom);
  const mobileBgOffsetX = clampFloat(s.mobile_bg_offset_x, -100, 100, DEFAULT_GLASS_METRICS.mobile_bg_offset_x, 1);
  const mobileBgOffsetY = clampFloat(s.mobile_bg_offset_y, -100, 100, DEFAULT_GLASS_METRICS.mobile_bg_offset_y, 1);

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
  currentAppearanceSettings.bg_focus_x = bgFocusX;
  currentAppearanceSettings.bg_focus_y = bgFocusY;
  currentAppearanceSettings.mobile_bg_custom = mobileBgCustom;
  currentAppearanceSettings.mobile_bg_size = mobileBgSize;
  currentAppearanceSettings.mobile_bg_focus_x = mobileBgFocusX;
  currentAppearanceSettings.mobile_bg_focus_y = mobileBgFocusY;
  currentAppearanceSettings.mobile_bg_zoom = mobileBgZoom;
  currentAppearanceSettings.mobile_bg_offset_x = mobileBgOffsetX;
  currentAppearanceSettings.mobile_bg_offset_y = mobileBgOffsetY;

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
    rootStyle.setProperty('--bg-pos-x', bgFocusX + '%');
    rootStyle.setProperty('--bg-pos-y', bgFocusY + '%');
    rootStyle.setProperty('--bg-pos', bgFocusX + '% ' + bgFocusY + '%');
  }

  if (typeof syncMobileBgOverrideStyle === 'function') {
    syncMobileBgOverrideStyle({
      mobile_bg_custom: mobileBgCustom,
      mobile_bg_size: mobileBgSize,
      mobile_bg_focus_x: mobileBgFocusX,
      mobile_bg_focus_y: mobileBgFocusY,
      mobile_bg_zoom: mobileBgZoom,
      mobile_bg_offset_x: mobileBgOffsetX,
      mobile_bg_offset_y: mobileBgOffsetY,
    }, {
      focusX: bgFocusX,
      focusY: bgFocusY,
      bgBlur,
    });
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
  syncRangeControl(getEl('sliderBgFocusX'), bgFocusX, '%');
  syncRangeControl(getEl('sliderBgFocusY'), bgFocusY, '%');
  syncRangeControl(getEl('sliderMobileBgFocusX'), mobileBgFocusX, '%');
  syncRangeControl(getEl('sliderMobileBgFocusY'), mobileBgFocusY, '%');
  syncRangeControl(getEl('sliderMobileBgZoom'), mobileBgZoom, '%');
  syncRangeControl(getEl('sliderMobileBgOffsetX'), mobileBgOffsetX, '%');
  syncRangeControl(getEl('sliderMobileBgOffsetY'), mobileBgOffsetY, '%');

  const setNumInput = (id, numVal) => {
    if (skipInputId && id === skipInputId) return;
    const el = getEl(id);
    if (el) el.value = String(numVal);
  };
  setNumInput('inputCardRadius', cardRadius);
  setNumInput('inputBgZoom', bgZoom);
  setNumInput('inputBgOffsetX', bgOffsetX);
  setNumInput('inputBgOffsetY', bgOffsetY);
  setNumInput('inputBgFocusX', bgFocusX);
  setNumInput('inputBgFocusY', bgFocusY);
  setNumInput('inputMobileBgFocusX', mobileBgFocusX);
  setNumInput('inputMobileBgFocusY', mobileBgFocusY);
  setNumInput('inputMobileBgZoom', mobileBgZoom);
  setNumInput('inputMobileBgOffsetX', mobileBgOffsetX);
  setNumInput('inputMobileBgOffsetY', mobileBgOffsetY);

  const setText = (id, text) => { const el = getEl(id); if (el) el.textContent = text; };
  setText('valVeilOpacity', veil + '%');
  setText('valCardOpacity', card + '%');
  setText('valGlassBlur', blur + 'px');
  setText('valBgBrightness', bgBrightness + '%');
  setText('valBgSaturate', bgSaturate + '%');
  setText('valBgBlur', bgBlur + 'px');
  setText('valCardRadius', cardRadius + 'px');
  setText('valBgZoom', bgZoom + '%');
  setText('valBgOffsetX', bgOffsetX + '%');
  setText('valBgOffsetY', bgOffsetY + '%');
  setText('valBgFocusX', bgFocusX + '%');
  setText('valBgFocusY', bgFocusY + '%');
  setText('valMobileBgFocusX', mobileBgFocusX + '%');
  setText('valMobileBgFocusY', mobileBgFocusY + '%');
  setText('valMobileBgZoom', mobileBgZoom + '%');
  setText('valMobileBgOffsetX', mobileBgOffsetX + '%');
  setText('valMobileBgOffsetY', mobileBgOffsetY + '%');

  const sizeEl = getEl('selectBgSize');
  if (sizeEl) sizeEl.value = bgSize;
  const posXEl = getEl('selBgPositionX') || getEl('selectBgPositionX');
  if (posXEl) posXEl.value = bgPositionX;
  const posEl = getEl('selBgPosition') || getEl('selectBgPosition');
  if (posEl) posEl.value = bgPosition;

  const chkMob = getEl('chkMobileBgCustom');
  if (chkMob) chkMob.checked = mobileBgCustom;
  const mobWrap = getEl('mobileBgControlsWrap');
  if (mobWrap && mobWrap.classList) mobWrap.classList.toggle('is-inactive', !mobileBgCustom);
  const mobSizeEl = getEl('selectMobileBgSize');
  if (mobSizeEl) mobSizeEl.value = mobileBgSize;

  syncFocusPresetButtons('desktop-x', bgFocusX);
  syncFocusPresetButtons('desktop-y', bgFocusY);
  syncFocusPresetButtons('mobile-x', mobileBgFocusX);
  syncFocusPresetButtons('mobile-y', mobileBgFocusY);

  updateBgPreview();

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
    bg_focus_x: bgFocusX,
    bg_focus_y: bgFocusY,
    mobile_bg_custom: mobileBgCustom,
    mobile_bg_size: mobileBgSize,
    mobile_bg_focus_x: mobileBgFocusX,
    mobile_bg_focus_y: mobileBgFocusY,
    mobile_bg_zoom: mobileBgZoom,
    mobile_bg_offset_x: mobileBgOffsetX,
    mobile_bg_offset_y: mobileBgOffsetY,
  };
}

function onGlassSliderInput() {
  const pickVal = (sel, fallback) => {
    const el = $(sel);
    return (el && el.value !== undefined && el.value !== '') ? el.value : fallback;
  };
  const pickFirstSel = (sels, fallback) => {
    for (const sel of sels) {
      const el = $(sel);
      if (el && el.value !== undefined && el.value !== '') return el.value;
    }
    return fallback;
  };
  const rawFocusX = pickVal('#sliderBgFocusX', undefined);
  const rawFocusY = pickVal('#sliderBgFocusY', undefined);
  const legacyPosX = pickFirstSel(['#selBgPositionX', '#selectBgPositionX'], currentAppearanceSettings.bg_position_x);
  const legacyPosY = pickFirstSel(['#selBgPosition', '#selectBgPosition'], currentAppearanceSettings.bg_position);
  const focusX = rawFocusX !== undefined ? clampFloat(rawFocusX, 0, 100, DEFAULT_GLASS_METRICS.bg_focus_x, 1) : mapLegacyPosXToFocus(legacyPosX, currentAppearanceSettings.bg_focus_x ?? 50);
  const focusY = rawFocusY !== undefined ? clampFloat(rawFocusY, 0, 100, DEFAULT_GLASS_METRICS.bg_focus_y, 1) : mapLegacyPosYToFocus(legacyPosY, currentAppearanceSettings.bg_focus_y ?? 50);

  const chkMob = $('#chkMobileBgCustom');
  const mobileCustom = chkMob ? !!chkMob.checked : !!currentAppearanceSettings.mobile_bg_custom;

  const next = applyGlassMetricsToRoot({
    veil_opacity: pickVal('#sliderVeilOpacity', currentAppearanceSettings.veil_opacity),
    card_opacity: pickVal('#sliderCardOpacity', currentAppearanceSettings.card_opacity),
    glass_blur: pickVal('#sliderGlassBlur', currentAppearanceSettings.glass_blur),
    bg_brightness: pickVal('#sliderBgBrightness', currentAppearanceSettings.bg_brightness),
    bg_saturate: pickVal('#sliderBgSaturate', currentAppearanceSettings.bg_saturate),
    bg_blur: pickVal('#sliderBgBlur', currentAppearanceSettings.bg_blur),
    card_radius: pickVal('#sliderCardRadius', currentAppearanceSettings.card_radius),
    bg_zoom: pickVal('#sliderBgZoom', currentAppearanceSettings.bg_zoom),
    bg_offset_x: pickVal('#sliderBgOffsetX', currentAppearanceSettings.bg_offset_x),
    bg_offset_y: pickVal('#sliderBgOffsetY', currentAppearanceSettings.bg_offset_y),
    bg_size: pickVal('#selectBgSize', currentAppearanceSettings.bg_size),
    bg_focus_x: focusX,
    bg_focus_y: focusY,
    bg_position_x: mapFocusToLegacyPosX(focusX),
    bg_position: mapFocusToLegacyPosY(focusY),
    mobile_bg_custom: mobileCustom,
    mobile_bg_size: pickVal('#selectMobileBgSize', currentAppearanceSettings.mobile_bg_size),
    mobile_bg_focus_x: pickVal('#sliderMobileBgFocusX', currentAppearanceSettings.mobile_bg_focus_x ?? focusX),
    mobile_bg_focus_y: pickVal('#sliderMobileBgFocusY', currentAppearanceSettings.mobile_bg_focus_y ?? focusY),
    mobile_bg_zoom: pickVal('#sliderMobileBgZoom', currentAppearanceSettings.mobile_bg_zoom),
    mobile_bg_offset_x: pickVal('#sliderMobileBgOffsetX', currentAppearanceSettings.mobile_bg_offset_x),
    mobile_bg_offset_y: pickVal('#sliderMobileBgOffsetY', currentAppearanceSettings.mobile_bg_offset_y),
  });
  saveAppearanceSettings(next);
}

// 紧凑数字微调输入框双向联动（输入中保留光标，失焦/回车时归位显示）
function applyGlassNumberField(fieldKey, inputEl, commit) {
  const spec = GLASS_NUMBER_FIELD_SPECS[fieldKey];
  if (!spec) return;
  const rawStr = inputEl && inputEl.value !== undefined ? String(inputEl.value).trim() : '';
  const fallback = currentAppearanceSettings[fieldKey] !== undefined
    ? currentAppearanceSettings[fieldKey]
    : DEFAULT_GLASS_METRICS[fieldKey];

  if (rawStr === '' || rawStr === '-' || rawStr === '+' || rawStr === '.' || rawStr === '-.' || rawStr === '+.') {
    if (!commit) return;
    const restored = applyGlassMetricsToRoot(Object.assign({}, currentAppearanceSettings, { [fieldKey]: fallback }));
    saveAppearanceSettings(restored);
    return;
  }

  const parsed = Number(rawStr);
  if (!Number.isFinite(parsed)) {
    if (!commit) return;
    const restored = applyGlassMetricsToRoot(Object.assign({}, currentAppearanceSettings, { [fieldKey]: fallback }));
    saveAppearanceSettings(restored);
    return;
  }

  const normalized = spec.decimals > 0
    ? clampFloat(parsed, spec.min, spec.max, fallback, spec.decimals)
    : clampInt(Math.round(parsed), spec.min, spec.max, fallback);

  const patch = Object.assign({}, currentAppearanceSettings, { [fieldKey]: normalized });
  if (fieldKey === 'bg_focus_x') {
    patch.bg_position_x = mapFocusToLegacyPosX(normalized);
  } else if (fieldKey === 'bg_focus_y') {
    patch.bg_position = mapFocusToLegacyPosY(normalized);
  }
  const next = applyGlassMetricsToRoot(patch, commit ? null : { skipInputId: spec.inputId });
  saveAppearanceSettings(next);
}

function onGlassNumberInput(fieldKey, inputEl) {
  applyGlassNumberField(fieldKey, inputEl, false);
}

function onGlassNumberCommit(fieldKey, inputEl) {
  applyGlassNumberField(fieldKey, inputEl, true);
}

function setBgFocusPreset(target, axis, val) {
  const clamped = clampFloat(val, 0, 100, 50, 1);
  const patch = Object.assign({}, currentAppearanceSettings);
  if (target === 'mobile') {
    if (axis === 'x') patch.mobile_bg_focus_x = clamped;
    else patch.mobile_bg_focus_y = clamped;
  } else {
    if (axis === 'x') {
      patch.bg_focus_x = clamped;
      patch.bg_position_x = mapFocusToLegacyPosX(clamped);
    } else {
      patch.bg_focus_y = clamped;
      patch.bg_position = mapFocusToLegacyPosY(clamped);
    }
  }
  const next = applyGlassMetricsToRoot(patch);
  saveAppearanceSettings(next);
}

function copyDesktopBgToMobile() {
  const patch = Object.assign({}, currentAppearanceSettings, {
    mobile_bg_size: currentAppearanceSettings.bg_size === 'contain' ? 'contain' : 'cover',
    mobile_bg_focus_x: clampFloat(currentAppearanceSettings.bg_focus_x, 0, 100, 50, 1),
    mobile_bg_focus_y: clampFloat(currentAppearanceSettings.bg_focus_y, 0, 100, 50, 1),
    mobile_bg_zoom: clampInt(currentAppearanceSettings.bg_zoom, 10, 500, 100),
    mobile_bg_offset_x: clampFloat(currentAppearanceSettings.bg_offset_x, -100, 100, 0, 1),
    mobile_bg_offset_y: clampFloat(currentAppearanceSettings.bg_offset_y, -100, 100, 0, 1),
  });
  const next = applyGlassMetricsToRoot(patch);
  saveAppearanceSettings(next);
  toast('已将桌面端背景参数同步至窄屏配置', 'ok');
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
  currentAppearanceSettings.background_display = v;
  if (typeof applyThemeColorFromBg === 'function') applyThemeColorFromBg(v);
  updateBgPreview();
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

(function initBgPreviewInteractions() {
  const previewCanvas = $('#bgPreviewCanvas');
  if (!previewCanvas) return;

  const applyFocusFromEvent = (e) => {
    const rect = typeof previewCanvas.getBoundingClientRect === 'function' ? previewCanvas.getBoundingClientRect() : null;
    if (!rect || !rect.width || !rect.height) return;
    const pos = getPaletteClientXY(e);
    const fx = clampFloat(Math.max(0, Math.min(1, (pos.x - rect.left) / rect.width)) * 100, 0, 100, 50, 1);
    const fy = clampFloat(Math.max(0, Math.min(1, (pos.y - rect.top) / rect.height)) * 100, 0, 100, 50, 1);
    const patch = Object.assign({}, currentAppearanceSettings);
    if (isPreviewEditingMobile()) {
      patch.mobile_bg_focus_x = fx;
      patch.mobile_bg_focus_y = fy;
    } else {
      patch.bg_focus_x = fx;
      patch.bg_focus_y = fy;
      patch.bg_position_x = mapFocusToLegacyPosX(fx);
      patch.bg_position = mapFocusToLegacyPosY(fy);
    }
    const next = applyGlassMetricsToRoot(patch);
    saveAppearanceSettings(next);
  };

  bindTransientDrag(previewCanvas, {
    onStart: (e) => {
      if (previewCanvas.classList) previewCanvas.classList.add('is-dragging');
      applyFocusFromEvent(e);
    },
    onMove: applyFocusFromEvent,
    onEnd: () => {
      if (previewCanvas.classList) previewCanvas.classList.remove('is-dragging');
    },
  });

  if (typeof previewCanvas.addEventListener === 'function') {
    previewCanvas.addEventListener('keydown', (e) => {
      const step = e.shiftKey ? 1 : 0.1;
      let dx = 0;
      let dy = 0;
      if (e.key === 'ArrowLeft') dx = -step;
      else if (e.key === 'ArrowRight') dx = step;
      else if (e.key === 'ArrowUp') dy = -step;
      else if (e.key === 'ArrowDown') dy = step;
      else return;
      if (typeof e.preventDefault === 'function') e.preventDefault();
      const patch = Object.assign({}, currentAppearanceSettings);
      if (isPreviewEditingMobile()) {
        const curX = clampFloat(patch.mobile_bg_focus_x, 0, 100, clampFloat(patch.bg_focus_x, 0, 100, 50, 1), 1);
        const curY = clampFloat(patch.mobile_bg_focus_y, 0, 100, clampFloat(patch.bg_focus_y, 0, 100, 50, 1), 1);
        patch.mobile_bg_focus_x = clampFloat(curX + dx, 0, 100, curX, 1);
        patch.mobile_bg_focus_y = clampFloat(curY + dy, 0, 100, curY, 1);
      } else {
        const curX = clampFloat(patch.bg_focus_x, 0, 100, 50, 1);
        const curY = clampFloat(patch.bg_focus_y, 0, 100, 50, 1);
        const nx = clampFloat(curX + dx, 0, 100, curX, 1);
        const ny = clampFloat(curY + dy, 0, 100, curY, 1);
        patch.bg_focus_x = nx;
        patch.bg_focus_y = ny;
        patch.bg_position_x = mapFocusToLegacyPosX(nx);
        patch.bg_position = mapFocusToLegacyPosY(ny);
      }
      const next = applyGlassMetricsToRoot(patch);
      saveAppearanceSettings(next);
    });
  }
})();

if (typeof window !== 'undefined') {
  window.onGlassNumberInput = onGlassNumberInput;
  window.onGlassNumberCommit = onGlassNumberCommit;
  window.setBgFocusPreset = setBgFocusPreset;
  window.setBgPreviewAspect = setBgPreviewAspect;
  window.copyDesktopBgToMobile = copyDesktopBgToMobile;
  window.updateBgPreview = updateBgPreview;
}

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
