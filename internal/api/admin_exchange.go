package api

import (
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/exchange"
	"net/http"
)

func (adm *AdminHandler) adminRefreshExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	settings, err := exchange.Refresh(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, adminErr("汇率更新失败，保留已有汇率: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
