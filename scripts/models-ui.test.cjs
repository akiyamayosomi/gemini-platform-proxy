const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const assetsDir = path.join(__dirname, '../internal/infra/admin/assets');
const pageModelsSource = fs.readFileSync(path.join(assetsDir, 'page-models.js'), 'utf8');
const pageEngineSource = fs.readFileSync(path.join(assetsDir, 'page-engine.js'), 'utf8');
const apiSource = fs.readFileSync(path.join(assetsDir, 'api.js'), 'utf8');
const adminSource = fs.readFileSync(path.join(assetsDir, 'admin.js'), 'utf8');
const utilsSource = fs.readFileSync(path.join(assetsDir, 'utils.js'), 'utf8');
const htmlSource = fs.readFileSync(path.join(assetsDir, 'admin.html'), 'utf8');

function escapeHTML(value) {
  return String(value).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
  }[c]));
}

function makeBuiltinFixture() {
  return {
    'gemini-4-argon': {
      family: 'text',
      input_token_limit: 1048576,
      max_output_tokens: 1048576,
      allow_temperature: false,
      max_temperature: 0,
      default_temperature: null,
      allow_top_p: false,
      max_top_p: 0,
      default_top_p: null,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'level',
      max_thinking_budget: 0,
      allowed_levels: ['LOW', 'MEDIUM', 'HIGH'],
      allow_search: true,
      search_auto_bind_maps: true,
      search_web_and_image: false,
      allow_code_execution: true,
      supports_tools: true,
      supports_system: true,
      native_tool_protocol: true,
      thought_signature_fallback: true,
      supports_argument_stream: true,
      convert_trailing_prefill: true,
      reject_explicit_cache: true,
      global_endpoint_only: false,
      express_attempt_wait_sec: 0,
    },
    'gemini-3.1-flash-image': {
      family: 'image',
      input_token_limit: 1048576,
      max_output_tokens: 32768,
      allow_temperature: true,
      max_temperature: 2.0,
      default_temperature: 1.0,
      allow_top_p: true,
      max_top_p: 1.0,
      default_top_p: 0.95,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'level',
      max_thinking_budget: 0,
      allowed_levels: ['MINIMAL', 'HIGH'],
      allow_search: true,
      search_auto_bind_maps: false,
      search_web_and_image: true,
      allow_code_execution: false,
      supports_tools: false,
      supports_system: true,
      native_tool_protocol: false,
      supports_argument_stream: false,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: false,
      express_attempt_wait_sec: 0,
      supported_sizes: ['512', '1K', '2K', '4K'],
      supported_ratios: ['auto', '1:1', '3:2', '16:9'],
      supported_mimes: ['image/png', 'image/jpeg'],
      default_size: '1K',
      default_ratio: 'auto',
      allow_auto_ratio: true,
      hybrid_text_image: true,
    },
    'gemini-3.1-flash-tts-preview': {
      family: 'audio',
      input_token_limit: 1048576,
      max_output_tokens: 65536,
      allow_temperature: false,
      allow_top_p: false,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'none',
      allow_search: false,
      search_auto_bind_maps: false,
      search_web_and_image: false,
      allow_code_execution: false,
      supports_tools: false,
      supports_system: false,
      native_tool_protocol: false,
      supports_argument_stream: false,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: false,
    },
  };
}

function createHarness(opts = {}) {
  const builtinSpecs = opts.builtinSpecs || makeBuiltinFixture();
  const initialModels = opts.models || ['gemini-4-argon', 'gemini-3.1-flash-image', 'gemini-3.1-flash-tts-preview'];
  const initialAlias = opts.aliasMap || { argon: 'gemini-4-argon' };
  const initialSpecs = opts.specs || {};
  const initialSettings = opts.settings || {
    force_max_output_tokens: false,
    default_thinking_level: '自动',
    default_image_size: '1K',
    default_response_modalities: '图文',
  };

  let serverState = {
    models: initialModels.slice(),
    alias_map: { ...initialAlias },
    specs: JSON.parse(JSON.stringify(initialSpecs)),
    variant_switches: {
      fake_stream: true,
      anti_truncate: true,
      search: true,
      anti_truncate_search: true,
      ...(opts.variant_switches || {}),
    },
  };
  let serverSettings = JSON.parse(JSON.stringify(initialSettings));

  const putModelsCalls = [];
  const putSettingsCalls = [];
  const toasts = [];
  const elements = new Map();
  const dirtyRegistrations = {};

  function makeEl(id) {
    const classes = new Set();
    return {
      id,
      value: '',
      checked: false,
      innerHTML: '',
      textContent: '',
      dataset: {},
      style: {},
      classList: {
        add(c) { classes.add(c); },
        remove(c) { classes.delete(c); },
        contains(c) { return classes.has(c); },
        toggle(c, force) {
          if (force === undefined) {
            if (classes.has(c)) classes.delete(c);
            else classes.add(c);
          } else if (force) classes.add(c);
          else classes.delete(c);
        },
      },
      addEventListener() {},
      querySelectorAll() { return []; },
      setAttribute() {},
      focus() {},
    };
  }

  function getEl(selector) {
    const id = selector.startsWith('#') ? selector.slice(1) : selector;
    if (opts.customElements && Object.prototype.hasOwnProperty.call(opts.customElements, id)) {
      return opts.customElements[id];
    }
    if (!elements.has(id)) elements.set(id, makeEl(id));
    return elements.get(id);
  }

  const tabButtons = ['specs', 'prices'].map((mtab) => {
    const btn = makeEl('tab_' + mtab);
    btn.dataset = { mtab };
    return btn;
  });
  const engineTabButtons = ['race', 'policy', 'limits', 'headers'].map((etab) => {
    const btn = makeEl('etab_' + etab);
    btn.dataset = { etab };
    return btn;
  });
  const policySubButtons = ['normal', 'takeover'].map((policysub) => {
    const btn = makeEl('policysub_' + policysub);
    btn.dataset = { policysub };
    return btn;
  });

  const windowObj = {
    location: { origin: 'https://panel.example.test' },
    hasUnsavedModels: false,
    hasUnsavedEngine: false,
    hasUnsavedPolicy: false,
    hasUnsavedFingerprint: false,
    addEventListener() {},
  };

  let settingsGetCount = 0;

  const ctx = vm.createContext({
    $: (sel) => getEl(sel),
    esc: escapeHTML,
    toast(msg, type) { toasts.push({ msg, type: type || 'info' }); },
    window: windowObj,
    AdminDirty: {
      register(page, handler) { dirtyRegistrations[page] = handler; },
      syncBar() {},
    },
    document: {
      querySelectorAll(sel) {
        if (sel === '#page-models .models-tab') return tabButtons;
        if (sel === '[data-etab]') return engineTabButtons;
        if (sel === '[data-policysub]') return policySubButtons;
        return [];
      },
      addEventListener() {},
    },
    API: {
      express: {
        async getSettings() {
          return {
            winner_timeout_seconds: 0,
            stream_heartbeat_seconds: 5,
            settings: {
              locations: ['global'],
              retry_interval_seconds: 3,
              switch_after_429: 3,
              attempt_wait_timeout_seconds: 600,
              stream_idle_timeout_seconds: 600,
              response_idle_timeout_seconds: 1200,
              exit_cooldown_seconds: 60,
              upstream_header_mode: 'forward',
            },
          };
        },
        async putSettings() { return { ok: true }; },
      },
      models: {
        async get() {
          const effective = { ...JSON.parse(JSON.stringify(builtinSpecs)) };
          Object.entries(serverState.specs).forEach(([k, v]) => {
            effective[k] = JSON.parse(JSON.stringify(v));
          });
          return {
            models: serverState.models.slice(),
            alias_map: { ...serverState.alias_map },
            specs: JSON.parse(JSON.stringify(serverState.specs)),
            builtin_specs: JSON.parse(JSON.stringify(builtinSpecs)),
            effective_specs: effective,
            presets: opts.presets || undefined,
            variant_switches: { ...serverState.variant_switches },
          };
        },
        async put(models, alias_map, specs, variant_switches) {
          putModelsCalls.push({
            models: JSON.parse(JSON.stringify(models)),
            alias_map: JSON.parse(JSON.stringify(alias_map)),
            specs: specs === undefined ? undefined : JSON.parse(JSON.stringify(specs)),
            variant_switches: variant_switches === undefined ? undefined : JSON.parse(JSON.stringify(variant_switches)),
          });
          serverState = {
            models: JSON.parse(JSON.stringify(models)),
            alias_map: JSON.parse(JSON.stringify(alias_map)),
            specs: specs === undefined ? serverState.specs : JSON.parse(JSON.stringify(specs)),
            variant_switches: variant_switches === undefined ? serverState.variant_switches : JSON.parse(JSON.stringify(variant_switches)),
          };
          return { ok: true };
        },
      },
      settings: {
        async get() {
          settingsGetCount++;
          const out = { settings: JSON.parse(JSON.stringify(serverSettings)) };
          if (opts.takeoverRecommended !== undefined) {
            out.takeover_mode_recommended = JSON.parse(JSON.stringify(opts.takeoverRecommended));
          }
          return out;
        },
        async put(updates) {
          putSettingsCalls.push(JSON.parse(JSON.stringify(updates)));
          serverSettings = { ...serverSettings, ...JSON.parse(JSON.stringify(updates)) };
          return { ok: true };
        },
      },
    },
  });

  vm.runInContext(pageEngineSource, ctx);
  vm.runInContext(pageModelsSource, ctx);
  return {
    ctx,
    getEl,
    windowObj,
    putModelsCalls,
    putSettingsCalls,
    toasts,
    tabButtons,
    engineTabButtons,
    policySubButtons,
    dirtyRegistrations,
    getSettingsGetCount: () => settingsGetCount,
  };
}

