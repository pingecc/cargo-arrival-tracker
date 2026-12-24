package adapters

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/parser"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 国泰货运（Cathay Cargo，运单号前缀 160）适配器。
//
// 网站 https://www.cathaycargo.com/en-us/track-and-trace.html 是 AEM + React 页面，
// 查询走接口 POST https://api.cathaypacific.com/cargo-shipments/v1/tracking。
//
// 该接口有两道限制，导致无法用普通 HTTP 客户端直接调用：
//  1. Akamai 风控：直接请求返回 403 Access Denied；
//  2. 接口只接受官网自身发出的请求（带 Bearer 票据 + 指纹头），
//     在页面上下文里手动 fetch 会被 CORS 拦掉。
//
// 因此本适配器「像用户一样操作页面」：填航司代码与运单号 → 点查询 →
// 截获官网自己发出的响应 JSON → 解析。浏览器用 rod（CDP）驱动本机 Chrome/Edge。
const (
	CathayPageURL = "https://www.cathaycargo.com/en-us/track-and-trace.html"

	cathayAirlineField = `input[id$="_airlineCodeField"]`
	cathayAWBWrapper   = "#cargo_multipillsinput--lumi .-warpper"
	cathaySubmitButton = "input[type=submit].-searchbar-submit"
	cathayAPIMarker    = "cargo-shipments/v1/tracking"
)

// 结构回退时的字段别名（统一小写、去非字母数字比较）
var cathayLegKeys = map[string][]string{
	"flight_no":   {"fltno", "flightno", "flightnumber", "fltnbr", "carrierfltno", "flight"},
	"origin":      {"origin", "originairport", "depairport", "departureairport", "pol", "from", "origarprt"},
	"destination": {"destination", "destinationairport", "arrairport", "arrivalairport", "pod", "to", "destarprt"},
	"departure":   {"actualdeparture", "departuredatetime", "departuretime", "dtime", "atd", "etd", "std", "depdate", "departuredate"},
	"arrival":     {"actualarrival", "arrivaldatetime", "arrivaltime", "atime", "ata", "eta", "sta", "arrdate", "arrivaldate", "arrvldate"},
	"status":      {"shipmentstatus", "status", "eventdescription", "eventdesc", "lateststatus"},
}

// 国泰真实结构的时间字段：实际 / 预计 / 计划
var (
	cathayDepTimeKeys = []struct{ key, kind string }{{"ATD", "实际"}, {"ETD", "预计"}, {"STD", "计划"}}
	cathayArrTimeKeys = []struct{ key, kind string }{{"ATA", "实际"}, {"ETA", "预计"}, {"STA", "计划"}}
)

var cathayStatusLabels = map[string]string{
	"delivered":                    "已交付",
	"delivered to consignee/agent": "已交付收货人",
	"arrived":                      "已落地",
	"in transit":                   "运输中",
	"in progress":                  "运输中",
	"departed":                     "运输中",
	"accepted":                     "已收货",
	"freight on hand":              "货站待运",
	"booked":                       "已订舱",
	"confirmed":                    "已确认",
	"not yet departed":             "待起飞",
}

// CathayAdapter 国泰货运适配器（浏览器）。
type CathayAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
}

// NewCathayAdapter 构造适配器。
func NewCathayAdapter() *CathayAdapter { return &CathayAdapter{} }

