package adapters

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/parser"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// Cargojet（货运航空，运单号前缀 489）追踪适配器。
//
// 站点 https://km.cargojet.com/ords/f?p=102:857:0::NO:::&tz=8:00 是
// Oracle APEX 19.2 页面（Page 857「Cargojet AWB Tracking」）。
//
// APEX 的表单提交不是普通 POST，而是把页面项打包进 p_json：
//
//	POST /ords/wwv_flow.accept
//	p_json={"salt": "...", "pageItems": {...}}
//	p_flow_id=102&p_flow_step_id=857&p_instance=...&p_page_submission_id=...
//	p_request=P857_TRACK&p_reload_on_submit=A
//
// 其中 salt 与 protected 每次打开页面都会变，必须从页面里取。
// 提交后返回整页 HTML，查询结果在页面表格中；结果表按表头文本定位列。
const (
	CargoJetPageURL   = "https://km.cargojet.com/ords/f?p=102:857:0::NO:::&tz=8:00"
	CargoJetAcceptURL = "https://km.cargojet.com/ords/wwv_flow.accept"
)

// 表头关键词 -> 字段
var cargoJetStationWords = []string{"station", "airport", "port", "terminal", "站", "机场"}

// CargoJetAdapter 纯 HTTP 适配器：APEX 页面会话 + p_json 提交。
type CargoJetAdapter struct {
	mu           sync.Mutex
	pageLoadedAt time.Time
	form         map[string]string

	clientOnce sync.Once
	http       *httpClient
}

// NewCargoJetAdapter 构造适配器。
func NewCargoJetAdapter() *CargoJetAdapter { return &CargoJetAdapter{} }

func (a *CargoJetAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
		"Origin":          "https://km.cargojet.com",
		"Referer":         CargoJetPageURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, true)
}

// matchCargoJetField 按表头文本判断列含义（先判时间列，避免 Departure 被当成起飞机场）。
func matchCargoJetField(label string) string {
	text := strings.ToLower(strings.TrimSpace(label))
	if text == "" {
		return ""
	}
	isStation := false
	for _, word := range cargoJetStationWords {
		if strings.Contains(text, word) {
			isStation = true
			break
		}
	}

	if strings.Contains(text, "arriv") && !isStation {
		// 同一个页面可能同时有「预计到达」「实际到达」两列；先按口径区分，
		// 分不出来时退回通用 arrival_time（口径留空）。
		switch {
		case containsAny(text, "actual", "ata", "实际"):
			return "arrival_actual"
		case containsAny(text, "estimated", "estimate", "eta", "预计"):
			return "arrival_estimated"
		case containsAny(text, "scheduled", "schedule", "planned", "plan", "sta", "计划"):
			return "arrival_scheduled"
		}
		return "arrival_time"
	}
	if strings.Contains(text, "depart") && !isStation {
		return "departure_time"
	}
	if strings.Contains(text, "到达") || strings.Contains(text, "落地") {
		switch {
		case strings.Contains(text, "实际"):
			return "arrival_actual"
		case strings.Contains(text, "预计"):
			return "arrival_estimated"
		case strings.Contains(text, "计划"):
			return "arrival_scheduled"
		}
		return "arrival_time"
	}
	if strings.Contains(text, "起飞") {
		return "departure_time"
	}
	if strings.Contains(text, "flight") || strings.Contains(text, "航班") {
		return "flight_no"
	}
	switch text {
	case "origin", "from", "pol", "origin station", "departure station":
		return "origin"
	case "destination", "to", "pod", "dest", "arrival station":
		return "destination"
	}
	if strings.Contains(text, "status") || strings.Contains(text, "状态") {
		return "status"
	}
	return ""
}

