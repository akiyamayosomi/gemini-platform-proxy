// 模型与计价：模型规格、默认策略与 Token 计价汇率

const MODEL_FAMILY_LABELS = {
  text: '文本',
  image: '图像',
  audio: '音频',
};

const THINKING_MECHANISM_OPTIONS = [
  { value: 'none', label: '不支持思考 (none)' },
  { value: 'level', label: '档位制 (level · ThinkingLevel)' },
  { value: 'budget', label: '预算制 (budget · ThinkingBudget)' },
];

const THINKING_LEVEL_OPTIONS = ['MINIMAL', 'LOW', 'MEDIUM', 'HIGH', 'XHIGH'];
const IMAGE_SIZE_OPTIONS = ['512', '1K', '2K', '4K', '8K'];
const IMAGE_RATIO_OPTIONS = [
  'auto', '1:1', '3:2', '2:3', '3:4', '4:3', '4:5', '5:4',
  '9:16', '16:9', '1:4', '4:1', '1:8', '8:1', '21:9',
];
const IMAGE_MIME_OPTIONS = ['image/png', 'image/jpeg'];

const DEFAULT_FORCED_TOOL_NAME = 'vertex_emit_';
const DEFAULT_FORCED_TOOL_PROMPT = '请只通过工具 {{tool_name}} 回复：把你需要对用户说的全部内容完整放进它的 content 参数，不要在工具调用之外输出任何文字。';
const DEFAULT_FORCED_TOOL_DESCRIPTION = '把你要对用户说的全部内容原样、完整、逐字地放进 content 字段。不要总结、不要省略、不要改写、不要加任何前后缀或额外说明。content 字段的内容会直接展示给用户，调用之外不要输出任何内容。';

const SAFETY_MODE_OPTIONS = [
  { value: 'replace', label: '完全删除请求自带 safety_settings 并新注入（推荐）' },
  { value: 'merge', label: '覆盖或追加 safety_settings（自动剔除客户端废弃/无效条目）' },
];

const SAFETY_CATEGORY_DEFS = [
  { k: 'HARM_CATEGORY_HATE_SPEECH', label: '仇恨言论 (HATE_SPEECH)', defaultVal: 'OFF' },
  { k: 'HARM_CATEGORY_DANGEROUS_CONTENT', label: '危险内容 (DANGEROUS_CONTENT)', defaultVal: 'OFF' },
  { k: 'HARM_CATEGORY_SEXUALLY_EXPLICIT', label: '色情露骨 (SEXUALLY_EXPLICIT)', defaultVal: 'OFF' },
  { k: 'HARM_CATEGORY_HARASSMENT', label: '骚扰内容 (HARASSMENT)', defaultVal: 'OFF' },
  { k: 'HARM_CATEGORY_JAILBREAK', label: '越狱提示检测 (JAILBREAK · 可选)', defaultVal: '' },
];

const SAFETY_THRESHOLD_OPTIONS = [
  { value: 'OFF', label: 'OFF（完全关闭安全过滤）' },
  { value: 'BLOCK_NONE', label: 'BLOCK_NONE（不拦截）' },
  { value: 'BLOCK_ONLY_HIGH', label: 'BLOCK_ONLY_HIGH（仅拦截高风险）' },
  { value: 'BLOCK_MEDIUM_AND_ABOVE', label: 'BLOCK_MEDIUM_AND_ABOVE（拦截中/高风险）' },
  { value: 'BLOCK_LOW_AND_ABOVE', label: 'BLOCK_LOW_AND_ABOVE（拦截低/中/高风险）' },
  { value: '', label: '不注入此条目' },
];

const MODEL_POLICY_FIELDS = [
  {
    k: 'force_max_output_tokens',
    label: '强制设置最大 maxOutputTokens',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '忽略客户端传入的 maxOutputTokens，固定使用模型规格中的最大输出上限。',
  },
  {
    k: 'force_return_thoughts',
    label: '强制要求并返回思维链',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '仅对 OpenAI 兼容格式请求生效：对支持思考的文本模型强制请求思维链并返回给客户端。',
  },
  {
    k: 'strip_trailing_thoughts',
    label: '剥离正文后的尾随思考文本',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '开启后，一旦模型已开始输出正文，后续段或收尾阶段再次出现的思考文本将被剥离（完整保留思考签名），防止被客户端拼接到正文尾部。',
  },
  {
    k: 'default_thinking_level',
    label: '默认思考等级',
    type: 'select',
    defaultVal: '中',
    group: 'output',
    opts: ['自动', '最低', '低', '中', '高', '超高'],
    desc: '客户端未指定思考参数时的默认档位（默认：中）。',
  },
  {
    k: 'default_image_size',
    label: '默认图片清晰度',
    type: 'select',
    defaultVal: '4K',
    group: 'image',
    opts: ['512', '1K', '2K', '4K', '8K'],
    desc: '图像请求未指定清晰度时的默认尺寸（默认：4K）。',
  },
  {
    k: 'default_response_modalities',
    label: '默认图片输出模态',
    type: 'select',
    defaultVal: '图文',
    group: 'image',
    opts: ['图文', '仅图片'],
    desc: '图文 = 同时返回文本与图片；仅图片 = 只返回图片（默认：图文）。',
  },
  {
    k: 'safety_settings_mode',
    label: 'safety_settings 处理方式',
    type: 'select_kv',
    defaultVal: 'replace',
    group: 'safety',
    opts: SAFETY_MODE_OPTIONS,
    desc: '许多客户端默认会附带已废弃的 CIVIC_INTEGRITY 等多余条目。「完全删除并新注入」会清空请求自带项并仅发送下方配置的合法条目；「覆盖或追加」会先过滤掉请求中的废弃/非法条目，再用下方已配置的条目覆盖同名项或追加缺失项。',
  },
  {
    k: 'forced_tool_name',
    label: '抗截断工具名称（前缀）',
    type: 'text',
    defaultVal: DEFAULT_FORCED_TOOL_NAME,
    group: 'forced_tool',
    desc: '请求 -抗截断 或 -抗截断与搜索 后缀模型时注入的合成工具基础名称（须以英文字母或下划线开头）。',
  },
  {
    k: 'forced_tool_random_suffix',
    label: '追加 16 位随机十六进制后缀',
    type: 'bool',
    defaultVal: true,
    group: 'forced_tool',
    desc: '开启后在工具名末尾附加 16 位随机字符（如 vertex_emit_a1b2...），避免与客户端自定义工具重名。',
  },
  {
    k: 'forced_tool_prompt_enabled',
    label: '附加抗截断控制提示词',
    type: 'bool',
    defaultVal: true,
    group: 'forced_tool',
    desc: '开启后向对话末尾追加下方引导提示词，指示模型将完整回复写入合成工具的 content 参数。',
  },
  {
    k: 'forced_tool_description',
    label: '抗截断工具描述（description）',
    type: 'textarea',
    defaultVal: DEFAULT_FORCED_TOOL_DESCRIPTION,
    group: 'forced_tool',
    desc: '作为合成工具声明的 description 发送给模型。',
  },
  {
    k: 'forced_tool_prompt',
    label: '抗截断控制提示词（支持 {{tool_name}} 占位符）',
    type: 'textarea',
    defaultVal: DEFAULT_FORCED_TOOL_PROMPT,
    group: 'forced_tool',
    desc: '附加到对话中的控制提示词，{{tool_name}} 会自动替换为当次实际生成的工具名。',
  },
];

const FALLBACK_MODEL_PRESETS = [
  {
    id: 'gemini4_long_decode',
    label: 'Gemini 4 文本模板',
    description: '1M 输入与输出、档位思考、支持工具与搜索',
    spec: {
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
      supported_sizes: [],
      supported_ratios: [],
      supported_mimes: [],
      default_size: '',
      default_ratio: '',
      allow_auto_ratio: false,
      hybrid_text_image: false,
    },
  },
  {
    id: 'gemini38_flash',
    label: 'Gemini 3.x Flash 文本模板',
    description: '1M 输入、64K 输出、支持采样参数与档位思考',
    spec: {
      family: 'text',
      input_token_limit: 1048576,
      max_output_tokens: 65536,
      allow_temperature: true,
      max_temperature: 2,
      default_temperature: null,
      allow_top_p: true,
      max_top_p: 1,
      default_top_p: null,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'level',
      max_thinking_budget: 0,
      allowed_levels: ['MINIMAL', 'LOW', 'MEDIUM', 'HIGH'],
      allow_search: true,
      search_auto_bind_maps: false,
      search_web_and_image: false,
      allow_code_execution: true,
      supports_tools: true,
      supports_system: true,
      native_tool_protocol: true,
      thought_signature_fallback: true,
      supports_argument_stream: true,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: false,
      express_attempt_wait_sec: 0,
      supported_sizes: [],
      supported_ratios: [],
      supported_mimes: [],
      default_size: '',
      default_ratio: '',
      allow_auto_ratio: false,
      hybrid_text_image: false,
    },
  },
  {
    id: 'nano_banana_3',
    label: 'Nano Banana 3 图像模板',
    description: '支持 1K–8K 分辨率、档位思考、图文搜索，仅限 Global 端点',
    spec: {
      family: 'image',
      input_token_limit: 131072,
      max_output_tokens: 65536,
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
      allowed_levels: ['MINIMAL', 'MEDIUM', 'HIGH'],
      allow_search: true,
      search_auto_bind_maps: false,
      search_web_and_image: true,
      allow_code_execution: false,
      supports_tools: false,
      supports_system: true,
      native_tool_protocol: false,
      thought_signature_fallback: false,
      supports_argument_stream: false,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: true,
      express_attempt_wait_sec: 0,
      supported_sizes: ['1K', '2K', '4K', '8K'],
      supported_ratios: ['auto', '1:1', '3:2', '2:3', '3:4', '4:3', '4:5', '5:4', '9:16', '16:9', '1:4', '4:1', '1:8', '8:1', '21:9'],
      supported_mimes: ['image/png', 'image/jpeg'],
      default_size: '1K',
      default_ratio: 'auto',
      allow_auto_ratio: true,
      hybrid_text_image: true,
    },
  },
  {
    id: 'image_standard',
    label: '通用图像模板',
    description: '支持 1K–4K 分辨率、多宽高比与图文输出',
    spec: {
      family: 'image',
      input_token_limit: 1048576,
      max_output_tokens: 32768,
      allow_temperature: true,
      max_temperature: 2,
      default_temperature: null,
      allow_top_p: true,
      max_top_p: 1,
      default_top_p: null,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'none',
      max_thinking_budget: 0,
      allowed_levels: [],
      allow_search: true,
      search_auto_bind_maps: false,
      search_web_and_image: false,
      allow_code_execution: false,
      supports_tools: false,
      supports_system: true,
      native_tool_protocol: false,
      thought_signature_fallback: false,
      supports_argument_stream: false,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: false,
      express_attempt_wait_sec: 0,
      supported_sizes: ['1K', '2K', '4K'],
      supported_ratios: ['1:1', '3:2', '2:3', '3:4', '4:3', '4:5', '5:4', '9:16', '16:9', '21:9'],
      supported_mimes: ['image/png', 'image/jpeg'],
      default_size: '1K',
      default_ratio: '1:1',
      allow_auto_ratio: false,
      hybrid_text_image: true,
    },
  },
  {
    id: 'audio_tts',
    label: '语音合成 (TTS) 模板',
    description: '音频输出，64K 输出上限',
    spec: {
      family: 'audio',
      input_token_limit: 1048576,
      max_output_tokens: 65536,
      allow_temperature: false,
      max_temperature: 0,
      default_temperature: null,
      allow_top_p: false,
      max_top_p: 0,
      default_top_p: null,
      allow_top_k: false,
      allow_penalty: false,
      thinking_mechanism: 'none',
      max_thinking_budget: 0,
      allowed_levels: [],
      allow_search: false,
      search_auto_bind_maps: false,
      search_web_and_image: false,
      allow_code_execution: false,
      supports_tools: false,
      supports_system: false,
      native_tool_protocol: false,
      thought_signature_fallback: false,
      supports_argument_stream: false,
      convert_trailing_prefill: false,
      reject_explicit_cache: false,
      global_endpoint_only: false,
      express_attempt_wait_sec: 0,
      supported_sizes: [],
      supported_ratios: [],
      supported_mimes: [],
      default_size: '',
      default_ratio: '',
      allow_auto_ratio: false,
      hybrid_text_image: false,
    },
  },
];

