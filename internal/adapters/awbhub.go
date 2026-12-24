package adapters

// AWBHub 聚合追踪（https://awbhub.com/zh-cn/track/{awb}）。
//
// 第三方站点，不需要登录，一页里有航段、航班、起降时间、货量和状态。
// 它只作为「兜底」：航司自己的适配器查不到 / 被风控拦住时，再试一次。
//
// 注意：AWBHub 是 Next.js 应用，服务端 HTML 里航班单元格还在 <template> 里，
// 由前端水合后才拼成完整表格，所以纯 HTTP 抓到的 HTML 解析不到航班。
// 这里的顺序是：
//  1) 先试普通 HTTP（将来改版成服务端渲染就能直接用，也省一个浏览器）；
//  2) 解析不到时用无头浏览器打开页面，按真实 DOM 取「航班」表的单元格。

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

// awbhubBaseURL 便于测试替换。
var awbhubBaseURL = "https://awbhub.com"

var (
	awbhubFlightRe     = regexp.MustCompile(`^([A-Z0-9]{2,3}\s?\d{1,4})\b`)
	awbhubAirportRe    = regexp.MustCompile(`\b[A-Z]{3}\b`)
	awbhubNotFoundRe   = regexp.MustCompile(`(?i)未找到|没有找到|无此运单|暂无|无数据|未查询到|no\s+data|no\s+results|not\s*found`)
	awbhubPiecesRe     = regexp.MustCompile(`(\d+)\s*件\s*/\s*([\d.]+)\s*kg`)
	awbhubPiecesOnlyRe = regexp.MustCompile(`(\d+)\s*件`)
	awbhubBatchRe      = regexp.MustCompile(`批次\s*(\d+)\s*/\s*(\d+)`)
)

// AWBHubAdapter 用 HTTP + 兜底无头浏览器抓 AWBHub 的追踪页。
type AWBHubAdapter struct {
	client *http.Client

	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	profile  string
}

// NewAWBHubAdapter 构造兜底适配器。
func NewAWBHubAdapter() *AWBHubAdapter {
	return &AWBHubAdapter{client: NewClient(25*time.Second, false)}
}

// Close 释放兜底浏览器。
func (a *AWBHubAdapter) Close() {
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

// AWBHubTrackURL 构造 AWBHub 的追踪页地址。
//
// 查询兜底用同一套地址，站点换域名时只改 awbhubBaseURL。
func AWBHubTrackURL(awbNumber string) string {
	return strings.TrimRight(awbhubBaseURL, "/") + "/zh-cn/track/" + url.PathEscape(awbNumber)
}

// Fetch 抓取并解析 AWBHub 页面，直接给出规范化记录。
func (a *AWBHubAdapter) Fetch(ctx context.Context, rule *rules.Rule, awbNumber string) (*FetchResult, error) {
	target := AWBHubTrackURL(awbNumber)

	// 1) 先用普通 HTTP：便宜，站点将来若改成服务端渲染就能直接命中
	if records, found, err := a.fetchHTTP(ctx, target); err == nil {
		if found && len(records) > 0 {
			return &FetchResult{URL: target, StatusCode: http.StatusOK, Records: records}, nil
		}
	}

	// 2) 再开无头浏览器，按水合后的 DOM 取数
	records, found, err := a.fetchBrowser(ctx, target, awbNumber)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, NoDataf("AWBHub 没有 %s 的追踪数据", awbNumber)
	}
	if len(records) == 0 {
		return nil, Errorf("AWBHub 页面没有解析到航班段")
	}
	return &FetchResult{URL: target, StatusCode: http.StatusOK, Records: records}, nil
}

func (a *AWBHubAdapter) fetchHTTP(ctx context.Context, target string) ([]map[string]any, bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false, err
	}
	headers := DefaultHeaders()
	headers["Accept"] = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	headers["Accept-Language"] = "zh-CN,zh;q=0.9,en;q=0.8"
	headers["Referer"] = strings.TrimRight(awbhubBaseURL, "/") + "/zh-cn/track"
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := a.client.Do(request)
	if err != nil {
		return nil, false, Errorf("访问 AWBHub 失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, false, Errorf("AWBHub 返回 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, false, Errorf("读取 AWBHub 页面失败：%v", err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(raw)))
	if err != nil {
		return nil, false, Errorf("解析 AWBHub 页面失败：%v", err)
	}
	return ParseAWBHub(doc, string(raw))
}

