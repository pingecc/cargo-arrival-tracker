package adapters

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// Korean Air Cargo（大韩航空货运，运单号前缀 180）适配器。
//
// 网站 https://cargo.koreanair.com/en/tracking 是 Drupal + React 页面，
// 查询走内部 JSON 接口，流程：
//
//  1. GET /en/tracking —— 取回 SSESS* / Authorization（游客 JWT）Cookie，
//     并从页面内嵌的 drupalSettings 提取 session_id / region 等；
//  2. POST /cargoportal/services/trackawb —— 带 Authorization: Bearer <JWT Cookie>。
//
// 一个提单项可能分批走多趟航班，本适配器按航段并行数拆批，每批生成一条记录：
// 起飞时间取该批第一程，落地时间取该批最后一程（实际 > 预计 > 计划）。
const (
	KoreanAirPageURL = "https://cargo.koreanair.com/en/tracking"
	KoreanAirAPIURL  = "https://cargo.koreanair.com/cargoportal/services/trackawb"
)

var koreanAirSettingsPattern = regexp.MustCompile(`"(?:session_id|region|user_type|language)"\s*:\s*"[^"]*"`)

// 官方货态 -> 便于关务判读的中文表述
var koreanAirStatusLabels = map[string]string{
	"cargo delivered":       "已交付",
	"delivered":             "已交付",
	"cargo arrived":         "已落地",
	"arrived":               "已落地",
	"consignee notified":    "已通知收货人",
	"in transit":            "运输中",
	"departed":              "运输中",
	"received from shipper": "已收货",
	"accepted":              "已收货",
	"booked":                "已订舱",
	"not yet departed":      "待起飞",
	"part shipment":         "部分发运",
	"manifested":            "已装载",
}

// 取值优先级：实际 > 预计 > 计划
var (
	koreanAirDepKeys = []string{"actualDepDate", "estimatedDepDate", "depDate"}
	koreanAirArrKeys = []string{"actualArrvlDate", "estimatedArrvlDate", "arrvlDate"}
)

// 落地时间来源 -> 展示用的时间类型
var koreanAirArrivalKinds = map[string]string{
	"actualArrvlDate":    "实际",
	"estimatedArrvlDate": "预计",
	"arrvlDate":          "计划",
}

type koreanAirSession struct {
	cookies   map[string]string
	settings  map[string]string
	createdAt time.Time
}

func (s *koreanAirSession) fresh() bool {
	return time.Since(s.createdAt) < 10*time.Minute
}

// KoreanAirAdapter 大韩航空货运适配器。
type KoreanAirAdapter struct {
	sessionMu sync.Mutex
	session   *koreanAirSession

	// 站方有风控：并发过高或间隔过短会直接返回 ESC401。
	// 这里串行化请求并保证最小间隔，宁可慢一点也不触发风控。
	gate        chan struct{}
	lastCallAt  time.Time
	minInterval time.Duration

	clientOnce sync.Once
	http       *httpClient
}

// NewKoreanAirAdapter 构造适配器。
func NewKoreanAirAdapter() *KoreanAirAdapter {
	return &KoreanAirAdapter{gate: make(chan struct{}, 1), minInterval: time.Second}
}

func (a *KoreanAirAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "en",
		"Origin":          "https://cargo.koreanair.com",
		"Referer":         KoreanAirPageURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, true)
}