const modelState = {
  models: [],
  aliasMap: {},
  aliasDraftError: '',
  variantSwitches: {
    fake_stream: true,
    anti_truncate: true,
    search: true,
    anti_truncate_search: true,
  },
  customSpecs: {},
  builtinSpecs: {},
  effectiveSpecs: {},
  presets: [],
  selectedId: '',
  activeTab: 'specs',
  familyFilter: 'all',
  searchQuery: '',
  cloneOpen: false,
  policySettings: {},
  modelsDirty: false,
  policyDirty: false,
  pricesDirty: false,
};

let modelPriceFXDirty = false;

function normalizeModelKey(id) {
  return String(id || '').trim();
}

function normalizeSpecKey(id) {
  let s = String(id || '').trim().toLowerCase();
  if (s.startsWith('publishers/google/models/')) s = s.slice('publishers/google/models/'.length);
  if (s.startsWith('google/')) s = s.slice('google/'.length);
  if (s.startsWith('models/')) s = s.slice('models/'.length);
  const at = s.indexOf('@');
  if (at >= 0) s = s.slice(0, at);
  return s.trim();
}

function inferModelFamily(id) {
  const lower = String(id || '').trim().toLowerCase();
  if (lower.includes('image') || lower.includes('imagen') || lower.startsWith('gemini-nano-banana')) return 'image';
  if (lower.includes('tts')) return 'audio';
  return 'text';
}

function uniqueStrings(arr) {
  if (!Array.isArray(arr)) return [];
  const seen = new Set();
  const out = [];
  for (const item of arr) {
    const s = String(item || '').trim();
    if (s && !seen.has(s)) {
      seen.add(s);
      out.push(s);
    }
  }
  return out;
}

function parseIntNonNeg(val, fallback = 0) {
  if (val === '' || val === null || val === undefined) return fallback;
  const n = parseInt(String(val), 10);
  return Number.isFinite(n) && n >= 0 ? n : fallback;
}

function parseFloatNonNeg(val, fallback = 0) {
  if (val === '' || val === null || val === undefined) return fallback;
  const n = Number(val);
  return Number.isFinite(n) && n >= 0 ? n : fallback;
}

function parseNullableFloat(val) {
  if (val === null || val === undefined) return null;
  const s = String(val).trim();
  if (s === '') return null;
  const n = Number(s);
  return Number.isFinite(n) ? n : null;
}

function normalizeSpec(raw, fallbackFamily = 'text') {
  const r = raw && typeof raw === 'object' ? raw : {};
  const family = MODEL_FAMILY_LABELS[r.family] ? r.family : (MODEL_FAMILY_LABELS[fallbackFamily] ? fallbackFamily : 'text');
  const mechanism = ['none', 'level', 'budget'].includes(r.thinking_mechanism) ? r.thinking_mechanism : 'none';
  return {
    family,
    input_token_limit: parseIntNonNeg(r.input_token_limit, 1048576),
    max_output_tokens: parseIntNonNeg(r.max_output_tokens, family === 'image' ? 32768 : 65536),
    allow_temperature: !!r.allow_temperature,
    max_temperature: parseFloatNonNeg(r.max_temperature, 0),
    default_temperature: parseNullableFloat(r.default_temperature),
    allow_top_p: !!r.allow_top_p,
    max_top_p: parseFloatNonNeg(r.max_top_p, 0),
    default_top_p: parseNullableFloat(r.default_top_p),
    allow_top_k: !!r.allow_top_k,
    allow_penalty: !!r.allow_penalty,
    thinking_mechanism: mechanism,
    max_thinking_budget: parseIntNonNeg(r.max_thinking_budget, 0),
    allowed_levels: uniqueStrings(r.allowed_levels),
    allow_search: !!r.allow_search,
    search_auto_bind_maps: !!r.search_auto_bind_maps,
    search_web_and_image: !!r.search_web_and_image,
    allow_code_execution: !!r.allow_code_execution,
    supports_tools: !!r.supports_tools,
    supports_system: !!r.supports_system,
    native_tool_protocol: !!r.native_tool_protocol,
    thought_signature_fallback: !!r.thought_signature_fallback,
    supports_argument_stream: !!r.supports_argument_stream,
    convert_trailing_prefill: !!r.convert_trailing_prefill,
    reject_explicit_cache: !!r.reject_explicit_cache,
    global_endpoint_only: !!r.global_endpoint_only,
    express_attempt_wait_sec: parseIntNonNeg(r.express_attempt_wait_sec, 0),
    supported_sizes: uniqueStrings(r.supported_sizes),
    supported_ratios: uniqueStrings(r.supported_ratios),
    supported_mimes: uniqueStrings(r.supported_mimes),
    default_size: String(r.default_size || '').trim(),
    default_ratio: String(r.default_ratio || '').trim(),
    allow_auto_ratio: !!r.allow_auto_ratio,
    hybrid_text_image: !!r.hybrid_text_image,
  };
}

function cloneSpec(spec, fallbackFamily = 'text') {
  return normalizeSpec(spec, fallbackFamily);
}

function orderByCanonical(arr, canonical) {
  const list = uniqueStrings(arr);
  return list.sort((a, b) => {
    const ia = canonical.indexOf(a);
    const ib = canonical.indexOf(b);
    if (ia >= 0 && ib >= 0) return ia - ib;
    if (ia >= 0) return -1;
    if (ib >= 0) return 1;
    return a.localeCompare(b);
  });
}

function prepareSpecForSave(raw, fallbackFamily = 'text') {
  const s = normalizeSpec(raw, fallbackFamily);
  if (!s.allow_temperature) {
    s.max_temperature = 0;
    s.default_temperature = null;
  }
  if (!s.allow_top_p) {
    s.max_top_p = 0;
    s.default_top_p = null;
  }
  if (s.thinking_mechanism === 'none') {
    s.allowed_levels = [];
    s.max_thinking_budget = 0;
  } else if (s.thinking_mechanism === 'level') {
    s.allowed_levels = orderByCanonical(s.allowed_levels, THINKING_LEVEL_OPTIONS);
    s.max_thinking_budget = 0;
  } else if (s.thinking_mechanism === 'budget') {
    s.allowed_levels = [];
  }
  if (s.family !== 'image') {
    s.supported_sizes = [];
    s.supported_ratios = [];
    s.supported_mimes = [];
    s.default_size = '';
    s.default_ratio = '';
    s.allow_auto_ratio = false;
    s.hybrid_text_image = false;
  } else {
    s.supported_sizes = orderByCanonical(s.supported_sizes, IMAGE_SIZE_OPTIONS);
    s.supported_ratios = orderByCanonical(s.supported_ratios, IMAGE_RATIO_OPTIONS);
    if (!s.allow_auto_ratio) {
      s.supported_ratios = s.supported_ratios.filter((r) => r !== 'auto');
    } else if (!s.supported_ratios.includes('auto')) {
      s.supported_ratios = orderByCanonical(s.supported_ratios.concat(['auto']), IMAGE_RATIO_OPTIONS);
    }
    s.supported_mimes = orderByCanonical(s.supported_mimes, IMAGE_MIME_OPTIONS);
    if (s.supported_sizes.length && !s.supported_sizes.includes(s.default_size)) {
      s.default_size = s.supported_sizes[0];
    }
    if (s.supported_ratios.length && !s.supported_ratios.includes(s.default_ratio)) {
      s.default_ratio = s.supported_ratios[0];
    } else if (!s.supported_ratios.length) {
      s.default_ratio = '';
    }
  }
  return s;
}

function numClose(a, b) {
  if (a === null && b === null) return true;
  if (a === null || b === null) return false;
  return Math.abs(Number(a) - Number(b)) < 1e-9;
}

function arrEqual(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function specsEqual(a, b) {
  const sa = prepareSpecForSave(a);
  const sb = prepareSpecForSave(b);
  return (
    sa.family === sb.family &&
    sa.input_token_limit === sb.input_token_limit &&
    sa.max_output_tokens === sb.max_output_tokens &&
    sa.allow_temperature === sb.allow_temperature &&
    numClose(sa.max_temperature, sb.max_temperature) &&
    numClose(sa.default_temperature, sb.default_temperature) &&
    sa.allow_top_p === sb.allow_top_p &&
    numClose(sa.max_top_p, sb.max_top_p) &&
    numClose(sa.default_top_p, sb.default_top_p) &&
    sa.allow_top_k === sb.allow_top_k &&
    sa.allow_penalty === sb.allow_penalty &&
    sa.thinking_mechanism === sb.thinking_mechanism &&
    sa.max_thinking_budget === sb.max_thinking_budget &&
    arrEqual(sa.allowed_levels, sb.allowed_levels) &&
    sa.allow_search === sb.allow_search &&
    sa.search_auto_bind_maps === sb.search_auto_bind_maps &&
    sa.search_web_and_image === sb.search_web_and_image &&
    sa.allow_code_execution === sb.allow_code_execution &&
    sa.supports_tools === sb.supports_tools &&
    sa.supports_system === sb.supports_system &&
    sa.native_tool_protocol === sb.native_tool_protocol &&
    sa.thought_signature_fallback === sb.thought_signature_fallback &&
    sa.supports_argument_stream === sb.supports_argument_stream &&
    sa.convert_trailing_prefill === sb.convert_trailing_prefill &&
    sa.reject_explicit_cache === sb.reject_explicit_cache &&
    sa.global_endpoint_only === sb.global_endpoint_only &&
    sa.express_attempt_wait_sec === sb.express_attempt_wait_sec &&
    arrEqual(sa.supported_sizes, sb.supported_sizes) &&
    arrEqual(sa.supported_ratios, sb.supported_ratios) &&
    arrEqual(sa.supported_mimes, sb.supported_mimes) &&
    sa.default_size === sb.default_size &&
    sa.default_ratio === sb.default_ratio &&
    sa.allow_auto_ratio === sb.allow_auto_ratio &&
    sa.hybrid_text_image === sb.hybrid_text_image
  );
}

function findSpecKey(map, id) {
  if (!map || !id) return '';
  if (Object.prototype.hasOwnProperty.call(map, id)) return id;
  const lower = id.toLowerCase();
  if (Object.prototype.hasOwnProperty.call(map, lower)) return lower;
  const norm = normalizeSpecKey(id);
  if (!norm) return '';
  if (Object.prototype.hasOwnProperty.call(map, norm)) return norm;
  for (const k of Object.keys(map)) {
    if (normalizeSpecKey(k) === norm) return k;
  }
  return '';
}

function isBuiltinModel(id) {
  return !!findSpecKey(modelState.builtinSpecs, id);
}

function isCustomSpecModel(id) {
  return !!findSpecKey(modelState.customSpecs, id);
}

function getBuiltinSpec(id) {
  const k = findSpecKey(modelState.builtinSpecs, id);
  return k ? modelState.builtinSpecs[k] : null;
}

function getEffectiveSpec(id) {
  const ck = findSpecKey(modelState.customSpecs, id);
  if (ck) return cloneSpec(modelState.customSpecs[ck]);
  const ek = findSpecKey(modelState.effectiveSpecs, id);
  if (ek) return cloneSpec(modelState.effectiveSpecs[ek]);
  const bk = findSpecKey(modelState.builtinSpecs, id);
  if (bk) return cloneSpec(modelState.builtinSpecs[bk]);
  return normalizeSpec({ family: inferModelFamily(id) }, inferModelFamily(id));
}

function allCatalogModelIds() {
  const seen = new Set();
  const out = [];
  const push = (id) => {
    const clean = normalizeModelKey(id);
    const norm = normalizeSpecKey(clean);
    if (!clean || !norm || seen.has(norm)) return;
    seen.add(norm);
    out.push(clean);
  };
  modelState.models.forEach(push);
  Object.keys(modelState.customSpecs).sort().forEach(push);
  Object.keys(modelState.builtinSpecs).sort().forEach(push);
  return out;
}

function aliasForModel(id) {
  for (const [alias, target] of Object.entries(modelState.aliasMap)) {
    if (target === id) return alias;
  }
  return '';
}

function formatTokenShort(n) {
  const num = Number(n) || 0;
  if (num >= 1048576 && num % 1048576 === 0) return (num / 1048576) + 'M';
  if (num >= 1000000) return (num / 1048576).toFixed(1).replace(/\.0$/, '') + 'M';
  if (num >= 1024 && num % 1024 === 0) return (num / 1024) + 'K';
  if (num >= 1000) return Math.round(num / 1024) + 'K';
  return String(num);
}

function buildModelSummary(id, spec) {
  const parts = [];
  if (spec.max_output_tokens > 0) parts.push(formatTokenShort(spec.max_output_tokens) + ' 输出');
  if (spec.family === 'image') {
    const ordered = orderByCanonical(spec.supported_sizes, IMAGE_SIZE_OPTIONS);
    const topSize = ordered.length ? ordered[ordered.length - 1] : (spec.default_size || '');
    if (topSize) parts.push(topSize);
    if (spec.hybrid_text_image) parts.push('图文');
  } else if (spec.family === 'audio') {
    parts.push('TTS');
  } else {
    if (spec.thinking_mechanism === 'level') parts.push('Level');
    else if (spec.thinking_mechanism === 'budget') parts.push('Budget');
    else parts.push('无思考');
  }
  if (spec.global_endpoint_only) parts.push('Global');
  const alias = id ? aliasForModel(id) : '';
  if (alias) parts.push('别名:' + alias);
  return parts.join(' · ');
}

function updateDirtyIndicators() {
  const dirty = !!(modelState.modelsDirty || modelState.policyDirty || modelState.pricesDirty);
  if (typeof window !== 'undefined') window.hasUnsavedModels = dirty;
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('models');
  }
}