test('loads models workbench with 2 sub-tabs (policy migrated to engine, raw tab removed), single-column toggles, and 1:1 unique alias input', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  assert.equal(h.windowObj.hasUnsavedModels, false);
  const catalogHtml = h.getEl('modelsCatalogList').innerHTML;
  assert.match(catalogHtml, /gemini-4-argon/);
  assert.match(catalogHtml, /gemini-3\.1-flash-image/);
  assert.match(catalogHtml, /gemini-3\.1-flash-tts-preview/);
  assert.match(catalogHtml, /1M 输出 · Level · 别名:argon/);

  const pillsHtml = h.getEl('modelsFamilyPills').innerHTML;
  assert.match(pillsHtml, /全部 3/);
  assert.match(pillsHtml, /文本 1/);
  assert.match(pillsHtml, /图像 1/);
  assert.match(pillsHtml, /音频 1/);

  const editorHtml = h.getEl('modelSpecEditor').innerHTML;
  assert.match(editorHtml, /id="modelAliasInput"/);
  assert.match(editorHtml, /value="argon"/);
  assert.match(editorHtml, /独立排队超时（秒，仅流式生效，填 0 沿用全局默认）/);
  assert.ok(editorHtml.indexOf('spec_express_attempt_wait_sec') < editorHtml.indexOf('2. 采样参数控制'), 'per-model queue timeout must be prominently placed in section 1');
  assert.match(editorHtml, /spec_global_endpoint_only/);
  assert.match(editorHtml, /spec_search_auto_bind_maps/);
  assert.match(editorHtml, /spec_convert_trailing_prefill/);
  assert.match(editorHtml, /上下文底部 Model 消息转为 User 消息/);
  assert.match(editorHtml, /将对话末尾的 model 消息转为 user 消息。/);
  assert.doesNotMatch(editorHtml, /末尾 Prefill/);
  assert.doesNotMatch(editorHtml, /未闭合/);
  assert.match(editorHtml, /spec_reject_explicit_cache/);
  assert.match(editorHtml, /spec_express_attempt_wait_sec/);
  assert.match(editorHtml, /class="toggle-stack/);
  assert.doesNotMatch(editorHtml, /specSectionImage/, 'text model should not show image-only section');
});

test('filters catalog by family and search query (ID and unique alias)', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  h.ctx.setModelFamilyFilter('image');
  let html = h.getEl('modelsCatalogList').innerHTML;
  assert.match(html, /gemini-3\.1-flash-image/);
  assert.doesNotMatch(html, /gemini-4-argon/);

  h.ctx.setModelFamilyFilter('audio');
  html = h.getEl('modelsCatalogList').innerHTML;
  assert.match(html, /gemini-3\.1-flash-tts-preview/);

  h.ctx.setModelFamilyFilter('all');
  h.ctx.setModelSearchQuery('argon');
  html = h.getEl('modelsCatalogList').innerHTML;
  assert.match(html, /gemini-4-argon/);
  assert.doesNotMatch(html, /gemini-3\.1-flash-image/);
});

test('supports 8K image resolution, global_endpoint_only flag, and gemini-nano-banana-3 preset', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  const added = h.ctx.confirmAddModel('my-nb3-custom', 'nano_banana_3', true);
  assert.equal(added, true);
  assert.equal(h.windowObj.hasUnsavedModels, true);

  const editorHtml = h.getEl('modelSpecEditor').innerHTML;
  assert.match(editorHtml, /specSectionImage/);
  assert.match(editorHtml, /value="8K"/);
  assert.match(editorHtml, /仅限 Global 端点/);

  assert.equal(h.ctx.setSelectedModelAlias('NanoBanana3'), true);
  const savedOk = await h.ctx.saveModels();
  assert.equal(savedOk, true);
  assert.equal(h.putModelsCalls.length, 1);

  const req = h.putModelsCalls[0];
  assert.ok(req.models.includes('my-nb3-custom'));
  assert.equal(req.alias_map.NanoBanana3, 'my-nb3-custom');
  const nb3 = req.specs['my-nb3-custom'];
  assert.equal(nb3.family, 'image');
  assert.equal(nb3.global_endpoint_only, true);
  assert.equal(nb3.input_token_limit, 131072);
  assert.equal(nb3.max_output_tokens, 65536);
  assert.equal(nb3.allow_temperature, false);
  assert.ok(nb3.supported_sizes.includes('8K'));
  assert.equal(Object.hasOwn(req.specs, 'gemini-4-argon'), false, 'unmodified builtin models must stay out of specs');
});

