// 节点池与前置代理表格渲染、分页及测速进度轮询
var _nodesBodyInit = typeof document !== 'undefined' ? document.getElementById('nodesBody') : null;
if (_nodesBodyInit && typeof _nodesBodyInit.addEventListener === 'function') {
  _nodesBodyInit.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('[data-action]') : null;
    if (!btn) return;
    var uri = btn.dataset.uri;
    var action = btn.dataset.action;
    if (action === 'delete-node') delNode(uri);
    else if (action === 'test-node') testSingleNode(uri);
    else if (action === 'enable-node') enableNode(uri);
    else if (action === 'disable-node') disableNode(uri);
    else if (action === 'lock-node') lockNode(uri, btn.dataset.locked !== '1');
    else if (action === 'trace-node') {
      var nodeKey = btn.dataset.nodeName || uri || '';
      if (nodeKey && typeof openTraceQuery === 'function') {
        openTraceQuery({ q: nodeKey, mode: 'node' });
      }
    }
  });
}

var curNodePage = 1;
var nodePageSize = 50;
var totalNodePages = 1;
var cachedNodesList = [];
window.selectedNodeURIs = window.selectedNodeURIs || new Set();
var testProgressTimer = null;
var testProgressController = null;
var testProgressPolling = false;
var testProgressGeneration = 0;
var testProgressPausedByVisibility = false;
window.nodeSortDesc = localStorage.getItem('gpp_node_sort_desc') === '1';
var curNodesTab = 'pool';
var nodePolicyLoaded = false;
var nodePolicyBound = false;

var NODE_POLICY_FIELDS = [
  { k: 'batch_test_concurrency', label: '批量测速并发数', type: 'number', min: 1, defaultVal: 16 },
  { k: 'batch_test_connect_timeout_seconds', label: '测速连接超时（秒）', type: 'number', min: 1, defaultVal: 5 },
  { k: 'batch_test_timeout_seconds', label: '单节点探测超时（秒）', type: 'number', min: 1, defaultVal: 15 },
  { k: 'health_disable_threshold', label: '节点自动禁用阈值', type: 'number', min: 1, defaultVal: 3 },
  { k: 'force_node_ipv6', label: '强制节点 IPv6', type: 'bool' },
  { k: 'host_ipv6_interface', label: '宿主机 IPv6 网卡', type: 'text' },
  { k: 'host_ipv6_address', label: '宿主机 IPv6 地址', type: 'text' },
];

function setNodePolicyDirty(flag) {
  if (typeof window !== 'undefined') window.hasUnsavedNodePolicy = !!flag;
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar();
  }
}

function bindNodePolicyListeners() {
  if (nodePolicyBound) return;
  var form = typeof document !== 'undefined' ? document.getElementById('nodesPolicyForm') : null;
  if (!form || typeof form.addEventListener !== 'function') return;
  nodePolicyBound = true;
  form.addEventListener('input', function () { setNodePolicyDirty(true); });
  form.addEventListener('change', function () { setNodePolicyDirty(true); });
}

async function loadNodePolicySettings(force) {
  bindNodePolicyListeners();
  if (nodePolicyLoaded && !force) return;
  if (!API.settings || typeof API.settings.get !== 'function') return;
  try {
    var res = await API.settings.get();
    var s = (res && (res.settings || res)) || {};
    for (var i = 0; i < NODE_POLICY_FIELDS.length; i++) {
      var f = NODE_POLICY_FIELDS[i];
      var el = typeof document !== 'undefined' ? document.getElementById('set_' + f.k) : null;
      if (!el) continue;
      if (f.type === 'bool') el.checked = !!s[f.k];
      else el.value = s[f.k] != null ? String(s[f.k]) : (f.defaultVal !== undefined ? String(f.defaultVal) : '');
    }
    nodePolicyLoaded = true;
    setNodePolicyDirty(false);
  } catch (e) {
    toast('加载测速与 IPv6 设置失败: ' + e.message, 'err');
  }
}

async function saveNodePolicySettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  var out = {};
  try {
    for (var i = 0; i < NODE_POLICY_FIELDS.length; i++) {
      var f = NODE_POLICY_FIELDS[i];
      var el = typeof document !== 'undefined' ? document.getElementById('set_' + f.k) : null;
      if (!el) continue;
      if (f.type === 'bool') {
        out[f.k] = !!el.checked;
      } else if (f.type === 'number') {
        var raw = String(el.value == null ? '' : el.value).trim();
        var num = raw === '' ? 0 : Number(raw);
        if (!Number.isSafeInteger(num)) throw Error(f.label + ' 必须为整数');
        if (f.min !== undefined && num < f.min) throw Error(f.label + ' 不能小于 ' + f.min);
        out[f.k] = num;
      } else {
        out[f.k] = String(el.value == null ? '' : el.value).trim();
      }
    }
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }
  try {
    await API.settings.put(out);
    nodePolicyLoaded = true;
    setNodePolicyDirty(false);
    toast('测速与 IPv6 设置已保存', 'ok');
    await loadNodePolicySettings(true);
    return true;
  } catch (e) {
    toast('保存测速与 IPv6 设置失败: ' + e.message, 'err');
    return false;
  }
}

