const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { webcrypto } = require('node:crypto');

const filename = path.join(__dirname, '../internal/infra/admin/assets/credential-builder.js');
const builder = require(filename);

async function makeServerKeyPair() {
  const keyPair = await webcrypto.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits'],
  );
  const rawPub = new Uint8Array(await webcrypto.subtle.exportKey('raw', keyPair.publicKey));
  assert.equal(rawPub.length, 65);
  assert.equal(rawPub[0], 0x04);
  const publicKeyStr = 'vpub1.' + Buffer.from(rawPub).toString('base64url');
  return { keyPair, rawPub, publicKeyStr };
}

async function unsealBundle(serverKeyPair, serverPubBytes, token) {
  assert.ok(token.startsWith('vxe1.'), 'sealed bundle must start with vxe1.');
  const b64 = token.slice(5);
  assert.match(b64, /^[A-Za-z0-9_-]+$/, 'base64url payload must be unpadded');
  const packet = new Uint8Array(Buffer.from(b64, 'base64url'));
  assert.ok(packet.length > 65 + 12 + 16, 'packet must contain ephemeral pubkey + 12B IV + GCM tag');

  const ephPubBytes = packet.subarray(0, 65);
  const iv = packet.subarray(65, 77);
  const ciphertextWithTag = packet.subarray(77);
  assert.equal(ephPubBytes[0], 0x04);

  const ephPubKey = await webcrypto.subtle.importKey(
    'raw',
    ephPubBytes,
    { name: 'ECDH', namedCurve: 'P-256' },
    false,
    [],
  );
  const sharedBits = await webcrypto.subtle.deriveBits(
    { name: 'ECDH', public: ephPubKey },
    serverKeyPair.privateKey,
    256,
  );

  const salt = new Uint8Array(130);
  salt.set(ephPubBytes, 0);
  salt.set(serverPubBytes, 65);
  const info = new TextEncoder().encode('gemini-platform-proxy-vxe1');
  const aad = new TextEncoder().encode('vxe1');

  const hkdfKey = await webcrypto.subtle.importKey('raw', sharedBits, 'HKDF', false, ['deriveKey']);
  const aesKey = await webcrypto.subtle.deriveKey(
    { name: 'HKDF', hash: 'SHA-256', salt, info },
    hkdfKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['decrypt'],
  );

  const plainBuf = await webcrypto.subtle.decrypt(
    { name: 'AES-GCM', iv, additionalData: aad, tagLength: 128 },
    aesKey,
    ciphertextWithTag,
  );
  return JSON.parse(new TextDecoder().decode(plainBuf));
}

let sharedServerKeysPromise = null;
function getTestServerKeys() {
  if (!sharedServerKeysPromise) sharedServerKeysPromise = makeServerKeyPair();
  return sharedServerKeysPromise;
}

const sample = (pubKey) => ({
  version: 1,
  server: 'https://example.test:54088',
  mode: 'yes',
  format: 'gemini',
  priority: 'yes',
  public_key: pubKey,
  accounts: [
    { project_id: 'project-a', key: 'google-secret-key-alpha-999' },
    { project_id: 'project-b', key: 'google-secret-key-beta-888' },
  ],
});

function storage() {
  const values = new Map();
  return {
    getItem: k => values.get(k) ?? null,
    setItem: (k, v) => values.set(k, String(v)),
    removeItem: k => values.delete(k),
  };
}

function mount(saved, request = () => { throw Error('must not transmit credentials'); }, opts = {}) {
  const alerts = [];
  const downloads = [];
  const local = storage();
  if (saved) {
    if (opts.rawDraft) {
      local.setItem(builder.PREF_KEY, 'true');
      local.setItem(builder.STORAGE_KEY, JSON.stringify(saved));
    } else {
      builder.saveDraft(local, saved, true);
    }
  }
  class Element {
    constructor() {
      this.value = '';
      this.checked = true;
      this.disabled = false;
      this.hidden = false;
      this.textContent = '';
      this.innerHTML = '';
      this.className = '';
      this.href = '';
      this.src = '';
      this.attrs = {};
      this.dataset = {};
      this.style = {
        _map: {},
        setProperty(k, v) { this._map[k] = String(v); },
      };
      this.children = [];
      this.events = {};
      this.files = [];
      this.parts = new Map();
      const classes = new Set();
      this.classList = {
        add: name => classes.add(name),
        remove: name => classes.delete(name),
        contains: name => classes.has(name),
      };
    }
    addEventListener(name, fn) { this.events[name] = fn; }
    appendChild(child) { child.parent = this; this.children.push(child); return child; }
    replaceChildren() { this.children = []; }
    remove() { if (this.parent) this.parent.children = this.parent.children.filter(x => x !== this); }
    querySelector(selector) {
      if (!this.parts.has(selector)) this.parts.set(selector, new Element());
      return this.parts.get(selector);
    }
    click(ev) {
      let prevented = false;
      const eventObj = ev || { preventDefault() { prevented = true; } };
      const res = this.events.click?.(eventObj);
      if (res && typeof res.then === 'function') return res;
      return prevented;
    }
    showModal() { this.open = true; }
    close() { this.open = false; this.events.close?.(); }
    setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'href') this.href = String(v); }
    getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
    removeAttribute(k) { delete this.attrs[k]; if (k === 'href') this.href = ''; if (k === 'src') this.src = ''; }
    focus() { this.events.focus?.(); }
    blur() { this.events.blur?.(); }
    select() { this.selectedCount = (this.selectedCount || 0) + 1; }
  }
  const nodes = new Map();
  const get = id => {
    if (!nodes.has(id)) nodes.set(id, new Element());
    return nodes.get(id);
  };
  if (opts.appearance) {
    get('publicAppearance').textContent = JSON.stringify(opts.appearance);
  }
  const headerEl = new Element();
  const mainEl = new Element();
  const document = {
    documentElement: new Element(),
    getElementById: get,
    querySelector: sel => (sel === '.public-header' ? headerEl : (sel === 'main' ? mainEl : null)),
    createElement: (tag) => {
      const el = new Element();
      if (tag === 'a') {
        el.click = () => {
          if (el.download) downloads.push(el.download);
          return el.events.click?.({ preventDefault() {} });
        };
      }
      return el;
    },
    querySelectorAll: () => [],
    body: new Element(),
  };
  let reloadCount = 0;
  const ctxGlobals = {
    document,
    window: {
      location: {
        origin: opts.origin || 'https://example.test',
        reload: opts.noReload ? undefined : () => { reloadCount++; },
      },
      localStorage: local,
      alert: text => alerts.push(text),
      confirm: opts.confirm || (() => true),
    },
    navigator: { clipboard: { writeText: async () => {} } },
    crypto: 'crypto' in opts ? opts.crypto : webcrypto,
    URL,
    Blob,
    Uint8Array,
    ArrayBuffer,
    TextEncoder,
    TextDecoder,
    AbortController,
    setTimeout() {},
    module: { exports: {} },
    fetch: request,
  };
  const context = vm.createContext(ctxGlobals);
  vm.runInContext(fs.readFileSync(filename, 'utf8'), context);
  return { get, headerEl, mainEl, local, alerts, downloads, reloads: () => reloadCount, rootStyle: document.documentElement.style._map, api: ctxGlobals.CredentialBuilder };
}

