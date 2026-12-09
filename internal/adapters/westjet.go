package adapters

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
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

// WestJet Cargo（西捷货运，运单号前缀 838）追踪适配器。
//
// 站点是 SmartKargo 平台上的 ASP.NET WebForms 页面，数据服务端直接渲染，
// 一条 GET 就能拿到全部轨迹：
//
//	GET https://westjet.smartkargo.com/FrmAWBTracking.aspx?AWBPrefix=838&AWBNo=30387674
//
// gvBkAcInfo 表格由两段组成：
//  1. 计划段（Status=Booked），Flight# 单元格里带起降时刻；
//  2. 实际段（Milestone=Arrived），按 ULD 分行。
//
// 落地时间取目的站实际到达中最晚的 Flight DateTime (LT)，标记为「实际」；
// 还没有实际到达时用计划段最后一段的到达时刻，标记为「计划」。
const WestJetPageURL = "https://westjet.smartkargo.com/FrmAWBTracking.aspx"

var (
	// "WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00"
	westjetSegmentPattern = regexp.MustCompile(
		`([A-Z0-9]{2}\d{1,4})\s+([A-Z]{3})\s+(\d{2}/\d{2}/\d{4}\s+\d{2}:\d{2})` +
			`\s*-\s*([A-Z]{3})\s+(\d{2}/\d{2}/\d{4}\s+\d{2}:\d{2})`)
	westjetFlightPattern = regexp.MustCompile(`([A-Z0-9]{2}\d{1,4})`)
	westjetPiecesPattern = regexp.MustCompile(`(\d+)`)
)

var westjetMilestoneLabels = map[string]string{
	"arrived":    "已落地",
	"departed":   "运输中",
	"manifested": "已配载",
	"received":   "已收货",
	"delivered":  "已交付",
}

// WestJetAdapter 纯 HTTP 适配器：单次 GET 即返回服务端渲染的轨迹。
type WestJetAdapter struct {
	clientOnce sync.Once
	http       *httpClient
}

// NewWestJetAdapter 构造适配器。
func NewWestJetAdapter() *WestJetAdapter { return &WestJetAdapter{} }

func (a *WestJetAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, false)
}

func westjetLabel(document *goquery.Selection, key string) string {
	node := document.Find(`[id$="` + key + `"]`).First()
	if node.Length() == 0 {
		return ""
	}
	return parser.SelectionText(node)
}

func westjetRowCells(row *goquery.Selection) []string {
	cells := make([]string, 0, 12)
	row.Find("td, th").Each(func(_ int, cell *goquery.Selection) {
		cells = append(cells, parser.SelectionText(cell))
	})
	return cells
}

