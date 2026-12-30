// 订阅源管理与定时拉取设置
let subscriptionRows = [], subscriptionSettingsLoaded = false, subscriptionLoading = false, subscriptionPolicyBound = false, subscriptionDailyTimes = ['16:30'];
const subElement = id => document.getElementById(id);

function isValidSubscriptionTime(raw) {
  return /^([01]\d|2[0-3]):[0-5]\d$/.test(String(raw || '').trim());
}

function normalizeSubscriptionDailyTimes(rawList, fallbackSingle) {
  const candidates = Array.isArray(rawList) && rawList.length
    ? rawList
    : [fallbackSingle || '16:30'];
  const seen = new Set();
  const out = [];
  for (const item of candidates) {
    const t = String(item || '').trim();
    if (isValidSubscriptionTime(t) && !seen.has(t)) {
      seen.add(t);
      out.push(t);
    }
  }
  out.sort();
  return out;
}

function getSubscriptionDailyTimes() {
  return subscriptionDailyTimes.slice();
}

function renderSubscriptionDailyTimes() {
  const box = subElement('subDailyTimesList');
  if (!box) return;
  const canRemove = subscriptionDailyTimes.length > 1;
  box.innerHTML = subscriptionDailyTimes.map(t => `<span class="sub-time-chip" role="listitem" data-time="${esc(t)}"><span class="font-mono">${esc(t)}</span><button type="button" class="sub-time-remove" aria-label="移除时间点 ${esc(t)}" onclick="removeSubscriptionDailyTime('${esc(t)}')" ${canRemove ? '' : 'disabled title="至少保留 1 个时间点"'}>×</button></span>`).join('');
}

function addSubscriptionDailyTime(rawTimeArg) {
  const inputEl = subElement('subDailyTimeInput');
  const val = String(rawTimeArg !== undefined ? rawTimeArg : (inputEl ? inputEl.value : '')).trim();
  if (!isValidSubscriptionTime(val)) {
    toast('请输入有效的每日拉取时间（HH:MM）', 'err');
    return false;
  }
  if (subscriptionDailyTimes.includes(val)) {
    toast('该拉取时间点已存在', 'err');
    return false;
  }
  subscriptionDailyTimes = subscriptionDailyTimes.concat([val]).sort();
  renderSubscriptionDailyTimes();
  setSubscriptionDirty(true);
  return true;
}

function removeSubscriptionDailyTime(timeVal) {
  const target = String(timeVal || '').trim();
  if (!subscriptionDailyTimes.includes(target)) return false;
  if (subscriptionDailyTimes.length <= 1) {
    toast('至少保留 1 个拉取时间点', 'err');
    return false;
  }
  subscriptionDailyTimes = subscriptionDailyTimes.filter(t => t !== target);
  renderSubscriptionDailyTimes();
  setSubscriptionDirty(true);
  return true;
}

function setSubscriptionDirty(dirty) {
  if (typeof window !== 'undefined') window.hasUnsavedSubscriptions = !!dirty;
  if (typeof AdminDirty !== 'undefined') AdminDirty.syncBar();
}

function bindSubscriptionPolicyDirtyListeners() {
  if (subscriptionPolicyBound) return;
  subscriptionPolicyBound = true;
  const mark = () => setSubscriptionDirty(true);
  ['subAutoRefresh', 'subEnableAndTest', 'probeDeleteThreshold', 'probeDeleteMode'].forEach(id => {
    const el = subElement(id);
    if (!el || typeof el.addEventListener !== 'function') return;
    el.addEventListener('change', mark);
    if (id === 'probeDeleteThreshold') {
      el.addEventListener('input', mark);
    }
  });
}

if (typeof AdminDirty !== 'undefined') {
  AdminDirty.register('nodes', {
    isDirty: () => !!(typeof window !== 'undefined' && (window.hasUnsavedSubscriptions || window.hasUnsavedNodePolicy)),
    clear: () => {
      if (typeof window !== 'undefined') {
        window.hasUnsavedSubscriptions = false;
        window.hasUnsavedNodePolicy = false;
      }
    },
    save: async () => {
      const subDirty = !!(typeof window !== 'undefined' && window.hasUnsavedSubscriptions);
      const polDirty = !!(typeof window !== 'undefined' && window.hasUnsavedNodePolicy);
      if (subDirty || (!polDirty && typeof curNodesTab === 'string' && curNodesTab === 'subs')) {
        const ok = await saveSubscriptionOptions();
        if (!ok) return false;
      }
      if ((polDirty || (!subDirty && typeof curNodesTab === 'string' && curNodesTab === 'policy')) && typeof saveNodePolicySettings === 'function') {
        const ok = await saveNodePolicySettings();
        if (!ok) return false;
      }
      return true;
    },
    discard: async () => {
      await loadSubscriptions(true);
      if (typeof loadNodePolicySettings === 'function') {
        await loadNodePolicySettings(true);
      }
    },
    label: '节点与网络有未保存更改',
  });
}

