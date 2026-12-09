package adapters

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 菲律宾航空货运（Philippine Airlines Cargo，运单号前缀 079）追踪适配器。
//
// track-trace.com/aircargo 把 079 路由到 https://cargo.pal.com.ph，站点追踪页
// 是 jQuery + Kendo，真正的数据来自一个匿名可用的 WCF 接口：
//
//	GET /Services/Shipment/AWBTrackingService.svc/GetAWBTrackingRecord
//	    ?AWBNo=<8 位序号>&BasedOn=0&AccountSNo=0&flag=0
//	    &CarrierCode=<3 位前缀>&AWBTrackingCaptchaCode=
//
// 接口不需要验证码（页面上的 AWBTrackingCaptchaCode 传空串即可），返回的是
// **二次编码的 JSON**（响应体是一段被引号包起来的 JSON 字符串），解两层后得到：
//
//	Table0 订舱/运单明细（每换一次状态一行，Origin/Destination 是订舱城市对）
//	Table1 参考号、Table2 汇总
//	Table3 全程节点（Action / Station / FlightNo / ETD / ETA /
//	       ActualDepTime / ActualArrivalTime / Origin / Destination），每段航班多行
//	Table4 杂项
//
// 分段只能靠 Table3：Table0 的 Origin/Destination 是订舱口径（SEL→YTO），
// 实际航段（ICN→MNL→YYZ）只出现在 Table3 里。落地时间取**最后一段航班**的
// 目的站实际到达（ActualArrivalTime，缺省用 ETA），起飞取第一段的实际起飞。
const (
	PALBase       = "https://cargo.pal.com.ph"
	PALAPIURL     = PALBase + "/Services/Shipment/AWBTrackingService.svc/GetAWBTrackingRecord"
	PALTrackingUI = PALBase + "/HtmlFiles/AWBTracking/AWBTracking.html"
)

// palLayouts PAL 的时间写法：28 Oct 26 20:30 / 28 Oct 2026 / 20-Nov-2026 14:42。
var palLayouts = []string{
	"02 Jan 06 15:04",
	"02 Jan 2006 15:04",
	"15:04 02 Jan 06",
	"15:04 02 Jan 2006",
	"02 Jan 06",
	"02 Jan 2006",
	"02-Jan-2006 15:04",
}

// PAL 节点动作的中文含义（页面原样是 3 字母 IATA 动作码）。
var palActionLabels = map[string]string{
	"BKD": "已订舱",
	"EXE": "已执行订舱",
	"RCS": "已收货",
	"MAN": "已理货",
	"PRE": "已预报",
	"DEP": "已起飞",
	"ARR": "已落地",
	"RCF": "已到港",
	"NFD": "未到港",
	"DLV": "已交付",
	"TDD": "已转运",
	"TFD": "已转运",
}

var (
	palArrivalActions   = map[string]bool{"ARR": true, "RCF": true, "DLV": true, "NFD": true}
	palDepartureActions = map[string]bool{"DEP": true, "TDD": true, "TFD": true}
)

// PALAdapter 纯 HTTP 适配器（单次请求拿到全部轨迹）。
type PALAdapter struct {
	verifiedOnce sync.Once
	verified     *httpClient
	insecureOnce sync.Once
	insecure     *httpClient
}

// NewPALAdapter 构造适配器。
func NewPALAdapter() *PALAdapter { return &PALAdapter{} }

func (a *PALAdapter) client(verify bool) *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":       DefaultUserAgent,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Accept-Language":  "en-US,en;q=0.9",
		"X-Requested-With": "XMLHttpRequest",
		"Referer":          PALTrackingUI,
	}
	if !verify {
		return lazyInsecureClient(&a.insecureOnce, &a.insecure, timeout, headers)
	}
	return lazyClient(&a.verifiedOnce, &a.verified, timeout, headers, false)
}

// palDecode 解开「二次编码」的 JSON：先看整段是不是被引号包起来的字符串。
func palDecode(text string) (map[string]any, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, Errorf("菲律宾航空接口返回空内容")
	}
	if strings.EqualFold(trimmed, "null") {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return nil, Errorf("菲律宾航空接口返回格式异常（外层字符串解码失败）：%v", err)
		}
		trimmed = strings.TrimSpace(inner)
		if trimmed == "" || strings.EqualFold(trimmed, "null") {
			return nil, nil
		}
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, Errorf("菲律宾航空接口返回了非 JSON 内容：%s", truncate(trimmed, 200))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return nil, Errorf("菲律宾航空接口返回解析失败：%v", err)
	}
	return payload, nil
}