test('enforces 1:1 unique whitespace-free alias validation and blocks conflicting or spaced aliases', async () => {
  const h = createHarness({
    aliasMap: { argon: 'gemini-4-argon', flashimg: 'gemini-3.1-flash-image' },
  });
  await h.ctx.loadModels();

  h.ctx.selectModel('gemini-4-argon');

  // 1. Replacing alias overwrites previous alias for the same model (strict 1:1)
  assert.equal(h.ctx.setSelectedModelAlias('ArgonV4'), true);
  await h.ctx.saveModels();
  assert.deepEqual(h.putModelsCalls[0].alias_map, {
    ArgonV4: 'gemini-4-argon',
    flashimg: 'gemini-3.1-flash-image',
  });

  // 2. Whitespace in alias is rejected both inline and before save
  assert.equal(h.ctx.setSelectedModelAlias('Argon V4'), false);
  assert.match(h.getEl('modelAliasErr').textContent, /空白字符/);
  assert.equal(await h.ctx.saveModels(), false);
  assert.equal(h.putModelsCalls.length, 1);

  // 3. Collision with another model's alias is rejected
  assert.equal(h.ctx.setSelectedModelAlias('flashimg'), false);
  assert.match(h.getEl('modelAliasErr').textContent, /占用/);
  assert.equal(await h.ctx.saveModels(), false);

  // 4. Collision with an existing model ID is rejected
  assert.equal(h.ctx.setSelectedModelAlias('gemini-3.1-flash-image'), false);
  assert.match(h.getEl('modelAliasErr').textContent, /重复/);

  // 5. Clearing alias removes mapping cleanly
  assert.equal(h.ctx.setSelectedModelAlias(''), true);
  assert.equal(h.getEl('modelAliasErr').textContent, '');
  assert.equal(await h.ctx.saveModels(), true);
  assert.deepEqual(h.putModelsCalls[1].alias_map, {
    flashimg: 'gemini-3.1-flash-image',
  });
});

test('edits builtin model spec fields (including convert_trailing_prefill & global_endpoint_only) and omits key when reset', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  h.ctx.selectModel('gemini-4-argon');
  h.ctx.updateSelectedSpecField('thought_signature_fallback', false);
  h.ctx.updateSelectedSpecField('search_auto_bind_maps', false);
  h.ctx.updateSelectedSpecField('convert_trailing_prefill', false);
  h.ctx.updateSelectedSpecField('global_endpoint_only', true);
  h.ctx.updateSelectedSpecField('express_attempt_wait_sec', 300);

  assert.equal(h.windowObj.hasUnsavedModels, true);
  assert.match(h.getEl('modelsCatalogList').innerHTML, /排队 300s/, 'sidebar model card shows queue timeout badge when > 0');
  await h.ctx.saveModels();
  assert.equal(h.putModelsCalls.length, 1);
  assert.equal(h.putModelsCalls[0].specs['gemini-4-argon'].search_auto_bind_maps, false);
  assert.equal(h.putModelsCalls[0].specs['gemini-4-argon'].thought_signature_fallback, false);
  assert.equal(h.putModelsCalls[0].specs['gemini-4-argon'].convert_trailing_prefill, false);
  assert.equal(h.putModelsCalls[0].specs['gemini-4-argon'].global_endpoint_only, true);
  assert.equal(h.putModelsCalls[0].specs['gemini-4-argon'].express_attempt_wait_sec, 300);

  const resetOk = h.ctx.resetSelectedModelSpec();
  assert.equal(resetOk, true);
  assert.doesNotMatch(h.getEl('modelsCatalogList').innerHTML, /排队 300s/, 'resetting to 0 hides queue timeout badge');
  await h.ctx.saveModels();
  assert.equal(h.putModelsCalls.length, 2);
  assert.deepEqual(h.putModelsCalls[1].specs, {}, 'reset builtin model must be removed from specs payload');
});

test('clones model and deletes custom model (including its alias) while protecting builtin models', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  h.ctx.selectModel('gemini-4-argon');
  assert.equal(h.ctx.deleteSelectedModel(), false, 'builtin model must not be deleted');

  assert.equal(h.ctx.cloneSelectedModel('gemini-4-argon-lab'), true);
  assert.equal(h.ctx.setSelectedModelAlias('lab'), true);
  assert.equal(h.ctx.deleteSelectedModel(), true);

  await h.ctx.saveModels();
  assert.ok(!h.putModelsCalls[0].models.includes('gemini-4-argon-lab'));
  assert.ok(!('lab' in h.putModelsCalls[0].alias_map));
});

