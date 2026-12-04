package webui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(t *testing.T, handler http.Handler, method, target string) (*http.Response, []byte) {
	t.Helper()
	request := httptest.NewRequest(method, target, nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	response := recorder.Result()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取响应失败：%v", err)
	}
	_ = response.Body.Close()
	return response, body
}

func TestIndexIsEmbeddedWorkbench(t *testing.T) {
	handler := Handler()
	response, body := get(t, handler, http.MethodGet, "/")

	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d：%s", response.StatusCode, body)
	}
	text := string(body)
	for _, want := range []string{"清关落地工作台", `src="/assets/app.js"`, `href="/assets/app.css"`, "sidebar"} {
		if !strings.Contains(text, want) {
			t.Errorf("首页缺少 %q", want)
		}
	}
	if got := response.Header.Get("Content-Type"); !strings.Contains(got, "text/html") {
		t.Errorf("Content-Type = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q，期望 no-cache", got)
	}
	if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("缺少 nosniff：%q", got)
	}
	if got := response.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
		t.Errorf("缺少 CSP：%q", got)
	}
	if got := response.Header.Get("Content-Length"); got == "" || got == "0" {
		t.Errorf("Content-Length = %q", got)
	}
}

func TestAssets(t *testing.T) {
	handler := Handler()
	cases := []struct {
		target      string
		contentType string
		want        string
	}{
		{"/assets/app.js", "text/javascript", "boot()"},
		{"/assets/core.js", "text/javascript", "export const api"},
		{"/assets/format.js", "text/javascript", "parseAWBs"},
		{"/assets/app.css", "text/css", "--sidebar"},
	}
	for _, testCase := range cases {
		response, body := get(t, handler, http.MethodGet, testCase.target)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s 状态码 = %d", testCase.target, response.StatusCode)
		}
		if got := response.Header.Get("Content-Type"); !strings.Contains(got, testCase.contentType) {
			t.Errorf("%s Content-Type = %q", testCase.target, got)
		}
		if got := response.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s Cache-Control = %q", testCase.target, got)
		}
		if !strings.Contains(string(body), testCase.want) {
			t.Errorf("%s 内容缺少 %q", testCase.target, testCase.want)
		}
	}
}

func TestMissingAssetIs404NotIndex(t *testing.T) {
	handler := Handler()
	for _, target := range []string{"/assets/missing.js", "/assets/", "/assets/nested/app.js", "/nope.css"} {
		response, body := get(t, handler, http.MethodGet, target)
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("%s 状态码 = %d，期望 404", target, response.StatusCode)
		}
		if strings.Contains(string(body), `id="shell"`) {
			t.Errorf("%s 不应回退成首页", target)
		}
		if !strings.Contains(response.Header.Get("Content-Type"), "application/json") {
			t.Errorf("%s 应返回 JSON 错误", target)
		}
	}
}

func TestSPAFallback(t *testing.T) {
	handler := Handler()
	for _, target := range []string{"/dashboard", "/query", "/some/deep/path", "/index.html"} {
		response, body := get(t, handler, http.MethodGet, target)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s 状态码 = %d", target, response.StatusCode)
		}
		if !strings.Contains(string(body), "清关落地工作台") {
			t.Errorf("%s 没有回退到 index.html", target)
		}
	}
}

func TestUnknownAPIIsJSON(t *testing.T) {
	handler := Handler()
	response, body := get(t, handler, http.MethodGet, "/api/not-exist")
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("状态码 = %d", response.StatusCode)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "application/json") {
		t.Errorf("Content-Type = %q", response.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(body), "detail") {
		t.Errorf("body = %s", body)
	}
}

func TestHeadAndMethodNotAllowed(t *testing.T) {
	handler := Handler()
	response, body := get(t, handler, http.MethodHead, "/")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("HEAD 状态码 = %d", response.StatusCode)
	}
	if len(body) != 0 {
		t.Fatalf("HEAD 不应返回响应体，实际 %d 字节", len(body))
	}
	if response.Header.Get("Content-Length") == "" {
		t.Error("HEAD 应带 Content-Length")
	}

	response, _ = get(t, handler, http.MethodPost, "/")
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST 状态码 = %d，期望 405", response.StatusCode)
	}
	if got := response.Header.Get("Allow"); got != "GET, HEAD" {
		t.Errorf("Allow = %q", got)
	}
}

func TestRejectsTraversal(t *testing.T) {
	handler := Handler()
	response, body := get(t, handler, http.MethodGet, "/%2e%2e/embed.go")
	if strings.Contains(string(body), "package webui") {
		t.Fatalf("目录穿越读到了源码：%d", response.StatusCode)
	}
}
