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

// 土耳其航空货运（Turkish Cargo，运单号前缀 235）追踪适配器。
//
// track-trace.com/aircargo 把 235 路由到 https://www.turkishcargo.com/en/cargo-tracking，
// 该站点是 Next.js SPA + **PerimeterX（Human）人机校验**：
//
//	POST /api/proxy/onlineServices/shipmentTracking
//
// 不带有效 _px3 Cookie 时一律 403（返回 PX 的 blockScript），纯 HTTP 无法绕过，
// 所以这里用**有头浏览器**（rod + 本机 Chrome）打开带参地址，让页面自己完成校验后
// 再解析渲染出来的 DOM：
//
//	https://www.turkishcargo.com/en/cargo-tracking?awbPrefix=235&awbNumber=99368544
//
// PX 判定不稳定（同一台机器有头浏览器也可能偶发 403），所以适配器会：先点掉
// Cookie 横幅、做少量鼠标移动/滚动“养”一下会话，然后最多重试 request.attempts 次
// （默认 4 次），直到出现「Status History」表格为止。
//
// 浏览器配置建议：该项目默认 BROWSER_HEADLESS=0（有头），土耳其这条规则也显式
// 写 headless=false；无头模式被 PX 稳定拦截。
const (
	TurkishBase       = "https://www.turkishcargo.com"
	TurkishTrackingUI = TurkishBase + "/en/cargo-tracking"
)

// TurkishAdapter 浏览器适配器（需要本机 Chrome/Edge）。
type TurkishAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	headless bool
	profile  string
}

// NewTurkishAdapter 构造适配器。
func NewTurkishAdapter() *TurkishAdapter { return &TurkishAdapter{} }