// Fetch 查询一个运单。
func (a *KoreanAirAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), KoreanAirPageURL)
	apiURL := firstNonEmpty(anyval.AsString(request["api_url"]), KoreanAirAPIURL)
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)
	prefix, docNo := splitAWB(awb)

	body, err := a.postWithSession(ctx, pageURL, apiURL, prefix, docNo, timeout)
	if err != nil {
		return nil, err
	}

	for _, message := range anyval.RawList(body["messages"]) {
		object := anyval.AsMap(message)
		if strings.EqualFold(anyval.AsString(object["type"]), "ERROR") {
			return nil, Errorf("大韩航空接口错误：%s", anyval.StringValue(object["text"], "未知错误"))
		}
	}

	shipment := koreanAirFirstShipment(body)
	if shipment == nil {
		return nil, NoDataf("大韩航空接口未返回运单数据（可能无此运单记录）")
	}
	for _, message := range anyval.RawList(shipment["bookingMessages"]) {
		object := anyval.AsMap(message)
		if strings.EqualFold(anyval.AsString(object["type"]), "ERROR") {
			return nil, Errorf("大韩航空查询失败：%s", anyval.StringValue(object["text"], "未知错误"))
		}
	}

	records := buildKoreanAirRecords(shipment)
	if len(records) == 0 {
		return nil, Errorf("大韩航空返回了运单，但没有航班段数据")
	}

	source := firstNonEmpty(anyval.AsString(request["source_url"]), KoreanAirPageURL)
	return &FetchResult{
		HTML:       koreanAirDebugTable(records),
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// ---------------- 会话与请求 ----------------

func (a *KoreanAirAdapter) postWithSession(
	ctx context.Context,
	pageURL, apiURL, prefix, docNo string,
	timeout time.Duration,
) (map[string]any, error) {
	var lastError error
	// 会话失效（ESC401/401）时重建会话再试一次，并退避等待，避免被风控加码
	for attempt := 0; attempt < 2; attempt++ {
		a.sessionMu.Lock()
		if a.session == nil || !a.session.fresh() {
			session, err := a.bootstrap(ctx, pageURL, timeout)
			if err != nil {
				a.sessionMu.Unlock()
				return nil, err
			}
			a.session = session
		}
		session := a.session
		a.sessionMu.Unlock()

		body, err := a.callAPI(ctx, apiURL, session, prefix, docNo, timeout)
		if err == nil {
			return body, nil
		}
		lastError = err
		text := err.Error()
		if strings.Contains(text, "401") || strings.Contains(text, "Session Expired") ||
			strings.Contains(text, "会话已失效") {
			a.sessionMu.Lock()
			a.session = nil
			a.sessionMu.Unlock()
			if attempt < 1 {
				sleepWithContext(ctx, 3*time.Second)
			}
			continue
		}
		return nil, err
	}
	return nil, Errorf("大韩航空会话校验失败（ESC401 / Session Expired）：通常是访问过于频繁被站方风控，"+
		"请稍后重试；可先用浏览器打开官网确认是否同样报错（%v）", lastError)
}

func (a *KoreanAirAdapter) bootstrap(ctx context.Context, pageURL string, timeout time.Duration) (*koreanAirSession, error) {
	client := a.client()
	for attempt := 0; attempt < 3; attempt++ {
		page, err := client.get(ctx, pageURL, nil, nil, timeout)
		if err != nil {
			if attempt == 2 {
				return nil, Errorf("访问大韩航空页面失败：%v", err)
			}
			sleepWithContext(ctx, time.Duration(attempt+1)*time.Second)
			continue
		}
		if page.status >= 400 {
			return nil, Errorf("大韩航空页面返回 HTTP %d", page.status)
		}
		// 第一次请求通常命中匿名缓存页，此时页面里的 session_id 还没和服务端会话绑定，
		// 带上刚下发的 Cookie 再取一次页面，服务端才会建立匹配的会话上下文。
		again, againErr := client.get(ctx, pageURL, nil, nil, timeout)
		if againErr == nil && again.status < 400 && strings.TrimSpace(again.text) != "" {
			page = again
		}

		settings := parseKoreanAirSettings(page.text)
		if settings["session_id"] == "" {
			return nil, Errorf("无法从大韩航空页面提取 session_id")
		}
		cookies := map[string]string{}
		if parsed, parseErr := url.Parse(pageURL); parseErr == nil && client.client.Jar != nil {
			for _, cookie := range client.client.Jar.Cookies(parsed) {
				cookies[cookie.Name] = cookie.Value
			}
		}
		if cookies["Authorization"] == "" {
			return nil, Errorf("大韩航空页面未下发游客令牌（Authorization Cookie）")
		}
		return &koreanAirSession{cookies: cookies, settings: settings, createdAt: time.Now()}, nil
	}
	return nil, Errorf("大韩航空页面访问重试次数用尽")
}

func (a *KoreanAirAdapter) callAPI(
	ctx context.Context,
	apiURL string,
	session *koreanAirSession,
	prefix, docNo string,
	timeout time.Duration,
) (map[string]any, error) {
	headers := map[string]string{
		"Authorization": "Bearer " + session.cookies["Authorization"],
		"Content-Type":  "application/json;charset=UTF-8",
	}
	body := map[string]any{
		"payLoad": []any{map[string]any{"awbPrefix": prefix, "awbDocNo": docNo}},
		"generalInfo": map[string]any{
			"sessionId": session.settings["session_id"],
			"lang":      firstNonEmpty(session.settings["language"], "EN"),
			"time":      time.Now().Format("02 Jan 2006 15:04"),
			"txnId":     koreanAirTxnID(),
		},
		"userInfo": map[string]any{
			"userId":    "",
			"agentCode": "",
			"region":    firstNonEmpty(session.settings["region"], "China"),
			"branch":    "",
			"userType":  firstNonEmpty(session.settings["user_type"], "GUEST"),
		},
	}

	a.gate <- struct{}{}
	defer func() { <-a.gate }()
	if gap := a.minInterval - time.Since(a.lastCallAt); gap > 0 {
		sleepWithContext(ctx, gap)
	}

	payload, err := a.send(ctx, apiURL, headers, body, timeout)
	a.lastCallAt = time.Now()
	if err != nil {
		return nil, err
	}

	encoded, _ := json.Marshal(payload)
	if strings.Contains(string(encoded), "ESC401") {
		return nil, Errorf("大韩航空会话已失效（Session Expired），需要刷新会话")
	}
	for _, message := range anyval.RawList(payload["messages"]) {
		object := anyval.AsMap(message)
		if strings.Contains(anyval.AsString(object["text"]), "Session Expired") {
			return nil, Errorf("大韩航空会话已失效（Session Expired），需要刷新会话")
		}
	}
	return payload, nil
}

func (a *KoreanAirAdapter) send(
	ctx context.Context,
	apiURL string,
	headers map[string]string,
	body map[string]any,
	timeout time.Duration,
) (map[string]any, error) {
	client := a.client()
	var lastError error
	for attempt := 0; attempt < 3; attempt++ {
		response, err := client.postJSON(ctx, apiURL, body, headers, timeout)
		if err != nil {
			lastError = err
			if attempt == 2 {
				return nil, Errorf("请求大韩航空接口失败：%v", err)
			}
			sleepWithContext(ctx, time.Duration(attempt+1)*time.Second)
			continue
		}
		if response.status == 401 {
			return nil, Errorf("大韩航空返回 HTTP 401（Session Expired），需要刷新会话")
		}
		if response.status >= 400 {
			return nil, Errorf("大韩航空接口返回 HTTP %d", response.status)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
			return nil, Errorf("大韩航空接口返回了非 JSON 内容")
		}
		return payload, nil
	}
	return nil, Errorf("大韩航空接口请求重试次数用尽（%v）", lastError)
}

func parseKoreanAirSettings(pageHTML string) map[string]string {
	settings := map[string]string{}
	for _, match := range koreanAirSettingsPattern.FindAllString(pageHTML, -1) {
		key, value, found := strings.Cut(match, ":")
		if !found {
			continue
		}
		cleanKey := strings.Trim(strings.TrimSpace(key), `"`)
		cleanValue := strings.Trim(strings.TrimSpace(value), `"`)
		cleanValue = strings.TrimSuffix(cleanValue, ",")
		settings[cleanKey] = cleanValue
	}
	return settings
}

// ---------------- 响应解析 ----------------

func koreanAirFirstShipment(body map[string]any) map[string]any {
	switch payload := body["payLoad"].(type) {
	case []any:
		if len(payload) == 0 {
			return nil
		}
		object, ok := payload[0].(map[string]any)
		if !ok {
			return nil
		}
		return object
	case map[string]any:
		return payload
	}
	return nil
}

func koreanAirPick(leg map[string]any, kind string) any {
	keys := koreanAirDepKeys
	if kind != "dep" {
		keys = koreanAirArrKeys
	}
	for _, key := range keys {
		value, exists := leg[key]
		if !exists || value == nil {
			continue
		}
		if text, isText := value.(string); isText && text == "" {
			continue
		}
		return value
	}
	return nil
}

func koreanAirPickArrival(leg map[string]any) (any, string) {
	for _, key := range koreanAirArrKeys {
		value, exists := leg[key]
		if !exists || value == nil {
			continue
		}
		if text, isText := value.(string); isText && text == "" {
			continue
		}
		return value, koreanAirArrivalKinds[key]
	}
	return nil, ""
}

func koreanAirFlightNo(leg map[string]any) string {
	flight := anyval.AsMap(leg["fltDetail"])
	carrier := strings.TrimSpace(anyval.AsString(flight["carCode"]))
	number := strings.TrimSpace(anyval.AsString(flight["fltNo"]))
	if carrier != "" && number != "" {
		return carrier + number
	}
	if number != "" {
		return number
	}
	return carrier
}

func koreanAirStatusLabel(raw any) string {
	text := strings.TrimSpace(anyval.AsString(raw))
	if text == "" {
		return ""
	}
	if label, ok := koreanAirStatusLabels[strings.ToLower(text)]; ok {
		return label
	}
	return text
}

func koreanAirAsInt(values ...any) *int {
	for _, value := range values {
		if value == nil {
			continue
		}
		if text, isText := value.(string); isText && text == "" {
			continue
		}
		if parsed, ok := anyval.Int(value); ok {
			return &parsed
		}
	}
	return nil
}

// buildKoreanAirRecords 把一个运单拆成「每趟航班一条」的记录。
func buildKoreanAirRecords(shipment map[string]any) []map[string]any {
	legs := koreanAirExtractLegs(shipment)
	if len(legs) == 0 {
		return nil
	}

	batches, splitAt := koreanAirSplitBatches(legs)
	total := len(batches)
	records := make([]map[string]any, 0, total)
	for index, batch := range batches {
		first, last := batch[0], batch[len(batch)-1]
		// 件数取「真正拆批的那一段」：分批可能发生在头程（如 180-60538052，
		// PVG-ICN 拆成 14+4 两趟、ICN-YYZ 复用同一趟 KE0285），
		// 末段的件数是整票合计，直接取末段会把每批都算成整票件数。
		piecesLeg := last
		if splitAt >= 0 && splitAt < len(batch) {
			piecesLeg = batch[splitAt]
		}
		arrivalRaw, arrivalKind := koreanAirPickArrival(last)
		label := ""
		if total > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(total)
		}
		records = append(records, map[string]any{
			"flight_no": strings.Join(dedupeStrings(mapStrings(batch, koreanAirFlightNo)), "/"),
			"origin": strings.ToUpper(firstNonEmpty(
				anyval.AsString(first["origin"]), anyval.AsString(shipment["origin"]))),
			"destination": strings.ToUpper(firstNonEmpty(
				anyval.AsString(last["destination"]), anyval.AsString(shipment["destination"]))),
			"departure_time": koreanAirDateTime(koreanAirPick(first, "dep")),
			"arrival_time":   koreanAirDateTime(arrivalRaw),
			"arrival_kind":   arrivalKind,
			"status":         koreanAirBatchStatus(last, shipment),
			"pieces":         koreanAirAsInt(piecesLeg["pieces"], shipment["pieces"]),
			"batch_label":    label,
		})
	}
	return records
}

