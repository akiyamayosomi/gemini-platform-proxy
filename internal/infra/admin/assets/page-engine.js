// 转发与超时：地区轮询与超时、出口节点选取策略、默认策略、请求限制、请求头与浏览器指纹

const ENGINE_LIMIT_FIELDS = [
  {
    k: 'max_concurrent',
    label: '最大在途请求数',
    min: 0,
    defaultVal: 64,
  },
  {
    k: 'request_total_timeout_seconds',
    label: '单请求总超时（秒）',
    min: 0,
    defaultVal: 0,
  },
  {
    k: 'max_request_mb',
    label: '单请求体上限（MB）',
    min: 1,
    defaultVal: 128,
  },
  {
    k: 'max_spill_mb',
    label: '内存缓冲阈值（MB）',
    min: 1,
    defaultVal: 1024,
  },
];

const UPSTREAM_HEADER_MODE_NOTES = {
  deepseek: '每次上游请求在 0.3.0-rc.1、0.3.0-alpha.1、0.2.2-rc.5 三个版本标识间随机轮换，并移除客户端多余请求头。',
  browser: '使用下方配置的 Chrome uTLS + Client Hints 发送请求头与 TLS ClientHello。',
  forward: '原样转发客户端发来的 User-Agent 与自定义请求头（仅移除逐跳代理头与冲突认证头）。',
  none: '仅发送 Content-Type、Host 与上游认证头，不附加额外客户端标识。',
};

const DEFAULT_FORCED_TOOL_NAME = 'vertex_emit_';
const DEFAULT_FORCED_TOOL_PROMPT = '请只通过工具 {{tool_name}} 回复：把你需要对用户说的全部内容完整放进它的 content 参数，不要在工具调用之外输出任何文字。';
const DEFAULT_FORCED_TOOL_DESCRIPTION = '把你要对用户说的全部内容原样、完整、逐字地放进 content 字段。不要总结、不要省略、不要改写、不要加任何前后缀或额外说明。content 字段的内容会直接展示给用户，调用之外不要输出任何内容。';

const SAFETY_MODE_OPTIONS = [
  { value: 'replace', label: '完全删除请求自带 safety_settings 并新注入（推荐）' },
  { value: 'merge', label: '覆盖或追加 safety_settings（保留请求自带条目）' },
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

const NON_STREAM_MODE_OPTIONS = [
  { value: 'off', label: '关闭（保持原有非流式行为）' },
  { value: 'upstream_stream', label: '上游流式聚合返回 JSON（带空白保活，防超时）' },
  { value: 'fake_stream', label: '强转假流式 SSE（聚合单帧）' },
  { value: 'stream', label: '强转真流式 SSE（逐帧输出）' },
];

const ERROR_RESPONSE_MODE_OPTIONS = [
  { value: 'standard', label: '标准 HTTP 错误（默认）' },
  { value: 'auth_chat_reply', label: '仅认证引导用聊天回复' },
  { value: 'chat_reply', label: '全部使用聊天回复（HTTP 200）' },
];

const UNSUPPORTED_THINKING_OPTIONS = [
  { value: 'error', label: '返回 400 报错（严格按规格校验）' },
  { value: 'default', label: '回退至默认思考强度（按目标模型规格折算）' },
  { value: 'remove', label: '移除思考强度参数' },
];

const MIXED_TOOLS_OPTIONS = [
  { value: 'disable_stream_args', label: '允许共存并禁用流式工具参数（推荐）' },
  { value: 'error', label: '返回 400 报错' },
  { value: 'strip_builtin', label: '移除谷歌原生工具，保留外部工具' },
  { value: 'strip_external', label: '移除外部工具，保留谷歌原生工具' },
];

const ANTI_TRUNCATE_OTHER_TOOLS_OPTIONS = [
  { value: 'coexist', label: '允许共存' },
  { value: 'skip_inject', label: '跳过注入抗截断工具' },
  { value: 'strip_other', label: '移除其它工具后正常注入抗截断工具' },
  { value: 'error', label: '直接返回报错（HTTP 400）' },
];

const SEARCH_GROUNDING_MODE_OPTIONS = [
  { value: 'keep', label: '保持请求原样（keep）' },
  { value: 'force_on', label: '对支持搜索的模型强制开启 Google 搜索（force_on）' },
  { value: 'force_off', label: '强制移除 Google 搜索与地图工具（force_off）' },
];

const PRIORITY_HEADERS_MODE_OPTIONS = [
  { value: 'keep', label: '保持原样（跟随个人/凭据设置，URL /priority 优先）' },
  { value: 'force_on', label: '强制附加 Shared Priority 请求头（URL /priority 优先）' },
  { value: 'force_off', label: '强制不附加 Shared Priority 请求头（URL /priority 优先）' },
];

const KEYWORD_BLOCK_MODE_OPTIONS = [
  { value: 'standard', label: '标准 HTTP 403 错误（默认）' },
  { value: 'chat_reply', label: 'HTTP 200 聊天回复正常结束（附带估算用量）' },
];

const MAX_INPUT_MODE_OPTIONS = [
  { value: 'standard', label: '标准 HTTP 400 错误（默认）' },
  { value: 'chat_reply', label: 'HTTP 200 聊天回复正常结束（附带估算用量）' },
];

const MAX_DURATION_MODE_OPTIONS = [
  { value: 'standard', label: '始终返回标准 HTTP 504 超时错误（默认）' },
  { value: 'chat_reply_if_output', label: '仅曾输出过时 HTTP 200 正常收尾，否则返回应有错误' },
  { value: 'chat_reply', label: '始终 HTTP 200 正常收尾并附加提示' },
];

function buildInputGuardPolicyFields() {
  return [
    {
      k: 'keyword_block_enabled',
      label: '启用关键词拦截',
      type: 'bool',
      defaultVal: false,
      group: 'input_guard',
      desc: '开启后在转发至上游前检查解析后的系统提示、对话与工具文本，命中下方任一关键词即拦截（默认关闭；/express/no 跳过）。',
    },
    {
      k: 'keyword_block_mode',
      label: '关键词拦截返回形式',
      type: 'select_kv',
      defaultVal: 'standard',
      group: 'input_guard',
      opts: KEYWORD_BLOCK_MODE_OPTIONS,
      desc: '「标准 HTTP 403 错误」直接返回 403；「HTTP 200 聊天回复正常结束」以正常对话回复返回提示并附带估算用量，后台统计仍记为请求非法（403）。',
    },
    {
      k: 'keyword_block_rules',
      label: '关键词拦截规则（每行一条）',
      type: 'textarea',
      defaultVal: '',
      rows: 4,
      placeholder: '每行输入一条关键词，留空不触发',
      group: 'input_guard',
      desc: '每行一条关键词，按解析后的系统提示、对话与工具文本子串匹配，留空不触发。',
    },
    {
      k: 'keyword_block_message',
      label: '自定义拦截提示文本（选填）',
      type: 'text',
      defaultVal: '',
      placeholder: '请求触发拦截规则，已终止处理',
      group: 'input_guard',
      desc: '选填，留空使用默认提示「请求触发拦截规则，已终止处理」。',
    },
    {
      k: 'max_input_tokens',
      label: '最大输入 Token 上限（0 表示不限制）',
      type: 'int',
      defaultVal: 0,
      min: 0,
      group: 'input_guard',
      desc: '最小 0，0 表示不限制；按优化后的本地 Token 估算判定。',
    },
    {
      k: 'max_input_chars',
      label: '最大输入字符数上限（0 表示不限制）',
      type: 'int',
      defaultVal: 0,
      min: 0,
      group: 'input_guard',
      desc: '最小 0，0 表示不限制；按纯字符数判定，可与 Token 上限同时启用。',
    },
    {
      k: 'max_input_mode',
      label: '最大输入超限返回形式',
      type: 'select_kv',
      defaultVal: 'standard',
      group: 'input_guard',
      opts: MAX_INPUT_MODE_OPTIONS,
      desc: '「标准 HTTP 400 错误」直接返回 400；「HTTP 200 聊天回复正常结束」以正常对话回复返回超限提示并附带估算用量，后台统计仍记为请求非法（400）。',
    },
    {
      k: 'max_input_message',
      label: '自定义超限提示文本（选填）',
      type: 'text',
      defaultVal: '',
      placeholder: '留空时自动提示当前估算 Token / 字符数与上限',
      group: 'input_guard',
      desc: '选填，留空时自动提示当前估算 Token / 字符数与上限。',
    },
    {
      k: 'max_duration_seconds',
      label: '最大处理时长（秒，0 表示关闭）',
      type: 'int',
      defaultVal: 0,
      min: 0,
      minActive: 10,
      max: 3600,
      group: 'input_guard',
      desc: '0 表示关闭，启用时填 10–3600 秒；从请求进入代理起计时，到点立即终止上游并按右侧所选形式收尾，适配 600s 网关时推荐填 595。',
    },
    {
      k: 'max_duration_mode',
      label: '最大处理时长超时返回形式',
      type: 'select_kv',
      defaultVal: 'standard',
      group: 'input_guard',
      opts: MAX_DURATION_MODE_OPTIONS,
      desc: '「始终返回标准 HTTP 504 超时错误」无论是否已有输出均直接返回标准 504 错误（连续重试超时附四段式重试摘要，已写流式响应头时下发 504 错误帧），不受全局错误形式改写，状态页记为 504 失败；「仅曾输出过时 HTTP 200 正常收尾，否则返回应有错误」仅在已向客户端输出内容或聚合模式已收集到可交付内容时保留已生成内容、追加提示并以 stop / STOP 附带估算用量正常收尾（状态页记为超时收尾），未曾输出过则返回上述应有标准 504 错误且不受全局错误形式改写；「始终 HTTP 200 正常收尾并附加提示」无论是否已有输出均以 HTTP 200 正常收尾并附加提示。',
    },
    {
      k: 'max_duration_notice',
      label: '自定义超时收尾提示文本（选填）',
      type: 'text',
      defaultVal: '',
      placeholder: '[提示：请求已达到服务端最大处理时长，已自动结束输出]',
      group: 'input_guard',
      desc: '仅在触发 HTTP 200 正常收尾时生效（包括「始终 HTTP 200 正常收尾并附加提示」，以及「仅曾输出过时 HTTP 200 正常收尾」且已产生输出的场景）；留空使用默认提示「[提示：请求已达到服务端最大处理时长，已自动结束输出]」。返回标准 HTTP 504 错误时不附加此文本。',
    },
  ];
}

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
    k: 'inject_stream_tool_args',
    label: '纯外部工具时自动注入流式工具参数',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '当最终请求仅含外部函数工具且不含 Google 原生工具、且模型支持流式工具参数时，自动开启 streamFunctionCallArguments；默认关闭。',
  },
  {
    k: 'force_convert_trailing_system',
    label: '强制开启末尾 System 消息转 User 消息',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '仅对 OpenAI 兼容格式生效：当消息列表末尾为 system/developer 消息（含全部为 system 消息）时，自动将末尾非空 system 消息转为 user 消息，避免缺少 user 内容触发 400；默认关闭。',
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
    k: 'non_stream_mode',
    label: '非流式请求返回方式',
    type: 'select_kv',
    defaultVal: 'off',
    group: 'output',
    opts: NON_STREAM_MODE_OPTIONS,
    desc: '仅对文本模型生效（自动跳过图像与音频）。选择「上游流式聚合返回 JSON」时对上游走流式并用 RFC 8259 前导空白保活防网关 524 超时，对下游仍返回合法 JSON。',
  },
  {
    k: 'unsupported_thinking_policy',
    label: '不支持的思考强度处理',
    type: 'select_kv',
    defaultVal: 'error',
    group: 'output',
    opts: UNSUPPORTED_THINKING_OPTIONS,
    desc: '当请求体或 URL 传入的思考强度不被目标模型规格支持时的处理方式（URL 路径思考等级仍为最高优先级）。',
  },
  {
    k: 'mixed_tools_policy',
    label: '混合原生与外部工具冲突处理',
    type: 'select_kv',
    defaultVal: 'disable_stream_args',
    group: 'output',
    opts: MIXED_TOOLS_OPTIONS,
    desc: '最终上行同时存在谷歌原生/托管工具与外部函数工具（含抗截断合成工具）时的处理；若「移除外部工具」同时移除了抗截断工具，将同步关闭抗截断注入与解包。',
  },
  {
    k: 'anti_truncate_other_tools_policy',
    label: '抗截断模型遇到其它工具处理',
    type: 'select_kv',
    defaultVal: 'coexist',
    group: 'output',
    opts: ANTI_TRUNCATE_OTHER_TOOLS_OPTIONS,
    desc: '请求 -抗截断 或 -抗截断与搜索 模型且客户端传入其它工具时的处理（先于混合工具冲突判定）；对 -抗截断与搜索 选「跳过注入」时，遇其它工具仍会报搜索工具冲突。',
  },
  {
    k: 'error_response_mode',
    label: '错误响应形式（error_response_mode）',
    type: 'select_kv',
    defaultVal: 'standard',
    group: 'output',
    opts: ERROR_RESPONSE_MODE_OPTIONS,
    desc: '控制对话生成接口请求失败时的返回形式。仅对对话生成接口生效，/express/no 始终保持标准 HTTP 状态码，后台统计始终记录真实失败状态。',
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
    desc: '「完全删除并新注入」会清空请求自带的所有项，仅发送下方配置的条目；「覆盖或追加」会完整保留请求自带的所有旧条目，仅用下方已配置的条目覆盖同名项或追加缺失项。',
  },
  {
    k: 'forced_tool_name',
    label: '抗截断工具名称（前缀）',
    type: 'text',
    mono: true,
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
  ...buildInputGuardPolicyFields(),
];

