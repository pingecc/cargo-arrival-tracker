package adapters

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 新西兰航空货运（Air New Zealand Cargo，运单号前缀 086）追踪适配器。
//
// track-trace.com/aircargo 把 086 路由到
// https://www.airnewzealandcargo.com/self-service/track-and-trace?awb=086-XXXXXXXX，
// 站点前置 CloudFront + AWS WAF，并且是**采样式封锁**：同一 URL 同一会话，
// 有的导航直接渲染结果，有的返回「Human Verification」挑战页或 403 block 页。
// 2026-11-20 实测：
//   - 纯 HTTP（含带浏览器 Cookie 重放、代理出口）对 /self-service/api/cargoMultiTrack
//     一律 403，页面外拿不到 JSON；
//   - 真浏览器直接导航到 track-and-trace 带参 URL 约半数能过，过去之后页面自带
//     全部数据（RTK Query 请求是页面自己发的，凭证齐备）。
//
// 数据源（2026-12-08 起改成「接口优先」）：
//  1. 页面 hydration 后自己发 POST /self-service/api/cargoMultiTrack，响应里
//     awbResults[].segments[] 一次给出**全部航段**和每段事件（eventType /
//     airportCode / applicableDateTime 带时区偏移 / noOfPieces）。用 CDP
//     Network 事件抓响应体，这是最完整也最省事的口径；
//  2. 抓不到接口时退回读 DOM。Recorded history 默认只展开第一段，其余段要点
//     「XXX-YYY」段标签切换；标签是 [role=tab] 的 button，CDP 真实鼠标事件会被
//     一个透明浮层挡住（2026-12-08 实测点不动，elementFromPoint 落在 DIV 上），
//     所以在标签节点上派发 pointer/mouse 全套事件——实测能切换。
//
// 落地口径：只认**最终目的港**的到达事件（ARR / RCF）。中转站（如 AKL）的到达、
// 收货都不算落地；还没到最终目的港时用最后一段的计划到达兜底（口径「计划」）。
// 分批（同一票分几趟飞）时取最终目的港最晚的那次到达，整票到齐才算落地。
//
// 浏览器配置与其他 rod 适配器一致：headless=false（有头），独立 profile。
const (
	AirNZTrackingUI = "https://www.airnewzealandcargo.com/self-service/track-and-trace"
)

// AirNZAdapter 浏览器适配器（需要本机 Chrome/Edge）。
type AirNZAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	headless bool
	profile  string
}

// NewAirNZAdapter 构造适配器。
func NewAirNZAdapter() *AirNZAdapter { return &AirNZAdapter{} }

func (a *AirNZAdapter) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.browser != nil {
		_ = a.browser.Close()
		a.browser = nil
	}
	if a.launcher != nil {
		a.launcher.Kill()
		a.launcher = nil
	}
}

