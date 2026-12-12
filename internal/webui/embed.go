// Package webui 提供内置的清关落地工作台 Web 页面。
//
// 页面是原生 HTML/CSS/JS，没有构建步骤；通过 go:embed 打进二进制，
// 部署时不需要 Node、npm 或额外的静态目录。路由约定：
//
//   - GET /             → 工作台单页（hash 路由：#/dashboard、#/query…）
//   - GET /assets/*     → 页面自带的 JS/CSS（文件名不带 hash，因此不缓存）
//   - GET /api/未知路径  → 404 JSON（与接口层保持一致，不返回 HTML）
//   - 其余无扩展名路径    → 回退 index.html，留给前端路由
package webui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed static
var embedded embed.FS

const (
	indexName    = "index.html"
	assetsPrefix = "assets/"
	// contentSecurityPolicy 只允许同源脚本/样式和图片（blob: 供下载预览用）。
	contentSecurityPolicy = "default-src 'self'; " +
		"img-src 'self' data: blob:; " +
		"style-src 'self' 'unsafe-inline'; " +
		"script-src 'self'; " +
		"connect-src 'self'; " +
		"font-src 'self'; " +
		"object-src 'none'; " +
		"base-uri 'self'; " +
		"form-action 'self'; " +
		"frame-ancestors 'none'"
)

type handler struct {
	files fs.FS
	index []byte
}

// Handler 返回托管内置页面的 http.Handler。
func Handler() http.Handler {
	root, err := fs.Sub(embedded, "static")
	if err != nil {
		panic("webui: 无法读取内嵌静态目录：" + err.Error())
	}
	index, err := fs.ReadFile(root, indexName)
	if err != nil {
		panic("webui: 缺少内嵌 index.html：" + err.Error())
	}
	return &handler{files: root, index: index}
}

func (h *handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	setCommonHeaders(writer.Header())

	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writer.Header().Set("Allow", "GET, HEAD")
		writeJSONError(writer, http.StatusMethodNotAllowed, "页面只支持 GET")
		return
	}
	if request.URL.Path == "/api" || strings.HasPrefix(request.URL.Path, "/api/") {
		writeJSONError(writer, http.StatusNotFound, "接口不存在："+request.URL.Path)
		return
	}

	clean := path.Clean("/" + request.URL.Path)
	if clean == "/" || clean == "/index.html" {
		h.serveIndex(writer, request)
		return
	}

	name := strings.TrimPrefix(clean, "/")
	if file, ok := h.lookup(name); ok {
		writer.Header().Set("Cache-Control", "no-cache")
		writer.Header().Set("Content-Type", contentTypeFor(name))
		writer.Header().Set("Content-Length", strconv.Itoa(len(file)))
		writer.WriteHeader(http.StatusOK)
		if request.Method != http.MethodHead {
			_, _ = writer.Write(file)
		}
		return
	}

	// 带扩展名的路径是静态资源：缺失就 404，不能把 index.html 当 JS/CSS 返回。
	if strings.Contains(path.Base(clean), ".") || clean == "/assets" || strings.HasPrefix(clean, "/assets/") {
		writeJSONError(writer, http.StatusNotFound, "静态资源不存在："+request.URL.Path)
		return
	}

	h.serveIndex(writer, request)
}

func (h *handler) serveIndex(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("Content-Length", strconv.Itoa(len(h.index)))
	writer.WriteHeader(http.StatusOK)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(h.index)
	}
}

// lookup 只允许读取内嵌目录里存在的普通文件；fs.FS 会拒绝 .. 越界。
func (h *handler) lookup(name string) ([]byte, bool) {
	if name == "" || strings.HasPrefix(name, "/") || name == "." {
		return nil, false
	}
	info, err := fs.Stat(h.files, name)
	if err != nil || info.IsDir() {
		return nil, false
	}
	data, err := fs.ReadFile(h.files, name)
	if err != nil {
		return nil, false
	}
	return data, true
}

func setCommonHeaders(header http.Header) {
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "same-origin")
	header.Set("X-Frame-Options", "DENY")
	header.Set("Content-Security-Policy", contentSecurityPolicy)
}

func contentTypeFor(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	}
	if typed := mime.TypeByExtension(path.Ext(name)); typed != "" {
		return typed
	}
	return "application/octet-stream"
}

func writeJSONError(writer http.ResponseWriter, status int, detail string) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(map[string]string{"detail": detail})
}