const TAKEOVER_POLICY_FIELDS = [
  // 组 1：输出、思考与流式
  {
    k: 'force_max_output_tokens',
    label: '强制设置最大 maxOutputTokens',
    type: 'bool',
    defaultVal: true,
    group: 'output',
    desc: '忽略客户端传入的 maxOutputTokens，固定使用模型规格中的最大输出上限。',
  },
  {
    k: 'force_return_thoughts',
    label: '强制要求并返回思维链（OpenAI 兼容）',
    type: 'bool',
    defaultVal: true,
    group: 'output',
    desc: '对 OpenAI 兼容格式请求且支持思考的文本模型，强制请求思维链并返回给客户端。',
  },
  {
    k: 'force_return_thoughts_gemini',
    label: '强制要求并返回思维链（Gemini 原生）',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '对 Gemini 原生格式请求且支持思考的模型，强制设置 includeThoughts 为 true。',
  },
  {
    k: 'strip_trailing_thoughts',
    label: '剥离正文后的尾随思考文本',
    type: 'bool',
    defaultVal: true,
    group: 'output',
    desc: '正文开始输出后剥离再次出现的思考文本（保留思考签名），防止被客户端拼入正文尾部。',
  },
  {
    k: 'force_override_thinking',
    label: '强制覆盖请求体思考等级',
    type: 'bool',
    defaultVal: false,
    group: 'output',
    desc: '无视请求体传入的思考参数，统一应用本模式下方所选的默认思考等级（URL 路径思考等级仍为最高优先级）。',
  },
  {
    k: 'ignore_client_sampling_params',
    label: '忽略客户端采样参数',
    type: 'bool',
    defaultVal: true,
    group: 'output',
    desc: '忽略客户端传入的 temperature、topP、topK 与 penalty，统一采用目标模型规格默认值。',
  },
  {
    k: 'strip_explicit_cache',
    label: '全局剥离显式缓存（cachedContent）',
    type: 'bool',
    defaultVal: true,
    group: 'output',
    desc: '移除请求中的 cachedContent 引用，避免因失效或跨项目缓存句柄导致上游报错。',
  },
  {
    k: 'default_thinking_level',
    label: '默认思考等级',
    type: 'select',
    defaultVal: '高',
    group: 'output',
    opts: ['自动', '最低', '低', '中', '高', '超高'],
    desc: '客户端未指定思考参数（或开启上方「强制覆盖」后）采用的思考档位（推荐：高）。',
  },
  {
    k: 'non_stream_mode',
    label: '非流式请求返回方式',
    type: 'select_kv',
    defaultVal: 'upstream_stream',
    group: 'output',
    opts: NON_STREAM_MODE_OPTIONS,
    desc: '仅对文本模型生效；推荐「上游流式聚合返回 JSON」以兼顾下游 JSON 兼容与防超时保活。',
  },
  {
    k: 'unsupported_thinking_policy',
    label: '不支持的思考强度处理',
    type: 'select_kv',
    defaultVal: 'default',
    group: 'output',
    opts: UNSUPPORTED_THINKING_OPTIONS,
    desc: '传入目标模型不支持的思考强度时的处理方式（推荐回退至默认思考强度）。',
  },
  // 组 2：工具与抗截断
  {
    k: 'mixed_tools_policy',
    label: '混合原生与外部工具冲突处理',
    type: 'select_kv',
    defaultVal: 'disable_stream_args',
    group: 'tools',
    opts: MIXED_TOOLS_OPTIONS,
    desc: '同时存在谷歌原生工具与外部函数声明（含抗截断合成工具）时的冲突处理策略。',
  },
  {
    k: 'anti_truncate_other_tools_policy',
    label: '抗截断模型遇到其它工具处理',
    type: 'select_kv',
    defaultVal: 'coexist',
    group: 'tools',
    opts: ANTI_TRUNCATE_OTHER_TOOLS_OPTIONS,
    desc: '启用抗截断且客户端传入其它工具时的处理方式（先于混合工具冲突判定）。',
  },
  {
    k: 'search_grounding_mode',
    label: 'Google 联网搜索接管方式',
    type: 'select_kv',
    defaultVal: 'keep',
    group: 'tools',
    opts: SEARCH_GROUNDING_MODE_OPTIONS,
    desc: '控制是否保留原样、对支持搜索的模型强制开启 Google 搜索，或强制移除搜索与地图工具。',
  },
  {
    k: 'inject_stream_tool_args',
    label: '纯外部工具时自动注入流式工具参数',
    type: 'bool',
    defaultVal: false,
    group: 'tools',
    desc: '当最终请求仅含外部函数工具且不含 Google 原生工具、且模型支持流式工具参数时，自动开启 streamFunctionCallArguments；默认关闭。',
  },
  {
    k: 'force_anti_truncate',
    label: '自动启用抗截断（无需模型后缀）',
    type: 'bool',
    defaultVal: false,
    group: 'tools',
    desc: '对支持函数工具的文本模型自动按抗截断流程处理，无需在模型名后添加 -抗截断 后缀。',
  },
  {
    k: 'strip_external_tools',
    label: '清空客户端外部函数工具声明',
    type: 'bool',
    defaultVal: false,
    group: 'tools',
    desc: '全局移除客户端传入的外部 functionDeclarations 及冲突的 toolConfig。',
  },
  {
    k: 'strip_structured_output',
    label: '移除结构化输出约束',
    type: 'bool',
    defaultVal: false,
    group: 'tools',
    desc: '移除 responseSchema 与非 text/plain 的 responseMimeType，避免客户端格式限制触发报错。',
  },
  // 组 3：安全过滤设置
  {
    k: 'safety_settings_mode',
    label: 'safety_settings 处理方式',
    type: 'select_kv',
    defaultVal: 'replace',
    group: 'safety',
    opts: SAFETY_MODE_OPTIONS,
    desc: '接管模式下独立的安全过滤注入方式（推荐完全删除并新注入）。',
  },
  // 组 4：图像生成默认值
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
  // 组 5：容错与调度接管
  {
    k: 'force_thought_signature_fallback',
    label: '强制开启缺签自动补齐重试',
    type: 'bool',
    defaultVal: true,
    group: 'resilience',
    desc: '因缺少 thoughtSignature 返回 400 时自动补齐跳过标记并重试。',
  },
  {
    k: 'force_convert_trailing_prefill',
    label: '强制开启末尾 Model 消息转 User 消息',
    type: 'bool',
    defaultVal: true,
    group: 'resilience',
    desc: '上下文最后一条为 model 消息时自动转为 user 消息，避免上游拒绝末尾预填。',
  },
  {
    k: 'force_convert_trailing_system',
    label: '强制开启末尾 System 消息转 User 消息',
    type: 'bool',
    defaultVal: false,
    group: 'resilience',
    desc: '仅对 OpenAI 兼容格式生效：当消息列表末尾为 system/developer 消息（含全部为 system 消息）时，自动将末尾非空 system 消息转为 user 消息，避免缺少 user 内容触发 400；默认关闭。',
  },
  {
    k: 'queue_timeout_seconds',
    label: '覆盖默认排队超时（秒，0 表示沿用全局/模型默认）',
    type: 'int',
    defaultVal: 0,
    group: 'resilience',
    desc: '大于 0 时覆盖全局及单模型默认排队超时（仅流式生效）；URL 中的 /cs 参数仍优先。',
  },
  {
    k: 'priority_headers_mode',
    label: 'Shared Priority 请求头接管方式',
    type: 'select_kv',
    defaultVal: 'keep',
    group: 'resilience',
    opts: PRIORITY_HEADERS_MODE_OPTIONS,
    desc: '统一控制是否附加 Shared Priority 请求头；URL 中的 /priority-yes 与 /priority-no 仍优先。',
  },
  {
    k: 'error_response_mode',
    label: '错误响应形式（error_response_mode）',
    type: 'select_kv',
    defaultVal: 'standard',
    group: 'resilience',
    opts: ERROR_RESPONSE_MODE_OPTIONS,
    desc: '接管模式下独立的错误响应形式（推荐标准 HTTP 错误）。仅对对话生成接口生效，/express/no 始终保持标准 HTTP 状态码，后台统计始终记录真实失败状态。',
  },
  // 组 6：输入拦截与最大时长控制
  ...buildInputGuardPolicyFields(),
];

