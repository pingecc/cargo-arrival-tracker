package adapters

import (
	"context"
	"strings"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/demo"
	"arrivaltracker/internal/rules"
)

// DemoAdapter 演示适配器：进程内直接渲染演示站点，再走真实解析链路。
type DemoAdapter struct{}

// Fetch 抓取演示页面。
func (a *DemoAdapter) Fetch(_ context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	url := strings.TrimSpace(anyval.AsString(request["url"]))
	if url == "" {
		return nil, Errorf("演示规则缺少 request.url")
	}

	status, pageHTML := demo.RenderPage(rule.Code, awb, rule.Name)
	if status >= 400 {
		return nil, Errorf("演示站点返回 HTTP %d（模拟上游故障）", status)
	}

	source := url
	if strings.TrimSpace(rule.SourceURL) != "" {
		source = Render(rule.SourceURL, rule, awb)
	}
	return &FetchResult{HTML: pageHTML, URL: source, StatusCode: status}, nil
}