test('ECDH P-256 + HKDF-SHA256 (gemini-platform-proxy-vxe1) + AES-256-GCM seals vxe1. bundle with zero plaintext leakage and exact decryption round-trip', async () => {
  const srv = await getTestServerKeys();
  const input = sample(srv.publicKeyStr);
  input.accounts.push({ ...input.accounts[0] }); // duplicate entry must be deduplicated

  const output = await builder.buildArtifacts(input);
  assert.equal(output.groups, 2);
  assert.equal(output.url, 'https://example.test:54088/express/yes/priority-yes/v1beta');
  assert.ok(output.token.startsWith('vxe1.'));
  assert.equal(output.length, output.token.length);

  // Randomized ephemeral key + IV means sealing twice produces distinct ciphertexts
  const output2 = await builder.buildArtifacts(input);
  assert.notEqual(output.token, output2.token);

  // Ciphertext and raw decoded bytes must NEVER contain plaintext Google keys or project IDs
  const rawBytesStr = Buffer.from(output.token.slice(5), 'base64url').toString('utf8');
  for (const secret of ['google-secret-key-alpha-999', 'google-secret-key-beta-888', 'project-a', 'project-b']) {
    assert.ok(!output.token.includes(secret), `token must not leak ${secret}`);
    assert.ok(!rawBytesStr.includes(secret), `decoded binary packet must not leak ${secret}`);
  }

  // Server private key decrypts back to exact deduplicated payload
  const decrypted = await unsealBundle(srv.keyPair, srv.rawPub, output.token);
  assert.deepEqual(decrypted, {
    v: 1,
    accounts: input.accounts.slice(0, 2),
  });

  // Wrong server private key cannot decrypt the vxe1. packet
  const wrongSrv = await makeServerKeyPair();
  await assert.rejects(() => unsealBundle(wrongSrv.keyPair, wrongSrv.rawPub, output.token));

  // Legacy HKDF info must fail to decrypt the new gemini-platform-proxy-vxe1 sealed packet
  await assert.rejects(async () => {
    const packet = new Uint8Array(Buffer.from(output.token.slice(5), 'base64url'));
    const ephPubBytes = packet.subarray(0, 65);
    const iv = packet.subarray(65, 77);
    const ciphertextWithTag = packet.subarray(77);
    const ephPubKey = await webcrypto.subtle.importKey('raw', ephPubBytes, { name: 'ECDH', namedCurve: 'P-256' }, false, []);
    const sharedBits = await webcrypto.subtle.deriveBits({ name: 'ECDH', public: ephPubKey }, srv.keyPair.privateKey, 256);
    const salt = new Uint8Array(130);
    salt.set(ephPubBytes, 0);
    salt.set(srv.rawPub, 65);
    const legacyInfo = new TextEncoder().encode(['v', 'e', 'r', 't', 'e', 'x', '-', 'e', 'x', 'p', 'r', 'e', 's', 's', '-', 'v', 'x', 'e', '1'].join(''));
    const hkdfKey = await webcrypto.subtle.importKey('raw', sharedBits, 'HKDF', false, ['deriveKey']);
    const aesKey = await webcrypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt, info: legacyInfo }, hkdfKey, { name: 'AES-GCM', length: 256 }, false, ['decrypt']);
    await webcrypto.subtle.decrypt({ name: 'AES-GCM', iv, additionalData: new TextEncoder().encode('vxe1'), tagLength: 128 }, aesKey, ciphertextWithTag);
  });

  // Unsafe server addresses are rejected
  for (const server of [
    'http://example.test',
    'javascript:alert(1)',
    'https://user:pass@example.test',
    'https://example.test/path',
    'https://example.test?key=secret',
  ]) {
    await assert.rejects(() => builder.buildArtifacts({ ...input, server }));
  }

  // Size limit enforcement
  const many = sample(srv.publicKeyStr);
  many.accounts = Array.from({ length: 450 }, (_, i) => ({
    project_id: 'project-' + String(i).padStart(13, '0'),
    key: String(i).padStart(4, '0') + 'x'.repeat(49),
  }));
  const large = await builder.buildArtifacts(many);
  assert.ok(large.length > 8192 && large.length <= builder.LIMIT);

  many.accounts.push(...Array.from({ length: 220 }, (_, i) => ({
    project_id: 'extra-' + i,
    key: 'x'.repeat(53),
  })));
  await assert.rejects(() => builder.buildArtifacts(many), /上限/);
});

test('validates public key format, invalid curve point, and insecure browser context without Web Crypto', async () => {
  const srv = await getTestServerKeys();
  const base = sample(srv.publicKeyStr);

  for (const badPub of ['', 'sk-legacy-symmetric-key', 'vpub1.not-65-bytes', 'vpub1.' + Buffer.alloc(65, 0x02).toString('base64url')]) {
    await assert.rejects(
      () => builder.buildArtifacts({ ...base, public_key: badPub }),
      /请填写有效的服务加密公钥（以 vpub1\. 开头）/,
    );
  }

  // 65 bytes starting with 0x04, but (0, 0) is NOT on NIST P-256 curve -> importKey fails gracefully
  const offCurve = Buffer.alloc(65, 0);
  offCurve[0] = 0x04;
  await assert.rejects(
    () => builder.buildArtifacts({ ...base, public_key: 'vpub1.' + offCurve.toString('base64url') }),
    /服务加密公钥无效，请核对是否完整复制了 vpub1\. 公钥/,
  );

  // Missing crypto.subtle (non-HTTPS insecure context) reports clear Chinese guidance
  const hInsecure = mount(sample(srv.publicKeyStr), undefined, { crypto: undefined });
  await hInsecure.get('builder').events.submit({ preventDefault() {} });
  assert.equal(hInsecure.get('message').className, 'error');
  assert.match(hInsecure.get('message').textContent, /Web Crypto/);
  assert.match(hInsecure.get('message').textContent, /HTTPS 或 localhost/);
});

test('dual format (/v1beta vs /v1), priority-yes|no, queue timeout, and thinking slot build URL suffixes while staying outside encrypted vxe1. payload', async () => {
  const srv = await getTestServerKeys();
  const input = { ...sample(srv.publicKeyStr), mode: 'no', thinking: 'HiGh', queue_seconds: '120' };
  const normalized = builder.normalizeState(input);
  assert.equal(normalized.thinking, 'high');
  assert.equal(normalized.format, 'gemini');
  assert.equal(normalized.priority, 'yes');

  const out = await builder.buildArtifacts(input);
  assert.equal(out.url, 'https://example.test:54088/express/no/high/cs120/priority-yes/v1beta');
  const decrypted = await unsealBundle(srv.keyPair, srv.rawPub, out.token);
  assert.equal(decrypted.thinking, undefined);
  assert.equal(decrypted.queue_seconds, undefined);
  assert.equal(decrypted.format, undefined);
  assert.equal(decrypted.priority, undefined);

  assert.equal((await builder.buildArtifacts({ ...input, thinking: '0', queue_seconds: '0' })).url, 'https://example.test:54088/express/no/cs0/priority-yes/v1beta');
  assert.equal(
    (await builder.buildArtifacts({ ...sample(srv.publicKeyStr), mode: 'yes', thinking: 'medium', queue_seconds: '60', priority: 'yes', format: 'gemini' })).url,
    'https://example.test:54088/express/yes/medium/cs60/priority-yes/v1beta',
  );
  assert.equal(
    (await builder.buildArtifacts({ ...sample(srv.publicKeyStr), mode: 'yes', priority: 'no', format: 'openai' })).url,
    'https://example.test:54088/express/yes/priority-no/v1',
  );

  const exported = builder.exportDraft({ ...input, format: 'openai', priority: 'no' });
  const reimported = builder.importDraft(exported);
  assert.equal(reimported.format, 'openai');
  assert.equal(reimported.priority, 'no');
  assert.equal(reimported.queue_seconds, '120');
  assert.equal(reimported.thinking, 'high');

  for (const invalid of ['-1', '1.5', '9223372037']) {
    await assert.rejects(() => builder.buildArtifacts({ ...input, queue_seconds: invalid }));
  }
  await assert.rejects(() => builder.buildArtifacts({ ...input, thinking: '8192' }));
  await assert.rejects(() => builder.buildArtifacts({ ...input, format: 'claude' }), /连接格式/);
  await assert.rejects(() => builder.buildArtifacts({ ...input, priority: 'maybe' }), /Shared Priority/);
});