const DEFAULT_TAKEOVER_RECOMMENDED = {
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

const TAKEOVER_COPYABLE_FROM_NORMAL_KEYS = [
  'force_max_output_tokens',
  'force_return_thoughts',
  'strip_trailing_thoughts',
  'default_thinking_level',
  'non_stream_mode',
  'unsupported_thinking_policy',
  'mixed_tools_policy',
  'anti_truncate_other_tools_policy',
  'error_response_mode',
  'inject_stream_tool_args',
  'force_convert_trailing_system',
  'safety_settings_mode',
  'default_image_size',
  'default_response_modalities',
  'keyword_block_enabled',
  'keyword_block_rules',
  'keyword_block_mode',
  'keyword_block_message',
  'max_input_tokens',
  'max_input_chars',
  'max_input_mode',
  'max_input_message',
  'max_duration_seconds',
  'max_duration_mode',
  'max_duration_notice',
];

let curEngineTab = 'race';
let engineRaceDirty = false;
let enginePolicyDirty = false;
let engineLimitsDirty = false;
let engineHeadersDirty = false;
let engineGeneration = 0;

const enginePolicyState = {
  loaded: false,
  loading: false,
  subTab: 'normal',
  settings: {},
  takeoverRecommended: null,
};

function syncEngineDirtyState() {
  const fpDirty = !!(typeof window !== 'undefined' && window.hasUnsavedFingerprint);
  const polDirty = !!(enginePolicyDirty || (typeof window !== 'undefined' && window.hasUnsavedPolicy));
  const dirty = !!(engineRaceDirty || polDirty || engineLimitsDirty || engineHeadersDirty || fpDirty);
  if (typeof window !== 'undefined') {
    window.hasUnsavedPolicy = polDirty;
    window.hasUnsavedEngine = dirty;
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('engine');
  }
}

function markEngineRaceDirty(flag = true) {
  engineRaceDirty = !!flag;
  syncEngineDirtyState();
}

function markPolicyDirty(flag = true) {
  enginePolicyDirty = !!flag;
  if (typeof window !== 'undefined') {
    window.hasUnsavedPolicy = enginePolicyDirty;
  }
  syncEngineDirtyState();
}

function markEngineLimitsDirty(flag = true) {
  engineLimitsDirty = !!flag;
  syncEngineDirtyState();
}

function markEngineHeadersDirty(flag = true) {
  engineHeadersDirty = !!flag;
  syncEngineDirtyState();
}

function syncOutboundHeaderModeUI() {
  const hdrEl = $('#exUpstreamHeaderMode');
  const mode = hdrEl ? String(hdrEl.value || 'forward') : 'forward';
  const noteEl = $('#exHeaderModeSummary');
  if (noteEl) {
    noteEl.textContent = UPSTREAM_HEADER_MODE_NOTES[mode] || UPSTREAM_HEADER_MODE_NOTES.forward;
  }
  const wb = $('#fpBrowserWorkbench');
  if (wb && wb.classList) {
    wb.classList.toggle('hidden', mode !== 'browser');
  }
}

function registerEngineDirtyHandler() {
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.register === 'function') {
    AdminDirty.register('engine', {
      isDirty: () => !!(
        engineRaceDirty ||
        enginePolicyDirty ||
        engineLimitsDirty ||
        engineHeadersDirty ||
        (typeof window !== 'undefined' && (window.hasUnsavedEngine || window.hasUnsavedPolicy || window.hasUnsavedFingerprint))
      ),
      clear: () => {
        engineRaceDirty = false;
        enginePolicyDirty = false;
        engineLimitsDirty = false;
        engineHeadersDirty = false;
        if (typeof window !== 'undefined') {
          window.hasUnsavedEngine = false;
          window.hasUnsavedPolicy = false;
          window.hasUnsavedFingerprint = false;
        }
      },
      save: async () => {
        const fpDirty = !!(typeof window !== 'undefined' && window.hasUnsavedFingerprint);
        const polDirty = !!(enginePolicyDirty || (typeof window !== 'undefined' && window.hasUnsavedPolicy));
        const anyDirty = engineRaceDirty || polDirty || engineLimitsDirty || engineHeadersDirty || fpDirty;
        if (engineRaceDirty || (!anyDirty && curEngineTab === 'race')) {
          const ok = await saveEngineRaceSettings();
          if (!ok) return false;
        }
        if (polDirty || (!anyDirty && curEngineTab === 'policy')) {
          const ok = await saveModelPolicy();
          if (!ok) return false;
        }
        if (engineLimitsDirty || (!anyDirty && curEngineTab === 'limits')) {
          const ok = await saveEngineLimitsSettings();
          if (!ok) return false;
        }
        if (engineHeadersDirty || fpDirty || (!anyDirty && curEngineTab === 'headers')) {
          const ok = await saveEngineHeadersAndFingerprint();
          if (!ok) return false;
        }
        return true;
      },
      discard: () => loadEngineCenter(),
      label: '转发与超时有未保存更改',
    });
  }
}