function markModelsDirty(flag = true) {
  modelState.modelsDirty = !!flag;
  updateDirtyIndicators();
}

function markPolicyDirty(flag = true) {
  modelState.policyDirty = !!flag;
  updateDirtyIndicators();
}

function markPricesDirty(flag = true) {
  modelState.pricesDirty = !!flag;
  updateDirtyIndicators();
}

function registerModelsDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('models', {
      isDirty: () => !!(modelState.modelsDirty || modelState.policyDirty || modelState.pricesDirty || (typeof window !== 'undefined' && window.hasUnsavedModels)),
      clear: () => {
        modelState.modelsDirty = false;
        modelState.policyDirty = false;
        modelState.pricesDirty = false;
        modelState.aliasDraftError = '';
        modelPriceFXDirty = false;
        if (typeof window !== 'undefined') window.hasUnsavedModels = false;
      },
      save: async () => {
        const anyDirty = modelState.modelsDirty || modelState.policyDirty || modelState.pricesDirty;
        if (modelState.modelsDirty || (!anyDirty && modelState.activeTab === 'specs')) {
          const ok = await saveModels();
          if (!ok) return false;
        }
        if (modelState.policyDirty || (!anyDirty && modelState.activeTab === 'policy')) {
          const ok = await saveModelPolicy();
          if (!ok) return false;
        }
        if (modelState.pricesDirty || (!anyDirty && modelState.activeTab === 'prices')) {
          const ok = await saveModelPrices();
          if (!ok) return false;
        }
        return true;
      },
      discard: () => loadModels({ preserveSelection: true, preserveTab: true }),
      label: '模型与计价有未保存更改',
    });
  }
}

function normalizeVariantSwitches(raw) {
  const src = raw && typeof raw === 'object' ? raw : {};
  return {
    fake_stream: src.fake_stream !== false,
    anti_truncate: src.anti_truncate !== false,
    search: src.search !== false,
    anti_truncate_search: src.anti_truncate_search !== false,
  };
}

function syncVariantSwitchesUI() {
  const vs = modelState.variantSwitches || normalizeVariantSwitches(null);
  const map = {
    fake_stream: 'variant_fake_stream',
    anti_truncate: 'variant_anti_truncate',
    search: 'variant_search',
    anti_truncate_search: 'variant_anti_truncate_search',
  };
  for (const [k, id] of Object.entries(map)) {
    const el = $('#' + id);
    if (el) el.checked = vs[k] !== false;
  }
}

function readVariantSwitchesFromUI() {
  const cur = modelState.variantSwitches || normalizeVariantSwitches(null);
  const readOne = (id, fallback) => {
    const el = $('#' + id);
    return el ? !!el.checked : fallback;
  };
  return {
    fake_stream: readOne('variant_fake_stream', cur.fake_stream),
    anti_truncate: readOne('variant_anti_truncate', cur.anti_truncate),
    search: readOne('variant_search', cur.search),
    anti_truncate_search: readOne('variant_anti_truncate_search', cur.anti_truncate_search),
  };
}

function onVariantSwitchChange() {
  modelState.variantSwitches = readVariantSwitchesFromUI();
  markModelsDirty(true);
}

async function loadModels(opts = {}) {
  registerModelsDirtyHandler();
  let d;
  let settingsRes = { settings: {} };
  try {
    const reqs = [API.models.get()];
    if (API.settings && typeof API.settings.get === 'function') {
      reqs.push(API.settings.get().catch(() => ({ settings: {} })));
    }
    const res = await Promise.all(reqs);
    d = res[0] || {};
    if (res[1]) settingsRes = res[1];
  } catch (e) {
    toast('加载模型配置失败: ' + e.message, 'err');
    return;
  }

  modelState.models = uniqueStrings(d.models || []);
  modelState.variantSwitches = normalizeVariantSwitches(d.variant_switches);
  modelState.aliasMap = {};
  modelState.aliasDraftError = '';
  const boundTargets = new Set();
  Object.entries(d.alias_map || {}).forEach(([k, v]) => {
    const ak = String(k || '').trim();
    const av = normalizeModelKey(v);
    if (!ak || !av || /\s/.test(ak) || boundTargets.has(av)) return;
    boundTargets.add(av);
    modelState.aliasMap[ak] = av;
  });

  modelState.builtinSpecs = {};
  Object.entries(d.builtin_specs || {}).forEach(([k, v]) => {
    const key = normalizeModelKey(k);
    if (key) modelState.builtinSpecs[key] = normalizeSpec(v, inferModelFamily(key));
  });

  modelState.customSpecs = {};
  Object.entries(d.specs || {}).forEach(([k, v]) => {
    const key = normalizeModelKey(k);
    if (key) modelState.customSpecs[key] = normalizeSpec(v, inferModelFamily(key));
  });

  modelState.effectiveSpecs = {};
  Object.entries(d.effective_specs || {}).forEach(([k, v]) => {
    const key = normalizeModelKey(k);
    if (key) modelState.effectiveSpecs[key] = normalizeSpec(v, inferModelFamily(key));
  });
  allCatalogModelIds().forEach((id) => {
    if (!modelState.effectiveSpecs[id]) {
      modelState.effectiveSpecs[id] = getEffectiveSpec(id);
    }
  });

  const presets = Array.isArray(d.presets) && d.presets.length ? d.presets : FALLBACK_MODEL_PRESETS;
  modelState.presets = presets.map((p) => ({
    id: String(p.id || ''),
    label: String(p.label || p.id || ''),
    description: String(p.description || ''),
    spec: normalizeSpec(p.spec || {}, p.spec && p.spec.family ? p.spec.family : 'text'),
  }));

  modelState.policySettings = settingsRes.settings || settingsRes || {};
  modelState.cloneOpen = false;

  const allIds = allCatalogModelIds();
  if (opts.preserveSelection && modelState.selectedId) {
    const normSel = normalizeSpecKey(modelState.selectedId);
    const matched = allIds.find((x) => x === modelState.selectedId || normalizeSpecKey(x) === normSel);
    modelState.selectedId = matched || allIds[0] || '';
  } else {
    modelState.selectedId = allIds[0] || '';
  }
  if (!opts.preserveTab) {
    modelState.activeTab = 'specs';
  }

  if (!opts.keepModelsDirty) modelState.modelsDirty = false;
  if (!opts.keepPolicyDirty) modelState.policyDirty = false;
  if (!opts.keepPricesDirty) {
    modelState.pricesDirty = false;
    modelPriceFXDirty = false;
  }
  updateDirtyIndicators();

  syncVariantSwitchesUI();
  renderPresetOptions();
  renderModelsSidebar();
  renderModelEditor();
  renderPolicyTab();
  if (!opts.keepPricesDirty) {
    renderPricesTab();
  }
  switchModelsTab(modelState.activeTab);
}

function switchModelsTab(tab) {
  const valid = ['specs', 'policy', 'prices'].includes(tab) ? tab : 'specs';
  modelState.activeTab = valid;

  if (typeof document !== 'undefined' && document.querySelectorAll) {
    document.querySelectorAll('#page-models .models-tab').forEach((btn) => {
      const on = btn.dataset && btn.dataset.mtab === valid;
      btn.classList.toggle('active', on);
      if (btn.setAttribute) btn.setAttribute('aria-selected', on ? 'true' : 'false');
    });
  }

  const specsPanel = $('#modelsTabSpecs');
  const policyPanel = $('#modelsTabPolicy');
  const pricesPanel = $('#modelsTabPrices');
  if (specsPanel) specsPanel.classList.toggle('hidden', valid !== 'specs');
  if (policyPanel) policyPanel.classList.toggle('hidden', valid !== 'policy');
  if (pricesPanel) pricesPanel.classList.toggle('hidden', valid !== 'prices');
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('models');
  }
}

function setModelFamilyFilter(family) {
  modelState.familyFilter = ['all', 'text', 'image', 'audio'].includes(family) ? family : 'all';
  renderModelsSidebar();
}

function setModelSearchQuery(q) {
  modelState.searchQuery = String(q || '').trim().toLowerCase();
  renderModelsSidebar();
}

function getFilteredModelIds() {
  const allIds = allCatalogModelIds();
  const q = modelState.searchQuery;
  const fam = modelState.familyFilter;
  return allIds.filter((id) => {
    const spec = getEffectiveSpec(id);
    if (fam !== 'all' && spec.family !== fam) return false;
    if (!q) return true;
    if (id.toLowerCase().includes(q)) return true;
    const alias = aliasForModel(id);
    return !!(alias && alias.toLowerCase().includes(q));
  });
}

function wireCatalogListEvents(listEl) {
  if (!listEl || listEl._modelsWired || typeof listEl.addEventListener !== 'function') return;
  listEl._modelsWired = true;
  listEl.addEventListener('click', (e) => {
    const target = e.target;
    if (!target) return;
    if (target.closest && target.closest('.model-item-expose')) return;
    const item = target.closest ? target.closest('.model-item') : null;
    if (item && item.dataset && item.dataset.modelId) {
      selectModel(item.dataset.modelId);
    }
  });
  listEl.addEventListener('change', (e) => {
    const target = e.target;
    if (!target || !target.classList || !target.classList.contains('model-item-expose')) return;
    const id = target.dataset ? target.dataset.modelId : '';
    if (id) toggleModelExposed(id, !!target.checked);
  });
}