// palNormalizeTime 把 28 Oct 26 20:30 这类写法规范成 2026-10-28 20:30。
func palNormalizeTime(value string) string {
	text := timestr.Clean(value)
	if text == "" {
		return ""
	}
	normalized, _ := timestr.Normalize(text, palLayouts, time.Now())
	return strings.TrimSpace(normalized)
}

// palClockTime 依次取第一个「带钟点」的时间（排除 28 Oct 26 这种只有日期的值）。
func palClockTime(values ...string) string {
	for _, value := range values {
		normalized := palNormalizeTime(value)
		if normalized == "" || strings.HasSuffix(normalized, " 00:00") {
			continue
		}
		return normalized
	}
	return ""
}

func palActionLabel(action string) string {
	code := strings.ToUpper(strings.TrimSpace(action))
	if label, ok := palActionLabels[code]; ok {
		return label
	}
	return code
}

// palLeg 一段航班的汇总。
type palLeg struct {
	flightNo    string
	origin      string
	destination string
	pieces      string
	depTime     string
	depKind     string
	arrTime     string
	arrKind     string
	order       int
}

// palEventTime 取一条节点记录上的时间与类型（实际/预计/计划）。
func palEventTime(row map[string]any) (string, string) {
	action := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Action"])))
	switch {
	case palArrivalActions[action]:
		if actual := palClockTime(anyval.AsString(row["ActualArrivalTime"])); actual != "" {
			return actual, "实际"
		}
		if planned := palClockTime(anyval.AsString(row["ETA"])); planned != "" {
			return planned, "预计"
		}
	case palDepartureActions[action]:
		if actual := palClockTime(anyval.AsString(row["ActualDepTime"])); actual != "" {
			return actual, "实际"
		}
		if planned := palClockTime(anyval.AsString(row["ETD"])); planned != "" {
			return planned, "计划"
		}
	default:
		if actual := palClockTime(anyval.AsString(row["ActualDepTime"])); actual != "" {
			return actual, "实际"
		}
		if planned := palClockTime(anyval.AsString(row["ETD"])); planned != "" {
			return planned, "计划"
		}
	}
	return "", ""
}

// palBuildLegs 按 Table3 的节点把运单拆成航段（Table0 是订舱口径，不能用来分段）。
func palBuildLegs(payload map[string]any) []palLeg {
	if payload == nil {
		return nil
	}
	legs := make([]palLeg, 0, 4)
	index := map[string]int{}
	for _, raw := range anyval.RawList(payload["Table3"]) {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		flightNo := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["FlightNo"])))
		origin := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Origin"])))
		destination := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Destination"])))
		if flightNo == "" || origin == "" || destination == "" {
			continue
		}
		key := flightNo + "|" + origin + "|" + destination
		position, exists := index[key]
		if !exists {
			position = len(legs)
			index[key] = position
			legs = append(legs, palLeg{flightNo: flightNo, origin: origin, destination: destination, order: position})
		}
		leg := &legs[position]
		if pieces := strings.TrimSpace(anyval.AsString(row["ActualPieces"])); pieces != "" && leg.pieces == "" {
			leg.pieces = pieces
		}
		if leg.pieces == "" {
			if pieces := strings.TrimSpace(anyval.AsString(row["Pieces"])); pieces != "" {
				leg.pieces = pieces
			}
		}
		action := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Action"])))
		if palArrivalActions[action] {
			if actual := palClockTime(anyval.AsString(row["ActualArrivalTime"])); actual != "" {
				leg.arrTime, leg.arrKind = actual, "实际"
			}
		} else if palDepartureActions[action] {
			if actual := palClockTime(anyval.AsString(row["ActualDepTime"])); actual != "" {
				leg.depTime, leg.depKind = actual, "实际"
			}
		}
	}

	// 没有实际时刻的航段，退回同航段的 ETD/ETA
	for position := range legs {
		leg := &legs[position]
		if leg.depTime != "" && leg.arrTime != "" {
			continue
		}
		for _, raw := range anyval.RawList(payload["Table3"]) {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(anyval.AsString(row["FlightNo"])), leg.flightNo) ||
				!strings.EqualFold(strings.TrimSpace(anyval.AsString(row["Origin"])), leg.origin) ||
				!strings.EqualFold(strings.TrimSpace(anyval.AsString(row["Destination"])), leg.destination) {
				continue
			}
			if leg.depTime == "" {
				if planned := palClockTime(anyval.AsString(row["ETD"])); planned != "" {
					leg.depTime, leg.depKind = planned, "计划"
				}
			}
			if leg.arrTime == "" {
				if planned := palClockTime(anyval.AsString(row["ETA"])); planned != "" {
					leg.arrTime, leg.arrKind = planned, "预计"
				}
			}
		}
	}

	sort.SliceStable(legs, func(i, j int) bool {
		left, right := legs[i].depTime, legs[j].depTime
		if left == "" || right == "" {
			return legs[i].order < legs[j].order
		}
		return left < right
	})
	return legs
}