// parseCargoJetHTML 从结果页 HTML 解析出一行记录（落地时间取最后一段）。
func parseCargoJetHTML(pageHTML string, now time.Time) ([]map[string]any, error) {
	document, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, Errorf("Cargojet 返回页面无法解析：%v", err)
	}
	pageText := parser.SelectionText(document.Selection)
	lowered := strings.ToLower(pageText)
	if strings.Contains(lowered, "not valid") || strings.Contains(lowered, "can not be empty") {
		return nil, Errorf("Cargojet 认为运单号无效（AWB number is not valid）")
	}

	var bestRows [][]string
	bestColumns := map[string]int{}
	document.Find("table").Each(func(_ int, table *goquery.Selection) {
		rows := table.Find("tr")
		if rows.Length() < 2 {
			return
		}
		headerCells := make([]string, 0, 16)
		rows.First().Find("th, td").Each(func(_ int, cell *goquery.Selection) {
			headerCells = append(headerCells, parser.SelectionText(cell))
		})
		columns := map[string]int{}
		for index, label := range headerCells {
			field := matchCargoJetField(label)
			if field != "" {
				if _, exists := columns[field]; !exists {
					columns[field] = index
				}
			}
		}
		_, hasArrival := columns["arrival_time"]
		if !hasArrival {
			for _, field := range []string{"arrival_actual", "arrival_estimated", "arrival_scheduled"} {
				if _, exists := columns[field]; exists {
					hasArrival = true
					break
				}
			}
		}
		_, hasFlight := columns["flight_no"]
		_, hasOrigin := columns["origin"]
		if !hasArrival && !(hasFlight && hasOrigin) {
			return
		}
		body := make([][]string, 0, rows.Length())
		rows.Slice(1, rows.Length()).Each(func(_ int, row *goquery.Selection) {
			cells := make([]string, 0, 16)
			row.Find("td, th").Each(func(_ int, cell *goquery.Selection) {
				cells = append(cells, parser.SelectionText(cell))
			})
			body = append(body, cells)
		})
		if len(body) > len(bestRows) {
			bestRows = body
			bestColumns = columns
		}
	})
	if len(bestRows) == 0 {
		return nil, nil
	}

	cell := func(row []string, field string) string {
		index, exists := bestColumns[field]
		if !exists || index >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[index])
	}

	first, last := bestRows[0], bestRows[len(bestRows)-1]
	// 落地时间按「实际 > 预计 > 计划 > 未标注」取最后一行的对应列，并带出口径。
	arrivalRaw := ""
	arrivalKind := ""
	for _, candidate := range []struct{ field, kind string }{
		{"arrival_actual", "实际"},
		{"arrival_estimated", "预计"},
		{"arrival_scheduled", "计划"},
		{"arrival_time", ""},
	} {
		if _, exists := bestColumns[candidate.field]; !exists {
			continue
		}
		if value := cell(last, candidate.field); value != "" {
			arrivalRaw = value
			arrivalKind = candidate.kind
			break
		}
	}
	departureRaw := cell(first, "departure_time")
	arrival, _ := timestr.Normalize(arrivalRaw, nil, now)
	departure, _ := timestr.Normalize(departureRaw, nil, now)

	flights := make([]string, 0, len(bestRows))
	for _, row := range bestRows {
		if value := cell(row, "flight_no"); value != "" {
			flights = append(flights, value)
		}
	}
	return []map[string]any{{
		"flight_no":      strings.Join(dedupeStrings(flights), "/"),
		"origin":         strings.ToUpper(cell(first, "origin")),
		"destination":    strings.ToUpper(cell(last, "destination")),
		"departure_time": firstNonEmpty(departure, departureRaw),
		"arrival_time":   firstNonEmpty(arrival, arrivalRaw),
		"arrival_kind":   kindIfNotEmpty(arrivalKind, firstNonEmpty(arrival, arrivalRaw)),
		"status":         cell(last, "status"),
		"pieces":         nil,
		"batch_label":    "",
	}}, nil
}

