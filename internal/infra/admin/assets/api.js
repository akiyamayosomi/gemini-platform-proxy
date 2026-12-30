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
  discordAuth: {
    users(qs, signal) { return API.raw('/api/admin/discord-auth/users' + (qs ? '?' + qs : ''), { signal }); },
    revokeUser(discord_user_id) { return API.raw('/api/admin/discord-auth/users/revoke', { method: 'POST', body: JSON.stringify({ discord_user_id }) }); },
    banUser(discord_user_id, banned, note) {
      const payload = { discord_user_id, banned: !!banned };
      if (note !== undefined) payload.note = note;
      return API.raw('/api/admin/discord-auth/users/ban', { method: 'POST', body: JSON.stringify(payload) });
    },
    setNote(discord_user_id, note) { return API.raw('/api/admin/discord-auth/users/note', { method: 'POST', body: JSON.stringify({ discord_user_id, note }) }); },
    resetProjects(discord_user_id) { return API.raw('/api/admin/discord-auth/users/reset-projects', { method: 'POST', body: JSON.stringify({ discord_user_id }) }); },
    refreshUser(discord_user_id) { return API.raw('/api/admin/discord-auth/users/refresh', { method: 'POST', body: JSON.stringify({ discord_user_id }) }); },
    async refreshAll(onEvent, signal, intervalMs) {
      const payload = {};
      if (intervalMs !== undefined && intervalMs !== null && intervalMs !== '') {
        const ms = Number(intervalMs);
        if (Number.isFinite(ms) && ms > 0) payload.interval_ms = Math.round(ms);
      }
      const r = await fetch('/api/admin/discord-auth/users/refresh-all', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
        signal,
      });
      if (r.status === 401) {
        if (typeof showLogin === 'function') showLogin();
        throw new Error('登录会话已过期，请重新登录');
      }
      if (!r.ok) {
        const ct = (r.headers && typeof r.headers.get === 'function' ? r.headers.get('content-type') : '') || '';
        const body = ct.includes('json') ? await r.json() : await r.text();
        const errMsg = (body && body.error && (body.error.message || body.error)) || (typeof body === 'string' && body) || ('HTTP ' + r.status);
        throw new Error(errMsg);
      }
      let donePayload = null;
      const emitLine = (line) => {
        const trimmed = String(line || '').trim();
        if (!trimmed) return;
        let obj;
        try {
          obj = JSON.parse(trimmed);
        } catch (_) {
          return;
        }
        if (obj && obj.type === 'done') donePayload = obj;
        if (typeof onEvent === 'function') onEvent(obj);
      };
      if (r.body && typeof r.body.getReader === 'function') {
        const reader = r.body.getReader();
        const decoder = typeof TextDecoder === 'function' ? new TextDecoder('utf-8') : null;
        let buf = '';
        while (true) {
          const { value, done } = await reader.read();
          if (done) break;
          if (typeof value === 'string') {
            buf += value;
          } else if (value) {
            buf += decoder ? decoder.decode(value, { stream: true }) : String(value);
          }
          const lines = buf.split('\n');
          buf = lines.pop() || '';
          for (const line of lines) emitLine(line);
        }
        if (decoder) buf += decoder.decode();
        if (buf.trim()) emitLine(buf);
      } else if (typeof r.text === 'function') {
        const text = await r.text();
        for (const line of String(text || '').split('\n')) emitLine(line);
      }
      return donePayload;
    },
    revokeAll() { return API.raw('/api/admin/discord-auth/revoke-all', { method: 'POST', body: '{}' }); },
    applyPassTTL(pass_ttl_days) { return API.raw('/api/admin/discord-auth/apply-pass-ttl', { method: 'POST', body: JSON.stringify({ pass_ttl_days }) }); },
    events(limit = 50, signal) { return API.raw('/api/admin/discord-auth/events?limit=' + encodeURIComponent(limit), { signal }); },
    check() { return API.raw('/api/admin/discord-auth/check', { method: 'POST', body: '{}' }); },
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
  records: {
    trace(q, optsOrSignal, maybeSignal) {
      const parts = [];
      const pushParam = (k, v) => {
        parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)));
      };
      const applyOpts = (o) => {
        if (o.mode) pushParam('mode', String(o.mode).trim());
        if (o.range && o.range !== 'custom') pushParam('range', String(o.range).trim());
        if (o.from_ts !== undefined && o.from_ts !== null && o.from_ts !== '' && Number(o.from_ts) > 0) {
          pushParam('from_ts', Math.floor(Number(o.from_ts)));
        }
        if (o.to_ts !== undefined && o.to_ts !== null && o.to_ts !== '' && Number(o.to_ts) > 0) {
          pushParam('to_ts', Math.floor(Number(o.to_ts)));
        }
        if (o.outcome) pushParam('outcome', String(o.outcome).trim());
        if (o.only_failed !== undefined && o.only_failed !== null && o.only_failed !== '') {
          if (o.only_failed === true || o.only_failed === 1 || o.only_failed === '1') pushParam('only_failed', '1');
          else if (o.only_failed === false || o.only_failed === 0 || o.only_failed === '0') pushParam('only_failed', '0');
        }
        if (o.status_code !== undefined && o.status_code !== null && String(o.status_code).trim() !== '') {
          pushParam('status_code', String(o.status_code).trim());
        }
        if (o.model !== undefined && o.model !== null && String(o.model).trim() !== '') {
          pushParam('model', String(o.model).trim());
        }
        if (o.error_q !== undefined && o.error_q !== null && String(o.error_q).trim() !== '') {
          pushParam('error_q', String(o.error_q).trim());
        }
        if (o.include_noise !== undefined && o.include_noise !== null && o.include_noise !== '') {
          if (o.include_noise === true || o.include_noise === 1 || o.include_noise === '1') pushParam('include_noise', '1');
          else if (o.include_noise === false || o.include_noise === 0 || o.include_noise === '0') pushParam('include_noise', '0');
        }
        if (o.limit !== undefined && o.limit !== null && o.limit !== '') pushParam('limit', o.limit);
        if (o.offset !== undefined && o.offset !== null && o.offset !== '') pushParam('offset', o.offset);
      };
      const isTraceOpts = (val) => !!(val && typeof val === 'object' && (
        'mode' in val ||
        'range' in val ||
        'from_ts' in val ||
        'to_ts' in val ||
        'outcome' in val ||
        'only_failed' in val ||
        'status_code' in val ||
        'model' in val ||
        'error_q' in val ||
        'include_noise' in val ||
        'limit' in val ||
        'offset' in val ||
        'signal' in val
      ));
      let signal = maybeSignal;
      if (q && typeof q === 'object') {
        const cleanQ = String(q.q ?? '').trim();
        if (cleanQ || !Object.keys(q).some(k => k !== 'q' && k !== 'signal')) {
          pushParam('q', cleanQ);
        }
        applyOpts(q);
        if (!signal) signal = q.signal || optsOrSignal;
      } else {
        const cleanQ = String(q ?? '').trim();
        if (isTraceOpts(optsOrSignal)) {
          if (cleanQ) pushParam('q', cleanQ);
          applyOpts(optsOrSignal);
          if (!signal) signal = optsOrSignal.signal;
        } else {
          pushParam('q', cleanQ);
          if (!signal) signal = optsOrSignal;
        }
      }
      const url = '/api/admin/records/trace' + (parts.length ? '?' + parts.join('&') : '');
      return signal ? API.raw(url, { signal }) : API.raw(url);
    },
  },
  gatewayBlocks: {
    list(paramsOrQs, signal) {
      let qs = '';
      if (typeof paramsOrQs === 'string') {
        qs = paramsOrQs.replace(/^\?/, '');
      } else if (paramsOrQs && typeof paramsOrQs === 'object') {
        const parts = [];
        const pushParam = (k, v) => {
          parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)));
        };
        if (paramsOrQs.category) pushParam('category', String(paramsOrQs.category).trim());
        if (paramsOrQs.include_noise !== undefined && paramsOrQs.include_noise !== null) {
          pushParam('include_noise', paramsOrQs.include_noise ? '1' : '0');
        }
        if (paramsOrQs.ip) pushParam('ip', String(paramsOrQs.ip).trim());
        if (paramsOrQs.q) pushParam('q', String(paramsOrQs.q).trim());
        if (paramsOrQs.limit !== undefined && paramsOrQs.limit !== null && paramsOrQs.limit !== '') {
          pushParam('limit', paramsOrQs.limit);
        }
        if (paramsOrQs.offset !== undefined && paramsOrQs.offset !== null && paramsOrQs.offset !== '') {
          pushParam('offset', paramsOrQs.offset);
        }
        qs = parts.join('&');
      }
      const url = '/api/admin/gateway-blocks' + (qs ? '?' + qs : '');
      return signal ? API.raw(url, { signal }) : API.raw(url);
    },
    clear(category) {
      const cleanCat = String(category ?? '').trim();
      const qs = cleanCat ? ('?category=' + encodeURIComponent(cleanCat)) : '';
      return API.raw('/api/admin/gateway-blocks' + qs, { method: 'DELETE' });
    },
  },
  ipBlacklist: {
    list(qs, signal) {
      const url = '/api/admin/ip-blacklist' + (qs ? '?' + qs : '');
      return signal ? API.raw(url, { signal }) : API.raw(url);
    },
    add(payload) {
      return API.raw('/api/admin/ip-blacklist', {
        method: 'POST',
        body: JSON.stringify(payload || {}),
      });
    },
    remove(target) {
      const cleanTarget = String(target ?? '').trim();
      return API.raw('/api/admin/ip-blacklist?target=' + encodeURIComponent(cleanTarget), {
        method: 'DELETE',
        body: JSON.stringify({ target: cleanTarget }),
      });
    },
  },
  httpLog: {
    list(qs) { return API.raw('/api/admin/http-log' + (qs ? '?' + qs : '')); },
    detail(id) { return API.raw('/api/admin/http-log/detail?id=' + encodeURIComponent(id)); },
    reset() { return API.raw('/api/admin/http-log/reset', { method: 'POST' }); },
    exportUrl(qs) { return '/api/admin/http-log/export' + (qs ? '?' + qs : ''); },
    importData(items) { return API.raw('/api/admin/http-log/import', { method: 'POST', body: JSON.stringify({ items }) }); },
    pruneOversizedDiagnostics(maxKB) {
      return API.httpLogs.pruneOversizedDiagnostics(maxKB);
    },
  },
  httpLogs: {
    pruneOversizedDiagnostics(maxKB) {
      const payload = {};
      if (maxKB !== undefined && maxKB !== null && maxKB !== '') {
        const n = Number(maxKB);
        if (Number.isFinite(n)) payload.max_kb = Math.trunc(n);
      }
      return API.raw('/api/admin/http-logs/prune-oversized-diagnostics', {
        method: 'POST',
        body: JSON.stringify(payload),
      });
    },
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