// Close 关闭浏览器（应用退出时调用）。
func (a *CathayAdapter) Close() {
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

func (a *CathayAdapter) ensureBrowser(headless bool, proxyURL string) (*rod.Browser, error) {
	if a.browser != nil {
		return a.browser, nil
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	browser, controller, err := launchChrome(binary, config.Get().CathayProfileDir, headless, proxyURL)
	if err != nil {
		return nil, err
	}
	a.browser = browser
	a.launcher = controller
	return browser, nil
}

// Fetch 查询一个运单。
func (a *CathayAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), CathayPageURL)
	prefix, serial := splitAWB(awb)
	timeout := time.Duration(config.Get().PlaywrightTimeout * float64(time.Second))
	if raw, ok := anyval.Float(request["timeout"]); ok && raw > 0 {
		timeout = time.Duration(raw * float64(time.Second))
	}
	headless := config.Get().BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}

	// 站方风控依赖浏览器指纹，串行执行
	a.mu.Lock()
	payload, pageHTML, attemptErr := a.query(ctx, pageURL, prefix, serial, timeout, headless, resolveProxy(request))
	a.mu.Unlock()

	records := []map[string]any{}
	if len(payload) > 0 {
		if rawError, exists := payload["error"]; exists && rawError != nil {
			message := firstNonEmpty(anyval.AsString(anyval.AsMap(rawError)["message"]),
				anyval.AsString(anyval.AsMap(rawError)["code"]), "未知错误")
			return nil, Errorf("国泰返回错误：%s", message)
		}
		records = buildCathayRecords(payload, time.Now())
		if len(records) == 0 {
			snippet := ""
			if encoded, err := json.Marshal(payload); err == nil {
				snippet = truncate(string(encoded), 400)
			}
			message := "未从国泰返回中解析到航班段（该运单可能暂无轨迹）"
			if snippet != "" {
				message += "；原始返回片段：" + snippet
			}
			return nil, Errorf("%s", message)
		}
	} else {
		if attemptErr != nil {
			return nil, attemptErr
		}
		// 回退：接口响应拿不到时，直接解析页面渲染出的结果表
		if extracted, err := parser.ExtractFields(pageHTML, rule.Extract, time.Now()); err == nil {
			records = append(records, map[string]any{
				"flight_no":      extracted["flight_no"],
				"origin":         extracted["origin"],
				"destination":    extracted["destination"],
				"departure_time": extracted["departure_time"],
				"arrival_time":   extracted["arrival_time"],
				"arrival_kind":   "",
				"status":         extracted["status"],
				"pieces":         nil,
				"batch_label":    "",
			})
		} else {
			return nil, Errorf("国泰查询未取得接口响应（页面可能加载不完整或被风控拦截），请稍后重试")
		}
	}

	debug := ""
	if encoded, err := json.Marshal(payload); err == nil {
		debug = truncate(string(encoded), 2000)
	}
	source := firstNonEmpty(anyval.AsString(request["source_url"]), CathayPageURL)
	return &FetchResult{
		HTML:       "<pre id='cx-result'>" + strings.ReplaceAll(debug, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// query 打开页面、填表提交，并截获官网自己发出的接口响应。
//
// 页面是 React 应用，填表过程中节点可能被重渲染替换（报 Node is detached），
// 所以单次尝试内部带元素级重试，外层再整体重试一轮。
func (a *CathayAdapter) query(
	ctx context.Context,
	pageURL, prefix, serial string,
	timeout time.Duration,
	headless bool,
	proxyURL string,
) (map[string]any, string, error) {
	browser, err := a.ensureBrowser(headless, proxyURL)
	if err != nil {
		return nil, "", err
	}

	var (
		lastErr  error
		lastHTML string
	)
	for attempt := 0; attempt < 2; attempt++ {
		payload, pageHTML, err := a.queryOnce(ctx, browser, pageURL, prefix, serial, timeout, proxyURL)
		if len(payload) > 0 {
			return payload, pageHTML, nil
		}
		if pageHTML != "" {
			lastHTML = pageHTML
		}
		if err != nil {
			lastErr = err
		}
		if err == nil {
			// 没拿到响应但也没报错：交给回退逻辑解析页面
			return nil, pageHTML, nil
		}
		sleepWithContext(ctx, time.Second)
	}
	if lastErr != nil {
		return nil, lastHTML, lastErr
	}
	return nil, lastHTML, nil
}

func (a *CathayAdapter) queryOnce(
	ctx context.Context,
	browser *rod.Browser,
	pageURL, prefix, serial string,
	timeout time.Duration,
	proxyURL string,
) (map[string]any, string, error) {
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, "", Errorf("创建浏览器页面失败：%v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx)

	if err := page.Timeout(timeout).Navigate(pageURL); err != nil {
		return nil, "", Errorf("打开国泰追踪页失败：%v", shortenError(err))
	}

	// 以「表单可用」为就绪信号，不盲等固定秒数
	if !cathayWaitForm(page, 20*time.Second) {
		if err := page.Reload(); err != nil {
			_ = err
		}
		if !cathayWaitForm(page, 25*time.Second) {
			return nil, "", Errorf("国泰追踪页未加载出查询表单（可能被风控拦截）。可稍后重试，" +
				"或设置 BROWSER_HEADLESS=1 切换无头模式")
		}
	}

	if err := cathayFill(page, cathayAirlineField, prefix, timeout); err != nil {
		return nil, "", err
	}
	// 注意：运单号在组件内部的 input 里，外层 pill 文本不含它，
	// 因此这里不要再"补输"，否则会输入两遍导致号码错误、查询不触发。
	if err := cathayInputSerial(page, cathayAWBWrapper, serial, timeout); err != nil {
		return nil, "", err
	}

	// 官网自己发出的请求，用 CDP 的 responseReceived 事件收集
	if err := (proto.NetworkEnable{}).Call(page); err != nil {
		return nil, "", Errorf("启用网络监听失败：%v", shortenError(err))
	}
	requestIDs := make(chan proto.NetworkRequestID, 4)
	problems := make(chan string, 4)
	done := make(chan struct{})
	go page.EachEvent(func(event *proto.NetworkResponseReceived) bool {
		if event.Response != nil && strings.Contains(event.Response.URL, cathayAPIMarker) {
			select {
			case requestIDs <- event.RequestID:
			default:
			}
			if event.Response.Status >= 400 {
				select {
				case problems <- "HTTP " + itoaInt(event.Response.Status):
				default:
				}
			}
		}
		select {
		case <-done:
			return true
		default:
			return false
		}
	})()
	defer close(done)

	submit, submitErr := page.Timeout(8 * time.Second).Element(cathaySubmitButton)
	if submitErr == nil {
		if clickErr := submit.Click(proto.InputMouseButtonLeft, 1); clickErr != nil {
			_ = page.Keyboard.Press(input.Enter)
		}
	} else {
		_ = page.Keyboard.Press(input.Enter)
	}

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case requestID := <-requestIDs:
			result, bodyErr := (proto.NetworkGetResponseBody{RequestID: requestID}).Call(page)
			if bodyErr != nil {
				continue
			}
			body := result.Body
			if result.Base64Encoded {
				if decoded, decodeErr := base64.StdEncoding.DecodeString(result.Body); decodeErr == nil {
					body = string(decoded)
				}
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(body), &payload); err != nil {
				select {
				case problems <- truncate(strings.TrimSpace(body), 120):
				default:
				}
				continue
			}
			pageHTML, _ := page.HTML()
			return payload, pageHTML, nil
		case <-deadline.C:
			pageHTML, _ := page.HTML()
			select {
			case problem := <-problems:
				return nil, pageHTML, Errorf("国泰接口未返回有效数据（可能是 Akamai 风控挑战，稍后重试通常可恢复）：%s", problem)
			default:
				return nil, pageHTML, nil
			}
		case <-ctx.Done():
			return nil, "", Errorf("国泰查询超时，请稍后重试")
		}
	}
}

func cathayWaitForm(page *rod.Page, timeout time.Duration) bool {
	if _, err := page.Timeout(timeout).Element(cathayAirlineField); err != nil {
		return false
	}
	return true
}

// cathayFill 填写输入框；React 重渲染会让节点失效（Node is detached），因此带重试。
func cathayFill(page *rod.Page, selector, value string, timeout time.Duration) error {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		element, err := page.Timeout(timeout).Element(selector)
		if err != nil {
			lastErr = err
			sleepWithContext(page.GetContext(), 300*time.Millisecond)
			continue
		}
		_ = element.Click(proto.InputMouseButtonLeft, 1)
		if inputErr := element.Input(value); inputErr == nil {
			return nil
		} else {
			lastErr = inputErr
		}
		sleepWithContext(page.GetContext(), 300*time.Millisecond)
	}
	return Errorf("填写航司代码失败：%v", shortenError(lastErr))
}