test('engine default policy tab lazy-loads on switchEngineTab(policy), renders output/image defaults, takeover_mode, safety_settings, forced_tool, and integrates with AdminDirty engine handler', async () => {
  const policyValues = {
    mp_force_max_output_tokens: { checked: true },
    mp_force_return_thoughts: { checked: true },
    mp_strip_trailing_thoughts: { checked: true },
    mp_inject_stream_tool_args: { checked: true },
    mp_default_thinking_level: { value: '高' },
    mp_non_stream_mode: { value: 'upstream_stream' },
    mp_unsupported_thinking_policy: { value: 'default' },
    mp_mixed_tools_policy: { value: 'strip_external' },
    mp_anti_truncate_other_tools_policy: { value: 'error' },
    mp_error_response_mode: { value: 'chat_reply' },
    mp_default_image_size: { value: '8K' },
    mp_default_response_modalities: { value: '仅图片' },
    mp_safety_settings_mode: { value: 'merge' },
    mp_safety_HARM_CATEGORY_HATE_SPEECH: { value: 'OFF' },
    mp_safety_HARM_CATEGORY_DANGEROUS_CONTENT: { value: 'BLOCK_NONE' },
    mp_safety_HARM_CATEGORY_SEXUALLY_EXPLICIT: { value: 'OFF' },
    mp_safety_HARM_CATEGORY_HARASSMENT: { value: 'OFF' },
    mp_safety_HARM_CATEGORY_JAILBREAK: { value: 'OFF' },
    mp_forced_tool_name: { value: 'custom_emit_' },
    mp_forced_tool_random_suffix: { checked: false },
    mp_forced_tool_prompt_enabled: { checked: true },
    mp_forced_tool_description: { value: '自定义工具描述' },
    mp_forced_tool_prompt: { value: '请调用 {{tool_name}}' },
  };

  const h = createHarness();
  await h.ctx.loadEngineCenter();
  assert.equal(h.getEl('engineTabPolicy').classList.contains('hidden'), true);
  assert.equal(h.getEl('modelsPolicyForm').innerHTML, '', 'policy panel must lazily load only when entering policy tab');

  h.ctx.switchEngineTab('policy');
  await new Promise(setImmediate);
  assert.equal(h.getEl('engineTabPolicy').classList.contains('hidden'), false);
  assert.equal(h.getEl('engineTabRace').classList.contains('hidden'), true);
  for (const [id, patch] of Object.entries(policyValues)) {
    Object.assign(h.getEl(id), patch);
  }

  const policyHtml = h.getEl('modelsPolicyForm').innerHTML;
  assert.match(policyHtml, /data-policysub="normal"/);
  assert.match(policyHtml, /data-policysub="takeover"/);
  assert.match(policyHtml, /接管模式（\/takeover-mode）/);
  assert.match(policyHtml, /从常规策略复制/);
  assert.match(policyHtml, /一键填入推荐预设/);
  assert.doesNotMatch(policyHtml, /傻瓜/, 'policy UI must never contain forbidden word');
  assert.match(policyHtml, /id="mp_force_max_output_tokens"/);
  assert.match(policyHtml, /id="mp_force_return_thoughts"/);
  assert.match(policyHtml, /id="mp_strip_trailing_thoughts"/);
  assert.match(policyHtml, /id="mp_inject_stream_tool_args"/);
  assert.match(policyHtml, /id="tm_inject_stream_tool_args"/);
  assert.match(policyHtml, /纯外部工具时自动注入流式工具参数/);
  assert.match(policyHtml, /<option value="error"[^>]*>直接返回报错（HTTP 400）<\/option>/);
  assert.match(policyHtml, /id="mp_default_thinking_level"/);
  assert.match(policyHtml, /id="mp_non_stream_mode"/);
  assert.match(policyHtml, /id="mp_unsupported_thinking_policy"/);
  assert.match(policyHtml, /id="mp_mixed_tools_policy"/);
  assert.match(policyHtml, /id="mp_anti_truncate_other_tools_policy"/);
  assert.match(policyHtml, /id="mp_error_response_mode"/);
  assert.match(policyHtml, /id="tm_error_response_mode"/);
  assert.match(policyHtml, /错误响应形式（error_response_mode）/);
  assert.match(policyHtml, /<option value="standard"[^>]*>标准 HTTP 错误（默认）<\/option>/);
  assert.match(policyHtml, /<option value="auth_chat_reply"[^>]*>仅认证引导用聊天回复<\/option>/);
  assert.match(policyHtml, /<option value="chat_reply"[^>]*>全部使用聊天回复（HTTP 200）<\/option>/);
  assert.match(policyHtml, /仅对对话生成接口生效，\/express\/no 始终保持标准 HTTP 状态码，后台统计始终记录真实失败状态/);
  assert.match(policyHtml, /id="mp_default_image_size"/);
  assert.match(policyHtml, /<option value="8K"/);
  assert.match(policyHtml, /id="mp_default_response_modalities"/);
  assert.match(policyHtml, /id="mp_safety_settings_mode"/);
  assert.match(policyHtml, /id="mp_safety_HARM_CATEGORY_HATE_SPEECH"/);
  assert.match(policyHtml, /id="mp_safety_HARM_CATEGORY_JAILBREAK"/);
  assert.doesNotMatch(policyHtml, /HARM_CATEGORY_CIVIC_INTEGRITY/, 'deprecated CIVIC_INTEGRITY must not be offered');
  assert.match(policyHtml, /id="mp_forced_tool_name"/);
  assert.match(policyHtml, /id="mp_forced_tool_random_suffix"/);
  assert.match(policyHtml, /id="mp_forced_tool_prompt_enabled"/);
  assert.match(policyHtml, /id="mp_forced_tool_description"/);
  assert.match(policyHtml, /id="mp_forced_tool_prompt"/);
  assert.doesNotMatch(policyHtml, /trailing_model_fix/);
  assert.doesNotMatch(policyHtml, /forced_tool_call_mode/, 'retired global forced_tool_call_mode must remain absent');
  assert.doesNotMatch(policyHtml, /id="btnSaveModelPolicy"/, 'policy save is unified into top-right save bar');

  const ok = await h.ctx.saveModelPolicy();
  assert.equal(ok, true);
  assert.equal(h.putSettingsCalls.length, 1);
  const expectedDefaultTakeover = {
    force_max_output_tokens: true,
    force_return_thoughts: true,
    force_return_thoughts_gemini: false,
    strip_trailing_thoughts: true,
    default_thinking_level: '高',
    force_override_thinking: false,
    non_stream_mode: 'upstream_stream',
    unsupported_thinking_policy: 'default',
    ignore_client_sampling_params: true,
    strip_explicit_cache: true,
    mixed_tools_policy: 'disable_stream_args',
    anti_truncate_other_tools_policy: 'coexist',
    inject_stream_tool_args: false,
    force_anti_truncate: false,
    search_grounding_mode: 'keep',
    strip_external_tools: false,
    strip_structured_output: false,
    safety_settings_mode: 'replace',
    safety_settings: {
      HARM_CATEGORY_HATE_SPEECH: 'OFF',
      HARM_CATEGORY_DANGEROUS_CONTENT: 'OFF',
      HARM_CATEGORY_SEXUALLY_EXPLICIT: 'OFF',
      HARM_CATEGORY_HARASSMENT: 'OFF',
    },
    default_image_size: '4K',
    default_response_modalities: '图文',
    force_thought_signature_fallback: true,
    force_convert_trailing_prefill: true,
    force_convert_trailing_system: false,
    queue_timeout_seconds: 0,
    priority_headers_mode: 'keep',
    error_response_mode: 'standard',
    keyword_block_enabled: false,
    keyword_block_rules: '',
    keyword_block_mode: 'standard',
    keyword_block_message: '',
    max_input_tokens: 0,
    max_input_chars: 0,
    max_input_mode: 'standard',
    max_input_message: '',
    max_duration_seconds: 0,
    max_duration_mode: 'standard',
    max_duration_notice: '',
  };
  assert.deepEqual(h.putSettingsCalls[0], {
    force_max_output_tokens: true,
    force_return_thoughts: true,
    strip_trailing_thoughts: true,
    inject_stream_tool_args: true,
    force_convert_trailing_system: false,
    default_thinking_level: '高',
    non_stream_mode: 'upstream_stream',
    unsupported_thinking_policy: 'default',
    mixed_tools_policy: 'strip_external',
    anti_truncate_other_tools_policy: 'error',
    error_response_mode: 'chat_reply',
    default_image_size: '8K',
    default_response_modalities: '仅图片',
    safety_settings_mode: 'merge',
    safety_settings: {
      HARM_CATEGORY_HATE_SPEECH: 'OFF',
      HARM_CATEGORY_DANGEROUS_CONTENT: 'BLOCK_NONE',
      HARM_CATEGORY_SEXUALLY_EXPLICIT: 'OFF',
      HARM_CATEGORY_HARASSMENT: 'OFF',
      HARM_CATEGORY_JAILBREAK: 'OFF',
    },
    forced_tool_name: 'custom_emit_',
    forced_tool_random_suffix: false,
    forced_tool_prompt_enabled: true,
    forced_tool_description: '自定义工具描述',
    forced_tool_prompt: '请调用 {{tool_name}}',
    keyword_block_enabled: false,
    keyword_block_rules: '',
    keyword_block_mode: 'standard',
    keyword_block_message: '',
    max_input_tokens: 0,
    max_input_chars: 0,
    max_input_mode: 'standard',
    max_input_message: '',
    max_duration_seconds: 0,
    max_duration_mode: 'standard',
    max_duration_notice: '',
    takeover_mode: expectedDefaultTakeover,
  });

  // Empty settings fall back to global defaults: 中 / off / error / disable_stream_args / coexist / 4K / 图文 / standard
  const hDefault = createHarness({ settings: {} });
  await hDefault.ctx.loadEnginePolicy();
  const defPolicyHtml = hDefault.getEl('modelsPolicyForm').innerHTML;
  assert.match(defPolicyHtml, /<option value="中" selected>中<\/option>/);
  assert.match(defPolicyHtml, /<option value="4K" selected>4K<\/option>/);
  assert.match(defPolicyHtml, /<option value="图文" selected>图文<\/option>/);
  assert.match(defPolicyHtml, /<option value="replace" selected>/);
  assert.match(defPolicyHtml, /<option value="standard" selected>标准 HTTP 错误（默认）<\/option>/);
  assert.match(defPolicyHtml, /<option value="standard" selected>始终返回标准 HTTP 504 超时错误（默认）<\/option>/);
  assert.match(defPolicyHtml, /<option value="chat_reply_if_output" >仅曾输出过时 HTTP 200 正常收尾，否则返回应有错误<\/option>/);
  assert.match(defPolicyHtml, /<option value="chat_reply" >始终 HTTP 200 正常收尾并附加提示<\/option>/);
  assert.equal(hDefault.getEl('mp_max_duration_mode').value, 'standard');
  assert.equal(hDefault.getEl('tm_max_duration_mode').value, 'standard');
  assert.equal(await hDefault.ctx.saveModelPolicy(), true);
  assert.deepEqual(hDefault.putSettingsCalls[0], {
    force_max_output_tokens: false,
    force_return_thoughts: false,
    strip_trailing_thoughts: false,
    inject_stream_tool_args: false,
    force_convert_trailing_system: false,
    default_thinking_level: '中',
    non_stream_mode: 'off',
    unsupported_thinking_policy: 'error',
    mixed_tools_policy: 'disable_stream_args',
    anti_truncate_other_tools_policy: 'coexist',
    error_response_mode: 'standard',
    default_image_size: '4K',
    default_response_modalities: '图文',
    safety_settings_mode: 'replace',
    safety_settings: {
      HARM_CATEGORY_HATE_SPEECH: 'OFF',
      HARM_CATEGORY_DANGEROUS_CONTENT: 'OFF',
      HARM_CATEGORY_SEXUALLY_EXPLICIT: 'OFF',
      HARM_CATEGORY_HARASSMENT: 'OFF',
    },
    forced_tool_name: 'vertex_emit_',
    forced_tool_random_suffix: true,
    forced_tool_prompt_enabled: true,
    forced_tool_description: '把你要对用户说的全部内容原样、完整、逐字地放进 content 字段。不要总结、不要省略、不要改写、不要加任何前后缀或额外说明。content 字段的内容会直接展示给用户，调用之外不要输出任何内容。',
    forced_tool_prompt: '请只通过工具 {{tool_name}} 回复：把你需要对用户说的全部内容完整放进它的 content 参数，不要在工具调用之外输出任何文字。',
    keyword_block_enabled: false,
    keyword_block_rules: '',
    keyword_block_mode: 'standard',
    keyword_block_message: '',
    max_input_tokens: 0,
    max_input_chars: 0,
    max_input_mode: 'standard',
    max_input_message: '',
    max_duration_seconds: 0,
    max_duration_mode: 'standard',
    max_duration_notice: '',
    takeover_mode: expectedDefaultTakeover,
  });
});

