package api

import (
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// publicPVPStatus 返回公开状态页展示的请求状态文本，已完成状态优先于输出中状态。
func publicPVPStatus(a stats.ActiveRequest) string {
	switch a.Status {
	case "成功":
		if strings.TrimSpace(a.FinishReason) == "TIMEOUT_STOP" {
			return "超时收尾 (¬_¬)"
		}
		return "成功结束 (๑•̀ㅂ•́)و"
	case "超时收尾":
		return "超时收尾 (¬_¬)"
	case "失败":
		return "失败收场 (つд⊂)"
	case "已取消":
		return "请求取消 (´-ω-`)"
	case "取消出字":
		return "出字取消 Σ(ﾟДﾟ)!!"
	case "请求非法":
		return "请求非法 (｀д´)"
	}
	if a.FinishedAt > 0 {
		if a.Success != nil && *a.Success {
			if strings.TrimSpace(a.FinishReason) == "TIMEOUT_STOP" {
				return "超时收尾 (¬_¬)"
			}
			return "成功结束 (๑•̀ㅂ•́)و"
		}
		if a.FinalStatus == 499 {
			return "请求取消 (´-ω-`)"
		}
		return "失败收场 (つд⊂)"
	}
	if a.OutputStarted || a.TTFBMs > 0 {
		return "输出中 (ﾉ>ω<)ﾉ"
	}
	if strings.HasPrefix(a.Status, "Express HTTP 429，") || strings.HasPrefix(a.Status, "Express 429（") {
		return "P输了 (´;ω;`)"
	}
	if strings.HasPrefix(a.Status, "Express HTTP ") {
		return "出错了 (; ´Д｀)"
	}
	if a.UpstreamTTFBMs > 0 {
		return "酝酿中 (･ω･?)"
	}
	switch a.Status {
	case "Express 等待上游响应", "Express 接收上游输出":
		return "PVP中 (ง •̀_•́)ง"
	case "", "处理中":
		if a.ExpressAttempts > 0 || a.UpstreamProgress.Active > 0 {
			return "PVP中 (ง •̀_•́)ง"
		}
		return "准备请求 (･ω･)ﾉ"
	default:
		return "出错了 (; ´Д｀)"
	}
}

// publicStatusCountsAsOutputting 用于公开状态页与个人调用统计，将「输出中」与「酝酿中」计入输出中请求数。
func publicStatusCountsAsOutputting(a stats.ActiveRequest) bool {
	if a.FinishedAt != 0 {
		return false
	}
	st := publicPVPStatus(a)
	return st == "输出中 (ﾉ>ω<)ﾉ" || st == "酝酿中 (･ω･?)"
}
