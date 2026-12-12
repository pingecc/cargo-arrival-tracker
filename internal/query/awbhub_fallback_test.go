package query

import (
	"context"
	"strings"
	"testing"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

type fakeAdapter struct {
	result *adapters.FetchResult
	err    error
	calls  int
}

func (f *fakeAdapter) Fetch(_ context.Context, _ *rules.Rule, _ string) (*adapters.FetchResult, error) {
	f.calls++
	return f.result, f.err
}

func newFallbackQueryer(primary, fallback adapters.Adapter, enabled bool) *Queryer {
	registry := adapters.NewRegistryWith(map[string]adapters.Adapter{
		"fail":   primary,
		"awbhub": fallback,
	})
	rulesRegistry := rules.NewRegistry([]*rules.Rule{{
		Code:    "235",
		Name:    "土耳其航空货运",
		Adapter: "fail",
		Enabled: true,
	}}, nil)
	settings := &config.Settings{FetchTimeout: 5, AWBHubFallback: enabled}
	return New(rulesRegistry, registry, settings)
}

func TestQueryFallsBackToAWBHub(t *testing.T) {
	failing := &fakeAdapter{err: adapters.Errorf("PerimeterX 403")}
	hub := &fakeAdapter{result: &adapters.FetchResult{
		URL: "https://awbhub.com/zh-cn/track/235-99368544",
		Records: []map[string]any{{
			"flight_no":      "TK6577/TK0287",
			"origin":         "CAN",
			"destination":    "YYZ",
			"departure_time": "2026-11-13 15:01",
			"arrival_time":   "2026-11-14 20:46",
			"arrival_kind":   "实际",
			"status":         "已交付",
			"pieces":         6,
		}},
	}}

	results := newFallbackQueryer(failing, hub, true).Query(context.Background(), "235-99368544")
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("兜底应成功：%+v", results)
	}
	if results[0].FlightNo == nil || deref(results[0].FlightNo) != "TK6577/TK0287" {
		t.Fatalf("航班号 = %v", results[0].FlightNo)
	}
	if results[0].SourceURL == nil || *results[0].SourceURL != "https://awbhub.com/zh-cn/track/235-99368544" {
		t.Fatalf("来源地址 = %v", results[0].SourceURL)
	}
	if results[0].AirlineName != "土耳其航空货运" {
		t.Fatalf("航司名 = %q", results[0].AirlineName)
	}
	if hub.calls != 1 || failing.calls != 1 {
		t.Fatalf("调用次数 primary=%d fallback=%d", failing.calls, hub.calls)
	}
}

func TestQueryKeepsPrimaryWhenItWorks(t *testing.T) {
	ok := &fakeAdapter{result: &adapters.FetchResult{
		URL:     "https://example.com",
		Records: []map[string]any{{"flight_no": "TK1", "origin": "CAN", "destination": "IST"}},
	}}
	hub := &fakeAdapter{result: &adapters.FetchResult{
		Records: []map[string]any{{"flight_no": "HUB"}},
	}}
	// primary 成功时不应再调兜底
	results := newFallbackQueryer(ok, hub, true).Query(context.Background(), "235-99368544")
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("主查询应成功：%+v", results)
	}
	if hub.calls != 0 {
		t.Fatalf("主查询成功时不应兜底，fallback 调用 %d 次", hub.calls)
	}
}

func TestQueryFallbackCanBeDisabled(t *testing.T) {
	failing := &fakeAdapter{err: adapters.Errorf("boom")}
	hub := &fakeAdapter{result: &adapters.FetchResult{
		Records: []map[string]any{{"flight_no": "HUB"}},
	}}
	results := newFallbackQueryer(failing, hub, false).Query(context.Background(), "235-99368544")
	if results[0].OK {
		t.Fatalf("关闭兜底后不应成功：%+v", results)
	}
	if hub.calls != 0 {
		t.Fatalf("关闭兜底后不应调用 AWBHub，实际 %d 次", hub.calls)
	}
}

func TestQueryFallsBackWhenPrimaryHasNoTimes(t *testing.T) {
	// 加航这种：适配器“成功”但只有状态和货量，没有航班号/落地时间，也要继续兜底
	degraded := &fakeAdapter{result: &adapters.FetchResult{
		URL: "https://www.aircanada.com/cargo/tracking",
		Records: []map[string]any{{
			"flight_no": "", "origin": "HKG", "destination": "YYZ", "pieces": 74,
			"status": "已到达 YYZ 并放行 74 件（站方接口暂无时间数据）",
		}},
	}}
	hub := &fakeAdapter{result: &adapters.FetchResult{
		URL: "https://awbhub.com/zh-cn/track/014-24865153",
		Records: []map[string]any{{
			"flight_no": "AC008/AC122", "origin": "HKG", "destination": "YYZ",
			"departure_time": "2026-11-20 11:04", "pieces": 14, "batch_label": "1/2",
			"status": "已交付",
		}},
	}}

	results := newFallbackQueryer(degraded, hub, true).Query(context.Background(), "014-24865153")
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("降级结果应触发兜底：%+v", results)
	}
	if results[0].FlightNo == nil || deref(results[0].FlightNo) != "AC008/AC122" {
		t.Fatalf("应采用 AWBHub 结果，航班号 = %v", results[0].FlightNo)
	}
	if hub.calls != 1 {
		t.Fatalf("AWBHub 调用 %d 次", hub.calls)
	}
}

