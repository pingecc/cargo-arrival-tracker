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

// IAG Cargo（英航/伊比利亚货运，运单号前缀 125）追踪适配器。
//
// 官网首页的「Track shipment」表单会跳转到 https://ui.tracking.iagcargo.com/，
// 真正取数走公开接口：
//
//	GET https://api.tracking.iagcargo.com/tracking/125-12345675
//
// 无需鉴权；AWB 必须带横线。查不到返回 404，格式错返回 400。
// 落地时间取最后一个 ARR 里程碑的 eventTime（实际到达），
// 若只有计划条目则取其 arrivalTime 并标记为「计划」。
const (
	IAGCargoAPIURL  = "https://api.tracking.iagcargo.com/tracking"
	IAGCargoPageURL = "https://ui.tracking.iagcargo.com/"
)

// 时间状态码 -> 落地类型
var iagKindByStatus = map[string]string{"A": "实际", "E": "预计", "S": "计划"}

// 里程碑 -> 中文状态
var iagMilestoneLabels = map[string]string{
	"RCS": "已收货",
	"DEP": "运输中",
	"ARR": "已落地",
	"RCT": "已清关",
	"TFD": "已转运",
	"TRM": "中转中",
	"NFD": "已到货通知",
	"DLV": "已交付",
}

// IAGCargoAdapter 纯 HTTP 适配器：公开 JSON 接口，单次请求。
type IAGCargoAdapter struct {
	clientOnce sync.Once
	http       *httpClient
}

// NewIAGCargoAdapter 构造适配器。
func NewIAGCargoAdapter() *IAGCargoAdapter { return &IAGCargoAdapter{} }

func (a *IAGCargoAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "en-US,en;q=0.9",
		"Origin":          "https://ui.tracking.iagcargo.com",
		"Referer":         IAGCargoPageURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, false)
}

func iagKind(entry map[string]any) string {
	status := strings.ToUpper(strings.TrimSpace(anyval.AsString(entry["status"])))
	return iagKindByStatus[status]
}

// iterIAGEntries 展平 journeyStations 里的所有里程碑条目，保留所属航班与站点。
func iterIAGEntries(payload map[string]any) []map[string]any {
	rows := make([]map[string]any, 0, 16)
	for _, item := range anyval.RawList(payload["journeyStations"]) {
		station, ok := item.(map[string]any)
		if !ok {
			continue
		}
		flight := strings.TrimSpace(anyval.AsString(station["flightNumber"]))
		location := anyval.AsMap(station["location"])
		for _, rawMilestone := range anyval.RawList(station["milestones"]) {
			milestone, ok := rawMilestone.(map[string]any)
			if !ok {
				continue
			}
			code := strings.ToUpper(strings.TrimSpace(anyval.AsString(milestone["milestoneCode"])))
			for _, rawEntry := range anyval.RawList(milestone["entries"]) {
				entry, ok := rawEntry.(map[string]any)
				if !ok {
					continue
				}
				copied := make(map[string]any, len(entry)+3)
				for key, value := range entry {
					copied[key] = value
				}
				copied["milestoneCode"] = code
				copied["stationFlight"] = flight
				copied["stationLocation"] = location
				rows = append(rows, copied)
			}
		}
	}
	return rows
}

func pickIAGEntry(entries []map[string]any, code string, last bool) map[string]any {
	var matched []map[string]any
	for _, entry := range entries {
		if anyval.AsString(entry["milestoneCode"]) == code {
			matched = append(matched, entry)
		}
	}
	if len(matched) == 0 {
		return nil
	}
	if last {
		return matched[len(matched)-1]
	}
	return matched[0]
}

// entryTime 取条目的时间与类型：有 eventTime 用实际，否则用 arrivalTime 并视为计划。
func entryTime(entry map[string]any) (string, string) {
	if entry == nil {
		return "", ""
	}
	if eventTime := strings.TrimSpace(anyval.AsString(entry["eventTime"])); eventTime != "" {
		return eventTime, iagKind(entry)
	}
	if planned := strings.TrimSpace(anyval.AsString(entry["arrivalTime"])); planned != "" {
		kind := iagKind(entry)
		if kind == "" {
			kind = "计划"
		}
		return planned, kind
	}
	return "", ""
}

