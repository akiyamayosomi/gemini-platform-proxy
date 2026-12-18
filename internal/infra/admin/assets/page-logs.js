// 运行日志拉取、过滤与自动刷新

let logsRefreshTimer = null;
let logsFetchController = null;
let logsPollingActive = false;
let logsGeneration = 0;
let logsHasRendered = false;
let cachedLogEntries = [];

const LOGS_POLL_INTERVAL = 3000;

function logsPageVisible() {
  const diagPage = $('#page-diagnostics');
  const runtimeTab = $('#diagTabRuntime');
  const legacyPage = $('#page-logs');
  const app = $('#app');
  if (app && app.classList && app.classList.contains('hidden')) return false;
  if (diagPage && diagPage.classList && diagPage.classList.contains('hidden')) return false;
  if (runtimeTab && runtimeTab.classList && runtimeTab.classList.contains('hidden')) return false;
  if (!diagPage && legacyPage && legacyPage.classList && legacyPage.classList.contains('hidden')) return false;
  return true;
}

function clearLogsHandles() {
  if (logsRefreshTimer) {
    clearTimeout(logsRefreshTimer);
    logsRefreshTimer = null;
  }
  if (logsFetchController) {
    try { logsFetchController.abort(); } catch (_) {}
    logsFetchController = null;
  }
}

function stopLogsPolling() {
  logsPollingActive = false;
  logsGeneration++;
  clearLogsHandles();
}

function shouldAutoRefreshLogs() {
  const check = $('#autoRefreshLogsCheck');
  const checked = check ? !!check.checked : true;
  return logsPollingActive && checked && logsPageVisible() && !(typeof document !== 'undefined' && document.hidden);
}

function scheduleLogsPoll() {
  if (logsRefreshTimer) {
    clearTimeout(logsRefreshTimer);
    logsRefreshTimer = null;
  }
  if (!shouldAutoRefreshLogs()) return;
  const generation = logsGeneration;
  logsRefreshTimer = setTimeout(() => {
    logsRefreshTimer = null;
    fetchAndRenderLogs(generation, true);
  }, LOGS_POLL_INTERVAL);
}

async function fetchAndRenderLogs(generation, silentError) {
  if (generation !== logsGeneration || !logsPageVisible() || (typeof document !== 'undefined' && document.hidden)) {
    return;
  }
  if (logsFetchController) {
    try { logsFetchController.abort(); } catch (_) {}
  }
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  logsFetchController = controller;
  try {
    const data = await API.logs.get(controller ? controller.signal : undefined);
    if (generation !== logsGeneration || (controller && controller.signal.aborted)) return;
    if (data && data.ok !== false) {
      renderLogs(data.content || '');
    } else if (!silentError) {
      toast('拉取日志失败', 'err');
    }
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    if (!silentError) toast('拉取日志失败: ' + (e && e.message ? e.message : '未知错误'), 'err');
  } finally {
    if (logsFetchController === controller) {
      logsFetchController = null;
    }
    if (generation === logsGeneration && shouldAutoRefreshLogs()) {
      scheduleLogsPoll();
    }
  }
}

async function loadLogs() {
  const check = $('#autoRefreshLogsCheck');
  const generation = ++logsGeneration;
  clearLogsHandles();

  logsPollingActive = check ? !!check.checked : true;
  await fetchAndRenderLogs(generation, false);
}