test('takeover_mode sub-tab switches cleanly, copies shared fields from normal policy, applies server recommended preset, and validates queue_timeout_seconds', async () => {
  const serverRecommended = {
    force_max_output_tokens: true,
    force_return_thoughts: true,
    force_return_thoughts_gemini: true,
    strip_trailing_thoughts: true,
    default_thinking_level: '超高',
    force_override_thinking: true,
    non_stream_mode: 'fake_stream',
    unsupported_thinking_policy: 'remove',
    ignore_client_sampling_params: true,
    strip_explicit_cache: true,
    mixed_tools_policy: 'strip_builtin',
    anti_truncate_other_tools_policy: 'error',
    inject_stream_tool_args: false,
    force_anti_truncate: true,
    search_grounding_mode: 'force_on',
    strip_external_tools: false,
    strip_structured_output: true,
    safety_settings_mode: 'replace',
    safety_settings: {
      HARM_CATEGORY_HATE_SPEECH: 'OFF',
      HARM_CATEGORY_DANGEROUS_CONTENT: 'OFF',
      HARM_CATEGORY_SEXUALLY_EXPLICIT: 'OFF',
      HARM_CATEGORY_HARASSMENT: 'OFF',
      HARM_CATEGORY_JAILBREAK: 'OFF',
    },
    default_image_size: '2K',
    default_response_modalities: '仅图片',
    force_thought_signature_fallback: true,
    force_convert_trailing_prefill: true,
    force_convert_trailing_system: false,
    queue_timeout_seconds: 180,
    priority_headers_mode: 'force_off',
    error_response_mode: 'standard',
    keyword_block_enabled: false,
    keyword_block_rules: '',
    keyword_block_mode: 'standard',
    keyword_block_message: '',
    max_input_tokens: 0,
    max_input_chars: 0,
    max_input_mode: 'standard',
    max_input_message: '',
    max_duration_seconds: 0,
    max_duration_mode: 'standard',
    max_duration_notice: '',
  };

  const h = createHarness({
    settings: {
      force_max_output_tokens: false,
      force_return_thoughts: false,
      strip_trailing_thoughts: false,
      inject_stream_tool_args: true,
      force_convert_trailing_system: true,
      default_thinking_level: '低',
      non_stream_mode: 'stream',
      unsupported_thinking_policy: 'remove',
      mixed_tools_policy: 'error',
      anti_truncate_other_tools_policy: 'error',
      error_response_mode: 'auth_chat_reply',
      default_image_size: '1K',
      default_response_modalities: '仅图片',
      safety_settings_mode: 'merge',
      safety_settings: {
        HARM_CATEGORY_HATE_SPEECH: 'BLOCK_NONE',
        HARM_CATEGORY_DANGEROUS_CONTENT: 'OFF',
      },
      takeover_mode: {
        force_anti_truncate: true,
        queue_timeout_seconds: 90,
        priority_headers_mode: 'force_on',
        error_response_mode: 'chat_reply',
      },
    },
    takeoverRecommended: serverRecommended,
  });

  await h.ctx.loadEnginePolicy();
  assert.equal(h.getEl('tm_force_anti_truncate').checked, true);
  assert.equal(h.getEl('tm_queue_timeout_seconds').value, '90');
  assert.equal(h.getEl('tm_priority_headers_mode').value, 'force_on');
  assert.equal(h.getEl('tm_error_response_mode').value, 'chat_reply');

  // Sub-tab switch toggles hidden & aria-selected without marking dirty
  h.ctx.switchPolicySubTab('takeover');
  assert.equal(h.getEl('policySubNormal').classList.contains('hidden'), true);
  assert.equal(h.getEl('policySubTakeover').classList.contains('hidden'), false);
  assert.equal(h.windowObj.hasUnsavedPolicy, false);
  assert.equal(h.windowObj.hasUnsavedEngine, false);
  assert.equal(h.windowObj.hasUnsavedModels, false);

  // Copy shared fields from normal policy preserves takeover-only flags and marks engine/policy dirty (NOT models)
  h.ctx.copyNormalPolicyToTakeover();
  assert.equal(h.windowObj.hasUnsavedPolicy, true);
  assert.equal(h.windowObj.hasUnsavedEngine, true);
  assert.equal(h.dirtyRegistrations.engine.isDirty(), true);
  assert.equal(h.windowObj.hasUnsavedModels, false);
  assert.equal(h.dirtyRegistrations.models.isDirty(), false);
  assert.equal(h.getEl('tm_default_thinking_level').value, '低');
  assert.equal(h.getEl('tm_non_stream_mode').value, 'stream');
  assert.equal(h.getEl('tm_unsupported_thinking_policy').value, 'remove');
  assert.equal(h.getEl('tm_mixed_tools_policy').value, 'error');
  assert.equal(h.getEl('tm_anti_truncate_other_tools_policy').value, 'error');
  assert.equal(h.getEl('tm_error_response_mode').value, 'auth_chat_reply');
  assert.equal(h.getEl('tm_inject_stream_tool_args').checked, true);
  assert.equal(h.getEl('tm_force_convert_trailing_system').checked, true);
  assert.equal(h.getEl('tm_safety_settings_mode').value, 'merge');
  assert.equal(h.getEl('tm_safety_HARM_CATEGORY_HATE_SPEECH').value, 'BLOCK_NONE');
  assert.equal(h.getEl('tm_default_image_size').value, '1K');
  assert.equal(h.getEl('tm_default_response_modalities').value, '仅图片');
  // Takeover-only fields remain intact
  assert.equal(h.getEl('tm_force_anti_truncate').checked, true);
  assert.equal(h.getEl('tm_queue_timeout_seconds').value, '90');
  assert.equal(h.getEl('tm_priority_headers_mode').value, 'force_on');

  // Apply server recommended preset fills all takeover fields (including inject_stream_tool_args=false)
  h.ctx.applyTakeoverRecommendedPreset();
  assert.equal(h.getEl('tm_inject_stream_tool_args').checked, false);
  assert.equal(h.getEl('tm_force_convert_trailing_system').checked, false);
  assert.equal(h.getEl('tm_anti_truncate_other_tools_policy').value, 'error');
  assert.equal(h.getEl('tm_error_response_mode').value, 'standard');
  assert.equal(h.getEl('tm_force_return_thoughts_gemini').checked, true);
  assert.equal(h.getEl('tm_default_thinking_level').value, '超高');
  assert.equal(h.getEl('tm_force_override_thinking').checked, true);
  assert.equal(h.getEl('tm_non_stream_mode').value, 'fake_stream');
  assert.equal(h.getEl('tm_search_grounding_mode').value, 'force_on');
  assert.equal(h.getEl('tm_strip_structured_output').checked, true);
  assert.equal(h.getEl('tm_queue_timeout_seconds').value, '180');
  assert.equal(h.getEl('tm_priority_headers_mode').value, 'force_off');
  assert.equal(h.getEl('tm_safety_HARM_CATEGORY_JAILBREAK').value, 'OFF');

  // Negative or fractional queue_timeout_seconds is rejected before API put
  h.getEl('tm_queue_timeout_seconds').value = '-5';
  assert.equal(await h.ctx.saveModelPolicy(), false);
  assert.equal(h.putSettingsCalls.length, 0);
  h.getEl('tm_queue_timeout_seconds').value = '12.5';
  assert.equal(await h.ctx.saveModelPolicy(), false);
  assert.equal(h.putSettingsCalls.length, 0);

  h.getEl('tm_queue_timeout_seconds').value = '180';
  assert.equal(await h.dirtyRegistrations.engine.save(), true);
  assert.equal(h.windowObj.hasUnsavedPolicy, false);
  assert.equal(h.windowObj.hasUnsavedEngine, false);
  assert.equal(h.putSettingsCalls.length, 1);
  assert.deepEqual(h.putSettingsCalls[0].takeover_mode, serverRecommended);
});