// rod 的 Eval 会把字符串当函数体调用，这里必须是函数表达式，不能是 IIFE。
const awbhubExtractJS = `() => {
  const tables = [...document.querySelectorAll('table')];
  const table = tables.find((el) => /航班/.test(el.innerText || '') && /起飞时间/.test(el.innerText || ''));
  const rows = [];
  if (table) {
    for (const tr of table.querySelectorAll('tbody tr')) {
      const cells = [...tr.querySelectorAll('td')].map((td) =>
        (td.innerText || '').replace(/\s+/g, ' ').trim());
      if (cells.length >= 3) rows.push(cells);
    }
  }
  const body = document.body;
  return JSON.stringify({
    text: body ? (body.innerText || '').replace(/\s+/g, ' ').slice(0, 8000) : '',
    rows,
  });
}`

// awbhubSubmitJS 在 AWBHub 首页填主运单号并提交。
//
// 2026-12-24 改版后，结果页只会轮询一个已经排队的查询；直接打开
// /zh-cn/track/{awb}（没有先提交过）一直显示「正在获取最新的共享货运状态…」，
// 不会自己入队。必须先像用户一样在首页表单里提交一次，查询才会在后台异步执行，
// 结果页再通过刷新拿到航司数据。表单里那个查询按钮带 Next.js server action，
// 所以走真实的 input 事件 + 表单 submit button 点击，不能用普通 GET。
const awbhubSubmitJS = `(awb) => {
  const input = document.querySelector('#home-mawb-number');
  if (!input) return JSON.stringify({ ok: false, reason: 'input-missing' });
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
  setter.call(input, awb);
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.dispatchEvent(new Event('change', { bubbles: true }));
  const form = input.closest('form');
  const submit = form && form.querySelector('button[type=submit]');
  if (!submit) return JSON.stringify({ ok: false, reason: 'submit-missing' });
  submit.click();
  return JSON.stringify({ ok: true, value: input.value });
}`

func (a *AWBHubAdapter) ensureBrowser() (*rod.Browser, error) {
	if a.browser != nil {
		if _, err := a.browser.Version(); err == nil {
			return a.browser, nil
		}
		_ = a.browser.Close()
		a.browser, a.launcher = nil, nil
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	if a.profile == "" {
		base := "."
		if settings := config.Get(); settings != nil && strings.TrimSpace(settings.BaseDir) != "" {
			base = settings.BaseDir
		}
		a.profile = filepath.Join(base, "data", "browser", "awbhub")
	}
	browser, controller, err := launchChrome(binary, a.profile, true, "")
	if err != nil {
		return nil, Errorf("启动兜底浏览器失败：%v", err)
	}
	a.browser, a.launcher = browser, controller
	return browser, nil
}

func (a *AWBHubAdapter) fetchBrowser(ctx context.Context, target, awbNumber string) ([]map[string]any, bool, error) {
	a.mu.Lock()
	browser, err := a.ensureBrowser()
	a.mu.Unlock()
	if err != nil {
		return nil, false, err
	}

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, false, Errorf("打开 AWBHub 页面失败：%v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx).Timeout(150 * time.Second)

	// AWBHub 的查询是队列异步执行的：先在首页提交一次，结果页才会开始轮询。
	// 直接打开结果页拿不到数据（2026-12-24 起）。
	home := strings.TrimRight(awbhubBaseURL, "/") + "/zh-cn/track"
	if err := page.Navigate(home); err != nil {
		return nil, false, Errorf("打开 AWBHub 失败：%v", err)
	}
	_ = page.WaitLoad()
	if _, err := page.Timeout(20 * time.Second).Element("#home-mawb-number"); err != nil {
		return nil, false, Errorf("AWBHub 查询表单未加载出来：%v", shortenError(err))
	}
	// 表单刚出现时 Next.js 可能还没水合完，留一点时间给按钮挂上事件。
	if !sleepWithContext(ctx, 800*time.Millisecond) {
		return nil, false, ctx.Err()
	}
	submitted, evalErr := page.Eval(awbhubSubmitJS, awbNumber)
	if evalErr != nil {
		return nil, false, Errorf("在 AWBHub 提交查询失败：%v", shortenError(evalErr))
	}
	if raw := submitted.Value.Str(); !strings.Contains(raw, `"ok":true`) {
		return nil, false, Errorf("在 AWBHub 提交查询失败：%s", raw)
	}
	log.Printf("AWBHub %s 已提交查询，等待异步结果（最多 120 秒）", awbNumber)

	// AWBHub 的查询在后台队列里异步执行。结果页靠前端轮询 /bff/tracking/{awb}，
	// 状态变化后再 router.refresh；实测无头浏览器里页面经常停在「已进入队列」
	// 不刷新。所以这里直接轮询同一个公开 BFF 接口，确认 hasShipment 后再重新
	// 打开结果页，拿水合后的完整航班表。
	pollDeadline := time.Now().Add(120 * time.Second)
	shipmentReady := false
	for time.Now().Before(pollDeadline) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		ready, finished, pollErr := a.awbhubPollState(ctx, awbNumber)
		if pollErr != nil {
			log.Printf("AWBHub %s 状态轮询失败：%v", awbNumber, pollErr)
		} else if ready {
			shipmentReady = true
			break
		} else if finished {
			return nil, false, nil
		}
		if !sleepWithContext(ctx, 1500*time.Millisecond) {
			return nil, false, ctx.Err()
		}
	}
	if !shipmentReady {
		log.Printf("AWBHub %s 未取到航班数据（查询未在 120 秒内完成，或该运单无数据）", awbNumber)
		return nil, false, nil
	}

	if err := page.Navigate(target); err != nil {
		return nil, false, Errorf("打开 AWBHub 结果页失败：%v", err)
	}
	_ = page.WaitLoad()

	// 结果页是服务端渲染 + 水合后才有完整航班表，给水合留一点时间。
	deadline := time.Now().Add(25 * time.Second)
	var lastText string
	var lastRows [][]string
	loggedWait := false
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		raw, evalErr := page.Eval(awbhubExtractJS)
		if evalErr != nil {
			if !loggedWait {
				log.Printf("AWBHub 取数等待：%v", evalErr)
				loggedWait = true
			}
			if !sleepWithContext(page.GetContext(), 800*time.Millisecond) {
				break
			}
			continue
		}
		var payload struct {
			Text string     `json:"text"`
			Rows [][]string `json:"rows"`
		}
		if json.Unmarshal([]byte(raw.Value.Str()), &payload) == nil {
			lastText, lastRows = payload.Text, payload.Rows
			if legs := awbhubParseRows(payload.Rows); len(legs) > 0 {
				return awbhubBuildRecord(legs, payload.Text), true, nil
			}
			if awbhubNotFoundRe.MatchString(payload.Text) {
				return nil, false, nil
			}
		}
		if !sleepWithContext(page.GetContext(), 700*time.Millisecond) {
			break
		}
	}
	if legs := awbhubParseRows(lastRows); len(legs) > 0 {
		return awbhubBuildRecord(legs, lastText), true, nil
	}
	if strings.TrimSpace(lastText) == "" || len(strings.TrimSpace(lastText)) < 20 {
		return nil, false, nil
	}
	if awbhubNotFoundRe.MatchString(lastText) {
		return nil, false, nil
	}
	// 等满超时仍只有加载提示/空壳：按「没有可用数据」处理，避免误报成解析失败
	log.Printf("AWBHub %s 未取到航班数据（页面仍在加载或该运单无数据）", awbNumber)
	return nil, false, nil
}

