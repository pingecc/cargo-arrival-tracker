package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
)

// httpClient 带默认请求头与连接复用的轻量封装。
type httpClient struct {
	client  *http.Client
	headers map[string]string
	timeout time.Duration
}

// response 已读取好的响应，便于适配器处理状态码与正文。
type response struct {
	status int
	text   string
	url    string
}

func newPooledClient(timeout time.Duration, headers map[string]string) *httpClient {
	return &httpClient{client: NewClient(0, false), headers: headers, timeout: timeout}
}

func newSessionHTTPClient(timeout time.Duration, headers map[string]string) *httpClient {
	return &httpClient{client: NewSessionClient(0, false), headers: headers, timeout: timeout}
}

// lazyClient 用 sync.Once 延迟创建客户端（保持长连接复用）。
func lazyClient(once *sync.Once, target **httpClient, timeout time.Duration, headers map[string]string, session bool) *httpClient {
	once.Do(func() {
		if session {
			*target = newSessionHTTPClient(timeout, headers)
			return
		}
		*target = newPooledClient(timeout, headers)
	})
	return *target
}

// lazyInsecureClient 延迟创建「跳过证书校验」的客户端。
//
// 只给规则里显式写 verify=false 的站点用（个别货站的证书链不完整，
// 服务器上会报 x509: certificate signed by unknown authority）。
func lazyInsecureClient(once *sync.Once, target **httpClient, timeout time.Duration, headers map[string]string) *httpClient {
	once.Do(func() {
		*target = &httpClient{client: NewClient(0, true), headers: headers, timeout: timeout}
	})
	return *target
}

// verifyEnabled 读规则里的 verify 开关，默认开启校验。
func verifyEnabled(request map[string]any) bool {
	if raw, exists := request["verify"]; exists && raw != nil {
		return anyval.Truthy(raw)
	}
	return true
}

func (c *httpClient) do(
	ctx context.Context,
	method, target string,
	body io.Reader,
	headers map[string]string,
	timeout time.Duration,
) (*response, error) {
	effective := timeout
	if effective <= 0 {
		effective = c.timeout
	}
	if effective > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, effective)
		defer cancel()
	}

	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, Errorf("请求地址无效：%v", err)
	}
	for key, value := range c.headers {
		request.Header.Set(key, value)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}

	raw, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	finalURL := target
	if raw.Request != nil && raw.Request.URL != nil {
		finalURL = raw.Request.URL.String()
	}
	text, err := ReadBody(raw)
	if err != nil {
		return nil, err
	}
	return &response{status: raw.StatusCode, text: text, url: finalURL}, nil
}

func (c *httpClient) get(ctx context.Context, target string, params url.Values, headers map[string]string, timeout time.Duration) (*response, error) {
	target = appendQuery(target, params)
	return c.do(ctx, http.MethodGet, target, nil, headers, timeout)
}

// getRaw GET 并返回原始字节。图片/验证码等二进制响应不能走 ReadBody，
// 否则字符集兜底解码会把字节破坏掉。
func (c *httpClient) getRaw(ctx context.Context, target string, headers map[string]string, timeout time.Duration) ([]byte, error) {
	effective := timeout
	if effective <= 0 {
		effective = c.timeout
	}
	if effective > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, effective)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, Errorf("请求地址无效：%v", err)
	}
	for key, value := range c.headers {
		request.Header.Set(key, value)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	raw, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = raw.Body.Close() }()
	if raw.StatusCode >= 400 {
		return nil, Errorf("HTTP %d", raw.StatusCode)
	}
	return io.ReadAll(raw.Body)
}

func (c *httpClient) postForm(ctx context.Context, target string, form url.Values, headers map[string]string, timeout time.Duration) (*response, error) {
	headers = copyHeaders(headers)
	if _, exists := headers["Content-Type"]; !exists {
		headers["Content-Type"] = "application/x-www-form-urlencoded"
	}
	return c.do(ctx, http.MethodPost, target, strings.NewReader(form.Encode()), headers, timeout)
}