function switchEngineTab(tab, opts = {}) {
  const next = (tab === 'policy' || tab === 'limits' || tab === 'headers') ? tab : 'race';
  curEngineTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-etab]').forEach(btn => {
      const active = btn.dataset && btn.dataset.etab === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
      if (active && typeof btn.scrollIntoView === 'function') {
        try { btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (_) {}
      }
    });
  }
  const panels = {
    race: '#engineTabRace',
    policy: '#engineTabPolicy',
    limits: '#engineTabLimits',
    headers: '#engineTabHeaders',
  };
  Object.keys(panels).forEach(key => {
    const el = $(panels[key]);
    if (el && el.classList) el.classList.toggle('hidden', key !== next);
  });
  if (next === 'policy' && !opts.skipPolicyLazyLoad && !enginePolicyState.loaded && !enginePolicyState.loading) {
    loadEnginePolicy();
  }
  if (typeof AdminDirty !== 'undefined' && typeof AdminDirty.syncBar === 'function') {
    AdminDirty.syncBar('engine');
  }
}

function applyEnginePolicyResponse(settingsRes, opts = {}) {
  const res = settingsRes && typeof settingsRes === 'object' ? settingsRes : {};
  enginePolicyState.settings = res.settings || res || {};
  enginePolicyState.takeoverRecommended = (res.takeover_mode_recommended && typeof res.takeover_mode_recommended === 'object')
    ? res.takeover_mode_recommended
    : null;
  enginePolicyState.loaded = true;
  if (!opts.preserveSubTab) {
    enginePolicyState.subTab = 'normal';
  }
  if (!opts.keepDirty) {
    enginePolicyDirty = false;
    if (typeof window !== 'undefined') window.hasUnsavedPolicy = false;
  }
  renderPolicyTab();
  syncEngineDirtyState();
}

async function loadEnginePolicy(opts = {}) {
  registerEngineDirtyHandler();
  if (opts.preloadedRes) {
    applyEnginePolicyResponse(opts.preloadedRes, opts);
    return true;
  }
  if (!opts.force && enginePolicyState.loading) return false;
  if (!API.settings || typeof API.settings.get !== 'function') return false;
  enginePolicyState.loading = true;
  const gen = engineGeneration;
  try {
    const res = await API.settings.get();
    if (gen !== engineGeneration) return false;
    applyEnginePolicyResponse(res, opts);
    return true;
  } catch (e) {
    toast('加载默认策略失败: ' + e.message, 'err');
    return false;
  } finally {
    enginePolicyState.loading = false;
  }
}

async function loadEngineExpressAndLimits(generation) {
  let exRes = null;
  let sysRes = null;
  try {
    const tasks = [
      API.express && typeof API.express.getSettings === 'function' ? API.express.getSettings() : Promise.resolve(null),
      API.settings && typeof API.settings.get === 'function' ? API.settings.get() : Promise.resolve(null),
    ];
    [exRes, sysRes] = await Promise.all(tasks);
  } catch (e) {
    toast('加载转发与超时设置失败: ' + e.message, 'err');
    return;
  }
  if (generation !== undefined && generation !== engineGeneration) return;

  const sys = (sysRes && (sysRes.settings || sysRes)) || {};
  if (exRes) {
    const s = exRes.settings || {};
    const winner = exRes.winner_timeout_seconds ?? s.winner_timeout_seconds ?? 0;
    const heartbeat = exRes.stream_heartbeat_seconds ?? s.stream_heartbeat_seconds ?? sys.stream_heartbeat_seconds ?? 5;
    const exitCooldown = exRes.exit_cooldown_seconds ?? s.exit_cooldown_seconds ?? 60;

    const locEl = $('#exLocation');
    if (locEl) {
      locEl.value = Array.isArray(s.locations) && s.locations.length ? s.locations.join('\n') : (s.location || 'global');
    }
    const winEl = $('#exWinner');
    if (winEl) winEl.value = winner;
    const hbEl = $('#exStreamHeartbeat');
    if (hbEl) hbEl.value = heartbeat;
    const cdEl = $('#exExitCooldown');
    if (cdEl) cdEl.value = exitCooldown;

    const hdrEl = $('#exUpstreamHeaderMode');
    if (hdrEl) {
      const validModes = ['deepseek', 'browser', 'forward', 'none'];
      const rawMode = s.upstream_header_mode || 'forward';
      hdrEl.value = validModes.includes(rawMode) ? rawMode : 'forward';
    }
    syncOutboundHeaderModeUI();

    for (const [id, key, defVal] of [
      ['exRetry', 'retry_interval_seconds', 3],
      ['exThreshold', 'switch_after_429', 3],
      ['exWaitTimeout', 'attempt_wait_timeout_seconds', 600],
      ['exStreamIdle', 'stream_idle_timeout_seconds', 600],
      ['exResponseIdle', 'response_idle_timeout_seconds', 1200],
      ['exExitExplorationInterval', 'exit_exploration_interval', 5],
      ['exExitSuccessWindowHours', 'exit_success_window_hours', 168],
      ['exExitRank2Threshold', 'exit_rank2_threshold', 3],
      ['exExitRank3Threshold', 'exit_rank3_threshold', 10],
    ]) {
      const el = $('#' + id);
      if (el) {
        const val = s[key] !== undefined ? s[key] : (exRes[key] !== undefined ? exRes[key] : defVal);
        el.value = val;
      }
    }

    const borrowEl = $('#exExitAllowBorrowCooling');
    if (borrowEl) {
      const rawBorrow = s.exit_allow_borrow_cooling !== undefined
        ? s.exit_allow_borrow_cooling
        : exRes.exit_allow_borrow_cooling;
      borrowEl.checked = rawBorrow !== undefined ? !!rawBorrow : true;
    }
  }

  for (const f of ENGINE_LIMIT_FIELDS) {
    const el = $('#set_' + f.k);
    if (el) el.value = sys[f.k] ?? f.defaultVal ?? '';
  }

  if (curEngineTab === 'policy' && sysRes) {
    applyEnginePolicyResponse(sysRes, { preserveSubTab: false, keepDirty: false });
  }

  markEngineRaceDirty(false);
  markEngineLimitsDirty(false);
  markEngineHeadersDirty(false);
}