function renderModelsSidebar() {
  const allIds = allCatalogModelIds();
  const counts = { all: allIds.length, text: 0, image: 0, audio: 0 };
  allIds.forEach((id) => {
    const fam = getEffectiveSpec(id).family;
    if (counts[fam] !== undefined) counts[fam]++;
  });

  const tabCount = $('#modelsTabCount');
  if (tabCount) tabCount.textContent = `(${modelState.models.length}/${allIds.length})`;

  const pillsEl = $('#modelsFamilyPills');
  if (pillsEl) {
    const pills = [
      ['all', '全部'],
      ['text', '文本'],
      ['image', '图像'],
      ['audio', '音频'],
    ];
    pillsEl.innerHTML = pills.map(([k, label]) => (
      `<button type="button" class="models-pill${modelState.familyFilter === k ? ' active' : ''}" data-family="${k}" onclick="setModelFamilyFilter('${k}')">${label} ${counts[k]}</button>`
    )).join('');
  }

  const filtered = getFilteredModelIds();
  const summaryEl = $('#modelsListSummary');
  if (summaryEl) {
    summaryEl.textContent = `显示 ${filtered.length} / ${allIds.length} 个 · 已启用 ${modelState.models.length} 个`;
  }

  const listEl = $('#modelsCatalogList');
  if (!listEl) return;
  wireCatalogListEvents(listEl);

  if (!filtered.length) {
    listEl.innerHTML = '<div class="models-empty-state">没有匹配的模型，可清除筛选或点击上方「+ 添加模型」。</div>';
    return;
  }

  listEl.innerHTML = filtered.map((id) => {
    const spec = getEffectiveSpec(id);
    const exposed = modelState.models.includes(id);
    const custom = isCustomSpecModel(id);
    const builtin = isBuiltinModel(id);
    const active = id === modelState.selectedId;
    const famLabel = MODEL_FAMILY_LABELS[spec.family] || spec.family;
    const sourceBadge = custom
      ? '<span class="model-badge source-custom">自定义</span>'
      : builtin
        ? '<span class="model-badge source-builtin">内置</span>'
        : '<span class="model-badge source-builtin">默认推导</span>';
    const unexposedBadge = exposed ? '' : '<span class="model-badge source-unexposed">未暴露</span>';
    const waitBadge = spec.express_attempt_wait_sec > 0
      ? `<span class="model-badge model-wait-badge">排队 ${esc(spec.express_attempt_wait_sec)}s</span>`
      : '';
    const summary = buildModelSummary(id, spec);

    return `<div class="model-item${active ? ' active' : ''}${exposed ? '' : ' unexposed'}" data-model-id="${esc(id)}">
      <div class="model-item-top">
        <input type="checkbox" class="model-item-expose" data-model-id="${esc(id)}" ${exposed ? 'checked' : ''} aria-label="对外暴露 ${esc(id)}" title="勾选后在 /v1/models 与 /v1beta/models 对外暴露">
        <span class="model-item-id font-mono" title="${esc(id)}">${esc(id)}</span>
      </div>
      <div class="model-item-meta">
        <span class="model-badge family-${esc(spec.family)}">${esc(famLabel)}</span>
        ${sourceBadge}
        ${unexposedBadge}
        ${waitBadge}
        <span class="model-item-summary">${esc(summary)}</span>
      </div>
    </div>`;
  }).join('');
}

function selectModel(id) {
  const clean = normalizeModelKey(id);
  if (!clean) return;
  if (modelState.aliasDraftError) {
    toast('请先修正当前模型的唯一别名格式错误', 'err');
    return;
  }
  modelState.selectedId = clean;
  modelState.cloneOpen = false;
  modelState.aliasDraftError = '';
  renderModelsSidebar();
  renderModelEditor();
}

function toggleModelExposed(id, exposed) {
  const clean = normalizeModelKey(id);
  if (!clean) return;
  const idx = modelState.models.indexOf(clean);
  if (exposed && idx < 0) {
    modelState.models.push(clean);
  } else if (!exposed && idx >= 0) {
    modelState.models.splice(idx, 1);
  } else {
    return;
  }
  markModelsDirty(true);
  renderModelsSidebar();
  if (modelState.selectedId === clean) renderModelEditor();
}

function renderPresetOptions() {
  const sel = $('#newModelPreset');
  if (!sel) return;
  sel.innerHTML = modelState.presets.map((p) => (
    `<option value="${esc(p.id)}">${esc(p.label)}</option>`
  )).join('');
  onNewModelPresetChange();
}

function onNewModelPresetChange() {
  const sel = $('#newModelPreset');
  const descEl = $('#newModelPresetDesc');
  if (!sel || !descEl) return;
  const preset = modelState.presets.find((p) => p.id === sel.value) || modelState.presets[0];
  if (!preset) {
    descEl.textContent = '';
    return;
  }
  const fam = MODEL_FAMILY_LABELS[preset.spec.family] || preset.spec.family;
  const summary = buildModelSummary('', preset.spec);
  descEl.textContent = `${preset.description}${summary ? '（' + fam + ' · ' + summary + '）' : ''}`;
}

function toggleAddModelPanel(forceOpen) {
  const panel = $('#addModelPanel');
  if (!panel) return;
  const open = typeof forceOpen === 'boolean' ? forceOpen : panel.classList.contains('hidden');
  panel.classList.toggle('hidden', !open);
  const errEl = $('#newModelErr');
  if (errEl) errEl.textContent = '';
  if (open) {
    renderPresetOptions();
    const idEl = $('#newModelId');
    if (idEl) {
      idEl.value = '';
      if (typeof idEl.focus === 'function') idEl.focus();
    }
    const expEl = $('#newModelExpose');
    if (expEl) expEl.checked = true;
  }
}

function validateNewModelId(id) {
  if (!id) return '请输入新模型 ID';
  if (/\s/.test(id)) return '模型 ID 不能包含空格或换行';
  if (id.includes('=')) return '模型 ID 不能包含等号 (=)';
  const norm = normalizeSpecKey(id);
  if (!norm) return '模型 ID 无效';
  const existing = allCatalogModelIds();
  if (existing.some((x) => x === id || normalizeSpecKey(x) === norm)) {
    return '模型 ID 已存在，请更换其他名称';
  }
  if (Object.keys(modelState.aliasMap).some((a) => a.toLowerCase() === id.toLowerCase())) {
    return '该名称已被现有模型别名占用，请更换其他 ID';
  }
  return '';
}

function confirmAddModel(idArg, presetIdArg, exposeArg) {
  const idInput = $('#newModelId');
  const presetInput = $('#newModelPreset');
  const exposeInput = $('#newModelExpose');
  const errEl = $('#newModelErr');

  const id = normalizeModelKey(idArg !== undefined ? idArg : (idInput ? idInput.value : ''));
  const presetId = presetIdArg !== undefined ? String(presetIdArg) : (presetInput ? presetInput.value : '');
  const expose = exposeArg !== undefined ? !!exposeArg : (exposeInput ? !!exposeInput.checked : true);

  const errMsg = validateNewModelId(id);
  if (errMsg) {
    if (errEl) errEl.textContent = errMsg;
    else toast(errMsg, 'err');
    return false;
  }

  const preset = modelState.presets.find((p) => p.id === presetId) || modelState.presets[0];
  const spec = preset ? cloneSpec(preset.spec) : normalizeSpec({ family: inferModelFamily(id) }, inferModelFamily(id));
  const specKey = normalizeSpecKey(id) || id;

  modelState.customSpecs[specKey] = spec;
  modelState.effectiveSpecs[specKey] = cloneSpec(spec);
  if (expose && !modelState.models.includes(id)) {
    modelState.models.push(id);
  }
  if (modelState.familyFilter !== 'all' && modelState.familyFilter !== spec.family) {
    modelState.familyFilter = 'all';
  }
  modelState.selectedId = id;
  modelState.cloneOpen = false;
  modelState.aliasDraftError = '';
  markModelsDirty(true);
  toggleAddModelPanel(false);
  renderModelsSidebar();
  renderModelEditor();
  toast('已创建模型 ' + id + '，保存后生效', 'ok');
  return true;
}

function cloneSelectedModel(newIdArg) {
  const srcId = modelState.selectedId;
  if (!srcId) return false;
  const input = $('#cloneModelIdInput');
  const errEl = $('#cloneModelErr');
  const newId = normalizeModelKey(newIdArg !== undefined ? newIdArg : (input ? input.value : ''));
  const errMsg = validateNewModelId(newId);
  if (errMsg) {
    if (errEl) errEl.textContent = errMsg;
    else toast(errMsg, 'err');
    return false;
  }
  const cloned = cloneSpec(getEffectiveSpec(srcId));
  const specKey = normalizeSpecKey(newId) || newId;
  modelState.customSpecs[specKey] = cloned;
  modelState.effectiveSpecs[specKey] = cloneSpec(cloned);
  if (!modelState.models.includes(newId)) {
    modelState.models.push(newId);
  }
  modelState.selectedId = newId;
  modelState.cloneOpen = false;
  modelState.aliasDraftError = '';
  markModelsDirty(true);
  renderModelsSidebar();
  renderModelEditor();
  toast('已复制为 ' + newId + '，保存后生效', 'ok');
  return true;
}

function resetSelectedModelSpec() {
  const id = modelState.selectedId;
  if (!id) return false;
  const builtin = getBuiltinSpec(id);
  if (!builtin) {
    toast('当前为自定义模型，没有对应的内置默认规格', 'err');
    return false;
  }
  const ck = findSpecKey(modelState.customSpecs, id);
  if (ck) delete modelState.customSpecs[ck];
  const ek = findSpecKey(modelState.effectiveSpecs, id) || normalizeSpecKey(id) || id;
  modelState.effectiveSpecs[ek] = cloneSpec(builtin);
  markModelsDirty(true);
  renderModelsSidebar();
  renderModelEditor();
  toast('已恢复 ' + id + ' 为内置默认规格，保存后生效', 'ok');
  return true;
}

function deleteSelectedModel() {
  const id = modelState.selectedId;
  if (!id) return false;
  if (isBuiltinModel(id)) {
    toast('内置模型不可彻底删除，可关闭「对外暴露」将其隐藏', 'err');
    return false;
  }
  const normId = normalizeSpecKey(id);
  const ck = findSpecKey(modelState.customSpecs, id);
  if (ck) delete modelState.customSpecs[ck];
  const ek = findSpecKey(modelState.effectiveSpecs, id);
  if (ek) delete modelState.effectiveSpecs[ek];
  modelState.models = modelState.models.filter((m) => m !== id && normalizeSpecKey(m) !== normId);
  Object.keys(modelState.aliasMap).forEach((alias) => {
    if (modelState.aliasMap[alias] === id || normalizeSpecKey(modelState.aliasMap[alias]) === normId) {
      delete modelState.aliasMap[alias];
    }
  });
  const remaining = allCatalogModelIds();
  modelState.selectedId = remaining[0] || '';
  modelState.cloneOpen = false;
  modelState.aliasDraftError = '';
  markModelsDirty(true);
  renderModelsSidebar();
  renderModelEditor();
  toast('已删除自定义模型 ' + id + '，保存后生效', 'ok');
  return true;
}

function validateUniqueAliasForModel(targetId, rawAlias) {
  const str = String(rawAlias ?? '');
  if (str === '') return '';
  if (/\s/.test(str)) {
    return '模型别名不能包含空格或空白字符';
  }
  if (str.includes('=')) {
    return '模型别名不能包含等号 (=)';
  }
  if (str === targetId || normalizeSpecKey(str) === normalizeSpecKey(targetId)) {
    return '模型别名不能与当前模型 ID 本身相同';
  }
  const allIds = allCatalogModelIds();
  const clashId = allIds.find((m) => m !== targetId && (m.toLowerCase() === str.toLowerCase() || normalizeSpecKey(m) === normalizeSpecKey(str)));
  if (clashId) {
    return `该名称与已有模型 ID「${clashId}」重复`;
  }
  for (const [alias, existingTarget] of Object.entries(modelState.aliasMap)) {
    if (existingTarget !== targetId && alias.toLowerCase() === str.toLowerCase()) {
      return `该别名已被模型「${existingTarget}」占用（1:1 唯一约束）`;
    }
  }
  return '';
}

function setSelectedModelAlias(rawAlias) {
  const target = modelState.selectedId;
  if (!target) return false;
  const val = String(rawAlias ?? '');
  const errEl = $('#modelAliasErr');
  const errMsg = validateUniqueAliasForModel(target, val);
  modelState.aliasDraftError = errMsg;
  if (errEl) errEl.textContent = errMsg;
  markModelsDirty(true);

  if (errMsg) {
    return false;
  }

  Object.keys(modelState.aliasMap).forEach((k) => {
    if (modelState.aliasMap[k] === target) {
      delete modelState.aliasMap[k];
    }
  });
  if (val !== '') {
    modelState.aliasMap[val] = target;
  }
  renderModelsSidebar();
  return true;
}

