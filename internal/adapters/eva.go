package adapters

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/ocr"
	"arrivaltracker/internal/rules"
)

// EVA Air Cargo（长荣航空货运，运单号前缀 695）适配器。
//
// 网站 https://www.brcargo.com/NEC_WEB/Tracking/QuickTracking/Index 是
// ASP.NET + jQuery 的传统页面，数据接口：
//
//	POST /NEC_WEB/Tracking/QuickTracking/QuickTrackingGet
//	prefix=695&AWBNo=<8 位序号>&_isRobot=N
//
// 调用前需要建立站点会话（否则接口可能返回一段 HTML 而不是 JSON）：
// GET 追踪页 → POST 取 QuickTracking 片段（拿 verification_id 与 Cookie）
// → POST QuickTrackingGet。会话缓存 10 分钟复用。
//
// 2026-12 起站点开启了图片验证码（页面的 reCAPTCHA v3 校验在无浏览器
// 环境下必然不过，于是每次查询都要带 4 位验证码）：
//
//	GET /NEC_WEB/Account/GenerateImage?key=<verification_id>
//
// 返回绑定该 verification_id 的验证码图（GIF），提交时经 ddddocr 识别后
// 填进 _verification_code。识别错误会返回 REASON_CODE=NEED_VERIFICATION_CODE，
// 换一张图重试（最多 evaCaptchaAttempts 次），连续失败时重建会话换 key。
const (
	EvaBase            = "https://www.brcargo.com"
	EvaIndexURL        = EvaBase + "/NEC_WEB/Tracking/QuickTracking/Index"
	EvaPartialURL      = EvaBase + "/NEC_WEB/Tracking/QuickTracking/QuickTrackingPartialView"
	EvaGetURL          = EvaBase + "/NEC_WEB/Tracking/QuickTracking/QuickTrackingGet"
	EvaCaptchaImageURL = EvaBase + "/NEC_WEB/Account/GenerateImage"
	evaCaptchaAttempts = 8
	evaNeedCaptchaCode = "NEED_VERIFICATION_CODE"
)

var (
	evaVerificationPattern = regexp.MustCompile(`id="QUTR00Verification_id"[^>]*value="([^"]+)"`)
	evaClockPattern        = regexp.MustCompile(`^(\d{1,2}):(\d{2})`)
	evaSuffixPattern       = regexp.MustCompile(`\(([^)]+)\)`)
	evaDateLayouts         = []string{"2006/01/02", "2006-01-02", "02/01/2006", "01/02/2006",
		"02Jan2006", "02 Jan 2006", "20060102"}
)

// 时间字段后缀 -> 时间类型（真实返回形如 "04:17 (Actual)"）
var evaTimeKinds = map[string]string{"actual": "实际", "estimated": "预计", "scheduled": "计划"}

// 货运状态代码 -> 中文
var evaStatusLabels = map[string]string{
	"RCS": "已收货",
	"FOH": "货站待运",
	"BKD": "已订舱",
	"DEP": "运输中",
	"MAN": "已装载",
	"ARR": "已落地",
	"RCF": "已到港",
	"NFD": "已通知收货人",
	"DLV": "已交付",
	"TFD": "已转运",
}

// EvaAirAdapter 长荣航空货运适配器（纯 HTTP）。
type EvaAirAdapter struct {
	fetchMu        sync.Mutex // 同航司串行：验证码与会话强绑定，并发会互相顶掉
	mu             sync.Mutex
	sessionAt      time.Time
	verificationID string

	clientOnce sync.Once
	http       *httpClient
}

// NewEvaAirAdapter 构造适配器。
func NewEvaAirAdapter() *EvaAirAdapter { return &EvaAirAdapter{} }

func (a *EvaAirAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	headers := map[string]string{
		"User-Agent":       DefaultUserAgent,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Accept-Language":  "en-US,en;q=0.9",
		"X-Requested-With": "XMLHttpRequest",
		"Origin":           EvaBase,
		"Referer":          EvaIndexURL,
	}
	return lazyClient(&a.clientOnce, &a.http, timeout, headers, true)
}

