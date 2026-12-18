package api

import (
	"bytes"
	"context"
	"net/http"
	"strings"
)

type adminBaseContextKey struct{}

func adminBaseFrom(r *http.Request) string {
	value, _ := r.Context().Value(adminBaseContextKey{}).(string)
	return value
}
func adminCookiePath(r *http.Request) string {
	if base := adminBaseFrom(r); base != "" {
		return base + "/"
	}
	return "/"
}
func privateBackground(r *http.Request, value string) string {
	if base := adminBaseFrom(r); base != "" {
		value = strings.ReplaceAll(value, base+"/assets/", "/assets/")
		return strings.ReplaceAll(value, "/assets/", base+"/assets/")
	}
	return value
}
func canonicalPrivateBackground(r *http.Request, value string) string {
	if base := adminBaseFrom(r); base != "" {
		return strings.ReplaceAll(value, base+"/assets/", "/assets/")
	}
	return value
}
func privateBackgrounds(r *http.Request, values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = privateBackground(r, v)
	}
	return out
}
func rewriteAdminAsset(data []byte, r *http.Request) []byte {
	base := adminBaseFrom(r)
	if base == "" {
		return data
	}
	data = bytes.ReplaceAll(data, []byte("/api/admin"), []byte(base+"/api"))
	data = bytes.ReplaceAll(data, []byte("/admin/"), []byte(base+"/"))
	data = bytes.ReplaceAll(data, []byte("/assets/"), []byte(base+"/assets/"))
	return data
}
func (s *Server) handlePrivateAdmin(w http.ResponseWriter, r *http.Request) {
	base := s.mw.currentAdminBase()
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if r.URL.Path == base {
		http.Redirect(w, r, base+"/", http.StatusFound)
		return
	}
	suffix := strings.TrimPrefix(r.URL.Path, base)
	logical := r.Clone(context.WithValue(r.Context(), adminBaseContextKey{}, base))
	switch {
	case strings.HasPrefix(suffix, "/api/"):
		logical.URL.Path = "/api/admin/" + strings.TrimPrefix(suffix, "/api/")
		s.admin.handleAdminAPI(w, logical)
	case suffix == "/background" || suffix == "/background.jpg":
		serveBackgroundRequest(w, r, s.mw.cfg, suffix == "/background.jpg" && r.URL.RawQuery != "")
	case strings.HasPrefix(suffix, "/assets/"):
		if !requireAdmin(r) {
			s.admin.adminUnauthorized(w)
			return
		}
		logical.URL.Path = suffix
		s.handleAssets(w, logical)
	default:
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(405)
			return
		}
		logical.URL.Path = "/admin" + suffix
		s.admin.handleAdminPage(w, logical)
	}
}
