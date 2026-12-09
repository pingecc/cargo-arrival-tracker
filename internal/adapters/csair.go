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
	"sort"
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
// 每批的起飞取该批的「Flight has taken off」，落地取该批航班在目的站的
// 到达节点（Flight has arrived）；没有到达节点时才退回目的站第一条事件。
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

	totalIndex, pendingPieces := csairReceiptTotalGroup(groups, milestones)
	if totalIndex >= 0 {
		// 收货总数行不是一批：把它并回第一批当里程碑，剩余件数补一条待运批次
		//（784-69701575：整票 45 件，第一批只装 31 件，剩 14 件还没飞）。
		totalRows := groups[totalIndex].Rows
		groups = append(groups[:totalIndex], groups[totalIndex+1:]...)
		for index := range groups {
			if len(groups[index].Rows) > 0 {
				groups[index].Rows = append(totalRows, groups[index].Rows...)
				break
			}
		}
	}

	// 批次顺序：有航班的批在前（按首条航班事件的时间），没航班的组（如组合表
	// Cargo Assembly 行凑成的「待运」组）排最后——它们还没排班。
	sort.SliceStable(groups, func(left, right int) bool {
		leftTime, leftOK := csairGroupFlightTime(groups[left], milestones)
		rightTime, rightOK := csairGroupFlightTime(groups[right], milestones)
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && rightOK {
			return leftTime < rightTime
		}
		return false
	})

	labels := len(groups)
	if pendingPieces > 0 {
		labels++
	}

	records := make([]map[string]any, 0, labels)
	for index, group := range groups {
		if len(group.Rows) == 0 {
			continue
		}
		rows := make([]milestone, 0, len(group.Rows))
		for _, row := range group.Rows {
			rows = append(rows, milestones[row])
		}
		records = append(records, csairBatchRecord(rows, milestones, group.Pieces,
			batchLabelOf(index, labels)))
	}
	if pendingPieces > 0 {
		records = append(records, csairPendingRecord(records, pendingPieces,
			batchLabelOf(len(records), labels)))
	}
	if len(records) < 2 {
		return nil
	}
	return records
}

// csairGroupFlightTime 该组首条带航班号事件的时间；没有航班行时 ok=false。
func csairGroupFlightTime(group batchGroup, milestones []milestone) (string, bool) {
	for _, row := range group.Rows {
		if flight := strings.TrimSpace(milestones[row].Flight); flight != "" {
			return milestones[row].Time, true
		}
	}
	return "", false
}

// csairReceiptTotalGroup 找出被当成独立批次的「收货总数行」。
//
// 784-69701575 形态：整票 45 件在始发站收货（收货行带 45/888，无航班号），
// 第一批只装 31 件（装载行带 31/648），剩下 14 件还没产生带件数的运输节点。
// 此时「件数 = 其它批次之和」的合计判定不成立（45 ≠ 31），总数行会被误当成
// 件数 45 的一批。识别条件：
//   - 该组件数严格大于其余各组件数之和；
//   - 组内全部是无航班号的收运类事件（Cargo/Air Waybill has been received）；
//   - 其余各组里至少有一个带航班号（说明确实已分批运输）。
//
// 返回该组下标与待运剩余件数（剩余 ≤ 0 时为 0）；找不到时 totalIndex = -1。
func csairReceiptTotalGroup(groups []batchGroup, milestones []milestone) (int, int) {
	sum := 0
	hasFlightBatch := false
	for _, group := range groups {
		sum += group.Pieces
		for _, row := range group.Rows {
			if strings.TrimSpace(milestones[row].Flight) != "" {
				hasFlightBatch = true
			}
		}
	}
	for index, group := range groups {
		if group.Pieces <= sum-group.Pieces {
			continue
		}
		ok := len(group.Rows) > 0
		for _, row := range group.Rows {
			item := milestones[row]
			if strings.TrimSpace(item.Flight) != "" || !isCargoReceiptEvent(item.Event) {
				ok = false
				break
			}
		}
		if ok && hasFlightBatch {
			return index, group.Pieces - (sum - group.Pieces)
		}
	}
	return -1, 0
}