// parseWestJetHTML 从追踪页解析出记录（每个运单一行）。
func parseWestJetHTML(pageHTML string) ([]map[string]any, error) {
	document, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, Errorf("WestJet 返回页面无法解析：%v", err)
	}
	pageText := parser.SelectionText(document.Selection)
	noRecords := strings.Contains(pageText, "No Records Found")

	awb := westjetLabel(document.Selection, "lblAWBNo")
	origin := strings.ToUpper(westjetLabel(document.Selection, "lblOrigin"))
	destination := strings.ToUpper(westjetLabel(document.Selection, "lblDestination"))
	piecesText := westjetLabel(document.Selection, "lblPcs")
	var pieces *int
	if match := westjetPiecesPattern.FindStringSubmatch(piecesText); match != nil {
		if value, err := strconv.Atoi(match[1]); err == nil {
			pieces = &value
		}
	}
	_ = awb

	hasGrid := document.Find(`[id$="gvBkAcInfo"]`).Length() > 0
	if !hasGrid {
		if noRecords {
			return nil, NoDataf("WestJet 未查询到该运单（No Records Found）")
		}
		return nil, nil
	}

	// 页面里「计划段」和「实际段」可能是两张表，也可能在同一张表里分段，
	// 这里按行顺序扫，遇到表头就切换模式，两种布局都能处理
	type bookedSegment struct {
		flight string
		from   string
		depart string
		to     string
		arrive string
	}
	type westjetArrival struct {
		station     string
		flight      string
		flightDT    string
		eventDT     string
		origin      string
		destination string
	}

	booked := make([]bookedSegment, 0, 4)
	arrivals := make([]westjetArrival, 0, 4)
	mode := ""

	document.Find("tr").Each(func(_ int, row *goquery.Selection) {
		cells := westjetRowCells(row)
		if len(cells) == 0 {
			return
		}
		nonEmpty := false
		for _, cell := range cells {
			if cell != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			return
		}

		head := strings.ToLower(strings.TrimSpace(cells[0]))
		for _, cell := range cells {
			if strings.TrimSpace(strings.ToLower(cell)) == "milestone" {
				mode = "milestone"
				return
			}
		}
		if head == "status" && containsSubstring(cells, "flight") {
			mode = "booked"
			return
		}

		switch {
		case mode == "booked" && head == "booked" && len(cells) >= 6:
			flightCell := cells[5]
			if match := westjetSegmentPattern.FindStringSubmatch(flightCell); match != nil {
				booked = append(booked, bookedSegment{
					flight: match[1], from: match[2], depart: match[3],
					to: match[4], arrive: match[5],
				})
				return
			}
			if match := westjetFlightPattern.FindStringSubmatch(flightCell); match != nil {
				booked = append(booked, bookedSegment{flight: match[1], from: cells[1], to: cells[2]})
			}
		case mode == "milestone" && len(cells) >= 9 && head != "station":
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(cells[1])), "arriv") {
				return
			}
			arrivals = append(arrivals, westjetArrival{
				station:     strings.ToUpper(cells[0]),
				flight:      strings.ToUpper(strings.TrimSpace(cells[4])),
				flightDT:    cells[5],
				eventDT:     cells[6],
				origin:      strings.ToUpper(cells[7]),
				destination: strings.ToUpper(cells[8]),
			})
		}
	})

	if len(booked) == 0 && len(arrivals) == 0 {
		if noRecords {
			return nil, NoDataf("WestJet 未查询到该运单（No Records Found）")
		}
		return nil, nil
	}

	flights := make([]string, 0, len(booked))
	for _, segment := range booked {
		if segment.flight != "" && !containsString(flights, segment.flight) {
			flights = append(flights, segment.flight)
		}
	}

	departure := ""
	plannedArrival := ""
	for _, segment := range booked {
		if segment.depart != "" && departure == "" {
			departure = segment.depart
		}
		if segment.arrive != "" {
			plannedArrival = segment.arrive
		}
	}

	// 目的站的实际到达（可能按 ULD 分多行，取最晚一条）
	actualArrival := ""
	for _, item := range arrivals {
		if destination != "" && item.destination != destination {
			continue
		}
		candidate := item.flightDT
		if candidate == "" {
			candidate = item.eventDT
		}
		if candidate == "" {
			continue
		}
		if actualArrival == "" {
			actualArrival = candidate
			continue
		}
		_, current := timestr.Normalize(actualArrival, nil, time.Now())
		_, fresh := timestr.Normalize(candidate, nil, time.Now())
		if fresh != nil && (current == nil || fresh.After(*current)) {
			actualArrival = candidate
		}
	}

	arrival := ""
	kind := ""
	switch {
	case actualArrival != "":
		arrival, kind = actualArrival, "实际"
	case plannedArrival != "":
		arrival, kind = plannedArrival, "计划"
	}

	status := ""
	switch {
	case actualArrival != "":
		status = "已落地"
	case len(arrivals) > 0:
		// 只在中转站落地、目的站未到
		status = "运输中"
	case len(booked) > 0:
		status = "已预订"
	}

	return []map[string]any{{
		"flight_no":      strings.Join(flights, "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": westjetFormat(departure),
		"arrival_time":   westjetFormat(arrival),
		"arrival_kind":   kindIfNotEmpty(kind, arrival),
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
	}}, nil
}

func containsSubstring(cells []string, target string) bool {
	for _, cell := range cells {
		if strings.Contains(strings.ToLower(cell), target) {
			return true
		}
	}
	return false
}

func kindIfNotEmpty(kind, value string) string {
	if value == "" {
		return ""
	}
	return kind
}

func westjetFormat(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	display, parsed := timestr.Normalize(text, nil, time.Now())
	if parsed == nil {
		return text
	}
	return display
}

// Fetch 查询一个运单。
func (a *WestJetAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	prefix, serial := splitAWB(awb)
	if serial == "" {
		serial = prefix
		prefix = firstNonEmpty(anyval.AsString(request["code"]), "838")
	}
	number := prefix + "-" + serial
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)

	params := url.Values{
		"AWBPrefix": {prefix},
		"AWBNo":     {serial},
		"_":         {strconv.FormatInt(time.Now().UnixMilli(), 10)},
	}
	client := a.client()
	response, err := client.get(ctx, WestJetPageURL, params, nil, timeout)
	if err != nil {
		return nil, Errorf("请求 WestJet 接口失败：%v", err)
	}
	if response.status >= 400 {
		return nil, Errorf("WestJet 接口返回 HTTP %d", response.status)
	}

	records, err := parseWestJetHTML(response.text)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, NoDataf("WestJet 未查询到运单 %s 的追踪信息", number)
	}

	page := response.text
	if runes := []rune(page); len(runes) > 80000 {
		page = string(runes[:80000])
	}
	source := anyval.AsString(request["source_url"])
	if source == "" {
		source = WestJetPageURL + "?AWBPrefix=" + prefix + "&AWBNo=" + serial
	}
	return &FetchResult{HTML: page, URL: source, StatusCode: 200, Records: records}, nil
}
