package transform

import "github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"

// PassthroughStrategy 保持模型家族的响应校验规则，跳过请求侧的参数注入与改写。
type PassthroughStrategy struct{ ModelStrategy }

func (s PassthroughStrategy) Enhance(*GeminiRequest, config.ConfigProvider) {}
func (s PassthroughStrategy) Prepare(*GeminiRequest)                        {}
func (s PassthroughStrategy) Validate(*GeminiRequest) error                 { return nil }
func (s PassthroughStrategy) BuildRESTRequest(_ string, req *GeminiRequest, _ config.ConfigProvider) *GeminiRequest {
	return req
}
