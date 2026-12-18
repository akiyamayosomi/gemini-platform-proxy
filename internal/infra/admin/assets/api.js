const API = {
  async raw(path, opts) {
    const init = Object.assign({}, opts || {});
    const isFormData = typeof FormData !== 'undefined' && init.body instanceof FormData;
    const baseHeaders = isFormData ? {} : { 'Content-Type': 'application/json' };
    init.headers = Object.assign(baseHeaders, init.headers || {});
    const r = await fetch(path, init);
    if (r.status === 401 && path !== '/api/admin/login' && path !== '/api/admin/password') {
      if (typeof showLogin === 'function') showLogin();
      throw new Error('登录会话已过期，请重新登录');
    }
    const ct = r.headers.get('content-type') || '';
    const body = ct.includes('json') ? await r.json() : await r.text();
    if (!r.ok) {
      const errMsg = (body && body.error && (body.error.message || body.error)) || (typeof body === 'string' && body) || ('HTTP ' + r.status);
      throw new Error(errMsg);
    }
    return body;
  },
  checkAuth() { return this.raw('/api/admin/check-auth'); },
  login(password) { return this.raw('/api/admin/login', { method: 'POST', body: JSON.stringify({ password }) }); },
  logout() { return this.raw('/api/admin/logout', { method: 'POST' }); },
  changePassword(oldPw, newPw) { return this.raw('/api/admin/password', { method: 'POST', body: JSON.stringify({ old_password: oldPw, new_password: newPw }) }); },
  settings: {
    get() { return API.raw('/api/admin/settings'); },
    put(v) { return API.raw('/api/admin/settings', { method: 'PUT', body: JSON.stringify({ settings: v }) }); },
  },
  publicService: {
    rotateKey() { return API.raw('/api/admin/public-service/rotate-key', { method: 'POST', body: '{}' }); },
  },
  express: {
    getSettings() { return API.raw('/api/admin/express/settings'); },
    putSettings(v) { return API.raw('/api/admin/express/settings', { method: 'PUT', body: JSON.stringify(v) }); },
    status(signal) { return API.raw('/api/admin/express/status', { signal }); },
    getAccounts() { return API.raw('/api/admin/express/race-accounts'); },
    putAccounts(payload) { return API.raw('/api/admin/express/race-accounts', { method: 'PUT', body: JSON.stringify(payload) }); },
  },
  exchange: {
    refresh() { return API.raw('/api/admin/exchange-rate/refresh', { method: 'POST' }); },
  },
  fingerprint: {
    get() { return API.raw('/api/admin/fingerprint'); },
    verify() { return API.raw('/api/admin/fingerprint/verify', { method: 'POST', body: '{}' }); },
  },
  stats: {
    live(qs, signal) { return API.raw('/api/admin/stats/live' + (qs ? '?' + qs : ''), { signal }); },
    resetRun() { return API.raw('/api/admin/stats/run/reset', { method: 'POST' }); },
    get(days) {
      const qs = (days !== undefined && days !== null && days !== '') ? ('?days=' + encodeURIComponent(days)) : '';
      return API.raw('/api/admin/stats' + qs);
    },
    history(qs) { return API.raw('/api/admin/stats/history' + (qs ? '?' + qs : '')); },
    reset() { return API.raw('/api/admin/stats/reset', { method: 'POST' }); },
    stopRequest(reqId) { return API.raw('/api/admin/requests/stop', { method: 'POST', body: JSON.stringify({ req_id: reqId }) }); },
    records(qs, signal) { return API.raw('/api/admin/stats/records' + (qs ? '?' + qs : ''), { signal }); },
    nodes(days) { return API.raw('/api/admin/stats/nodes?days=' + (days || 0)); },
  },
  httpLog: {
    list(qs) { return API.raw('/api/admin/http-log' + (qs ? '?' + qs : '')); },
    detail(id) { return API.raw('/api/admin/http-log/detail?id=' + encodeURIComponent(id)); },
    reset() { return API.raw('/api/admin/http-log/reset', { method: 'POST' }); },
    exportUrl(qs) { return '/api/admin/http-log/export' + (qs ? '?' + qs : ''); },
    importData(items) { return API.raw('/api/admin/http-log/import', { method: 'POST', body: JSON.stringify({ items }) }); },
  },
  logs: {
    get(signal) { return API.raw('/api/admin/log', { signal }); },
    reset() { return API.raw('/api/admin/log/reset', { method: 'POST' }); },
  },
  appearance: {
    listBgs() { return API.raw('/api/admin/list-bgs'); },
    uploadBg(formData) { return API.raw('/api/admin/upload-bg', { method: 'POST', body: formData }); },
    deleteBg(filename) { return API.raw('/api/admin/delete-bg', { method: 'POST', body: JSON.stringify({ filename }) }); },
  },
  keys: {
    list() { return API.raw('/api/admin/keys'); },
    add(n, k, desc) { return API.raw('/api/admin/keys', { method: 'POST', body: JSON.stringify({ name: n, key: k, description: desc }) }); },
    del(n) { return API.raw('/api/admin/keys/' + encodeURIComponent(n), { method: 'DELETE' }); },
  },
  models: {
    get() { return API.raw('/api/admin/models'); },
    put(models, alias_map, specs, variant_switches) {
      const payload = { models, alias_map };
      if (specs !== undefined) payload.specs = specs;
      if (variant_switches !== undefined) payload.variant_switches = variant_switches;
      return API.raw('/api/admin/models', { method: 'PUT', body: JSON.stringify(payload) });
    },
  },
  nodes: {
    list() { return API.raw('/api/admin/nodes'); },
    stats(days) { return API.raw('/api/admin/nodes/stats?current=1&days=' + (days || 0)); },
    delete(uri) { return API.raw('/api/admin/nodes', { method: 'DELETE', body: JSON.stringify({ raw_uri: uri }) }); },
    test(uri, opts) { return API.raw('/api/admin/nodes/test', { method: 'POST', body: JSON.stringify(Object.assign({ raw_uri: uri, auto_disable: true, timeout_seconds: 25 }, opts || {})) }); },
    enable(uri) { return API.raw('/api/admin/nodes/enable', { method: 'POST', body: JSON.stringify({ raw_uri: uri }) }); },
    testAll() { return API.raw('/api/admin/nodes/test-all', { method: 'POST' }); },
    testProgress(signal) { return API.raw('/api/admin/nodes/test-progress', { method: 'GET', signal }); },
    testPause() { return API.raw('/api/admin/nodes/test-pause', { method: 'POST' }); },
    testResume() { return API.raw('/api/admin/nodes/test-resume', { method: 'POST' }); },
    testTerminate() { return API.raw('/api/admin/nodes/test-terminate', { method: 'POST' }); },
    dedup() { return API.raw('/api/admin/nodes/deduplicate', { method: 'POST' }); },
    deleteDisabled() { return API.raw('/api/admin/nodes/disabled', { method: 'DELETE' }); },
    import(text, replace) { return API.raw('/api/admin/nodes/import', { method: 'POST', body: JSON.stringify({ text, replace }) }); },
    batchEnable(uris) { return API.raw('/api/admin/nodes/batch-enable', { method: 'POST', body: JSON.stringify({ uris }) }); },
    batchDisable(uris) { return API.raw('/api/admin/nodes/batch-disable', { method: 'POST', body: JSON.stringify({ uris }) }); },
    batchDelete(uris) { return API.raw('/api/admin/nodes/batch-delete', { method: 'POST', body: JSON.stringify({ uris }) }); },
    sort(desc) { return API.raw('/api/admin/nodes/sort', { method: 'POST', body: JSON.stringify({ desc: !!desc }) }); },
    lock(uris, locked) { return API.raw('/api/admin/nodes/lock', { method: 'POST', body: JSON.stringify({ uris, locked: !!locked }) }); },
    lockHealthy() { return API.raw('/api/admin/nodes/lock-healthy', { method: 'POST' }); },
    unlockAll() { return API.raw('/api/admin/nodes/unlock-all', { method: 'POST' }); },
  },
  subscriptions: {
    list() { return API.raw('/api/admin/subscriptions', { method: 'GET' }); },
    save(source) { return API.raw('/api/admin/subscriptions', { method: source.id ? 'PUT' : 'POST', body: JSON.stringify(source) }); },
    remove(id) { return API.raw('/api/admin/subscriptions', { method: 'DELETE', body: JSON.stringify({ id }) }); },
    run(ids = []) { return API.raw('/api/admin/subscriptions/run', { method: 'POST', body: JSON.stringify({ ids }) }); },
    resetFailures() { return API.raw('/api/admin/subscriptions/reset-failures', { method: 'POST', body: '{}' }); },
  },
  proxyNodes: {
    list() { return API.raw('/api/admin/proxy-nodes', { method: 'GET' }); },
    import(uri) { return API.raw('/api/admin/proxy-nodes/import', { method: 'POST', body: JSON.stringify({ raw_uri: uri }) }); },
    importBatch(uris) { return API.raw('/api/admin/proxy-nodes/import-batch', { method: 'POST', body: JSON.stringify({ uris }) }); },
    toggle(uris, disabled) { return API.raw('/api/admin/proxy-nodes/toggle', { method: 'POST', body: JSON.stringify({ uris, disabled: !!disabled }) }); },
    batchDelete(uris) { return API.raw('/api/admin/proxy-nodes/batch-delete', { method: 'POST', body: JSON.stringify({ uris }) }); },
    deleteDisabled() { return API.raw('/api/admin/proxy-nodes/delete-disabled', { method: 'POST' }); },
    dedup() { return API.raw('/api/admin/proxy-nodes/dedup', { method: 'POST' }); },
    test(uri, opts) { return API.raw('/api/admin/proxy-nodes/test', { method: 'POST', body: JSON.stringify(Object.assign({ raw_uri: uri, timeout_seconds: 25 }, opts || {})) }); },
    lock(uris, locked) { return API.raw('/api/admin/proxy-nodes/lock', { method: 'POST', body: JSON.stringify({ uris, locked: !!locked }) }); },
    unlockAll() { return API.raw('/api/admin/proxy-nodes/unlock-all', { method: 'POST' }); },
  },
};