// buildIAGRecords 把追踪接口返回转成一行记录。
func buildIAGRecords(payload map[string]any, now time.Time) []map[string]any {
	if payload == nil {
		return nil
	}
	airwayBill := anyval.AsMap(payload["awb"])
	if len(airwayBill) == 0 && len(anyval.RawList(payload["journeyStations"])) == 0 {
		return nil
	}

	entries := iterIAGEntries(payload)

	departRaw, _ := entryTime(pickIAGEntry(entries, "DEP", false))
	arrivalRaw, arrivalKind := entryTime(pickIAGEntry(entries, "ARR", true))
	if arrivalRaw == "" {
		// 已交付/已通知等更靠后的节点也说明已落地
		for _, code := range []string{"DLV", "NFD", "RCT"} {
			arrivalRaw, arrivalKind = entryTime(pickIAGEntry(entries, code, true))
			if arrivalRaw != "" {
				break
			}
		}
	}

	flights := make([]string, 0, 4)
	for _, item := range anyval.RawList(payload["journeyStations"]) {
		station, ok := item.(map[string]any)
		if !ok {
			continue
		}
		flight := strings.TrimSpace(anyval.AsString(station["flightNumber"]))
		if flight != "" && !containsString(flights, flight) {
			flights = append(flights, flight)
		}
	}

	// 取「进度最靠后」的里程碑作为当前状态
	statusCode := ""
	for _, code := range []string{"DLV", "NFD", "RCT", "ARR", "TFD", "TRM", "DEP", "RCS"} {
		if pickIAGEntry(entries, code, false) != nil {
			statusCode = code
			break
		}
	}

	kind := ""
	if arrivalRaw != "" {
		kind = arrivalKind
	}
	return []map[string]any{{
		"flight_no":      strings.Join(flights, "/"),
		"origin":         strings.ToUpper(strings.TrimSpace(anyval.AsString(airwayBill["originCode"]))),
		"destination":    strings.ToUpper(strings.TrimSpace(anyval.AsString(airwayBill["destinationCode"]))),
		"departure_time": iagFormat(departRaw, now),
		"arrival_time":   iagFormat(arrivalRaw, now),
		"arrival_kind":   kind,
		"status":         iagStatusLabel(statusCode),
		"pieces":         anyval.IntPtr(airwayBill["totalPackages"]),
		"batch_label":    "",
	}}
}

func iagFormat(value string, now time.Time) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	display, parsed := timestr.Normalize(text, nil, now)
	if parsed == nil {
		return text
	}
	return display
}

func iagStatusLabel(code string) string {
	if label, ok := iagMilestoneLabels[code]; ok {
		return label
	}
	return code
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// Fetch 查询一个运单。
func (a *IAGCargoAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	prefix, serial := splitAWB(awb)
	if serial == "" {
		serial = prefix
		prefix = firstNonEmpty(anyval.AsString(request["code"]), "125")
	}
	number := prefix + "-" + serial
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)

	status, text, payload, err := a.get(ctx, number, timeout)
	if err != nil {
		return nil, err
	}
	switch {
	case status == 404:
		return nil, NoDataf("IAG Cargo 未查询到运单 %s 的追踪信息", number)
	case status == 400:
		return nil, Errorf("IAG Cargo 认为运单号格式有误：%s（%s）", number, text)
	case status != 200 || payload == nil:
		return nil, Errorf("IAG Cargo 接口返回 HTTP %d：%s", status, text)
	}

	records := buildIAGRecords(payload, time.Now())
	if len(records) == 0 {
		return nil, Errorf("IAG Cargo 运单 %s 暂无轨迹数据", number)
	}

	debug, _ := json.Marshal(payload)
	debugText := string(debug)
	if len(debugText) > 4000 {
		debugText = debugText[:4000]
	}
	source := anyval.AsString(request["source_url"])
	if source == "" {
		source = IAGCargoPageURL + "?awb=" + number
	}
	return &FetchResult{
		HTML:       "<pre id='iag-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

func (a *IAGCargoAdapter) get(ctx context.Context, number string, timeout time.Duration) (int, string, map[string]any, error) {
	client := a.client()
	var lastError error
	for attempt := 0; attempt < 2; attempt++ {
		response, err := client.get(ctx, IAGCargoAPIURL+"/"+number, nil, nil, timeout)
		if err != nil {
			lastError = err
			if attempt == 0 {
				sleepWithContext(ctx, time.Second)
				continue
			}
			return 0, "", nil, Errorf("请求 IAG Cargo 接口失败：%v", err)
		}
		if response.status >= 500 {
			return 0, "", nil, Errorf("IAG Cargo 接口返回 HTTP %d", response.status)
		}
		var payload map[string]any
		if response.status == 200 {
			if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
				return 0, "", nil, Errorf("IAG Cargo 接口返回了非 JSON 内容")
			}
		}
		return response.status, truncate(response.text, 300), payload, nil
	}
	return 0, "", nil, Errorf("IAG Cargo 查询失败：%v", lastError)
}
