package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/admin"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const versionedPublicCache = "public, max-age=31536000, immutable"

var (
	safePublicBackgroundCSS = regexp.MustCompile(`^url\('/status/background(?:\.jpg\?v=[a-f0-9]{32})?'\)$`)
	safeAdminBackgroundCSS  = regexp.MustCompile(`^url\('/(?:admin|[A-Za-z0-9]{16})/background(?:\.jpg\?v=[a-f0-9]{32})?'\)$`)
)

func isDisplayBackgroundCSS(value string) bool {
	v := strings.TrimSpace(value)
	return safePublicBackgroundCSS.MatchString(v) || safeAdminBackgroundCSS.MatchString(v)
}

type publicAsset struct {
	name    string
	data    []byte
	version string
}

func assetVersion(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:16])
}

func resolvePublicPagesDir(cfg config.ConfigProvider) string {
	var candidate string
	if envDir := strings.TrimSpace(os.Getenv("GPP_PUBLIC_PAGES_DIR")); envDir != "" {
		candidate = filepath.Clean(envDir)
	} else if cfg != nil && strings.TrimSpace(cfg.ConfigDir()) != "" {
		candidate = filepath.Join(cfg.ConfigDir(), "public_pages")
	}
	if candidate == "" {
		return ""
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.IsDir() {
		return ""
	}
	return candidate
}

func readPublicPageAssetFromDir(extDir, name string) ([]byte, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return nil, fs.ErrNotExist
	}
	if extDir != "" {
		extPath := filepath.Join(extDir, name)
		if info, err := os.Stat(extPath); err == nil && info.Mode().IsRegular() {
			if data, errRead := os.ReadFile(extPath); errRead == nil {
				return data, nil
			}
		}
	}
	return fs.ReadFile(admin.Assets, "assets/"+name)
}

func readPublicPageAsset(cfg config.ConfigProvider, name string) ([]byte, error) {
	return readPublicPageAssetFromDir(resolvePublicPagesDir(cfg), name)
}

var publicAssetRouteNames = map[string]string{
	"/status.css":           "public-status.css",
	"/status.js":            "public-status.js",
	"/status-theme.js":      "appearance-theme.js",
	"/credentials.css":      "credential-builder.css",
	"/credentials-theme.js": "credential-theme.js",
	"/credentials.js":       "credential-builder.js",
}

func buildPublicAssetsMap(read func(name string) ([]byte, error)) (map[string]publicAsset, error) {
	base, err := read("base.css")
	if err != nil {
		return nil, err
	}
	components, err := read("components.css")
	if err != nil {
		return nil, err
	}
	layout, err := read("public-status.css")
	if err != nil {
		return nil, err
	}
	out := make(map[string]publicAsset, len(publicAssetRouteNames))
	for path, name := range publicAssetRouteNames {
		var data []byte
		switch path {
		case "/status.css":
			data = bytes.Join([][]byte{base, components, layout}, []byte("\n"))
		case "/credentials.css":
			cred, errCred := read(name)
			if errCred != nil {
				return nil, errCred
			}
			data = bytes.Join([][]byte{base, components, layout, cred}, []byte("\n"))
		default:
			raw, errRaw := read(name)
			if errRaw != nil {
				return nil, errRaw
			}
			data = raw
		}
		out[path] = publicAsset{name, data, assetVersion(data)}
	}
	return out, nil
}

var publicAssets = sync.OnceValue(func() map[string]publicAsset {
	out, err := buildPublicAssetsMap(func(name string) ([]byte, error) {
		return fs.ReadFile(admin.Assets, "assets/"+name)
	})
	if err != nil {
		panic(err)
	}
	return out
})

func publicAssetsFor(cfg config.ConfigProvider) map[string]publicAsset {
	extDir := resolvePublicPagesDir(cfg)
	if extDir == "" {
		return publicAssets()
	}
	out, err := buildPublicAssetsMap(func(name string) ([]byte, error) {
		return readPublicPageAssetFromDir(extDir, name)
	})
	if err != nil {
		return publicAssets()
	}
	return out
}

func renderPublicPageHTML(data []byte, cfg config.ConfigProvider) []byte {
	for path, asset := range publicAssetsFor(cfg) {
		data = bytes.ReplaceAll(data, []byte(path+"?v={{ASSET_VERSION}}"), []byte(path+"?v="+asset.version))
	}
	return injectPageThemeStyle(data, cfg)
}

func servePublicAsset(w http.ResponseWriter, r *http.Request, asset publicAsset) {
	w.Header().Set("Content-Type", contentTypeFor(asset.name))
	// /credentials.js 不使用长期缓存，确保凭据生成脚本随更新即时生效。
	if r.URL.Path != "/credentials.js" && r.URL.RawQuery == "v="+asset.version {
		w.Header().Set("Cache-Control", versionedPublicCache)
	}
	if r.Method == http.MethodGet {
		_, _ = w.Write(asset.data)
	}
}