func TestAWBHubFallbackIgnoresExpiredParentContext(t *testing.T) {
	// 主适配器把父 context 拖到期后，兜底仍然要能跑（否则等于没兜底）
	failing := &fakeAdapter{err: adapters.Errorf("打开追踪页失败：context deadline exceeded")}
	hub := &fakeAdapter{result: &adapters.FetchResult{
		URL:     "https://awbhub.com/zh-cn/track/235-99368544",
		Records: []map[string]any{{"flight_no": "TK6577/TK0287", "origin": "CAN", "destination": "YYZ"}},
	}}
	queryer := newFallbackQueryer(failing, hub, true)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟已经取消/超时的父 context

	results := queryer.Query(ctx, "235-99368544")
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("父 context 已取消时兜底仍应成功：%+v", results)
	}
	if results[0].FlightNo == nil || deref(results[0].FlightNo) != "TK6577/TK0287" {
		t.Fatalf("航班号 = %v", results[0].FlightNo)
	}
}

func TestAWBHubFallbackReasonAppended(t *testing.T) {
	failing := &fakeAdapter{err: adapters.Errorf("土耳其航空拦截")}
	hub := &fakeAdapter{err: context.DeadlineExceeded}
	results := newFallbackQueryer(failing, hub, true).Query(context.Background(), "235-99369001")
	if results[0].OK {
		t.Fatalf("两边都失败时不应成功：%+v", results)
	}
	message := deref(results[0].Error)
	if !strings.Contains(message, "AWBHub 兜底失败：超时") {
		t.Fatalf("错误里应说明兜底超时：%q", message)
	}
}

// 航司站点明确「没有这票」时，结果要打上 no_data 标记：工作台据此显示「暂无数据」，
// 而不是让单证员以为查询失败去排查系统。
func TestQueryMarksNoDataWhenAirlineHasNothing(t *testing.T) {
	primary := &fakeAdapter{err: adapters.NoDataf("土耳其航空未查询到运单 %s 的轨迹（可能尚未收运或单号有误）", "235-99369001")}
	hub := &fakeAdapter{err: adapters.NoDataf("AWBHub 没有 %s 的追踪数据", "235-99369001")}

	results := newFallbackQueryer(primary, hub, true).Query(context.Background(), "235-99369001")
	if len(results) != 1 || results[0].OK {
		t.Fatalf("两边都没有数据时不应成功：%+v", results)
	}
	if !results[0].NoData {
		t.Fatalf("应标记为暂无数据（NoData），实际 %+v", results[0])
	}
	message := deref(results[0].Error)
	if !strings.Contains(message, "未查询到运单") {
		t.Fatalf("保留航司原始文案：%q", message)
	}
	if !strings.Contains(message, "AWBHub 也没有该运单的数据") {
		t.Fatalf("应说明 AWBHub 也没有数据：%q", message)
	}
}

// 主查询是真的失败（验证码/超时），只是兜底站点碰巧没数据：不能标成「暂无数据」，
// 否则会把系统故障伪装成「航司还没收运」。
func TestQueryKeepsErrorWhenPrimaryReallyFailed(t *testing.T) {
	primary := &fakeAdapter{err: adapters.Errorf("验证码连续 8 次未通过")}
	hub := &fakeAdapter{err: adapters.NoDataf("AWBHub 没有 %s 的追踪数据", "235-99369001")}

	results := newFallbackQueryer(primary, hub, true).Query(context.Background(), "235-99369001")
	if results[0].OK || results[0].NoData {
		t.Fatalf("主查询失败不应标成暂无数据：%+v", results[0])
	}
}

func TestQueryUnknownPrefixUsesAWBHub(t *testing.T) {
	hub := &fakeAdapter{result: &adapters.FetchResult{
		URL:     "https://awbhub.com/zh-cn/track/999-12345678",
		Records: []map[string]any{{"flight_no": "XX1", "origin": "PVG", "destination": "LAX"}},
	}}
	registry := adapters.NewRegistryWith(map[string]adapters.Adapter{"awbhub": hub})
	settings := &config.Settings{FetchTimeout: 5, AWBHubFallback: true}
	queryer := New(rules.NewRegistry(nil, nil), registry, settings)

	results := queryer.Query(context.Background(), "999-12345678")
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("未配置规则时也应能用 AWBHub：%+v", results)
	}
	if hub.calls != 1 {
		t.Fatalf("AWBHub 调用 %d 次", hub.calls)
	}
}