function subscriptionMessage(text, error = false) {
  const el = subElement('subscriptionMessage');
  if (el) {
    el.textContent = text;
    el.className = error ? 'desc error' : 'desc';
  }
}

function subscriptionDate(value) {
  const n = Number(value);
  if (!Number.isFinite(n) || n <= 0) return '-';
  if (typeof formatAppDateTime === 'function') {
    return formatAppDateTime(n, { unit: 'sec' });
  }
  const d = new Date(n * 1000);
  if (Number.isNaN(d.getTime())) return '-';
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: typeof getAppTimezone === 'function' ? getAppTimezone() : 'Asia/Shanghai',
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
  }).formatToParts(d);
  const m = Object.fromEntries(parts.map(p => [p.type, p.value]));
  const hr = m.hour === '24' ? '00' : m.hour;
  return `${m.year}-${m.month}-${m.day} ${hr}:${m.minute}:${m.second}`;
}

function updateSubscriptionTimezoneHint() {
  const hint = subElement('subTimezoneHint');
  if (!hint) return;
  const tz = typeof getAppTimezone === 'function' ? getAppTimezone() : 'Asia/Shanghai';
  const label = typeof getAppTimezoneLabel === 'function' ? getAppTimezoneLabel() : 'UTC+8';
  const summaryEl = typeof hint.querySelector === 'function' ? hint.querySelector('[data-app-tz-summary]') : null;
  if (summaryEl) {
    summaryEl.textContent = `${tz} · ${label}`;
  } else {
    hint.textContent = `定时任务按当前配置的系统时区执行（${tz} · ${label}）。`;
  }
}

async function loadSubscriptions(forceSettings = false) {
  bindSubscriptionPolicyDirtyListeners();
  const target = subElement('subscriptionRows');
  if (!target || subscriptionLoading) return;
  subscriptionLoading = true;
  try {
    const data = await API.subscriptions.list();
    if (data && data.settings && data.settings.timezone && typeof setAppTimezone === 'function') {
      setAppTimezone(data.settings.timezone, data.settings.timezone_label);
    }
    updateSubscriptionTimezoneHint();
    subscriptionRows = data.sources || [];
    const next = data.next_fetch || {};
    target.innerHTML = subscriptionRows.length ? subscriptionRows.map(row => `<tr>
      <td><strong>${esc(row.name)}</strong><div class="desc sub-url-cell" title="${esc(row.url)}">${esc(row.url)}</div></td>
      <td>${row.enabled ? '已启用' : '已暂停'}</td>
      <td>${esc(subscriptionDate(row.last_success))}</td>
      <td>${esc(subscriptionDate(next[row.id]))}</td>
      <td>${Number(row.node_count) || 0}<div class="desc sub-err-cell">${esc(row.last_error || '')}</div></td>
      <td>
        <button type="button" class="btn ghost btn-compact" onclick="editSubscriptionSource(${row.id})">编辑</button>
        <button type="button" class="btn ghost btn-compact" onclick="runSubscriptionsNow([${row.id}])" ${row.enabled ? '' : 'disabled'}>立即拉取</button>
        <button type="button" class="btn ghost btn-compact" onclick="toggleSubscriptionSource(${row.id})">${row.enabled ? '暂停' : '启用'}</button>
        <button type="button" class="btn danger btn-compact" onclick="deleteSubscriptionSource(${row.id})">删除源</button>
      </td>
    </tr>`).join('') : '<tr><td colspan="6" class="desc">尚未保存订阅源。删除订阅源不会删除已导入节点。</td></tr>';
    if (!subscriptionSettingsLoaded || forceSettings) {
      const s = data.settings || {};
      const rawAutoRefresh = s.auto_refresh !== undefined ? s.auto_refresh : s.subscription_auto_refresh;
      subElement('subAutoRefresh').checked = rawAutoRefresh !== undefined ? !!rawAutoRefresh : true;
      const loadedTimes = normalizeSubscriptionDailyTimes(
        Array.isArray(s.daily_times) && s.daily_times.length ? s.daily_times : s.subscription_daily_times,
        s.daily_time || s.subscription_daily_time || '16:30',
      );
      subscriptionDailyTimes = loadedTimes.length ? loadedTimes : ['16:30'];
      renderSubscriptionDailyTimes();
      const inputEl = subElement('subDailyTimeInput');
      if (inputEl && !inputEl.value) inputEl.value = '16:30';
      subElement('subEnableAndTest').checked = s.enable_and_test !== false;
      const rawDeleteThreshold = s.delete_threshold !== undefined ? s.delete_threshold : s.probe_delete_threshold;
      subElement('probeDeleteThreshold').value = rawDeleteThreshold !== undefined && rawDeleteThreshold !== null ? rawDeleteThreshold : 3;
      subElement('probeDeleteMode').value = s.delete_mode || 'consecutive';
      subscriptionSettingsLoaded = true;
      setSubscriptionDirty(false);
    }
  } catch (error) {
    subscriptionMessage('读取订阅列表失败：' + error.message, true);
  } finally {
    subscriptionLoading = false;
  }
}