// palMilestones 全程节点（按时间排序、去重）。
func palMilestones(payload map[string]any) []milestone {
	if payload == nil {
		return nil
	}
	items := make([]milestone, 0, 16)
	seen := map[string]bool{}
	for _, raw := range anyval.RawList(payload["Table3"]) {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		eventTime, _ := palEventTime(row)
		if eventTime == "" {
			continue
		}
		action := strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Action"])))
		item := milestone{
			Time:    eventTime,
			Station: strings.ToUpper(strings.TrimSpace(anyval.AsString(row["Station"]))),
			Flight:  strings.ToUpper(strings.TrimSpace(anyval.AsString(row["FlightNo"]))),
			Event:   palActionLabel(action),
			Desc:    strings.TrimSpace(anyval.AsString(row["Origin"])) + "→" + strings.TrimSpace(anyval.AsString(row["Destination"])),
		}
		key := item.Time + "|" + item.Station + "|" + item.Flight + "|" + item.Event
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Time < items[j].Time })
	return items
}

// palBuildRecords 组装成系统统一的记录（一票一行，多程航班号用 / 连接）。
func palBuildRecords(payload map[string]any) []map[string]any {
	legs := palBuildLegs(payload)
	if len(legs) == 0 {
		return nil
	}
	flights := make([]string, 0, len(legs))
	for _, leg := range legs {
		if leg.flightNo != "" {
			flights = append(flights, leg.flightNo)
		}
	}
	first, last := legs[0], legs[len(legs)-1]

	milestones := palMilestones(payload)
	status := ""
	if len(milestones) > 0 {
		status = milestones[len(milestones)-1].Event
	}

	// 落地口径：最后一段航班的目的站到达；该段没有到达时间时退回它的起飞时间
	arrival, arrivalKind := last.arrTime, last.arrKind
	if arrival == "" {
		arrival, arrivalKind = last.depTime, last.depKind
	}

	pieces := (*int)(nil)
	for _, leg := range []palLeg{last, first} {
		if value, err := strconv.Atoi(strings.TrimSpace(leg.pieces)); err == nil && value > 0 {
			pieces = &value
			break
		}
	}

	record := map[string]any{
		"flight_no":      strings.Join(flights, "/"),
		"origin":         first.origin,
		"destination":    last.destination,
		"departure_time": first.depTime,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
	}
	if len(milestones) > 0 {
		record["milestones"] = milestoneMaps(milestones)
	}
	return []map[string]any{record}
}

// Fetch 查询一个运单。
func (a *PALAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if len(strings.TrimSpace(serial)) != 8 || !isAllDigitsASCII(serial) {
		return nil, Errorf("菲律宾航空提单号格式不合法：%s（应为 079-XXXXXXXX）", awb)
	}
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	apiURL := firstNonEmpty(anyval.AsString(request["api"]), PALAPIURL)
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)

	params := url.Values{
		"AWBNo":                  {serial},
		"BasedOn":                {"0"},
		"AccountSNo":             {"0"},
		"flag":                   {"0"},
		"CarrierCode":            {prefix},
		"AWBTrackingCaptchaCode": {""},
		"_":                      {strconv.FormatInt(time.Now().UnixMilli(), 10)},
	}
	client := a.client(verifyEnabled(request))
	// 站点偶发 DNS/连接抖动（WAF 前置的 Azure 网关），失败重试一次
	var response *response
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		response, err = client.get(ctx, apiURL, params, nil, timeout)
		if err == nil {
			break
		}
		if attempt == 0 {
			sleepWithContext(ctx, time.Second)
		}
	}
	if err != nil {
		return nil, Errorf("请求菲律宾航空接口失败：%v", shortenError(err))
	}
	if response.status >= 400 {
		return nil, Errorf("菲律宾航空接口返回 HTTP %d：%s", response.status, truncate(response.text, 200))
	}

	payload, err := palDecode(response.text)
	if err != nil {
		return nil, err
	}
	records := palBuildRecords(payload)
	if len(records) == 0 {
		return nil, NoDataf("菲律宾航空未查询到运单 %s-%s 的轨迹（可能尚未收运或单号有误）", prefix, serial)
	}

	debug, _ := json.Marshal(payload)
	debugText := string(debug)
	if len(debugText) > 2000 {
		debugText = debugText[:2000]
	}
	source := firstNonEmpty(anyval.AsString(request["source_url"]), PALTrackingUI)
	source += "?AWBNo=" + serial + "&CarrierCode=" + prefix
	return &FetchResult{
		HTML:       "<pre id='pal-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: response.status,
		Records:    records,
	}, nil
}