async function saveEngineRaceSettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  try {
    const locRaw = $('#exLocation') ? $('#exLocation').value : '';
    const locations = [...new Set(String(locRaw || '').toLowerCase().split(/[\s,;，；]+/).filter(Boolean))];
    if (!locations.length) locations.push('global');
    if (locations.some(location => !(/^[a-z][a-z0-9-]*$/).test(location))) {
      throw Error('location 列表格式无效，请每行填写一个合法地区标识（如 global、us-central1）');
    }
    const body = {
      location: locations[0],
      locations,
    };
    for (const [id, key] of [
      ['exRetry', 'retry_interval_seconds'],
      ['exThreshold', 'switch_after_429'],
      ['exWaitTimeout', 'attempt_wait_timeout_seconds'],
      ['exStreamIdle', 'stream_idle_timeout_seconds'],
      ['exResponseIdle', 'response_idle_timeout_seconds'],
    ]) {
      const el = $('#' + id);
      const n = Number(el ? el.value : NaN);
      if (!Number.isSafeInteger(n) || n < 1) throw Error('重试间隔、429 阈值与各超时秒数须输入正整数');
      body[key] = n;
    }

    const hbEl = $('#exStreamHeartbeat');
    const rawHb = hbEl ? String(hbEl.value ?? '').trim() : '5';
    const streamHb = rawHb === '' ? 0 : Number(rawHb);
    if (!Number.isSafeInteger(streamHb) || streamHb < 0) {
      throw Error('流式心跳间隔请输入非负整数（0 表示关闭）');
    }
    body.stream_heartbeat_seconds = streamHb;

    const cdEl = $('#exExitCooldown');
    const rawCd = cdEl ? String(cdEl.value ?? '').trim() : '60';
    const exitCooldown = rawCd === '' ? 60 : Number(rawCd);
    if (!Number.isSafeInteger(exitCooldown) || exitCooldown < 0) {
      throw Error('出口节点冷却时间请输入非负整数（0 表示不冷却）');
    }
    body.exit_cooldown_seconds = exitCooldown;

    const winner = Number($('#exWinner') ? $('#exWinner').value : NaN);
    if (!Number.isSafeInteger(winner) || winner < 0) {
      throw Error('首包响应后流式总超时请输入非负整数（0 表示不限）');
    }
    body.winner_timeout_seconds = winner;

    const readBoundedInt = (sel, defVal, min, max, label) => {
      const el = $(sel);
      const raw = el ? String(el.value ?? '').trim() : '';
      const val = raw === '' ? defVal : Number(raw);
      if (!Number.isSafeInteger(val) || val < min || val > max) {
        throw Error(`${label}须输入 ${min}–${max} 之间的整数`);
      }
      return val;
    };

    const exploreInterval = readBoundedInt('#exExitExplorationInterval', 5, 0, 1000, '探索触发间隔');
    const successWindowHours = readBoundedInt('#exExitSuccessWindowHours', 168, 1, 720, '成功历史统计窗口');
    const rank2Threshold = readBoundedInt('#exExitRank2Threshold', 3, 1, 1000, '中级节点晋升门槛');
    const rank3Threshold = readBoundedInt('#exExitRank3Threshold', 10, 1, 10000, '高级节点晋升门槛');
    if (rank3Threshold < rank2Threshold) {
      throw Error('高级节点晋升门槛不能小于中级节点晋升门槛');
    }
    const borrowEl = $('#exExitAllowBorrowCooling');
    const allowBorrowCooling = borrowEl ? !!borrowEl.checked : true;

    body.exit_exploration_interval = exploreInterval;
    body.exit_success_window_hours = successWindowHours;
    body.exit_rank2_threshold = rank2Threshold;
    body.exit_rank3_threshold = rank3Threshold;
    body.exit_allow_borrow_cooling = allowBorrowCooling;

    await API.express.putSettings(body);
    markEngineRaceDirty(false);
    toast('轮询、超时与节点选取策略已保存（平滑热生效，不中断在途请求）', 'ok');
    return true;
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }
}

async function saveEngineLimitsSettings(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  const out = {};
  try {
    for (const f of ENGINE_LIMIT_FIELDS) {
      const el = $('#set_' + f.k);
      if (!el) continue;
      const raw = String(el.value ?? '').trim();
      const num = raw === '' ? 0 : Number(raw);
      if (!Number.isSafeInteger(num)) {
        throw Error(`${f.label} 必须为整数`);
      }
      if (f.min !== undefined && num < f.min) {
        throw Error(`${f.label} 不能小于 ${f.min}`);
      }
      out[f.k] = num;
    }
  } catch (e) {
    toast(e.message, 'err');
    return false;
  }

  try {
    await API.settings.put(out);
    markEngineLimitsDirty(false);
    toast('请求限制已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存请求限制失败: ' + e.message, 'err');
    return false;
  }
}

async function saveEngineHeadersAndFingerprint(event) {
  if (event && typeof event.preventDefault === 'function') event.preventDefault();
  try {
    const hdrEl = $('#exUpstreamHeaderMode');
    const mode = (hdrEl && hdrEl.value) ? hdrEl.value : 'forward';
    if (hdrEl && API.express && typeof API.express.putSettings === 'function') {
      await API.express.putSettings({ upstream_header_mode: mode });
      markEngineHeadersDirty(false);
    }
    if (typeof saveFingerprint === 'function') {
      const ok = await saveFingerprint(mode === 'browser');
      if (ok === false) return false;
    }
    toast('请求头与指纹设置已保存', 'ok');
    return true;
  } catch (e) {
    toast('保存请求头与指纹设置失败: ' + e.message, 'err');
    return false;
  }
}

// ── 默认策略（常规默认策略 & /takeover-mode 接管模式） ────────────────────────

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

function readSafetySettingsFromUI(prefix = 'mp_safety_') {
  const out = {};
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#' + prefix + def.k);
    if (!el) continue;
    const v = String(el.value ?? '').trim().toUpperCase();
    if (v) out[def.k] = v;
  }
  return out;
}

function resolvePolicyFieldVal(f, src) {
  const obj = src && typeof src === 'object' ? src : {};
  if (f.type === 'bool') {
    return obj[f.k] === undefined ? !!f.defaultVal : !!obj[f.k];
  }
  if (f.type === 'select_kv') {
    const raw = String(obj[f.k] ?? '').trim().toLowerCase();
    return Array.isArray(f.opts) && f.opts.some((o) => o.value === raw) ? raw : f.defaultVal;
  }
  if (f.type === 'select') {
    const raw = String(obj[f.k] ?? '').trim();
    return Array.isArray(f.opts) && f.opts.includes(raw) ? raw : f.defaultVal;
  }
  if (f.type === 'int') {
    const raw = obj[f.k];
    if (raw === undefined || raw === null || raw === '') return f.defaultVal ?? 0;
    const n = Number(raw);
    return Number.isFinite(n) && n >= 0 ? Math.floor(n) : (f.defaultVal ?? 0);
  }
  return obj[f.k] === undefined || obj[f.k] === null ? f.defaultVal : String(obj[f.k]);
}

function resolveEffectiveTakeoverPolicy(raw) {
  const src = raw && typeof raw === 'object' ? raw : {};
  const out = {};
  for (const f of TAKEOVER_POLICY_FIELDS) {
    out[f.k] = resolvePolicyFieldVal(f, src);
  }
  const safetyMap = resolveEffectiveSafetyMap(src);
  out.safety_settings = {};
  for (const def of SAFETY_CATEGORY_DEFS) {
    if (safetyMap[def.k]) out.safety_settings[def.k] = safetyMap[def.k];
  }
  return out;
}

function getRecommendedTakeoverPolicy() {
  const raw = enginePolicyState.takeoverRecommended && typeof enginePolicyState.takeoverRecommended === 'object'
    ? enginePolicyState.takeoverRecommended
    : DEFAULT_TAKEOVER_RECOMMENDED;
  return resolveEffectiveTakeoverPolicy(raw);
}

function readPolicyFieldValueFromDOM(f, prefix) {
  const el = $('#' + prefix + f.k);
  if (!el) return { found: false };
  if (f.type === 'bool') {
    return { found: true, value: !!el.checked };
  }
  if (f.type === 'select_kv') {
    const raw = String(el.value ?? '').trim().toLowerCase();
    return { found: true, value: f.opts.some((o) => o.value === raw) ? raw : f.defaultVal };
  }
  if (f.type === 'int') {
    const raw = String(el.value ?? '').trim();
    if (raw === '') return { found: true, value: 0 };
    if (!/^\d+$/.test(raw)) return { found: true, invalid: true, raw };
    const n = Number(raw);
    if (!Number.isSafeInteger(n) || n < 0) return { found: true, invalid: true, raw };
    return { found: true, value: n };
  }
  if (f.type === 'textarea') {
    return { found: true, value: String(el.value ?? '') };
  }
  if (f.type === 'text') {
    return { found: true, value: String(el.value ?? '').trim() };
  }
  const raw = String(el.value ?? '').trim();
  return { found: true, value: (f.opts && f.opts.includes(raw)) ? raw : (raw || f.defaultVal || '') };
}