// switchNodesTab 切换节点与网络页子标签：pool | subs | proxy | policy。
function switchNodesTab(tab) {
  var next = (tab === 'subs' || tab === 'proxy' || tab === 'policy') ? tab : 'pool';
  curNodesTab = next;
  document.querySelectorAll('[data-ntab]').forEach(function (b) {
    var active = b.dataset.ntab === next;
    b.classList.toggle('active', active);
    if (typeof b.setAttribute === 'function') b.setAttribute('aria-selected', active ? 'true' : 'false');
    if (active && typeof b.scrollIntoView === 'function') {
      try { b.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
    }
  });
  var panels = { pool: 'nodesTabPool', subs: 'nodesTabSubs', proxy: 'nodesTabProxy', policy: 'nodesTabPolicy' };
  Object.keys(panels).forEach(function (key) {
    var el = document.getElementById(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (next === 'policy') {
    loadNodePolicySettings(false);
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('nodes');
  }
}

// 搜索与统计排序状态（加 Stat 前缀与按延迟排序状态区分）。
var nodeSearchQuery = '';
var nodeSearchTimer = null;
var nodeStatSortKey = 'default'; // default | requests | success_rate
var nodeStatSortDesc = true;
var nodeLockedFilter = '';
var nodeDisabledFilter = '';
var proxyOnlyLocked = false;
window.nodeStatsMap = window.nodeStatsMap || {};
window.lastNodesList = [];
window.lastHealthMap = {};
window.lastProxyHealth = window.lastProxyHealth || {};

// serverInfoFor 从原始 URI 提取 host:port。
function serverInfoFor(rawURI) {
  try {
    if (rawURI.startsWith('vmess://')) {
      var b64Str = rawURI.slice(8).split(/[?#]/)[0];
      var b = atob(b64Str.replace(/-/g, '+').replace(/_/g, '/'));
      var info = JSON.parse(b);
      return (info.add || 'unknown') + ':' + (info.port || '');
    }
    var urlObj = new URL(rawURI);
    return urlObj.hostname + ':' + (urlObj.port || '443');
  } catch (e) {
    return '配置格式复杂';
  }
}

// nodeStatVal 取某节点在某统计维度上的排序值；无数据返回 -1，保证排在最后。
function nodeStatVal(uri, key) {
  var s = window.nodeStatsMap[uri];
  if (!s) return -1;
  switch (key) {
    case 'requests': return s.success || 0;
    case 'success_rate': return s.requests ? (s.success || 0) / s.requests : -1;
    default: return 0;
  }
}

// disabledByHealthOf 从 health 映射读取节点是否因连续失败被自动禁用。
function disabledByHealthOf(uri) {
  var h = (window.lastHealthMap || {})[uri];
  return !!(h && h.disabled_by_health);
}

// filteredNodes 按启用状态、防删状态与搜索词过滤节点列表。
function filteredNodes(nodes) {
  var out = nodes;
  if (nodeDisabledFilter === 'enabled') {
    out = out.filter(function (n) { return !n.disabled; });
  } else if (nodeDisabledFilter === 'disabled_health') {
    out = out.filter(function (n) { return !!n.disabled && disabledByHealthOf(n.raw_uri); });
  } else if (nodeDisabledFilter === 'disabled_manual') {
    out = out.filter(function (n) { return !!n.disabled && !disabledByHealthOf(n.raw_uri); });
  }
  if (nodeLockedFilter === 'only') {
    out = out.filter(function (n) { return !!n.locked; });
  } else if (nodeLockedFilter === 'hide') {
    out = out.filter(function (n) { return !n.locked; });
  }
  var q = (nodeSearchQuery || '').trim().toLowerCase();
  if (!q) return out;
  return out.filter(function (n) {
    var name = (n.name || '').toLowerCase();
    var addr = serverInfoFor(n.raw_uri).toLowerCase();
    var uri = (n.raw_uri || '').toLowerCase();
    return name.indexOf(q) !== -1 || addr.indexOf(q) !== -1 || uri.indexOf(q) !== -1;
  });
}

// sortedNodes 按统计维度排序；'default' 保持后端给出的原始顺序。
function sortedNodes(nodes) {
  if (nodeStatSortKey === 'default') return nodes;
  var arr = nodes.slice();
  arr.sort(function (a, b) {
    var va = nodeStatVal(a.raw_uri, nodeStatSortKey);
    var vb = nodeStatVal(b.raw_uri, nodeStatSortKey);
    if (va !== vb) return nodeStatSortDesc ? vb - va : va - vb;
    return (a.name || '').localeCompare(b.name || '');
  });
  return arr;
}

function onNodeSearchInput(v) {
  if (nodeSearchTimer) clearTimeout(nodeSearchTimer);
  nodeSearchTimer = setTimeout(function () {
    nodeSearchQuery = v || '';
    curNodePage = 1;
    renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
  }, 200);
}

function clearNodeSearch() {
  var el = document.getElementById('nodeSearch');
  if (el) el.value = '';
  nodeSearchQuery = '';
  curNodePage = 1;
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function onNodeSortChange(v) {
  nodeStatSortKey = v || 'default';
  curNodePage = 1;
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function setNodeLockedFilter(v) {
  nodeLockedFilter = v || '';
  curNodePage = 1;
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function setNodeDisabledFilter(v) {
  nodeDisabledFilter = v || '';
  curNodePage = 1;
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function setProxyOnlyLocked(on) {
  proxyOnlyLocked = !!on;
  renderProxyNodes(window.lastProxyNodes || [], window.lastProxyHealth || {});
}

function toggleNodeSortDir() {
  nodeStatSortDesc = !nodeStatSortDesc;
  var b = document.getElementById('btnNodeSortDir');
  if (b) b.textContent = nodeStatSortDesc ? '降序' : '升序';
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function changeNodePage(p) {
  var next = Number(p) || 1;
  if (next < 1) next = 1;
  if (next > totalNodePages) next = totalNodePages;
  curNodePage = next;
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}

function updateSelectHeaderAndBanner() {
  var mainCb = document.getElementById('selectAllNodesCheckbox');
  var banner = document.getElementById('crossPageSelectBanner');
  var bannerText = document.getElementById('crossPageSelectText');
  var bannerTotal = document.getElementById('crossPageSelectTotal');

  if (!cachedNodesList.length) {
    if (mainCb) mainCb.checked = false;
    if (banner) banner.style.display = 'none';
    updateSelCount();
    return;
  }

  var startIdx = (curNodePage - 1) * nodePageSize;
  var endIdx = Math.min(startIdx + nodePageSize, cachedNodesList.length);
  var pageNodes = cachedNodesList.slice(startIdx, endIdx);

  var allPageChecked = pageNodes.length > 0 && pageNodes.every(function (n) { return window.selectedNodeURIs.has(n.raw_uri); });
  if (mainCb) mainCb.checked = allPageChecked;

  if (allPageChecked && cachedNodesList.length > pageNodes.length && window.selectedNodeURIs.size < cachedNodesList.length) {
    if (banner) {
      banner.style.display = 'flex';
      if (bannerText) bannerText.textContent = '当前已选择本页 ' + pageNodes.length + ' 个节点。';
      if (bannerTotal) bannerTotal.textContent = cachedNodesList.length;
    }
  } else {
    if (banner) banner.style.display = 'none';
  }
  updateSelCount();
}

function selectAllNodesAcrossPages() {
  cachedNodesList.forEach(function (n) { window.selectedNodeURIs.add(n.raw_uri); });
  var cbs = document.querySelectorAll('.node-select-cb');
  cbs.forEach(function (cb) { cb.checked = true; });
  var banner = document.getElementById('crossPageSelectBanner');
  if (banner) banner.style.display = 'none';
  var mainCb = document.getElementById('selectAllNodesCheckbox');
  if (mainCb) mainCb.checked = true;
  updateSelCount();
  toast('已选择全部 ' + window.selectedNodeURIs.size + ' 个节点');
}

var nodeLoadSequence = 0;
var nodeStatsInFlight = null;
var nodeStatsScope = '';
var nodeStatsStatus = '';

// 节点列表返回后立即渲染表格，前置代理与统计数据异步加载。
async function loadNodes() {
  if(typeof loadSubscriptions==='function')loadSubscriptions();
  if (curNodesTab === 'policy') loadNodePolicySettings(true);
  const sequence = ++nodeLoadSequence;
  const auxiliary = Promise.allSettled([
    API.proxyNodes.list(), API.nodes.testProgress()
  ]);
  auxiliary.then(results => {
    if (sequence !== nodeLoadSequence) return;
    const pd = results[0].status === 'fulfilled' ? results[0].value : null;
    if (pd) renderProxyNodes(pd.nodes || [], pd.health || {});
    const prog = results[1].status === 'fulfilled' ? results[1].value : null;
    if (prog && prog.running) {
      showTestProgressUI(prog);
      if (!prog.paused) startTestProgressPolling();
    } else if (!testProgressPolling && !testProgressTimer) {
      const el = document.getElementById('testProgress');
      if (el) el.style.display = 'none';
    }
    updateSortBtnLabel();
    refreshNodesView();
  });
  try {
    const d = await API.nodes.list();
    if (sequence !== nodeLoadSequence) return;
    const nodes = d.nodes || [], health = d.health || {};
    const scope = JSON.stringify(nodes.map(n => [n.raw_uri, n.name]).sort((a,b) => a[0].localeCompare(b[0])));
    if (nodeStatsScope !== scope) window.nodeStatsMap = {};
    nodeStatsScope = scope;
    nodeStatsStatus = '统计加载中';
    renderNodesTable(nodes, health);
    refreshNodePoolStats(sequence, scope);
  } catch (e) {
    if (sequence === nodeLoadSequence) toast('节点列表加载失败: ' + e.message, 'err');
  }
}

function refreshNodePoolStats(sequence, scope) {
  if (!nodeStatsInFlight || nodeStatsInFlight.scope !== scope) {
    const pending = { scope, promise: API.nodes.stats() };
    nodeStatsInFlight = pending;
    pending.promise.then(() => {
      if (nodeStatsInFlight === pending) nodeStatsInFlight = null;
    }, () => {
      if (nodeStatsInFlight === pending) nodeStatsInFlight = null;
    });
  }
  nodeStatsInFlight.promise.then(d => {
    if (sequence !== nodeLoadSequence || scope !== nodeStatsScope) return;
    window.nodeStatsMap = d.stats || {};
    const at = Number(d.updated_at);
    const updatedClock = at > 0
      ? (typeof formatAppTime === 'function'
        ? formatAppTime(at, { unit: 'sec' })
        : new Intl.DateTimeFormat('en-GB', { hour12: false, timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(new Date(at * 1000)))
      : '';
    nodeStatsStatus = updatedClock && updatedClock !== '-' ? '统计更新于 ' + updatedClock + '（缓存 30 秒）' : '';
    refreshNodesView();
  }, () => {
    if (sequence !== nodeLoadSequence || scope !== nodeStatsScope) return;
    nodeStatsStatus = '统计暂不可用，节点操作可继续';
    refreshNodesView();
  });
}

function renderNodesTable(nodes, health) {
  window.lastNodesList = nodes;
  window.lastHealthMap = health;
  const enabledCount = nodes.filter(n => !n.disabled).length;
  const disabledCount = nodes.filter(n => n.disabled).length;
  // 禁用细分计数（健康=测速成功自动恢复 / 人工=需手动启用），与「启用状态」四态筛选对应。
  const healthDisabledCount = nodes.filter(n => n.disabled && disabledByHealthOf(n.raw_uri)).length;

  // 顺序：启用状态/防删/搜索过滤 → 统计排序 → 分页。选择与分页都以筛选后的视图为准。
  const view = sortedNodes(filteredNodes(nodes));
  cachedNodesList = view;
  const summaryEl = document.getElementById('nodesSummary');
  if (summaryEl) {
    summaryEl.textContent = '当前共 ' + nodes.length + ' 个节点（启用 ' + enabledCount + ' / 禁用 ' + disabledCount + (disabledCount > 0 ? '：健康 ' + healthDisabledCount + ' · 人工 ' + (disabledCount - healthDisabledCount) : '') + '）' + (view.length !== nodes.length ? ' · 筛选后 ' + view.length + ' 个' : '') + (nodeStatsStatus ? ' · ' + nodeStatsStatus : '');
  }

  totalNodePages = Math.max(1, Math.ceil(view.length / nodePageSize));
  if (curNodePage > totalNodePages) curNodePage = totalNodePages;

  const startIdx = (curNodePage - 1) * nodePageSize;
  const endIdx = Math.min(startIdx + nodePageSize, view.length);
  const pageNodes = view.slice(startIdx, endIdx);

  const tbody = document.getElementById('nodesBody');
  if (!tbody) return;
  const frag = document.createDocumentFragment();

  if (pageNodes.length === 0) {
    var tr = document.createElement('tr');
    var td = document.createElement('td');
    td.colSpan = 6;
    td.className = 'table-empty-cell';
    td.textContent = nodes.length === 0 ? '暂无节点' : '没有符合筛选条件的节点';
    tr.appendChild(td);
    frag.appendChild(tr);
  } else {
    for (var i = 0; i < pageNodes.length; i++) {
      var n = pageNodes[i];
      var tr = document.createElement('tr');

      var cbTd = document.createElement('td');
      cbTd.dataset.label = '选择节点';
      cbTd.className = 'cell-center';
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.className = 'node-select-cb';
      cb.dataset.uri = n.raw_uri;
      cb.checked = window.selectedNodeURIs.has(n.raw_uri);
      cb.setAttribute('aria-label', '选择节点 ' + n.name);
      cb.onchange = function () {
        if (this.checked) window.selectedNodeURIs.add(this.dataset.uri);
        else window.selectedNodeURIs.delete(this.dataset.uri);
        updateSelectHeaderAndBanner();
      };
      cbTd.appendChild(cb);
      tr.appendChild(cbTd);

      var nameTd = document.createElement('td');
      nameTd.dataset.label = '节点名称';
      var nameDiv = document.createElement('div');
      nameDiv.className = 'node-title';
      var nameSpan = document.createElement('span');
      nameSpan.className = 'node-cell-name';
      nameSpan.textContent = n.name;
      nameSpan.title = n.name || '';
      nameDiv.appendChild(nameSpan);
      if (n.disabled) {
        var badge = document.createElement('span');
        badge.className = 'pill pill-sm pill-gap pill-err';
        if (disabledByHealthOf(n.raw_uri)) {
          badge.textContent = '已禁用（健康·测速恢复）';
          badge.title = '连续网络失败触发自动禁用，测速通过后自动恢复';
        } else {
          badge.textContent = '已禁用（人工）';
          badge.title = '人工禁用，需手动启用';
        }
        nameDiv.appendChild(badge);
      } else {
        var badge = document.createElement('span');
        badge.className = 'pill pill-sm pill-gap pill-blue';
        badge.textContent = '候选';
        nameDiv.appendChild(badge);
      }
      if (n.locked) {
        var lockBadge = document.createElement('span');
        lockBadge.className = 'pill pill-sm pill-gap pill-gold';
        lockBadge.textContent = '防删';
        nameDiv.appendChild(lockBadge);
      }
      nameTd.appendChild(nameDiv);

      var serverInfo = serverInfoFor(n.raw_uri);

      var addrDiv = document.createElement('div');
      addrDiv.className = 'node-addr-row';
      addrDiv.appendChild(document.createTextNode('地址: '));
      var code = document.createElement('code');
      code.className = 'node-cell-addr node-addr-code';
      code.textContent = serverInfo;
      code.title = serverInfo || '';
      addrDiv.appendChild(code);
      nameTd.appendChild(addrDiv);
      tr.appendChild(nameTd);

      var typeTd = document.createElement('td');
      typeTd.dataset.label = '协议类型';
      var typeCode = document.createElement('code');
      typeCode.textContent = _tmap[n.type.toLowerCase()] || n.type.toUpperCase();
      typeTd.appendChild(typeCode);
      tr.appendChild(typeTd);

      // 请求级统计列（成功次数/成功率）。
      var st = window.nodeStatsMap[n.raw_uri] || null;
      var successTd = document.createElement('td');
      successTd.dataset.label = '成功/成功率';
      if (st && st.requests) {
        successTd.textContent = (st.success || 0) + ' / ' + Math.round((st.success || 0) / st.requests * 100) + '%';
      } else {
        successTd.className = 'desc';
        successTd.textContent = '-';
      }
      tr.appendChild(successTd);

      var statusTd = document.createElement('td');
      statusTd.dataset.label = '状态/延迟';
      var healthEntry = health[n.raw_uri];
      var nowSec = Math.floor(Date.now() / 1000);
      if (!healthEntry || (!healthEntry.last_success_at && !healthEntry.last_fail_at)) {
        var pill = document.createElement('span');
        pill.className = 'pill pill-dim';
        pill.textContent = '未测试';
        statusTd.appendChild(pill);
      } else if ((healthEntry.cooldown_until || 0) > nowSec) {
        // 冷却中的节点处于短时退避状态，本身未被禁用。
        var coolLeft = (healthEntry.cooldown_until || 0) - nowSec;
        var pill = document.createElement('span');
        pill.className = 'pill pill-mr pill-gold';
        pill.textContent = '冷却 ' + coolLeft + 's';
        pill.title = '429 限流短时退避中（约 ' + coolLeft + 's 后恢复参与调度），节点未被禁用';
        statusTd.appendChild(pill);
        var afterCool = document.createElement('span');
        afterCool.className = 'node-status-tag is-gold';
        afterCool.textContent = '暂歇';
        statusTd.appendChild(afterCool);
      } else if (healthEntry.consecutive_failures === 0) {
        var ms = healthEntry.last_test_ms ? Math.round(healthEntry.last_test_ms) + 'ms' : '';
        var pill = document.createElement('span');
        pill.className = 'pill pill-mr pill-ok';
        pill.textContent = '测试通过 ' + ms;
        statusTd.appendChild(pill);
        var avail = document.createElement('span');
        avail.className = 'node-status-tag is-ok';
        avail.textContent = '可用';
        statusTd.appendChild(avail);
      } else {
        var pill = document.createElement('span');
        pill.className = 'pill pill-mr pill-err';
        var fails = healthEntry.consecutive_failures || 0;
        pill.textContent = '测试失败 ×' + fails;
        pill.title = '连续失败 ' + fails + ' 次；达到「测速与 IPv6」中的自动禁用阈值后自动禁用';
        statusTd.appendChild(pill);

        if (healthEntry.last_test_error) {
          var errSpan = document.createElement('div');
          errSpan.className = 'node-err-msg';
          errSpan.textContent = healthEntry.last_test_error;
          statusTd.appendChild(errSpan);
        }
      }
      if(healthEntry && healthEntry.probe_total>0){
        var probeLine=document.createElement('div');probeLine.className='desc';probeLine.textContent='测速失败：累计 '+(healthEntry.probe_failures||0)+' / 连续 '+(healthEntry.probe_consecutive||0);probeLine.title='仅有效测速结果，共测 '+healthEntry.probe_total+' 次；不含 API 429 或取消';statusTd.appendChild(probeLine);
      }
      tr.appendChild(statusTd);

      var actionTd = document.createElement('td');
      actionTd.dataset.label = '管理操作';
      actionTd.className = 'cell-actions';
      var testBtn = document.createElement('button');
      testBtn.className = 'btn ghost btn-row';
      testBtn.dataset.action = 'test-node';
      testBtn.dataset.uri = n.raw_uri;
      testBtn.textContent = '测试';
      actionTd.appendChild(testBtn);
      var traceBtn = document.createElement('button');
      traceBtn.className = 'btn ghost btn-row';
      traceBtn.dataset.action = 'trace-node';
      traceBtn.dataset.uri = n.raw_uri;
      traceBtn.dataset.nodeName = n.name || serverInfo || '';
      traceBtn.textContent = '查请求';
      traceBtn.title = '在记录追踪中检索该出口节点近期请求与故障';
      actionTd.appendChild(traceBtn);
      if (n.disabled) {
        var enableBtn = document.createElement('button');
        enableBtn.className = 'btn ghost btn-row btn-tone-ok';
        enableBtn.dataset.action = 'enable-node';
        enableBtn.dataset.uri = n.raw_uri;
        enableBtn.textContent = '启用';
        actionTd.appendChild(enableBtn);
      } else if (!n.locked) {
        // 仅对启用且未加防删锁的节点显示禁用按钮。
        var disableBtn = document.createElement('button');
        disableBtn.className = 'btn ghost btn-row btn-tone-err';
        disableBtn.dataset.action = 'disable-node';
        disableBtn.dataset.uri = n.raw_uri;
        disableBtn.textContent = '禁用';
        actionTd.appendChild(disableBtn);
      }
      var lockBtn = document.createElement('button');
      lockBtn.className = 'btn ghost btn-row btn-tone-gold';
      lockBtn.dataset.action = 'lock-node';
      lockBtn.dataset.uri = n.raw_uri;
      lockBtn.dataset.locked = n.locked ? '1' : '0';
      lockBtn.textContent = n.locked ? '解除防删' : '防删';
      actionTd.appendChild(lockBtn);
      var delBtn = document.createElement('button');
      delBtn.className = 'btn danger btn-row';
      delBtn.dataset.action = 'delete-node';
      delBtn.dataset.uri = n.raw_uri;
      delBtn.textContent = '删除';
      actionTd.appendChild(delBtn);
      tr.appendChild(actionTd);
      frag.appendChild(tr);
    }
  }

  tbody.textContent = '';
  tbody.appendChild(frag);

  const pageNumDisplay = document.getElementById('nodesPageNumDisplay');
  if (pageNumDisplay) pageNumDisplay.textContent = curNodePage + ' / ' + totalNodePages;
  const pageInfo = document.getElementById('nodesPaginationInfo');
  if (pageInfo) pageInfo.textContent = view.length > 0 ? ('显示第 ' + (startIdx + 1) + ' - ' + endIdx + ' 条，共 ' + view.length + ' 条') : '共 0 条';

  const btnFirst = document.getElementById('btnPageFirst');
  const btnPrev = document.getElementById('btnPagePrev');
  const btnNext = document.getElementById('btnPageNext');
  const btnLast = document.getElementById('btnPageLast');
  if (btnFirst) btnFirst.disabled = curNodePage <= 1;
  if (btnPrev) btnPrev.disabled = curNodePage <= 1;
  if (btnNext) btnNext.disabled = curNodePage >= totalNodePages;
  if (btnLast) btnLast.disabled = curNodePage >= totalNodePages;

  updateSelectHeaderAndBanner();
}
let currentTestPaused = false;

function nodesPageVisible() {
  var page = document.getElementById('page-nodes');
  var app = document.getElementById('app');
  if (page && page.classList && page.classList.contains('hidden')) return false;
  if (app && app.classList && app.classList.contains('hidden')) return false;
  return true;
}

function clearNodeProgressHandles() {
  if (testProgressTimer) {
    clearTimeout(testProgressTimer);
    testProgressTimer = null;
  }
  if (testProgressController) {
    try { testProgressController.abort(); } catch (_) {}
    testProgressController = null;
  }
}

function stopNodeProgressPolling() {
  testProgressPolling = false;
  testProgressPausedByVisibility = false;
  testProgressGeneration++;
  clearNodeProgressHandles();
}

function showTestProgressUI(prog) {
  const progressEl = document.getElementById('testProgress');
  const progressText = document.getElementById('testProgressText');
  const progressFill = document.getElementById('testProgressFill');
  const progressDetail = document.getElementById('testProgressDetail');
  const btnPause = document.getElementById('btnTestPauseResume');
  if (!progressEl) return;
  progressEl.style.display = 'block';
  currentTestPaused = !!prog.paused;
  if (btnPause) {
    btnPause.textContent = currentTestPaused ? '恢复' : '暂停';
    btnPause.className = 'btn ghost btn-compact';
  }
  if (currentTestPaused) {
    stopNodeProgressPolling();
  }
  const done = prog.done || 0;
  const total = prog.total || 1;
  const ok = prog.ok_count || 0;
  const failed = prog.fail_count || 0;
  progressFill.style.width = Math.round(done / total * 100) + '%';
  const statusStr = currentTestPaused ? '已暂停' : '测试中';
  progressText.textContent = statusStr + ' ' + done + '/' + total + ' · 通过 ' + ok + ' · 失败 ' + failed;
  if (prog.skip_count) progressText.textContent += ' · 跳过 ' + prog.skip_count;
  progressDetail.textContent = '当前状态: ' + (prog.current_node || '');
}
async function toggleTestPauseResume() {
  try {
    if (currentTestPaused) {
      await API.nodes.testResume();
      currentTestPaused = false;
      const btnPause = document.getElementById('btnTestPauseResume');
      if (btnPause) {
        btnPause.textContent = '暂停';
        btnPause.className = 'btn ghost btn-compact';
      }
      const progressText = document.getElementById('testProgressText');
      if (progressText && progressText.textContent.startsWith('已暂停')) {
        progressText.textContent = progressText.textContent.replace(/^已暂停/, '测试中');
      }
      startTestProgressPolling();
      toast('已恢复批量测速', 'ok');
    } else {
      await API.nodes.testPause();
      currentTestPaused = true;
      stopNodeProgressPolling();
      const btnPause = document.getElementById('btnTestPauseResume');
      if (btnPause) {
        btnPause.textContent = '恢复';
        btnPause.className = 'btn ghost btn-compact';
      }
      const progressText = document.getElementById('testProgressText');
      if (progressText && progressText.textContent.startsWith('测试中')) {
        progressText.textContent = progressText.textContent.replace(/^测试中/, '已暂停');
      }
      toast('批量测速已暂停');
    }
  } catch (e) {
    toast(e.message || '操作失败', 'err');
  }
}

function scheduleNodeProgressPoll(delayMs) {
  if (testProgressTimer) {
    clearTimeout(testProgressTimer);
    testProgressTimer = null;
  }
  if (!testProgressPolling || currentTestPaused || !nodesPageVisible() || (typeof document !== 'undefined' && document.hidden)) {
    return;
  }
  var generation = testProgressGeneration;
  testProgressTimer = setTimeout(function () {
    testProgressTimer = null;
    pollNodeTestProgress(generation);
  }, delayMs);
}

async function pollNodeTestProgress(generation) {
  if (!testProgressPolling || generation !== testProgressGeneration || currentTestPaused || !nodesPageVisible() || (typeof document !== 'undefined' && document.hidden)) {
    return;
  }
  if (testProgressController) {
    try { testProgressController.abort(); } catch (_) {}
  }
  var controller = typeof AbortController === 'function' ? new AbortController() : null;
  testProgressController = controller;
  try {
    var prog = await API.nodes.testProgress(controller ? controller.signal : undefined);
    if (!testProgressPolling || generation !== testProgressGeneration || (controller && controller.signal.aborted)) {
      return;
    }
    if (prog && prog.running) {
      showTestProgressUI(prog);
      if (!prog.paused) {
        scheduleNodeProgressPoll(1000);
      }
    } else {
      stopNodeProgressPolling();
      var progressEl = document.getElementById('testProgress');
      if (progressEl) progressEl.style.display = 'none';
      if (prog && prog.error) {
        if (progressEl) progressEl.style.display = 'block';
        var detail = document.getElementById('testProgressDetail');
        if (detail) detail.textContent = prog.error;
        var text = document.getElementById('testProgressText');
        if (text) text.textContent = '测速异常停止';
        toast(prog.error, 'err');
      } else {
        toast('批量测速完成', 'ok');
      }
      loadNodes();
    }
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    if (testProgressPolling && generation === testProgressGeneration && !currentTestPaused) {
      scheduleNodeProgressPoll(1000);
    }
  } finally {
    if (testProgressController === controller) {
      testProgressController = null;
    }
  }
}

function startTestProgressPolling() {
  if (testProgressPolling) return;
  testProgressPolling = true;
  testProgressPausedByVisibility = false;
  testProgressGeneration++;
  scheduleNodeProgressPoll(1000);
}

if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) {
      if (testProgressPolling) {
        testProgressPausedByVisibility = true;
        testProgressGeneration++;
        clearNodeProgressHandles();
      }
    } else if (testProgressPausedByVisibility) {
      testProgressPausedByVisibility = false;
      if (testProgressPolling && !currentTestPaused && nodesPageVisible()) {
        testProgressGeneration++;
        scheduleNodeProgressPoll(0);
      }
    }
  });
}
function updateSortBtnLabel() {
  const b = document.getElementById('btnSortByLatency');
  if (b) b.textContent = window.nodeSortDesc ? '按延迟降序排序' : '按延迟升序排序';
}
function getSelectedNodeURIs() {
  return Array.from(window.selectedNodeURIs);
}
// toggleSelectAllNodes 对当前筛选视图内的节点执行全选或反选。
function toggleSelectAllNodes() {
  if (!cachedNodesList.length) return;
  var allSelected = cachedNodesList.every(function (n) { return window.selectedNodeURIs.has(n.raw_uri); });
  cachedNodesList.forEach(function (n) {
    if (allSelected) window.selectedNodeURIs.delete(n.raw_uri);
    else window.selectedNodeURIs.add(n.raw_uri);
  });
  updateNodeSelectionUI();
}
function toggleSelectAllNodesCheckbox(mainCb) {
  const startIdx = (curNodePage - 1) * nodePageSize;
  const endIdx = Math.min(startIdx + nodePageSize, cachedNodesList.length);
  const pageNodes = cachedNodesList.slice(startIdx, endIdx);

  pageNodes.forEach(function (n) {
    if (mainCb.checked) window.selectedNodeURIs.add(n.raw_uri);
    else window.selectedNodeURIs.delete(n.raw_uri);
  });
  updateNodeSelectionUI();
}

// updateNodeSelectionUI 本地同步复选框状态与选中计数。
function updateNodeSelectionUI() {
  var boxes = document.querySelectorAll('#nodesBody input[type="checkbox"][data-uri]');
  for (var i = 0; i < boxes.length; i++) {
    boxes[i].checked = window.selectedNodeURIs.has(boxes[i].dataset.uri);
  }
  updateSelectHeaderAndBanner();
}

// updateSelCount 更新选中节点计数。
function updateSelCount() {
  var el = document.getElementById('selCount');
  if (el) el.textContent = String(window.selectedNodeURIs.size || 0);
}
function renderProxyNodes(nodes, health) {
  window.lastProxyNodes = nodes || [];
  window.lastProxyHealth = health || {};
  var view = proxyOnlyLocked
    ? window.lastProxyNodes.filter(function (n) { return !!n.locked; })
    : window.lastProxyNodes;
  const tbody = document.getElementById('proxyNodesBody');
  if (!tbody) return;
  const frag = document.createDocumentFragment();

  if (!view.length) {
    const tr = document.createElement('tr');
    const td = document.createElement('td');
    td.colSpan = 4;
    td.className = 'table-empty-cell';
    td.textContent = window.lastProxyNodes.length
      ? '没有符合筛选条件的前置代理节点'
      : '暂无前置代理节点';
    tr.appendChild(td);
    frag.appendChild(tr);
  } else {
    for (const n of view) {
      const h = health[n.raw_uri] || {};
      const tr = document.createElement('tr');

      const nameTd = document.createElement('td');
      const nameDiv = document.createElement('div');
      nameDiv.className = 'node-title';
      nameDiv.textContent = n.name || n.raw_uri;
      if (n.disabled) {
        const badge = document.createElement('span');
        badge.className = 'pill pill-sm pill-gap pill-dim';
        badge.textContent = '已禁用';
        nameDiv.appendChild(badge);
      }
      if (n.locked) {
        const lockBadge = document.createElement('span');
        lockBadge.className = 'pill pill-sm pill-gap pill-gold';
        lockBadge.textContent = '防删';
        nameDiv.appendChild(lockBadge);
      }
      nameTd.appendChild(nameDiv);
      tr.appendChild(nameTd);

      const typeTd = document.createElement('td');
      const typeCode = document.createElement('code');
      typeCode.textContent = (n.type || '').toUpperCase();
      typeTd.appendChild(typeCode);
      tr.appendChild(typeTd);

      const statusTd = document.createElement('td');
      if (h.cooldown_until > Math.floor(Date.now() / 1000)) {
        const pill = document.createElement('span');
        pill.className = 'pill pill-gold';
        pill.textContent = '冷却中';
        statusTd.appendChild(pill);
      } else if ((h.last_success_at || 0) > (h.last_fail_at || 0)) {
        const pill = document.createElement('span');
        pill.className = 'pill pill-ok';
        const ms = h.last_test_ms ? Math.round(h.last_test_ms) + 'ms' : '';
        pill.textContent = '测试通过 ' + ms;
        statusTd.appendChild(pill);
      } else if (h.last_fail_at > 0) {
        const pill = document.createElement('span');
        pill.className = 'pill pill-mr pill-err';
        pill.textContent = '测试失败';
        statusTd.appendChild(pill);
        if (h.last_test_error) {
          const errSpan = document.createElement('div');
          errSpan.className = 'node-err-sub';
          errSpan.textContent = h.last_test_error;
          statusTd.appendChild(errSpan);
        }
      } else {
        const pill = document.createElement('span');
        pill.className = 'pill pill-dim';
        pill.textContent = '未测试';
        statusTd.appendChild(pill);
      }
      tr.appendChild(statusTd);

      const actionTd = document.createElement('td');
      actionTd.className = 'cell-actions';

      const testBtn = document.createElement('button');
      testBtn.className = 'btn ghost btn-row';
      testBtn.textContent = '测试';
      testBtn.onclick = function () { testProxyNode(n.raw_uri); };
      actionTd.appendChild(testBtn);

      const toggleBtn = document.createElement('button');
      toggleBtn.className = 'btn ghost btn-row ' + (n.disabled ? 'btn-tone-ok' : 'btn-tone-gold');
      toggleBtn.textContent = n.disabled ? '启用' : '禁用';
      toggleBtn.onclick = function () { toggleProxyNode(n.raw_uri, !n.disabled); };
      actionTd.appendChild(toggleBtn);

      const lockBtn = document.createElement('button');
      lockBtn.className = 'btn ghost btn-row btn-tone-gold';
      lockBtn.textContent = n.locked ? '解除防删' : '防删';
      lockBtn.onclick = function () { lockProxyNode(n.raw_uri, !n.locked); };
      actionTd.appendChild(lockBtn);

      const delBtn = document.createElement('button');
      delBtn.className = 'btn danger btn-row';
      delBtn.textContent = '删除';
      delBtn.onclick = function () { deleteProxyNode(n.raw_uri); };
      actionTd.appendChild(delBtn);

      tr.appendChild(actionTd);
      frag.appendChild(tr);
    }
  }

  tbody.textContent = '';
  tbody.appendChild(frag);
}