// cathayInputSerial 点开运单号输入区后键入 8 位序号（同样带失效重试）。
func cathayInputSerial(page *rod.Page, wrapperSelector, serial string, timeout time.Duration) error {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		wrapper, err := page.Timeout(timeout).Element(wrapperSelector)
		if err != nil {
			lastErr = err
			sleepWithContext(page.GetContext(), 300*time.Millisecond)
			continue
		}
		if clickErr := wrapper.Click(proto.InputMouseButtonLeft, 1); clickErr != nil {
			lastErr = clickErr
			sleepWithContext(page.GetContext(), 300*time.Millisecond)
			continue
		}
		sleepWithContext(page.GetContext(), 150*time.Millisecond)
		if inputErr := page.InsertText(serial); inputErr == nil {
			return nil
		} else {
			lastErr = inputErr
		}
		sleepWithContext(page.GetContext(), 300*time.Millisecond)
	}
	return Errorf("输入运单号失败：%v", shortenError(lastErr))
}

// --------------------------------------------------------------------------
// 解析（结构已用真实响应 160-19553936 验证）
// --------------------------------------------------------------------------

// buildCathayRecords 把接口 JSON 转成「每趟航班一条」的记录。
//
// 真实结构：
//
//	bookingInfo: [
//	  {"from": "NKG", "to": "HKG", "totalPcs": 14, "isSplit": false,
//	   "bookingStatuses": [
//	     {"flight": "CX357/11NOV", "pieces": 14,
//	      "STD": "...", "ETD": "...", "ATD": "...",
//	      "STA": "...", "ETA": "...", "ATA": "..."}]}]
//
// 同一段出现多条 bookingStatuses 有两种可能：
//   - 分批：各批件数之和 ≤ 该段总量，每批一行；
//   - 取消后重新订舱（改签）：旧航程 Not confirm、新航程全量确认，各条件数
//     都等于（或合计超过）该段总量——这不是分批，合并回一条，保留有效航程。
//
// 起飞取该批第一程、落地取该批末程（实际 > 预计 > 计划）。
func buildCathayRecords(payload map[string]any, now time.Time) []map[string]any {
	bookingInfo := anyval.RawList(payload["bookingInfo"])
	if len(bookingInfo) > 0 {
		return cathayRecordsFromBookingInfo(bookingInfo, payload, now)
	}
	return cathayRecordsByScanning(payload, now)
}