func koreanAirExtractLegs(shipment map[string]any) []map[string]any {
	// transportPlanDetails 是里程碑事件（RCS/DEP/ARR/DLV），
	// 真正的航班段在 fltDetails（含 origin/destination/起降时间/航班号）。
	for _, key := range []string{"fltDetails", "flightDetails", "legs"} {
		items := anyval.RawList(shipment[key])
		if len(items) == 0 {
			continue
		}
		candidates := make([]map[string]any, 0, len(items))
		for _, item := range items {
			leg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if anyval.Truthy(leg["depDate"]) || anyval.Truthy(leg["arrvlDate"]) ||
				anyval.Truthy(leg["estimatedArrvlDate"]) || anyval.Truthy(leg["actualArrvlDate"]) {
				candidates = append(candidates, leg)
			}
		}
		if len(candidates) > 0 {
			return candidates
		}
	}
	return nil
}

// koreanAirSplitBatches 按航段把运单拆成批次。
// 返回值第二个是「拆批航段」在批次里的下标：该段的航班在各批之间互不相同，
// 件数应取这一段；共享航段（各批复用同一条）不参与拆批。
func koreanAirSplitBatches(legs []map[string]any) ([][]map[string]any, int) {
	// 有多个 routeNo 时按航线拆（不同航线即不同批次）
	routeSet := map[string]bool{}
	for _, leg := range legs {
		if text := strings.TrimSpace(anyval.AsString(leg["routeNo"])); text != "" {
			routeSet[text] = true
		}
	}
	if len(routeSet) > 1 {
		groups := map[string][]map[string]any{}
		order := make([]string, 0, len(routeSet))
		for _, leg := range legs {
			key := strings.TrimSpace(anyval.AsString(leg["routeNo"]))
			if _, exists := groups[key]; !exists {
				order = append(order, key)
			}
			groups[key] = append(groups[key], leg)
		}
		sortStrings(order)
		batches := make([][]map[string]any, 0, len(order))
		for _, key := range order {
			batches = append(batches, groups[key])
		}
		return batches, -1
	}

	// 否则按航段（起降站）分组；某航段出现多条 = 同一路线上分多趟走
	type segmentKey struct{ origin, destination string }
	order := make([]segmentKey, 0, len(legs))
	segments := map[segmentKey][]map[string]any{}
	for _, leg := range legs {
		key := segmentKey{
			origin:      strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["origin"]))),
			destination: strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["destination"]))),
		}
		if _, exists := segments[key]; !exists {
			order = append(order, key)
		}
		segments[key] = append(segments[key], leg)
	}
	if len(order) == 0 {
		return nil, -1
	}

	count := 0
	splitAt := -1
	for position, key := range order {
		if length := len(segments[key]); length > count {
			count = length
			splitAt = position
		}
	}
	batches := make([][]map[string]any, 0, count)
	for index := 0; index < count; index++ {
		batch := make([]map[string]any, 0, len(order))
		for _, key := range order {
			group := segments[key]
			if index < len(group) {
				batch = append(batch, group[index])
			} else {
				batch = append(batch, group[len(group)-1])
			}
		}
		batches = append(batches, batch)
	}
	return batches, splitAt
}