function snapshotPolicyFormIntoState() {
  for (const f of MODEL_POLICY_FIELDS) {
    const el = $('#mp_' + f.k);
    if (!el) continue;
    enginePolicyState.settings[f.k] = f.type === 'bool' ? !!el.checked : el.value;
  }
  if ($('#mp_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    enginePolicyState.settings.safety_settings = readSafetySettingsFromUI('mp_safety_');
  }
  const tmPrev = (enginePolicyState.settings.takeover_mode && typeof enginePolicyState.settings.takeover_mode === 'object')
    ? Object.assign({}, enginePolicyState.settings.takeover_mode)
    : {};
  let hasTm = false;
  for (const f of TAKEOVER_POLICY_FIELDS) {
    const el = $('#tm_' + f.k);
    if (!el) continue;
    hasTm = true;
    tmPrev[f.k] = f.type === 'bool' ? !!el.checked : el.value;
  }
  if ($('#tm_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    hasTm = true;
    tmPrev.safety_settings = readSafetySettingsFromUI('tm_safety_');
  }
  if (hasTm) {
    enginePolicyState.settings.takeover_mode = tmPrev;
  }
}

function switchPolicySubTab(subTab) {
  const next = subTab === 'takeover' ? 'takeover' : 'normal';
  enginePolicyState.subTab = next;
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('[data-policysub]').forEach((btn) => {
      const active = btn.dataset && btn.dataset.policysub === next;
      if (btn.classList) btn.classList.toggle('active', active);
      if (typeof btn.setAttribute === 'function') btn.setAttribute('aria-selected', active ? 'true' : 'false');
    });
  }
  const normalEl = $('#policySubNormal');
  const takeoverEl = $('#policySubTakeover');
  if (normalEl && normalEl.classList) normalEl.classList.toggle('hidden', next !== 'normal');
  if (takeoverEl && takeoverEl.classList) takeoverEl.classList.toggle('hidden', next !== 'takeover');
}

function applyTakeoverValuesToDOM(tmObj) {
  const resolved = resolveEffectiveTakeoverPolicy(tmObj);
  for (const f of TAKEOVER_POLICY_FIELDS) {
    const el = $('#tm_' + f.k);
    if (!el) continue;
    if (f.type === 'bool') el.checked = !!resolved[f.k];
    else el.value = String(resolved[f.k] ?? '');
  }
  const safetyMap = resolveEffectiveSafetyMap(resolved);
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#tm_safety_' + def.k);
    if (el) el.value = safetyMap[def.k] ?? '';
  }
  enginePolicyState.settings.takeover_mode = resolved;
}

