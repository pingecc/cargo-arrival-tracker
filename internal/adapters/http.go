package adapters

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

// HTTPAdapter 通用 HTTP 适配器：适用于返回静态 HTML 的航司/货站追踪页。
type HTTPAdapter struct{}

// Fetch 按规则发起一次 HTTP 请求并返回页面。
func (a *HTTPAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	url := strings.TrimSpace(anyval.AsString(request["url"]))
	if url == "" {
		return nil, Errorf("规则缺少 request.url")
	}

	timeout := TimeoutFrom(request, config.Get().FetchTimeout)
	verify := true
	if raw, exists := request["verify"]; exists && raw != nil {
		verify = anyval.Truthy(raw)
	}
	client := NewClient(timeout, !verify)

	spec := RequestSpec{
		Method:  anyval.StringValue(request["method"], "GET"),
		URL:     url,
		Headers: MergeHeaders(DefaultHeaders(), HeaderMap(request["headers"])),
		Timeout: timeout,
	}
	if params := anyval.AsMap(request["params"]); len(params) > 0 {
		spec.Params = params
	}
	if form := anyval.AsMap(request["data"]); len(form) > 0 {
		spec.Form = form
	}
	if body, exists := request["json"]; exists && body != nil {
		spec.JSON = body
	}

	response, err := Do(ctx, client, spec)
	if err != nil {
		if isTimeoutError(err) {
			return nil, Errorf("请求超时（%s 秒）", trimFloat(timeout.Seconds()))
		}
		return nil, Errorf("请求失败：%v", err)
	}
	finalURL := url
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL.String()
	}
	if response.StatusCode >= 400 {
		_ = response.Body.Close()
		return nil, Errorf("航司网站返回 HTTP %d", response.StatusCode)
	}

	text, err := ReadBody(response)
	if err != nil {
		return nil, Errorf("%v", err)
	}
	if strings.TrimSpace(text) == "" {
		return nil, Errorf("航司网站返回了空页面")
	}
	return &FetchResult{HTML: text, URL: finalURL, StatusCode: response.StatusCode}, nil
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		return true
	}
	return false
}

// trimFloat 按 Python "%g" 的习惯输出秒数（25、12.5）。
func trimFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}