func (a *EvaAirAdapter) ensureSession(ctx context.Context, timeout time.Duration) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.sessionAt) < 10*time.Minute && a.verificationID != "" {
		return a.verificationID, nil
	}

	client := a.client()
	if _, err := client.get(ctx, EvaIndexURL, nil, nil, timeout); err != nil {
		return "", Errorf("建立长荣站点会话失败：%v", err)
	}
	partial, err := client.postForm(ctx, EvaPartialURL,
		url.Values{"prefix": {""}, "AWBNo": {""}},
		map[string]string{"Accept": "text/html, */*; q=0.01"}, timeout)
	if err != nil {
		return "", Errorf("建立长荣站点会话失败：%v", err)
	}

	a.verificationID = ""
	if match := evaVerificationPattern.FindStringSubmatch(partial.text); match != nil {
		a.verificationID = match[1]
	}
	a.sessionAt = time.Now()
	return a.verificationID, nil
}

// invalidateSession 丢弃缓存的会话（验证码连续失败时换一个 verification_id）。
func (a *EvaAirAdapter) invalidateSession() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionAt = time.Time{}
	a.verificationID = ""
}

// fetchCaptchaImage 拉一张绑定 verification_id 的验证码图。
func (a *EvaAirAdapter) fetchCaptchaImage(ctx context.Context, verificationID string, timeout time.Duration) ([]byte, error) {
	target := EvaCaptchaImageURL + "?key=" + url.QueryEscape(verificationID) +
		"&_=" + strconv.FormatInt(time.Now().UnixMilli(), 10)
	// 必须走 getRaw：验证码图是二进制，ReadBody 的字符集兜底解码会破坏字节。
	return a.client().getRaw(ctx, target,
		map[string]string{"Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8"}, timeout)
}

func (a *EvaAirAdapter) query(ctx context.Context, data url.Values, timeout time.Duration) (map[string]any, error) {
	client := a.client()
	var lastError error
	for attempt := 0; attempt < 2; attempt++ {
		response, err := client.postForm(ctx, EvaGetURL, data, nil, timeout)
		if err != nil {
			lastError = err
			if attempt == 0 {
				sleepWithContext(ctx, time.Second)
				continue
			}
			return nil, Errorf("请求长荣接口失败：%v", err)
		}
		if response.status >= 400 {
			return nil, Errorf("长荣接口返回 HTTP %d：%s", response.status, truncate(response.text, 200))
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
			// 会话缺失时站点会返回一段 HTML，重建会话后重试一次
			if attempt == 0 {
				a.mu.Lock()
				a.sessionAt = time.Time{}
				a.verificationID = ""
				a.mu.Unlock()
				sleepWithContext(ctx, 500*time.Millisecond)
				continue
			}
			return nil, Errorf("长荣接口返回了非 JSON 内容（可能被站点风控拦截，请稍后重试）")
		}
		return payload, nil
	}
	return nil, Errorf("长荣查询失败：%v", lastError)
}

