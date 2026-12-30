// Shared management / public status background palette.
let _lastSampledBgRGB = [20, 15, 11];

function matchesServerTheme(bgValue) {
  if (typeof window === 'undefined' || typeof window.getComputedStyle !== 'function' || typeof document === 'undefined' || !document.documentElement) {
    return false;
  }
  const cs = window.getComputedStyle(document.documentElement);
  if (cs.getPropertyValue('--server-theme').trim() !== '1') return false;
  const norm = v => String(v || '').trim().replace(/["']/g, '').replace(/\s+/g, ' ');
  return norm(cs.getPropertyValue('--bg-img')) === norm(bgValue);
}

function parseColorToRGB(colorStr) {
  const raw = String(colorStr || '').trim();
  if (!raw) return null;
  const hexMatch = raw.match(/^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/);
  if (hexMatch) {
    let hex = hexMatch[1];
    if (hex.length === 3) {
      hex = hex[0] + hex[0] + hex[1] + hex[1] + hex[2] + hex[2];
    } else if (hex.length === 8) {
      hex = hex.slice(0, 6);
    }
    return [
      parseInt(hex.slice(0, 2), 16),
      parseInt(hex.slice(2, 4), 16),
      parseInt(hex.slice(4, 6), 16),
    ];
  }
  const rgbMatch = raw.match(/^rgba?\(\s*([0-9]{1,3})\s*,\s*([0-9]{1,3})\s*,\s*([0-9]{1,3})(?:\s*,\s*[0-9.]+)?\s*\)$/i);
  if (rgbMatch) {
    return [
      Math.min(255, parseInt(rgbMatch[1], 10)),
      Math.min(255, parseInt(rgbMatch[2], 10)),
      Math.min(255, parseInt(rgbMatch[3], 10)),
    ];
  }
  return null;
}

function applyPaletteFromRGB(r, g, b, bgLuminanceR, bgLuminanceG, bgLuminanceB) {
  if (typeof document === 'undefined' || !document.documentElement || !document.documentElement.style) {
    return;
  }
  const style = document.documentElement.style;
  let [h, s, l] = rgbToHsl(r, g, b);
  if (s < 0.25) s = 0.5;
  if (l < 0.4) l = 0.6;
  if (l > 0.7) l = 0.55;

  const c1 = hslToHex(h, s, l);
  const c2 = hslToHex(h, s, Math.max(l - 0.18, 0.25));

  const toRgbString = (hex) => {
    const hr = parseInt(hex.slice(1, 3), 16);
    const hg = parseInt(hex.slice(3, 5), 16);
    const hb = parseInt(hex.slice(5, 7), 16);
    return `${hr}, ${hg}, ${hb}`;
  };

  const rgb1 = toRgbString(c1);

  style.setProperty('--gold', c1);
  style.setProperty('--gold-rgb', rgb1);
  style.setProperty('--gold-deep', c2);
  style.setProperty('--gold-soft', `rgba(${rgb1}, 0.15)`);
  style.setProperty('--gold-shadow1', `rgba(${rgb1}, 0.3)`);
  style.setProperty('--gold-shadow2', `rgba(${rgb1}, 0.42)`);

  // 正文文字颜色始终按背景明暗保持高对比护眼色，绝不设为用户选的彩色主题色！
  const lumR = Number.isFinite(Number(bgLuminanceR)) ? Number(bgLuminanceR) : _lastSampledBgRGB[0];
  const lumG = Number.isFinite(Number(bgLuminanceG)) ? Number(bgLuminanceG) : _lastSampledBgRGB[1];
  const lumB = Number.isFinite(Number(bgLuminanceB)) ? Number(bgLuminanceB) : _lastSampledBgRGB[2];
  const luminance = 0.299 * lumR + 0.587 * lumG + 0.114 * lumB;
  if (luminance > 140) {
    style.setProperty('--text-custom', '#2c1d08');
    style.setProperty('--text-dim-custom', 'rgba(44, 29, 8, 0.7)');
  } else {
    style.setProperty('--text-custom', '#f6f1e9');
    style.setProperty('--text-dim-custom', 'rgba(246, 241, 233, 0.7)');
  }

  const blueH = (h + 0.5) % 1;
  const cBlue = hslToHex(blueH, s, l);
  const rgbBlue = toRgbString(cBlue);
  style.setProperty('--blue-soft', `rgba(${rgbBlue}, 0.1)`);

  const glassHex = hslToHex(h, Math.min(s, 0.2), 0.11);
  const veilHex = hslToHex(h, Math.min(s, 0.25), 0.06);
  const veilDarkHex = hslToHex(h, Math.min(s, 0.25), 0.04);
  const strokeHex = hslToHex(h, Math.min(s, 0.4), 0.95);

  const glassRgb = toRgbString(glassHex);
  const veilRgb = toRgbString(veilHex);
  const veilDarkRgb = toRgbString(veilDarkHex);
  const strokeRgb = toRgbString(strokeHex);

  style.setProperty('--card-rgb', glassRgb);
  style.setProperty('--veil-rgb', veilRgb);
  style.setProperty('--veil-dark-rgb', veilDarkRgb);
  style.setProperty('--glass', `rgba(${glassRgb}, var(--card-alpha, 0.67))`);
  style.setProperty('--glass-solid', `rgba(${glassRgb}, clamp(0.2, calc(var(--card-alpha, 0.67) + 0.16), 0.95))`);
  style.setProperty('--veil-light', `rgba(${veilRgb}, calc(var(--veil-alpha, 0.67) * 0.82))`);
  style.setProperty('--veil-dark', `rgba(${veilDarkRgb}, var(--veil-alpha, 0.67))`);
  style.setProperty('--stroke', `rgba(${strokeRgb}, 0.14)`);
}

function applySpecifiedThemeColor(colorStr) {
  const rgb = parseColorToRGB(colorStr);
  if (!rgb) return false;
  applyPaletteFromRGB(rgb[0], rgb[1], rgb[2], _lastSampledBgRGB[0], _lastSampledBgRGB[1], _lastSampledBgRGB[2]);
  return true;
}

const GPP_MOBILE_BG_MEDIA = '@media (max-width: 650px), (max-aspect-ratio: 1/1)';
const GPP_MOBILE_BG_STYLE_ID = 'gppMobileBgOverride';

function legacyBgPosXToFocus(posX, fallback = 50) {
  if (posX === 'left') return 0;
  if (posX === 'right') return 100;
  if (posX === 'center') return 50;
  return fallback;
}

function legacyBgPosYToFocus(posY, fallback = 50) {
  if (posY === 'top') return 0;
  if (posY === 'bottom') return 100;
  if (posY === 'center') return 50;
  return fallback;
}

function bgFocusToLegacyPosX(focusX) {
  if (focusX <= 25) return 'left';
  if (focusX >= 75) return 'right';
  return 'center';
}

function bgFocusToLegacyPosY(focusY) {
  if (focusY <= 25) return 'top';
  if (focusY >= 75) return 'bottom';
  return 'center';
}

function clampThemeInt(raw, min, max, fallback) {
  if (raw === undefined || raw === null || raw === '') return fallback;
  const num = Number(raw);
  if (!Number.isFinite(num)) return fallback;
  return Math.round(Math.min(max, Math.max(min, num)));
}

function clampThemeFloat(raw, min, max, fallback, decimals = 1) {
  if (raw === undefined || raw === null || raw === '') return fallback;
  const num = Number(raw);
  if (!Number.isFinite(num)) return fallback;
  const clamped = Math.min(max, Math.max(min, num));
  const factor = Math.pow(10, decimals);
  const rounded = Math.round(clamped * factor) / factor;
  return Object.is(rounded, -0) ? 0 : rounded;
}

function resolveBgFocusAxis(rawFocus, rawLegacyPos, legacyMapper, fallback) {
  if (rawFocus !== undefined && rawFocus !== null && rawFocus !== '') {
    const num = Number(rawFocus);
    if (Number.isFinite(num)) {
      return { value: clampThemeFloat(num, 0, 100, fallback, 1), explicit: true };
    }
  }
  const mapped = legacyMapper(rawLegacyPos, null);
  if (mapped !== null) {
    return { value: clampThemeFloat(mapped, 0, 100, fallback, 1), explicit: true };
  }
  return { value: clampThemeFloat(fallback, 0, 100, 50, 1), explicit: false };
}

function buildMobileBgOverrideCSS(appearance, desktopFallback) {
  if (!appearance || typeof appearance !== 'object' || appearance.mobile_bg_custom !== true) {
    return '';
  }
  const desk = desktopFallback && typeof desktopFallback === 'object' ? desktopFallback : {};
  const deskFocusX = clampThemeFloat(desk.focusX, 0, 100, 50, 1);
  const deskFocusY = clampThemeFloat(desk.focusY, 0, 100, 50, 1);
  const deskBlur = Number.isFinite(Number(desk.bgBlur)) ? Number(desk.bgBlur) : 0;

  const mobSize = appearance.mobile_bg_size === 'contain' ? 'contain' : 'cover';
  const mobFocusX = clampThemeFloat(appearance.mobile_bg_focus_x, 0, 100, deskFocusX, 1);
  const mobFocusY = clampThemeFloat(appearance.mobile_bg_focus_y, 0, 100, deskFocusY, 1);
  const mobZoom = clampThemeInt(appearance.mobile_bg_zoom, 10, 500, 100);
  const mobOffsetX = clampThemeFloat(appearance.mobile_bg_offset_x, -100, 100, 0, 1);
  const mobOffsetY = clampThemeFloat(appearance.mobile_bg_offset_y, -100, 100, 0, 1);
  const mobScale = ((mobZoom / 100) * (deskBlur > 0 ? 1.03 : 1)).toFixed(4);

  const decls = [
    `--bg-size:${mobSize}`,
    `--bg-pos-x:${mobFocusX}%`,
    `--bg-pos-y:${mobFocusY}%`,
    `--bg-pos:${mobFocusX}% ${mobFocusY}%`,
    `--bg-zoom:${(mobZoom / 100).toFixed(2)}`,
    `--bg-scale:${mobScale}`,
    `--bg-offset-x:${mobOffsetX}%`,
    `--bg-offset-y:${mobOffsetY}%`,
  ].join(';');
  // 同时作用于 :root 与 .bg，避免行内 :root 变量压制媒体查询，同时保持 0 !important。
  return `${GPP_MOBILE_BG_MEDIA}{:root{${decls}}.bg{${decls}}}`;
}

function syncMobileBgOverrideStyle(appearance, desktopFallback) {
  if (typeof document === 'undefined' || typeof document.getElementById !== 'function') return '';
  const hasCustomFlag = appearance && typeof appearance === 'object' && typeof appearance.mobile_bg_custom === 'boolean';
  let styleEl = document.getElementById(GPP_MOBILE_BG_STYLE_ID);
  if (!hasCustomFlag || appearance.mobile_bg_custom !== true) {
    if (styleEl) styleEl.textContent = '';
    return '';
  }
  const cssText = buildMobileBgOverrideCSS(appearance, desktopFallback);
  if (!styleEl && typeof document.createElement === 'function') {
    styleEl = document.createElement('style');
    styleEl.id = GPP_MOBILE_BG_STYLE_ID;
    const host = document.head || document.documentElement || document.body;
    if (host && typeof host.appendChild === 'function') {
      host.appendChild(styleEl);
    }
  }
  if (styleEl) {
    styleEl.textContent = cssText;
  }
  return cssText;
}

function applySharedAppearanceVars(style, appearance) {
  if (!style || typeof style.setProperty !== 'function' || !appearance || typeof appearance !== 'object') return;
  const pickNumOrDefault = (raw, fallback) => {
    if (raw === undefined || raw === null || raw === '') return fallback;
    const num = Number(raw);
    return Number.isFinite(num) ? num : fallback;
  };
  const setClampedNum = (raw, min, max, setter) => {
    if (raw === undefined || raw === null || raw === '') return;
    const num = Number(raw);
    if (!Number.isFinite(num)) return;
    const clamped = Math.min(max, Math.max(min, num));
    setter(clamped);
  };
  const setClampedFloat = (raw, min, max, decimals, setter) => {
    if (raw === undefined || raw === null || raw === '') return;
    const num = Number(raw);
    if (!Number.isFinite(num)) return;
    setter(clampThemeFloat(num, min, max, min, decimals));
  };
  setClampedNum(pickNumOrDefault(appearance.veil_opacity, 67), 0, 90, v => {
    style.setProperty('--veil-alpha', String(Math.round(v * 100) / 10000));
  });
  setClampedNum(pickNumOrDefault(appearance.card_opacity, 67), 10, 95, v => {
    style.setProperty('--card-alpha', String(Math.round(v * 100) / 10000));
  });
  setClampedNum(pickNumOrDefault(appearance.glass_blur, 0), 0, 40, v => {
    style.setProperty('--glass-blur', Math.round(v) + 'px');
  });
  setClampedNum(appearance.bg_brightness, 20, 150, v => {
    style.setProperty('--bg-brightness', String(Math.round(v * 100) / 10000));
  });
  setClampedNum(appearance.bg_saturate, 0, 180, v => {
    style.setProperty('--bg-saturate', String(Math.round(v * 100) / 10000));
  });
  const hasBgBlur = appearance.bg_blur !== undefined && appearance.bg_blur !== null && appearance.bg_blur !== '' && Number.isFinite(Number(appearance.bg_blur));
  const hasBgZoom = appearance.bg_zoom !== undefined && appearance.bg_zoom !== null && appearance.bg_zoom !== '' && Number.isFinite(Number(appearance.bg_zoom));
  const effBgBlur = hasBgBlur ? Math.round(Math.min(24, Math.max(0, Number(appearance.bg_blur)))) : 0;
  const effBgZoom = hasBgZoom ? Math.round(Math.min(500, Math.max(10, Number(appearance.bg_zoom)))) : 100;
  if (hasBgBlur) {
    style.setProperty('--bg-blur', effBgBlur + 'px');
  }
  if (hasBgZoom) {
    style.setProperty('--bg-zoom', String(effBgZoom / 100));
  }
  if (hasBgBlur || hasBgZoom) {
    style.setProperty('--bg-scale', ((effBgZoom / 100) * (effBgBlur > 0 ? 1.03 : 1)).toFixed(4));
  }
  setClampedFloat(appearance.bg_offset_x, -100, 100, 1, v => {
    style.setProperty('--bg-offset-x', v + '%');
  });
  setClampedFloat(appearance.bg_offset_y, -100, 100, 1, v => {
    style.setProperty('--bg-offset-y', v + '%');
  });
  setClampedNum(pickNumOrDefault(appearance.card_radius, 16), 0, 32, v => {
    style.setProperty('--radius', Math.round(v) + 'px');
  });
  if (appearance.bg_size === 'cover' || appearance.bg_size === 'contain') {
    style.setProperty('--bg-size', appearance.bg_size);
  }
  const focusXInfo = resolveBgFocusAxis(appearance.bg_focus_x, appearance.bg_position_x, legacyBgPosXToFocus, 50);
  const focusYInfo = resolveBgFocusAxis(appearance.bg_focus_y, appearance.bg_position, legacyBgPosYToFocus, 50);
  if (focusXInfo.explicit) {
    style.setProperty('--bg-pos-x', focusXInfo.value + '%');
  }
  if (focusYInfo.explicit) {
    style.setProperty('--bg-pos-y', focusYInfo.value + '%');
  }
  if (focusXInfo.explicit || focusYInfo.explicit) {
    style.setProperty('--bg-pos', focusXInfo.value + '% ' + focusYInfo.value + '%');
  }
  syncMobileBgOverrideStyle(appearance, {
    focusX: focusXInfo.value,
    focusY: focusYInfo.value,
    bgBlur: effBgBlur,
  });
}

function applyThemeColorFromBg(bgValue) {
  const rawBg = String(bgValue || '').trim();
  const cfg = (typeof currentAppearanceSettings === 'object' && currentAppearanceSettings) ? currentAppearanceSettings : {};
  if (!rawBg || rawBg === 'none') {
    _lastSampledBgRGB = [20, 15, 11];
    if (cfg.font_color_type === 'specified' && cfg.font_color) {
      applySpecifiedThemeColor(cfg.font_color);
    }
    return;
  }
  if (typeof document === 'undefined' || typeof document.createElement !== 'function') {
    if (cfg.font_color_type === 'specified' && cfg.font_color) {
      applySpecifiedThemeColor(cfg.font_color);
    }
    return;
  }
  const match = rawBg.match(/url\(['"]?(.*?)['"]?\)/);
  const src = match ? match[1] : null;
  const canvas = document.createElement('canvas');
  const ctx = canvas && typeof canvas.getContext === 'function' ? canvas.getContext('2d', { willReadFrequently: true }) : null;
  if (!ctx) {
    if (cfg.font_color_type === 'specified' && cfg.font_color) {
      applySpecifiedThemeColor(cfg.font_color);
    }
    return;
  }
  canvas.width = 64;
  canvas.height = 64;
  if (src) {
    if (cfg.font_color_type === 'specified' && cfg.font_color) {
      applySpecifiedThemeColor(cfg.font_color);
    }
    if (typeof Image !== 'function') return;
    const img = new Image();
    if (src.startsWith('http') && (typeof location === 'undefined' || !src.startsWith(location.origin))) {
      img.crossOrigin = 'Anonymous';
    }
    img.onload = () => {
      ctx.drawImage(img, 0, 0, 64, 64);
      extractAndSetColors(ctx);
    };
    img.src = src;
  } else if (rawBg.includes('gradient')) {
    const matches = rawBg.match(/#[0-9a-fA-F]{3,6}/g);
    let avgR = 0, avgG = 0, avgB = 0, count = 0;
    if (matches) {
      matches.forEach(m => {
        if (m.length === 4) m = '#' + m[1] + m[1] + m[2] + m[2] + m[3] + m[3];
        avgR += parseInt(m.slice(1, 3), 16);
        avgG += parseInt(m.slice(3, 5), 16);
        avgB += parseInt(m.slice(5, 7), 16);
        count++;
      });
      if (count > 0) {
        ctx.fillStyle = `rgb(${Math.round(avgR / count)}, ${Math.round(avgG / count)}, ${Math.round(avgB / count)})`;
      }
    }
    ctx.fillRect(0, 0, 64, 64);
    extractAndSetColors(ctx);
  } else {
    ctx.fillStyle = rawBg;
    ctx.fillRect(0, 0, 64, 64);
    extractAndSetColors(ctx);
  }
}

function extractAndSetColors(ctx) {
  const data = ctx.getImageData(0, 0, 64, 64).data;
  let sumR = 0, sumG = 0, sumB = 0, totalWeight = 0;

  for (let i = 0; i < data.length; i += 16) {
    const r = data[i], g = data[i + 1], b = data[i + 2];
    const [, s, l] = rgbToHsl(r, g, b);
    let weight = s * (1 - Math.abs(2 * l - 1));
    weight = Math.max(weight, 0.02);
    sumR += r * weight;
    sumG += g * weight;
    sumB += b * weight;
    totalWeight += weight;
  }

  let r = 0, g = 0, b = 0;
  if (totalWeight > 0) {
    r = sumR / totalWeight;
    g = sumG / totalWeight;
    b = sumB / totalWeight;
  }
  _lastSampledBgRGB = [r, g, b];

  const cfg = (typeof currentAppearanceSettings === 'object' && currentAppearanceSettings) ? currentAppearanceSettings : {};
  if (cfg.font_color_type === 'specified' && cfg.font_color) {
    const specRgb = parseColorToRGB(cfg.font_color);
    if (specRgb) {
      applyPaletteFromRGB(specRgb[0], specRgb[1], specRgb[2], r, g, b);
      return;
    }
  }
  applyPaletteFromRGB(r, g, b, r, g, b);
}

function rgbToHsl(r, g, b) {
  r /= 255; g /= 255; b /= 255;
  const max = Math.max(r, g, b), min = Math.min(r, g, b);
  let h, s;
  const l = (max + min) / 2;
  if (max === min) { h = s = 0; }
  else {
    const d = max - min;
    s = l > 0.5 ? d / (2 - max - min) : d / (max + min);
    switch (max) {
      case r: h = (g - b) / d + (g < b ? 6 : 0); break;
      case g: h = (b - r) / d + 2; break;
      case b: h = (r - g) / d + 4; break;
    }
    h /= 6;
  }
  return [h, s, l];
}

function hslToHex(h, s, l) {
  let r, g, b;
  if (s === 0) { r = g = b = l; }
  else {
    const hue2rgb = (p, q, t) => {
      if (t < 0) t += 1; if (t > 1) t -= 1;
      if (t < 1 / 6) return p + (q - p) * 6 * t;
      if (t < 1 / 2) return q;
      if (t < 2 / 3) return p + (q - p) * (2 / 3 - t) * 6;
      return p;
    };
    const q = l < 0.5 ? l * (1 + s) : l + s - l * s;
    const p = 2 * l - q;
    r = hue2rgb(p, q, h + 1 / 3); g = hue2rgb(p, q, h); b = hue2rgb(p, q, h - 1 / 3);
  }
  const toHex = x => {
    const hex = Math.round(x * 255).toString(16);
    return hex.length === 1 ? '0' + hex : hex;
  };
  return `#${toHex(r)}${toHex(g)}${toHex(b)}`;
}

function getDefaultPublicNotice(origin) {
  const rawOrigin = origin || (typeof window !== 'undefined' && window.location && window.location.origin) || '';
  const base = String(rawOrigin || '').replace(/\/+$/, '');
  const statusUrl = base ? `${base}/status` : '/status';
  const credentialsUrl = base ? `${base}/credentials` : '/credentials';
  const thinkingExampleUrl = base ? `${base}/express/yes/medium/priority-yes/v1beta` : '/express/yes/medium/priority-yes/v1beta';
  return [
    statusUrl,
    'Gemini Platform Proxy 在线代理服务，提供多节点自动轮换、多 Key 轮询与流式工具抗截断能力。',
    '请求遇到 429 限流时，服务端将按当前调度轮询配置自动重试并切换代理节点；配置多组 Key 时会在重试中自动轮换。',
    '选择带 -抗截断 后缀的模型（如 gemini-4-argon-抗截断）后，将自动启用流式工具抗截断输出。',
    '',
    '安全与隐私说明：',
    '- 本服务不会持久化保存你的 Google API Key，敏感凭据仅用于转发当前请求并在结束后销毁，日志同样进行脱敏处理。',
    '- 传输过程由 HTTPS 保护；如怀疑密钥泄露，可随时在对应平台撤销该 Key。',
    '- 大厅统计默认以第一组条目的 Project ID 作为用户标识，也可在凭据页认证绑定展示昵称。',
    '- 频繁切换出口节点存在上游风控风险，请合理使用。',
    '',
    `进阶用法：可在反向代理地址动态路径段指定思考等级与优先路由（如 ${thinkingExampleUrl}），常用等级包括 low、medium、high 等。`,
    '',
    '快速接入步骤：',
    `1. 打开 ${credentialsUrl}，填写至少一组 Project ID 与 Google API Key（支持多组自动轮询，浏览器本地自动使用服务端公钥密封加密）。`,
    '2. 在「参数调整」中选择连接格式（Google AI Studio 原生 Gemini 或 OpenAI 兼容格式）及 yes / no 模式。',
    '3. 点击「生成接入配置」，妥善保存并复制生成的反向代理地址与代理密码，切勿泄露给他人。',
    '4. 按照页面下方连接配置步骤在客户端中填入反向代理地址与代理密码。',
    `5. 连接并选择模型即可发起请求，前往 ${statusUrl} 查看实时状态与统计数据。`,
  ].join('\n');
}