func (c *httpClient) postJSON(ctx context.Context, target string, payload any, headers map[string]string, timeout time.Duration) (*response, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, Errorf("请求体序列化失败：%v", err)
	}
	headers = copyHeaders(headers)
	if _, exists := headers["Content-Type"]; !exists {
		headers["Content-Type"] = "application/json"
	}
	return c.do(ctx, http.MethodPost, target, bytes.NewReader(encoded), headers, timeout)
}

// postRaw 发送调用方自己编码的请求体（如 APEX 的 p_json 表单）。
func (c *httpClient) postRaw(ctx context.Context, target string, body []byte, headers map[string]string, timeout time.Duration) (*response, error) {
	return c.do(ctx, http.MethodPost, target, bytes.NewReader(body), headers, timeout)
}

func appendQuery(target string, params url.Values) string {
	if len(params) == 0 {
		return target
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return target
	}
	query := parsed.Query()
	for key, values := range params {
		for _, value := range values {
			query.Add(key, value)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func copyHeaders(headers map[string]string) map[string]string {
	copied := make(map[string]string, len(headers)+1)
	for key, value := range headers {
		copied[key] = value
	}
	return copied
}

// Values 把规则里的对象转成 url.Values（值按字符串处理）。
func Values(raw map[string]any) url.Values {
	values := url.Values{}
	for key, value := range raw {
		values.Set(key, anyval.AsString(value))
	}
	return values
}

// resolveProxy 解析浏览器/HTTP 客户端应使用的代理地址：
// 规则 request.proxy 优先（按航司单独配置，写进 config/airlines.json 即随项目部署），
// 其次全局环境变量 PROXY_URL（服务器部署时的免改配置覆盖手段），都没有则直连。
func resolveProxy(request map[string]any) string {
	return firstNonEmpty(
		strings.TrimSpace(anyval.AsString(request["proxy"])),
		strings.TrimSpace(config.Get().ProxyURL),
	)
}

// ResolveProxy 导出代理解析（规则级代理配置）。
func ResolveProxy(request map[string]any) string {
	return resolveProxy(request)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// containsAny 判断文本是否包含任意关键词（大小写不敏感）。
func containsAny(text string, words ...string) bool {
	lowered := strings.ToLower(text)
	for _, word := range words {
		if strings.Contains(lowered, strings.ToLower(word)) {
			return true
		}
	}
	return false
}

// InferArrivalKind 适配器没给落地口径时，用航班状态文案兜底推断。
//
// 只推「预计 / 计划」，**绝不推「实际」**：把预计时间标成实际会让工作台判定「已落地」
// 并触发自动停止跟踪，代价比口径空着大得多。认不出来时返回空串（口径未知）。
func InferArrivalKind(status string) string {
	text := strings.ToLower(strings.TrimSpace(status))
	if text == "" {
		return ""
	}
	switch {
	case containsAny(text, "预计", "预计到达", "estimate", "estimated", "expected", "eta"):
		return "预计"
	case containsAny(text, "计划", "schedule", "scheduled", "planned", "plan"):
		return "计划"
	}
	return ""
}

// splitAWB 拆出 (3 位航司代码, 8 位序号)；没有横线时按前 3 位切分。
func splitAWB(awbText string) (string, string) {
	if index := strings.IndexByte(awbText, '-'); index >= 0 {
		return awbText[:index], awbText[index+1:]
	}
	if len(awbText) > 3 {
		return awbText[:3], awbText[3:]
	}
	return awbText, ""
}

// splitOrigin 取 URL 的 scheme 与 host（用于拼 Origin 头）。
func splitOrigin(rawURL string) (string, string, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", "", false
	}
	return parsed.Scheme, parsed.Host, true
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		text := strings.TrimSpace(value)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		result = append(result, text)
	}
	return result
}

func mapStrings(items []map[string]any, transform func(map[string]any) string) []string {
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, transform(item))
	}
	return values
}

func itoaInt(value int) string {
	return strconv.Itoa(value)
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func sleepWithContext(ctx context.Context, duration time.Duration) bool {
	if duration <= 0 {
		return true
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// anyToStrings 把 []any 转成 []string。
func anyToStrings(values []any) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, anyval.AsString(value))
	}
	return result
}
