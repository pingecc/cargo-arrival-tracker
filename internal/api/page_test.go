package api

import (
	"net/http"
	"strings"
	"testing"

	"arrivaltracker/internal/config"
)

// 现在页面只有内置工作台（go:embed），没有可选的前端构建产物目录。
func TestEmbeddedWorkbenchPage(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {})

	status, body, header := env.get(t, "/")
	if status != http.StatusOK {
		t.Fatalf("首页状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), "清关落地工作台") {
		t.Fatalf("首页内容不是内置工作台：%s", body)
	}
	if got := header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("首页 Cache-Control = %q，期望 no-cache", got)
	}

	// 页面是只读的：非 GET/HEAD 一律 405（交给内嵌处理器判断）
	response, err := http.Post(env.http.URL+"/", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("POST / 失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST / 状态码 = %d，期望 405", response.StatusCode)
	}
}

func TestUnknownAPIPathsReturnJSON(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {})
	status, body, header := env.get(t, "/api/nope")
	if status != http.StatusNotFound {
		t.Fatalf("未知接口状态码 = %d", status)
	}
	if !strings.Contains(header.Get("Content-Type"), "application/json") ||
		!strings.Contains(string(body), "detail") {
		t.Fatalf("未知接口应返回 JSON：%q %s", header.Get("Content-Type"), body)
	}
}

func TestRemovedClassicPageReturns404(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {})
	for _, path := range []string{"/classic", "/classic/", "/classic/history"} {
		status, body, _ := env.get(t, path)
		if status != http.StatusNotFound {
			t.Fatalf("%s 状态码 = %d，期望 404", path, status)
		}
		if !strings.Contains(string(body), "旧版查询页已移除") {
			t.Fatalf("%s 提示不明确：%s", path, body)
		}
	}
}

func TestCORSAllowAll(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.CorsOrigins = []string{"*"}
	})

	request, err := http.NewRequest(http.MethodPost, env.http.URL+"/api/query",
		strings.NewReader(`{"awb":"888-12345678"}`))
	if err != nil {
		t.Fatalf("构造请求失败：%v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://localhost:5173")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Allow-Origin = %q", got)
	}
	// 导出接口把条数与文件名放响应头里，跨域前端（插件）需要能读到这两个头。
	if got := response.Header.Get("Access-Control-Expose-Headers"); !strings.Contains(got, "X-Export-Rows") ||
		!strings.Contains(got, "Content-Disposition") {
		t.Fatalf("Expose-Headers = %q", got)
	}

	preflight, err := http.NewRequest(http.MethodOptions, env.http.URL+"/api/query", nil)
	if err != nil {
		t.Fatalf("构造预检失败：%v", err)
	}
	preflight.Header.Set("Origin", "http://localhost:5173")
	preflight.Header.Set("Access-Control-Request-Method", "POST")
	preflightResponse, err := http.DefaultClient.Do(preflight)
	if err != nil {
		t.Fatalf("预检失败：%v", err)
	}
	defer func() { _ = preflightResponse.Body.Close() }()
	if preflightResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("预检状态码 = %d，期望 204", preflightResponse.StatusCode)
	}
	if !strings.Contains(preflightResponse.Header.Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("预检缺少 Allow-Methods：%v", preflightResponse.Header)
	}
}

func TestCORSWhitelist(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.CorsOrigins = []string{"https://tracker.example.com"}
	})

	allowed, _ := http.NewRequest(http.MethodGet, env.http.URL+"/api/health", nil)
	allowed.Header.Set("Origin", "https://tracker.example.com")
	response, err := http.DefaultClient.Do(allowed)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "https://tracker.example.com" {
		t.Fatalf("白名单来源未放行：%q", got)
	}

	denied, _ := http.NewRequest(http.MethodGet, env.http.URL+"/api/health", nil)
	denied.Header.Set("Origin", "https://evil.example.com")
	deniedResponse, err := http.DefaultClient.Do(denied)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	defer func() { _ = deniedResponse.Body.Close() }()
	if got := deniedResponse.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("非白名单来源不应放行：%q", got)
	}
}
