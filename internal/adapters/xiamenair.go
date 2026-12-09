package adapters

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // 内嵌时区库，Windows 上也能用 IANA 时区名

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

// XiamenAir（厦门航空货运，运单号前缀 731）追踪适配器。
//
// 站点 https://cargo.xiamenair.com/Cargo/DF/QuerySearch.html 是服务端页面 +
// jQuery 的组合，查询走接口：
//
//	GET /SearchGoodsTrack/GetCargoBkCY?Ids=<11 位运单号>&depCity=XMN&arrCity=YVR
//
// 城市对是服务端强校验的：不传、只传一个或传错，一律返回 total=0。
// 城市对写在 config/airlines.json 的 request.dep_city / arr_city 里。
//
// 接口返回的 dt 是北京时间，落地时间会按 request.arrival_tz 换算成
// 目的站当地时间后再输出（UTC-8 这类固定偏移或 IANA 时区名）。
const (
	XiamenAirBase         = "https://cargo.xiamenair.com"
	XiamenAirAPIURL       = XiamenAirBase + "/SearchGoodsTrack/GetCargoBkCY"
	XiamenAirDynamicsURL  = XiamenAirBase + "/SearchGoodsTrack/SearchDynamics"
	XiamenAirPageURL      = XiamenAirBase + "/Cargo/DF/QuerySearch.html"
	XiamenAirSiteTimezone = "Asia/Shanghai"
	// 业务约定：温哥华按冬令时（UTC-8）固定换算；需要夏令时改配置为
	// UTC-7 或 America/Vancouver（由 tz 数据库自动判断）
	XiamenAirDefaultArrivalTZ = "UTC-8"
)

var (
	xiamenAirArrivalWords  = []string{"arriv", "到达", "落地"}
	xiamenAirNodeLabels    = map[string]string{"到达": "已落地", " departure": "运输中"}
	xiamenAirFlightPattern = regexp.MustCompile(`(?i)配载航班[:：]\s*([A-Z]{2}\d{2,4})`)
	xiamenAirDatePattern   = regexp.MustCompile(`航班日期[:：]\s*(\d{4}-\d{1,2}-\d{1,2})`)
	xiamenAirPiecesPattern = regexp.MustCompile(`(\d+)\s*件`)
	xiamenAirOffsetPattern = regexp.MustCompile(`(?i)^UTC([+-])(\d{1,2})(?::(\d{2}))?$`)
)

// XiamenAirAdapter 纯 HTTP 适配器，单次请求即可返回结果。
type XiamenAirAdapter struct {
	clientOnce sync.Once
	http       *httpClient
}

// NewXiamenAirAdapter 构造适配器。
func NewXiamenAirAdapter() *XiamenAirAdapter { return &XiamenAirAdapter{} }

func (a *XiamenAirAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":       DefaultUserAgent,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Accept-Language":  "zh-CN,zh;q=0.9,en;q=0.8",
		"X-Requested-With": "XMLHttpRequest",
		"Referer":          XiamenAirPageURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, false)
}

// parseTimezone 解析时区描述：UTC-8 这类固定偏移，否则按 IANA 时区名交给时区库。
func parseTimezone(spec string) *time.Location {
	text := strings.TrimSpace(spec)
	if match := xiamenAirOffsetPattern.FindStringSubmatch(text); match != nil {
		sign := 1
		if match[1] == "-" {
			sign = -1
		}
		hours := atoiSafe(match[2])
		minutes := 0
		if match[3] != "" {
			minutes = atoiSafe(match[3])
		}
		offset := sign * (hours*3600 + minutes*60)
		return time.FixedZone(text, offset)
	}
	if location, err := time.LoadLocation(text); err == nil {
		return location
	}
	return nil
}