func (a *CargoJetAdapter) loadForm(ctx context.Context, pageURL string, timeout time.Duration) (map[string]string, error) {
	client := a.client()
	var lastError error
	for attempt := 0; attempt < 2; attempt++ {
		response, err := client.get(ctx, pageURL, nil, nil, timeout)
		if err != nil {
			lastError = err
			if attempt == 0 {
				sleepWithContext(ctx, time.Second)
				continue
			}
			return nil, Errorf("打开 Cargojet 追踪页失败：%v", err)
		}
		if response.status >= 400 {
			return nil, Errorf("Cargojet 追踪页返回 HTTP %d", response.status)
		}
		document, parseErr := goquery.NewDocumentFromReader(strings.NewReader(response.text))
		if parseErr != nil {
			return nil, Errorf("Cargojet 追踪页无法解析：%v", parseErr)
		}
		fields := map[string]string{}
		document.Find("input").Each(func(_ int, tag *goquery.Selection) {
			name, _ := tag.Attr("name")
			ident, _ := tag.Attr("id")
			value, _ := tag.Attr("value")
			if name != "" {
				fields[name] = value
			}
			if ident != "" {
				fields["#"+ident] = value
			}
		})
		if fields["#pSalt"] == "" || fields["#pPageItemsProtected"] == "" {
			return nil, Errorf("Cargojet 页面结构异常：缺少 APEX 会话字段")
		}
		a.mu.Lock()
		a.pageLoadedAt = time.Now()
		a.form = fields
		a.mu.Unlock()
		return fields, nil
	}
	return nil, Errorf("打开 Cargojet 追踪页失败：%v", lastError)
}

func (a *CargoJetAdapter) ensureForm(ctx context.Context, pageURL string, timeout time.Duration) (map[string]string, error) {
	a.mu.Lock()
	if len(a.form) > 0 && time.Since(a.pageLoadedAt) < 10*time.Minute {
		form := a.form
		a.mu.Unlock()
		return form, nil
	}
	a.mu.Unlock()
	return a.loadForm(ctx, pageURL, timeout)
}

// Fetch 查询一个运单。
func (a *CargoJetAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), CargoJetPageURL)
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)
	prefix, serial := splitAWB(awb)

	client := a.client()
	var lastError error
	for attempt := 0; attempt < 2; attempt++ {
		form, err := a.ensureForm(ctx, pageURL, timeout)
		if err != nil {
			return nil, err
		}
		pJSON := map[string]any{
			"salt": form["#pSalt"],
			"pageItems": map[string]any{
				"itemsToSubmit": []any{
					map[string]any{"n": "P857_AWBPRE", "v": prefix},
					map[string]any{"n": "P857_AWBNUM", "v": serial},
					map[string]any{"n": "P857_WTUNIT", "v": ""},
					map[string]any{"n": "P857_VUNIT", "v": ""},
				},
				"protected":           form["#pPageItemsProtected"],
				"rowVersion":          "",
				"formRegionChecksums": []any{},
			},
		}
		encoded, err := json.Marshal(pJSON)
		if err != nil {
			return nil, Errorf("Cargojet 提交参数序列化失败：%v", err)
		}
		data := url.Values{
			"p_json":               {string(encoded)},
			"p_flow_id":            {firstNonEmpty(form["p_flow_id"], "102")},
			"p_flow_step_id":       {firstNonEmpty(form["p_flow_step_id"], "857")},
			"p_instance":           {form["p_instance"]},
			"p_page_submission_id": {form["p_page_submission_id"]},
			"p_request":            {"P857_TRACK"},
			"p_reload_on_submit":   {"A"},
		}

		response, err := client.postForm(ctx, CargoJetAcceptURL, data, nil, timeout)
		if err != nil {
			lastError = err
			if attempt == 0 {
				a.mu.Lock()
				a.form = map[string]string{}
				a.mu.Unlock()
				sleepWithContext(ctx, time.Second)
				continue
			}
			return nil, Errorf("提交 Cargojet 查询失败：%v", err)
		}
		if response.status >= 400 {
			return nil, Errorf("Cargojet 查询返回 HTTP %d", response.status)
		}

		records, err := parseCargoJetHTML(response.text, time.Now())
		if err != nil {
			return nil, err
		}
		if len(records) > 0 {
			page := response.text
			if len(page) > 60000 {
				page = page[:60000]
			}
			return &FetchResult{
				HTML:       page,
				URL:        firstNonEmpty(anyval.AsString(request["source_url"]), pageURL),
				StatusCode: 200,
				Records:    records,
			}, nil
		}
		// 可能会话过期：重新取一次表单再试
		a.mu.Lock()
		a.form = map[string]string{}
		a.mu.Unlock()
		if attempt == 0 {
			sleepWithContext(ctx, time.Second)
			continue
		}
		return nil, NoDataf("Cargojet 未查询到运单 %s-%s 的追踪信息（可能运单号有误或该票暂无轨迹）",
			prefix, serial)
	}
	return nil, Errorf("Cargojet 查询失败：%v", lastError)
}