test('local records and exported files round-trip without server storage and keep single POST /credentials fetch', async () => {
  const srv = await getTestServerKeys();
  const local = storage();
  const input = sample(srv.publicKeyStr);
  assert.equal(builder.STORAGE_KEY, 'gpp-credential-builder');
  assert.equal(builder.PREF_KEY, 'gpp-credential-builder.remember');
  builder.saveDraft(local, input, true);
  assert.deepEqual(builder.loadDraft(local), { remember: true, state: input });
  assert.deepEqual(builder.importDraft(builder.exportDraft(input)), input);

  builder.saveDraft(local, input, false);
  assert.equal(local.getItem(builder.STORAGE_KEY), null);
  assert.deepEqual(builder.loadDraft(local), { remember: false, state: null });
  assert.throws(() => builder.importDraft('{"version":99}'));

  const source = fs.readFileSync(filename, 'utf8');
  assert.ok(!/document\.cookie|XMLHttpRequest|sendBeacon|localStorage\.clear/.test(source));
  const fetchTargets = [...source.matchAll(/fetch\s*\(\s*(['"`][^'"`]+['"`])/g)].map(m => m[1].slice(1, -1)).sort();
  assert.deepEqual(fetchTargets, ['/auth/discord/logout', '/auth/discord/rotate-pass', '/credentials']);
  assert.equal([...source.matchAll(/fetch\s*\(/g)].length, 3);
  assert.match(source, /fetch\('\/credentials',\{method:'POST',credentials:'same-origin'/);
  assert.match(source, /fetch\('\/auth\/discord\/logout',\{method:'POST',credentials:'same-origin'/);
  assert.match(source, /fetch\('\/auth\/discord\/rotate-pass',\{method:'POST',credentials:'same-origin'/);

  const h = mount(input);
  h.get('export').click();
  assert.deepEqual(h.downloads, ['gemini-platform-proxy-credentials.json']);
});

test('misplaced key detection catches AIza, AQ., vxe1., vpub1., vpriv1., vx1., sk- without exposing keys or false positives', async () => {
  const srv = await getTestServerKeys();
  const expressKey = 'AQ.' + 'x'.repeat(48);
  const googleKey = 'AIza' + 'y'.repeat(35);
  const input = sample(srv.publicKeyStr);
  input.accounts = [
    { project_id: '123456789012', key: 'k1' },
    { project_id: '  ' + expressKey + '  ', key: 'k2' },
    { project_id: googleKey, key: 'k3' },
    { project_id: 'vxe1.sealedpacket', key: 'k4' },
    { project_id: 'vpub1.publickey', key: 'k5' },
    { project_id: 'vpriv1.privatekey', key: 'k6' },
    { project_id: 'vx1.legacybundle', key: 'k7' },
    { project_id: 'sk-personal-secret', key: 'k8' },
  ];

  await assert.rejects(
    () => builder.buildArtifacts(input),
    error => {
      assert.equal(error.code, 'PROJECT_ID_IS_KEY');
      assert.ok(error.message.includes('第 2、3、4、5、6、7、8 组的 Project ID'));
      assert.ok(!error.message.includes(expressKey) && !error.message.includes(googleKey));
      return true;
    },
  );

  for (const project_id of ['123456789012', 'aquatic-project', 'aiza-example']) {
    const okOut = await builder.buildArtifacts({
      ...sample(srv.publicKeyStr),
      accounts: [{ project_id, key: expressKey }],
    });
    assert.ok(okOut.token.startsWith('vxe1.'));
  }
});

test('form submission alerts on misplaced key, invalidates stale output on edit, and clears only own storage', async () => {
  const srv = await getTestServerKeys();
  const h = mount(sample(srv.publicKeyStr));
  const submit = () => h.get('builder').events.submit({ preventDefault() {} });

  await submit();
  assert.ok(h.get('password').value.startsWith('vxe1.'));
  assert.equal(h.get('proxyURL').value, 'https://example.test:54088/express/yes/priority-yes/v1beta');

  const project = h.get('accounts').children[1].querySelector('.project');
  project.value = 'AQ.' + 'x'.repeat(48);
  await submit();
  assert.equal(h.alerts.length, 1);
  assert.equal(h.get('password').value, '');
  assert.equal(h.get('proxyURL').value, '');
  assert.equal(h.get('copyPassword').disabled, true);
  assert.equal(h.get('copyURL').disabled, true);

  project.value = 'project-b';
  await submit();
  assert.ok(h.get('password').value.startsWith('vxe1.'));

  h.get('accounts').children[0].querySelector('.google-key').value = 'edited-google-key';
  h.get('builder').events.input();
  assert.equal(h.get('password').value, '');
  assert.equal(h.get('copyPassword').disabled, true);
  assert.equal(builder.loadDraft(h.local).state.public_key, srv.publicKeyStr);

  h.local.setItem('unrelated', 'keep');
  h.get('clear').click();
  assert.equal(h.get('accounts').children[0].querySelector('.google-key').value, '');
  assert.equal(h.local.getItem(builder.STORAGE_KEY), null);
  assert.equal(h.local.getItem('unrelated'), 'keep');
  assert.equal(h.get('remember').checked, false);
});

test('nickname verification encrypts single-account vxe1. bundle without transmitting plaintext Google key', async () => {
  const srv = await getTestServerKeys();
  const draft = sample(srv.publicKeyStr);
  const sent = [];

  const h = mount(draft, async (reqPath, options) => {
    const rawBody = options.body;
    assert.ok(!rawBody.includes(draft.accounts[0].key), 'POST /credentials body must never contain plaintext Google key');
    sent.push(JSON.parse(rawBody));
    assert.equal(reqPath, '/credentials');
    return { ok: false };
  });

  const buttons = h.get('accounts').children.map(row => row.querySelector('.nickname-open'));
  assert.equal(buttons[0].hidden, false);
  assert.equal(buttons[1].hidden, true);

  buttons[0].click();
  assert.equal(h.get('nicknameProject').value, draft.accounts[0].project_id);
  h.get('nicknameInput').value = '测试昵称';

  const verify = h.get('nicknameVerify');
  await verify.click();
  await verify.click();
  await verify.click();
  await verify.click(); // 4th click ignored due to 3-attempt cap
  assert.equal(verify.disabled, true);
  assert.equal(sent.length, 3);

  assert.equal(sent[0].nickname, '测试昵称');
  assert.equal(sent[0].key, undefined);
  assert.equal(sent[0].project_id, undefined);
  assert.equal(sent[0].access_key, undefined);
  assert.ok(sent[0].bundle.startsWith('vxe1.'));

  const decryptedSingle = await unsealBundle(srv.keyPair, srv.rawPub, sent[0].bundle);
  assert.deepEqual(decryptedSingle, {
    v: 1,
    accounts: [{ project_id: 'project-a', key: 'google-secret-key-alpha-999' }],
  });

  h.get('nicknameClose').click();
  buttons[0].click();
  assert.equal(verify.disabled, false);
});

test('removes service-connection card, auto-reads server URL & vpub1. public key from #publicAppearance, and dynamically switches client guide steps by format', async () => {
  const serverKey = await makeServerKeyPair();

  // Case 1: Legacy visitor has old symmetric sk- key in localStorage -> auto-replaced by server vpub1. public_key without manual inputs
  const hLegacy = mount(
    {
      version: 1,
      server: '',
      access_key: 'sk-legacy-symmetric-token',
      mode: 'yes',
      accounts: [{ project_id: 'my-old-proj', key: 'AIzaMySavedKey123' }],
    },
    undefined,
    {
      rawDraft: true,
      appearance: {
        status_page_enabled: false,
        nickname_binding_enabled: false,
        default_server_url: 'https://gpp.custom.test',
        public_key: serverKey.publicKeyStr,
      },
    },
  );
  assert.equal(hLegacy.get('navStatusLink').hidden, true);
  assert.equal(hLegacy.get('accounts').children[0].querySelector('.nickname-open').hidden, true);
  assert.equal(hLegacy.get('accounts').children[0].querySelector('.project').value, 'my-old-proj');
  assert.match(hLegacy.get('stStep1').innerHTML, /Google AI Studio/);
  assert.match(hLegacy.get('stStep2').innerHTML, /反向代理地址/);
  assert.match(hLegacy.get('stStep3').innerHTML, /连接并获取模型列表/);

  // Submitting migrated draft succeeds directly without any manual cleanup
  await hLegacy.get('builder').events.submit({ preventDefault() {} });
  assert.ok(hLegacy.get('password').value.startsWith('vxe1.'));
  assert.equal(hLegacy.get('proxyURL').value, 'https://gpp.custom.test/express/yes/priority-yes/v1beta');

  // Case 2: Empty default_server_url falls back to window.location.origin, and switching format to openai updates guide & URL
  const hOrigin = mount(
    null,
    undefined,
    {
      origin: 'https://origin-fallback.example.test',
      appearance: {
        status_page_enabled: true,
        nickname_binding_enabled: true,
        default_server_url: '',
        public_key: serverKey.publicKeyStr,
      },
    },
  );
  assert.equal(hOrigin.get('navStatusLink').hidden, false);
  assert.equal(hOrigin.get('accounts').children[0].querySelector('.nickname-open').hidden, false);
  hOrigin.get('accounts').children[0].querySelector('.project').value = 'p1';
  hOrigin.get('accounts').children[0].querySelector('.google-key').value = 'k1';
  hOrigin.get('format').value = 'openai';
  hOrigin.get('priority').value = 'no';
  hOrigin.get('format').events.change();
  assert.match(hOrigin.get('stStep1').innerHTML, /自定义 \(OpenAI 兼容\)/);
  assert.match(hOrigin.get('stStep2').innerHTML, /在 API 端点 URL 填入下方 <b>反向代理地址<\/b>，在 API 密钥填入下方 <b>代理密码<\/b>/);
  assert.match(hOrigin.get('stStep3').innerHTML, /点击连接获取模型列表，选择所需模型即可开始调用！/);

  await hOrigin.get('builder').events.submit({ preventDefault() {} });
  assert.equal(hOrigin.get('proxyURL').value, 'https://origin-fallback.example.test/express/yes/priority-no/v1');
  assert.equal(builder.loadDraft(hOrigin.local).state.format, 'openai');
  assert.equal(builder.loadDraft(hOrigin.local).state.priority, 'no');

  // Case 3: Direct buildArtifacts({ accounts }) in browser context falls back to #publicAppearance server & public_key
  const fallbackBuilt = await hOrigin.api.buildArtifacts({
    mode: 'yes',
    accounts: [{ project_id: 'fallback-proj', key: 'AQ.fallbackKey123' }],
  });
  assert.equal(fallbackBuilt.url, 'https://origin-fallback.example.test/express/yes/priority-yes/v1beta');
  assert.ok(fallbackBuilt.token.startsWith('vxe1.'));

  // HTML contract check: top "服务连接" card (#server, #publicKey) is completely removed; #format and #priority exist
  const html = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/credential-builder.html'), 'utf8');
  assert.equal(html.includes('id="server"'), false, '#server input must be removed');
  assert.equal(html.includes('id="publicKey"'), false, '#publicKey input must be removed');
  assert.equal(html.includes('<h2>服务连接</h2>'), false, 'top service-connection card must be removed');
  assert.ok(html.includes('<title>生成代理配置 · Gemini Platform Proxy</title>'));
  assert.ok(html.includes('<h1>生成代理配置 · Gemini Platform Proxy</h1>'));
  assert.equal(html.includes('Google ' + 'Express Key'), false);
  assert.ok(html.includes('<select id="format">'));
  assert.ok(html.includes('<select id="priority">'));
  assert.ok(html.indexOf('id="format"') < html.indexOf('id="mode"'), '#format must be the first item in 参数调整');
  assert.ok(html.includes('vxe1. 密文包'));
});

test('allows HTTP for local loopback servers while rejecting non-loopback HTTP', async () => {
  const srv = await getTestServerKeys();
  const base = sample(srv.publicKeyStr);
  for (const localServer of ['http://localhost:2156', 'http://127.0.0.1:2156', 'http://[::1]:2156']) {
    const out = await builder.buildArtifacts({ ...base, server: localServer });
    assert.equal(out.url, localServer + '/express/yes/priority-yes/v1beta');
    assert.ok(out.token.startsWith('vxe1.'));
  }
  await assert.rejects(() => builder.buildArtifacts({ ...base, server: 'http://192.168.1.2:2156' }), /HTTPS/);
});

test('parseBatchAccountsText parses multiline project_id,key entries, skips blanks, deduplicates, and reports exact line errors', () => {
  assert.equal(typeof builder.parseBatchAccountsText, 'function');

  const parsed = builder.parseBatchAccountsText([
    '',
    '  my-gcp-project-1 , AQ.keyAlpha12345  ',
    '   ',
    'my-gcp-project-2,AIzaKeyBeta67890',
    'my-gcp-project-1,AQ.keyAlpha12345', // exact duplicate -> deduplicated
    'my-gcp-project-1，AQ.keyGamma99999', // same project with different key & Chinese comma tolerance -> kept
    '',
  ].join('\r\n'));

  assert.deepEqual(parsed, [
    { project_id: 'my-gcp-project-1', key: 'AQ.keyAlpha12345' },
    { project_id: 'my-gcp-project-2', key: 'AIzaKeyBeta67890' },
    { project_id: 'my-gcp-project-1', key: 'AQ.keyGamma99999' },
  ]);

  // Empty / whitespace-only input
  assert.throws(() => builder.parseBatchAccountsText('   \n  \r\n '), /至少输入一行/);

  // Format errors report exact 1-based physical line numbers (accounting for blank lines)
  assert.throws(
    () => builder.parseBatchAccountsText('proj-ok,key-ok\n\nmissing-comma-line'),
    /第 3 行格式无效，请使用 project_id,key 格式/,
  );
  assert.throws(
    () => builder.parseBatchAccountsText('proj-ok,key-ok\n,only-key'),
    /第 2 行格式无效，请使用 project_id,key 格式/,
  );
  assert.throws(
    () => builder.parseBatchAccountsText('only-project,   '),
    /第 1 行格式无效，请使用 project_id,key 格式/,
  );

  // Swapped Key / Project ID guard on left side
  for (const secretPrefix of [
    'AIzaSySwappedSecretKey123',
    'AQ.SwappedExpressKey123',
    'vxe1.sealedBundle',
    'vpub1.serverPubKey',
    'vpriv1.serverPrivKey',
    'vx1.legacyToken',
    'sk-secretToken',
  ]) {
    assert.throws(
      () => builder.parseBatchAccountsText(`valid-proj,k1\n\n  ${secretPrefix} , my-gcp-project-2`),
      err => {
        assert.equal(err.code, 'PROJECT_ID_IS_KEY');
        assert.equal(err.line, 3);
        assert.match(err.message, /第 3 行疑似将 Key 和 Project ID 填反了，请将 Project ID 放在逗号左侧/);
        assert.ok(!err.message.includes(secretPrefix));
        return true;
      },
    );
  }

  // Invalid project_id characters or whitespace inside key
  assert.throws(
    () => builder.parseBatchAccountsText('-bad-start,AQ.validKey'),
    /第 1 行项目 ID 格式无效/,
  );
  assert.throws(
    () => builder.parseBatchAccountsText('good-project,key with spaces'),
    /第 1 行 Key 包含空格或非法字符/,
  );
});

test('batch import dialog replaces initial blank row, appends and deduplicates onto existing rows, and preserves input on error', async () => {
  const srv = await getTestServerKeys();

  // 1. Fresh form with a single blank placeholder row -> replaced directly
  const hFresh = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://gpp.batch.test',
      public_key: srv.publicKeyStr,
    },
  });
  assert.equal(hFresh.get('accounts').children.length, 1);
  assert.equal(hFresh.get('accounts').children[0].querySelector('.project').value, '');

  hFresh.get('batchImportOpen').click();
  assert.equal(hFresh.get('batchImportDialog').open, true);

  // Validation error inside dialog keeps dialog open, preserves textarea, and leaves accounts untouched
  hFresh.get('batchImportText').value = 'proj-1,AQ.key1\nAIzaSwappedKey999999999,proj-2';
  hFresh.get('batchImportConfirm').click();
  assert.equal(hFresh.get('batchImportDialog').open, true);
  assert.match(hFresh.get('batchImportError').textContent, /第 2 行疑似将 Key 和 Project ID 填反了/);
  assert.equal(hFresh.get('batchImportText').value, 'proj-1,AQ.key1\nAIzaSwappedKey999999999,proj-2');
  assert.equal(hFresh.get('accounts').children.length, 1);

  // Fix text and confirm -> replaces initial blank row with 2 deduplicated accounts
  hFresh.get('batchImportText').value = '\nproj-1,AQ.key1\nproj-2,AIzaKey2\nproj-1,AQ.key1\n';
  hFresh.get('batchImportConfirm').click();
  assert.equal(hFresh.get('batchImportDialog').open, false);
  assert.equal(hFresh.get('batchImportText').value, '');
  assert.equal(hFresh.get('batchImportError').textContent, '');
  assert.equal(hFresh.get('accounts').children.length, 2);
  assert.equal(hFresh.get('accounts').children[0].querySelector('.project').value, 'proj-1');
  assert.equal(hFresh.get('accounts').children[0].querySelector('.google-key').value, builder.formatGoogleKeyMask('AQ.key1'));
  assert.equal(hFresh.get('accounts').children[0].querySelector('.google-key').dataset.rawKey, 'AQ.key1');
  assert.equal(hFresh.get('accounts').children[1].querySelector('.project').value, 'proj-2');
  assert.equal(hFresh.get('accounts').children[1].querySelector('.google-key').value, builder.formatGoogleKeyMask('AIzaKey2'));
  assert.equal(hFresh.get('accounts').children[1].querySelector('.google-key').dataset.rawKey, 'AIzaKey2');
  assert.equal(hFresh.get('message').textContent, '已成功导入 2 组项目凭据，请点击生成配置。');
  assert.equal(hFresh.get('message').className, '');

  // Draft persisted and form generates valid sealed bundle directly
  assert.equal(builder.loadDraft(hFresh.local).state.accounts.length, 2);
  await hFresh.get('builder').events.submit({ preventDefault() {} });
  assert.ok(hFresh.get('password').value.startsWith('vxe1.'));
  const unsealedFresh = await unsealBundle(srv.keyPair, srv.rawPub, hFresh.get('password').value);
  assert.deepEqual(unsealedFresh.accounts, [
    { project_id: 'proj-1', key: 'AQ.key1' },
    { project_id: 'proj-2', key: 'AIzaKey2' },
  ]);

  // 2. Existing filled rows -> appends new rows at end, deduplicates existing (project_id, key), and invalidates stale output
  hFresh.get('batchImportOpen').click();
  hFresh.get('batchImportText').value = 'proj-2,AIzaKey2\nproj-3,AQ.key3\nproj-4,AQ.key4';
  hFresh.get('batchImportConfirm').click();
  assert.equal(hFresh.get('batchImportDialog').open, false);
  assert.equal(hFresh.get('password').value, '');
  assert.equal(hFresh.get('proxyURL').value, '');
  assert.equal(hFresh.get('accounts').children.length, 4);
  assert.deepEqual(
    hFresh.get('accounts').children.map(r => r.querySelector('.project').value),
    ['proj-1', 'proj-2', 'proj-3', 'proj-4'],
  );
  assert.equal(hFresh.get('message').textContent, '已成功导入 2 组项目凭据，请点击生成配置。');

  // HTML & CSS contract verification
  const html = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/credential-builder.html'), 'utf8');
  const css = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/credential-builder.css'), 'utf8');
  assert.ok(html.includes('id="batchImportOpen"'));
  assert.ok(html.includes('<dialog id="batchImportDialog"'));
  assert.ok(html.includes('<textarea id="batchImportText"'));
  assert.ok(html.includes('点击此处前往实时状态大厅'));
  assert.ok(html.includes('连接并获取模型列表，选择所需模型即可开始调用！'));
  assert.ok(!/PVP|pvp|竞速/.test(html));
  assert.equal((css.match(/!important/gi) || []).length, 0);
});

test('formatGoogleKeyMask, focus-never-reveals-plaintext mask state machine on /credentials, true clear, half-deleted mask guard, and export/seal plaintext preservation', async () => {
  const srv = await getTestServerKeys();
  const dots = '•'.repeat(20);

  // 1. Exact formatGoogleKeyMask contract across all length tiers
  assert.equal(builder.formatGoogleKeyMask(''), '');
  assert.equal(builder.formatGoogleKeyMask('   '), '');
  assert.equal(builder.formatGoogleKeyMask('abcde'), dots);
  assert.equal(builder.formatGoogleKeyMask('abcdef'), 'ab' + dots + 'ef');
  assert.equal(builder.formatGoogleKeyMask('12345678901'), '12' + dots + '01');
  assert.equal(builder.formatGoogleKeyMask('AIzaSy1234568f2a'), 'AIzaSy' + dots + '8f2a');
  assert.equal(builder.formatGoogleKeyMask('AQ.Ab8RN600009xYz'), 'AQ.Ab8' + dots + '9xYz');

  // 2. Restoring draft displays 20-bullet mask, NEVER echoes plaintext on focus, selects mask for quick overwrite, and preserves rawKey on untouched blur
  const realKey1 = 'AIzaSyRealPlaintextKey0018f2a';
  const realKey2 = 'AQ.Ab8RealPlaintextKey0029xYz';
  const h = mount({
    version: 1,
    server: 'https://example.test:54088',
    mode: 'yes',
    format: 'gemini',
    priority: 'yes',
    public_key: srv.publicKeyStr,
    accounts: [
      { project_id: 'proj-mask-1', key: realKey1 },
      { project_id: 'proj-mask-2', key: realKey2 },
    ],
  }, undefined, {
    appearance: {
      default_server_url: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      bg_zoom: 130,
      bg_blur: 4,
      bg_offset_x: -18,
      bg_offset_y: 22,
      bg_position_x: 'left',
      bg_position: 'top',
    },
  });
  assert.equal(h.rootStyle['--bg-zoom'], '1.3');
  assert.equal(h.rootStyle['--bg-offset-x'], '-18%');
  assert.equal(h.rootStyle['--bg-offset-y'], '22%');
  assert.equal(h.rootStyle['--bg-scale'], '1.3390');
  assert.equal(h.rootStyle['--veil-alpha'], '0.67');
  assert.equal(h.rootStyle['--card-alpha'], '0.67');
  assert.equal(h.rootStyle['--glass-blur'], '0px');
  assert.equal(h.rootStyle['--radius'], '16px');

  const row0 = h.get('accounts').children[0];
  assert.match(row0.innerHTML, />Google API Key<\/label>/);
  assert.equal(row0.innerHTML.includes('Google ' + 'Express Key'), false);
  assert.match(row0.innerHTML, /class="google-key font-mono" type="text"/);
  assert.match(row0.innerHTML, /autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false"/);
  assert.match(row0.innerHTML, /placeholder="粘贴对应的 Google API Key"/);

  const key0 = row0.querySelector('.google-key');
  assert.equal(key0.dataset.masked, '1');
  assert.equal(key0.dataset.rawKey, realKey1);
  assert.equal(key0.value, 'AIzaSy' + dots + '8f2a');

  // Focus MUST NOT reveal plaintext; keeps 20-bullet mask and calls input.select()
  key0.focus();
  assert.equal(key0.dataset.masked, '1');
  assert.equal(key0.value, 'AIzaSy' + dots + '8f2a', 'focus must never echo plaintext rawKey');
  assert.equal(key0.selectedCount, 1, 'focus should select masked text for easy replacement');

  // Untouched blur keeps mask and rawKey intact
  key0.blur();
  assert.equal(key0.dataset.masked, '1');
  assert.equal(key0.dataset.rawKey, realKey1);
  assert.equal(key0.value, 'AIzaSy' + dots + '8f2a');
  assert.equal(builder.readRawGoogleKey(key0), realKey1);

  // Accidental half-deletion of mask (still contains '•' but != original mask):
  // must NOT overwrite localStorage draft, and submit/validateEntries must report explicit mask placeholder error
  key0.focus();
  key0.value = 'AIzaSy' + dots + '8f';
  key0.events.input();
  h.get('builder').events.input();
  assert.equal(key0.dataset.masked, '0');
  assert.equal(builder.loadDraft(h.local).state.accounts[0].key, realKey1, 'persist() must not overwrite localStorage with broken bullet mask');
  key0.blur();
  await h.get('builder').events.submit({ preventDefault() {} });
  assert.equal(h.get('message').className, 'error');
  assert.match(h.get('message').textContent, /Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key/);

  // Clearing the input (Backspace/Delete after select-all) truly clears masked state and rawKey
  key0.focus();
  key0.value = '   ';
  key0.events.input();
  h.get('builder').events.input();
  assert.equal(key0.dataset.masked, '0');
  assert.equal(key0.dataset.rawKey, '');
  key0.blur();
  assert.equal(key0.dataset.masked, '0');
  assert.equal(key0.value, '');
  assert.equal(builder.readRawGoogleKey(key0), '');
  assert.equal(builder.loadDraft(h.local).state.accounts[0].key, '');

  // Pasting/typing a new full key sets masked='0' + rawKey while typing, then re-masks to 20 bullets on blur
  const updatedKey1 = 'AIzaSyEditedPlaintextKey9991b2c';
  key0.value = updatedKey1;
  key0.events.input();
  h.get('builder').events.input();
  assert.equal(key0.dataset.rawKey, updatedKey1);
  assert.equal(key0.dataset.masked, '0');

  key0.blur();
  assert.equal(key0.dataset.masked, '1');
  assert.equal(key0.value, 'AIzaSy' + dots + '1b2c');
  assert.equal(builder.readRawGoogleKey(key0), updatedKey1);

  // Sealing vxe1. uses real plaintext keys even while inputs are in blurred masked display state
  await h.get('builder').events.submit({ preventDefault() {} });
  const unsealed = await unsealBundle(srv.keyPair, srv.rawPub, h.get('password').value);
  assert.deepEqual(unsealed.accounts, [
    { project_id: 'proj-mask-1', key: updatedKey1 },
    { project_id: 'proj-mask-2', key: realKey2 },
  ]);

  // Direct input.value assignment without focus/blur events still resolves to the newly assigned plaintext key
  const row1Key = h.get('accounts').children[1].querySelector('.google-key');
  row1Key.value = 'AQ.DirectAssignedWithoutFocus7777';
  await h.get('builder').events.submit({ preventDefault() {} });
  const unsealedDirect = await unsealBundle(srv.keyPair, srv.rawPub, h.get('password').value);
  assert.equal(unsealedDirect.accounts[1].key, 'AQ.DirectAssignedWithoutFocus7777');

  // 3. Accidentally pasting masked text containing '•' or '·' into a new row or batch import is rejected
  await assert.rejects(
    () => builder.buildArtifacts({
      server: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      accounts: [{ project_id: 'proj-bad', key: 'AIzaSy' + dots + '8f2a' }],
    }),
    /Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key/,
  );
  assert.throws(
    () => builder.parseBatchAccountsText(`proj-bad,AIza····8f2a`),
    /Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key/,
  );
});

test('credential-builder noticeModal starts hidden in static HTML (zero FOUC), opens on first visit, stays untouched when dismissed, and Shared Priority billing warnings match spec', () => {
  const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
  const credHtml = fs.readFileSync(path.join(assetsDir, 'credential-builder.html'), 'utf8');
  const adminHtml = fs.readFileSync(path.join(assetsDir, 'admin.html'), 'utf8');
  const themeJs = fs.readFileSync(path.join(assetsDir, 'credential-theme.js'), 'utf8');

  // 1. Static HTML FOUC prevention contract on /credentials
  assert.ok(
    credHtml.includes('<div id="noticeModal" class="notice-modal-backdrop hidden" hidden role="dialog" aria-modal="true" aria-labelledby="noticeModalTitle">'),
    'credential-builder.html #noticeModal must include class="... hidden" and hidden attribute in static HTML',
  );

  // 2. Shared Priority billing warning copy contract on /credentials and /admin
  assert.ok(
    credHtml.includes('<p class="hint field-note">默认启用，向 Google 上游附加 <code>X-Vertex-AI-LLM-Request-Type: shared</code> 与 <code>priority</code> 请求头。如果你使用快速模式，建议保持默认启用。如果你为你的 Key 付费，该请求头会导致项目额外计费，建议选择不附加请求头。</p>'),
    'credential-builder.html must include exact Shared Priority billing warning',
  );
  assert.ok(
    adminHtml.includes('向 Google 上游发送 <code>X-Vertex-AI-LLM-Request-Type: shared</code> 与 <code>priority</code> 请求头。若使用付费项目 Key，该请求头会产生额外计费，建议关闭。'),
    'admin.html personal service section must include Shared Priority billing reminder',
  );

  // 3. Runtime behavior of credential-theme.js starting from initial hidden DOM state
  const store = storage();
  const runTheme = () => {
    let modalHidden = true;
    let modalClass = 'notice-modal-backdrop hidden';
    const modalAttrs = { hidden: '' };
    const modalEvents = {};
    const els = {
      publicAppearance: { textContent: JSON.stringify({ background_image: 'none', font_size: '14px' }) },
      noticeModal: {
        hiddenMutations: 0,
        classMutations: 0,
        get hidden() { return modalHidden; },
        set hidden(v) { modalHidden = Boolean(v); this.hiddenMutations++; },
        get className() { return modalClass; },
        set className(v) { modalClass = String(v); this.classMutations++; },
        attrs: modalAttrs,
        events: modalEvents,
        classList: { add() {}, remove() {} },
        setAttribute(k, v) { modalAttrs[k] = v; },
        removeAttribute(k) { delete modalAttrs[k]; },
        addEventListener(n, fn) { modalEvents[n] = fn; },
      },
      noticeModalBody: { textContent: '' },
      noticeDontShowAgain: { checked: false, events: {}, addEventListener(n, fn) { this.events[n] = fn; } },
      openNoticeBtn: { events: {}, addEventListener(n, fn) { this.events[n] = fn; } },
      closeNoticeBtn: { events: {}, addEventListener(n, fn) { this.events[n] = fn; } },
      closeNoticeTop: { events: {}, addEventListener(n, fn) { this.events[n] = fn; } },
    };
    const ctx = vm.createContext({
      window: { location: { origin: 'https://cred.example.test' }, localStorage: store },
      document: {
        documentElement: { style: { setProperty() {} } },
        getElementById: id => els[id] || null,
        querySelectorAll: () => [],
        addEventListener() {},
      },
    });
    vm.runInContext(themeJs, ctx);
    return els;
  };

  // First visit (not dismissed): removes hidden class & attribute to show modal
  const visit1 = runTheme();
  assert.equal(visit1.noticeModal.hidden, false);
  assert.equal(visit1.noticeModal.className, 'notice-modal-backdrop');
  assert.equal('hidden' in visit1.noticeModal.attrs, false);

  // User checks "下次不再显示" and closes modal
  visit1.noticeDontShowAgain.checked = true;
  visit1.closeNoticeBtn.events.click();
  assert.equal(visit1.noticeModal.hidden, true);
  assert.equal(visit1.noticeModal.className, 'notice-modal-backdrop hidden');
  assert.equal(store.getItem('gpp_credential_notice_hide'), '1');

  // Second visit (dismissed): keeps initial hidden state with ZERO DOM mutations (no FOUC, no flash)
  const visit2 = runTheme();
  assert.equal(visit2.noticeModal.hidden, true);
  assert.equal(visit2.noticeModal.className, 'notice-modal-backdrop hidden');
  assert.equal(visit2.noticeModal.hiddenMutations, 0);
  assert.equal(visit2.noticeModal.classMutations, 0);
  assert.equal(visit2.noticeDontShowAgain.checked, true);

  // Manual "📰 查看公告" button still opens modal on demand
  visit2.openNoticeBtn.events.click();
  assert.equal(visit2.noticeModal.hidden, false);
  assert.equal(visit2.noticeModal.className, 'notice-modal-backdrop');
});

test('Discord auth disabled keeps gate/status bar hidden and sealAccounts remains 100% backward compatible', async () => {
  const srv = await getTestServerKeys();
  const accounts = [{ project_id: 'proj-compat', key: 'AQ.compatKey1234' }];

  // Without discordPass -> exact legacy payload { v: 1, accounts } (no dp key)
  const tokenNoPass = await builder.sealAccounts(srv.publicKeyStr, accounts);
  const plainNoPass = await unsealBundle(srv.keyPair, srv.rawPub, tokenNoPass);
  assert.deepEqual(plainNoPass, { v: 1, accounts });
  assert.equal('dp' in plainNoPass, false);

  // Empty/whitespace discordPass -> also omits dp key
  const tokenEmptyPass = await builder.sealAccounts(srv.publicKeyStr, accounts, '   ');
  const plainEmptyPass = await unsealBundle(srv.keyPair, srv.rawPub, tokenEmptyPass);
  assert.deepEqual(plainEmptyPass, { v: 1, accounts });
  assert.equal('dp' in plainEmptyPass, false);

  // Non-empty discordPass -> embeds dp field
  const tokenWithPass = await builder.sealAccounts(srv.publicKeyStr, accounts, 'dp1.payload.sig');
  const plainWithPass = await unsealBundle(srv.keyPair, srv.rawPub, tokenWithPass);
  assert.deepEqual(plainWithPass, { v: 1, accounts, dp: 'dp1.payload.sig' });

  // Disabled discord_auth on page keeps gate & status bar hidden and builder visible
  const h = mount(sample(srv.publicKeyStr), undefined, {
    appearance: {
      default_server_url: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      discord_auth: { enabled: false, authenticated: false, verified: false },
    },
  });
  assert.equal(h.get('discordGateCard').hidden, true);
  assert.equal(h.get('discordStatusBar').hidden, true);
  assert.equal(h.get('builder').hidden, false);
  assert.equal(h.get('fillDiscordNicknameBtn').hidden, true);

  await h.get('builder').events.submit({ preventDefault() {} });
  const unsealed = await unsealBundle(srv.keyPair, srv.rawPub, h.get('password').value);
  assert.equal('dp' in unsealed, false);
});

test('Discord auth gate hides #builder, maps all reason codes & custom_notice safely, handles not_configured and logout/switch', async () => {
  const srv = await getTestServerKeys();
  const requests = [];

  // 1. Unauthenticated visitor with custom_notice (including XSS payload)
  const hNotLogged = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://example.test',
      public_key: '',
      discord_auth: {
        enabled: true,
        authenticated: false,
        verified: false,
        reason_code: 'not_logged_in',
        reason: '',
        custom_notice: '<script>alert(1)</script>\n请先加入社区后再验证',
        login_url: '/auth/discord/login?return_to=%2Fcredentials',
      },
    },
  });
  assert.equal(hNotLogged.get('builder').hidden, true);
  assert.equal(hNotLogged.get('discordStatusBar').hidden, true);
  assert.equal(hNotLogged.get('discordGateCard').hidden, false);
  assert.equal(hNotLogged.get('discordGatePill').textContent, '尚未登录');
  assert.equal(hNotLogged.get('discordGateReason').hidden, true, 'not_logged_in must hide default reason box');
  assert.equal(hNotLogged.get('discordGateReason').textContent, '');
  assert.equal(hNotLogged.get('discordGateAccount').hidden, true);
  assert.equal(hNotLogged.get('discordGateNotice').hidden, false);
  assert.equal(hNotLogged.get('discordGateNotice').textContent, '<script>alert(1)</script>\n请先加入社区后再验证');
  assert.equal(hNotLogged.get('discordGateNotice').innerHTML, '');
  assert.equal(hNotLogged.get('discordGateLoginBtn').href, '/auth/discord/login?return_to=%2Fcredentials');
  assert.equal(hNotLogged.get('discordGateLoginBtn').getAttribute('aria-disabled'), null);
  assert.equal(hNotLogged.get('discordGateLoginText').textContent, '使用 Discord 登录');

  // Expired reason preserves renewal button text unchanged
  const hExpired = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://example.test',
      discord_auth: {
        enabled: true,
        authenticated: true,
        verified: false,
        reason_code: 'expired',
        login_url: '/auth/discord/login?return_to=%2Fcredentials',
      },
    },
  });
  assert.equal(hExpired.get('discordGatePill').textContent, '代理密码已过期');
  assert.equal(hExpired.get('discordGateLoginText').textContent, '使用 Discord 续期代理密码');

  // Calling buildArtifacts when enabled but pass missing throws clear Chinese error
  await assert.rejects(
    () => hNotLogged.api.buildArtifacts({
      server: 'https://example.test',
      public_key: srv.publicKeyStr,
      accounts: [{ project_id: 'p1', key: 'AQ.k1' }],
    }),
    /Discord/,
  );

  // 2. not_configured disables login button and blocks click
  const hNotConf = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://example.test',
      public_key: '',
      discord_auth: {
        enabled: true,
        authenticated: false,
        verified: false,
        reason_code: 'not_configured',
        login_url: 'javascript:alert(1)',
      },
    },
  });
  assert.equal(hNotConf.get('discordGateCard').hidden, false);
  assert.equal(hNotConf.get('discordGateLoginBtn').href, '');
  assert.equal(hNotConf.get('discordGateLoginBtn').getAttribute('aria-disabled'), 'true');
  assert.match(hNotConf.get('discordGateReason').textContent, /未完成|配置/);
  assert.equal(hNotConf.get('discordGateLoginBtn').click(), true, 'disabled login link must preventDefault on click');

  // 3. Authenticated but missing_role shows current account + logout/switch button calling POST /auth/discord/logout
  const hMissingRole = mount(null, async (url, opts) => {
    requests.push({ url, opts });
    return { ok: true, status: 200, json: async () => ({ ok: true }) };
  }, {
    appearance: {
      default_server_url: 'https://example.test',
      public_key: '',
      discord_auth: {
        enabled: true,
        authenticated: true,
        verified: false,
        reason_code: 'missing_role',
        reason: '缺少「正式成员」身份组',
        login_url: '/auth/discord/login?return_to=%2Fcredentials',
        user: {
          id: '123456789012345678',
          username: 'alice',
          display_name: '社区爱丽丝',
          avatar_url: 'https://cdn.discordapp.com/avatars/123/abc.png',
        },
      },
    },
  });
  assert.equal(hMissingRole.get('discordGateAccount').hidden, false);
  assert.equal(hMissingRole.get('discordGateDisplayName').textContent, '社区爱丽丝');
  assert.equal(hMissingRole.get('discordGateUsername').textContent, '@alice');
  assert.equal(hMissingRole.get('discordGateAvatarImg').src, 'https://cdn.discordapp.com/avatars/123/abc.png');
  assert.equal(hMissingRole.get('discordGatePill').textContent, '不符合身份要求');
  assert.equal(hMissingRole.get('discordGateReason').hidden, false);
  assert.equal(hMissingRole.get('discordGateReason').textContent, '不符合身份要求');

  // Avatar error gracefully falls back to initial badge via JS event listener
  hMissingRole.get('discordGateAvatarImg').events.error();
  assert.equal(hMissingRole.get('discordGateAvatarImg').hidden, true);
  assert.equal(hMissingRole.get('discordGateAvatarFallback').hidden, false);
  assert.equal(hMissingRole.get('discordGateAvatarFallback').textContent, '社');

  await hMissingRole.get('discordGateLogoutBtn').click();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, '/auth/discord/logout');
  assert.equal(requests[0].opts.method, 'POST');
  assert.equal(requests[0].opts.credentials, 'same-origin');
  assert.equal(hMissingRole.reloads(), 1);
});

test('Discord auth verified status bar seals dp pass, never leaks pass to draft/export, supports rotate-pass confirmation & nickname autofill', async () => {
  const srv = await getTestServerKeys();
  const requests = [];
  const initialPass = 'dp1.eyJ1IjoiMTIzIiwidiI6MX0.sig1';
  const rotatedPass = 'dp1.eyJ1IjoiMTIzIiwidiI6Mn0.sig2';
  const longDiscordName = '社区超级无敌可爱爱丽丝一二三四五六七八九十甲乙丙丁戊己庚辛壬癸超过三十二字';
  assert.ok(Array.from(longDiscordName).length > 32);

  const h = mount(sample(srv.publicKeyStr), async (url, opts) => {
    requests.push({ url, opts });
    if (url === '/auth/discord/rotate-pass') {
      return {
        ok: true,
        status: 200,
        json: async () => ({ pass: rotatedPass, token_version: 2, pass_issued_at: 1700050000, expires_at: 0 }),
      };
    }
    if (url === '/auth/discord/logout') {
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    }
    if (url === '/credentials') {
      return {
        ok: true,
        status: 200,
        body: {
          getReader() {
            let sent = false;
            return {
              async read() {
                if (sent) return { done: true, value: undefined };
                sent = true;
                return { done: false, value: new TextEncoder().encode('{"ok":true}\n') };
              },
              async cancel() {},
            };
          },
        },
      };
    }
    throw Error('unexpected fetch: ' + url);
  }, {
    appearance: {
      default_server_url: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      nickname_binding_enabled: true,
      discord_auth: {
        enabled: true,
        authenticated: true,
        verified: true,
        login_url: '/auth/discord/login?return_to=%2Fcredentials',
        require_on_nickname_binding: true,
        pass: initialPass,
        user: {
          id: '123456789012345678',
          username: 'alice',
          global_name: 'Alice',
          guild_nick: '社区爱丽丝',
          display_name: longDiscordName,
          avatar_url: 'https://cdn.discordapp.com/avatars/123/abc.png',
          verified_at: 1700000000,
          pass_issued_at: 1700000000,
          expires_at: 1702592000,
          token_version: 1,
        },
      },
    },
  });

  // Status bar renders user identity, expiry date, renew inline button and rotate-pass button near generate
  assert.equal(h.get('discordGateCard').hidden, true);
  assert.equal(h.get('builder').hidden, false);
  assert.equal(h.get('discordStatusBar').hidden, false);
  assert.equal(h.get('discordRotatePassBtn').hidden, false);
  assert.equal(h.get('discordDisplayName').textContent, longDiscordName);
  assert.equal(h.get('discordUsername').textContent, '@alice');
  assert.match(h.get('discordExpiry').textContent, /^代理密码有效期至 \d{4}-\d{2}-\d{2} \d{2}:\d{2}（UTC\+8）$/);
  assert.equal(h.get('discordRenewBtn').href, '/auth/discord/login?return_to=%2Fcredentials');
  assert.match(h.get('rotatePassIssuedInfo').textContent, /^当前的代理密码起效于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}（UTC\+8）$/);

  // 1. Submitting form embeds initialPass into encrypted vxe1. payload without leaking to localStorage or exported JSON
  await h.get('builder').events.submit({ preventDefault() {} });
  assert.ok(h.get('password').value.startsWith('vxe1.'));
  const unsealed1 = await unsealBundle(srv.keyPair, srv.rawPub, h.get('password').value);
  assert.equal(unsealed1.dp, initialPass);

  const savedRaw = h.local.getItem(builder.STORAGE_KEY);
  assert.ok(savedRaw && !savedRaw.includes(initialPass) && !savedRaw.includes('discord_pass'));
  const exportedStr = builder.exportDraft({ ...sample(srv.publicKeyStr), discord_pass: initialPass });
  assert.ok(!exportedStr.includes(initialPass) && !exportedStr.includes('discord_pass'));

  // 2. Rotate-pass opens confirmation dialog; cancel keeps old output untouched
  h.get('discordRotatePassBtn').click();
  assert.equal(h.get('rotatePassDialog').open, true);
  h.get('rotatePassCancel').click();
  assert.equal(h.get('rotatePassDialog').open, false);
  assert.equal(requests.length, 0);
  assert.ok(h.get('password').value.startsWith('vxe1.'));

  // 3. Confirming rotate-pass calls POST /auth/discord/rotate-pass, clears old outputs, updates version/expiry/pass
  h.get('discordRotatePassBtn').click();
  await h.get('rotatePassConfirm').click();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, '/auth/discord/rotate-pass');
  assert.equal(requests[0].opts.method, 'POST');
  assert.equal(requests[0].opts.credentials, 'same-origin');
  assert.equal(h.get('rotatePassDialog').open, false);
  assert.equal(h.get('password').value, '');
  assert.equal(h.get('proxyURL').value, '');
  assert.equal(h.get('copyPassword').disabled, true);
  assert.equal(h.get('copyURL').disabled, true);
  assert.equal(h.get('discordExpiry').textContent, '代理密码长期有效');
  assert.match(h.get('rotatePassIssuedInfo').textContent, /^当前的代理密码起效于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}（UTC\+8）$/);
  assert.match(h.get('discordStatusNotice').textContent, /重新点击「生成接入配置」/);

  // 4. Regenerating bundle now seals the rotatedPass
  await h.get('builder').events.submit({ preventDefault() {} });
  const unsealed2 = await unsealBundle(srv.keyPair, srv.rawPub, h.get('password').value);
  assert.equal(unsealed2.dp, rotatedPass);

  // 5. Nickname modal shows one-click Discord display_name autofill truncated to 32 runes and sends same-origin + rotatedPass
  const nickOpen = h.get('accounts').children[0].querySelector('.nickname-open');
  nickOpen.click();
  assert.equal(h.get('fillDiscordNicknameBtn').hidden, false);
  assert.equal(h.get('nicknameInput').value, '');
  h.get('fillDiscordNicknameBtn').click();
  assert.equal(Array.from(h.get('nicknameInput').value).length, 32);
  assert.equal(h.get('nicknameInput').value, Array.from(longDiscordName).slice(0, 32).join(''));

  await h.get('nicknameVerify').click();
  const nickReq = requests.find(r => r.url === '/credentials');
  assert.ok(nickReq, 'must submit POST /credentials');
  assert.equal(nickReq.opts.credentials, 'same-origin');
  const nickPayload = JSON.parse(nickReq.opts.body);
  assert.equal(nickPayload.nickname, Array.from(longDiscordName).slice(0, 32).join(''));
  const nickUnsealed = await unsealBundle(srv.keyPair, srv.rawPub, nickPayload.bundle);
  assert.equal(nickUnsealed.dp, rotatedPass);

  // 6. Logout button calls POST /auth/discord/logout and triggers reload
  await h.get('discordLogoutBtn').click();
  const logoutReq = requests.find(r => r.url === '/auth/discord/logout');
  assert.ok(logoutReq);
  assert.equal(logoutReq.opts.credentials, 'same-origin');
  assert.equal(h.reloads(), 1);

  // 7. CSP static hygiene audit on credential-builder.html
  const html = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/credential-builder.html'), 'utf8');
  assert.doesNotMatch(html, /\son[a-z]+\s*=/i, 'HTML must not contain inline event handlers under strict CSP');
  assert.doesNotMatch(html, /<form[^>]*\saction=/i, 'HTML must not set form action under form-action none CSP');
  assert.ok(html.includes('id="discordGateCard"'));
  assert.ok(html.includes('<span id="discordGatePill" class="discord-gate-pill">尚未登录</span>'));
  assert.ok(html.includes('<h2 id="discordGateTitle">需要 Discord 登录验证</h2>'));
  assert.ok(html.includes('<span id="discordGateLoginText">使用 Discord 登录</span>'));
  assert.ok(html.includes('id="discordStatusBar"'));
  assert.ok(html.includes('id="rotatePassDialog"'));
  assert.ok(html.includes('id="fillDiscordNicknameBtn"'));
});

test('credential page hides .public-header and centers <main> when gate active and show_header_when_unauthenticated is false', async () => {
  const srv = await getTestServerKeys();

  // 1. Unverified + show_header_when_unauthenticated=false -> header hidden, main centered
  const hHidden = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://example.test',
      discord_auth: {
        enabled: true,
        authenticated: false,
        verified: false,
        show_header_when_unauthenticated: false,
        reason_code: 'not_logged_in',
        login_url: '/auth/discord/login?return_to=%2Fcredentials',
      },
    },
  });
  assert.equal(hHidden.headerEl.hidden, true);
  assert.equal(hHidden.mainEl.classList.contains('discord-gate-centered'), true);

  // 2. Unverified + show_header_when_unauthenticated=true (default) -> header visible, not centered
  const hVisible = mount(null, undefined, {
    appearance: {
      default_server_url: 'https://example.test',
      discord_auth: {
        enabled: true,
        authenticated: false,
        verified: false,
        reason_code: 'not_logged_in',
      },
    },
  });
  assert.equal(hVisible.headerEl.hidden, false);
  assert.equal(hVisible.mainEl.classList.contains('discord-gate-centered'), false);

  // 3. Verified with show_header_when_unauthenticated=false -> restores header; 401 rotate-pass re-hides & centers
  const hVerified = mount(sample(srv.publicKeyStr), async (url) => {
    if (url === '/auth/discord/rotate-pass') {
      return {
        ok: false,
        status: 401,
        json: async () => ({ error: { code: 'discord_auth_required', reason_code: 'session_expired', message: '会话已过期' } }),
      };
    }
    throw Error('unexpected fetch: ' + url);
  }, {
    appearance: {
      default_server_url: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      discord_auth: {
        enabled: true,
        authenticated: true,
        verified: true,
        show_header_when_unauthenticated: false,
        pass: 'dp1.valid.sig',
        user: { id: '123', username: 'alice', display_name: 'Alice' },
      },
    },
  });
  assert.equal(hVerified.headerEl.hidden, false);
  assert.equal(hVerified.mainEl.classList.contains('discord-gate-centered'), false);

  hVerified.get('discordRotatePassBtn').click();
  await hVerified.get('rotatePassConfirm').click();
  assert.equal(hVerified.get('discordGateCard').hidden, false);
  assert.equal(hVerified.headerEl.hidden, true);
  assert.equal(hVerified.mainEl.classList.contains('discord-gate-centered'), true);
});

test('credential page formats Discord pass issued_at and expires_at using server-configured timezone & label', async () => {
  const srv = await getTestServerKeys();
  const issuedSec = Math.floor(Date.UTC(2026, 0, 15, 17, 30, 0) / 1000);  // 2026-01-15 12:30 EST (UTC-5)
  const expiresSec = Math.floor(Date.UTC(2026, 0, 22, 17, 45, 0) / 1000); // 2026-01-22 12:45 EST (UTC-5)
  const h = mount(sample(srv.publicKeyStr), undefined, {
    appearance: {
      default_server_url: 'https://example.test:54088',
      public_key: srv.publicKeyStr,
      timezone: 'America/New_York',
      timezone_label: 'UTC-5',
      discord_auth: {
        enabled: true,
        authenticated: true,
        verified: true,
        pass: 'dp1.valid.sig',
        user: {
          id: '123',
          username: 'nyuser',
          display_name: 'NY User',
          pass_issued_at: issuedSec,
          expires_at: expiresSec,
        },
      },
    },
  });
  assert.equal(h.get('discordExpiry').textContent, '代理密码有效期至 2026-01-22 12:45（UTC-5）');
  assert.equal(h.get('rotatePassIssuedInfo').textContent, '当前的代理密码起效于 2026-01-15 12:30（UTC-5）');
});