// toLocalTime 把站点返回的北京时间换算成目的站当地时间。
func toLocalTime(text, tzSpec string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) < 16 {
		return text
	}
	naive, err := time.ParseInLocation("2006-01-02 15:04", string(runes[:16]), time.Local)
	if err != nil {
		return text
	}
	site, err := time.LoadLocation(XiamenAirSiteTimezone)
	if err != nil {
		return text
	}
	target := parseTimezone(tzSpec)
	if target == nil {
		return text
	}
	moment := time.Date(naive.Year(), naive.Month(), naive.Day(), naive.Hour(), naive.Minute(), 0, 0, site)
	return moment.In(target).Format("2006-01-02 15:04")
}

func xiamenAirNodeStatus(row map[string]any) string {
	if node := strings.TrimSpace(anyval.AsString(row["node"])); node != "" {
		if label, ok := xiamenAirNodeLabels[node]; ok {
			return label
		}
		return node
	}
	return strings.TrimSpace(anyval.AsString(row["nodeENAME"]))
}

func xiamenAirFlightFromDetail(row map[string]any) string {
	for _, source := range []any{row["detail"], row["Edetail"]} {
		if match := xiamenAirFlightPattern.FindStringSubmatch(anyval.AsString(source)); match != nil {
			return strings.ToUpper(match[1])
		}
	}
	return strings.TrimSpace(anyval.AsString(row["FlightNo"]))
}

// xiamenAirDetailBatch detail 里的一个批次段：配载航班 + 航班日期 + 件数。
type xiamenAirDetailBatch struct {
	Flight string
	Date   string
	Pieces *int
}

// xiamenAirDetailBatches 把 detail 文本拆成批次段。
//
// 厦航把每一批写成一段「配载航班:MF805/r/n航班日期:2026-11-30&nbsp&nbsp3件53KG」，
// 多批之间用 <br/> 分隔。分批时同一个运单会出现多段（可能同航班不同日期）。
// 未分批时只有一段（甚至没有配载航班字样），返回单段或空。
func xiamenAirDetailBatches(detail string) []xiamenAirDetailBatch {
	text := strings.ReplaceAll(anyval.AsString(detail), "&nbsp;", " ")
	matches := xiamenAirFlightPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	batches := make([]xiamenAirDetailBatch, 0, len(matches))
	for index, match := range matches {
		start := match[0]
		end := len(text)
		if index+1 < len(matches) {
			end = matches[index+1][0]
		}
		segment := text[start:end]
		flight := strings.ToUpper(text[match[2]:match[3]])
		date := ""
		if dateMatch := xiamenAirDatePattern.FindStringSubmatch(segment); dateMatch != nil {
			date = dateMatch[1]
		}
		pieces := xiamenAirPiecesFromText(segment)
		batches = append(batches, xiamenAirDetailBatch{Flight: flight, Date: date, Pieces: pieces})
	}
	return batches
}

// xiamenAirPiecesFromText 从一段文本里取「N件」的件数；取不到返回 nil。
func xiamenAirPiecesFromText(text string) *int {
	if match := xiamenAirPiecesPattern.FindStringSubmatch(text); match != nil {
		if value, err := strconv.Atoi(match[1]); err == nil {
			return &value
		}
	}
	return nil
}

func xiamenAirPiecesFromDetail(row map[string]any) *int {
	if match := xiamenAirPiecesPattern.FindStringSubmatch(anyval.AsString(row["detail"])); match != nil {
		if value, err := strconv.Atoi(match[1]); err == nil {
			return &value
		}
	}
	for _, key := range []string{"Piece", "Pieces"} {
		if value := anyval.IntPtr(row[key]); value != nil {
			return value
		}
	}
	return nil
}

func xiamenAirFlightDateFromDetail(row map[string]any) string {
	match := xiamenAirDatePattern.FindStringSubmatch(anyval.AsString(row["detail"]))
	if match == nil {
		return ""
	}
	if parsed, err := time.ParseInLocation("2006-1-2", match[1], time.Local); err == nil {
		return parsed.Format("2006-01-02")
	}
	return match[1]
}