test('input guard & max duration policy fields hydrate independently in normal and takeover modes, validate bounds, preserve off defaults on preset, and enforce copy/XSS safety', async () => {
  const h = createHarness({
    settings: {
      keyword_block_enabled: true,
      keyword_block_mode: 'chat_reply',
      keyword_block_rules: '违禁词A\n<script>rule</script>',
      keyword_block_message: '自定义拦截提示 <b>test</b>',
      max_input_tokens: 120000,
      max_input_chars: 300000,
      max_input_mode: 'chat_reply',
      max_input_message: '输入过长请精简',
      max_duration_seconds: 595,
      max_duration_mode: 'chat_reply_if_output',
      max_duration_notice: '[自定义超时收尾提示]',
      takeover_mode: {
        keyword_block_enabled: false,
        keyword_block_mode: 'standard',
        keyword_block_rules: '接管规则1',
        keyword_block_message: '',
        max_input_tokens: 64000,
        max_input_chars: 0,
        max_input_mode: 'standard',
        max_input_message: '',
        max_duration_seconds: 300,
        max_duration_mode: 'chat_reply',
        max_duration_notice: '[接管超时提示]',
      },
    },
  });

  await h.ctx.loadEnginePolicy();
  const policyHtml = h.getEl('modelsPolicyForm').innerHTML;

  // Rendering, compliance (no forbidden copy / no emoji), sub-block grouping, 3-tier max_duration_mode, and XSS escaping
  assert.match(policyHtml, /输入拦截与最大时长控制/);
  assert.match(policyHtml, /6\. 输入拦截与最大时长控制/);
  assert.match(policyHtml, /class="policy-guard-stack"/);
  assert.match(policyHtml, /data-guard-block="keyword"/);
  assert.match(policyHtml, /data-guard-block="max_input"/);
  assert.match(policyHtml, /data-guard-block="max_duration"/);
  assert.match(policyHtml, /适配 600s 网关时推荐填 595/);
  assert.match(policyHtml, /<option value="standard"[^>]*>始终返回标准 HTTP 504 超时错误（默认）<\/option>/);
  assert.match(policyHtml, /<option value="chat_reply_if_output" selected>仅曾输出过时 HTTP 200 正常收尾，否则返回应有错误<\/option>/);
  assert.match(policyHtml, /<option value="chat_reply" selected>始终 HTTP 200 正常收尾并附加提示<\/option>/);
  assert.match(policyHtml, /仅在触发 HTTP 200 正常收尾时生效/);
  assert.ok(!policyHtml.includes('本地拦截'), 'policy UI must not contain forbidden term 本地拦截');
  assert.ok(!policyHtml.includes('傻瓜'), 'policy UI must not contain forbidden term 傻瓜');
  assert.ok(!policyHtml.includes('<script>rule</script>'), 'keyword rules must be escaped in HTML');
  assert.ok(policyHtml.includes('&lt;script&gt;rule&lt;/script&gt;'));
  assert.ok(!policyHtml.includes('<b>test</b>'), 'custom intercept message must be escaped in HTML');
  assert.ok(policyHtml.includes('&lt;b&gt;test&lt;/b&gt;'));

  // Independent hydration for normal and takeover modes
  assert.equal(h.getEl('mp_keyword_block_enabled').checked, true);
  assert.equal(h.getEl('mp_keyword_block_mode').value, 'chat_reply');
  assert.equal(h.getEl('mp_keyword_block_rules').value, '违禁词A\n<script>rule</script>');
  assert.equal(h.getEl('mp_keyword_block_message').value, '自定义拦截提示 <b>test</b>');
  assert.equal(h.getEl('mp_max_input_tokens').value, '120000');
  assert.equal(h.getEl('mp_max_input_chars').value, '300000');
  assert.equal(h.getEl('mp_max_input_mode').value, 'chat_reply');
  assert.equal(h.getEl('mp_max_input_message').value, '输入过长请精简');
  assert.equal(h.getEl('mp_max_duration_seconds').value, '595');
  assert.equal(h.getEl('mp_max_duration_mode').value, 'chat_reply_if_output');
  assert.equal(h.getEl('mp_max_duration_notice').value, '[自定义超时收尾提示]');

  assert.equal(h.getEl('tm_keyword_block_enabled').checked, false);
  assert.equal(h.getEl('tm_keyword_block_mode').value, 'standard');
  assert.equal(h.getEl('tm_keyword_block_rules').value, '接管规则1');
  assert.equal(h.getEl('tm_max_input_tokens').value, '64000');
  assert.equal(h.getEl('tm_max_input_chars').value, '0');
  assert.equal(h.getEl('tm_max_duration_seconds').value, '300');
  assert.equal(h.getEl('tm_max_duration_mode').value, 'chat_reply');
  assert.equal(h.getEl('tm_max_duration_notice').value, '[接管超时提示]');

  // Frontend validation: normal mode rejects out-of-range max_duration_seconds (1..9 or >3600 or negative/decimal) & negative/decimal input limits
  for (const badDur of ['1', '9', '3601', '-10', '59.5', 'abc']) {
    h.getEl('mp_max_duration_seconds').value = badDur;
    assert.equal(await h.ctx.saveModelPolicy(), false, `normal max_duration_seconds should reject ${badDur}`);
  }
  assert.equal(h.putSettingsCalls.length, 0);
  h.getEl('mp_max_duration_seconds').value = '595';

  for (const [id, badVal] of [['mp_max_input_tokens', '-1'], ['mp_max_input_tokens', '12.5'], ['mp_max_input_chars', '-5'], ['mp_max_input_chars', '3.14']]) {
    h.getEl(id).value = badVal;
    assert.equal(await h.ctx.saveModelPolicy(), false, `${id} should reject ${badVal}`);
    h.getEl(id).value = '0';
  }
  assert.equal(h.putSettingsCalls.length, 0);

  // Frontend validation: takeover mode rejects out-of-range max_duration_seconds & negative input limits
  for (const badDur of ['5', '9', '3601', '-1']) {
    h.getEl('tm_max_duration_seconds').value = badDur;
    assert.equal(await h.ctx.saveModelPolicy(), false, `takeover max_duration_seconds should reject ${badDur}`);
  }
  h.getEl('tm_max_duration_seconds').value = '10';
  h.getEl('tm_max_input_chars').value = '-2';
  assert.equal(await h.ctx.saveModelPolicy(), false);
  h.getEl('tm_max_input_chars').value = '50000';
  assert.equal(h.putSettingsCalls.length, 0);

  // Boundary valid values (0, 10, 595, 3600) and 3-tier max_duration_mode save cleanly via AdminDirty
  h.getEl('mp_max_input_tokens').value = '120000';
  h.getEl('mp_max_input_chars').value = '300000';
  h.getEl('mp_max_duration_seconds').value = '3600';
  h.getEl('tm_max_duration_seconds').value = '10';
  h.ctx.markPolicyDirty(true);
  assert.equal(h.dirtyRegistrations.engine.isDirty(), true);
  assert.equal(await h.dirtyRegistrations.engine.save(), true);
  assert.equal(h.dirtyRegistrations.engine.isDirty(), false);
  assert.equal(h.putSettingsCalls.length, 1);

  const saved = h.putSettingsCalls[0];
  assert.equal(saved.keyword_block_enabled, true);
  assert.equal(saved.keyword_block_mode, 'chat_reply');
  assert.equal(saved.keyword_block_rules, '违禁词A\n<script>rule</script>');
  assert.equal(saved.keyword_block_message, '自定义拦截提示 <b>test</b>');
  assert.equal(saved.max_input_tokens, 120000);
  assert.equal(saved.max_input_chars, 300000);
  assert.equal(saved.max_input_mode, 'chat_reply');
  assert.equal(saved.max_input_message, '输入过长请精简');
  assert.equal(saved.max_duration_seconds, 3600);
  assert.equal(saved.max_duration_mode, 'chat_reply_if_output');
  assert.equal(saved.max_duration_notice, '[自定义超时收尾提示]');
  assert.equal(saved.takeover_mode.keyword_block_enabled, false);
  assert.equal(saved.takeover_mode.max_input_tokens, 64000);
  assert.equal(saved.takeover_mode.max_input_chars, 50000);
  assert.equal(saved.takeover_mode.max_duration_seconds, 10);
  assert.equal(saved.takeover_mode.max_duration_mode, 'chat_reply');
  assert.equal(saved.takeover_mode.max_duration_notice, '[接管超时提示]');

  // Switching normal to standard and takeover to chat_reply_if_output persists both independently
  h.getEl('mp_max_duration_mode').value = 'standard';
  h.getEl('tm_max_duration_mode').value = 'chat_reply_if_output';
  assert.equal(await h.ctx.saveModelPolicy(), true);
  assert.equal(h.putSettingsCalls[1].max_duration_mode, 'standard');
  assert.equal(h.putSettingsCalls[1].takeover_mode.max_duration_mode, 'chat_reply_if_output');

  // Copy from normal copies all 11 input guard / duration fields (including chat_reply_if_output) to takeover
  h.getEl('mp_max_duration_mode').value = 'chat_reply_if_output';
  h.ctx.copyNormalPolicyToTakeover();
  assert.equal(h.getEl('tm_keyword_block_enabled').checked, true);
  assert.equal(h.getEl('tm_keyword_block_mode').value, 'chat_reply');
  assert.equal(h.getEl('tm_keyword_block_rules').value, '违禁词A\n<script>rule</script>');
  assert.equal(h.getEl('tm_max_input_tokens').value, '120000');
  assert.equal(h.getEl('tm_max_input_chars').value, '300000');
  assert.equal(h.getEl('tm_max_duration_seconds').value, '3600');
  assert.equal(h.getEl('tm_max_duration_mode').value, 'chat_reply_if_output');

  // Recommended preset resets all 3 intercept/duration features in takeover to OFF & standard default
  h.ctx.applyTakeoverRecommendedPreset();
  assert.equal(h.getEl('tm_keyword_block_enabled').checked, false);
  assert.equal(h.getEl('tm_keyword_block_mode').value, 'standard');
  assert.equal(h.getEl('tm_keyword_block_rules').value, '');
  assert.equal(h.getEl('tm_keyword_block_message').value, '');
  assert.equal(h.getEl('tm_max_input_tokens').value, '0');
  assert.equal(h.getEl('tm_max_input_chars').value, '0');
  assert.equal(h.getEl('tm_max_input_mode').value, 'standard');
  assert.equal(h.getEl('tm_max_input_message').value, '');
  assert.equal(h.getEl('tm_max_duration_seconds').value, '0');
  assert.equal(h.getEl('tm_max_duration_mode').value, 'standard');
  assert.equal(h.getEl('tm_max_duration_notice').value, '');

  // Unknown/legacy invalid max_duration_mode falls back cleanly to standard on hydration
  const hFallback = createHarness({
    settings: {
      max_duration_mode: 'invalid_mode',
      takeover_mode: { max_duration_mode: '' },
    },
  });
  await hFallback.ctx.loadEnginePolicy();
  assert.equal(hFallback.getEl('mp_max_duration_mode').value, 'standard');
  assert.equal(hFallback.getEl('tm_max_duration_mode').value, 'standard');
});