func (a *TurkishAdapter) Close() {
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

// ensureBrowser 惰性启动浏览器；headless / profile 变化时重启。
func (a *TurkishAdapter) ensureBrowser(headless bool, profile, proxy string) (*rod.Browser, error) {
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
		// 浏览器进程可能已被外部关闭，探活失败就重启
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

// turkishPayload 从页面 DOM 抽出来的原始结构。
type turkishPayload struct {
	Summary  turkishSummary `json:"summary"`
	Rows     [][]string     `json:"rows"`
	NotFound bool           `json:"notFound"`
}

type turkishSummary struct {
	Status     string `json:"status"`
	StatusTime string `json:"statusTime"`
	From       string `json:"from"`
	To         string `json:"to"`
	Pieces     string `json:"pieces"`
	Weight     string `json:"weight"`
	Volume     string `json:"volume"`
}

// turkishExtractJS 读取结果卡片；页面结构是 MUI 组件（类名稳定）。
const turkishExtractJS = `() => {
  const text = (el) => (el ? (el.innerText || '').trim() : '');
  const table = document.querySelector('.CargoStatusHistoryCard table');
  const rows = [];
  if (table) {
    const body = table.querySelector('tbody');
    if (body) {
      for (const tr of body.querySelectorAll('tr')) {
        const cells = [...tr.querySelectorAll('td')].map(td => text(td).replace(/\s+/g, ' '));
        if (cells.length) rows.push(cells);
      }
    }
  }
  const card = document.querySelector('.CargoStatusHistoryCard');
  // 顶部概览：状态、状态时间、起运/目的站、件数/重量/体积
  const all = (card ? card.parentElement : document.body) || document.body;
  const lines = (all.innerText || '').split('\n').map(s => s.trim()).filter(Boolean);
  const pick = (pattern) => { const hit = lines.find(l => pattern.test(l)); return hit || ''; };
  const summary = {
    status: pick(/^(Delivered|In Transit|Arrived|Departed|Accepted|Booked|Notified)/i),
    statusTime: pick(/^\d{1,2}\s+[A-Z][a-z]{2}\s+\d{4}\s+\d{1,2}:\d{2}$/),
    from: pick(/^From$/i),
    to: pick(/^To$/i),
    pieces: pick(/^\d+\s*piece\(s\)$/i),
    weight: pick(/^[\d.]+\s*kg$/i),
    volume: pick(/^[\d.]+\s*m3$/i)
  };
  const fromIdx = lines.findIndex(l => /^From$/i.test(l));
  const toIdx = lines.findIndex(l => /^To$/i.test(l));
  if (fromIdx >= 0) summary.from = lines[fromIdx + 1] || '';
  if (toIdx >= 0) summary.to = lines[toIdx + 1] || '';
  const notFound = /not found|no record|keine|bulunamad/i.test(document.body.innerText || '');
  return { summary: summary, rows: rows, notFound: notFound };
}`

// turkishHumanize 模拟一点人类行为，提升 PX 评分（点 Cookie 横幅、移动鼠标、滚动）。
func turkishHumanize(page *rod.Page) {
	// 接受 Cookie 横幅（用 JS 找按钮，避免 CSS 选择器不支持 :has-text 而白等超时）
	_, _ = page.Eval(`(() => {
  const btn = Array.from(document.querySelectorAll('button,a')).find(
    (el) => /^(accept all|accept|kabul et|kabul|alle akzeptieren)$/i.test((el.innerText || '').trim()));
  if (btn) { btn.click(); return 'accepted'; }
  return 'none';
})()`)
	_ = page.Mouse.MoveLinear(proto.Point{X: 420, Y: 360}, 12)
	sleepWithContext(page.GetContext(), 300*time.Millisecond)
	_ = page.Mouse.MoveLinear(proto.Point{X: 640, Y: 520}, 18)
	sleepWithContext(page.GetContext(), 300*time.Millisecond)
	_ = page.Mouse.MoveLinear(proto.Point{X: 900, Y: 300}, 10)
	_, _ = page.Eval(`window.scrollBy(0, 500)`)
	sleepWithContext(page.GetContext(), 500*time.Millisecond)
	_, _ = page.Eval(`window.scrollBy(0, -260)`)
}

// turkishWaitResults 等待结果表出现（返回是否出现）。
func turkishWaitResults(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := page.Timeout(2 * time.Second).Element(".CargoStatusHistoryCard table"); err == nil {
			return true
		}
		sleepWithContext(page.GetContext(), 800*time.Millisecond)
	}
	return false
}

// turkishNormalizeTime 把 14.11.2026 22:01 / 15 Nov 2026 12:21 规范成 2026-11-14 22:01。
func turkishNormalizeTime(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	normalized, _ := timestr.Normalize(text, []string{"02.01.2006 15:04", "02 Jan 2006 15:04"}, time.Now())
	return strings.TrimSpace(normalized)
}

// turkishStationCode 从概览的 To/From 文本里抽 3 位站码（如 "Toronto (YYZ)" → YYZ）。
// 抽不出（纯城市名）返回空串，调用方退回历史表推断。
var turkishStationCodeRe = regexp.MustCompile(`(?:^|[^A-Z])([A-Z]{3})(?:[^A-Z]|$)`)

func turkishStationCode(text string) string {
	matches := turkishStationCodeRe.FindAllStringSubmatch(strings.ToUpper(strings.TrimSpace(text)), -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1][1]
}

var turkishStatusLabels = map[string]string{
	"BKD": "已订舱",
	"RCS": "已收货",
	"DEP": "已起飞",
	"ARR": "已落地",
	"RCF": "已到港",
	"NFD": "已通知提货",
	"DLV": "已交付",
}

// turkishStatusFromDescription 页面上的英文描述转中文。
func turkishStatusFromDescription(description string) string {
	text := strings.ToLower(strings.TrimSpace(description))
	switch {
	case strings.Contains(text, "delivered"):
		return "已交付"
	case strings.Contains(text, "notified for delivery"):
		return "已通知提货"
	case strings.Contains(text, "arrived"):
		return "已落地"
	case strings.Contains(text, "received from flight"):
		return "已到港"
	case strings.Contains(text, "departed"):
		return "已起飞"
	case strings.Contains(text, "accepted"):
		return "已收货"
	case strings.Contains(text, "booked"):
		return "已订舱"
	}
	return strings.TrimSpace(description)
}

// turkishBuildRecords 把状态历史表转成系统记录。
//
// 表头（页面固定 9 列）：Status / Description / Station / Flight no /
// Planned pieces/weight / Actual pieces / weight / Actual time / ETA / ETD
func turkishBuildRecords(payload turkishPayload) []map[string]any {
	if len(payload.Rows) == 0 {
		return nil
	}
	flights := make([]string, 0, 4)
	seenFlight := map[string]bool{}
	milestones := make([]milestone, 0, len(payload.Rows))
	piecesText := ""

	origin, destination := "", ""
	// 页面概览的 To 是最终目的站：优先采用。多程票（如 CAN→IST→YYZ）里
	// 中转站 IST 的 ARR/RCF 也会出现在历史表里，不能让它抢走落地时间
	// （2026-12-07 用户反馈：086/235 把中转落地当成了最终落地）。
	summaryDestination := turkishStationCode(payload.Summary.To)
	if summaryDestination != "" {
		destination = summaryDestination
	}
	firstDeparture, firstDepartureKind := "", ""
	// 到港候选（ARR/RCF 行）：中转站的记录先收着，最后只认最终目的站那条。
	type turkishArrival struct {
		station string
		actual  string
		eta     string
	}
	arrivals := make([]turkishArrival, 0, 4)
	departures := make([]turkishArrival, 0, 4)
	status := ""
	// 在途票没有 ARR/RCF 行时，用最深一段航班自带的 ETA 兜底（订舱/起飞行同样带该段到达时刻）。
	etaArrival, etaStation := "", ""

	for _, row := range payload.Rows {
		action := strings.ToUpper(strings.TrimSpace(cell(row, 0)))
		description := strings.TrimSpace(cell(row, 1))
		station := strings.ToUpper(strings.TrimSpace(cell(row, 2)))
		flight := strings.ToUpper(strings.TrimSpace(cell(row, 3)))
		actualTime := turkishNormalizeTime(cell(row, 6))
		eta := turkishNormalizeTime(cell(row, 7))
		etd := turkishNormalizeTime(cell(row, 8))
		if flight != "" && eta != "" {
			etaArrival, etaStation = eta, station
		}
		if piecesText == "" {
			// 「Actual pieces / weight」列形如 6 / 171 kg（未收货时是 - / - kg）
			if actual := strings.TrimSpace(cell(row, 5)); actual != "" {
				if head, _, ok := strings.Cut(actual, "/"); ok {
					if value, err := strconv.Atoi(strings.TrimSpace(head)); err == nil && value > 0 {
						piecesText = strconv.Itoa(value)
					}
				}
			}
		}

		if flight != "" && !seenFlight[flight] {
			seenFlight[flight] = true
			flights = append(flights, flight)
		}
		label := firstNonEmpty(turkishStatusLabels[action], turkishStatusFromDescription(description), action)

		eventTime := actualTime
		if eventTime == "" {
			eventTime = firstNonEmpty(eta, etd)
		}
		if eventTime != "" {
			milestones = append(milestones, milestone{
				Time:    eventTime,
				Station: station,
				Flight:  flight,
				Event:   label,
				Desc:    description,
			})
		}

		switch action {
		case "RCS":
			if origin == "" {
				origin = station
			}
		case "DEP":
			if station != "" {
				departures = append(departures, turkishArrival{station: station, actual: actualTime})
			}
			if firstDeparture == "" {
				firstDeparture = firstNonEmpty(actualTime, etd)
				firstDepartureKind = "实际"
				if actualTime == "" && etd != "" {
					firstDepartureKind = "计划"
				}
			}
		case "ARR", "RCF":
			// 概览的 To（最终目的站）优先；没有时才用最后一条 ARR/RCF 的站点推断。
			if station != "" && summaryDestination == "" {
				destination = station
			}
			arrivals = append(arrivals, turkishArrival{station: station, actual: actualTime, eta: eta})
		case "DLV":
			if station != "" && destination == "" {
				destination = station
			}
		}
		if label != "" {
			status = label
		}
	}

	if len(milestones) == 0 && len(flights) == 0 {
		return nil
	}
	// 落地时间只认最终目的站那条 ARR/RCF：中转站的到港（如 IST 的 RCF）
	// 不算落地。取该站最后一条候选（时间最新的），有实际用实际，否则用该行的 ETA。
	lastArrival, lastArrivalKind := "", ""
	for _, item := range arrivals {
		if item.station != destination {
			continue
		}
		if arrival := firstNonEmpty(item.actual, item.eta); arrival != "" {
			lastArrival = arrival
			lastArrivalKind = "实际"
			if item.actual == "" {
				lastArrivalKind = "预计"
			}
		}
	}
	// 概览拿不到 To 时：该站到港之后又有 DEP（货已离开），说明只是中转过站，
	// 这条到港不能当落地——丢弃，走最深一段 ETA 的预计兜底。
	if lastArrival != "" && lastArrivalKind == "实际" {
		for _, item := range departures {
			if item.station == destination && item.actual > lastArrival {
				lastArrival, lastArrivalKind = "", ""
				break
			}
		}
	}
	// 还没有任何到达记录（在途/已订舱）：用最深一段的 ETA 作为预计落地时间。
	if lastArrival == "" && etaArrival != "" {
		lastArrival = etaArrival
		lastArrivalKind = "预计"
		// 概览没有给最终目的站时，跟着最深一段走（中转 RCF 抢占的 destination 也纠正回来）。
		if summaryDestination == "" || destination == "" {
			destination = etaStation
		}
	}
	if origin == "" && len(milestones) > 0 {
		origin = milestones[0].Station
	}
	if destination == "" && len(milestones) > 0 {
		destination = milestones[len(milestones)-1].Station
	}
	if status == "" && len(milestones) > 0 {
		status = milestones[len(milestones)-1].Event
	}

	pieces := (*int)(nil)
	piecesSource := firstNonEmpty(piecesText, strings.TrimSpace(strings.TrimSuffix(
		strings.ToLower(strings.TrimSpace(payload.Summary.Pieces)), "piece(s)")))
	if value, err := strconv.Atoi(piecesSource); err == nil && value > 0 {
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

func cell(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return row[index]
}

// Fetch 查询一个运单。
func (a *TurkishAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if len(strings.TrimSpace(serial)) != 8 || !isAllDigitsASCII(serial) {
		return nil, Errorf("土耳其航空提单号格式不合法：%s（应为 235-XXXXXXXX）", awb)
	}
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	settings := config.Get()

	headless := settings.BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}
	profile := firstNonEmpty(anyval.AsString(request["profile_dir"]), "data/browser/turkish")
	attempts := 4
	if parsed, ok := anyval.Int(request["attempts"]); ok && parsed > 0 {
		attempts = parsed
	}
	perAttempt := 25 * time.Second
	if parsed, ok := anyval.Float(request["timeout"]); ok && parsed > 0 {
		perAttempt = time.Duration(parsed * float64(time.Second))
	}

	target := fmt.Sprintf("%s/en/cargo-tracking?awbPrefix=%s&awbNumber=%s", TurkishBase, prefix, serial)
	if configured := strings.TrimSpace(anyval.AsString(request["page_url"])); configured != "" {
		// 规则里的 page_url 可能不带查询串，这里统一补上 awbPrefix/awbNumber，
		// 否则打开的是空白的「输单号」页面，永远等不到结果。
		base := Render(configured, rule, awb)
		if !strings.Contains(base, "awbNumber=") {
			separator := "?"
			if strings.Contains(base, "?") {
				separator = "&"
			}
			base += separator + "awbPrefix=" + prefix + "&awbNumber=" + serial
		}
		target = base
	}

	// 同一个 profile 不能被两个页面同时占用
	a.mu.Lock()
	defer a.mu.Unlock()

	browser, err := a.ensureBrowser(headless, profile, resolveProxy(request))
	if err != nil {
		return nil, err
	}
	lastReason := "未出现结果"
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, Errorf("土耳其航空查询已超时（已尝试 %d 次）", attempt-1)
		}

		page, pageErr := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if pageErr != nil {
			lastReason = "创建浏览器页面失败：" + shortenError(pageErr)
			continue
		}
		page = page.Context(ctx).Timeout(perAttempt)

		// 监听 shipmentTracking 的响应状态：403 = PerimeterX 拦截，200 = 放行。
		// 有它就不必盲等结果卡片，被拦的查询几秒内就能给出明确结论。
		var mu sync.Mutex
		apiStatus := 0
		stop := make(chan struct{})
		go page.EachEvent(func(e *proto.NetworkResponseReceived) {
			if !strings.Contains(e.Response.URL, "shipmentTracking") {
				return
			}
			mu.Lock()
			apiStatus = e.Response.Status
			mu.Unlock()
		})()

		// 直接打开带参地址，页面挂载后会自动查询；load 事件可能被 PX 的挑战脚本
		// 拖住，所以不等待 WaitLoad，改为轮询结果卡片 / 接口状态。
		navErr := page.Navigate(target)
		if navErr != nil {
			close(stop)
			lastReason = "打开追踪页失败：" + shortenError(navErr)
			_ = page.Close()
			continue
		}
		turkishHumanize(page)

		deadline := time.Now().Add(perAttempt)
		found := false
		blocked := false
		for time.Now().Before(deadline) {
			if turkishHasResults(page) {
				found = true
				break
			}
			mu.Lock()
			status := apiStatus
			mu.Unlock()
			if status == 403 {
				blocked = true
				break
			}
			sleepWithContext(ctx, 700*time.Millisecond)
		}
		close(stop)

		if found {
			records, payloadErr := turkishReadPage(page)
			pageHTML, _ := page.HTML()
			finalURL := target
			if info, infoErr := page.Info(); infoErr == nil && info.URL != "" {
				finalURL = info.URL
			}
			_ = page.Close()
			if payloadErr != nil {
				lastReason = payloadErr.Error()
				continue
			}
			if len(records) == 0 {
				return nil, NoDataf("土耳其航空未查询到运单 %s-%s 的轨迹（可能尚未收运或单号有误）", prefix, serial)
			}
			return &FetchResult{HTML: pageHTML, URL: finalURL, StatusCode: 200, Records: records}, nil
		}

		_ = page.Close()
		if blocked {
			// 被 PX 拦下：继续重试也是碰运气，直接给结论更省时间
			return nil, Errorf("土耳其航空拦截了本次查询（PerimeterX 人机校验 403）。"+
				"该站点对有头浏览器也只是偶尔放行：可在本机浏览器打开 %s 人工确认成功后重试（会复用 %s 的登录态），"+
				"或稍后再查", target, profile)
		}
		lastReason = "页面未返回轨迹（未等到接口响应）"
		sleepWithContext(ctx, 800*time.Millisecond)
	}

	return nil, Errorf("土耳其航空查询失败：%s。该站点启用了 PerimeterX 人机校验且不稳定，"+
		"请确认 BROWSER_HEADLESS=0（有头浏览器）后重试；也可用本机浏览器先打开 %s 人工确认一次，再回来查（会复用 %s 的登录态）",
		lastReason, target, profile)
}

// turkishHasResults 结果卡片是否已渲染。
func turkishHasResults(page *rod.Page) bool {
	_, err := page.Timeout(1200 * time.Millisecond).Element(".CargoStatusHistoryCard table")
	return err == nil
}

// turkishReadPage 从当前页面读出结果并组装记录。
func turkishReadPage(page *rod.Page) ([]map[string]any, error) {
	raw, err := page.Eval(turkishExtractJS)
	if err != nil {
		return nil, Errorf("读取页面数据失败：%s", shortenError(err))
	}
	encoded, _ := json.Marshal(raw.Value)
	var payload turkishPayload
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return nil, Errorf("土耳其航空页面数据结构异常")
	}
	records := turkishBuildRecords(payload)
	if len(records) == 0 && payload.NotFound {
		return nil, nil
	}
	return records, nil
}