function commitSelectedSpec(nextSpec, opts = {}) {
  const id = modelState.selectedId;
  if (!id) return;
  const normalized = normalizeSpec(nextSpec, nextSpec.family);
  const builtin = getBuiltinSpec(id);
  const existingCk = findSpecKey(modelState.customSpecs, id);
  const ck = existingCk || normalizeSpecKey(id) || id;
  const ek = findSpecKey(modelState.effectiveSpecs, id) || normalizeSpecKey(id) || id;

  if (builtin && specsEqual(normalized, builtin)) {
    if (existingCk) {
      delete modelState.customSpecs[existingCk];
    }
    modelState.effectiveSpecs[ek] = cloneSpec(builtin);
  } else {
    modelState.customSpecs[ck] = normalized;
    modelState.effectiveSpecs[ek] = cloneSpec(normalized);
  }

  markModelsDirty(true);
  renderModelsSidebar();
  if (opts.rerenderEditor) {
    renderModelEditor();
  } else {
    refreshEditorHeaderState();
  }
}

function updateSelectedSpecField(field, value) {
  const id = modelState.selectedId;
  if (!id) return;
  const spec = cloneSpec(getEffectiveSpec(id));
  let needRerender = false;

  switch (field) {
    case 'family': {
      if (!MODEL_FAMILY_LABELS[value]) return;
      spec.family = value;
      if (value === 'image') {
        if (!spec.supported_sizes.length) spec.supported_sizes = ['1K', '2K', '4K'];
        if (!spec.default_size || !spec.supported_sizes.includes(spec.default_size)) spec.default_size = spec.supported_sizes[0];
        if (!spec.supported_ratios.length) spec.supported_ratios = ['1:1', '3:2', '2:3', '3:4', '4:3', '9:16', '16:9'];
        if (!spec.default_ratio || !spec.supported_ratios.includes(spec.default_ratio)) spec.default_ratio = spec.supported_ratios[0];
        if (!spec.supported_mimes.length) spec.supported_mimes = ['image/png', 'image/jpeg'];
      }
      needRerender = true;
      break;
    }
    case 'thinking_mechanism': {
      if (!['none', 'level', 'budget'].includes(value)) return;
      spec.thinking_mechanism = value;
      if (value === 'level' && !spec.allowed_levels.length) {
        spec.allowed_levels = ['LOW', 'MEDIUM', 'HIGH'];
      }
      if (value === 'budget' && spec.max_thinking_budget <= 0) {
        spec.max_thinking_budget = 24576;
      }
      needRerender = true;
      break;
    }
    case 'input_token_limit':
    case 'max_output_tokens':
    case 'max_thinking_budget':
    case 'express_attempt_wait_sec':
      spec[field] = parseIntNonNeg(value, 0);
      break;
    case 'max_temperature':
    case 'max_top_p':
      spec[field] = parseFloatNonNeg(value, 0);
      break;
    case 'default_temperature':
    case 'default_top_p':
      spec[field] = parseNullableFloat(value);
      break;
    case 'allow_temperature':
    case 'allow_top_p':
      spec[field] = !!value;
      needRerender = true;
      break;
    case 'allow_top_k':
    case 'allow_penalty':
    case 'allow_search':
    case 'search_auto_bind_maps':
    case 'search_web_and_image':
    case 'allow_code_execution':
    case 'supports_tools':
    case 'supports_system':
    case 'native_tool_protocol':
    case 'thought_signature_fallback':
    case 'supports_argument_stream':
    case 'convert_trailing_prefill':
    case 'reject_explicit_cache':
    case 'global_endpoint_only':
    case 'hybrid_text_image':
      spec[field] = !!value;
      break;
    case 'allow_auto_ratio':
      spec.allow_auto_ratio = !!value;
      if (spec.allow_auto_ratio) {
        if (!spec.supported_ratios.includes('auto')) {
          spec.supported_ratios = orderByCanonical(spec.supported_ratios.concat(['auto']), IMAGE_RATIO_OPTIONS);
        }
      } else {
        spec.supported_ratios = spec.supported_ratios.filter((r) => r !== 'auto');
        if (spec.default_ratio === 'auto') {
          spec.default_ratio = spec.supported_ratios[0] || '';
        }
      }
      needRerender = true;
      break;
    case 'default_size':
      spec.default_size = String(value || '').trim();
      break;
    case 'default_ratio':
      spec.default_ratio = String(value || '').trim();
      break;
    case 'allowed_levels':
      spec.allowed_levels = orderByCanonical(value, THINKING_LEVEL_OPTIONS);
      needRerender = true;
      break;
    case 'supported_sizes':
      spec.supported_sizes = orderByCanonical(value, IMAGE_SIZE_OPTIONS);
      if (spec.supported_sizes.length && !spec.supported_sizes.includes(spec.default_size)) {
        spec.default_size = spec.supported_sizes[0];
      }
      needRerender = true;
      break;
    case 'supported_ratios':
      spec.supported_ratios = orderByCanonical(value, IMAGE_RATIO_OPTIONS);
      spec.allow_auto_ratio = spec.supported_ratios.includes('auto');
      if (spec.supported_ratios.length && !spec.supported_ratios.includes(spec.default_ratio)) {
        spec.default_ratio = spec.supported_ratios[0];
      } else if (!spec.supported_ratios.length) {
        spec.default_ratio = '';
      }
      needRerender = true;
      break;
    case 'supported_mimes':
      spec.supported_mimes = orderByCanonical(value, IMAGE_MIME_OPTIONS);
      needRerender = true;
      break;
    default:
      return;
  }

  commitSelectedSpec(spec, { rerenderEditor: needRerender });
}

function toggleSelectedSpecArrayItem(field, item, checked) {
  const id = modelState.selectedId;
  if (!id) return;
  const spec = getEffectiveSpec(id);
  const current = Array.isArray(spec[field]) ? spec[field].slice() : [];
  const next = checked
    ? uniqueStrings(current.concat([item]))
    : current.filter((x) => x !== item);
  updateSelectedSpecField(field, next);
}

function refreshEditorHeaderState() {
  const id = modelState.selectedId;
  if (!id) return;
  const resetBtn = $('#btnResetModelSpec');
  if (resetBtn) {
    resetBtn.classList.toggle('hidden', !(isBuiltinModel(id) && isCustomSpecModel(id)));
  }
  const sourceBadge = $('#modelEditorSourceBadge');
  if (sourceBadge) {
    const custom = isCustomSpecModel(id);
    const builtin = isBuiltinModel(id);
    sourceBadge.textContent = custom ? (builtin ? '已覆写内置规格' : '自定义模型') : (builtin ? '内置默认' : '默认推导');
    sourceBadge.className = 'model-badge ' + (custom ? 'source-custom' : 'source-builtin');
  }
  const waitBadgeEl = $('#modelEditorWaitBadge');
  if (waitBadgeEl) {
    const curSpec = getEffectiveSpec(id);
    const sec = curSpec.express_attempt_wait_sec || 0;
    waitBadgeEl.textContent = sec > 0 ? `排队 ${sec}s` : '';
    waitBadgeEl.classList.toggle('hidden', sec <= 0);
  }
}

function wireEditorEvents(editorEl) {
  if (!editorEl || editorEl._modelsWired || typeof editorEl.addEventListener !== 'function') return;
  editorEl._modelsWired = true;

  editorEl.addEventListener('click', (e) => {
    const btn = e.target && e.target.closest ? e.target.closest('[data-act]') : null;
    if (!btn || !btn.dataset) return;
    const act = btn.dataset.act;
    if (act === 'toggle-clone') {
      modelState.cloneOpen = !modelState.cloneOpen;
      renderModelEditor();
      if (modelState.cloneOpen) {
        const inp = $('#cloneModelIdInput');
        if (inp && typeof inp.focus === 'function') inp.focus();
      }
    } else if (act === 'confirm-clone') {
      cloneSelectedModel();
    } else if (act === 'cancel-clone') {
      modelState.cloneOpen = false;
      renderModelEditor();
    } else if (act === 'reset-spec') {
      resetSelectedModelSpec();
    } else if (act === 'delete-model') {
      deleteSelectedModel();
    }
  });

  const handleFieldEvent = (e) => {
    const target = e.target;
    if (!target) return;
    if (target.id === 'modelAliasInput') {
      setSelectedModelAlias(target.value);
      return;
    }
    if (!target.dataset) return;
    if (target.dataset.specArray) {
      if (e.type !== 'change') return;
      toggleSelectedSpecArrayItem(target.dataset.specArray, target.value, !!target.checked);
      return;
    }
    const field = target.dataset.specField;
    if (!field) return;
    const type = target.dataset.specType || '';
    if (type === 'exposed') {
      if (e.type !== 'change') return;
      toggleModelExposed(modelState.selectedId, !!target.checked);
    } else if (type === 'bool') {
      if (e.type !== 'change') return;
      updateSelectedSpecField(field, !!target.checked);
    } else if (type === 'select') {
      if (e.type !== 'change') return;
      updateSelectedSpecField(field, target.value);
    } else if (type === 'int' || type === 'float' || type === 'nullable-float') {
      updateSelectedSpecField(field, target.value);
    }
  };

  editorEl.addEventListener('change', handleFieldEvent);
  editorEl.addEventListener('input', handleFieldEvent);
  editorEl.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || !e.target) return;
    if (e.target.id === 'cloneModelIdInput') {
      e.preventDefault();
      cloneSelectedModel();
    }
  });
}

function renderBoolSpecField(field, label, desc, checked, extraClass = '') {
  return `<div class="field bool ${extraClass}">
    <div class="min-w-0">
      <label for="spec_${field}">${esc(label)}</label>
      ${desc ? `<div class="desc mt-4px">${esc(desc)}</div>` : ''}
    </div>
    <label class="toggle">
      <input type="checkbox" id="spec_${field}" data-spec-field="${field}" data-spec-type="bool" ${checked ? 'checked' : ''}>
      <span class="track"></span>
    </label>
  </div>`;
}

function renderChipGroup(field, options, selected) {
  const selSet = new Set(selected || []);
  return `<div class="model-chip-group">${options.map((opt) => {
    const on = selSet.has(opt);
    return `<label class="model-chip${on ? ' checked' : ''}">
      <input type="checkbox" data-spec-array="${field}" value="${esc(opt)}" ${on ? 'checked' : ''}>
      <span>${esc(opt)}</span>
    </label>`;
  }).join('')}</div>`;
}

