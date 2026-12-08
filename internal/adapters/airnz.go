package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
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
// 所以适配器的打法是：**带参导航 + 封锁页重试**（最多 attempts 次），渲染成功后
// 读取 DOM。Recorded history 默认只展开第一段，后续航段要点击「XXX-YYY」段标签
// 才切换（React 合成事件，JS element.click 无效，必须用 CDP 真实鼠标事件，
// Element.Click / Mouse 走的正是 trusted 事件，实测可用）。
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
//   - segments：航段标签（HKG-AKL 之类叶子节点）及其屏幕坐标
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
		if len(row) >= 8 {
			if origin == "" {
				origin = strings.ToUpper(strings.TrimSpace(row[0]))
			}
			destination = strings.ToUpper(strings.TrimSpace(row[1]))
			flight := strings.ToUpper(strings.TrimSpace(row[2]))
			if flight != "" && !seenFlight[flight] {
				seenFlight[flight] = true
				flights = append(flights, flight)
			}
			if piecesText == "" {
				piecesText = strings.TrimSpace(row[6])
			}
		}
	}

	// 汇总行兜底（HKG – YVR / 34 pcs）
	for _, line := range lines {
		if origin == "" {
			if m := airNZRouteRe.FindStringSubmatch(line); m != nil {
				origin, destination = m[1], m[2]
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
	firstDeparture, firstDepartureKind := "", ""
	status, statusTime := "", ""
	// 页面 Recorded history 默认 Newest 排序，但多段合并后顺序不可靠：
	// 起飞取最早、落地取最晚、状态取时间最新，全部按规范化时间比较。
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
				firstDeparture, firstDepartureKind = event.Time, "实际"
			}
		case "arrived at destination":
			if event.Time != "" && (lastArrival == "" || event.Time > lastArrival) {
				lastArrival, lastArrivalKind = event.Time, "实际"
				if station != "" {
					destination = station
				}
			}
		case "received":
			// 中转站的 Received（RCF）只是过站，不算落地；只认最终目的站的
			// （2026-12-07 用户反馈：还没到最终港就显示了中转落地时间）。
			if destination != "" && station != "" && station != destination {
				break
			}
			if event.Time != "" && (lastArrival == "" || event.Time > lastArrival) {
				lastArrival, lastArrivalKind = event.Time, "实际"
				if station != "" {
					destination = station
				}
			}
		case "collected", "delivered":
			if event.Time != "" {
				destination = station
			}
		}
		if event.Status != "" && event.Time != "" && event.Time >= statusTime {
			statusTime = event.Time
			status = event.Status
		}
	}

	// booking 表里的计划到达时间兜底（最后一段 Scheduled Arrival）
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
		"batch_label":    "",
	}
	if firstDepartureKind != "" {
		record["departure_kind"] = firstDepartureKind
	}
	if len(milestones) > 0 {
		record["milestones"] = milestoneMaps(milestones)
	}
	return []map[string]any{record}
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
		result, fetchErr := a.fetchOnce(page, target, perAttempt)
		_ = page.Close()
		if fetchErr == nil {
			return result, nil
		}
		// 无单/格式错误不重试
		if adapterErr, ok := fetchErr.(*AdapterError); ok && adapterErr.Message == airNZNotFoundSignal {
			return nil, Errorf("新西兰航空未查到该运单：%s（该前缀单据可能不存在或已过期）", awb)
		}
		lastReason = fetchErr.Error()
		sleepWithContext(ctx, time.Duration(1500*attempt)*time.Millisecond)
	}
	return nil, &AdapterError{Message: fmt.Sprintf("新西兰航空查询失败（WAF 拦截 %d 次，最后原因：%s）。请稍后重试，或手动核查：%s",
		attempts, lastReason, target)}
}

const airNZNotFoundSignal = "__not_found__"

// fetchOnce 单次打开并读取；页面关掉由调用方负责。
func (a *AirNZAdapter) fetchOnce(page *rod.Page, target string, perAttempt time.Duration) (*FetchResult, error) {
	page = page.Timeout(perAttempt + 10*time.Second)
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

	// 逐段展开：先读第一段，再依次点击其余段标签读各自的 Recorded history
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
	collect := func(payload airNZPayload) {
		for _, event := range airNZParseEvents(payload.Lines) {
			key := event.Label + "|" + event.Time + "|" + event.Station
			if seenEvent[key] {
				continue
			}
			seenEvent[key] = true
			allEvents = append(allEvents, event)
		}
	}

	firstPayload, err := readPayload()
	if err != nil {
		return nil, fmt.Errorf("读取结果失败: %v", err)
	}
	collect(firstPayload)

	for _, seg := range firstPayload.Segments {
		// 真实鼠标事件点击段标签（React 不吃 DOM click），点前先滚进视口
		if err := a.clickSegment(page, seg.Label); err != nil {
			continue
		}
		sleepWithContext(page.GetContext(), 1200*time.Millisecond)
		if payload, err := readPayload(); err == nil {
			collect(payload)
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

// airNZScrollToLabelJS 把指定段标签滚进视口，返回新中心坐标（Promise 等 250ms 布局稳定）。
const airNZScrollToLabelJS = `function (label) {
  let best = null;
  for (const el of document.querySelectorAll('*')) {
    if (el.children.length !== 0) continue;
    if ((el.textContent || '').trim() !== label) continue;
    const r = el.getBoundingClientRect();
    if (r.width > 0 && r.height > 0) { best = el; break; }
  }
  if (!best) return null;
  best.scrollIntoView({ block: 'center' });
  return new Promise(res => setTimeout(() => {
    const r = best.getBoundingClientRect();
    res(JSON.stringify({ x: r.x + r.width / 2, y: r.y + r.height / 2 }));
  }, 250));
}`

// clickSegment 真实鼠标事件点击段标签（React 不吃 DOM click，CDP 鼠标事件实测有效）。
func (a *AirNZAdapter) clickSegment(page *rod.Page, label string) error {
	v, err := page.Eval(airNZScrollToLabelJS, label)
	if err != nil {
		return fmt.Errorf("定位段标签 %s 失败: %v", label, err)
	}
	// JS 返回 JSON.stringify 后的字符串或 null，需要两次解码
	encoded, err := json.Marshal(v.Value)
	if err != nil || string(encoded) == "null" {
		return fmt.Errorf("页面上找不到段标签 %s", label)
	}
	var raw string
	_ = json.Unmarshal(encoded, &raw)
	var point struct{ X, Y float64 }
	if err := json.Unmarshal([]byte(raw), &point); err != nil {
		return fmt.Errorf("段标签 %s 坐标解析失败", label)
	}
	_ = page.Mouse.MoveLinear(proto.Point{X: point.X, Y: point.Y}, 1)
	_ = page.Mouse.Down(proto.InputMouseButtonLeft, 1)
	_ = page.Mouse.Up(proto.InputMouseButtonLeft, 1)
	return nil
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
