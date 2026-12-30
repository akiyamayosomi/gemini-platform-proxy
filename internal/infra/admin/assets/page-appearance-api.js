// 外观设置后台接口调用

let currentAppearanceSettings = {};
let _pendingAppearancePatch = {};
let _saveTimeout = null;

function formatSafeBgUrlCss(rawUrl) {
  const trimmed = String(rawUrl || '').trim();
  if (!trimmed || /[\r\n\u0000-\u001f]/.test(trimmed)) return '';
  const lower = trimmed.toLowerCase();
  if (lower.startsWith('javascript:') || lower.startsWith('data:') || lower.startsWith('vbscript:')) {
    return '';
  }
  if (!/^https?:\/\//i.test(trimmed) && !trimmed.startsWith('/')) {
    return '';
  }
  const escaped = trimmed.replace(/[\\'()"]/g, ch => '%' + ch.charCodeAt(0).toString(16).toUpperCase());
  return `url('${escaped}')`;
}

async function saveAppearanceSettings(update) {
  Object.assign(currentAppearanceSettings, update);
  Object.assign(_pendingAppearancePatch, update);
  if (_saveTimeout) clearTimeout(_saveTimeout);
  _saveTimeout = setTimeout(async () => {
    _saveTimeout = null;
    const patch = Object.assign({}, _pendingAppearancePatch);
    _pendingAppearancePatch = {};
    try {
      await API.settings.put(patch);
    } catch (e) {
      toast('外观设置保存失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
    }
  }, 360);
}

async function flushAppearanceSettings() {
  if (_saveTimeout) {
    clearTimeout(_saveTimeout);
    _saveTimeout = null;
  }
  const patch = Object.assign({}, _pendingAppearancePatch);
  _pendingAppearancePatch = {};
  if (currentAppearanceSettings.veil_opacity !== undefined) patch.veil_opacity = currentAppearanceSettings.veil_opacity;
  if (currentAppearanceSettings.card_opacity !== undefined) patch.card_opacity = currentAppearanceSettings.card_opacity;
  if (currentAppearanceSettings.glass_blur !== undefined) patch.glass_blur = currentAppearanceSettings.glass_blur;
  if (currentAppearanceSettings.bg_brightness !== undefined) patch.bg_brightness = currentAppearanceSettings.bg_brightness;
  if (currentAppearanceSettings.bg_saturate !== undefined) patch.bg_saturate = currentAppearanceSettings.bg_saturate;
  if (currentAppearanceSettings.bg_blur !== undefined) patch.bg_blur = currentAppearanceSettings.bg_blur;
  if (currentAppearanceSettings.card_radius !== undefined) patch.card_radius = currentAppearanceSettings.card_radius;
  if (currentAppearanceSettings.bg_zoom !== undefined) patch.bg_zoom = currentAppearanceSettings.bg_zoom;
  if (currentAppearanceSettings.bg_offset_x !== undefined) patch.bg_offset_x = currentAppearanceSettings.bg_offset_x;
  if (currentAppearanceSettings.bg_offset_y !== undefined) patch.bg_offset_y = currentAppearanceSettings.bg_offset_y;
  if (currentAppearanceSettings.bg_size) patch.bg_size = currentAppearanceSettings.bg_size;
  if (currentAppearanceSettings.bg_position_x) patch.bg_position_x = currentAppearanceSettings.bg_position_x;
  if (currentAppearanceSettings.bg_position) patch.bg_position = currentAppearanceSettings.bg_position;
  if (currentAppearanceSettings.bg_focus_x !== undefined) patch.bg_focus_x = currentAppearanceSettings.bg_focus_x;
  if (currentAppearanceSettings.bg_focus_y !== undefined) patch.bg_focus_y = currentAppearanceSettings.bg_focus_y;
  if (typeof currentAppearanceSettings.mobile_bg_custom === 'boolean') patch.mobile_bg_custom = currentAppearanceSettings.mobile_bg_custom;
  if (currentAppearanceSettings.mobile_bg_size) patch.mobile_bg_size = currentAppearanceSettings.mobile_bg_size;
  if (currentAppearanceSettings.mobile_bg_focus_x !== undefined) patch.mobile_bg_focus_x = currentAppearanceSettings.mobile_bg_focus_x;
  if (currentAppearanceSettings.mobile_bg_focus_y !== undefined) patch.mobile_bg_focus_y = currentAppearanceSettings.mobile_bg_focus_y;
  if (currentAppearanceSettings.mobile_bg_zoom !== undefined) patch.mobile_bg_zoom = currentAppearanceSettings.mobile_bg_zoom;
  if (currentAppearanceSettings.mobile_bg_offset_x !== undefined) patch.mobile_bg_offset_x = currentAppearanceSettings.mobile_bg_offset_x;
  if (currentAppearanceSettings.mobile_bg_offset_y !== undefined) patch.mobile_bg_offset_y = currentAppearanceSettings.mobile_bg_offset_y;
  if (currentAppearanceSettings.font_size) patch.font_size = currentAppearanceSettings.font_size;
  if (currentAppearanceSettings.font_color_type) patch.font_color_type = currentAppearanceSettings.font_color_type;
  if (currentAppearanceSettings.font_color) patch.font_color = currentAppearanceSettings.font_color;
  try {
    if (Object.keys(patch).length > 0) {
      await API.settings.put(patch);
    }
    toast('外观设置已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存外观设置失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
    return false;
  }
}

async function setBgAndSync(v) {
  if (!v) return;
  applyBg(v);
  try { localStorage.setItem('gpp_bg', v); } catch (_) {}
  try {
    await API.settings.put({ background_image: v });
    toast('背景已更换', 'ok');
    if (typeof loadAppearance === 'function') await loadAppearance();
  } catch (e) {
    toast('同步背景失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
  }
}

function applyBgUrl() {
  const el = $('#bgUrl');
  const u = el ? el.value.trim() : '';
  if (!u) return;
  const cssUrl = formatSafeBgUrlCss(u);
  if (!cssUrl) {
    toast('请输入有效的背景图链接（仅支持 https://、http:// 或 / 开头路径）', 'err');
    return;
  }
  setBgAndSync(cssUrl);
}

async function uploadBg(e) {
  const input = e && e.target;
  const f = input && input.files && input.files[0];
  if (!f) return;
  if (f.size > 16 * 1024 * 1024) {
    toast('文件不能超过 16MB', 'err');
    input.value = '';
    return;
  }
  const fd = new FormData();
  fd.append('file', f);
  try {
    const data = await API.appearance.uploadBg(fd);
    if (data && data.ok && data.url) {
      await setBgAndSync(data.url);
    } else {
      toast((data && data.error && data.error.message) || '上传失败', 'err');
    }
  } catch (err) {
    toast('上传失败: ' + (err && err.message ? err.message : '未知错误'), 'err');
  } finally {
    if (input) input.value = '';
  }
}

function resetBg() {
  try { localStorage.removeItem('gpp_bg'); } catch (_) {}
  applyBg(DEFAULT_BG);
  API.settings.put({ background_image: DEFAULT_BG })
    .then(() => { if (typeof loadAppearance === 'function') loadAppearance(); })
    .catch(e => toast('恢复默认背景同步失败: ' + (e && e.message ? e.message : '未知错误'), 'err'));
  toast('已恢复默认背景', 'ok');
}

function deletePreset(val, event) {
  if (event && typeof event.stopPropagation === 'function') event.stopPropagation();
  const isImage = typeof val === 'string' && val.startsWith('url');
  showConfirm({
    title: isImage ? '删除背景图片' : '删除自定义预设',
    message: isImage ? '确定删除这张已上传的背景图片吗？此操作不可恢复。' : '确定删除这个自定义外观预设吗？',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    if (isImage) {
      const match = val.match(/\/assets\/(background[^'"\/\s)]+\.(?:jpg|jpeg|png|gif|webp))/i);
      if (!match || !match[1]) {
        toast('无法识别可删除的背景文件名', 'err');
        return;
      }
      try {
        const res = await API.appearance.deleteBg(match[1]);
        if (res && res.ok !== false) {
          toast('背景图片已删除', 'ok');
          if (typeof loadAppearance === 'function') await loadAppearance();
        }
      } catch (e) {
        toast('删除失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
      }
    } else if (Array.isArray(currentAppearanceSettings.custom_bg_presets)) {
      const nextPresets = currentAppearanceSettings.custom_bg_presets.filter(p => p !== val);
      try {
        await API.settings.put({ custom_bg_presets: nextPresets });
        currentAppearanceSettings.custom_bg_presets = nextPresets;
        toast('自定义预设已删除', 'ok');
        if (typeof loadAppearance === 'function') await loadAppearance();
      } catch (e) {
        toast('删除失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
      }
    }
  });
}

if (typeof window !== 'undefined') {
  window.deletePreset = deletePreset;
}