// awbhubPollState 查 AWBHub 的公开跟踪状态。「ready」=航司数据已拿到；
// 「finished」=后台查询已结束但没有运单数据。
func (a *AWBHubAdapter) awbhubPollState(ctx context.Context, awbNumber string) (ready, finished bool, err error) {
	target := strings.TrimRight(awbhubBaseURL, "/") + "/bff/tracking/" + url.PathEscape(awbNumber)
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target, nil)
	if err != nil {
		return false, false, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		// 还没入队时 AWBHub 返回 404 {"error":{"code":"NOT_FOUND"}}，接着等。
		return false, false, nil
	}
	if response.StatusCode != http.StatusOK {
		return false, false, Errorf("AWBHub 状态接口 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return false, false, err
	}
	var state struct {
		RefreshState  string `json:"refreshState"`
		LookupOutcome string `json:"lookupOutcome"`
		HasShipment   bool   `json:"hasShipment"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return false, false, Errorf("AWBHub 状态接口返回异常：%v", err)
	}
	if state.HasShipment {
		return true, false, nil
	}
	if state.RefreshState == "IDLE" && state.LookupOutcome != "" {
		return false, true, nil
	}
	return false, false, nil
}

// ParseAWBHub 从 AWBHub 页面解析出一条记录（整票一个批次，落地取末段）。
// found=false 表示页面上明确写了「没有找到」。
func ParseAWBHub(doc *goquery.Document, pageHTML string) ([]map[string]any, bool, error) {
	if doc == nil {
		return nil, false, Errorf("AWBHub 页面为空")
	}
	pageText := awbhubVisibleText(doc)
	if strings.TrimSpace(pageText) == "" || len(strings.TrimSpace(pageText)) < 20 {
		// 空壳页（AWBHub 对这个运单没有数据时就是这样）按「没有数据」处理
		return nil, false, nil
	}
	if awbhubNotFoundRe.MatchString(pageText) {
		return nil, false, nil
	}
	table := awbhubMovementTable(doc)
	if table == nil {
		return nil, false, Errorf("AWBHub 页面没有航班表")
	}
	rows := make([][]string, 0, 8)
	table.Find("tbody tr").Each(func(_ int, row *goquery.Selection) {
		cells := make([]string, 0, 8)
		row.Find("td").Each(func(_ int, cell *goquery.Selection) {
			cells = append(cells, strings.Join(strings.Fields(cell.Text()), " "))
		})
		if len(cells) >= 3 {
			rows = append(rows, cells)
		}
	})
	legs := awbhubParseRows(rows)
	if len(legs) == 0 {
		return nil, false, Errorf("AWBHub 页面没有解析到航班段")
	}
	return awbhubBuildRecord(legs, pageText), true, nil
}

type awbhubLeg struct {
	flightNo    string
	origin      string
	destination string
	departure   string
	arrival     string
	arrivalKind string
	status      string
	pieces      int
	batchLabel  string
}

func awbhubParseRows(rows [][]string) []awbhubLeg {
	legs := make([]awbhubLeg, 0, len(rows))
	for _, cells := range rows {
		rowText := strings.Join(cells, " ")
		flightNo := ""
		if len(cells) > 0 {
			if match := awbhubFlightRe.FindStringSubmatch(cells[0]); match != nil {
				flightNo = match[1]
			}
		}
		if flightNo == "" {
			if match := awbhubFlightRe.FindStringSubmatch(rowText); match != nil {
				flightNo = match[1]
			}
		}
		if flightNo == "" {
			continue
		}
		item := awbhubLeg{
			flightNo: strings.ReplaceAll(flightNo, " ", ""),
			status:   awbhubStatusLabel(cellAt(cells, 6)),
		}
		if airports := awbhubAirportRe.FindAllString(cellAt(cells, 1), -1); len(airports) > 0 {
			item.origin = airports[0]
			item.destination = airports[len(airports)-1]
		}
		item.departure, _ = awbhubPickTime(cellAt(cells, 2), "ATD", "ETD", "STD")
		item.arrival, item.arrivalKind = awbhubPickTime(cellAt(cells, 3), "ATA", "ETA", "STA")
		item.arrivalKind = awbhubKind(item.arrivalKind)
		if item.arrival == "" {
			item.arrival, _ = awbhubPickTime(rowText, "ATA", "ETA", "STA")
		}
		if pieceMatch := awbhubPiecesRe.FindStringSubmatch(rowText); pieceMatch != nil {
			item.pieces, _ = strconv.Atoi(pieceMatch[1])
		} else if pieceMatch := awbhubPiecesOnlyRe.FindStringSubmatch(rowText); pieceMatch != nil {
			item.pieces, _ = strconv.Atoi(pieceMatch[1])
		}
		if batchMatch := awbhubBatchRe.FindStringSubmatch(rowText); batchMatch != nil {
			item.batchLabel = batchMatch[1] + "/" + batchMatch[2]
		}
		legs = append(legs, item)
	}
	return legs
}

func awbhubBuildRecord(legs []awbhubLeg, pageText string) []map[string]any {
	if len(legs) == 0 {
		return nil
	}
	first := legs[0]
	status := awbhubOverallStatus(pageText)

	// 分批票：AWBHub 用「批次 k/n」标注后段航班的货量，一批一条记录
	batches := make([]awbhubLeg, 0, 2)
	for _, item := range legs {
		if item.batchLabel != "" {
			batches = append(batches, item)
		}
	}
	if len(batches) > 0 {
		records := make([]map[string]any, 0, len(batches))
		for _, batch := range batches {
			flightNumbers := first.flightNo
			if batch.flightNo != "" && batch.flightNo != first.flightNo {
				flightNumbers += "/" + batch.flightNo
			}
			record := map[string]any{
				"flight_no":      flightNumbers,
				"origin":         first.origin,
				"destination":    batch.destination,
				"departure_time": first.departure,
				"arrival_time":   batch.arrival,
				"arrival_kind":   batch.arrivalKind,
				"status":         firstNonEmptyString(status, batch.status, first.status),
				"batch_label":    batch.batchLabel,
			}
			if batch.pieces > 0 {
				record["pieces"] = batch.pieces
			}
			records = append(records, record)
		}
		return records
	}

	last := legs[len(legs)-1]
	flightNumbers := make([]string, 0, len(legs))
	for _, item := range legs {
		flightNumbers = append(flightNumbers, item.flightNo)
	}
	pieces := 0
	if match := awbhubPiecesRe.FindStringSubmatch(pageText); match != nil {
		pieces, _ = strconv.Atoi(match[1])
	}
	if pieces == 0 {
		pieces = last.pieces
	}
	if status == "" {
		status = last.status
	}
	record := map[string]any{
		"flight_no":      strings.Join(flightNumbers, "/"),
		"origin":         first.origin,
		"destination":    last.destination,
		"departure_time": first.departure,
		"arrival_time":   last.arrival,
		"arrival_kind":   last.arrivalKind,
		"status":         status,
	}
	if pieces > 0 {
		record["pieces"] = pieces
	}
	return []map[string]any{record}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// awbhubVisibleText 只取页面上看得见的文字。
// Next.js 会把整页数据塞进 <script>，直接 doc.Text() 会命中模板里的「未找到」等字样。
func awbhubVisibleText(doc *goquery.Document) string {
	body := doc.Find("body").Clone()
	if body.Length() == 0 {
		body = doc.Selection.Clone()
	}
	body.Find("script,style,template,noscript").Remove()
	return strings.Join(strings.Fields(body.Text()), " ")
}

func awbhubMovementTable(doc *goquery.Document) *goquery.Selection {
	var found *goquery.Selection
	doc.Find("table").EachWithBreak(func(_ int, table *goquery.Selection) bool {
		head := strings.Join(strings.Fields(table.Find("thead").Text()), " ")
		if head == "" {
			head = strings.Join(strings.Fields(table.Text()), " ")
		}
		if strings.Contains(head, "航班") && strings.Contains(head, "起飞时间") {
			found = table
			return false
		}
		return true
	})
	return found
}

// awbhubPickTime 依次尝试 ATD/ETD/STD 等标记，返回「日期 时间」和命中的标记。
// 兼容两种写法：2026-11-20 · 11:04 和 11月20日 · 11:04。
func awbhubPickTime(text string, markers ...string) (string, string) {
	for _, marker := range markers {
		pattern := regexp.MustCompile(`(?i)` + marker +
			`\s*(?:(\d{4})-(\d{2})-(\d{2})|(\d{1,2})月(\d{1,2})日)(?:\s*[·・]\s*(\d{2}:\d{2}))?`)
		match := pattern.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		value := ""
		if match[1] != "" {
			value = match[1] + "-" + match[2] + "-" + match[3]
		} else {
			month, _ := strconv.Atoi(match[4])
			day, _ := strconv.Atoi(match[5])
			year := time.Now().Year()
			candidate := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
			if candidate.After(time.Now().AddDate(0, 6, 0)) {
				candidate = time.Date(year-1, time.Month(month), day, 0, 0, 0, 0, time.Local)
			}
			value = candidate.Format("2006-01-02")
		}
		if match[6] != "" {
			value += " " + match[6]
		}
		return value, marker
	}
	return "", ""
}

// awbhubKind 把 ATD/ETA 之类的标记换算成落地口径。
func awbhubKind(marker string) string {
	switch strings.ToUpper(strings.TrimSpace(marker)) {
	case "ATA", "ATD":
		return "实际"
	case "ETA", "ETD":
		return "预计"
	case "STA", "STD":
		return "计划"
	}
	return ""
}

func awbhubStatusLabel(raw string) string {
	text := strings.TrimSpace(raw)
	switch {
	case strings.Contains(text, "已交付"), strings.Contains(text, "已到目的站"), strings.Contains(strings.ToLower(text), "delivered"):
		return "已交付"
	case strings.Contains(text, "已到达"), strings.Contains(strings.ToLower(text), "received"), strings.Contains(strings.ToLower(text), "arrived"):
		return "已到达"
	case strings.Contains(text, "运输中"), strings.Contains(strings.ToLower(text), "departed"):
		return "运输中"
	case strings.Contains(text, "已取消"), strings.Contains(strings.ToLower(text), "cancel"):
		return "已取消"
	}
	return text
}

func awbhubOverallStatus(pageText string) string {
	head := pageText
	if len(head) > 4000 {
		head = head[:4000]
	}
	for _, pair := range [][2]string{
		{"已交付", "已交付"},
		{"已到目的站", "已交付"},
		{"运输中", "运输中"},
		{"已到达", "已到达"},
		{"已取消", "已取消"},
	} {
		if strings.Contains(head, pair[0]) {
			return pair[1]
		}
	}
	return ""
}

func cellAt(cells []string, index int) string {
	if index < 0 || index >= len(cells) {
		return ""
	}
	return cells[index]
}
