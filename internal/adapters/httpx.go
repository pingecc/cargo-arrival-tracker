package adapters

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"arrivaltracker/internal/anyval"
)

// DefaultUserAgent 与 Python 版一致的浏览器 UA，降低被风控概率。
const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/124.0 Safari/537.36"

// DefaultHeaders 通用请求头。
func DefaultHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
}

// NewClient 构造带连接复用的 HTTP 客户端。
func NewClient(timeout time.Duration, insecure bool) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: newTransport(insecure),
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// NewSessionClient 构造带 Cookie 罐的客户端（需要保持会话的站点使用）。
func NewSessionClient(timeout time.Duration, insecure bool) *http.Client {
	client := NewClient(timeout, insecure)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return client
	}
	client.Jar = jar
	return client
}

func newTransport(insecure bool) *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true, // 个别站点（如埃塞俄比亚货站）只接受 h2，HTTP/1.1 直接 EOF
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		MaxConnsPerHost:       4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: insecure}, // #nosec G402 兼容规则里 verify=false
	}
}

// RequestSpec 描述一次出站请求（对应规则 request 字段的通用形态）。
type RequestSpec struct {
	Method   string
	URL      string
	Headers  map[string]string
	Params   map[string]any
	Form     map[string]any
	JSON     any
	Timeout  time.Duration
	Insecure bool
}

// Do 执行请求并返回原始响应；调用方负责关闭 Body。
func Do(ctx context.Context, client *http.Client, spec RequestSpec) (*http.Response, error) {
	target := spec.URL
	if len(spec.Params) > 0 {
		target = withQuery(target, spec.Params)
	}

	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = http.MethodGet
	}

	var body io.Reader
	contentType := ""
	switch {
	case spec.JSON != nil:
		encoded, err := json.Marshal(spec.JSON)
		if err != nil {
			return nil, Errorf("请求体序列化失败：%v", err)
		}
		body = bytes.NewReader(encoded)
		contentType = "application/json"
	case len(spec.Form) > 0:
		form := url.Values{}
		for key, value := range spec.Form {
			form.Set(key, anyval.AsString(value))
		}
		body = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	}

	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, Errorf("请求地址无效：%v", err)
	}
	for key, value := range spec.Headers {
		request.Header.Set(key, value)
	}
	if contentType != "" && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", contentType)
	}
	return client.Do(request)
}

func withQuery(target string, params map[string]any) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return target
	}
	query := parsed.Query()
	for key, value := range params {
		query.Set(key, anyval.AsString(value))
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// ReadBody 读取响应正文；响应头没带 charset 时按 UTF-8 → GB18030 兜底解码。
func ReadBody(response *http.Response) (string, error) {
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("读取响应失败：%w", err)
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if strings.Contains(contentType, "charset") {
		normalized := strings.ToLower(contentType)
		if strings.Contains(normalized, "gbk") || strings.Contains(normalized, "gb2312") ||
			strings.Contains(normalized, "gb18030") {
			decoded, decodeErr := decodeGB18030(raw)
			if decodeErr == nil {
				return decoded, nil
			}
		}
		return string(raw), nil
	}
	if isValidUTF8(raw) {
		return string(raw), nil
	}
	decoded, decodeErr := decodeGB18030(raw)
	if decodeErr == nil {
		return decoded, nil
	}
	return string(raw), nil
}

func decodeGB18030(raw []byte) (string, error) {
	reader := transform.NewReader(bytes.NewReader(raw), simplifiedchinese.GB18030.NewDecoder())
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	return string(decoded), nil
}

func isValidUTF8(raw []byte) bool {
	return utf8.Valid(raw)
}

// TimeoutFrom 读取规则里的超时（秒），缺省用配置值。
func TimeoutFrom(request map[string]any, fallback float64) time.Duration {
	seconds := fallback
	if value, ok := anyval.Float(request["timeout"]); ok && value > 0 {
		seconds = value
	}
	return time.Duration(seconds * float64(time.Second))
}

// HeaderMap 把规则里的 headers 对象转成 map[string]string。
func HeaderMap(value any) map[string]string {
	headers := map[string]string{}
	for key, item := range anyval.AsMap(value) {
		headers[key] = anyval.AsString(item)
	}
	return headers
}

// MergeHeaders 合并默认头与规则头（规则优先）。
func MergeHeaders(base map[string]string, override map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(override))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range override {
		merged[key] = value
	}
	return merged
}
