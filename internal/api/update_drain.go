package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
)

const updateDrainMessage = "(╥﹏╥) 服务需要进行版本更新，预计几秒内即可恢复服务，您几乎可以立即重试。非常非常抱歉打断您的请求！"

var errUpdateDrain = errors.New("request stopped for version update")

type updateDrain struct {
	mu       sync.Mutex
	until    time.Time
	handover bool
	requests map[*updateDrainRequest]struct{}
}

type updateDrainRequest struct {
	drain  *updateDrain
	cancel context.CancelCauseFunc
	output bool
}

type updateDrainKey struct{}

func (d *updateDrain) admit(parent context.Context) (context.Context, func(), bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handover || time.Now().Before(d.until) {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancelCause(parent)
	entry := &updateDrainRequest{drain: d, cancel: cancel}
	if d.requests == nil {
		d.requests = make(map[*updateDrainRequest]struct{})
	}
	d.requests[entry] = struct{}{}
	return context.WithValue(ctx, updateDrainKey{}, entry), func() {
		cancel(nil)
		d.mu.Lock()
		delete(d.requests, entry)
		d.mu.Unlock()
	}, true
}

// enterHandover 启用蓝绿交接停单排干模式：拒绝所有新业务请求，但绝不取消任何已在途请求。
func (d *updateDrain) enterHandover() updateDrainStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handover = true
	state := updateDrainStatus{Draining: true, Active: len(d.requests), SupportsWaitForIdle: true}
	for entry := range d.requests {
		if entry.output {
			state.Output++
		}
	}
	return state
}

func (d *updateDrain) status() updateDrainStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	state := updateDrainStatus{
		Draining:            d.handover || time.Now().Before(d.until),
		Active:              len(d.requests),
		SupportsWaitForIdle: true,
	}
	for entry := range d.requests {
		if entry.output {
			state.Output++
		}
	}
	return state
}

// claimUpdateOutput 在写出首个模型内容帧或完整 JSON 响应前登记输出状态。
func claimUpdateOutput(ctx context.Context) bool {
	entry, _ := ctx.Value(updateDrainKey{}).(*updateDrainRequest)
	if entry == nil {
		return true
	}
	entry.drain.mu.Lock()
	defer entry.drain.mu.Unlock()
	if errors.Is(context.Cause(ctx), errUpdateDrain) {
		return false
	}
	entry.output = true
	return true
}

type updateDrainStatus struct {
	Draining            bool `json:"draining"`
	Active              int  `json:"active"`
	Output              int  `json:"output"`
	SupportsWaitForIdle bool `json:"supports_wait_for_idle"`
}

func (d *updateDrain) controlMode(method string, waitForIdle bool) updateDrainStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	state := updateDrainStatus{Active: len(d.requests), SupportsWaitForIdle: true}
	for entry := range d.requests {
		if entry.output {
			state.Output++
		}
	}
	switch method {
	case http.MethodPost:
		if !d.handover && state.Output == 0 && (!waitForIdle || state.Active == 0) {
			d.until = now.Add(2 * time.Minute)
			for entry := range d.requests {
				entry.cancel(errUpdateDrain)
			}
		}
	case http.MethodDelete:
		d.until = time.Time{}
	}
	state.Draining = d.handover || now.Before(d.until)
	return state
}

func updateDrainError() *vertex.VertexError {
	return vertex.NewUnavailableError(updateDrainMessage, errUpdateDrain)
}

func updateDrainBody() map[string]any {
	return map[string]any{"error": map[string]any{
		"code": http.StatusServiceUnavailable, "status": "UNAVAILABLE", "message": updateDrainMessage,
	}}
}

func (adm *AdminHandler) adminUpdateDrain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		adm.adminMethodNotAllowed(w)
		return
	}
	if adm.update == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("更新控制未初始化"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	mode := r.URL.Query().Get("mode")
	if mode != "" && mode != "no-output" && mode != "idle" {
		writeJSON(w, http.StatusBadRequest, adminErr("无效的更新触发模式"))
		return
	}
	writeJSON(w, http.StatusOK, adm.update.controlMode(r.Method, mode == "idle"))
}