func cathayRecordsFromBookingInfo(bookingInfo []any, payload map[string]any, now time.Time) []map[string]any {
	type bookingLeg struct {
		from     string
		to       string
		total    any
		statuses []map[string]any
	}
	legs := make([]bookingLeg, 0, len(bookingInfo))
	for _, item := range bookingInfo {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		statuses := make([]map[string]any, 0)
		for _, raw := range anyval.RawList(object["bookingStatuses"]) {
			if status, ok := raw.(map[string]any); ok {
				statuses = append(statuses, status)
			}
		}
		total := object["totalPcs"]
		if total == nil {
			total = object["pieces"]
		}
		legs = append(legs, bookingLeg{
			from:     strings.ToUpper(cathayAsText(object["from"])),
			to:       strings.ToUpper(cathayAsText(object["to"])),
			total:    total,
			statuses: statuses,
		})
	}
	if len(legs) == 0 {
		return nil
	}

	for i := range legs {
		legs[i].statuses = cathayCollapseRebooked(legs[i].statuses, anyval.IntPtr(legs[i].total))
	}

	count := 1
	for _, leg := range legs {
		if length := len(leg.statuses); length > count {
			count = length
		}
	}
	shipmentStatus := cathayShipmentStatus(payload)
	// 整票件数：分批时各条件数可能只是已到部分，工作台总箱数要用整票值。
	totalPieces := anyval.IntPtr(payload["pieces"])
	if totalPieces == nil {
		totalPieces = anyval.IntPtr(legs[len(legs)-1].total)
	}

	records := make([]map[string]any, 0, count)
	for index := 0; index < count; index++ {
		chosen := make([]map[string]any, 0, len(legs))
		for _, leg := range legs {
			switch {
			case len(leg.statuses) == 0:
				chosen = append(chosen, map[string]any{})
			case index < len(leg.statuses):
				chosen = append(chosen, leg.statuses[index])
			default:
				chosen = append(chosen, leg.statuses[len(leg.statuses)-1])
			}
		}

		first, last := chosen[0], chosen[len(chosen)-1]
		departureValue, _ := cathayPickTimeValue(first, cathayDepTimeKeys)
		arrivalValue, arrivalKind := cathayPickTimeValue(last, cathayArrTimeKeys)

		var pieces *int
		if value := anyval.IntPtr(last["pieces"]); value != nil {
			pieces = value
		} else if value := anyval.IntPtr(legs[len(legs)-1].total); value != nil {
			pieces = value
		} else if value := anyval.IntPtr(payload["pieces"]); value != nil {
			pieces = value
		}

		flights := make([]string, 0, len(chosen))
		for _, status := range chosen {
			flights = append(flights, cathayFlightFromStatus(status))
		}
		label := ""
		if count > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(count)
		}
		records = append(records, map[string]any{
			"flight_no":      strings.Join(dedupeStrings(flights), "/"),
			"origin":         legs[0].from,
			"destination":    legs[len(legs)-1].to,
			"departure_time": cathayFormatDateTime(departureValue, now),
			"arrival_time":   cathayFormatDateTime(arrivalValue, now),
			"arrival_kind":   arrivalKind,
			"status":         shipmentStatus,
			"pieces":         pieces,
			"total_pieces":   totalPieces,
			"batch_label":    label,
		})
	}
	return records
}