// dynamicsFlight 在 SearchDynamics 的嵌套返回里按航班号找目标航班。
func dynamicsFlight(payload map[string]any, flightNo string) map[string]any {
	if payload == nil {
		return nil
	}
	flights := make([]map[string]any, 0, 8)
	var collect func(node any)
	collect = func(node any) {
		switch typed := node.(type) {
		case []any:
			for _, item := range typed {
				collect(item)
			}
		case map[string]any:
			if inner := anyval.RawList(typed["ViewList"]); len(inner) > 0 {
				for _, item := range inner {
					collect(item)
				}
				return
			}
			if anyval.AsString(typed["FlightNo"]) != "" {
				flights = append(flights, typed)
			}
		}
	}
	collect(payload["ViewList"])

	wanted := strings.ToUpper(strings.TrimSpace(flightNo))
	for _, item := range flights {
		if strings.EqualFold(strings.TrimSpace(anyval.AsString(item["FlightNo"])), wanted) {
			return item
		}
	}
	return nil
}

// dynamicsDate 取该航班的日期（优先调用方传入的日期，其次 FlightDateString 的前 10 位）。
func dynamicsDate(flight map[string]any, flightDate string) string {
	base := strings.TrimSpace(flightDate)
	if base == "" {
		raw := anyval.AsString(flight["FlightDateString"])
		runes := []rune(raw)
		if len(runes) > 10 {
			base = string(runes[:10])
		} else {
			base = raw
		}
	}
	return strings.TrimSpace(base)
}

// clockToTime 把 "15:04" 拼到日期上；无法解析返回空。
func clockToTime(base, clock string) string {
	parsed, err := time.ParseInLocation("15:04", strings.TrimSpace(clock), time.Local)
	if err != nil {
		return ""
	}
	if base == "" {
		return parsed.Format("15:04")
	}
	return base + " " + parsed.Format("15:04")
}

// departureFromDynamics 从航班动态（SearchDynamics）里取起飞时间。
//
// 返回 (YYYY-MM-DD HH:MM, 时间类型)。优先实际起飞（ATDString），
// 其次预计（ETDString）、计划（STDString）。所有 *String 都是北京时间钟面值。
func departureFromDynamics(payload map[string]any, flightNo, flightDate string) (string, string) {
	flight := dynamicsFlight(payload, flightNo)
	if flight == nil {
		return "", ""
	}
	for _, item := range []struct {
		key  string
		kind string
	}{{"ATDString", "实际"}, {"ETDString", "预计"}, {"STDString", "计划"}} {
		clock := strings.TrimSpace(anyval.AsString(flight[item.key]))
		if clock == "" {
			continue
		}
		value := clockToTime(dynamicsDate(flight, flightDate), clock)
		if value == "" {
			continue
		}
		return value, item.kind
	}
	return "", ""
}

// arrivalFromDynamics 从航班动态里取**到达**时间（无实际落地时的预计落地来源）。
//
// 站点每趟航班同时给了起飞侧 ATD/ETD/STD 与到达侧 ATA/ETA/STA（北京时间钟面值），
// 之前只读了起飞侧，导致没落地时落地时间只能留空。取 ATA(实际) > ETA(预计) > STA(计划)；
// 到达钟面值早于起飞钟面值时视为次日（真实票 MF805：22:52 起飞、09:40 到达），
// 再按目的站时区换算。
func arrivalFromDynamics(payload map[string]any, flightNo, flightDate, departureClock, arrivalTZ string) (string, string) {
	flight := dynamicsFlight(payload, flightNo)
	if flight == nil {
		return "", ""
	}
	for _, item := range []struct {
		key  string
		kind string
	}{{"ATAString", "实际"}, {"ETAString", "预计"}, {"STAString", "计划"}} {
		clock := strings.TrimSpace(anyval.AsString(flight[item.key]))
		if clock == "" {
			continue
		}
		base := dynamicsDate(flight, flightDate)
		if text, err := time.ParseInLocation("15:04", clock, time.Local); err == nil && base != "" {
			if day, dateErr := time.ParseInLocation("2006-01-02", base, time.Local); dateErr == nil {
				// 到达钟面值 <= 起飞钟面值 → 跨天
				if strings.TrimSpace(departureClock) != "" && clock <= strings.TrimSpace(departureClock) {
					base = day.AddDate(0, 0, 1).Format("2006-01-02")
				}
				_ = text
			}
		}
		value := clockToTime(base, clock)
		if value == "" {
			continue
		}
		return toLocalTime(value, arrivalTZ), item.kind
	}
	return "", ""
}

