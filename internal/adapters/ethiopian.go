package adapters

// 埃塞俄比亚航空货运（071）追踪页适配器。
//
// 站点：https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber=071-63166121
// 服务端渲染，普通 HTTP 即可拿到完整结果（航班段 + 运输历史），不需要浏览器。
//
// 页面结构：
//
//	摘要：<p>Origin</p><p class="strong">ICN</p> … Destination / Pieces / Weight
//	航班段：.flight-card 内 .route-text（"ICN → HKG"）、.flight-meta（"ET3673 • 2026-11-26"）、.status-badge
//	历史：.status-container 内 .status-font（事件名）、"from ADD to YYZ"、<strong>01-Dec-26 09:51:00</strong>

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"arrivaltracker/internal/rules"
)

const ethiopianTrackURL = "https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber={awb}"

var (
	ethiopianAirportRe = regexp.MustCompile(`\b[A-Z]{3}\b`)
	ethiopianLegRe     = regexp.MustCompile(`([A-Z0-9]{2,3}\s?\d{1,4})\s*[•·]\s*(\d{4}-\d{2}-\d{2})`)
	ethiopianRouteRe   = regexp.MustCompile(`from\s+([A-Z]{3})\s+to\s+([A-Z]{3})`)
	ethiopianPiecesRe  = regexp.MustCompile(`(\d+)\s*Pcs`)
)

// EthiopianAdapter 抓埃塞俄比亚航空货运追踪页。
type EthiopianAdapter struct {
	client *http.Client
}

// NewEthiopianAdapter 构造适配器。
func NewEthiopianAdapter() *EthiopianAdapter {
	return &EthiopianAdapter{client: NewClient(25*time.Second, false)}
}

// Fetch 抓取并解析，直接给出规范化记录。
func (a *EthiopianAdapter) Fetch(ctx context.Context, rule *rules.Rule, awbNumber string) (*FetchResult, error) {
	target := Render(ethiopianTrackURL, rule, awbNumber)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, Errorf("构造埃塞俄比亚航空请求失败：%v", err)
	}
	headers := DefaultHeaders()
	headers["Accept"] = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	headers["Accept-Language"] = "en-US,en;q=0.9"
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := a.client.Do(request)
	if err != nil {
		return nil, Errorf("访问埃塞俄比亚航空失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, Errorf("埃塞俄比亚航空返回 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, Errorf("读取埃塞俄比亚航空页面失败：%v", err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(raw)))
	if err != nil {
		return nil, Errorf("解析埃塞俄比亚航空页面失败：%v", err)
	}
	records, err := ParseEthiopian(doc, awbNumber)
	if err != nil {
		return nil, err
	}
	return &FetchResult{HTML: string(raw), URL: target, StatusCode: response.StatusCode, Records: records}, nil
}

type ethiopianLeg struct {
	flightNo    string
	origin      string
	destination string
	date        string
	status      string
}

type ethiopianEvent struct {
	name string
	from string
	to   string
	at   string
}

