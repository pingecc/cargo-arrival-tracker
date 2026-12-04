package api

import (
	"net/http"
	"strings"
)

// corsMiddleware 给接口加跨域响应头，便于「前端独立部署（另一个域名/端口）」时直接调用。
//
// 默认 CORS_ORIGINS="*"（内网工具，接口本身无鉴权）；留空则完全关闭 CORS，
// 此时只能用同源访问或由 Nginx/Vite 代理转发（推荐的生产做法）。
func corsMiddleware(origins []string, next http.Handler) http.Handler {
	if len(origins) == 0 {
		return next
	}

	allowAll := false
	allowed := make(map[string]bool, len(origins))
	for _, origin := range origins {
		trimmed := strings.TrimSpace(origin)
		switch {
		case trimmed == "*":
			allowAll = true
		case trimmed != "":
			allowed[strings.ToLower(trimmed)] = true
		}
	}

	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		origin := strings.TrimSpace(request.Header.Get("Origin"))
		allow := ""
		switch {
		case origin == "":
			// 同源请求或服务端调用，不需要跨域头
		case allowAll:
			allow = "*"
		case allowed[strings.ToLower(origin)]:
			allow = origin
		}

		if allow != "" {
			header := writer.Header()
			header.Set("Access-Control-Allow-Origin", allow)
			header.Add("Vary", "Origin")
			header.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			header.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			// 导出接口的条数与文件名放在响应头里，跨域时前端要读得到。
			header.Set("Access-Control-Expose-Headers", "Content-Disposition, X-Export-Rows, X-Response-Time")
			header.Set("Access-Control-Max-Age", "600")
		}

		if request.Method == http.MethodOptions && allow != "" {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(writer, request)
	})
}
