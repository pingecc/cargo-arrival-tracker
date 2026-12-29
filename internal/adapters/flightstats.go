package adapters

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// FlightStats（Cirium）航班到达时间反查。
//
// 背景：加航（014）航班级网关故障期间（2026-12 实测连续多日 502，正常浏览器
// 手工查询同样报错），系统只能降级到站点级数据（无航班号/时间）或 AWBHub
// （只有起飞时间）。此时用已知航班号去 FlightStats 的航班追踪页反查
// 「实际承运航班」的到达时间，补齐落地时间。
//
// 该页面是服务端渲染的纯 HTML（无需浏览器/登录），按日期列出每个航段的
// 起飞/到达时间，并带 flightId 的详情链接；详情页顶部有 Scheduled /
// Estimated / Actual 三档到达时间与到达日期。
//
// 口径说明：航班到达 ≠ 货站里程碑（FAR/RCF），因此调用方必须把结果标为
// 「预计」，不要标「实际」——否则会误触发工作台的落地判定与自动停止。
const (
	flightStatsBase = "https://www.flightstats.com"
	flightStatsUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// FlightArrival 一次航班到达反查的结果。
type FlightArrival struct {
	Flight      string // AC34
	Origin      string // YVR
	Destination string // YYZ（末段到达站）
	Time        string // 2026-12-27 15:55（站方展示的目的地当地时区）
	Kind        string // 实际 / 预计 / 计划
	TZ          string // EST 等时区缩写（仅用于展示）
}

// fsTZOffsets 常见时区缩写 → UTC 偏移（小时）。只用于「已抵达/预计抵达」的
// 粗略判断，不需要分秒精度；未知缩写返回 false，由调用方退回本机时区比较。
var fsTZOffsets = map[string]float64{
	"UTC": 0, "GMT": 0,
	"EST": -5, "EDT": -4, "CST": -6, "CDT": -5, "MST": -7, "MDT": -6,
	"PST": -8, "PDT": -7, "AKST": -9, "AKDT": -8, "HST": -10,
	"CET": 1, "CEST": 2, "EET": 2, "EEST": 3, "BST": 1,
	"HKT": 8, "SGT": 8, "JST": 9, "KST": 9,
	"AEST": 10, "AEDT": 11, "NZST": 12, "NZDT": 13,
}

// InstantUTC 把展示时间（目的地当地时区）换算成 UTC 时刻。
// 时区缩写未知时返回 false，调用方退回本机时区比较。
func (f *FlightArrival) InstantUTC() (time.Time, bool) {
	offset, ok := fsTZOffsets[strings.TrimSpace(f.TZ)]
	if !ok {
		return time.Time{}, false
	}
	parsed, err := time.ParseInLocation("2006-01-02 15:04", f.Time, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.Add(time.Duration(-offset * float64(time.Hour))).UTC(), true
}

var (
	fsRowRe      = regexp.MustCompile(`<a class="past-upcoming-flights__LinkTableRow[^"]*" href="([^"]+)">([\s\S]*?)</a>`)
	fsTimeRe     = regexp.MustCompile(`(\d{2}:\d{2})(?:<span[^>]*>)\s*([A-Z]{2,4})`)
	fsAirportRe  = regexp.MustCompile(`>([A-Z]{3})</div>`)
	fsSectionRe  = regexp.MustCompile(`Flights for [^<]*?(\d{2}-[A-Z][a-z]{2}-\d{4})`)
	fsDateRe     = regexp.MustCompile(`(\d{2}-[A-Z][a-z]{2}-\d{4})`)
	fsKindTimeRe = regexp.MustCompile(`(Actual|Estimated|Scheduled)</div><div class="[^"]*">(\d{2}:\d{2})(?:<span[^>]*>)\s*([A-Z]{2,4})`)
)

var fsMonths = map[string]int{
	"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6,
	"Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12,
}

// fsParseStampDate "29-Dec-2026" → "2026-12-29"。
func fsParseStampDate(value string) string {
	match := fsDateRe.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return ""
	}
	parts := strings.Split(match[1], "-")
	if len(parts) != 3 {
		return ""
	}
	day, errDay := strconv.Atoi(parts[0])
	month, ok := fsMonths[parts[1]]
	if errDay != nil || !ok {
		return ""
	}
	year, errYear := strconv.Atoi(parts[2])
	if errYear != nil {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
}

// fsNormalizeFlight "AC034" → ("AC", "34")；去掉序号里的前导零。
func fsNormalizeFlight(flight string) (string, string) {
	cleaned := strings.ToUpper(strings.TrimSpace(flight))
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	index := 0
	for index < len(cleaned) && cleaned[index] >= 'A' && cleaned[index] <= 'Z' {
		index++
	}
	code := cleaned[:index]
	number := strings.TrimLeft(cleaned[index:], "0")
	if code == "" || number == "" {
		return "", ""
	}
	return code, number
}

// FlightStatsArrival 用航班号 + 出发日期反查末段航班的到达时间。
// departureDate 形如 "2026-12-27"（取自运单起飞时间）。
func FlightStatsArrival(ctx context.Context, flight, departureDate, proxyURL string) (*FlightArrival, error) {
	code, number := fsNormalizeFlight(flight)
	if code == "" || number == "" {
		return nil, fmt.Errorf("航班号无法识别：%q", flight)
	}
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(departureDate))
	if err != nil {
		return nil, fmt.Errorf("出发日期无法识别：%q", departureDate)
	}

	// 出发日当天查不到（跨日中转）就再试次日；行必须来自对应日期的章节，
	// 避免把页面上其它日期的航段当成这票的航班。
	var page string
	var rows []fsLegRow
	for _, offset := range []int{0, 1} {
		day := parsed.AddDate(0, 0, offset)
		stamp := day.Format("02-Jan-2006")
		target := fmt.Sprintf("%s/v2/flight-tracker/%s/%s?year=%04d&month=%02d&day=%02d",
			flightStatsBase, code, number, day.Year(), int(day.Month()), day.Day())
		page, err = fsFetchPage(ctx, target, proxyURL)
		if err != nil {
			return nil, err
		}
		if rows = fsParseRows(page, stamp); len(rows) > 0 {
			break
		}
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("FlightStats 未找到 %s 在 %s 前后的航段", flight, departureDate)
	}
	last := rows[len(rows)-1]

	// 用末段的 flightId 请求详情，拿到达日期与 Actual/Estimated/Scheduled。
	// href 里的 &amp; 必须还原成 &，否则参数被站点忽略、返回默认航班的页面
	// （2026-12-29 实测踩坑：结果取到最新一天的时间）。
	detailURL := flightStatsBase + strings.ReplaceAll(last.href, "&amp;", "&")
	detail, detailErr := fsFetchPage(ctx, detailURL, proxyURL)
	if detailErr != nil || !strings.Contains(detail, "Flight Arrival Times") {
		return nil, fmt.Errorf("FlightStats 详情页不可用（%s）：%v", detailURL, detailErr)
	}
	arrival, kind, tz := fsArrivalFromPage(detail)
	if arrival == "" {
		return nil, fmt.Errorf("FlightStats 详情页没有到达时间")
	}
	return &FlightArrival{
		Flight:      code + number,
		Origin:      last.origin,
		Destination: last.destination,
		Time:        arrival,
		Kind:        kind,
		TZ:          tz,
	}, nil
}

// fsFetchPage 抓取一个 FlightStats 页面（可经代理）。
func fsFetchPage(ctx context.Context, target, proxyURL string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", flightStatsUA)
	request.Header.Set("Accept", "text/html,application/xhtml+xml")

	var client *http.Client
	if parsed, parseErr := url.Parse(strings.TrimSpace(proxyURL)); parseErr == nil && parsed.Scheme != "" {
		client = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}}
	} else {
		client = NewClient(20*time.Second, false)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _, _ = io.Copy(io.Discard, response.Body); _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("FlightStats HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// fsLegRow 页面历史航班表里的一行（一个航段）。
type fsLegRow struct {
	href        string
	origin      string
	destination string
}

// fsFindDateRows 返回指定日期章节的 HTML 片段（找不到返回空）。
func fsFindDateRows(page, stamp string) string {
	sections := strings.Split(page, "Flights for ")
	for _, section := range sections {
		if strings.Contains(section, stamp) {
			if cut := strings.Index(section[200:], "Flights for "); cut >= 0 {
				return section[:200+cut]
			}
			return section
		}
	}
	return ""
}

// fsParseRows 解析指定日期章节里的航段行。
func fsParseRows(page, stamp string) []fsLegRow {
	section := fsFindDateRows(page, stamp)
	if section == "" {
		return nil
	}
	return fsParseRowsIn(section)
}

func fsParseRowsIn(fragment string) []fsLegRow {
	matches := fsRowRe.FindAllStringSubmatch(fragment, -1)
	rows := make([]fsLegRow, 0, len(matches))
	for _, match := range matches {
		airports := fsAirportRe.FindAllStringSubmatch(match[2], -1)
		if len(airports) < 2 {
			continue
		}
		rows = append(rows, fsLegRow{
			href:        match[1],
			origin:      airports[0][1],
			destination: airports[len(airports)-1][1],
		})
	}
	return rows
}

// fsArrivalFromPage 从详情页顶部「Flight Arrival Times」区块解析到达时间。
// 返回（"2026-12-27 15:55", 口径, 时区缩写）。
func fsArrivalFromPage(page string) (string, string, string) {
	index := strings.Index(page, "Flight Arrival Times")
	if index < 0 {
		return "", "", ""
	}
	fragment := page[index:]
	if len(fragment) > 6000 {
		fragment = fragment[:6000]
	}
	// 到达日期在区块标题后面第一处 DD-Mon-YYYY
	date := ""
	if match := fsDateRe.FindStringSubmatch(fragment); match != nil {
		date = fsParseStampDate(match[0])
	}
	kindByRank := map[string]string{"Actual": "实际", "Estimated": "预计", "Scheduled": "计划"}
	best := ""
	bestKind := ""
	bestTZ := ""
	for _, match := range fsKindTimeRe.FindAllStringSubmatch(fragment, -1) {
		kind := kindByRank[match[1]]
		if kind == "" {
			continue
		}
		if best == "" || rankOf(kind) > rankOf(bestKind) {
			best = match[2]
			bestKind = kind
			bestTZ = match[3]
		}
	}
	if best == "" || date == "" {
		return "", "", ""
	}
	return date + " " + best, bestKind, bestTZ
}

// rankOf 口径优先级：实际 > 预计 > 计划。
func rankOf(kind string) int {
	switch kind {
	case "实际":
		return 3
	case "预计":
		return 2
	case "计划":
		return 1
	}
	return 0
}