// Fetch 查询一个运单。
func (a *EvaAirAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	// 验证码/会话强绑定：同一时刻只允许一个查询在跑，避免互相把对方的验证码顶掉。
	a.fetchMu.Lock()
	defer a.fetchMu.Unlock()

	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)
	prefix, serial := splitAWB(awb)
	attempts := evaCaptchaAttempts
	if parsed, ok := anyval.Int(request["max_captcha_attempts"]); ok && parsed > 0 {
		attempts = parsed
	}

	var payload map[string]any
	var lastError error
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			sleepWithContext(ctx, 500*time.Millisecond)
		}
		verificationID, err := a.ensureSession(ctx, timeout)
		if err != nil {
			return nil, err
		}
		image, err := a.fetchCaptchaImage(ctx, verificationID, timeout)
		if err != nil {
			lastError = Errorf("获取长荣验证码失败：%v", err)
			continue
		}
		code, err := ocr.Recognize(image)
		if err != nil {
			return nil, Errorf("长荣验证码识别不可用：%v（服务器需安装 python3 与 ddddocr，"+
				"或用 OCR_PYTHON 指定解释器）", err)
		}
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" {
			lastError = Errorf("长荣验证码识别结果为空")
			continue
		}

		payload, err = a.query(ctx, url.Values{
			"prefix":             {prefix},
			"AWBNo":              {serial},
			"_isRobot":           {"N"},
			"_verification_code": {code},
			"_verification_id":   {verificationID},
		}, timeout)
		if err != nil {
			lastError = err
			continue
		}
		// 验证码没过：换一张图重试；连续失败时连会话一起换。
		if anyval.Truthy(payload["RETURN_FLAG"]) == false &&
			strings.TrimSpace(anyval.AsString(payload["REASON_CODE"])) == evaNeedCaptchaCode {
			lastError = Errorf("长荣验证码识别错误（OCR=%s，第 %d 次）", code, attempt)
			if attempt%3 == 0 {
				a.invalidateSession()
			}
			continue
		}
		lastError = nil
		break
	}
	if lastError != nil {
		if payload == nil {
			return nil, Errorf("长荣查询失败：验证码连续 %d 次未通过或请求异常（%v）", attempts, lastError)
		}
		return nil, lastError
	}

	errorText := strings.TrimSpace(anyval.AsString(payload["DESCRIPTION"]))
	if flag, exists := payload["RETURN_FLAG"]; exists && flag == false && errorText != "" {
		return nil, Errorf("长荣返回提示：%s", errorText)
	}
	if strings.TrimSpace(anyval.AsString(payload["AWBNo"])) == "" {
		return nil, NoDataf("长荣未查询到运单 %s-%s 的追踪信息（可能运单号有误或该票尚未在长荣系统中建立）",
			prefix, serial)
	}

	records := buildEvaRecords(payload)
	if len(records) == 0 {
		return nil, Errorf("长荣运单 %s-%s 暂无航班段数据", prefix, serial)
	}

	debug, _ := json.Marshal(payload)
	debugText := string(debug)
	if len(debugText) > 2000 {
		debugText = debugText[:2000]
	}
	return &FetchResult{
		HTML:       "<pre id='br-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        firstNonEmpty(anyval.AsString(request["source_url"]), EvaIndexURL),
		StatusCode: 200,
		Records:    records,
	}, nil
}

// buildEvaRecords 把 QuickTrackingGet 的结果转成记录。
//
// 同一票货分几趟飞时（FlightInfoList 里有多段都到达最终目的站），每趟一行并标批次：
// 前面的中转段跟着批次合进同一行，落地/件数取该批到达目的站的那一段。
// 只有一段到达目的站时仍是整票一行（中转不算分批）。
func buildEvaRecords(payload map[string]any) []map[string]any {
	items := anyval.RawList(payload["FlightInfoList"])
	legs := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if leg, ok := item.(map[string]any); ok {
			legs = append(legs, leg)
		}
	}
	if len(legs) == 0 {
		return nil
	}

	destination := evaDestination(payload, legs)
	arrivals := make([]int, 0, len(legs))
	for index, leg := range legs {
		if evaLegArrival(leg) == destination {
			arrivals = append(arrivals, index)
		}
	}
	if len(arrivals) <= 1 {
		return []map[string]any{evaRecord(payload, legs, "")}
	}

	records := make([]map[string]any, 0, len(arrivals))
	for position, index := range arrivals {
		batch := make([]map[string]any, 0, len(legs))
		for _, leg := range legs[:index] {
			// 前面到达目的站的段属于别的批次，不能并进这一批
			if evaLegArrival(leg) == destination {
				continue
			}
			batch = append(batch, leg)
		}
		batch = append(batch, legs[index])
		label := itoaInt(position+1) + "/" + itoaInt(len(arrivals))
		records = append(records, evaRecord(payload, batch, label))
	}
	return records
}

// evaDestination 本票的最终目的站。
func evaDestination(payload map[string]any, legs []map[string]any) string {
	value := strings.TrimSpace(anyval.AsString(payload["To"]))
	if value == "" {
		value = strings.TrimSpace(anyval.AsString(legs[len(legs)-1]["Arrival"]))
	}
	return strings.ToUpper(value)
}

// evaLegArrival 航段的到达站（大写）。
func evaLegArrival(leg map[string]any) string {
	return strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["Arrival"])))
}