function renderModelEditor() {
  const editorEl = $('#modelSpecEditor');
  if (!editorEl) return;
  wireEditorEvents(editorEl);

  const id = modelState.selectedId;
  if (!id) {
    editorEl.innerHTML = '<div class="models-empty-state">请从左侧选择模型，或点击「+ 添加模型」。</div>';
    return;
  }

  const spec = getEffectiveSpec(id);
  const exposed = modelState.models.includes(id);
  const builtin = isBuiltinModel(id);
  const custom = isCustomSpecModel(id);
  const curAlias = aliasForModel(id);
  const famLabel = MODEL_FAMILY_LABELS[spec.family] || spec.family;
  const sourceLabel = custom ? (builtin ? '已覆写内置规格' : '自定义模型') : (builtin ? '内置默认' : '默认推导');

  const sizeOptions = spec.supported_sizes.length ? spec.supported_sizes : IMAGE_SIZE_OPTIONS;
  const ratioOptions = spec.supported_ratios.length ? spec.supported_ratios : IMAGE_RATIO_OPTIONS;

  const cloneRowHtml = modelState.cloneOpen ? `
    <div class="model-clone-row" id="cloneModelRow">
      <label for="cloneModelIdInput" class="sr-only">新克隆模型 ID</label>
      <input type="text" id="cloneModelIdInput" class="font-mono" placeholder="输入新模型 ID（将复制当前全部规格）" value="${esc(id + '-copy')}">
      <button type="button" class="btn" data-act="confirm-clone">确认复制</button>
      <button type="button" class="btn ghost" data-act="cancel-clone">取消</button>
      <div class="err m-0" id="cloneModelErr"></div>
    </div>` : '';

  const imageSectionHtml = spec.family === 'image' ? `
    <div class="model-spec-section" id="specSectionImage">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">6. 图像参数</div>
      </div>
      <div class="model-spec-grid mb-14">
        <div class="field field-full">
          <div class="field-heading">支持的分辨率</div>
          ${renderChipGroup('supported_sizes', IMAGE_SIZE_OPTIONS, spec.supported_sizes)}
        </div>
        <div class="field">
          <label for="spec_default_size">默认分辨率</label>
          <select id="spec_default_size" data-spec-field="default_size" data-spec-type="select">
            <option value="">自动（沿用全局默认）</option>
            ${sizeOptions.map((sz) => `<option value="${esc(sz)}" ${spec.default_size === sz ? 'selected' : ''}>${esc(sz)}</option>`).join('')}
          </select>
        </div>
        <div class="field">
          <label for="spec_default_ratio">默认宽高比</label>
          <select id="spec_default_ratio" data-spec-field="default_ratio" data-spec-type="select">
            <option value="">自动</option>
            ${ratioOptions.map((rt) => `<option value="${esc(rt)}" ${spec.default_ratio === rt ? 'selected' : ''}>${esc(rt)}</option>`).join('')}
          </select>
        </div>
        <div class="field field-full">
          <div class="field-heading">支持的宽高比</div>
          ${renderChipGroup('supported_ratios', IMAGE_RATIO_OPTIONS, spec.supported_ratios)}
        </div>
        <div class="field field-full">
          <div class="field-heading">支持的输出格式</div>
          ${renderChipGroup('supported_mimes', IMAGE_MIME_OPTIONS, spec.supported_mimes)}
        </div>
      </div>
      <div class="toggle-stack">
        ${renderBoolSpecField('allow_auto_ratio', '允许 auto 宽高比', '允许由模型自动决定画面比例。', spec.allow_auto_ratio)}
        ${renderBoolSpecField('hybrid_text_image', '支持图文混合输出', '允许单次响应同时返回文字与图片。', spec.hybrid_text_image)}
      </div>
    </div>` : '';

  editorEl.innerHTML = `
    <div class="model-editor-head">
      <div class="min-w-0">
        <h3 class="model-editor-title font-mono">${esc(id)}</h3>
        <div class="model-editor-badges">
          <span class="model-badge family-${esc(spec.family)}">${esc(famLabel)}</span>
          <span id="modelEditorSourceBadge" class="model-badge ${custom ? 'source-custom' : 'source-builtin'}">${esc(sourceLabel)}</span>
          <span class="model-badge ${exposed ? 'source-builtin' : 'source-unexposed'}">${exposed ? '已对外暴露' : '未对外暴露'}</span>
          ${spec.global_endpoint_only ? '<span class="model-badge family-image">仅限 Global 端点</span>' : ''}
          <span id="modelEditorWaitBadge" class="model-badge model-wait-badge${spec.express_attempt_wait_sec > 0 ? '' : ' hidden'}">${spec.express_attempt_wait_sec > 0 ? `排队 ${esc(spec.express_attempt_wait_sec)}s` : ''}</span>
        </div>
      </div>
      <div class="model-editor-actions">
        <button type="button" class="btn ghost" data-act="toggle-clone">复制为新模型</button>
        ${builtin ? `<button type="button" class="btn ghost${custom ? '' : ' hidden'}" id="btnResetModelSpec" data-act="reset-spec">恢复内置默认</button>` : ''}
        ${!builtin ? '<button type="button" class="btn danger" id="btnDeleteModel" data-act="delete-model">删除自定义模型</button>' : ''}
      </div>
    </div>

    ${cloneRowHtml}

    <div class="model-spec-section">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">1. 基础设置</div>
      </div>

      <div class="toggle-stack mb-16">
        <div class="field bool">
          <div class="min-w-0">
            <label for="spec_exposed">对外开放此模型</label>
            <div class="desc mt-4px">开启后出现在 /v1/models 与 /v1beta/models（文本模型自动提供 -抗截断、-假流式、-搜索、-抗截断与搜索 后缀）。</div>
          </div>
          <label class="toggle">
            <input type="checkbox" id="spec_exposed" data-spec-field="exposed" data-spec-type="exposed" ${exposed ? 'checked' : ''}>
            <span class="track"></span>
          </label>
        </div>
      </div>

      <div class="field mb-16">
        <label for="modelAliasInput">模型别名（选填，不可含空格）</label>
        <input type="text" id="modelAliasInput" class="font-mono" autocomplete="off" spellcheck="false" placeholder="留空不设别名" value="${esc(curAlias)}">
        <div class="err m-0 mt-4px" id="modelAliasErr" role="alert">${esc(modelState.aliasDraftError || '')}</div>
        <div class="desc">每个模型最多绑定 1 个别名，不可与其他模型 ID 或别名重复。</div>
      </div>

      <div class="model-spec-grid">
        <div class="field field-full">
          <label for="spec_family">模型类型</label>
          <select id="spec_family" data-spec-field="family" data-spec-type="select">
            <option value="text" ${spec.family === 'text' ? 'selected' : ''}>文本对话 (text)</option>
            <option value="image" ${spec.family === 'image' ? 'selected' : ''}>图像生成 (image)</option>
            <option value="audio" ${spec.family === 'audio' ? 'selected' : ''}>语音合成 (audio)</option>
          </select>
        </div>
        <div class="field">
          <label for="spec_input_token_limit">最大输入 Token</label>
          <input type="number" id="spec_input_token_limit" min="0" step="1" data-spec-field="input_token_limit" data-spec-type="int" value="${esc(spec.input_token_limit)}">
        </div>
        <div class="field">
          <label for="spec_max_output_tokens">最大输出 Token</label>
          <input type="number" id="spec_max_output_tokens" min="0" step="1" data-spec-field="max_output_tokens" data-spec-type="int" value="${esc(spec.max_output_tokens)}">
        </div>
        <div class="field field-full">
          <label for="spec_express_attempt_wait_sec">独立排队超时（秒，仅流式生效，填 0 沿用全局默认）</label>
          <input type="number" id="spec_express_attempt_wait_sec" min="0" step="1" data-spec-field="express_attempt_wait_sec" data-spec-type="int" value="${esc(spec.express_attempt_wait_sec)}">
          <div class="desc">填 0 使用全局默认排队超时；客户端 URL /cs 参数优先。</div>
        </div>
      </div>
    </div>

    <div class="model-spec-section">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">2. 采样参数控制</div>
      </div>

      <div class="model-sampling-group">
        <div class="toggle-stack">
          ${renderBoolSpecField('allow_temperature', '允许 Temperature', '关闭时自动移除请求中的 temperature 参数。', spec.allow_temperature)}
        </div>
        <div class="model-spec-grid mt-12">
          <div class="field${spec.allow_temperature ? '' : ' model-field-disabled'}">
            <label for="spec_max_temperature">Temperature 上限</label>
            <input type="number" id="spec_max_temperature" min="0" step="0.05" data-spec-field="max_temperature" data-spec-type="float" value="${esc(spec.max_temperature)}" ${spec.allow_temperature ? '' : 'disabled'}>
            <div class="desc">0 表示默认上限 2.0。</div>
          </div>
          <div class="field${spec.allow_temperature ? '' : ' model-field-disabled'}">
            <label for="spec_default_temperature">默认 Temperature</label>
            <input type="number" id="spec_default_temperature" min="0" step="0.05" placeholder="留空不注入" data-spec-field="default_temperature" data-spec-type="nullable-float" value="${spec.default_temperature === null ? '' : esc(spec.default_temperature)}" ${spec.allow_temperature ? '' : 'disabled'}>
          </div>
        </div>
      </div>

      <div class="model-sampling-group">
        <div class="toggle-stack">
          ${renderBoolSpecField('allow_top_p', '允许 TopP', '关闭时自动移除请求中的 topP 参数。', spec.allow_top_p)}
        </div>
        <div class="model-spec-grid mt-12">
          <div class="field${spec.allow_top_p ? '' : ' model-field-disabled'}">
            <label for="spec_max_top_p">TopP 上限</label>
            <input type="number" id="spec_max_top_p" min="0" max="1" step="0.01" data-spec-field="max_top_p" data-spec-type="float" value="${esc(spec.max_top_p)}" ${spec.allow_top_p ? '' : 'disabled'}>
            <div class="desc">0 表示默认上限 1.0。</div>
          </div>
          <div class="field${spec.allow_top_p ? '' : ' model-field-disabled'}">
            <label for="spec_default_top_p">默认 TopP</label>
            <input type="number" id="spec_default_top_p" min="0" max="1" step="0.01" placeholder="留空不注入" data-spec-field="default_top_p" data-spec-type="nullable-float" value="${spec.default_top_p === null ? '' : esc(spec.default_top_p)}" ${spec.allow_top_p ? '' : 'disabled'}>
          </div>
        </div>
      </div>

      <div class="toggle-stack mt-12">
        ${renderBoolSpecField('allow_top_k', '允许 TopK', '关闭时自动移除请求中的 topK 参数。', spec.allow_top_k)}
        ${renderBoolSpecField('allow_penalty', '允许 Penalty', '关闭时自动移除 presencePenalty 与 frequencyPenalty。', spec.allow_penalty)}
      </div>
    </div>

    <div class="model-spec-section">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">3. 思考配置</div>
      </div>
      <div class="model-spec-grid">
        <div class="field">
          <label for="spec_thinking_mechanism">思考参数类型</label>
          <select id="spec_thinking_mechanism" data-spec-field="thinking_mechanism" data-spec-type="select">
            ${THINKING_MECHANISM_OPTIONS.map((o) => `<option value="${o.value}" ${spec.thinking_mechanism === o.value ? 'selected' : ''}>${esc(o.label)}</option>`).join('')}
          </select>
        </div>
        <div class="field${spec.thinking_mechanism === 'budget' ? '' : ' model-field-disabled'}">
          <label for="spec_max_thinking_budget">思考预算上限 Token</label>
          <input type="number" id="spec_max_thinking_budget" min="0" step="1" data-spec-field="max_thinking_budget" data-spec-type="int" value="${esc(spec.max_thinking_budget)}" ${spec.thinking_mechanism === 'budget' ? '' : 'disabled'}>
          <div class="desc">仅预算制生效。</div>
        </div>
        ${spec.thinking_mechanism === 'level' ? `
          <div class="field field-full">
            <div class="field-heading">支持的思考档位</div>
            ${renderChipGroup('allowed_levels', THINKING_LEVEL_OPTIONS, spec.allowed_levels)}
          </div>` : ''}
      </div>
    </div>

    <div class="model-spec-section">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">4. 工具与搜索</div>
      </div>
      <div class="toggle-stack">
        ${renderBoolSpecField('supports_tools', '支持函数工具', '允许发送 functionDeclarations 与 toolConfig。', spec.supports_tools)}
        ${renderBoolSpecField('supports_system', '支持 System 指令', '允许发送 systemInstruction。', spec.supports_system)}
        ${renderBoolSpecField('allow_code_execution', '支持代码执行', '允许使用内置 codeExecution 工具。', spec.allow_code_execution)}
        ${renderBoolSpecField('allow_search', '支持 Google 搜索', '允许启用 googleSearch，并开放 -搜索、-抗截断与搜索 后缀。', spec.allow_search)}
        ${renderBoolSpecField('search_auto_bind_maps', '搜索时同时启用 Google Maps', '启用搜索时一并挂载 googleMaps 工具。', spec.search_auto_bind_maps)}
        ${renderBoolSpecField('search_web_and_image', '启用网页与图片联合搜索', '使用 -搜索 后缀时同时开启 webSearch 与 imageSearch。', spec.search_web_and_image)}
      </div>
    </div>

    <div class="model-spec-section">
      <div class="model-spec-section-head">
        <div class="model-spec-section-title">5. 协议与端点</div>
      </div>
      <div class="toggle-stack">
        ${renderBoolSpecField('global_endpoint_only', '仅限 Global 端点', '请求固定发往 global 地区，不参与多地区轮询。', spec.global_endpoint_only)}
        ${renderBoolSpecField('native_tool_protocol', '原生工具协议', '保留 thoughtSignature 与工具调用 ID。', spec.native_tool_protocol)}
        ${renderBoolSpecField('thought_signature_fallback', '缺失工具签名时自动补齐重试', '因缺少签名返回 400 时，补齐跳过标记并自动重试。', spec.thought_signature_fallback)}
        ${renderBoolSpecField('supports_argument_stream', '支持流式工具参数', '启用 streamFunctionCallArguments。', spec.supports_argument_stream)}
        ${renderBoolSpecField('convert_trailing_prefill', '上下文底部 Model 消息转为 User 消息', '将对话末尾的 model 消息转为 user 消息。', spec.convert_trailing_prefill)}
        ${renderBoolSpecField('reject_explicit_cache', '移除显式缓存 cachedContent', '上游不支持显式缓存时自动移除该字段。', spec.reject_explicit_cache)}
      </div>
    </div>

    ${imageSectionHtml}
  `;
}

