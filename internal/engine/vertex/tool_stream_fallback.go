package vertex

import (
	"errors"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"strings"
)

// unsupportedArgumentStreaming 判断错误是否为上游明确拒绝 streamFunctionCallArguments 字段的 400 响应。
func unsupportedArgumentStreaming(err error) bool {
	if err == nil {
		return false
	}
	status := 0
	message := ""
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		status = upstream.Status
		message = string(upstream.Body)
	} else {
		var vertex *VertexError
		if errors.As(err, &vertex) {
			status = vertex.Code
			message = vertex.Message + " " + vertex.UpstreamResponse
		}
	}
	if status != 400 {
		return false
	}
	message = strings.ToLower(message)
	if !strings.Contains(message, "streamfunctioncallarguments") &&
		!strings.Contains(message, "stream_function_call_arguments") &&
		!strings.Contains(message, "streaming function call arguments") {
		return false
	}
	for _, word := range []string{"not supported", "unsupported", "unknown", "unrecognized", "cannot find field", "does not support", "not available", "not enabled"} {
		if strings.Contains(message, word) {
			return true
		}
	}
	return false
}