// csairPendingRecord 尚未起运批次的占位记录（与东航待运批口径一致）。
func csairPendingRecord(records []map[string]any, pieces int, label string) map[string]any {
	origin, destination := "", ""
	if len(records) > 0 {
		if value, _ := records[0]["origin"].(string); value != "" {
			origin = value
		}
		if value, _ := records[len(records)-1]["destination"].(string); value != "" {
			destination = value
		}
	}
	return map[string]any{
		"flight_no":      "",
		"origin":         origin,
		"destination":    destination,
		"departure_time": "",
		"arrival_time":   "",
		"arrival_kind":   "",
		"status":         "运输中",
		"pieces":         &pieces,
		"batch_label":    label,
		"milestones":     []map[string]any{},
	}
}

// csairBatchRecord 一批（一趟或多趟航段）一行。
//
// all 是整票的全部里程碑：到达节点可能没带件数（按件数分组时会被分到别的批），
// 所以落地还要按航班号在全票里回查一遍。
func csairBatchRecord(group, all []milestone, batchPieces int, batchLabel string) map[string]any {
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

	// 落地只认 Goods Status 里的到达节点（Flight has arrived / 到达 / RCF）；
	// 目的站更早的「Air Waybill has been received」「Cargo has been received」
	// 只是单据/货站接收，不是飞机落地（784-69701612 用户反馈）。
	arrival, arrivalEvent := csairArrivalPoint(group, all, destination)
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

// csairArrivalPoint 一批货在目的站的落地时间与判定用的节点文案。
//
// 落地只认到达类节点（Goods Status 为 Flight has arrived / 到达 / RCF）：
// 目的站更早出现的「Air Waybill has been received」「Cargo has been received」
// 是单据/货站接收时间，可能早于飞机真正落地（784-69701612 用户反馈）。
//
// 查找顺序：
//  1. 全票里「目的站 + 该批航班号」的到达节点：到达节点常常没有件数，按件数分组
//     时可能被分到别的批，所以按航班号回查，避免落地取成同批别的记录；
//  2. 本批里的到达节点（该到达节点没写航班号时）；
//  3. 本批目的站的第一条事件（老数据首批确实没有到达节点），保持原来的兜底；
//     但该批所有事件都还在同一航站（尚未起飞）时不兜底，落地留空。
func csairArrivalPoint(group, all []milestone, destination string) (string, string) {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return "", ""
	}
	atDestination := func(item milestone) bool {
		return strings.EqualFold(strings.TrimSpace(item.Station), destination)
	}
	flights := map[string]bool{}
	for _, item := range group {
		if flight := strings.ToUpper(strings.TrimSpace(item.Flight)); flight != "" {
			flights[flight] = true
		}
	}
	for _, item := range all {
		if !atDestination(item) || !isArrivalEvent(item.Event) {
			continue
		}
		if flights[strings.ToUpper(strings.TrimSpace(item.Flight))] {
			return item.Time, csairMilestoneText(item)
		}
	}
	for _, item := range group {
		if !atDestination(item) || !isArrivalEvent(item.Event) {
			continue
		}
		return item.Time, csairMilestoneText(item)
	}
	// 兜底（取目的站第一条事件）只在该批确实「挪过地方」时生效：所有事件都还在
	// 同一个航站（尚未起飞，目的站只是从收货行推出来的）时，不能把收运时间当
	// 落地（784-69701575 第一批 CZ329 只装了 31 件、还没飞到 YVR）。
	stations := map[string]bool{}
	for _, item := range group {
		if station := strings.ToLower(strings.TrimSpace(item.Station)); station != "" {
			stations[station] = true
		}
	}
	if len(stations) < 2 {
		return "", ""
	}
	for _, item := range group {
		if atDestination(item) {
			return item.Time, csairMilestoneText(item)
		}
	}
	return "", ""
}

// csairMilestoneText 事件名 + 描述，用于判断落地口径。
func csairMilestoneText(item milestone) string {
	return strings.TrimSpace(item.Event + " " + item.Desc)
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