function buildSpecsPayload() {
  const specsPayload = {};
  Object.entries(modelState.customSpecs).forEach(([rawKey, rawSpec]) => {
    const key = normalizeSpecKey(rawKey);
    if (!key) return;
    const prepared = prepareSpecForSave(rawSpec, inferModelFamily(key));
    const builtin = getBuiltinSpec(key);
    if (builtin && specsEqual(prepared, builtin)) {
      return;
    }
    specsPayload[key] = prepared;
  });
  return specsPayload;
}

function validateBeforeSave(models, aliasMap, specsPayload) {
  if (modelState.aliasDraftError) {
    return modelState.aliasDraftError;
  }
  if (!models.length) {
    return '对外暴露的模型清单不能为空，请至少勾选一个对外暴露的模型';
  }

  const allIdsLower = new Set(allCatalogModelIds().map((x) => x.toLowerCase()));
  const seenAliases = new Set();
  const seenTargets = new Set();
  for (const [alias, target] of Object.entries(aliasMap)) {
    if (!alias || /\s/.test(alias) || alias.includes('=')) {
      return `模型别名「${alias}」无效：不能包含空白字符或等号`;
    }
    const lowerAlias = alias.toLowerCase();
    if (seenAliases.has(lowerAlias)) {
      return `存在重复别名「${alias}」`;
    }
    if (allIdsLower.has(lowerAlias)) {
      return `别名「${alias}」不能与已有模型 ID 同名`;
    }
    if (seenTargets.has(target)) {
      return `模型「${target}」存在多个别名，请保持严格的 1:1 唯一别名`;
    }
    seenAliases.add(lowerAlias);
    seenTargets.add(target);
  }

  for (const [id, spec] of Object.entries(specsPayload)) {
    if (!MODEL_FAMILY_LABELS[spec.family]) {
      return `模型 ${id} 的家族无效: ${spec.family}`;
    }
    if (spec.allow_temperature && spec.max_temperature > 0 && spec.default_temperature !== null && spec.default_temperature > spec.max_temperature) {
      return `模型 ${id} 的默认 Temperature (${spec.default_temperature}) 不能大于上限 (${spec.max_temperature})`;
    }
    if (spec.allow_top_p) {
      if (spec.max_top_p > 1) {
        return `模型 ${id} 的 TopP 上限不能大于 1`;
      }
      if (spec.default_top_p !== null && (spec.default_top_p < 0 || spec.default_top_p > 1)) {
        return `模型 ${id} 的默认 TopP 必须在 [0, 1] 范围内`;
      }
      if (spec.max_top_p > 0 && spec.default_top_p !== null && spec.default_top_p > spec.max_top_p) {
        return `模型 ${id} 的默认 TopP (${spec.default_top_p}) 不能大于上限 (${spec.max_top_p})`;
      }
    }
    if (spec.thinking_mechanism === 'level' && !spec.allowed_levels.length) {
      return `模型 ${id} 启用了档位思考，请至少勾选一个允许的思考档位`;
    }
    if (spec.family === 'image') {
      if (!spec.supported_sizes.length) {
        return `图像模型 ${id} 请至少勾选一个支持的清晰度尺寸`;
      }
      if (!spec.supported_ratios.length) {
        return `图像模型 ${id} 请至少勾选一个支持的宽高比`;
      }
    }
  }
  return '';
}

async function saveModels() {
  const models = uniqueStrings(modelState.models);
  const aliasMap = {};
  const usedTargets = new Set();
  Object.entries(modelState.aliasMap).forEach(([k, v]) => {
    const ak = String(k || '');
    const av = normalizeModelKey(v);
    if (ak && av && !usedTargets.has(av)) {
      usedTargets.add(av);
      aliasMap[ak] = av;
    }
  });
  const specsPayload = buildSpecsPayload();

  const errMsg = validateBeforeSave(models, aliasMap, specsPayload);
  if (errMsg) {
    toast(errMsg, 'err');
    return false;
  }
  modelState.variantSwitches = readVariantSwitchesFromUI();

  try {
    await API.models.put(models, aliasMap, specsPayload, modelState.variantSwitches);
  } catch (e) {
    toast('保存模型与规格失败: ' + e.message, 'err');
    return false;
  }

  modelState.modelsDirty = false;
  modelState.aliasDraftError = '';
  updateDirtyIndicators();
  toast('模型与规格已保存', 'ok');
  await loadModels({ preserveSelection: true, preserveTab: true, keepPolicyDirty: true, keepPricesDirty: true });
  return true;
}

// 默认策略（标签 2）

function resolveEffectiveSafetyMap(cur) {
  const raw = cur && typeof cur.safety_settings === 'object' && cur.safety_settings !== null
    ? cur.safety_settings
    : null;
  const out = {};
  for (const def of SAFETY_CATEGORY_DEFS) {
    if (raw === null) {
      out[def.k] = def.defaultVal;
    } else {
      const v = String(raw[def.k] ?? '').trim().toUpperCase();
      out[def.k] = SAFETY_THRESHOLD_OPTIONS.some((o) => o.value === v) ? v : '';
    }
  }
  return out;
}

function readSafetySettingsFromUI() {
  const out = {};
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#mp_safety_' + def.k);
    if (!el) continue;
    const v = String(el.value ?? '').trim().toUpperCase();
    if (v) out[def.k] = v;
  }
  return out;
}

function snapshotPolicyFormIntoState() {
  for (const f of MODEL_POLICY_FIELDS) {
    const el = $('#mp_' + f.k);
    if (!el) continue;
    modelState.policySettings[f.k] = f.type === 'bool' ? !!el.checked : el.value;
  }
  if ($('#mp_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    modelState.policySettings.safety_settings = readSafetySettingsFromUI();
  }
}

function resetForcedToolPolicyDefaults() {
  snapshotPolicyFormIntoState();
  modelState.policySettings.forced_tool_name = DEFAULT_FORCED_TOOL_NAME;
  modelState.policySettings.forced_tool_random_suffix = true;
  modelState.policySettings.forced_tool_prompt_enabled = true;
  modelState.policySettings.forced_tool_description = DEFAULT_FORCED_TOOL_DESCRIPTION;
  modelState.policySettings.forced_tool_prompt = DEFAULT_FORCED_TOOL_PROMPT;
  modelState.policyDirty = false;
  renderPolicyTab();
  markPolicyDirty(true);
  toast('已填入默认抗截断工具参数，请点击保存更改生效', 'ok');
}

function renderPolicyTab() {
  const form = $('#modelsPolicyForm');
  if (!form) return;
  if (modelState.policyDirty) {
    snapshotPolicyFormIntoState();
  }

  const cur = modelState.policySettings || {};
  const forceMax = MODEL_POLICY_FIELDS.find((f) => f.k === 'force_max_output_tokens');
  const forceThoughts = MODEL_POLICY_FIELDS.find((f) => f.k === 'force_return_thoughts');
  const stripTrailing = MODEL_POLICY_FIELDS.find((f) => f.k === 'strip_trailing_thoughts');
  const thinkLvl = MODEL_POLICY_FIELDS.find((f) => f.k === 'default_thinking_level');
  const imgSize = MODEL_POLICY_FIELDS.find((f) => f.k === 'default_image_size');
  const imgMod = MODEL_POLICY_FIELDS.find((f) => f.k === 'default_response_modalities');
  const safetyModeField = MODEL_POLICY_FIELDS.find((f) => f.k === 'safety_settings_mode');
  const ftName = MODEL_POLICY_FIELDS.find((f) => f.k === 'forced_tool_name');
  const ftRnd = MODEL_POLICY_FIELDS.find((f) => f.k === 'forced_tool_random_suffix');
  const ftPromptEn = MODEL_POLICY_FIELDS.find((f) => f.k === 'forced_tool_prompt_enabled');
  const ftDesc = MODEL_POLICY_FIELDS.find((f) => f.k === 'forced_tool_description');
  const ftPrompt = MODEL_POLICY_FIELDS.find((f) => f.k === 'forced_tool_prompt');

  const resolveSelectVal = (f) => {
    const raw = String(cur[f.k] ?? '').trim();
    return f.opts.includes(raw) ? raw : f.defaultVal;
  };
  const resolveBoolVal = (f) => (cur[f.k] === undefined ? !!f.defaultVal : !!cur[f.k]);
  const resolveTextVal = (f) => (cur[f.k] === undefined || cur[f.k] === null ? f.defaultVal : String(cur[f.k]));

  const renderSelectField = (f) => {
    const v = resolveSelectVal(f);
    return `<div class="field m-0">
      <label for="mp_${f.k}">${esc(f.label)}</label>
      <select id="mp_${f.k}">${f.opts.map((o) => `<option value="${esc(o)}" ${o === v ? 'selected' : ''}>${esc(o)}</option>`).join('')}</select>
      <div class="desc">${esc(f.desc)}</div>
    </div>`;
  };
  const renderBoolField = (f) => {
    const checked = resolveBoolVal(f);
    return `<div class="field bool">
      <div class="min-w-0">
        <label for="mp_${f.k}">${esc(f.label)}</label>
        <div class="desc mt-4px">${esc(f.desc)}</div>
      </div>
      <label class="toggle">
        <input type="checkbox" id="mp_${f.k}" ${checked ? 'checked' : ''}>
        <span class="track"></span>
      </label>
    </div>`;
  };

  const thinkVal = resolveSelectVal(thinkLvl);
  const rawSafetyMode = String(cur.safety_settings_mode ?? '').trim().toLowerCase();
  const safetyModeVal = SAFETY_MODE_OPTIONS.some((o) => o.value === rawSafetyMode) ? rawSafetyMode : 'replace';
  const safetyMap = resolveEffectiveSafetyMap(cur);
  const safetyCategoryFieldsHtml = SAFETY_CATEGORY_DEFS.map((def) => {
    const v = safetyMap[def.k] ?? '';
    const optsHtml = SAFETY_THRESHOLD_OPTIONS.map((o) => `<option value="${esc(o.value)}" ${o.value === v ? 'selected' : ''}>${esc(o.label)}</option>`).join('');
    return `<div class="field m-0">
      <label for="mp_safety_${def.k}">${esc(def.label)}</label>
      <select id="mp_safety_${def.k}">${optsHtml}</select>
      <div class="desc font-mono">${esc(def.k)}</div>
    </div>`;
  }).join('');

  form.innerHTML = `
    <div class="settings-section-title">输出与思考默认值</div>
    <div class="toggle-stack mb-16">
      ${renderBoolField(forceMax)}
      ${renderBoolField(forceThoughts)}
      ${renderBoolField(stripTrailing)}
    </div>
    <div class="field mb-18">
      <label for="mp_${thinkLvl.k}">${esc(thinkLvl.label)}</label>
      <select id="mp_${thinkLvl.k}">${thinkLvl.opts.map((o) => `<option value="${esc(o)}" ${o === thinkVal ? 'selected' : ''}>${esc(o)}</option>`).join('')}</select>
      <div class="desc">${esc(thinkLvl.desc)}</div>
    </div>

    <div class="settings-section-title">图像生成默认值</div>
    <div class="grid grid-2 mb-18">
      ${renderSelectField(imgSize)}
      ${renderSelectField(imgMod)}
    </div>

    <div class="settings-section-title">安全过滤设置（safety_settings）</div>
    <div class="field mb-14">
      <label for="mp_${safetyModeField.k}">${esc(safetyModeField.label)}</label>
      <select id="mp_${safetyModeField.k}">${SAFETY_MODE_OPTIONS.map((o) => `<option value="${esc(o.value)}" ${o.value === safetyModeVal ? 'selected' : ''}>${esc(o.label)}</option>`).join('')}</select>
      <div class="desc">${esc(safetyModeField.desc)}</div>
    </div>
    <div class="grid grid-2 mb-18">
      ${safetyCategoryFieldsHtml}
    </div>

    <div class="row-between gap-8 mb-10">
      <div class="settings-section-title m-0">抗截断工具设置</div>
      <button type="button" class="btn ghost btn-compact" id="btnResetForcedToolDefaults" onclick="resetForcedToolPolicyDefaults()">恢复默认抗截断参数</button>
    </div>
    <div class="field mb-14">
      <label for="mp_${ftName.k}">${esc(ftName.label)}</label>
      <input type="text" id="mp_${ftName.k}" class="font-mono" value="${esc(resolveTextVal(ftName))}" placeholder="${esc(DEFAULT_FORCED_TOOL_NAME)}">
      <div class="desc">${esc(ftName.desc)}</div>
    </div>
    <div class="toggle-stack mb-14">
      ${renderBoolField(ftRnd)}
      ${renderBoolField(ftPromptEn)}
    </div>
    <div class="field mb-14">
      <label for="mp_${ftDesc.k}">${esc(ftDesc.label)}</label>
      <textarea id="mp_${ftDesc.k}" rows="3">${esc(resolveTextVal(ftDesc))}</textarea>
      <div class="desc">${esc(ftDesc.desc)}</div>
    </div>
    <div class="field m-0">
      <label for="mp_${ftPrompt.k}">${esc(ftPrompt.label)}</label>
      <textarea id="mp_${ftPrompt.k}" rows="3">${esc(resolveTextVal(ftPrompt))}</textarea>
      <div class="desc">${esc(ftPrompt.desc)}</div>
    </div>`;

  for (const f of MODEL_POLICY_FIELDS) {
    const el = $('#mp_' + f.k);
    if (!el) continue;
    if (f.type === 'bool') el.checked = resolveBoolVal(f);
    else if (f.type === 'select_kv') el.value = safetyModeVal;
    else if (f.type === 'select') el.value = resolveSelectVal(f);
    else el.value = resolveTextVal(f);
  }
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#mp_safety_' + def.k);
    if (el) el.value = safetyMap[def.k] ?? '';
  }

  if (!form._policyWired && typeof form.addEventListener === 'function') {
    form._policyWired = true;
    form.addEventListener('input', () => markPolicyDirty(true));
    form.addEventListener('change', () => markPolicyDirty(true));
  }
}