// buildXiamenAirRecords 把 GetCargoBkCY 的返回转成记录（每个运单一行）。
func buildXiamenAirRecords(payload map[string]any, arrivalTZ string) []map[string]any {
	if payload == nil {
		return nil
	}
	if total, ok := anyval.Int(payload["total"]); ok && total == 0 {
		return nil
	}
	items := anyval.RawList(payload["data"])
	records := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		node := strings.ToLower(firstNonEmpty(
			anyval.AsString(row["nodeENAME"]), anyval.AsString(row["node"])))
		isArrival := false
		for _, word := range xiamenAirArrivalWords {
			if strings.Contains(node, word) {
				isArrival = true
				break
			}
		}
		dt := strings.TrimSpace(anyval.AsString(row["dt"]))
		// 只有「到达」节点才是落地时间；收运/配载等节点的 dt 是节点发生时刻，
		// 以前会被当成落地时间（且口径为空），在列表里看起来像「已落地但没类型」。
		arrival := ""
		arrivalKind := ""
		if isArrival && dt != "" {
			arrival = toLocalTime(dt, arrivalTZ)
			arrivalKind = arrivalKindFromEvent(node)
		}
		// detail 里可能带多批「配载航班」（分批运输）：每批展开成一条记录，
		// 批次标 1/N、2/N，件数取该批自己的件数。未分批时保持一行、无批次标。
		batches := xiamenAirDetailBatches(anyval.AsString(row["detail"]))
		if len(batches) <= 1 {
			flightNo := strings.TrimSpace(anyval.AsString(row["FlightNo"]))
			pieces := xiamenAirPiecesFromDetail(row)
			if len(batches) == 1 {
				if batches[0].Flight != "" {
					flightNo = batches[0].Flight
				}
				if batches[0].Pieces != nil {
					pieces = batches[0].Pieces
				}
			}
			records = append(records, map[string]any{
				"flight_no":      flightNo,
				"origin": strings.ToUpper(firstNonEmpty(
					anyval.AsString(row["SAIRPORTEName"]), anyval.AsString(row["SAIRPORT1"]))),
				"destination": strings.ToUpper(firstNonEmpty(
					anyval.AsString(row["EAIRPORTEName"]), anyval.AsString(row["EAIRPORT1"]))),
				"departure_time": "",
				"arrival_time":   arrival,
				"arrival_kind":   arrivalKind,
				"status":         xiamenAirNodeStatus(row),
				"pieces":         pieces,
				"batch_label":    "",
			})
			continue
		}
		for batchIndex, batch := range batches {
			records = append(records, map[string]any{
				"flight_no":      batch.Flight,
				"origin": strings.ToUpper(firstNonEmpty(
					anyval.AsString(row["SAIRPORTEName"]), anyval.AsString(row["SAIRPORT1"]))),
				"destination": strings.ToUpper(firstNonEmpty(
					anyval.AsString(row["EAIRPORTEName"]), anyval.AsString(row["EAIRPORT1"]))),
				"departure_time": "",
				"arrival_time":   arrival,
				"arrival_kind":   arrivalKind,
				"status":         xiamenAirNodeStatus(row),
				"pieces":         batch.Pieces,
				"batch_label":    batchLabelOf(batchIndex, len(batches)),
			})
		}
	}
	return records
}