// evaRecord 把一段行程（一批或整票）转成一条记录：起飞取首段、落地取末段、
// 件数取末段；batchLabel 为空表示未分批。
func evaRecord(payload map[string]any, legs []map[string]any, batchLabel string) map[string]any {
	first, last := legs[0], legs[len(legs)-1]
	departure, departureKind := evaLegTime(first, "dep")
	arrival, arrivalKind := evaLegTime(last, "arr")
	// 站点只给了口径、没给钟面值时不要留下「预计到达时间：空」这种矛盾组合。
	if arrival == "" {
		arrivalKind = ""
	}
	record := map[string]any{
		"flight_no": strings.Join(dedupeStrings(mapStrings(legs, evaFlightNo)), "/"),
		"origin": strings.ToUpper(firstNonEmpty(
			anyval.AsString(first["Departure"]), anyval.AsString(payload["From"]))),
		"destination": strings.ToUpper(firstNonEmpty(
			anyval.AsString(last["Arrival"]), anyval.AsString(payload["To"]))),
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         evaStatusLabel(payload),
		"pieces":         koreanAirAsInt(last["Pieces"], payload["TotalPieces"]),
		"batch_label":    batchLabel,
	}
	if departure != "" && departureKind != "" {
		record["departure_kind"] = departureKind
	}
	return record
}

// evaParseTimeField 拆解 "04:17 (Actual)" → ("04:17", "实际")。
func evaParseTimeField(value any) (string, string) {
	text := strings.TrimSpace(anyval.AsString(value))
	if text == "" {
		return "", ""
	}
	clock := ""
	if match := evaClockPattern.FindStringSubmatch(text); match != nil {
		clock = pad2(atoiSafe(match[1])) + ":" + match[2]
	}
	kind := ""
	if suffix := evaSuffixPattern.FindStringSubmatch(text); suffix != nil {
		kind = evaTimeKinds[strings.ToLower(strings.TrimSpace(suffix[1]))]
	}
	return clock, kind
}

// evaParseDate 解析「只有日期」的字段（长荣用 2026/11/11 或 2026/11/14 00:00 这种写法）。
func evaParseDate(value any) (time.Time, bool) {
	text := strings.TrimSpace(anyval.AsString(value))
	if text == "" {
		return time.Time{}, false
	}
	runes := []rune(text)
	if len(runes) > 10 {
		text = string(runes[:10])
	}
	for _, layout := range evaDateLayouts {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// evaLegTime 取一段的起飞或到达时间，返回 (YYYY-MM-DD HH:MM, 时间类型)。
func evaLegTime(leg map[string]any, kind string) (string, string) {
	dateText := leg["DepartureDate"]
	rawTime := leg["DepartureTime"]
	if kind != "dep" {
		dateText = leg["ArrivalDate"]
		if dateText == nil || anyval.AsString(dateText) == "" {
			dateText = leg["DepartureDate"]
		}
		rawTime = leg["ArrivalTime"]
	}

	clock, timeKind := evaParseTimeField(rawTime)
	if clock == "" {
		return "", timeKind
	}
	base, ok := evaParseDate(dateText)
	if !ok {
		return clock, timeKind
	}
	hour, minute := 0, 0
	if parts := strings.SplitN(clock, ":", 2); len(parts) == 2 {
		hour = atoiSafe(parts[0])
		minute = atoiSafe(parts[1])
	}
	target := time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, base.Location())
	return target.Format("2006-01-02 15:04"), timeKind
}

func evaFlightNo(leg map[string]any) string {
	raw := strings.TrimSpace(anyval.AsString(leg["FlightNo"]))
	if raw == "" {
		return ""
	}
	vehicle := strings.ToLower(strings.TrimSpace(anyval.AsString(leg["Vehicle"])))
	// 非空运段（卡车等）在页面上会显示成 "BR / xxx"
	if vehicle != "" && vehicle != "air" && vehicle != "plane" && vehicle != "flight" {
		if strings.HasPrefix(strings.ToUpper(raw), "BR") {
			return raw
		}
		return "BR / " + raw
	}
	if strings.HasPrefix(strings.ToUpper(raw), "BR") {
		return raw
	}
	if isAllDigitsASCII(raw) {
		return "BR" + raw
	}
	return "BR " + raw
}

func evaStatusLabel(payload map[string]any) string {
	code := strings.ToUpper(strings.TrimSpace(anyval.AsString(payload["Status"])))
	if label, ok := evaStatusLabels[code]; ok {
		return label
	}
	return strings.TrimSpace(anyval.AsString(payload["CurrentStatus"]))
}
