// 出口节点与前置代理数据操作

var proxyBatchTestToken = 0;
var proxyBatchTesting = false;

function cancelProxyBatchTest() {
  proxyBatchTestToken++;
  proxyBatchTesting = false;
  const btn = typeof document !== 'undefined' ? document.getElementById('btnTestAllProxyNodes') : null;
  if (btn) {
    btn.disabled = false;
    btn.textContent = '批量测试';
  }
}

async function testAllNodes() {
  if ((typeof testProgressPolling !== 'undefined' && testProgressPolling) || (typeof testProgressTimer !== 'undefined' && testProgressTimer)) {
    return toast('已有批量测试正在进行中');
  }
  const d = await API.nodes.list();
  const nodes = d.nodes || [];
  if (!nodes.length) return toast('无可测试节点');

  const enabled = nodes.filter(function (n) { return !n.disabled; });
  if (!enabled.length) return toast('没有已启用的节点可测试');

  toast('已开始批量测速...');
  await API.nodes.testAll();
  if (typeof startTestProgressPolling === 'function') startTestProgressPolling();
}
async function terminateTestAll() {
  try {
    await API.nodes.testTerminate();
    if (typeof stopNodeProgressPolling === 'function') {
      stopNodeProgressPolling();
    } else if (typeof testProgressTimer !== 'undefined' && testProgressTimer) {
      clearTimeout(testProgressTimer);
      testProgressTimer = null;
    }
    currentTestPaused = false;
    const progressEl = typeof document !== 'undefined' ? document.getElementById('testProgress') : null;
    if (progressEl) progressEl.style.display = 'none';
    loadNodes();
    toast('正在终止批量测速...');
  } catch (e) {
    toast(e.message || '操作失败', 'err');
  }
}
async function dedupNodes() {
  try {
    const res = await API.nodes.dedup();
    await loadNodes();
    toast('去重完成，移除 ' + (res.removed_count || 0) + ' 个');
  } catch (e) {
    toast('去重失败: ' + e.message, 'err');
  }
}
function deleteDisabledNodes() {
  showConfirm({
    title: '删除禁用节点',
    message: '确定删除所有已禁用的出口节点吗？加防删锁的节点会自动保留。',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    try {
      await API.nodes.deleteDisabled();
      await loadNodes();
      toast('禁用节点清理完成', 'ok');
    } catch (e) {
      toast('清理失败: ' + e.message, 'err');
    }
  });
}
async function sortNodesByLatencyToggle() {
  const desc = window.nodeSortDesc;
  await API.nodes.sort(desc);
  window.nodeSortDesc = !desc;
  localStorage.setItem('gpp_node_sort_desc', window.nodeSortDesc ? '1' : '0');
  updateSortBtnLabel();
  await loadNodes();
  toast(desc ? '已按延迟降序重排节点' : '已按延迟升序重排节点');
}
async function exportNodes() {
  try {
    const d = await API.nodes.list();
    const nodes = d.nodes || [];
    if (nodes.length === 0) {
      toast('没有可导出的节点');
      return;
    }
    const text = nodes.map(n => n.raw_uri).join('\n');
    const blob = new Blob([text], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'nodes.txt';
    a.click();
    URL.revokeObjectURL(url);
    toast('已导出 ' + nodes.length + ' 个节点');
  } catch (e) {
    toast('导出失败: ' + e.message, 'err');
  }
}
async function testSingleNode(uri) {
  toast('正在测试节点...');
  try {
    const result = await API.nodes.test(uri, { auto_disable: true });
    const msg = result.ok
      ? '测试通过 · 下载 ' + Number(result.download_mbps).toFixed(2) + ' MB/s'
      : (result.skipped ? '跳过测速 ' : '测试失败 ') + (result.error || '');
    toast(msg, result.ok ? 'ok' : (result.skipped ? undefined : 'err'));
    await loadNodes();
  } catch (e) {
    toast('测试出错: ' + e.message, 'err');
  }
}
// applyLocalNodeUpdate / refreshNodesView 就地更新单行节点状态并重绘表格。
function refreshNodesView() {
  renderNodesTable(window.lastNodesList || [], window.lastHealthMap || {});
}
function applyLocalNodeUpdate(uri, mutate) {
  (window.lastNodesList || []).forEach(function (n) {
    if (n.raw_uri === uri) mutate(n);
  });
  refreshNodesView();
}

// setLocalDisabledByHealth 同步更新健康映射中的自动禁用标记。
function setLocalDisabledByHealth(uri, flag) {
  if (!window.lastHealthMap) window.lastHealthMap = {};
  if (!window.lastHealthMap[uri]) window.lastHealthMap[uri] = {};
  window.lastHealthMap[uri].disabled_by_health = !!flag;
}

async function enableNode(uri) {
  try {
    await API.nodes.enable(uri);
    setLocalDisabledByHealth(uri, false);
    applyLocalNodeUpdate(uri, function (n) { n.disabled = false; });
    toast('已启用该节点', 'ok');
  } catch (e) { toast('启用失败: ' + e.message, 'err'); }
}
// disableNode 禁用单个节点（防删锁节点不显示禁用按钮）。
function disableNode(uri) {
  showConfirm({
    title: '禁用节点',
    message: '确定禁用该节点吗？禁用后立即退出调度（可随时手动启用恢复）。',
    confirmText: '确认禁用',
    danger: true,
  }, async () => {
    try {
      await API.nodes.batchDisable([uri]);
      setLocalDisabledByHealth(uri, false);
      applyLocalNodeUpdate(uri, function (n) { n.disabled = true; });
      toast('已禁用该节点', 'ok');
    } catch (e) { toast('禁用失败: ' + e.message, 'err'); }
  });
}
function delNode(uri) {
  showConfirm({
    title: '删除节点',
    message: '确定永久删除该出口代理节点吗？此操作不可恢复。',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    try {
      await API.nodes.delete(uri);
      if (typeof window !== 'undefined' && window.selectedNodeURIs) window.selectedNodeURIs.delete(uri);
      await loadNodes();
      toast('已删除节点', 'ok');
    } catch (e) { toast('删除失败: ' + e.message, 'err'); }
  });
}
// lockNode 为单个节点添加/解除防删锁：上锁后不会被删除、去重移除或自动/批量禁用。
async function lockNode(uri, locked) {
  try {
    await API.nodes.lock([uri], locked);
    applyLocalNodeUpdate(uri, function (n) { n.locked = locked; });
    toast(locked ? '已添加防删锁' : '已解除防删锁');
  } catch (e) { toast('操作失败: ' + e.message, 'err'); }
}
// lockHealthyNodes 为未禁用、测速通过且有成功请求记录的节点添加防删锁。
async function lockHealthyNodes() {
  try {
    const res = await API.nodes.lockHealthy();
    await loadNodes();
    toast('已为 ' + (res.count || 0) + ' 个节点添加防删锁');
  } catch (e) { toast('操作失败: ' + e.message, 'err'); }
}
// unlockAllNodes 解除全部出口节点的防删锁。
function unlockAllNodes() {
  showConfirm({
    title: '解除全部防删锁',
    message: '确定解除全部出口节点的防删锁吗？解除后这些节点可被删除或禁用。',
    confirmText: '确认解除',
    danger: true,
  }, async () => {
    try {
      const res = await API.nodes.unlockAll();
      await loadNodes();
      toast('已解除 ' + (res.count || 0) + ' 个节点的防删锁', 'ok');
    } catch (e) { toast('操作失败: ' + e.message, 'err'); }
  });
}
async function lockProxyNode(uri, locked) {
  try {
    await API.proxyNodes.lock([uri], locked);
    await loadNodes();
    toast(locked ? '已添加防删锁' : '已解除防删锁', 'ok');
  } catch (e) { toast('操作失败: ' + e.message, 'err'); }
}
// unlockAllProxyNodes 解除全部前置节点的防删锁。
function unlockAllProxyNodes() {
  showConfirm({
    title: '解除前置节点防删锁',
    message: '确定解除全部前置代理节点的防删锁吗？解除后这些节点可被删除或禁用。',
    confirmText: '确认解除',
    danger: true,
  }, async () => {
    try {
      const res = await API.proxyNodes.unlockAll();
      await loadNodes();
      toast('已解除 ' + (res.count || 0) + ' 个前置节点的防删锁', 'ok');
    } catch (e) { toast('操作失败: ' + e.message, 'err'); }
  });
}
function batchEnableSelectedNodes() {
  const uris = getSelectedNodeURIs();
  if (!uris.length) return toast('请先勾选需要批量操作的节点');
  showConfirm({
    title: '批量启用节点',
    message: '确定批量启用选中的 ' + uris.length + ' 个节点吗？',
    confirmText: '确认启用',
    danger: false,
  }, async () => {
    toast('批量启用中...');
    try {
      await API.nodes.batchEnable(uris);
      window.selectedNodeURIs.clear();
      await loadNodes();
      toast('已成功启用 ' + uris.length + ' 个节点', 'ok');
    } catch (e) { toast('操作失败: ' + e.message, 'err'); }
  });
}
function batchDisableSelectedNodes() {
  const uris = getSelectedNodeURIs();
  if (!uris.length) return toast('请先勾选需要批量操作的节点');
  const lockedSkipped = (window.lastNodesList || []).filter(function (n) {
    return n.locked && window.selectedNodeURIs.has(n.raw_uri);
  }).length;
  const skipHint = lockedSkipped > 0 ? '\n其中 ' + lockedSkipped + ' 个已加防删锁，将被跳过。' : '';
  showConfirm({
    title: '批量禁用节点',
    message: '确定批量禁用选中的 ' + uris.length + ' 个节点吗？禁用后立即退出调度，可随时手动启用。' + skipHint,
    confirmText: '确认禁用',
    danger: true,
  }, async () => {
    toast('批量禁用中...');
    try {
      await API.nodes.batchDisable(uris);
      window.selectedNodeURIs.clear();
      await loadNodes();
      toast('已成功禁用 ' + uris.length + ' 个节点', 'ok');
    } catch (e) { toast('操作失败: ' + e.message, 'err'); }
  });
}
function batchDeleteSelectedNodes() {
  const uris = getSelectedNodeURIs();
  if (!uris.length) return toast('请先勾选需要批量操作的节点');
  showConfirm({
    title: '批量删除节点',
    message: '确定要永久删除选中的 ' + uris.length + ' 个节点吗？加防删锁的节点将被保留，其余节点删除后不可恢复。',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    toast('批量删除中...');
    try {
      await API.nodes.batchDelete(uris);
      window.selectedNodeURIs.clear();
      await loadNodes();
      toast('已成功删除 ' + uris.length + ' 个节点', 'ok');
    } catch (e) { toast('操作失败: ' + e.message, 'err'); }
  });
}
function importFileNodes(replace) {
  const fileInput = document.getElementById('nodeImportFile');
  if (!fileInput || !fileInput.files.length) return toast('请先选择一个节点配置文件');
  const file = fileInput.files[0];
  const runImport = () => {
    const reader = new FileReader();
    toast('正在读取配置文件并解析...');
    reader.onload = async function (e) {
      const text = e.target.result;
      try {
        const res = await API.nodes.import(text, replace);
        await loadNodes();
        fileInput.value = '';
        toast(replace ? '替换成功，导入了 ' + res.count + ' 个节点' : '导入成功，追加了 ' + res.count + ' 个节点', 'ok');
      } catch (err) {
        toast('文件导入解析失败: ' + err.message, 'err');
      }
    };
    reader.readAsText(file);
  };
  if (replace) {
    showConfirm({
      title: '清空并替换节点池',
      message: '确定用所选文件清空并替换当前出口节点池吗？未加防删锁的现有节点将被移除。',
      confirmText: '确认替换',
      danger: true,
    }, runImport);
    return;
  }
  runImport();
}
// ─── 前置代理池 ───
function batchImportSelectedToProxyPool() {
  const uris = getSelectedNodeURIs();
  if (!uris.length) return toast('请先勾选需要导入前置代理池的节点');
  showConfirm({
    title: '转入前置代理池',
    message: '确定把选中的 ' + uris.length + ' 个节点导入前置代理池吗？',
    confirmText: '确认导入',
    danger: false,
  }, async () => {
    toast('批量导入前置代理池中...');
    try {
      const res = await API.proxyNodes.importBatch(uris);
      window.selectedNodeURIs.clear();
      await loadNodes();
      toast('已导入前置代理 ' + (res.imported || 0) + ' 个，跳过 ' + (res.skipped || 0) + ' 个', 'ok');
    } catch (e) {
      toast('批量导入失败: ' + e.message, 'err');
    }
  });
}
async function importProxyNode() {
  const uri = $('#globalProxy').value.trim();
  if (!uri) return toast('请先输入代理 URI');
  try {
    await API.proxyNodes.import(uri);
    $('#globalProxy').value = '';
    await loadNodes();
    toast('已导入前置代理并加入轮询池', 'ok');
  } catch (e) {
    toast('导入失败: ' + e.message, 'err');
  }
}
async function testProxyNode(uri) {
  toast('正在测试前置代理...');
  try {
    const res = await API.proxyNodes.test(uri);
    const msg = res.ok
      ? '测试通过 ' + Math.round(res.elapsed_ms) + 'ms'
      : '测试失败 ' + (res.error || '');
    toast(msg, res.ok ? 'ok' : 'err');
    await loadNodes();
  } catch (e) {
    toast('测试出错: ' + e.message, 'err');
  }
}
async function testAllProxyNodes() {
  if (proxyBatchTesting) return toast('前置代理批量测试正在进行中');
  const nodes = (typeof window !== 'undefined' && window.lastProxyNodes) ? window.lastProxyNodes.slice() : [];
  if (!nodes.length) return toast('前置代理池为空，无可测试节点');
  const token = ++proxyBatchTestToken;
  proxyBatchTesting = true;
  const btn = typeof document !== 'undefined' ? document.getElementById('btnTestAllProxyNodes') : null;
  if (btn) {
    btn.disabled = true;
    btn.textContent = '测试中...';
  }
  toast('开始批量测试 ' + nodes.length + ' 个前置代理...');
  let passCount = 0;
  let doneCount = 0;
  const batchSize = 5;
  try {
    for (let i = 0; i < nodes.length; i += batchSize) {
      if (token !== proxyBatchTestToken) return;
      const chunk = nodes.slice(i, i + batchSize);
      await Promise.all(chunk.map(async (n) => {
        if (token !== proxyBatchTestToken) return;
        try {
          const res = await API.proxyNodes.test(n.raw_uri);
          if (token === proxyBatchTestToken && res && res.ok) passCount++;
        } catch (e) {}
        if (token === proxyBatchTestToken) doneCount++;
      }));
      if (token !== proxyBatchTestToken) return;
      toast('前置代理测试中: ' + doneCount + '/' + nodes.length + '...');
    }
    if (token !== proxyBatchTestToken) return;
    await loadNodes();
    if (token !== proxyBatchTestToken) return;
    toast('前置代理测试完成: ' + passCount + '/' + nodes.length + ' 通过', 'ok');
  } finally {
    if (token === proxyBatchTestToken) {
      proxyBatchTesting = false;
      if (btn) {
        btn.disabled = false;
        btn.textContent = '批量测试';
      }
    }
  }
}
async function toggleProxyNode(uri, disabled) {
  try {
    await API.proxyNodes.toggle([uri], disabled);
    await loadNodes();
    toast(disabled ? '已禁用该前置代理' : '已启用该前置代理', 'ok');
  } catch (e) {
    toast('操作失败: ' + e.message, 'err');
  }
}
function deleteProxyNode(uri) {
  showConfirm({
    title: '删除前置代理节点',
    message: '确定永久删除该前置代理节点吗？此操作不可恢复。',
    confirmText: '确认删除',
    danger: true,
  }, async () => {
    try {
      await API.proxyNodes.batchDelete([uri]);
      await loadNodes();
      toast('已删除前置代理节点', 'ok');
    } catch (e) {
      toast('删除失败: ' + e.message, 'err');
    }
  });
}
function deleteDisabledProxyNodes() {
  showConfirm({
    title: '清空禁用前置代理',
    message: '确定清空所有已禁用的前置代理节点吗？加防删锁的节点会自动保留。',
    confirmText: '确认清空',
    danger: true,
  }, async () => {
    try {
      const res = await API.proxyNodes.deleteDisabled();
      await loadNodes();
      toast('已清空 ' + (res.deleted_count || 0) + ' 个禁用节点', 'ok');
    } catch (e) {
      toast('清理失败: ' + e.message, 'err');
    }
  });
}
async function dedupProxyNodes() {
  try {
    const res = await API.proxyNodes.dedup();
    await loadNodes();
    toast('去重完成，移除 ' + (res.removed_count || 0) + ' 个', 'ok');
  } catch (e) {
    toast('去重失败: ' + e.message, 'err');
  }
}