// ParseEthiopian 从页面解析出一条记录（整票一个批次，落地取目的站最早到达事件）。
func ParseEthiopian(doc *goquery.Document, awbNumber string) ([]map[string]any, error) {
	if doc == nil {
		return nil, Errorf("埃塞俄比亚航空页面为空")
	}
	text := strings.Join(strings.Fields(doc.Find("body").Text()), " ")
	if !strings.Contains(text, "AWB") {
		return nil, Errorf("埃塞俄比亚航空页面结构异常")
	}
	if regexp.MustCompile(`(?i)no records|not found|no data`).MatchString(text) {
		return nil, NoDataf("埃塞俄比亚航空没有 %s 的追踪数据", awbNumber)
	}

	summary := ethiopianSummary(doc)
	legs := ethiopianLegs(doc)
	events := ethiopianEvents(doc)
	if len(legs) == 0 && len(events) == 0 {
		return nil, Errorf("埃塞俄比亚航空页面没有解析到航班段")
	}

	origin := summary["origin"]
	destination := summary["destination"]
	if origin == "" && len(legs) > 0 {
		origin = legs[0].origin
	}
	if destination == "" && len(legs) > 0 {
		destination = legs[len(legs)-1].destination
	}

	departure := ""
	for _, event := range events {
		if event.from == origin && strings.Contains(event.name, "Departed") {
			departure = event.at
			break
		}
	}
	arrival := ""
	arrivalKind := ""
	// 优先取「Received From Flight」（实际到达），没有再退回「通知提货」
	for _, event := range events {
		if event.to == destination && strings.Contains(event.name, "Received") {
			arrival, arrivalKind = event.at, "实际"
			break
		}
	}
	if arrival == "" {
		for _, event := range events {
			if event.to == destination && strings.Contains(event.name, "notified") {
				arrival, arrivalKind = event.at, "实际"
				break
			}
		}
	}
	if departure == "" && len(legs) > 0 {
		departure = legs[0].date
	}
	if arrival == "" && len(legs) > 0 {
		arrival = legs[len(legs)-1].date
		arrivalKind = "计划"
	}

	flightNumbers := make([]string, 0, len(legs))
	delivered := len(legs) > 0
	for _, leg := range legs {
		flightNumbers = append(flightNumbers, leg.flightNo)
		if !strings.Contains(strings.ToLower(leg.status), "delivered") {
			delivered = false
		}
	}
	status := ""
	if delivered {
		status = "已交付"
	} else if len(legs) > 0 {
		status = legs[len(legs)-1].status
	}

	record := map[string]any{
		"flight_no":      strings.Join(flightNumbers, "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
	}
	if pieces := summary["pieces"]; pieces != "" {
		if value, err := strconv.Atoi(pieces); err == nil && value > 0 {
			record["pieces"] = value
		}
	}
	return []map[string]any{record}, nil
}

func ethiopianSummary(doc *goquery.Document) map[string]string {
	values := map[string]string{}
	doc.Find("p").Each(func(_ int, node *goquery.Selection) {
		label := strings.TrimSpace(node.Text())
		switch label {
		case "Origin", "Destination", "Pieces", "Weight":
			next := node.NextAllFiltered("p").First()
			value := strings.Join(strings.Fields(next.Text()), " ")
			switch label {
			case "Origin":
				values["origin"] = strings.ToUpper(strings.TrimSpace(value))
			case "Destination":
				values["destination"] = strings.ToUpper(strings.TrimSpace(value))
			case "Pieces":
				if match := ethiopianPiecesRe.FindStringSubmatch(value); match != nil {
					values["pieces"] = match[1]
				}
			case "Weight":
				values["weight"] = value
			}
		}
	})
	return values
}

func ethiopianLegs(doc *goquery.Document) []ethiopianLeg {
	legs := make([]ethiopianLeg, 0, 4)
	doc.Find(".flight-card").Each(func(_ int, card *goquery.Selection) {
		route := strings.Join(strings.Fields(card.Find(".route-text").First().Text()), " ")
		meta := strings.Join(strings.Fields(card.Find(".flight-meta").First().Text()), " ")
		airports := ethiopianAirportRe.FindAllString(route, -1)
		match := ethiopianLegRe.FindStringSubmatch(meta)
		if match == nil || len(airports) == 0 {
			return
		}
		legs = append(legs, ethiopianLeg{
			flightNo:    strings.ReplaceAll(match[1], " ", ""),
			origin:      airports[0],
			destination: airports[len(airports)-1],
			date:        match[2],
			status:      strings.TrimSpace(card.Find(".status-badge").First().Text()),
		})
	})
	return legs
}

func ethiopianEvents(doc *goquery.Document) []ethiopianEvent {
	events := make([]ethiopianEvent, 0, 12)
	doc.Find(".status-container").Each(func(_ int, node *goquery.Selection) {
		name := strings.TrimSpace(node.Find(".status-font").First().Text())
		if name == "" {
			return
		}
		body := strings.Join(strings.Fields(node.Text()), " ")
		route := ethiopianRouteRe.FindStringSubmatch(body)
		at := ""
		node.Find("strong").Each(func(_ int, strong *goquery.Selection) {
			value := strings.TrimSpace(strong.Text())
			if parsed, ok := parseEthiopianTime(value); ok {
				at = parsed
			}
		})
		event := ethiopianEvent{name: name, at: at}
		if route != nil {
			event.from, event.to = route[1], route[2]
		}
		events = append(events, event)
	})
	return events
}

func parseEthiopianTime(raw string) (string, bool) {
	layouts := []string{"02-Jan-06 15:04:05", "02-Jan-2006 15:04:05", "02-Jan-06 15:04", "02-Jan-2006 15:04"}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
			return parsed.Format("2006-01-02 15:04"), true
		}
	}
	return "", false
}