async function saveModelPolicy() {
  const out = {};
  for (const f of MODEL_POLICY_FIELDS) {
    const el = $('#mp_' + f.k);
    if (!el) continue;
    if (f.type === 'bool') {
      out[f.k] = !!el.checked;
    } else if (f.type === 'select_kv') {
      const raw = String(el.value ?? '').trim().toLowerCase();
      out[f.k] = f.opts.some((o) => o.value === raw) ? raw : f.defaultVal;
    } else if (f.type === 'textarea') {
      out[f.k] = String(el.value ?? '');
    } else if (f.type === 'text') {
      out[f.k] = String(el.value ?? '').trim();
    } else {
      const raw = String(el.value ?? '').trim();
      out[f.k] = (f.opts && f.opts.includes(raw)) ? raw : (raw || f.defaultVal || '');
    }
  }
  if ($('#mp_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    out.safety_settings = readSafetySettingsFromUI();
  }
  if (typeof out.forced_tool_name === 'string' && !/^[A-Za-z_][A-Za-z0-9_.:-]*$/.test(out.forced_tool_name)) {
    toast('抗截断工具名须以英文字母或下划线开头，且仅包含英文字母、数字、下划线、点、冒号或连字符', 'err');
    return false;
  }

  try {
    await API.settings.put(out);
  } catch (e) {
    toast('保存全局策略失败: ' + e.message, 'err');
    return false;
  }

  Object.assign(modelState.policySettings, out);
  modelState.policyDirty = false;
  updateDirtyIndicators();
  toast('默认策略已保存', 'ok');
  return true;
}

// ── 模型 Token 计价与汇率（标签 3） ──────────────────────────────────────────

function modelPriceRow(p = {}) {
  const number = (key) => `<input data-price="${key}" type="number" min="0" step="any" value="${esc(p[key] ?? '')}" placeholder="未定价" aria-label="${esc(key)}">`;
  return `<tr>
    <td><input data-price="model" class="font-mono" value="${esc(p.model || '')}" placeholder="实际模型 ID" aria-label="模型 ID"></td>
    <td>${number('input_per_million')}</td>
    <td>${number('output_per_million')}</td>
    <td>${number('cached_input_per_million')}</td>
    <td class="text-right"><button type="button" class="btn ghost btn-compact" onclick="removeModelPriceRow(this)">删除</button></td>
  </tr>`;
}

function removeModelPriceRow(btn) {
  const tr = btn && typeof btn.closest === 'function' ? btn.closest('tr') : null;
  if (tr && typeof tr.remove === 'function') tr.remove();
  markPricesDirty(true);
}

function modelPriceFXLabel(s) {
  if (!s || s.usd_to_cny == null) return '尚未设置汇率，CNY 金额留空';
  const source = s.exchange_rate_source === 'ECB' ? 'ECB 参考汇率' : '手动汇率';
  return source
    + (s.exchange_rate_date ? ' · 汇率日期 ' + s.exchange_rate_date : '')
    + (s.exchange_rate_updated_at ? ' · 获取于 ' + new Date(s.exchange_rate_updated_at * 1000).toLocaleString('zh-CN', { hour12: false }) : '');
}

function onModelPriceFXInput() {
  modelPriceFXDirty = true;
  markPricesDirty(true);
}

function renderModelPriceSettings(settings) {
  const s = settings && typeof settings === 'object' ? settings : {};
  modelPriceFXDirty = false;
  return `<div class="settings-section-title">模型 Token 计价与汇率</div>
    <p class="desc mb-12">单价单位：USD / 百万 Token。输入扣除缓存后计费，输出含思考 Token；留空表示未定价，0 表示免费。</p>
    <div class="table-wrap">
      <table class="stats-table">
        <thead>
          <tr>
            <th scope="col">模型 ID</th>
            <th scope="col">输入（不含缓存）</th>
            <th scope="col">输出（含思考）</th>
            <th scope="col">缓存输入</th>
            <th scope="col" class="text-right">操作</th>
          </tr>
        </thead>
        <tbody id="modelPriceRows">${(s.model_prices || []).map(modelPriceRow).join('')}</tbody>
      </table>
    </div>
    <div class="mt-10 mb-18">
      <button type="button" class="btn ghost" onclick="addModelPriceRow()">+ 添加模型价格</button>
    </div>

    <div class="settings-section-title">美元兑人民币汇率（USD / CNY）</div>
    <div class="field mb-14">
      <label for="set_usd_to_cny">美元兑人民币 · 1 USD = CNY</label>
      <div class="toolbar m-0">
        <input id="set_usd_to_cny" type="number" min="0" step="any" value="${esc(s.usd_to_cny ?? '')}" placeholder="未设置" oninput="onModelPriceFXInput()">
        <button type="button" id="modelPriceFXRefresh" class="btn ghost" onclick="refreshModelPriceFX()">立即拉取最新参考汇率</button>
      </div>
      <div class="desc mt-4px" id="modelPriceFXState">${esc(modelPriceFXLabel(s))}</div>
    </div>

    <div class="toggle-stack">
      <div class="field bool">
        <div class="min-w-0">
          <label for="set_exchange_rate_auto_update">自动更新参考汇率</label>
          <div class="desc mt-4px">每 6 小时同步一次 ECB 参考汇率，失败时保留当前值。</div>
        </div>
        <label class="toggle"><input id="set_exchange_rate_auto_update" type="checkbox" ${s.exchange_rate_auto_update ? 'checked' : ''}><span class="track"></span></label>
      </div>
    </div>`;
}

function renderPricesTab() {
  const form = $('#modelsPricesForm');
  if (!form) return;
  form.innerHTML = renderModelPriceSettings(modelState.policySettings || {});
  if (!form._pricesWired && typeof form.addEventListener === 'function') {
    form._pricesWired = true;
    form.addEventListener('input', () => markPricesDirty(true));
    form.addEventListener('change', () => markPricesDirty(true));
  }
}

function addModelPriceRow() {
  const body = $('#modelPriceRows');
  if (!body) return;
  if (typeof body.insertAdjacentHTML === 'function') {
    body.insertAdjacentHTML('beforeend', modelPriceRow());
  } else {
    body.innerHTML = (body.innerHTML || '') + modelPriceRow();
  }
  markPricesDirty(true);
}

function readModelPriceRows() {
  const body = $('#modelPriceRows');
  if (!body) return (modelState.policySettings && modelState.policySettings.model_prices) || [];
  const seen = new Set();
  return Array.from(body.querySelectorAll('tr')).map((row) => {
    const model = row.querySelector('[data-price="model"]').value.trim();
    if (!model || seen.has(model)) throw Error('计价表中的模型 ID 不能为空或重复');
    seen.add(model);
    const result = { model };
    for (const key of ['input_per_million', 'output_per_million', 'cached_input_per_million']) {
      const value = row.querySelector('[data-price="' + key + '"]').value.trim();
      result[key] = value === '' ? null : Number(value);
      if (result[key] !== null && (!Number.isFinite(result[key]) || result[key] < 0)) {
        throw Error('价格必须为非负数字，或留空');
      }
    }
    return result;
  });
}

async function refreshModelPriceFX() {
  const button = $('#modelPriceFXRefresh');
  if (button) button.disabled = true;
  try {
    const data = (API.exchange && typeof API.exchange.refresh === 'function')
      ? await API.exchange.refresh()
      : await API.raw('/api/admin/exchange-rate/refresh', { method: 'POST' });
    const fxInput = $('#set_usd_to_cny');
    if (fxInput) fxInput.value = data.usd_to_cny;
    const stateEl = $('#modelPriceFXState');
    if (stateEl) stateEl.textContent = modelPriceFXLabel(data);
    modelPriceFXDirty = false;
    Object.assign(modelState.policySettings, {
      usd_to_cny: data.usd_to_cny,
      exchange_rate_date: data.exchange_rate_date,
      exchange_rate_source: data.exchange_rate_source,
      exchange_rate_updated_at: data.exchange_rate_updated_at,
    });
    toast('汇率已更新并保存', 'ok');
  } catch (e) {
    toast('更新失败，已有汇率保留：' + e.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

async function saveModelPrices() {
  const out = {};
  try {
    out.model_prices = readModelPriceRows();
    const fxAuto = $('#set_exchange_rate_auto_update');
    if (fxAuto) out.exchange_rate_auto_update = !!fxAuto.checked;
    if (modelPriceFXDirty) {
      const fxEl = $('#set_usd_to_cny');
      const value = fxEl ? String(fxEl.value || '').trim() : '';
      out.usd_to_cny = value === '' ? null : Number(value);
      if (out.usd_to_cny !== null && (!Number.isFinite(out.usd_to_cny) || out.usd_to_cny <= 0)) {
        throw Error('汇率必须是正数');
      }
    }
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  try {
    await API.settings.put(out);
  } catch (e) {
    toast('保存计价与汇率失败: ' + e.message, 'err');
    return false;
  }

  Object.assign(modelState.policySettings, out);
  modelPriceFXDirty = false;
  markPricesDirty(false);
  toast('模型计价与汇率已保存', 'ok');
  return true;
}

registerModelsDirtyHandler();