// cathayCollapseRebooked 判断同一航班段的多条 bookingStatuses 是否为「取消+重新
// 订舱」而非分批：各条件数都已知且合计超过该段总量时，说明它们是互相替代的
// 订舱（每条都是全量），只保留一条——优先保留非 Not confirm 的最后一条。
func cathayCollapseRebooked(statuses []map[string]any, total *int) []map[string]any {
	if len(statuses) < 2 || total == nil || *total <= 0 {
		return statuses
	}
	sum := 0
	for _, status := range statuses {
		pieces := anyval.IntPtr(status["pieces"])
		if pieces == nil {
			return statuses // 件数不全，无法判断，维持原样
		}
		sum += *pieces
	}
	if sum <= *total {
		return statuses // 各条合计不超过总量：真正的分批
	}
	// 改签：优先保留未取消（状态文本不含 not confirm）的最后一条。
	kept := statuses[len(statuses)-1]
	for _, status := range statuses {
		if !cathayIsNotConfirm(status) {
			kept = status
		}
	}
	return []map[string]any{kept}
}

func cathayIsNotConfirm(status map[string]any) bool {
	return strings.Contains(strings.ToLower(cathayAsText(status["status"])), "not confirm")
}

func cathayPickTimeValue(status map[string]any, keys []struct{ key, kind string }) (any, string) {
	for _, item := range keys {
		value, exists := status[item.key]
		if !exists || value == nil {
			continue
		}
		text := anyval.AsString(value)
		if text == "" || text == "-" {
			continue
		}
		return value, item.kind
	}
	return nil, ""
}

