package web

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
)

//go:embed all:spa
var spaFS embed.FS

var spaSub fs.FS

func init() {
	spaSub, _ = fs.Sub(spaFS, "spa")
}

type gatewayBaseKey struct{}

// WithGatewayBase 标记请求来自统一网关入口，并注入网关 base 路径（如 /app/faststrm/）。
func WithGatewayBase(ctx context.Context, base string) context.Context {
	return context.WithValue(ctx, gatewayBaseKey{}, base)
}

func gatewayBaseFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(gatewayBaseKey{}).(string)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "/") {
		v = "/" + v
	}
	if !strings.HasSuffix(v, "/") {
		v += "/"
	}
	return v
}

func injectBaseHref(html, baseHref string) string {
	if baseHref == "" {
		return html
	}
	return strings.Replace(html, "<head>", `<head><base href="`+baseHref+`">`, 1)
}

// SPAHandler 返回 Vite 构建的 React SPA。
// 直接从 embed.FS 查找文件，未命中则回退到 index.html。
func SPAHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		baseHref := gatewayBaseFromContext(r.Context())
		if baseHref == "" {
			baseHref = "/"
		}
		// 未匹配的 API 不能回退到 index.html：播放器/前端拿到 200 HTML
		// 会把“接口不存在”误判成成功，排查时非常隐蔽。
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			writeAPIError(w, r, r.URL.Path)
			return
		}

		cleanPath := strings.TrimPrefix(r.URL.Path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		// 尝试从 embed.FS 读取文件
		if data, err := fs.ReadFile(spaSub, cleanPath); err == nil {
			if cleanPath == "index.html" {
				data = []byte(injectBaseHref(string(data), baseHref))
			}
			w.Header().Set("Content-Type", contentType(cleanPath))
			// index.html 始终不缓存，确保 SPA 入口点始终获取最新版本
			if cleanPath == "index.html" {
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=86400")
			}
			// 必须显式写状态码：go-zero 的 notFoundHandler 会把本 handler 包进
			// HeaderOnceResponseWriter，并在其后强制调用 WriteHeader(404)。
			// 该包装器的 Write() 只是转发底层、不会置位 wroteHeader，
			// 若这里只调 Write，收尾的 WriteHeader(404) 会二次写头并打出
			// "superfluous response.WriteHeader call"。显式 WriteHeader(200) 可将其抑制。
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}

		// SPA fallback：所有不匹配的路径返回 index.html
		indexHTML, _ := fs.ReadFile(spaSub, "index.html")
		indexHTML = []byte(injectBaseHref(string(indexHTML), baseHref))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexHTML)
	}
}

func writeAPIError(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusNotFound
	body := `{"error":"API route not found"}`
	if path == "/api/fs/get" || strings.HasPrefix(path, "/api/fs/get/") {
		status = http.StatusGone
		body = `{"code":"LEGACY_ENDPOINT_REMOVED","error":"/api/fs/get 已移除，请使用 faststrm-migrate 或重建 STRM"}`
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body))
	}
}

func contentType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	default:
		return "application/octet-stream"
	}
}