func koreanAirBatchStatus(leg, shipment map[string]any) string {
	if anyval.Truthy(leg["actualArrvlDate"]) {
		// 已落地：优先用官方货态（Consignee Notified / Cargo Delivered…）
		if label := koreanAirStatusLabel(shipment["shipmentStatus"]); label != "" {
			return label
		}
		return "已落地"
	}
	if anyval.Truthy(leg["actualDepDate"]) {
		return "运输中"
	}
	if anyval.Truthy(leg["estimatedArrvlDate"]) || anyval.Truthy(leg["arrvlDate"]) {
		return "预计到达"
	}
	if operation := strings.TrimSpace(anyval.AsString(leg["operationStatus"])); operation != "" {
		return operation
	}
	return "待起飞"
}

func koreanAirDebugTable(records []map[string]any) string {
	if len(records) == 0 {
		return "<table id='ke-result'><tbody></tbody></table>"
	}
	rows := make([]string, 0, len(records))
	for _, record := range records {
		cells := []string{
			anyval.AsString(record["flight_no"]),
			anyval.AsString(record["origin"]),
			anyval.AsString(record["departure_time"]),
			anyval.AsString(record["destination"]),
			anyval.AsString(record["arrival_time"]),
			anyval.AsString(record["status"]),
		}
		row := "<tr>"
		for _, cell := range cells {
			row += "<td>" + escapeHTML(cell) + "</td>"
		}
		row += "</tr>"
		rows = append(rows, row)
	}
	return "<table id='ke-result'><tbody>" + strings.Join(rows, "") + "</tbody></table>"
}