function parseLogLines(content) {
  const lines = String(content || '').split('\n').filter(l => l.trim() !== '');
  return lines.map(line => {
    let level = 'info';
    let timeStr = '';
    let msg = line;

    const timeMatch = line.match(/^(\d{4}\/\d{2}\/\d{2} \d{2}:\d{2}:\d{2})\s+(.*)/);
    if (timeMatch) {
      timeStr = timeMatch[1];
      msg = timeMatch[2];
    }

    if (msg.includes('[Config]') || msg.includes('[Server]')) level = 'info';
    if (msg.includes('警告') || msg.includes('warn') || msg.includes('WARN') || msg.includes('[WARN]')) level = 'warn';
    if (msg.includes('失败') || msg.includes('error') || msg.includes('ERROR') || msg.includes('错误') || msg.includes('[ERRO]')) level = 'error';

    let levelClass = 'log-level-info';
    let levelText = 'INFO';
    if (level === 'warn') { levelClass = 'log-level-warn'; levelText = 'WARN'; }
    else if (level === 'error') { levelClass = 'log-level-error'; levelText = 'ERRO'; }

    return {
      timeStr,
      level,
      levelClass,
      levelText,
      msg,
      searchBlob: (timeStr + ' ' + levelText + ' ' + msg).toLowerCase(),
    };
  });
}

function renderLogs(content) {
  cachedLogEntries = parseLogLines(content);
  filterRenderedLogs(true);
}

function filterRenderedLogs(allowAutoScroll) {
  const tbody = $('#logUITbody');
  if (!tbody) return;

  const searchEl = $('#logSearchInput');
  const levelEl = $('#logLevelFilter');
  const keyword = searchEl ? String(searchEl.value || '').trim().toLowerCase() : '';
  const levelFilter = levelEl ? String(levelEl.value || '').trim().toLowerCase() : '';

  const uiEl = $('#logContentUI');
  const hasScrollGeometry = !!(uiEl && typeof uiEl.scrollHeight === 'number' && typeof uiEl.clientHeight === 'number' && uiEl.clientHeight > 0);
  const wasAtBottom = !logsHasRendered || !hasScrollGeometry || ((uiEl.scrollHeight - uiEl.scrollTop - uiEl.clientHeight) <= 24);

  const matched = cachedLogEntries.filter(entry => {
    if (levelFilter && entry.level !== levelFilter) return false;
    if (keyword && !entry.searchBlob.includes(keyword)) return false;
    return true;
  });

  if (!matched.length) {
    const emptyText = cachedLogEntries.length ? '没有符合筛选条件的日志记录' : '暂无运行日志';
    tbody.innerHTML = `<tr><td colspan="3" class="table-empty-cell">${esc(emptyText)}</td></tr>`;
  } else {
    tbody.innerHTML = matched.map(entry => `<tr>
      <td>${esc(entry.timeStr)}</td>
      <td class="${entry.levelClass}">${entry.levelText}</td>
      <td>${esc(entry.msg)}</td>
    </tr>`).join('');
  }

  logsHasRendered = true;
  // 若用户正在向上回看历史日志（未处于底部），自动刷新时不强行将滚动条拉回底部
  if (uiEl && wasAtBottom && allowAutoScroll === true) {
    uiEl.scrollTop = uiEl.scrollHeight;
  }
}

// clearLogs 清空运行日志（后端经 logger 加锁 truncate，避免与并发写竞争），随后刷新视图。
function clearLogs() {
  showConfirm({
    title: '清空运行日志',
    message: '确定清空当前系统运行日志吗？此操作不可恢复。',
    confirmText: '确认清空',
    danger: true,
  }, async () => {
    try {
      await API.logs.reset();
      cachedLogEntries = [];
      toast('已清空运行日志', 'ok');
      loadLogs();
    } catch (e) {
      toast('清空失败: ' + e.message, 'err');
    }
  });
}

function toggleAutoRefreshLogs(silent) {
  const check = $('#autoRefreshLogsCheck');
  if (!check) return;
  if (check.checked) {
    logsPollingActive = true;
    scheduleLogsPoll();
    if (silent !== true) toast('已开启自动刷新日志', 'ok');
  } else {
    stopLogsPolling();
    if (silent !== true) toast('已关闭自动刷新日志');
  }
}

if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      if (logsPollingActive) {
        logsGeneration++;
        clearLogsHandles();
      }
    } else if (shouldAutoRefreshLogs()) {
      const generation = ++logsGeneration;
      fetchAndRenderLogs(generation, true);
    }
  });
}