function copyNormalPolicyToTakeover() {
  snapshotPolicyFormIntoState();
  const curTakeover = resolveEffectiveTakeoverPolicy(enginePolicyState.settings.takeover_mode);
  for (const key of TAKEOVER_COPYABLE_FROM_NORMAL_KEYS) {
    const normalField = MODEL_POLICY_FIELDS.find((f) => f.k === key);
    if (!normalField) continue;
    const read = readPolicyFieldValueFromDOM(normalField, 'mp_');
    curTakeover[key] = read.found ? read.value : resolvePolicyFieldVal(normalField, enginePolicyState.settings);
  }
  if ($('#mp_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    curTakeover.safety_settings = readSafetySettingsFromUI('mp_safety_');
  } else {
    const sMap = resolveEffectiveSafetyMap(enginePolicyState.settings);
    const copiedSafety = {};
    for (const def of SAFETY_CATEGORY_DEFS) {
      if (sMap[def.k]) copiedSafety[def.k] = sMap[def.k];
    }
    curTakeover.safety_settings = copiedSafety;
  }
  applyTakeoverValuesToDOM(curTakeover);
  markPolicyDirty(true);
  toast('已从常规默认策略复制共有配置项，请点击保存更改生效', 'ok');
}

function applyTakeoverRecommendedPreset() {
  snapshotPolicyFormIntoState();
  const rec = getRecommendedTakeoverPolicy();
  applyTakeoverValuesToDOM(rec);
  markPolicyDirty(true);
  toast('已填入接管模式推荐预设，请点击保存更改生效', 'ok');
}

function resetForcedToolPolicyDefaults() {
  snapshotPolicyFormIntoState();
  enginePolicyState.settings.forced_tool_name = DEFAULT_FORCED_TOOL_NAME;
  enginePolicyState.settings.forced_tool_random_suffix = true;
  enginePolicyState.settings.forced_tool_prompt_enabled = true;
  enginePolicyState.settings.forced_tool_description = DEFAULT_FORCED_TOOL_DESCRIPTION;
  enginePolicyState.settings.forced_tool_prompt = DEFAULT_FORCED_TOOL_PROMPT;
  enginePolicyDirty = false;
  renderPolicyTab();
  markPolicyDirty(true);
  toast('已填入默认抗截断工具参数，请点击保存更改生效', 'ok');
}

function renderPolicyFieldControl(f, prefix, src) {
  const id = prefix + f.k;
  const val = resolvePolicyFieldVal(f, src);
  if (f.type === 'bool') {
    return `<div class="field bool">
      <div class="min-w-0">
        <label for="${esc(id)}">${esc(f.label)}</label>
        <div class="desc mt-4px">${esc(f.desc)}</div>
      </div>
      <label class="toggle">
        <input type="checkbox" id="${esc(id)}" ${val ? 'checked' : ''}>
        <span class="track"></span>
      </label>
    </div>`;
  }
  if (f.type === 'select_kv') {
    return `<div class="field m-0">
      <label for="${esc(id)}">${esc(f.label)}</label>
      <select id="${esc(id)}">${f.opts.map((o) => `<option value="${esc(o.value)}" ${o.value === val ? 'selected' : ''}>${esc(o.label)}</option>`).join('')}</select>
      <div class="desc">${esc(f.desc)}</div>
    </div>`;
  }
  if (f.type === 'select') {
    return `<div class="field m-0">
      <label for="${esc(id)}">${esc(f.label)}</label>
      <select id="${esc(id)}">${f.opts.map((o) => `<option value="${esc(o)}" ${o === val ? 'selected' : ''}>${esc(o)}</option>`).join('')}</select>
      <div class="desc">${esc(f.desc)}</div>
    </div>`;
  }
  if (f.type === 'int') {
    const minAttr = f.min !== undefined ? f.min : 0;
    const maxAttr = f.max !== undefined ? ` max="${esc(f.max)}"` : '';
    return `<div class="field m-0">
      <label for="${esc(id)}">${esc(f.label)}</label>
      <input type="number" id="${esc(id)}" min="${esc(minAttr)}"${maxAttr} step="1" value="${esc(val)}">
      <div class="desc">${esc(f.desc)}</div>
    </div>`;
  }
  if (f.type === 'textarea') {
    const rows = f.rows || 3;
    const phAttr = f.placeholder ? ` placeholder="${esc(f.placeholder)}"` : '';
    return `<div class="field m-0">
      <label for="${esc(id)}">${esc(f.label)}</label>
      <textarea id="${esc(id)}" rows="${esc(rows)}"${phAttr}>${esc(val)}</textarea>
      <div class="desc">${esc(f.desc)}</div>
    </div>`;
  }
  const ph = f.placeholder !== undefined ? f.placeholder : (f.defaultVal || '');
  const clsAttr = f.mono ? ' class="font-mono"' : '';
  return `<div class="field m-0">
    <label for="${esc(id)}">${esc(f.label)}</label>
    <input type="text" id="${esc(id)}"${clsAttr} value="${esc(val)}" placeholder="${esc(ph)}">
    <div class="desc">${esc(f.desc)}</div>
  </div>`;
}

function renderInputGuardSection(fields, prefix, src, title) {
  const getField = (key) => fields.find((f) => f.k === key);
  return `
    <div class="settings-section-title">${esc(title)}</div>
    <div class="policy-guard-stack">
      <div class="policy-guard-block" data-guard-block="keyword">
        <div class="policy-guard-block-head">
          <div class="policy-guard-block-title"><span class="policy-guard-step">01</span>关键词拦截</div>
          <div class="policy-guard-block-sub">转发至上游前匹配系统提示、对话与工具文本，命中即终止（/express/no 跳过）</div>
        </div>
        <div class="toggle-stack">
          ${renderPolicyFieldControl(getField('keyword_block_enabled'), prefix, src)}
        </div>
        <div class="grid grid-2">
          ${renderPolicyFieldControl(getField('keyword_block_mode'), prefix, src)}
          ${renderPolicyFieldControl(getField('keyword_block_message'), prefix, src)}
        </div>
        <div>
          ${renderPolicyFieldControl(getField('keyword_block_rules'), prefix, src)}
        </div>
      </div>

      <div class="policy-guard-block" data-guard-block="max_input">
        <div class="policy-guard-block-head">
          <div class="policy-guard-block-title"><span class="policy-guard-step">02</span>最大输入限制</div>
          <div class="policy-guard-block-sub">按估算 Token 与纯字符数分别判定，填 0 表示不限制（/express/no 跳过）</div>
        </div>
        <div class="grid grid-2">
          ${renderPolicyFieldControl(getField('max_input_tokens'), prefix, src)}
          ${renderPolicyFieldControl(getField('max_input_chars'), prefix, src)}
          ${renderPolicyFieldControl(getField('max_input_mode'), prefix, src)}
          ${renderPolicyFieldControl(getField('max_input_message'), prefix, src)}
        </div>
      </div>

      <div class="policy-guard-block" data-guard-block="max_duration">
        <div class="policy-guard-block-head">
          <div class="policy-guard-block-title"><span class="policy-guard-step">03</span>最大处理时长控制</div>
          <div class="policy-guard-block-sub">从请求进入代理起计时，到点立即终止上游；适配 600s 网关时推荐填 595（/express/no 跳过）</div>
        </div>
        <div class="grid grid-2">
          ${renderPolicyFieldControl(getField('max_duration_seconds'), prefix, src)}
          ${renderPolicyFieldControl(getField('max_duration_mode'), prefix, src)}
        </div>
        <div>
          ${renderPolicyFieldControl(getField('max_duration_notice'), prefix, src)}
        </div>
      </div>
    </div>`;
}

function renderSafetyCategoriesGrid(prefix, safetyMap) {
  return SAFETY_CATEGORY_DEFS.map((def) => {
    const v = safetyMap[def.k] ?? '';
    const optsHtml = SAFETY_THRESHOLD_OPTIONS.map((o) => `<option value="${esc(o.value)}" ${o.value === v ? 'selected' : ''}>${esc(o.label)}</option>`).join('');
    return `<div class="field m-0">
      <label for="${esc(prefix + def.k)}">${esc(def.label)}</label>
      <select id="${esc(prefix + def.k)}">${optsHtml}</select>
      <div class="desc font-mono">${esc(def.k)}</div>
    </div>`;
  }).join('');
}

function renderTakeoverEndpointsBlock() {
  const origin = (typeof window !== 'undefined' && window.location && window.location.origin)
    ? String(window.location.origin).replace(/\/+$/, '')
    : '';
  const items = [
    { label: '公共服务（OpenAI）', url: origin + '/express/yes/takeover-mode/v1' },
    { label: '公共服务（Gemini）', url: origin + '/express/yes/takeover-mode/v1beta' },
    { label: '个人服务（OpenAI）', url: origin + '/takeover-mode/v1' },
    { label: '个人服务（Gemini）', url: origin + '/takeover-mode/v1beta' },
  ];
  return `<div class="takeover-endpoints-grid">
    ${items.map((it) => `<div class="takeover-endpoint-item">
      <div class="desc">${esc(it.label)}</div>
      <div class="endpoint-row">
        <code class="font-mono">${esc(it.url)}</code>
        <button type="button" class="btn ghost btn-xs" data-copy-text="${esc(it.url)}" onclick="copyText(this.dataset.copyText, this)">复制</button>
      </div>
    </div>`).join('')}
  </div>`;
}

function renderPolicyTab() {
  const form = $('#modelsPolicyForm');
  if (!form) return;
  if (enginePolicyDirty) {
    snapshotPolicyFormIntoState();
  }

  const cur = enginePolicyState.settings || {};
  const tm = resolveEffectiveTakeoverPolicy(cur.takeover_mode);
  const subTab = enginePolicyState.subTab === 'takeover' ? 'takeover' : 'normal';

  const getField = (list, key) => list.find((f) => f.k === key);
  const safetyMap = resolveEffectiveSafetyMap(cur);
  const tmSafetyMap = resolveEffectiveSafetyMap(tm);

  const normalHtml = `
    <div class="settings-section-title">输出与思考默认值</div>
    <div class="toggle-stack mb-16">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'force_max_output_tokens'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'force_return_thoughts'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'strip_trailing_thoughts'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'inject_stream_tool_args'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'force_convert_trailing_system'), 'mp_', cur)}
    </div>
    <div class="grid grid-2 mb-18">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'default_thinking_level'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'non_stream_mode'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'unsupported_thinking_policy'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'mixed_tools_policy'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'anti_truncate_other_tools_policy'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'error_response_mode'), 'mp_', cur)}
    </div>

    <div class="settings-section-title">图像生成默认值</div>
    <div class="grid grid-2 mb-18">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'default_image_size'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'default_response_modalities'), 'mp_', cur)}
    </div>

    <div class="settings-section-title">安全过滤设置（safety_settings）</div>
    <div class="mb-14">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'safety_settings_mode'), 'mp_', cur)}
    </div>
    <div class="grid grid-2 mb-18">
      ${renderSafetyCategoriesGrid('mp_safety_', safetyMap)}
    </div>

    <div class="row-between gap-8 mb-10">
      <div class="settings-section-title m-0">抗截断工具设置</div>
      <button type="button" class="btn ghost btn-compact" id="btnResetForcedToolDefaults" onclick="resetForcedToolPolicyDefaults()">恢复默认抗截断参数</button>
    </div>
    <div class="mb-14">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'forced_tool_name'), 'mp_', cur)}
    </div>
    <div class="toggle-stack mb-14">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'forced_tool_random_suffix'), 'mp_', cur)}
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'forced_tool_prompt_enabled'), 'mp_', cur)}
    </div>
    <div class="mb-14">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'forced_tool_description'), 'mp_', cur)}
    </div>
    <div class="mb-18">
      ${renderPolicyFieldControl(getField(MODEL_POLICY_FIELDS, 'forced_tool_prompt'), 'mp_', cur)}
    </div>
    ${renderInputGuardSection(MODEL_POLICY_FIELDS, 'mp_', cur, '输入拦截与最大时长控制')}`;

  const takeoverHtml = `
    <div class="takeover-banner mb-18">
      <div class="takeover-banner-head">
        <div class="min-w-0">
          <div class="arena-sub-title">接管模式（/takeover-mode）</div>
          <div class="desc mt-4px">仅在请求 URL 包含 <code>/takeover-mode</code> 且非 <code>/express/no</code> 时生效；不会展示在公开凭据生成页（/credentials）。支持公共服务 <code>/express/yes/takeover-mode/...</code>、私用入口 <code>/&lt;私用路径&gt;/yes/takeover-mode/...</code> 及个人服务 <code>/takeover-mode/v1</code>、<code>/takeover-mode/v1beta</code>。URL 中的思考等级、<code>/cs</code> 与 <code>/priority-yes|no</code> 仍保持最高优先级。</div>
        </div>
        <div class="takeover-quick-actions">
          <button type="button" class="btn ghost btn-compact" id="btnCopyNormalToTakeover" onclick="copyNormalPolicyToTakeover()">从常规策略复制</button>
          <button type="button" class="btn btn-compact" id="btnApplyTakeoverRecommended" onclick="applyTakeoverRecommendedPreset()">一键填入推荐预设</button>
        </div>
      </div>
      ${renderTakeoverEndpointsBlock()}
    </div>

    <div class="settings-section-title">1. 输出、思考与流式</div>
    <div class="toggle-stack mb-16">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_max_output_tokens'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_return_thoughts'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_return_thoughts_gemini'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'strip_trailing_thoughts'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_override_thinking'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'ignore_client_sampling_params'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'strip_explicit_cache'), 'tm_', tm)}
    </div>
    <div class="grid grid-2 mb-18">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'default_thinking_level'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'non_stream_mode'), 'tm_', tm)}
      <div class="grid-span-full">
        ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'unsupported_thinking_policy'), 'tm_', tm)}
      </div>
    </div>

    <div class="settings-section-title">2. 工具与抗截断</div>
    <div class="grid grid-2 mb-16">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'mixed_tools_policy'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'anti_truncate_other_tools_policy'), 'tm_', tm)}
      <div class="grid-span-full">
        ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'search_grounding_mode'), 'tm_', tm)}
      </div>
    </div>
    <div class="toggle-stack mb-18">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'inject_stream_tool_args'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_anti_truncate'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'strip_external_tools'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'strip_structured_output'), 'tm_', tm)}
    </div>

    <div class="settings-section-title">3. 安全过滤设置（safety_settings）</div>
    <div class="mb-14">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'safety_settings_mode'), 'tm_', tm)}
    </div>
    <div class="grid grid-2 mb-18">
      ${renderSafetyCategoriesGrid('tm_safety_', tmSafetyMap)}
    </div>

    <div class="settings-section-title">4. 图像生成默认值</div>
    <div class="grid grid-2 mb-18">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'default_image_size'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'default_response_modalities'), 'tm_', tm)}
    </div>

    <div class="settings-section-title">5. 容错与调度接管</div>
    <div class="toggle-stack mb-16">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_thought_signature_fallback'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_convert_trailing_prefill'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'force_convert_trailing_system'), 'tm_', tm)}
    </div>
    <div class="grid grid-2 mb-18">
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'queue_timeout_seconds'), 'tm_', tm)}
      ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'priority_headers_mode'), 'tm_', tm)}
      <div class="grid-span-full">
        ${renderPolicyFieldControl(getField(TAKEOVER_POLICY_FIELDS, 'error_response_mode'), 'tm_', tm)}
      </div>
    </div>
    ${renderInputGuardSection(TAKEOVER_POLICY_FIELDS, 'tm_', tm, '6. 输入拦截与最大时长控制')}`;

  form.innerHTML = `
    <div class="policy-subtabs" role="tablist" aria-label="默认策略模式切换">
      <button type="button" class="btn ghost ov-tab models-tab${subTab === 'normal' ? ' active' : ''}" data-policysub="normal" role="tab" aria-selected="${subTab === 'normal' ? 'true' : 'false'}" onclick="switchPolicySubTab('normal')">常规默认策略</button>
      <button type="button" class="btn ghost ov-tab models-tab${subTab === 'takeover' ? ' active' : ''}" data-policysub="takeover" role="tab" aria-selected="${subTab === 'takeover' ? 'true' : 'false'}" onclick="switchPolicySubTab('takeover')">接管模式（/takeover-mode）</button>
    </div>
    <div id="policySubNormal" class="${subTab === 'normal' ? '' : 'hidden'}">${normalHtml}</div>
    <div id="policySubTakeover" class="${subTab === 'takeover' ? '' : 'hidden'}">${takeoverHtml}</div>`;

  for (const f of MODEL_POLICY_FIELDS) {
    const el = $('#mp_' + f.k);
    if (!el) continue;
    const v = resolvePolicyFieldVal(f, cur);
    if (f.type === 'bool') el.checked = !!v;
    else el.value = String(v ?? '');
  }
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#mp_safety_' + def.k);
    if (el) el.value = safetyMap[def.k] ?? '';
  }
  for (const f of TAKEOVER_POLICY_FIELDS) {
    const el = $('#tm_' + f.k);
    if (!el) continue;
    const v = resolvePolicyFieldVal(f, tm);
    if (f.type === 'bool') el.checked = !!v;
    else el.value = String(v ?? '');
  }
  for (const def of SAFETY_CATEGORY_DEFS) {
    const el = $('#tm_safety_' + def.k);
    if (el) el.value = tmSafetyMap[def.k] ?? '';
  }

  if (!form._policyWired && typeof form.addEventListener === 'function') {
    form._policyWired = true;
    form.addEventListener('input', () => markPolicyDirty(true));
    form.addEventListener('change', () => markPolicyDirty(true));
  }
}