// ensureBrowser 惰性启动浏览器；headless / profile 变化时重启（与 Turkish 同款）。
func (a *AirNZAdapter) ensureBrowser(headless bool, profile, proxy string) (*rod.Browser, error) {
	if a.browser != nil && a.headless != headless {
		if a.launcher != nil {
			a.launcher.Kill()
		}
		if a.browser != nil {
			_ = a.browser.Close()
		}
		a.browser, a.launcher = nil, nil
	}
	if a.browser != nil {
		if _, err := a.browser.Version(); err == nil {
			return a.browser, nil
		}
		if a.launcher != nil {
			a.launcher.Kill()
		}
		_ = a.browser.Close()
		a.browser, a.launcher = nil, nil
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	browser, controller, err := launchChrome(binary, profile, headless, proxy)
	if err != nil {
		return nil, err
	}
	a.browser, a.launcher, a.headless, a.profile = browser, controller, headless, profile
	return browser, nil
}

// airNZPageStateJS 判断当前页面状态：被 WAF 挑战 / 已渲染 Booking information /
// 明确无此单。返回 {blocked, ready, notFound}。
const airNZPageStateJS = `() => {
  const t = (document.body && document.body.innerText) || '';
  const head = t.slice(0, 2000);
  return {
    blocked: /could not be satisfied|Request blocked|Human Verification|verify that you're not a robot|enable JavaScript/i.test(head),
    ready: /Booking information/i.test(t) || /Enter your air waybill/i.test(t) && /Track & trace/i.test(t),
    notFound: /no records? found|not found|invalid air waybill|does not exist/i.test(t)
  };
}`

// airNZExtractJS 抽取渲染结果：
//   - bookings：Booking information 表格（From/To/Flight/Status/ SchedDep/ SchedArr/ Pcs/ Wgt）
//   - lines：body 全文按行（事件解析在 Go 端做，正则集中好维护）
//   - segments：航段标签（HKG-AKL 之类叶子节点）及其屏幕坐标（联调探针用）
const airNZExtractJS = `() => {
  const out = { bookings: [], lines: [], segments: [] };
  const table = document.querySelector('table');
  if (table) {
    for (const tr of table.querySelectorAll('tbody tr')) {
      const cells = [...tr.querySelectorAll('td')].map(td => (td.innerText || '').replace(/\s+/g, ' ').trim());
      if (cells.length >= 5) out.bookings.push(cells);
    }
  }
  out.lines = ((document.body && document.body.innerText) || '')
      .split('\n').map(s => s.trim()).filter(Boolean);
  const seen = {};
  for (const el of document.querySelectorAll('*')) {
    if (el.children.length !== 0) continue;
    const label = (el.textContent || '').trim();
    if (!/^[A-Z]{3}-[A-Z]{3}$/.test(label)) continue;
    if (seen[label]) continue;
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) continue;
    seen[label] = true;
    out.segments.push({ label: label, x: r.x + r.width / 2, y: r.y + r.height / 2 });
  }
  return out;
}`

// airNZTabCountJS Recorded history 的段标签个数（[role=tab]）。
const airNZTabCountJS = `() => document.querySelectorAll('[role=tab]').length`

// airNZSelectTabJS 点击第 index 个段标签。
//
// 标签是 [role=tab] 的 button，但它的可点区域被一个透明浮层盖住（CDP 真实鼠标
// 点在浮层上，React 收不到），所以这里直接往标签节点派发 pointer/mouse 全套事件。
// 返回标签文字（找不到返回空串）。
const airNZSelectTabJS = `(index) => {
  const tabs = [...document.querySelectorAll('[role=tab]')];
  const tab = tabs[index];
  if (!tab) return '';
  const rect = tab.getBoundingClientRect();
  const options = {
    bubbles: true, cancelable: true, view: window,
    clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2,
  };
  for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click']) {
    tab.dispatchEvent(new MouseEvent(type, options));
  }
  return (tab.innerText || '').trim();
}`

// airNZActiveTabJS 当前选中（aria-selected / data-state=active）的段标签文字。
const airNZActiveTabJS = `() => {
  const tab = document.querySelector('[role=tab][aria-selected=true]')
    || document.querySelector('[role=tab][data-state=active]');
  return tab ? (tab.innerText || '').trim() : '';
}`

var (
	// 事件站码+时间行：AKL•14 Nov 2026•09:41（分隔点是 • 或 ·）
	airNZEventTimeRe = regexp.MustCompile(`^([A-Z]{3})[•·]?\s*(\d{1,2}\s+[A-Za-z]{3}\s+\d{4}[•·]?\s*\d{1,2}:\d{2})`)
	// 事件描述行：34 Pcs 734.00 kg Consignment arrived on flight NZ0080 at AKL
	airNZEventDescRe  = regexp.MustCompile(`^\d+\s*Pcs\s+[\d.,]+\s*kg\s+Consignment\s+(.+?)(?:\s+on flight\s+([A-Z0-9]+))?(?:\s+at\s+([A-Z]{3}))?$`)
	airNZEventLabelRe = regexp.MustCompile(`^(Accepted|Assigned to flight|Departed|Arrived at Destination|Ready for collection|Collected|Delivered|Notified|Received|Customs|Delayed)\b`)
	// 汇总行：HKG – YVR / 34 pcs / 734 kg
	airNZRouteRe = regexp.MustCompile(`^([A-Z]{3})\s*[–-]\s*([A-Z]{3})$`)
	airNZPcsRe   = regexp.MustCompile(`^(\d+)\s*pcs$`)
	airNZKgRe    = regexp.MustCompile(`^([\d.,]+)\s*kg$`)
)

var airNZStatusLabels = map[string]string{
	"accepted":               "已收货",
	"assigned to flight":     "已配舱",
	"departed":               "已起飞",
	"arrived at destination": "已落地",
	"ready for collection":   "已通知提货",
	"collected":              "已提货",
	"delivered":              "已交付",
	"notified":               "已通知提货",
	"received":               "已到港",
}

func airNZStatusLabel(label string) string {
	key := strings.ToLower(strings.TrimSpace(label))
	if zh, ok := airNZStatusLabels[key]; ok {
		return zh
	}
	return strings.TrimSpace(label)
}

// airNZNormalizeTime 「14 Nov 2026•09:41」→「2026-11-14 09:41」。
func airNZNormalizeTime(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	text = strings.NewReplacer("•", " ", "·", " ").Replace(text)
	normalized, _ := timestr.Normalize(text, []string{"02 Jan 2006 15:04"}, time.Now())
	return strings.TrimSpace(normalized)
}

type airNZEvent struct {
	Label     string // 原始英文 label
	Status    string // 中文标签
	Time      string // 规范化时间
	Station   string
	Flight    string
	Desc      string
	AtStation string // 描述里的 at XXX
	Segment   int    // 该事件来自第几段 Recorded history（0 起，越小越靠前）
}

// airNZParseEvents 从 body 行序列里扫出事件组。结构固定三行：
//
//	label 行 → 描述行（N Pcs W kg Consignment ...）→ 站点时间行（STN•date•time）
//
// 描述/站点时间行缺失时也要保持推进（有些事件没有描述行）。
func airNZParseEvents(lines []string) []airNZEvent {
	events := make([]airNZEvent, 0, 16)
	for i := 0; i < len(lines); i++ {
		if !airNZEventLabelRe.MatchString(lines[i]) {
			continue
		}
		event := airNZEvent{Label: strings.TrimSpace(lines[i])}
		// label 与描述之间可能有一个孤立的 • 分隔行，先跳过
		if i+1 < len(lines) && strings.Trim(lines[i+1], "•· ") == "" {
			i++
		}
		// 下一非空行看是不是描述行
		if i+1 < len(lines) {
			if m := airNZEventDescRe.FindStringSubmatch(lines[i+1]); m != nil {
				event.Desc = strings.TrimSpace(m[1])
				event.Flight = strings.TrimSpace(m[2])
				event.AtStation = strings.TrimSpace(m[3])
				i++
			}
		}
		// 站点时间行
		if i+1 < len(lines) {
			if m := airNZEventTimeRe.FindStringSubmatch(lines[i+1]); m != nil {
				event.Station = m[1]
				event.Time = airNZNormalizeTime(m[2])
				i++
			}
		}
		event.Status = airNZStatusLabel(event.Label)
		if event.Time == "" && event.Label == "" {
			continue
		}
		events = append(events, event)
	}
	return events
}

// airNZBuildRecords 汇总 booking + 全部段事件 → 系统记录。
func airNZBuildRecords(bookings [][]string, events []airNZEvent, lines []string) []map[string]any {
	if len(bookings) == 0 && len(events) == 0 {
		return nil
	}
	flights := make([]string, 0, 4)
	seenFlight := map[string]bool{}
	origin, destination := "", ""
	piecesText := ""

	for _, row := range bookings {
		// From To Flight Status SchedDep SchedArr Pcs Weight
		if len(row) < 8 {
			continue
		}
		if origin == "" {
			origin = strings.ToUpper(strings.TrimSpace(row[0]))
		}
		// 最后一行就是最终目的港；中转站的到达事件不会覆盖它。
		if to := strings.ToUpper(strings.TrimSpace(row[1])); to != "" {
			destination = to
		}
		flight := strings.ToUpper(strings.TrimSpace(row[2]))
		if flight != "" && !seenFlight[flight] {
			seenFlight[flight] = true
			flights = append(flights, flight)
		}
		if piecesText == "" {
			piecesText = strings.TrimSpace(row[6])
		}
	}

	// 汇总行兜底（HKG – YVR / 34 pcs）
	for _, line := range lines {
		if origin == "" || destination == "" {
			if m := airNZRouteRe.FindStringSubmatch(line); m != nil {
				origin = firstNonEmpty(origin, m[1])
				destination = firstNonEmpty(destination, m[2])
			}
		}
		if piecesText == "" {
			if m := airNZPcsRe.FindStringSubmatch(strings.ToLower(line)); m != nil {
				piecesText = m[1]
			}
		}
	}

	milestones := make([]milestone, 0, len(events))
	lastArrival, lastArrivalKind := "", ""
	firstDeparture := ""
	// 状态不能跨段比时间：各站都是当地时间，字符串比较会把「AKL 22:14 起飞」
	// 当成比「YVR 13:57 落地」更晚（2026-12-08 实测）。优先取目的港上的最新事件，
	// 目的港还没事件时取最深一段里最新的那条。
	destinationStatus, destinationStatusTime := "", ""
	deepestSegment, deepestStatus, deepestStatusTime := -1, "", ""
	for _, event := range events {
		station := firstNonEmpty(event.Station, event.AtStation)
		if event.Time != "" {
			milestones = append(milestones, milestone{
				Time:    event.Time,
				Station: station,
				Flight:  event.Flight,
				Event:   event.Status,
				Desc:    firstNonEmpty(event.Desc, event.Label),
			})
		}
		switch strings.ToLower(event.Label) {
		case "departed":
			if event.Time != "" && (firstDeparture == "" || event.Time < firstDeparture) {
				firstDeparture = event.Time
			}
		case "arrived at destination", "received":
			if event.Time == "" {
				continue
			}
			// 中转站的到达/收货（如 AKL 的 RCF）只是过站，不算落地；
			// 只认最终目的港（Booking information 末行的 To）。
			if destination != "" && station != "" && station != destination {
				continue
			}
			if lastArrival == "" || event.Time > lastArrival {
				lastArrival, lastArrivalKind = event.Time, "实际"
			}
			if destination == "" && station != "" {
				destination = station
			}
		case "collected", "delivered":
			if destination == "" && station != "" {
				destination = station
			}
		}
		if event.Status == "" || event.Time == "" {
			continue
		}
		if destination != "" && station == destination {
			if destinationStatusTime == "" || event.Time >= destinationStatusTime {
				destinationStatus, destinationStatusTime = event.Status, event.Time
			}
		}
		switch {
		case event.Segment > deepestSegment:
			deepestSegment, deepestStatus, deepestStatusTime = event.Segment, event.Status, event.Time
		case event.Segment == deepestSegment && (deepestStatusTime == "" || event.Time >= deepestStatusTime):
			deepestStatus, deepestStatusTime = event.Status, event.Time
		}
	}

	// 状态取「目的港最新事件」，其次「最深一段里的最新事件」，
	// 再没有就退回最后一个里程碑。
	status := destinationStatus
	if status == "" {
		status = deepestStatus
	}

	// 还没到最终目的港：用订舱末段计划到达兜底（口径「计划」），
	// 不能拿中转站的到达时间冒充落地（2026-12-07 用户反馈）。
	if lastArrival == "" && len(bookings) > 0 {
		last := bookings[len(bookings)-1]
		if len(last) >= 6 {
			if t := airNZNormalizeTime(last[5]); t != "" {
				lastArrival, lastArrivalKind = t, "计划"
			}
		}
	}
	if status == "" && len(milestones) > 0 {
		status = milestones[len(milestones)-1].Event
	}

	pieces := (*int)(nil)
	if value, err := strconv.Atoi(strings.TrimSpace(piecesText)); err == nil && value > 0 {
		pieces = &value
	}

	record := map[string]any{
		"flight_no":      strings.Join(flights, "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": firstDeparture,
		"arrival_time":   lastArrival,
		"arrival_kind":   lastArrivalKind,
		"status":         status,
		"pieces":         pieces,
		"total_pieces":   pieces,
		"batch_label":    "",
	}
	if firstDeparture != "" {
		record["departure_kind"] = "实际"
	}
	if len(milestones) > 0 {
		record["milestones"] = milestoneMaps(milestones)
	}
	return []map[string]any{record}
}

// airNZAPIPayload 页面自己发的 POST /self-service/api/cargoMultiTrack 响应。
// 一次给出全部航段与每段事件（带时区偏移的当地时间），是落地口径的首选数据源。
type airNZAPIPayload struct {
	IsOK bool `json:"isOK"`
	Data struct {
		TrackingResult struct {
			AWBResults   []airNZAPIResult `json:"awbResults"`
			NotFoundAWBs []string         `json:"notFoundAWBs"`
		} `json:"trackingResult"`
	} `json:"data"`
}

type airNZAPIResult struct {
	AWB     string `json:"awb"`
	Summary struct {
		Origin      string `json:"origin"`
		Destination string `json:"destination"`
		Pieces      int    `json:"pieces"`
	} `json:"shipmentSummary"`
	Segments []airNZAPISegment `json:"segments"`
}

type airNZAPISegment struct {
	Origin      string          `json:"segmentOrigin"`
	Destination string          `json:"segmentDestination"`
	Departure   string          `json:"segmentDepartureDateTime"`
	Arrival     string          `json:"segmentArrivalDateTime"`
	Flight      string          `json:"flightNumber"`
	Status      string          `json:"status"`
	Pieces      int             `json:"noOfPieces"`
	Events      []airNZAPIEvent `json:"events"`
}

type airNZAPIEvent struct {
	Type    string `json:"eventType"`
	Airport string `json:"airportCode"`
	Pieces  int    `json:"noOfPieces"`
	Time    string `json:"applicableDateTime"`
	Flight  string `json:"flightNo"`
	Message string `json:"message"`
}

// airNZAPILocalTime 接口时间「2026-12-07T13:57:00-08:00」→
// 当地时间「2026-12-07 13:57」+ 绝对时刻（跨段比较必须用绝对时刻：
// 各站都是当地时间，直接比字符串会把西飞的段序算反）。
func airNZAPILocalTime(value string) (string, time.Time) {
	text := strings.TrimSpace(value)
	if text == "" {
		return "", time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339, text); err == nil {
		return parsed.Format("2006-01-02 15:04"), parsed
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return parsed.Format("2006-01-02 15:04"), parsed
		}
	}
	return "", time.Time{}
}

// airNZAWBDigits 只留数字，便于比较 086-60431943 / 08660431943 两种写法。
func airNZAWBDigits(value string) string {
	var builder strings.Builder
	for _, char := range value {
		if char >= '0' && char <= '9' {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

// airNZEventTypeStatus 接口 eventType（IATA 报文代码）→ 中文状态。
var airNZEventTypeStatus = map[string]string{
	"RCS": "已收货",
	"MAN": "已配舱",
	"DEP": "已起飞",
	"ARR": "已落地",
	"RCF": "已到港",
	"RCT": "已到港",
	"NFD": "已通知提货",
	"DLV": "已交付",
}

// airNZAPIEventStatus 接口事件的状态文字：先按报文代码翻译，
// 认不出的代码退回描述文字里的关键词，再认不出就保留原始代码（不猜）。
func airNZAPIEventStatus(event airNZAPIEvent) string {
	code := strings.ToUpper(strings.TrimSpace(event.Type))
	if status, ok := airNZEventTypeStatus[code]; ok {
		return status
	}
	text := strings.ToLower(event.Message)
	switch {
	case strings.Contains(text, "arrived"):
		return "已落地"
	case strings.Contains(text, "departed"):
		return "已起飞"
	case strings.Contains(text, "delivered"):
		return "已交付"
	case strings.Contains(text, "collected"), strings.Contains(text, "picked up"):
		return "已提货"
	case strings.Contains(text, "received from shipper"):
		return "已收货"
	case strings.Contains(text, "manifested"):
		return "已配舱"
	case strings.Contains(text, "notif"):
		return "已通知提货"
	case strings.Contains(text, "received"):
		return "已到港"
	}
	return code
}

// airNZAPIDesc 接口 message 去掉件数前缀和尾部的报文片段：
// 「37 Pcs 780.00 kg Consignment arrived on flight NZ0024 at YVR~YVR~...」
// →「Consignment arrived on flight NZ0024 at YVR」。
func airNZAPIDesc(message string) string {
	text := strings.TrimSpace(strings.SplitN(strings.TrimSpace(message), "~", 2)[0])
	if index := strings.Index(strings.ToLower(text), "consignment"); index >= 0 {
		return strings.TrimSpace(text[index:])
	}
	return text
}

// airNZBuildRecordsFromAPI 用接口数据生成整票一条记录（覆盖全部航段）。
//
// 返回值：
//   - records 非空：拿到这张单的轨迹；
//   - records 为空且 notFound：接口明确说没有这张单；
//   - records 为空且 !notFound：接口有响应但对不上这张单，交给 DOM 兜底。
func airNZBuildRecordsFromAPI(payload airNZAPIPayload, awb string) ([]map[string]any, bool) {
	wanted := airNZAWBDigits(awb)
	// 页面明确列出「不存在的单」时先判无单。
	for _, missing := range payload.Data.TrackingResult.NotFoundAWBs {
		if airNZAWBDigits(missing) == wanted {
			return nil, true
		}
	}
	results := payload.Data.TrackingResult.AWBResults
	if len(results) == 0 {
		return nil, true
	}
	var result airNZAPIResult
	found := false
	for _, item := range results {
		if airNZAWBDigits(item.AWB) == wanted {
			result, found = item, true
			break
		}
	}
	if !found {
		// 响应里没有这张单（例如页面还停在上一次查询上）：交给 DOM 兜底，
		// 不在这里判「无单」。
		return nil, false
	}
	if len(result.Segments) == 0 {
		return nil, false
	}

	segments := result.Segments
	origin := strings.ToUpper(strings.TrimSpace(result.Summary.Origin))
	destination := strings.ToUpper(strings.TrimSpace(result.Summary.Destination))
	if origin == "" {
		origin = strings.ToUpper(strings.TrimSpace(segments[0].Origin))
	}
	if destination == "" {
		destination = strings.ToUpper(strings.TrimSpace(segments[len(segments)-1].Destination))
	}
	flights := make([]string, 0, len(segments))
	seenFlight := map[string]bool{}
	for _, segment := range segments {
		flight := strings.ToUpper(strings.TrimSpace(segment.Flight))
		if flight == "" || seenFlight[flight] {
			continue
		}
		seenFlight[flight] = true
		flights = append(flights, flight)
	}

	type timedEvent struct {
		event   airNZAPIEvent
		time    string
		instant time.Time
	}
	timed := make([]timedEvent, 0, 16)
	for _, segment := range segments {
		for _, event := range segment.Events {
			local, instant := airNZAPILocalTime(event.Time)
			if local == "" || instant.IsZero() {
				continue
			}
			if strings.TrimSpace(event.Flight) == "" {
				event.Flight = segment.Flight
			}
			if strings.TrimSpace(event.Airport) == "" {
				event.Airport = segment.Destination
			}
			timed = append(timed, timedEvent{event: event, time: local, instant: instant})
		}
	}
	if len(timed) == 0 {
		return nil, false
	}

	// 起飞 = 最早的一次 DEP（首程离港，与 DOM 口径一致）。
	firstDeparture := ""
	var firstDepartureInstant time.Time
	for _, item := range timed {
		if strings.ToUpper(strings.TrimSpace(item.event.Type)) != "DEP" {
			continue
		}
		if firstDeparture == "" || item.instant.Before(firstDepartureInstant) {
			firstDeparture, firstDepartureInstant = item.time, item.instant
		}
	}

	// 落地只认最终目的港的到达事件（ARR / RCF）；分批分几趟飞时取最晚的那次，
	// 整票到齐才算落地。中转站（如 AKL）的到达不算落地。
	lastArrival, lastArrivalKind := "", ""
	var lastArrivalInstant time.Time
	for _, item := range timed {
		if destination != "" && !strings.EqualFold(strings.TrimSpace(item.event.Airport), destination) {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(item.event.Type)) {
		case "ARR", "RCF":
			if lastArrival == "" || item.instant.After(lastArrivalInstant) {
				lastArrival, lastArrivalKind, lastArrivalInstant = item.time, "实际", item.instant
			}
		}
	}
	if lastArrival == "" {
		// 还在途：用最后一段的计划到达兜底，不拿中转站的到达冒充落地。
		for index := len(segments) - 1; index >= 0; index-- {
			segment := segments[index]
			if destination != "" && !strings.EqualFold(strings.TrimSpace(segment.Destination), destination) {
				continue
			}
			if local, _ := airNZAPILocalTime(segment.Arrival); local != "" {
				lastArrival, lastArrivalKind = local, "计划"
				break
			}
		}
	}

	// 状态 = 绝对时刻最新的那条事件（接口带时区偏移，所以这里跨段比是准的）。
	status := ""
	var statusInstant time.Time
	for _, item := range timed {
		label := airNZAPIEventStatus(item.event)
		if label == "" {
			continue
		}
		if status == "" || item.instant.After(statusInstant) {
			status, statusInstant = label, item.instant
		}
	}

	// 里程碑按绝对时刻升序（页面按段给事件，跨段顺序不可靠）。
	sorted := append([]timedEvent{}, timed...)
	sort.SliceStable(sorted, func(left, right int) bool {
		return sorted[left].instant.Before(sorted[right].instant)
	})
	milestones := make([]milestone, 0, len(sorted))
	for _, item := range sorted {
		milestones = append(milestones, milestone{
			Time:    item.time,
			Station: strings.ToUpper(strings.TrimSpace(item.event.Airport)),
			Flight:  strings.ToUpper(strings.TrimSpace(item.event.Flight)),
			Event:   airNZAPIEventStatus(item.event),
			Desc:    airNZAPIDesc(item.event.Message),
			Pieces:  item.event.Pieces,
		})
	}

	pieces := (*int)(nil)
	if value := result.Summary.Pieces; value > 0 {
		pieces = &value
	}

	record := map[string]any{
		"flight_no":      strings.Join(flights, "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": firstDeparture,
		"arrival_time":   lastArrival,
		"arrival_kind":   lastArrivalKind,
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
	}
	if firstDeparture != "" {
		record["departure_kind"] = "实际"
	}
	if len(milestones) > 0 {
		record["milestones"] = milestoneMaps(milestones)
	}
	return []map[string]any{record}, false
}

// airNZCaptureAPI 订阅页面自己发的 cargoMultiTrack 响应体。
//
// 返回的闭包等到响应（或超时）后给出最近一次的响应体；空串表示这次没抓到。
// 页面在带 awb 参数导航、hydration 完成后就会发这个请求，所以订阅必须赶在导航前。
func airNZCaptureAPI(page *rod.Page) func(time.Duration) string {
	var mu sync.Mutex
	body := ""
	// Network 域打开后才有 Network.responseReceived 事件。
	_ = (proto.NetworkEnable{}).Call(page)
	go page.EachEvent(func(event *proto.NetworkResponseReceived) {
		if event == nil || !strings.Contains(event.Response.URL, "cargoMultiTrack") {
			return
		}
		for attempt := 0; attempt < 3; attempt++ {
			result, err := (proto.NetworkGetResponseBody{RequestID: event.RequestID}).Call(page)
			if err == nil && result != nil && strings.TrimSpace(result.Body) != "" {
				payload := result.Body
				if result.Base64Encoded {
					if decoded, decodeErr := base64.StdEncoding.DecodeString(payload); decodeErr == nil {
						payload = string(decoded)
					}
				}
				mu.Lock()
				body = payload
				mu.Unlock()
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
	})()
	return func(wait time.Duration) string {
		deadline := time.Now().Add(wait)
		for {
			mu.Lock()
			value := body
			mu.Unlock()
			if strings.TrimSpace(value) != "" {
				return value
			}
			if time.Now().After(deadline) {
				return ""
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
}

// airNZSelectSegment 切换到第 index 个段标签，等到它变成选中态（最多 3 秒）。
// 返回标签文字；切换失败返回空串（调用方跳过这一段，不能拿第一段冒充整票）。
func airNZSelectSegment(page *rod.Page, index int) string {
	value, err := page.Eval(airNZSelectTabJS, index)
	if err != nil {
		return ""
	}
	label := strings.TrimSpace(value.Value.Str())
	if label == "" {
		return ""
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		active, activeErr := page.Eval(airNZActiveTabJS)
		if activeErr == nil && strings.TrimSpace(active.Value.Str()) == label {
			// 选中态和列表是同一次 React 提交，留一点余量再让调用方读行。
			time.Sleep(300 * time.Millisecond)
			return label
		}
		if time.Now().After(deadline) {
			return ""
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Fetch 查询一个运单。
func (a *AirNZAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if len(strings.TrimSpace(serial)) != 8 || !isAllDigitsASCII(serial) {
		return nil, Errorf("新西兰航空提单号格式不合法：%s（应为 086-XXXXXXXX）", awb)
	}
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	settings := config.Get()

	headless := settings.BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}
	profile := firstNonEmpty(anyval.AsString(request["profile_dir"]), "data/browser/airnz")
	attempts := 6
	if parsed, ok := anyval.Int(request["attempts"]); ok && parsed > 0 {
		attempts = parsed
	}
	perAttempt := 25 * time.Second
	if parsed, ok := anyval.Float(request["timeout"]); ok && parsed > 0 {
		perAttempt = time.Duration(parsed * float64(time.Second))
	}

	target := fmt.Sprintf("%s?awb=%s-%s", AirNZTrackingUI, prefix, serial)
	if configured := strings.TrimSpace(anyval.AsString(request["page_url"])); configured != "" {
		base := Render(configured, rule, awb)
		if !strings.Contains(base, "awb=") {
			separator := "?"
			if strings.Contains(base, "?") {
				separator = "&"
			}
			base += separator + "awb=" + prefix + "-" + serial
		}
		target = base
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	browser, err := a.ensureBrowser(headless, profile, resolveProxy(request))
	if err != nil {
		return nil, err
	}

	lastReason := "页面未渲染"
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, Errorf("新西兰航空查询已超时（已尝试 %d 次）", attempt-1)
		}
		page, err := browser.Page(proto.TargetCreateTarget{})
		if err != nil {
			return nil, Errorf("打开浏览器页面失败：%v", err)
		}
		result, fetchErr := a.fetchOnce(page, awb, target, perAttempt)
		_ = page.Close()
		if fetchErr == nil {
			return result, nil
		}
		// 无单/格式错误不重试
		if adapterErr, ok := fetchErr.(*AdapterError); ok && adapterErr.Message == airNZNotFoundSignal {
			return nil, NoDataf("新西兰航空未查到该运单：%s（该前缀单据可能不存在或已过期）", awb)
		}
		lastReason = fetchErr.Error()
		sleepWithContext(ctx, time.Duration(1500*attempt)*time.Millisecond)
	}
	return nil, &AdapterError{Message: fmt.Sprintf("新西兰航空查询失败（WAF 拦截 %d 次，最后原因：%s）。请稍后重试，或手动核查：%s",
		attempts, lastReason, target)}
}

const airNZNotFoundSignal = "__not_found__"

// fetchOnce 单次打开并读取；页面关掉由调用方负责。
func (a *AirNZAdapter) fetchOnce(page *rod.Page, awb, target string, perAttempt time.Duration) (*FetchResult, error) {
	page = page.Timeout(perAttempt + 10*time.Second)
	// 订阅接口响应要赶在导航之前：页面 hydration 后马上就会发请求。
	waitAPI := airNZCaptureAPI(page)
	// 先访问 widget（实测总放行），一是拿站点 Cookie / WAF token 预热会话，
	// 二是让 TLS+JS 指纹在真实页面上留痕，再站内导航到跟踪页放行率明显提高。
	widgetURL := "https://www.airnewzealandcargo.com/self-service/widget?locale=en-NZ"
	if err := page.Navigate(widgetURL); err == nil {
		_ = page.WaitLoad()
		sleepWithContext(page.GetContext(), 1500*time.Millisecond)
	}
	if err := page.Navigate(target); err != nil {
		return nil, fmt.Errorf("导航失败: %v", err)
	}
	_ = page.WaitLoad()

	// 等页面状态明确：ready / blocked / notFound，最长 20 秒。
	// 静默挑战（AWS WAF JS challenge）会自己 reload 放行，见到挑战页先原地等一轮，
	// 确认还是挑战页才算本次失败。
	deadline := time.Now().Add(20 * time.Second)
	var state struct {
		Blocked  bool `json:"blocked"`
		Ready    bool `json:"ready"`
		NotFound bool `json:"notFound"`
	}
	blockedWaited := false
	for {
		v, err := page.Eval(airNZPageStateJS)
		if err == nil {
			if encoded, _ := json.Marshal(v.Value); encoded != nil {
				_ = json.Unmarshal(encoded, &state)
			}
			if state.Blocked && !blockedWaited {
				// 给自动挑战一次机会
				blockedWaited = true
				deadline = time.Now().Add(15 * time.Second)
				sleepWithContext(page.GetContext(), 5*time.Second)
				continue
			}
			if state.Blocked {
				return nil, fmt.Errorf("被 WAF 挑战页拦截")
			}
			if state.Ready {
				break
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("页面状态未知（title=%v）", safeTitle(page))
		}
		sleepWithContext(page.GetContext(), 800*time.Millisecond)
	}

	// 有 Booking information 表格才算真渲染。URL 带 awb 时页面会自动发查询
	// XHR，给最长 10 秒宽限；期间明确报无记录就提前结束。
	deadline = time.Now().Add(10 * time.Second)
	rendered := false
	for {
		if a.hasElement(page, "table") {
			rendered = true
			break
		}
		v, err := page.Eval(airNZPageStateJS)
		if err == nil {
			if encoded, _ := json.Marshal(v.Value); encoded != nil {
				_ = json.Unmarshal(encoded, &state)
			}
		}
		if state.NotFound {
			return nil, &AdapterError{Message: airNZNotFoundSignal}
		}
		if time.Now().After(deadline) {
			break
		}
		sleepWithContext(page.GetContext(), 900*time.Millisecond)
	}
	if !rendered {
		// 空表单也可能就是「查无此单」，交给上层按失败重试或人工核查
		return nil, fmt.Errorf("结果区未渲染（可能无此单）")
	}

	// 接口优先：cargoMultiTrack 一次给出全部航段。DOM 的 Recorded history 默认
	// 只展开第一段，只读 DOM 会把中转站（如 AKL）的到达当成落地
	// （2026-12-08 用户反馈 086-60431943/60431954）。接口通常比 Booking 表先到，
	// 这里只等一小会儿，抓不到就走下面的 DOM 兜底。
	if body := waitAPI(3 * time.Second); body != "" {
		var payload airNZAPIPayload
		if err := json.Unmarshal([]byte(body), &payload); err == nil && payload.IsOK {
			if records, notFound := airNZBuildRecordsFromAPI(payload, awb); len(records) > 0 {
				return &FetchResult{URL: target, StatusCode: 200, Records: records}, nil
			} else if notFound {
				return nil, &AdapterError{Message: airNZNotFoundSignal}
			}
		}
	}

	// 没抓到接口才退回 DOM：逐段点标签，把每段的 Recorded history 都读一遍。
	type airNZSegment struct {
		Label string  `json:"label"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	type airNZPayload struct {
		Bookings [][]string     `json:"bookings"`
		Lines    []string       `json:"lines"`
		Segments []airNZSegment `json:"segments"`
	}

	var allEvents []airNZEvent
	seenEvent := map[string]bool{}
	readPayload := func() (airNZPayload, error) {
		var payload airNZPayload
		v, err := page.Eval(airNZExtractJS)
		if err != nil {
			return payload, err
		}
		if encoded, err := json.Marshal(v.Value); err == nil {
			_ = json.Unmarshal(encoded, &payload)
		}
		return payload, nil
	}
	collect := func(payload airNZPayload, segment int) {
		for _, event := range airNZParseEvents(payload.Lines) {
			key := event.Label + "|" + event.Time + "|" + event.Station
			if seenEvent[key] {
				continue
			}
			seenEvent[key] = true
			event.Segment = segment
			allEvents = append(allEvents, event)
		}
	}

	firstPayload, err := readPayload()
	if err != nil {
		return nil, fmt.Errorf("读取结果失败: %v", err)
	}
	collect(firstPayload, 0)

	// 段标签是 [role=tab] 的 button（默认选中第一段）；逐个切换把其余段读完。
	tabCount := 0
	if value, err := page.Eval(airNZTabCountJS); err == nil {
		tabCount = int(value.Value.Num())
	}
	if tabCount == 0 {
		tabCount = len(firstPayload.Segments)
	}
	for index := 1; index < tabCount; index++ {
		if airNZSelectSegment(page, index) == "" {
			continue
		}
		if payload, err := readPayload(); err == nil {
			collect(payload, index)
		}
	}

	records := airNZBuildRecords(firstPayload.Bookings, allEvents, firstPayload.Lines)
	if len(records) == 0 {
		return nil, fmt.Errorf("结果区已渲染但未解析出事件（可能单号不存在）")
	}
	return &FetchResult{
		URL:        target,
		StatusCode: 200,
		Records:    records,
	}, nil
}

func (a *AirNZAdapter) hasElement(page *rod.Page, selector string) bool {
	_, err := page.Timeout(2 * time.Second).Element(selector)
	return err == nil
}

func safeTitle(page *rod.Page) string {
	info, err := page.Info()
	if err != nil {
		return "?"
	}
	return info.Title
}
