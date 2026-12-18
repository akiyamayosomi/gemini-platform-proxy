package config

type PublicField struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

func PublicFieldCatalog(active bool) []PublicField {
	if active {
		return []PublicField{
			{"request_adjusted", "请求调整", "boolean"}, {"thinking_strength", "思考强度", "text"}, {"id", "匿名编号", "text"}, {"model", "使用模型", "text"}, {"state", "状态", "text"}, {"elapsed_ms", "总时间", "duration"}, {"first_ms", "总首字", "duration"}, {"attempts", "Express 尝试次数", "number"}, {"retries", "Express 重试次数", "number"}, {"rate_limits", "累计 429", "number"}, {"upstream_active", "实际上游在途", "number"}, {"first_data", "收到首数据", "number"}, {"waiting", "等待首数据", "number"}, {"express_active", "Express 在途", "number"}, {"prompt_tokens", "输入 Token", "number"}, {"output_tokens", "输出 Token", "number"}, {"tps", "TPS", "tps"}, {"total_tokens", "总 Token", "number"}, {"streaming", "流式请求", "boolean"}, {"anti_truncate", "抗截断", "boolean"}, {"continuation_triggered", "长解码续传", "boolean"}, {"continuation_segments", "续传段数", "number"}, {"cached_tokens", "缓存 Token", "number"}, {"thought_tokens", "思考 Token", "number"}, {"tool_input_tokens", "工具输入 Token", "number"}, {"usage_source", "用量来源", "text"}, {"cost", "花费", "cost"}, {"exchange_rate", "USD/CNY 汇率", "decimal"}, {"usage_metadata", "用量明细", "text"}, {"cost_details", "计价明细", "text"}, {"response_mode", "回应方式", "text"}, {"request_id", "请求 ID", "text"}, {"username", "用户ID", "text"}, {"api_key_name", "服务鉴权 Key 名称", "text"}, {"node_name", "节点名称", "text"}, {"requested_model", "模型", "text"}, {"channel", "渠道", "channel"}, {"attempt_first_ms", "首字", "duration"}, {"client_first_ms", "客户端首帧", "duration"}, {"started_at", "发起时间", "time"}, {"express_project", "进行中的项目名", "text"}, {"express_group", "当前项目ID", "text"}, {"node_rate_limits", "当前节点连续 429", "number"}, {"http_status", "最近 HTTP 状态码", "number"}, {"finish_reason", "结束原因", "finish"}, {"tracking", "已跟踪上游", "boolean"}, {"express_first_data", "Express 首数据数", "number"}, {"success", "是否成功", "boolean"}, {"active_id", "在途序号", "number"}, {"record_id", "记录编号", "number"}, {"raw_status", "处理状态", "text"}, {"tried_nodes", "已尝试节点数", "number"}, {"pvp_attempts", "尝试节点次数", "number"}, {"current_wait_ms", "排队时间", "waiting"},
			{"family", "模型家族", "text"},
			{"api_protocol", "接入协议", "text"},
			{"priority_headers", "优先路由头", "boolean"},
			{"search_grounding", "联网搜索", "boolean"},
			{"thought_keepalive", "思考保活剥离", "boolean"},
			{"signature_fallback", "缺签自动补齐", "boolean"},
			{"queue_timeout_sec", "生效排队超时", "text"},
			{"express_location", "命中地区", "text"},
			{"credential_count", "轮询 Key 组数", "number"},
			{"outbound_mode", "出站方式", "text"},
			{"node_protocol", "节点协议", "text"},
			{"brewing_ms", "思考酝酿耗时", "duration"},
			{"retry_wait_ms", "重试等待耗时", "duration"},
			{"cache_hit_rate", "缓存命中率", "text"},
			{"uncached_prompt_tokens", "未缓存输入 Token", "number"},
			{"thought_ratio", "思考 Token 占比", "text"},
		}
	}
	return []PublicField{
		{"request_adjusted", "请求调整", "boolean"}, {"thinking_strength", "思考强度", "text"}, {"time", "完成时间（秒）", "time"}, {"model", "使用模型", "text"}, {"channel", "渠道", "channel"}, {"result", "结果", "text"}, {"raw_status", "处理状态", "text"}, {"status", "HTTP 状态码", "number"}, {"first_ms", "总首字", "duration"}, {"attempt_first_ms", "首字", "duration"}, {"total_ms", "总耗时", "duration"}, {"prompt_tokens", "输入 Token", "number"}, {"output_tokens", "输出 Token", "number"}, {"tps", "TPS", "tps"}, {"total_tokens", "总 Token", "number"}, {"streaming", "流式请求", "boolean"}, {"anti_truncate", "抗截断", "boolean"}, {"continuation_triggered", "长解码续传", "boolean"}, {"continuation_segments", "续传段数", "number"}, {"cached_tokens", "缓存 Token", "number"}, {"thought_tokens", "思考 Token", "number"}, {"tool_input_tokens", "工具输入 Token", "number"}, {"usage_source", "用量来源", "text"}, {"cost", "花费", "cost"}, {"exchange_rate", "USD/CNY 汇率", "decimal"}, {"usage_metadata", "用量明细", "text"}, {"cost_details", "计价明细", "text"}, {"response_mode", "回应方式", "text"}, {"request_id", "请求 ID", "text"}, {"username", "用户ID", "text"}, {"api_key_name", "服务鉴权 Key 名称", "text"}, {"node_name", "节点名称", "text"}, {"requested_model", "模型", "text"}, {"client_first_ms", "客户端首帧", "duration"}, {"record_id", "记录编号", "number"}, {"exact_time", "完成时间（秒）", "time"}, {"family", "模型家族", "text"}, {"output_ms", "输出耗时", "duration"}, {"finish_reason", "结束原因", "finish"}, {"integrity", "完整性", "text"}, {"error_reason", "详细错误", "text"}, {"anti_truncate_transport", "抗截断传输方式", "text"}, {"tool_transport_audit", "工具与项目识别记录", "text"}, {"node_address", "节点地址（不含凭据）", "text"}, {"success", "是否成功", "boolean"}, {"express_project", "成功项目名", "text"}, {"express_group", "当前项目ID", "text"}, {"credential_projects", "传入项目组列表", "text"}, {"tried_nodes", "已尝试节点数", "number"}, {"pvp_attempts", "尝试节点次数", "number"}, {"rate_limits", "累计 429", "number"},
		{"started_at", "发起时间", "time"},
		{"api_protocol", "接入协议", "text"},
		{"priority_headers", "优先路由头", "boolean"},
		{"search_grounding", "联网搜索", "boolean"},
		{"thought_keepalive", "思考保活剥离", "boolean"},
		{"signature_fallback", "缺签自动补齐", "boolean"},
		{"queue_timeout_sec", "生效排队超时", "text"},
		{"express_location", "命中地区", "text"},
		{"credential_count", "轮询 Key 组数", "number"},
		{"outbound_mode", "出站方式", "text"},
		{"node_protocol", "节点协议", "text"},
		{"brewing_ms", "思考酝酿耗时", "duration"},
		{"retry_wait_ms", "重试等待耗时", "duration"},
		{"cache_hit_rate", "缓存命中率", "text"},
		{"uncached_prompt_tokens", "未缓存输入 Token", "number"},
		{"thought_ratio", "思考 Token 占比", "text"},
	}
}
func DefaultPublicFields(active bool) []string {
	if active {
		return []string{
			"started_at", "username", "record_id", "raw_status", "requested_model",
			"thinking_strength", "rate_limits", "current_wait_ms", "first_ms", "elapsed_ms",
			"finish_reason", "node_name", "continuation_triggered", "http_status",
			"prompt_tokens", "cached_tokens", "thought_tokens", "output_tokens",
			"tps", "cost", "express_group", "streaming", "request_adjusted", "anti_truncate",
		}
	}
	return []string{
		"record_id", "username", "time", "requested_model", "thinking_strength",
		"finish_reason", "prompt_tokens", "cached_tokens", "thought_tokens", "output_tokens",
		"tps", "cost", "continuation_triggered", "attempt_first_ms", "first_ms",
		"total_ms", "status", "streaming", "request_adjusted", "anti_truncate",
		"node_name", "express_project",
	}
}
func ValidPublicField(active bool, id string) bool {
	for _, f := range PublicFieldCatalog(active) {
		if f.ID == id {
			return true
		}
	}
	return false
}
func publicFields(c *AppConfig, active bool) []string {
	values := c.PublicHistoryFields
	if active {
		values = c.PublicActiveFields
	}
	if values == nil {
		return DefaultPublicFields(active)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, v := range *values {
		if v == "cost_usd" || v == "cost_cny" {
			v = "cost"
		}
		if ValidPublicField(active, v) && !seen[v] {
			out = append(out, v)
			seen[v] = true
		}
	}
	return out
}
func (a configAccessor) PublicFields(active bool) []string {
	return publicFields(a.load(), active)
}
func PublicFields(c ConfigProvider, active bool) []string {
	if p, ok := c.(interface{ PublicFields(bool) []string }); ok {
		return p.PublicFields(active)
	}
	return DefaultPublicFields(active)
}
func SelectedPublicColumns(c ConfigProvider, active bool) []PublicField {
	out := []PublicField{}
	for _, id := range PublicFields(c, active) {
		for _, f := range PublicFieldCatalog(active) {
			if f.ID == id {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

func (a configAccessor) PublicNodeNameFilter() string { return a.load().PublicNodeNameFilter }
func PublicNodeNameFilter(c ConfigProvider) string {
	if p, ok := c.(interface{ PublicNodeNameFilter() string }); ok {
		return p.PublicNodeNameFilter()
	}
	return ""
}

func (a configAccessor) PublicPauseWhenUnfocused() bool { return a.load().PublicPauseWhenUnfocused }
func PublicPauseWhenUnfocused(c ConfigProvider) bool {
	if p, ok := c.(interface{ PublicPauseWhenUnfocused() bool }); ok {
		return p.PublicPauseWhenUnfocused()
	}
	return false
}

func (a configAccessor) PublicCredentialNotice() string { return a.load().PublicCredentialNotice }
func (a configAccessor) PublicLobbyNotice() string      { return a.load().PublicLobbyNotice }
func PublicLobbyNotice(c ConfigProvider) string {
	if p, ok := c.(interface{ PublicLobbyNotice() string }); ok {
		return p.PublicLobbyNotice()
	}
	return ""
}
func (a configAccessor) PublicLobbyNoticeEnabled() bool {
	return lobbyNoticeEnabled(a.load().PublicLobbyNoticeEnabled)
}
func lobbyNoticeEnabled(value *bool) bool { return value == nil || *value }
func PublicLobbyNoticeEnabled(c ConfigProvider) bool {
	if p, ok := c.(interface{ PublicLobbyNoticeEnabled() bool }); ok {
		return p.PublicLobbyNoticeEnabled()
	}
	return true
}
func PublicCredentialNotice(c ConfigProvider) string {
	if p, ok := c.(interface{ PublicCredentialNotice() string }); ok {
		return p.PublicCredentialNotice()
	}
	return ""
}
