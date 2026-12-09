package adapters

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// YunFreight（云途物流，运单号前缀 369）追踪适配器。
//
// 站点 https://track.yunfreight.com/ 是 Vue SPA，数据接口在 services.yunfreight.com：
//
//	POST https://services.yunfreight.com/api/Track/Get
//	Body: ["36912345675"]
//
// 返回是数组，每项对应一个运单。落地时间优先取轨迹里的实际到达事件，
// 没有则用航班的 ExpectArrivalTime（预计落地）；两者都没有时留空。
const (
	YunFreightTrackURL = "https://services.yunfreight.com/api/Track/Get"
	YunFreightPageURL  = "https://track.yunfreight.com/"
)

// 表示「已到达目的地」的轨迹代码 / 文案
var (
	yunFreightArrivalCodes = map[string]bool{
		"ARR": true, "ARRIVED": true, "RCF": true,
		"DLV": true, "DELIVERED": true, "POD": true,
	}
	yunFreightArrivalWords = []string{"到达", "抵达", "落地", "arriv", "deliver", "landed"}
)

// YunFreightAdapter 纯 HTTP 适配器：一次请求即可返回追踪结果。
type YunFreightAdapter struct {
	clientOnce sync.Once
	http       *httpClient
}

// NewYunFreightAdapter 构造适配器。
func NewYunFreightAdapter() *YunFreightAdapter { return &YunFreightAdapter{} }

func (a *YunFreightAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
		"Content-Type":    "application/json",
		"Origin":          "https://track.yunfreight.com",
		"Referer":         YunFreightPageURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, false)
}

func yunFreightFormat(value any, now time.Time) string {
	text := strings.TrimSpace(anyval.AsString(value))
	if text == "" {
		return ""
	}
	display, parsed := timestr.Normalize(text, nil, now)
	if parsed == nil {
		return text
	}
	return display
}

func isYunFreightArrivalEvent(event map[string]any) bool {
	code := strings.ToUpper(strings.TrimSpace(anyval.AsString(event["TrackCode"])))
	if yunFreightArrivalCodes[code] {
		return true
	}
	content := strings.ToLower(anyval.AsString(event["ProcessContent"]))
	for _, word := range yunFreightArrivalWords {
		if strings.Contains(content, word) {
			return true
		}
	}
	return false
}

// buildYunFreightRecords 把一条接口结果转成一行记录。
func buildYunFreightRecords(item map[string]any, now time.Time) []map[string]any {
	if strings.TrimSpace(anyval.AsString(item["Status"])) == "0" {
		return nil
	}

	flight := anyval.AsMap(item["FlightDetail"])
	rawEvents := anyval.RawList(item["TrackDetails"])
	events := make([]map[string]any, 0, len(rawEvents))
	for _, raw := range rawEvents {
		if event, ok := raw.(map[string]any); ok {
			events = append(events, event)
		}
	}
	latest := anyval.AsMap(item["LatestEvent"])

	// 实际到达：优先取轨迹里明确表示到达的事件（取最晚的一条）
	actualTime := ""
	for _, event := range events {
		if !isYunFreightArrivalEvent(event) {
			continue
		}
		moment := strings.TrimSpace(anyval.AsString(event["ProcessTime"]))
		if moment == "" {
			continue
		}
		if actualTime == "" {
			actualTime = moment
			continue
		}
		_, current := timestr.Normalize(actualTime, nil, now)
		_, candidate := timestr.Normalize(moment, nil, now)
		if candidate != nil && (current == nil || candidate.After(*current)) {
			actualTime = moment
		}
	}

	expected := strings.TrimSpace(anyval.AsString(flight["ExpectArrivalTime"]))
	arrival := ""
	kind := ""
	switch {
	case actualTime != "":
		arrival, kind = yunFreightFormat(actualTime, now), "实际"
	case expected != "":
		arrival, kind = yunFreightFormat(expected, now), "预计"
	}

	departure := yunFreightFormat(flight["ExpectDepartTime"], now)
	if departure == "" {
		for _, event := range events {
			code := strings.ToUpper(strings.TrimSpace(anyval.AsString(event["TrackCode"])))
			switch code {
			case "DEP", "DEPARTED", "ATD":
				if anyval.AsString(event["ProcessTime"]) != "" {
					departure = yunFreightFormat(event["ProcessTime"], now)
				}
			}
			if departure != "" {
				break
			}
		}
	}

	flightNo := strings.TrimSpace(anyval.AsString(flight["FlightNo"]))
	if flightNo == "" {
		for _, event := range events {
			if value := anyval.AsString(event["FlightNo"]); value != "" {
				flightNo = strings.TrimSpace(value)
				break
			}
		}
	}

	pieces := anyval.IntPtr(flight["Piece"])
	if pieces == nil {
		for _, event := range events {
			if value := anyval.IntPtr(event["Piece"]); value != nil && *value != 0 {
				pieces = value
				break
			}
		}
	}

	status := strings.TrimSpace(anyval.AsString(latest["TrackCode"]))
	if status == "" {
		status = strings.TrimSpace(anyval.AsString(latest["ProcessContent"]))
	}
	if status == "" && len(events) > 0 {
		last := events[len(events)-1]
		status = firstNonEmpty(anyval.AsString(last["TrackCode"]), anyval.AsString(last["ProcessContent"]))
	}

	return []map[string]any{{
		"flight_no":      flightNo,
		"origin":         strings.ToUpper(strings.TrimSpace(anyval.AsString(flight["OriginAirport"]))),
		"destination":    strings.ToUpper(strings.TrimSpace(anyval.AsString(flight["DestAirport"]))),
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   kind,
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
	}}
}

// Fetch 查询一个运单。
func (a *YunFreightAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	prefix, serial := splitAWB(awb)
	number := prefix + serial
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)

	client := a.client()
	response, err := client.postJSON(ctx, YunFreightTrackURL, []string{number}, nil, timeout)
	if err != nil {
		return nil, Errorf("请求 YunFreight 接口失败：%v", err)
	}
	if response.status >= 400 {
		detail := ""
		var payload map[string]any
		if json.Unmarshal([]byte(response.text), &payload) == nil {
			detail = anyval.AsString(payload["Display"])
		}
		if detail == "" {
			detail = truncate(response.text, 200)
		}
		return nil, Errorf("YunFreight 接口返回 HTTP %d：%s", response.status, detail)
	}

	var payload []any
	if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
		return nil, Errorf("YunFreight 接口返回了非 JSON 内容")
	}

	var item map[string]any
	for _, raw := range payload {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.ReplaceAll(anyval.AsString(row["AirwayBillNumber"]), "-", "") == number {
			item = row
			break
		}
	}
	if item == nil && len(payload) > 0 {
		if row, ok := payload[0].(map[string]any); ok {
			item = row
		}
	}
	if item == nil {
		return nil, NoDataf("YunFreight 未查询到运单 %s 的追踪信息", number)
	}

	records := buildYunFreightRecords(item, time.Now())
	if len(records) == 0 {
		return nil, NoDataf("YunFreight 未查询到运单 %s 的追踪信息", number)
	}

	debug, _ := json.Marshal(item)
	debugText := string(debug)
	if len(debugText) > 2000 {
		debugText = debugText[:2000]
	}
	source := firstNonEmpty(anyval.AsString(request["source_url"]), YunFreightPageURL)
	return &FetchResult{
		HTML:       "<pre id='yf-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}
