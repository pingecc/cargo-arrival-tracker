package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/rules"
)

// 中国南方航空（运单号前缀 784）适配器。
//
// 链路（已在原 awb-tracker 服务实测验证）：
//  1. 预取查询页（session A，拿 __VIEWSTATE 全字段）；
//  2. 滑块：用**无 cookie** 客户端扫射 ValidateImage.ashx（62 个位置点 × 每张图 5 次机会，
//     验证记录一次性 + 秒级时效）；
//  3. 通过瞬间：GetAwbType → POSTback（txtImgId + cbIsInter=on 必带，否则表头有数据行空）；
//  4. 里程碑表解析（Local Time | City | FlightNo | Goods Status）。
//
// 单票耗时 1~90 秒（滑块命中时间随机），批量调用建议把规则里的 budget 调大。
const (
	csairBase = "https://tang.csair.com/EN/WebFace/Tang.WebFace.Cargo/AgentAwbBrower.aspx"
	csairUA   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	// 滑块接口的固定 Authorization（页面内置，非账号口令）
	csairAuthQuery    = "dGFuZzpmbGlHMjkqQGoyQTBHRQ=="
	csairRequestLimit = 40 * time.Second
)

var (
	csairInputPattern   = regexp.MustCompile(`<input[^>]*name="([^"]*)"[^>]*value="([^"]*)"`)
	csairRowPattern     = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	csairCellPattern    = regexp.MustCompile(`(?s)<t[dh][^>]*>(.*?)</t[dh]>`)
	csairTagPattern     = regexp.MustCompile(`<[^>]+>`)
	csairRowTimePattern = regexp.MustCompile(`^20\d{2}[-/]\d{2}[-/]\d{2} \d{2}:\d{2}`)
	csairFlightPattern  = regexp.MustCompile(`^[A-Z0-9]{2}\d{3,4}$`)
	csairDigitsPattern  = regexp.MustCompile(`^\d+$`)
	csairResultPattern  = regexp.MustCompile(`"resultCode"\s*:\s*"?(\d+)"?`)
	csairJSONPPattern   = regexp.MustCompile(`\((\{.*\})\)`)
	csairStripScript    = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>`)
)

// CSAIRAdapter 南方航空适配器（滑块验证 + WebForms 回传）。
type CSAIRAdapter struct {
	mu sync.Mutex // 同航司串行，避免滑块验证互相顶掉
}

// NewCSAIRAdapter 构造适配器。
func NewCSAIRAdapter() *CSAIRAdapter { return &CSAIRAdapter{} }

// Fetch 查询一票南航提单。
func (a *CSAIRAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if !isAllDigitsASCII(serial) || len(serial) != 8 {
		return nil, Errorf("南航提单号格式不合法：%s（应为 784-XXXXXXXX）", awb)
	}
	if skip, _ := anyvalBool(rule.Request["skip_check_digit"]); !skip && !checkAWBCheckDigit(serial) {
		return nil, Errorf("南航提单号 %s 模7校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号", awb)
	}

	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	baseURL := firstNonEmpty(anyval.AsString(request["page_url"]), csairBase)
	fullURL := fmt.Sprintf("%s?AwbPrefix=%s&AwbNo=%s&menuID=1", baseURL, prefix, serial)

	// 同航司串行：滑块验证是一次性会话，并发只会互相失效
	a.mu.Lock()
	defer a.mu.Unlock()

	// 1. 预取页面（session A）
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: csairRequestLimit, Jar: jar}
	page, err := csairGetBody(ctx, client, fullURL, nil)
	if err != nil {
		return nil, Errorf("南航页面打开失败：%v", shortenError(err))
	}
	fields := map[string]string{}
	for _, match := range csairInputPattern.FindAllStringSubmatch(page, -1) {
		fields[match[1]] = html.UnescapeString(match[2])
	}

	// 2. 滑块扫射（无 cookie 客户端）
	sliderStarted := time.Now()
	imageID, err := beatCSAIRSlider(ctx)
	if err != nil {
		return nil, Errorf("南航滑块验证失败：%v（可稍后重试）", err)
	}
	sliderSeconds := int(time.Since(sliderStarted).Seconds())

	// 3. 通过瞬间：GetAwbType + POSTback（同一 session）
	awbTypeBody := fmt.Sprintf(`{"awbPrefix":"%s","awbNo":"%s"}`, prefix, serial)
	if response, typeErr := csairPost(ctx, client, baseURL+"/GetAwbType", awbTypeBody,
		"application/json; charset=utf-8"); typeErr == nil {
		_ = response
	}

	form := url.Values{}
	for key, value := range fields {
		form.Set(key, value)
	}
	form.Set("__EVENTTARGET", "ctl00$ContentPlaceHolder1$btnBrow")
	form.Set("__EVENTARGUMENT", "")
	form.Set("ctl00$ContentPlaceHolder1$txtPrefix", prefix)
	form.Set("ctl00$ContentPlaceHolder1$txtNo", serial)
	form.Set("ctl00$ContentPlaceHolder1$txtImgId", imageID)
	// 国际件必勾，否则表头渲染但数据行空
	form.Set("ctl00$ContentPlaceHolder1$cbIsInter", "on")

	responseBody, err := csairPostForm(ctx, client, fullURL+"&imgid="+imageID, form)
	if err != nil {
		return nil, Errorf("南航查询提交失败：%v", shortenError(err))
	}
	response := string(responseBody)

	// 4. 解析
	milestones := parseCSAIRMilestones(response)
	if len(milestones) == 0 {
		if strings.Contains(response, "您需要通过验证") {
			return nil, Errorf("南航滑块验证时效窗口错过（sliderSeconds=%d），请稍后重试", sliderSeconds)
		}
		return nil, NoDataf("南航未查询到运单 %s 的追踪信息（请核对单号，或稍后重试）", prefix+"-"+serial)
	}

	record := milestoneRecord(milestones, commonStatusOf)
	debug, _ := json.Marshal(record["milestones"])
	records := csairSplitRecords(milestones)
	if len(records) == 0 {
		records = []map[string]any{record}
	}
	return &FetchResult{
		HTML: "<pre id='csair-result'>" + truncate(
			string(debug)+" sliderSeconds="+itoaInt(sliderSeconds), 2000) + "</pre>",
		URL:        firstNonEmpty(rule.SourceURL, baseURL),
		StatusCode: 200,
		Records:    records,
	}, nil
}

// csairSplitRecords 按「件数+重量」把里程碑拆成批次记录。
//
// 结果表的 Goods Status 区每行都带 Piece/Weight（同一批货的每条事件相同），
// 因此不同批次的件数/重量不同，可以据此把同一票的不同趟次分开：
// 每批的起飞取该批的「Flight has taken off」，落地取该批到达目的站的第一条事件。
// 只有一批（或分不出来）时返回 nil，调用方沿用原来的整票一行。
func csairSplitRecords(milestones []milestone) []map[string]any {
	if len(milestones) < 2 {
		return nil
	}
	pieces := make([]int, len(milestones))
	weights := make([]string, len(milestones))
	flights := make([]string, len(milestones))
	for index, item := range milestones {
		pieces[index] = item.Pieces
		weights[index] = item.Weight
		flights[index] = item.Flight
	}
	groups := groupRowsByBatch(pieces, weights, flights)
	if len(groups) <= 1 {
		return nil
	}

	records := make([]map[string]any, 0, len(groups))
	for index, group := range groups {
		if len(group.Rows) == 0 {
			continue
		}
		rows := make([]milestone, 0, len(group.Rows))
		for _, row := range group.Rows {
			rows = append(rows, milestones[row])
		}
		records = append(records, csairBatchRecord(rows, group.Pieces,
			batchLabelOf(index, len(groups))))
	}
	if len(records) < 2 {
		return nil
	}
	return records
}

// csairBatchRecord 一批（一趟或多趟航段）一行。
func csairBatchRecord(group []milestone, batchPieces int, batchLabel string) map[string]any {
	destination := ""
	for index := len(group) - 1; index >= 0; index-- {
		if station := strings.TrimSpace(group[index].Station); station != "" {
			destination = station
			break
		}
	}

	departure := ""
	for _, item := range group {
		if item.Flight == "" {
			continue
		}
		lowered := strings.ToLower(item.Event)
		if strings.Contains(lowered, "taken off") || strings.Contains(lowered, "departed") {
			departure = item.Time
			break
		}
	}
	origin := ""
	for _, item := range group {
		if item.Time == departure && item.Station != "" {
			origin = item.Station
			break
		}
	}
	if origin == "" && len(group) > 0 {
		origin = group[0].Station
	}

	// 落地：该批到达目的站的第一条事件（首批常常只有「Cargo has been received」，
// 后一批才有明确的「Flight has arrived」）
	arrival := ""
	arrivalEvent := ""
	for _, item := range group {
		if item.Station == destination && item.Station != "" {
			arrival = item.Time
			arrivalEvent = strings.TrimSpace(item.Event + " " + item.Desc)
			break
		}
	}
	arrivalKind := ""
	if arrival != "" {
		arrivalKind = arrivalKindFromEvent(arrivalEvent)
	}

	pieces := 0
	for _, item := range group {
		if item.Pieces > 0 && item.Pieces != batchPieces {
			continue
		}
		if item.Pieces > 0 {
			pieces = item.Pieces
			break
		}
	}
	if pieces == 0 {
		pieces = batchPieces
	}
	var piecePtr *int
	if pieces > 0 {
		value := pieces
		piecePtr = &value
	}

	return map[string]any{
		"flight_no":      uniqueFlights(group),
		"origin":         strings.TrimSpace(origin),
		"destination":    strings.TrimSpace(destination),
		"departure_time": normalizeMilestoneTime(departure),
		"arrival_time":   normalizeMilestoneTime(arrival),
		"arrival_kind":   arrivalKind,
		"status":         commonStatusOf(group),
		"pieces":         piecePtr,
		"batch_label":    batchLabel,
		"milestones":     milestoneMaps(group),
	}
}

// beatCSAIRSlider 无 cookie 扫射滑块，返回通过的 imgid。
// 每个图 5 次机会（retryCount=5），位置 5..355 步长 5 全覆盖（±5 容差）；
// 一轮没命中就换新图再来一轮（站点偶发只放行部分位置）。
func beatCSAIRSlider(ctx context.Context) (string, error) {
	// 整轮扫射复用同一个客户端（保持长连接，避免每次重新握手）
	noCookie := &http.Client{Timeout: 15 * time.Second}

	positions := make([]int, 0, 72)
	for x := 5; x <= 355; x += 5 {
		positions = append(positions, x)
	}

	lastErr := "扫射未命中"
	for pass := 0; pass < 2; pass++ {
		if err := ctx.Err(); err != nil {
			break
		}
		shuffled := make([]int, len(positions))
		copy(shuffled, positions)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		for start := 0; start+5 <= len(shuffled); start += 5 {
			if err := ctx.Err(); err != nil {
				return "", Errorf("等待超时（%v）", err)
			}
			imageID, err := newCSAIRPuzzle(ctx, noCookie)
			if err != nil {
				lastErr = "取滑块图失败：" + shortenError(err)
				continue
			}
			if hit, ok := tryCSAIRPositions(ctx, noCookie, imageID, shuffled[start:start+5]); ok {
				return hit, nil
			}
		}
	}
	return "", fmt.Errorf("滑块扫射失败：%s", lastErr)
}

// tryCSAIRPositions 在一张图上尝试若干个滑动位置。
func tryCSAIRPositions(ctx context.Context, client *http.Client, imageID string, positions []int) (string, bool) {
	for _, x := range positions {
		target := fmt.Sprintf("https://tang.csair.com/ValidateImage.ashx?imgid=%s&slidex=%d", imageID, x)
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(""))
		if err != nil {
			continue
		}
		request.Header.Set("User-Agent", csairUA)
		request.Header.Set("Content-Type", "application/json; charset=utf-8")
		response, err := client.Do(request)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			continue
		}
		if match := csairResultPattern.FindStringSubmatch(string(body)); match != nil && match[1] == "0" {
			return imageID, true
		}
	}
	return "", false
}

// newCSAIRPuzzle 获取一张新的滑块图 ID（JSONP 接口）。
func newCSAIRPuzzle(ctx context.Context, client *http.Client) (string, error) {
	target := fmt.Sprintf(
		"https://aircargo.csair.com/verify/verifyImage/getId?Authorization=%s"+
			"&width=360&height=160&timeout=5&errorRange=5&retryCount=5&r=%d&callback=cb",
		csairAuthQuery, rand.Intn(100000000))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", csairUA)
	request.Header.Set("Referer", "https://tang.csair.com/")
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	match := csairJSONPPattern.FindStringSubmatch(string(body))
	if match == nil {
		return "", fmt.Errorf("getId 响应异常：%.80s", string(body))
	}
	var payload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(match[1]), &payload); err != nil {
		return "", err
	}
	return payload.ID, nil
}

func csairPost(ctx context.Context, client *http.Client, target, body, contentType string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", csairUA)
	request.Header.Set("Content-Type", contentType)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	return io.ReadAll(response.Body)
}

func csairPostForm(ctx context.Context, client *http.Client, target string, form url.Values) ([]byte, error) {
	return csairPost(ctx, client, target, form.Encode(), "application/x-www-form-urlencoded")
}

func csairGetBody(ctx context.Context, client *http.Client, target string, headers map[string]string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", csairUA)
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

// ---- 解析 ----

// stripCSAIRCell 去标签并把空白压成单个空格（时间列的空格必须保留）。
func stripCSAIRCell(value string) string {
	text := csairTagPattern.ReplaceAllString(value, "")
	text = strings.ReplaceAll(text, "&nbsp;", "")
	var builder strings.Builder
	previousSpace := false
	for _, char := range text {
		if unicode.IsSpace(char) {
			if !previousSpace {
				builder.WriteRune(' ')
			}
			previousSpace = true
			continue
		}
		builder.WriteRune(char)
		previousSpace = false
	}
	return strings.TrimSpace(builder.String())
}

// parseCSAIRMilestones 从结果页解析里程碑（时间升序）。
//
// 结果表固定 6 列：Local Time | City | FlightNo | Goods Status | Piece | Weight。
// Piece/Weight 只在部分事件上有值（收运、装载、到达、提货），用来判定分批。
func parseCSAIRMilestones(page string) []milestone {
	page = csairStripScript.ReplaceAllString(page, "")

	type rowKey struct {
		when, event, flight string
		pieces              int
	}
	seen := map[rowKey]bool{}
	milestones := make([]milestone, 0, 8)

	for _, row := range csairRowPattern.FindAllStringSubmatch(page, -1) {
		cells := make([]string, 0, 8)
		for _, cell := range csairCellPattern.FindAllStringSubmatch(row[1], -1) {
			cells = append(cells, stripCSAIRCell(cell[1]))
		}
		if len(cells) < 3 || !csairRowTimePattern.MatchString(cells[0]) {
			continue
		}
		when := cells[0]
		city := csairCellAt(cells, 1)

		flight := csairCellAt(cells, 2)
		if !csairFlightPattern.MatchString(flight) {
			flight = ""
		}
		event := csairCellAt(cells, 3)
		if flight == "" && event != "" && !csairDigitsPattern.MatchString(event) {
			// 列数不足的旧版页面：退回到在剩余列里找航班号与状态
			flight, event = csairScanFlightAndEvent(cells[2:])
		}
		if event == "" {
			continue
		}

		pieces, _ := strconv.Atoi(csairCellAt(cells, 4))
		weight := csairCellAt(cells, 5)

		key := rowKey{when, event, flight, pieces}
		if seen[key] {
			continue
		}
		seen[key] = true
		milestones = append(milestones, milestone{
			Time:    when,
			Station: city,
			Flight:  flight,
			Event:   event,
			Desc:    truncate(strings.Join(cells, " "), 80),
			Pieces:  pieces,
			Weight:  weight,
		})
	}

	sortMilestones(milestones)
	return milestones
}

// csairCellAt 取第 index 列（越界返回空串）。
func csairCellAt(cells []string, index int) string {
	if index < 0 || index >= len(cells) {
		return ""
	}
	return strings.TrimSpace(cells[index])
}

// csairScanFlightAndEvent 在给定列里依次挑出航班号与状态文案。
func csairScanFlightAndEvent(cells []string) (string, string) {
	flight, event := "", ""
	for _, cell := range cells {
		switch {
		case flight == "" && csairFlightPattern.MatchString(cell):
			flight = cell
		case event == "" && !csairDigitsPattern.MatchString(cell):
			event = cell
		}
	}
	return flight, event
}

// anyvalBool 兼容 JSON 的 bool/字符串取值。
func anyvalBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		lowered := strings.ToLower(strings.TrimSpace(typed))
		if lowered == "1" || lowered == "true" || lowered == "yes" {
			return true, true
		}
		if lowered == "0" || lowered == "false" || lowered == "no" {
			return false, true
		}
	}
	return false, false
}