test('escapes untrusted model IDs and aliases against XSS', async () => {
  const evilModel = 'gemini-<img src=x onerror=alert(1)>';
  const evilAlias = '"><script>alert(2)</script>';
  const h = createHarness({
    models: [evilModel],
    aliasMap: { [evilAlias]: evilModel },
    builtinSpecs: {},
  });
  await h.ctx.loadModels();

  const catalogHtml = h.getEl('modelsCatalogList').innerHTML;
  const editorHtml = h.getEl('modelSpecEditor').innerHTML;
  assert.ok(!catalogHtml.includes('<img src=x'), 'catalog must escape model IDs');
  assert.ok(catalogHtml.includes('&lt;img src=x onerror=alert(1)&gt;'));
  assert.ok(!editorHtml.includes('<script>alert(2)</script>'), 'editor must escape aliases');
  assert.ok(editorHtml.includes('&quot;&gt;&lt;script&gt;alert(2)&lt;/script&gt;'));
});

test('API.models.put sends specs when provided and omits specs when undefined', async () => {
  const fetchCalls = [];
  const ctx = vm.createContext({
    fetch: async (url, opts) => {
      fetchCalls.push({ url, opts });
      return {
        ok: true,
        status: 200,
        headers: { get: () => 'application/json' },
        json: async () => ({ ok: true }),
      };
    },
    showLogin() {},
  });
  vm.runInContext(apiSource, ctx);
  const api = vm.runInContext('API', ctx);

  await api.models.put(['gemini-4-argon'], { a: 'gemini-4-argon' });
  assert.deepEqual(JSON.parse(fetchCalls[0].opts.body), {
    models: ['gemini-4-argon'],
    alias_map: { a: 'gemini-4-argon' },
  });

  await api.models.put(['gemini-4-argon'], {}, {});
  assert.deepEqual(JSON.parse(fetchCalls[1].opts.body), {
    models: ['gemini-4-argon'],
    alias_map: {},
    specs: {},
  });
});