func cathayFlightFromStatus(status map[string]any) string {
	raw := cathayAsText(status["flight"])
	if index := strings.IndexByte(raw, '/'); index >= 0 {
		raw = raw[:index]
	}
	return strings.TrimSpace(raw)
}

func cathayShipmentStatus(payload map[string]any) string {
	latest := anyval.AsMap(payload["latestStatus"])
	if len(latest) > 0 {
		if raw := cathayAsText(latest["status"]); raw != "" {
			if label, ok := cathayStatusLabels[strings.ToLower(raw)]; ok {
				return label
			}
			return raw
		}
		items := anyval.RawList(latest["items"])
		if len(items) > 0 {
			if first, ok := items[0].(map[string]any); ok {
				text := firstNonEmpty(cathayAsText(first["statusMsgDisplay"]), cathayAsText(first["statusMsg"]))
				if text != "" {
					if label, ok := cathayStatusLabels[strings.ToLower(text)]; ok {
						return label
					}
					return text
				}
			}
		}
	}
	history := anyval.RawList(payload["shipHistory"])
	if len(history) > 0 {
		if first, ok := history[0].(map[string]any); ok {
			text := firstNonEmpty(cathayAsText(first["statusMsgDisplay"]), cathayAsText(first["statusMsg"]))
			if text != "" {
				if label, ok := cathayStatusLabels[strings.ToLower(text)]; ok {
					return label
				}
				return text
			}
		}
	}
	return ""
}

// cathayRecordsByScanning 结构回退：递归找航班段。
func cathayRecordsByScanning(payload map[string]any, now time.Time) []map[string]any {
	shipments := make([]map[string]any, 0, 4)
	cathayCollectShipments(payload, &shipments, 0)

	groups := make([][]map[string]any, 0, len(shipments))
	if len(shipments) > 0 {
		for _, shipment := range shipments {
			legs := make([]map[string]any, 0, 4)
			cathayCollectLegs(shipment, &legs, 0)
			groups = append(groups, legs)
		}
	} else {
		legs := make([]map[string]any, 0, 4)
		cathayCollectLegs(payload, &legs, 0)
		groups = append(groups, legs)
	}

	records := make([]map[string]any, 0, len(groups))
	total := len(groups)
	for index, legs := range groups {
		if len(legs) == 0 {
			continue
		}
		first, last := legs[0], legs[len(legs)-1]
		flights := make([]string, 0, len(legs))
		for _, leg := range legs {
			flights = append(flights, cathayFlightNo(leg))
		}
		label := ""
		if total > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(total)
		}
		records = append(records, map[string]any{
			"flight_no":      strings.Join(dedupeStrings(flights), "/"),
			"origin":         strings.ToUpper(cathayAsText(cathayGet(first, cathayLegKeys["origin"]))),
			"destination":    strings.ToUpper(cathayAsText(cathayGet(last, cathayLegKeys["destination"]))),
			"departure_time": cathayFormatDateTime(cathayGet(first, cathayLegKeys["departure"]), now),
			"arrival_time":   cathayFormatDateTime(cathayGet(last, cathayLegKeys["arrival"]), now),
			"arrival_kind":   cathayArrivalKind(last),
			"status":         cathayAsText(cathayGet(last, cathayLegKeys["status"])),
			"pieces":         nil,
			"batch_label":    label,
		})
	}
	return records
}

func cathayNormKey(key string) string {
	var builder strings.Builder
	for _, char := range strings.ToLower(key) {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

func cathayGet(node map[string]any, aliases []string) any {
	normalized := make(map[string]any, len(node))
	for key, value := range node {
		normalized[cathayNormKey(key)] = value
	}
	for _, alias := range aliases {
		value, exists := normalized[alias]
		if !exists || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if typed == "" {
				continue
			}
		case []any:
			if len(typed) == 0 {
				continue
			}
		case map[string]any:
			if len(typed) == 0 {
				continue
			}
		}
		return value
	}
	return nil
}

func cathayAsText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		for _, key := range []string{"iata", "code", "value", "name", "text"} {
			if item := typed[key]; anyval.Truthy(item) {
				return anyval.AsString(item)
			}
		}
		return ""
	}
	return strings.TrimSpace(anyval.AsString(value))
}