function validatePolicyIntField(f, read, scopeLabel) {
  if (read.invalid) {
    toast(scopeLabel + '中的「' + f.label + '」须为大于等于 0 的整数', 'err');
    return false;
  }
  if (f.type === 'int' && f.minActive !== undefined && f.max !== undefined) {
    if (read.value !== 0 && (read.value < f.minActive || read.value > f.max)) {
      toast(scopeLabel + '中的「' + f.label + '」须为 0（关闭）或 ' + f.minActive + '–' + f.max + ' 之间的整数', 'err');
      return false;
    }
  }
  return true;
}

async function saveModelPolicy() {
  const out = {};
  for (const f of MODEL_POLICY_FIELDS) {
    const read = readPolicyFieldValueFromDOM(f, 'mp_');
    if (!read.found) continue;
    if (!validatePolicyIntField(f, read, '常规默认策略')) {
      return false;
    }
    out[f.k] = read.value;
  }
  if ($('#mp_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    out.safety_settings = readSafetySettingsFromUI('mp_safety_');
  }
  if (typeof out.forced_tool_name === 'string' && !/^[A-Za-z_][A-Za-z0-9_.:-]*$/.test(out.forced_tool_name)) {
    toast('抗截断工具名须以英文字母或下划线开头，且仅包含英文字母、数字、下划线、点、冒号或连字符', 'err');
    return false;
  }

  const takeoverOut = {};
  let hasTakeoverDOM = false;
  for (const f of TAKEOVER_POLICY_FIELDS) {
    const read = readPolicyFieldValueFromDOM(f, 'tm_');
    if (!read.found) continue;
    hasTakeoverDOM = true;
    if (!validatePolicyIntField(f, read, '接管模式')) {
      return false;
    }
    takeoverOut[f.k] = read.value;
  }
  if ($('#tm_safety_' + SAFETY_CATEGORY_DEFS[0].k)) {
    hasTakeoverDOM = true;
    takeoverOut.safety_settings = readSafetySettingsFromUI('tm_safety_');
  }
  if (hasTakeoverDOM) {
    out.takeover_mode = takeoverOut;
  }

  try {
    await API.settings.put(out);
  } catch (e) {
    toast('保存默认策略失败: ' + e.message, 'err');
    return false;
  }

  Object.assign(enginePolicyState.settings, out);
  markPolicyDirty(false);
  toast('默认策略已保存', 'ok');
  return true;
}

function bindEngineFormListeners() {
  const raceForm = $('#engineRaceForm');
  if (raceForm && !raceForm._engineBound) {
    raceForm._engineBound = true;
    raceForm.onsubmit = saveEngineRaceSettings;
    if (typeof raceForm.addEventListener === 'function') {
      raceForm.addEventListener('input', () => markEngineRaceDirty(true));
      raceForm.addEventListener('change', () => markEngineRaceDirty(true));
    }
  }
  const limitsForm = $('#engineLimitsForm');
  if (limitsForm && !limitsForm._engineBound) {
    limitsForm._engineBound = true;
    limitsForm.onsubmit = saveEngineLimitsSettings;
    if (typeof limitsForm.addEventListener === 'function') {
      limitsForm.addEventListener('input', () => markEngineLimitsDirty(true));
      limitsForm.addEventListener('change', () => markEngineLimitsDirty(true));
    }
  }
  const hdrEl = $('#exUpstreamHeaderMode');
  if (hdrEl && !hdrEl._engineBound && typeof hdrEl.addEventListener === 'function') {
    hdrEl._engineBound = true;
    hdrEl.addEventListener('change', () => {
      syncOutboundHeaderModeUI();
      markEngineHeadersDirty(true);
    });
  }
}

async function loadEngineCenter() {
  registerEngineDirtyHandler();
  const generation = ++engineGeneration;
  engineRaceDirty = false;
  enginePolicyDirty = false;
  engineLimitsDirty = false;
  engineHeadersDirty = false;
  enginePolicyState.loaded = false;
  enginePolicyState.loading = false;
  enginePolicyState.subTab = 'normal';
  if (typeof window !== 'undefined') {
    window.hasUnsavedPolicy = false;
    window.hasUnsavedFingerprint = false;
  }
  syncEngineDirtyState();
  bindEngineFormListeners();
  switchEngineTab(curEngineTab, { skipPolicyLazyLoad: true });

  const tasks = [loadEngineExpressAndLimits(generation)];
  if (typeof loadFingerprint === 'function') {
    tasks.push(loadFingerprint());
  }
  await Promise.all(tasks);
}

registerEngineDirtyHandler();