// Fetch 查询一个运单。
func (a *XiamenAirAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	prefix, serial := splitAWB(awb)
	number := prefix + serial
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)

	depCity := strings.ToUpper(strings.TrimSpace(anyval.AsString(request["dep_city"])))
	arrCity := strings.ToUpper(strings.TrimSpace(anyval.AsString(request["arr_city"])))
	arrivalTZ := firstNonEmpty(anyval.AsString(request["arrival_tz"]), XiamenAirDefaultArrivalTZ)

	params := url.Values{
		"Ids":     {number},
		"depCity": {depCity},
		"arrCity": {arrCity},
		"_":       {strconv.FormatInt(time.Now().UnixMilli(), 10)},
	}
	payload, err := a.getJSON(ctx, XiamenAirAPIURL, params, timeout)
	if err != nil {
		return nil, err
	}

	records := buildXiamenAirRecords(payload, arrivalTZ)
	if len(records) == 0 {
		return nil, NoDataf("厦航未查询到运单 %s 的追踪信息（当前仅支持 %s→%s 航线，且城市对必须与运单一致；"+
			"请核对运单号或航线）", number, firstNonEmpty(depCity, "?"), firstNonEmpty(arrCity, "?"))
	}

	// 第二步：用备注里的航班号 + 航班日期查「航班动态」，补起飞时间
	items := anyval.RawList(payload["data"])
	if len(items) > 0 {
		if row, ok := items[0].(map[string]any); ok {
			flightNo := xiamenAirFlightFromDetail(row)
			flightDate := xiamenAirFlightDateFromDetail(row)
			if flightNo != "" {
				dynamicsParams := url.Values{
					"Departure":  {depCity},
					"Arrival":    {arrCity},
					"FlightDate": {flightDate},
					"_":          {strconv.FormatInt(time.Now().UnixMilli(), 10)},
				}
				if dynamics, dynamicsErr := a.getJSON(ctx, XiamenAirDynamicsURL, dynamicsParams, timeout); dynamicsErr == nil {
					departure, departureKind := departureFromDynamics(dynamics, flightNo, flightDate)
					if departure != "" {
						records[0]["departure_time"] = departure
						if departureKind != "" {
							records[0]["departure_kind"] = departureKind
						}
					}
					// 还没落地（GetCargoBkCY 没有「到达」节点）时，用航班动态的到达侧
					// ATA/ETA/STA 补一个落地时间，避免列表里落地一列空着。
					if strings.TrimSpace(anyval.AsString(records[0]["arrival_time"])) == "" {
						departureClock := ""
						if len(departure) >= 5 {
							departureClock = departure[len(departure)-5:]
						}
						if arrival, arrivalKind := arrivalFromDynamics(dynamics, flightNo, flightDate, departureClock, arrivalTZ); arrival != "" {
							records[0]["arrival_time"] = arrival
							records[0]["arrival_kind"] = arrivalKind
						}
					}
				}
				// 航班动态拿不到时保留空起飞时间，不影响落地结果
			}
		}
	}

	debug, _ := json.Marshal(payload)
	debugText := string(debug)
	if len(debugText) > 2000 {
		debugText = debugText[:2000]
	}
	source := anyval.AsString(request["source_url"])
	if source == "" {
		source = XiamenAirPageURL + "?status=1&Ids=" + number
	}
	return &FetchResult{
		HTML:       "<pre id='xm-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

func (a *XiamenAirAdapter) getJSON(ctx context.Context, target string, params url.Values, timeout time.Duration) (map[string]any, error) {
	client := a.client()
	var lastError error
	for attempt := 0; attempt < 2; attempt++ {
		response, err := client.get(ctx, target, params, nil, timeout)
		if err != nil {
			lastError = err
			if attempt == 0 {
				sleepWithContext(ctx, time.Second)
				continue
			}
			return nil, Errorf("请求厦航接口失败：%v", err)
		}
		if response.status >= 400 {
			return nil, Errorf("厦航接口返回 HTTP %d：%s", response.status, truncate(response.text, 200))
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
			return nil, Errorf("厦航接口返回了非 JSON 内容")
		}
		return payload, nil
	}
	return nil, Errorf("厦航查询失败：%v", lastError)
}