test('validates sampling bounds before calling API.models.put', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  h.ctx.selectModel('gemini-3.1-flash-image');
  h.ctx.updateSelectedSpecField('max_temperature', 1.0);
  h.ctx.updateSelectedSpecField('default_temperature', 1.8);

  const ok = await h.ctx.saveModels();
  assert.equal(ok, false);
  assert.equal(h.putModelsCalls.length, 0);
  assert.ok(h.toasts.some((t) => t.type === 'err' && t.msg.includes('Temperature')));
});

test('deduplicates mixed-case model IDs against backend-normalized lowercase spec keys', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  assert.equal(h.ctx.confirmAddModel('Gemini-5-Pro', 'gemini4_long_decode', true), true);
  assert.equal(await h.ctx.saveModels(), true);

  assert.equal(h.putModelsCalls.length, 1);
  assert.ok(h.putModelsCalls[0].models.includes('Gemini-5-Pro'));
  assert.ok(Object.hasOwn(h.putModelsCalls[0].specs, 'gemini-5-pro'));

  const catalogIds = JSON.parse(vm.runInContext('JSON.stringify(allCatalogModelIds())', h.ctx));
  const matches = catalogIds.filter((id) => id.toLowerCase() === 'gemini-5-pro');
  assert.equal(matches.length, 1);
  assert.equal(matches[0], 'Gemini-5-Pro');
});

test('keeps allow_auto_ratio and supported_ratios["auto"] symmetrically synchronized', async () => {
  const h = createHarness();
  await h.ctx.loadModels();

  h.ctx.selectModel('gemini-3.1-flash-image');
  h.ctx.updateSelectedSpecField('allow_auto_ratio', false);
  await h.ctx.saveModels();
  let saved = h.putModelsCalls[0].specs['gemini-3.1-flash-image'];
  assert.equal(saved.allow_auto_ratio, false);
  assert.equal(saved.supported_ratios.includes('auto'), false);
  assert.equal(saved.default_ratio, '1:1');

  h.ctx.toggleSelectedSpecArrayItem('supported_ratios', 'auto', true);
  h.ctx.updateSelectedSpecField('default_ratio', 'auto');
  await h.ctx.saveModels();
  assert.deepEqual(h.putModelsCalls[1].specs, {}, 'restoring exact builtin values should omit redundant override');

  h.ctx.toggleSelectedSpecArrayItem('supported_ratios', 'auto', false);
  await h.ctx.saveModels();
  saved = h.putModelsCalls[2].specs['gemini-3.1-flash-image'];
  assert.equal(saved.allow_auto_ratio, false);
  assert.equal(saved.supported_ratios.includes('auto'), false);
  assert.equal(saved.default_ratio, '1:1');
});

test('static contract check: all 34 ModelSpec keys (incl. global_endpoint_only), 2 models tabs + 4 engine tabs with migrated policy, and unified sidebar-bottom save bar', () => {
  const allSpecKeys = [
    'family', 'input_token_limit', 'max_output_tokens',
    'allow_temperature', 'max_temperature', 'default_temperature',
    'allow_top_p', 'max_top_p', 'default_top_p', 'allow_top_k', 'allow_penalty',
    'thinking_mechanism', 'max_thinking_budget', 'allowed_levels',
    'allow_search', 'search_auto_bind_maps', 'search_web_and_image',
    'allow_code_execution', 'supports_tools', 'supports_system',
    'native_tool_protocol', 'thought_signature_fallback', 'supports_argument_stream', 'convert_trailing_prefill',
    'reject_explicit_cache', 'global_endpoint_only', 'express_attempt_wait_sec',
    'supported_sizes', 'supported_ratios', 'supported_mimes',
    'default_size', 'default_ratio', 'allow_auto_ratio', 'hybrid_text_image',
  ];
  for (const key of allSpecKeys) {
    assert.ok(pageModelsSource.includes(key), `page-models.js must handle ModelSpec key: ${key}`);
  }
  assert.match(apiSource, /put\(models,\s*alias_map,\s*specs,\s*variant_switches\)/);
  assert.match(adminSource, /AdminDirty\.isDirty\(curPage\)/);
  assert.match(utilsSource, /page === 'models' && window\.hasUnsavedModels/);
  assert.match(htmlSource, /id="modelsTabSpecs"/);
  assert.match(htmlSource, /id="modelsTabPrices"/);
  assert.match(htmlSource, /id="engineTabPolicy"/);
  assert.match(htmlSource, /data-etab="policy"/);
  assert.doesNotMatch(htmlSource, /id="modelsTabPolicy"/, 'default policy tab must be migrated from #page-models to #page-engine');
  assert.doesNotMatch(htmlSource, /data-mtab="policy"/, '#page-models must no longer render policy sub-tab');
  assert.match(htmlSource, /id="sidebarSaveBar"/);
  assert.doesNotMatch(htmlSource, /data-save-bar="models"/, 'top-right page save bar must be consolidated into #sidebarSaveBar');
  assert.doesNotMatch(htmlSource, /id="modelsTabRaw"/, 'raw text tab must be deleted');
  assert.doesNotMatch(htmlSource, /id="modelsDirtyBadge"/, 'duplicate local dirty badge must be deleted');
  assert.doesNotMatch(pageModelsSource, /[\u{1F300}-\u{1FAFF}]/u, 'page-models.js must not contain emoji');
  assert.doesNotMatch(pageEngineSource, /[\u{1F300}-\u{1FAFF}]/u, 'page-engine.js must not contain emoji');
});

test('prices sub-tab integrates into models workbench (2 tabs) and saves via unified AdminDirty handler', async () => {
  const h = createHarness({
    settings: {
      model_prices: [{ model: 'gemini-4-argon', input_per_million: 1.5, output_per_million: 12, cached_input_per_million: 0.3 }],
      usd_to_cny: 7.2,
      exchange_rate_auto_update: true,
    },
  });
  await h.ctx.loadModels();

  const pricesHtml = h.getEl('modelsPricesForm').innerHTML;
  assert.match(pricesHtml, /模型 Token 计价与汇率/);
  assert.match(pricesHtml, /gemini-4-argon/);
  assert.doesNotMatch(pricesHtml, /id="btnSaveModelPrices"/);

  h.ctx.switchModelsTab('prices');
  assert.equal(h.getEl('modelsTabPrices').classList.contains('hidden'), false);
  assert.equal(h.getEl('modelsTabSpecs').classList.contains('hidden'), true);
  // Passing retired 'policy' to switchModelsTab falls back cleanly to 'specs'
  h.ctx.switchModelsTab('policy');
  assert.equal(h.getEl('modelsTabSpecs').classList.contains('hidden'), false);
  assert.equal(h.getEl('modelsTabPrices').classList.contains('hidden'), true);
  assert.ok(h.dirtyRegistrations.models, 'models page must register unified AdminDirty handler');
});
test('variant suffix switches load, trigger dirty state, and persist via saveModels', async () => {
  assert.match(htmlSource, /id="variant_anti_truncate_search"/);
  const h = createHarness();
  await h.ctx.loadModels();
  assert.equal(h.getEl('variant_anti_truncate_search').checked, true);

  h.getEl('variant_anti_truncate_search').checked = false;
  h.ctx.onVariantSwitchChange();
  assert.equal(h.windowObj.hasUnsavedModels, true);

  assert.equal(await h.ctx.saveModels(), true);
  assert.deepEqual(h.putModelsCalls[0].variant_switches, {
    fake_stream: true,
    anti_truncate: true,
    search: true,
    anti_truncate_search: false,
  });
  assert.equal(h.getEl('variant_anti_truncate_search').checked, false);
});