func cathayCollectLegs(node any, accumulator *[]map[string]any, depth int) {
	if depth > 8 {
		return
	}
	switch typed := node.(type) {
	case map[string]any:
		hasFlight := cathayGet(typed, cathayLegKeys["flight_no"]) != nil
		hasRoute := cathayGet(typed, cathayLegKeys["origin"]) != nil &&
			cathayGet(typed, cathayLegKeys["destination"]) != nil
		hasTime := cathayLooksLikeDateTime(cathayGet(typed, cathayLegKeys["departure"])) ||
			cathayLooksLikeDateTime(cathayGet(typed, cathayLegKeys["arrival"]))
		if hasTime && (hasFlight || hasRoute) {
			*accumulator = append(*accumulator, typed)
		}
		for _, value := range typed {
			cathayCollectLegs(value, accumulator, depth+1)
		}
	case []any:
		for _, item := range typed {
			cathayCollectLegs(item, accumulator, depth+1)
		}
	}
}

func cathayCollectShipments(node any, accumulator *[]map[string]any, depth int) {
	if depth > 6 {
		return
	}
	switch typed := node.(type) {
	case map[string]any:
		keys := make(map[string]bool, len(typed))
		for key := range typed {
			keys[cathayNormKey(key)] = true
		}
		for _, wanted := range []string{"awb", "awbnumber", "airlinecodenbr", "airwaybillnumber"} {
			if keys[wanted] {
				*accumulator = append(*accumulator, typed)
				break
			}
		}
		for _, value := range typed {
			cathayCollectShipments(value, accumulator, depth+1)
		}
	case []any:
		for _, item := range typed {
			cathayCollectShipments(item, accumulator, depth+1)
		}
	}
}

func cathayArrivalKind(leg map[string]any) string {
	keys := make(map[string]bool, len(leg))
	for key := range leg {
		keys[cathayNormKey(key)] = true
	}
	if keys["actualarrival"] || keys["ata"] {
		return "实际"
	}
	if keys["eta"] || keys["estimatedarrival"] {
		return "预计"
	}
	if keys["sta"] || keys["arrdate"] || keys["arrivaldate"] || keys["arrvldate"] {
		return "计划"
	}
	return ""
}

func cathayFlightNo(leg map[string]any) string {
	raw := cathayGet(leg, cathayLegKeys["flight_no"])
	if object, ok := raw.(map[string]any); ok {
		carrier := firstNonEmpty(
			cathayAsText(object["carCode"]), cathayAsText(object["carrier"]), cathayAsText(object["code"]))
		number := firstNonEmpty(
			cathayAsText(object["fltNo"]), cathayAsText(object["number"]), cathayAsText(object["no"]))
		if carrier != "" && number != "" {
			return carrier + number
		}
		return firstNonEmpty(number, carrier)
	}
	return cathayAsText(raw)
}

// cathayLooksLikeDateTime 判断是否像日期时间（用于递归扫描时识别航班段）。
func cathayLooksLikeDateTime(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	// \d{4}-\d{2}-\d{2} | 1 NOV 2026 | 13/11/2026 | 2026/11/13
	if len(text) < 8 {
		return false
	}
	digitCount := 0
	for _, char := range text {
		if char >= '0' && char <= '9' {
			digitCount++
		}
	}
	if digitCount < 8 {
		return false
	}
	return strings.ContainsAny(text, "-/ ") || strings.ContainsAny(text, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
}

func cathayFormatDateTime(value any, now time.Time) string {
	if !cathayLooksLikeDateTime(value) {
		return ""
	}
	display, _ := timestr.Normalize(cathayAsText(value), nil, now)
	return display
}
