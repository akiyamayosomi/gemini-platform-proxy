package api

import (
	"errors"
	"net/http"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

var errStoppedByAdmin = errors.New("request stopped by administrator")

// adminStopRequest 按 req_id 取消指定的在途请求；请求已结束或不存在时返回 stopped=false。
func (adm *AdminHandler) adminStopRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReqID string `json:"req_id"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if body.ReqID == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 req_id"))
		return
	}
	stopped := false
	if adm.peer != nil {
		stopped = adm.peer.StopRequest(body.ReqID)
	} else {
		stopped = stats.CancelReq(body.ReqID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": stopped})
}

// stopInflightByIPMatcher 中止本机及排干旧槽位中所有来源 IP 命中 match 的在途请求，
// 保持与管理员手动停止一致的「管理员取消」归类。
func (adm *AdminHandler) stopInflightByIPMatcher(match func(ip string) bool) int {
	if match == nil {
		return 0
	}
	if adm != nil && adm.peer != nil {
		return adm.peer.StopRequestsByIPMatcher(match)
	}
	return stats.CancelReqsByIPMatcher(match)
}

// substituteAdminStop 将管理员主动停止的请求转换为 503 错误响应，非管理员停止时原样返回。
func substituteAdminStop(reqID string, ve *vertex.VertexError) *vertex.VertexError {
	if ve == nil || !stats.ReqStoppedByAdmin(reqID) {
		return ve
	}
	return vertex.NewUnavailableError("请求已被管理员强制停止", errors.Join(errStoppedByAdmin, ve))
}