function clearSubscriptionEditor() {
  subElement('subEditID').value = '0';
  subElement('subName').value = '';
  subElement('subUrl').value = '';
  subElement('subEnabled').checked = true;
}

function editSubscriptionSource(id) {
  const row = subscriptionRows.find(r => r.id === id);
  if (!row) return;
  subElement('subEditID').value = id;
  subElement('subName').value = row.name;
  subElement('subUrl').value = row.url;
  subElement('subEnabled').checked = row.enabled;
}

async function saveSubscriptionSource() {
  const source = {
    id: Number(subElement('subEditID').value) || 0,
    name: subElement('subName').value.trim(),
    url: subElement('subUrl').value.trim(),
    enabled: subElement('subEnabled').checked,
  };
  if (!source.url) {
    toast('请填订阅 URL', 'err');
    return;
  }
  try {
    await API.subscriptions.save(source);
    clearSubscriptionEditor();
    await loadSubscriptions();
    toast('订阅源已保存', 'ok');
  } catch (error) {
    toast('保存订阅源失败：' + error.message, 'err');
  }
}

async function toggleSubscriptionSource(id) {
  const row = subscriptionRows.find(r => r.id === id);
  if (!row) return;
  try {
    await API.subscriptions.save({ ...row, enabled: !row.enabled });
    await loadSubscriptions();
  } catch (error) {
    toast(error.message, 'err');
  }
}

function deleteSubscriptionSource(id) {
  return showConfirm({
    title: '删除订阅源',
    message: '确定删除此订阅源吗？已导入的出口节点会保留在节点池中。',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    try {
      await API.subscriptions.remove(id);
      await loadSubscriptions();
      toast('订阅源已删除', 'ok');
    } catch (error) {
      toast(error.message, 'err');
    }
  });
}

async function runSubscriptionsNow(ids = []) {
  try {
    await API.subscriptions.run(ids);
    subscriptionMessage('已提交订阅拉取任务。');
    if (typeof startTestProgressPolling === 'function') startTestProgressPolling();
  } catch (error) {
    subscriptionMessage(error.message, true);
    toast(error.message, 'err');
  }
}

async function saveSubscriptionOptions() {
  const times = subscriptionDailyTimes.filter(isValidSubscriptionTime);
  const threshold = Number(subElement('probeDeleteThreshold').value);
  if (!times.length || times.length !== subscriptionDailyTimes.length || !Number.isSafeInteger(threshold) || threshold < 0) {
    toast('请至少保留一个有效的每日拉取时间点；删除阈值须为非负整数', 'err');
    return false;
  }
  const sortedTimes = [...new Set(times)].sort();
  try {
    await API.settings.put({
      subscription_auto_refresh: subElement('subAutoRefresh').checked,
      daily_times: sortedTimes,
      daily_time: sortedTimes[0],
      subscription_daily_times: sortedTimes,
      subscription_daily_time: sortedTimes[0],
      subscription_enable_and_test: subElement('subEnableAndTest').checked,
      probe_delete_threshold: threshold,
      probe_delete_mode: subElement('probeDeleteMode').value,
    });
    setSubscriptionDirty(false);
    await loadSubscriptions(true);
    subscriptionMessage('订阅策略已保存。');
    toast('订阅策略已保存', 'ok');
    return true;
  } catch (error) {
    subscriptionMessage(error.message, true);
    toast('保存失败：' + error.message, 'err');
    return false;
  }
}

function resetSubscriptionProbeCounts() {
  return showConfirm({
    title: '重置测速失败与清理记录',
    message: '确定重置全部测速失败次数及自动清理记录吗？下次订阅将允许重新导入曾自动删除的节点。',
    confirmText: '确认重置',
    danger: true,
  }, async () => {
    try {
      await API.subscriptions.resetFailures();
      await loadNodes();
      subscriptionMessage('测速失败及自动清理记录已重置。');
      toast('测速失败及自动清理记录已重置', 'ok');
    } catch (error) {
      toast(error.message, 'err');
    }
  });
}
