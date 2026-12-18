package api

import (
	"bytes"
	"encoding/json"
	"net/http"
)

func isCredentialPage(path string) bool {
	return path == "/credentials" || path == "/credentials.js" || path == "/credentials.css" || path == "/credentials-theme.js"
}
func (s *Server) serveCredentialPage(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if r.URL.Path == "/credentials" && r.Method == http.MethodPost {
		if !ps.NicknameBindingEnabled {
			writeJSON(w, http.StatusNotFound, adminErr("not found"))
			return
		}
		s.bindProjectNickname(w, r)
		return
	}
	if !ps.CredentialsPageEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if asset, ok := publicAssetsFor(s.mw.cfg)[r.URL.Path]; ok {
		servePublicAsset(w, r, asset)
		return
	}
	data, err := readPublicPageAsset(s.mw.cfg, "credential-builder.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	appearance := publicAppearance(s.mw.cfg)
	appearance["status_page_enabled"] = ps.StatusPageEnabled
	appearance["nickname_binding_enabled"] = ps.NicknameBindingEnabled
	appearance["default_server_url"] = ps.DefaultServerURL
	appearance["public_key"] = ps.PublicKey
	data = renderPublicPageHTML(data, s.mw.cfg)
	encoded, _ := json.Marshal(appearance)
	data = bytes.ReplaceAll(data, []byte("{{PUBLIC_APPEARANCE}}"), encoded)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
}