func escapeHTML(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return replacer.Replace(value)
}

// koreanAirDateTime 规范大韩货运的紧凑日期（DDMMYYHHMM…）。
//
// 前端 formatDateInput 取 substring(0,6) 为日期、substring(12) 为时间，
// 具体位序随接口版本略有差异，这里做容错解析；
// 非紧凑格式（ISO、英文月份等）原样交给通用归一化。
func koreanAirDateTime(raw any) string {
	if raw == nil {
		return ""
	}
	text := strings.TrimSpace(anyval.AsString(raw))
	if text == "" {
		return ""
	}
	if !isAllDigitsASCII(text) {
		display, _ := timestr.Normalize(text, nil, time.Now())
		return display
	}
	if len(text) == 6 {
		day, month, year := atoiSafe(text[0:2]), atoiSafe(text[2:4]), atoiSafe(text[4:6])
		if !validDayMonth(day, month) || year < 0 {
			return text
		}
		return "20" + pad2(year) + "-" + pad2(month) + "-" + pad2(day)
	}
	if len(text) < 10 {
		return text
	}
	day, month, year := atoiSafe(text[0:2]), atoiSafe(text[2:4]), atoiSafe(text[4:6])
	if !validDayMonth(day, month) {
		return text
	}

	hour, minute := -1, -1
	for _, start := range []int{12, 6, 10, 8, 14} {
		if start+4 > len(text) {
			continue
		}
		candidate := text[start : start+4]
		if !isAllDigitsASCII(candidate) {
			continue
		}
		candidateHour := atoiSafe(candidate[:2])
		candidateMinute := atoiSafe(candidate[2:])
		if candidateHour >= 0 && candidateHour < 24 && candidateMinute >= 0 && candidateMinute < 60 {
			hour, minute = candidateHour, candidateMinute
			break
		}
	}
	datePart := "20" + pad2(year) + "-" + pad2(month) + "-" + pad2(day)
	if hour < 0 {
		return datePart
	}
	return datePart + " " + pad2(hour) + ":" + pad2(minute)
}

func pad2(value int) string {
	if value < 10 {
		return "0" + strconv.Itoa(value)
	}
	return strconv.Itoa(value)
}

func atoiSafe(text string) int {
	value, err := strconv.Atoi(text)
	if err != nil {
		return -1
	}
	return value
}

func validDayMonth(day, month int) bool {
	return day >= 1 && day <= 31 && month >= 1 && month <= 12
}

func isAllDigitsASCII(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func koreanAirTxnID() string {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		for index := range buffer {
			buffer[index] = byte(time.Now().Nanosecond() % 26)
		}
	}
	var builder strings.Builder
	for _, value := range buffer {
		builder.WriteByte(letters[int(value)%len(letters)])
	}
	builder.WriteString(strconv.FormatInt(time.Now().UnixMilli(), 10))
	return builder.String()
}

func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for position := index; position > 0 && values[position] < values[position-1]; position-- {
			values[position], values[position-1] = values[position-1], values[position]
		}
	}
}
