package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/encoding/simplifiedchinese"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/ocr"
	"arrivaltracker/internal/rules"
)

// 中国东方航空（运单号前缀 112）适配器。
//
// 链路（已在原 awb-tracker 服务实测验证）：
//  1. GET 表单页（GBK）→ 取 __VIEWSTATE / __EVENTVALIDATION；
//  2. 同 session 拉验证码图片 → ddddocr 识别（识别错误自动换图，最多 8 次）；
//  3. 完整字段 POST（rowid/clientOffset/txtAwbs 尾逗号等隐藏域）；
//  4. 解析里程碑（出发 / 到达 / 货物到达 / 货物提取…）。
//
// 验证码识别依赖本机 Python + ddddocr（见 internal/ocr）。
const (
	ceairHost = "http://cargo2.ceair.com"
	ceairUA   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	ceairDefaultAttempts = 8
	ceairRequestTimeout  = 40 * time.Second
)

var (
	ceairRowPattern    = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	ceairCellPattern   = regexp.MustCompile(`(?s)<t[dh][^>]*>(.*?)</t[dh]>`)
	ceairTagPattern    = regexp.MustCompile(`<[^>]+>`)
	ceairDatePattern   = regexp.MustCompile(`(20\d{2})[-/]?(\d{2})[-/]?(\d{2})`)
	ceairTimePattern   = regexp.MustCompile(`(\d{1,2}):(\d{2})`)
	ceairHanPattern    = regexp.MustCompile(`^[\p{Han}]{2,5}$`)
	ceairFlightPattern = regexp.MustCompile(`^(CK|MU|FM|9C|CA|CZ)?\d{3,4}$`)
	ceairDigitsPattern = regexp.MustCompile(`^\d{8}$`)
	ceairFieldPattern  = regexp.MustCompile(`name="([^"]*)"[^>]*value="([^"]*)"`)
	ceairStripScript   = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>`)

	// 东航页面上出现的节点名称
	ceairEvents = map[string]bool{
		"出发": true, "到达": true, "货物到达": true, "货物提取": true, "理货完毕": true,
		"收货": true, "订舱确认": true, "接收电子信息": true, "货物转出": true, "退运": true,
		"货物交接": true, "货物出港": true, "进港到达": true, "货物订舱": true,
		"不正常登记": true, "货物拉下": true,
	}

	// 真正会带「本批件数/重量」的运输节点；收货/订舱确认带的是整票件数，
	// 不能拿来当批次（否则整票合计会被误当成一批）。
	ceairMovementEvents = map[string]bool{
		"出发": true, "货物到达": true, "到达": true, "理货完毕": true,
		"货物提取": true, "货物转出": true, "货物交接": true, "货物出港": true,
		"进港到达": true, "不正常登记": true, "货物拉下": true,
	}
)

// CEAIRAdapter 东方航空适配器（GBK 表单 + 验证码识别）。
type CEAIRAdapter struct {
	mu sync.Mutex // 同航司串行，避免风控
}

// NewCEAIRAdapter 构造适配器。
func NewCEAIRAdapter() *CEAIRAdapter { return &CEAIRAdapter{} }

// Fetch 查询一票东航提单。
func (a *CEAIRAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if !isAllDigitsASCII(serial) || len(serial) != 8 {
		return nil, Errorf("东航提单号格式不合法：%s（应为 112-XXXXXXXX）", awb)
	}
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	if skip, _ := request["skip_check_digit"].(bool); !skip && !checkAWBCheckDigit(serial) {
		return nil, Errorf("东航提单号 %s 模7校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号", awb)
	}

	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), ceairHost+"/mu/Service/getawbinfo.aspx?strCul=zh-CN")
	attempts := ceairDefaultAttempts
	if parsed, ok := anyval.Int(request["max_captcha_attempts"]); ok && parsed > 0 {
		attempts = parsed
	}

	// 同航司串行：验证码/会话强绑定，并发只会互相顶掉
	a.mu.Lock()
	defer a.mu.Unlock()

	target := pageURL + "&strValue=" + prefix + "-" + serial
	var lastErr string

	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, Errorf("东航查询已超时（已尝试 %d 次验证码）", attempt-1)
		}

		jar, _ := cookiejar.New(nil)
		client := &http.Client{Timeout: ceairRequestTimeout, Jar: jar}

		// 1. 表单页（拿 VIEWSTATE + session cookie）
		pageBytes, err := ceairGet(ctx, client, target)
		if err != nil {
			lastErr = "打开查询页失败：" + shortenError(err)
			sleepWithContext(ctx, time.Second)
			continue
		}
		page := decodeGBK(pageBytes)
		fields := map[string]string{}
		for _, match := range ceairFieldPattern.FindAllStringSubmatch(page, -1) {
			fields[match[1]] = html.UnescapeString(match[2])
		}

		// 2. 验证码（同 session）
		captcha, err := ceairGet(ctx, client,
			fmt.Sprintf("%s/mu/VerificationCodeAwb.aspx?t=%d", ceairHost, time.Now().UnixMilli()))
		if err != nil {
			lastErr = "获取验证码失败：" + shortenError(err)
			continue
		}
		code, err := ocr.Recognize(captcha)
		if err != nil {
			return nil, Errorf("东航验证码识别不可用：%v（服务器需安装 python3 与 ddddocr，"+
				"或用 OCR_PYTHON 指定解释器）", err)
		}
		code = strings.TrimSpace(code)
		if code == "" {
			lastErr = "验证码识别结果为空"
			continue
		}

		// 3. 完整字段 POST（字段名与值严格对齐浏览器抓包）
		form := url.Values{}
		form.Set("__VIEWSTATE", fields["__VIEWSTATE"])
		form.Set("__EVENTVALIDATION", fields["__EVENTVALIDATION"])
		form.Set("rowid", "1")
		form.Set("clientOffset", "+08:00")
		form.Set("clientOffsetMinutes", "-480")
		form.Set("txtstrAwbPfx0", prefix)
		form.Set("txtstrbum0", serial)
		form.Set("btnQry", "查询")
		form.Set("txtMailAddr", "")
		form.Set("txtStatusCode$__txtSelect", "选择跟踪状态")
		form.Set("txtAwbs", prefix+"-"+serial+",")
		form.Set("hidStatusCode", "")
		form.Set("strVCodeAWB", code)

		responseBytes, err := ceairPostForm(ctx, client, target, form)
		if err != nil {
			lastErr = "提交查询失败：" + shortenError(err)
			sleepWithContext(ctx, time.Second)
			continue
		}
		response := decodeGBK(responseBytes)

		if strings.Contains(response, "验证码输入错误") {
			lastErr = "验证码识别错误（OCR=" + code + "）"
			continue // 换图重试
		}

		// 4. 里程碑解析
		milestones := parseCEAIRMilestones(response)
		if len(milestones) == 0 {
			return nil, NoDataf("东航未查询到运单 %s 的追踪信息（请核对单号，或稍后重试）", prefix+"-"+serial)
		}
		records := buildCEAIRRecords(milestones, parseCEAIRSummary(response))
		debug, _ := json.Marshal(records)
		return &FetchResult{
			HTML:       "<pre id='ceair-result'>" + truncate(string(debug)+" captchaAttempts="+strconv.Itoa(attempt), 2000) + "</pre>",
			URL:        firstNonEmpty(rule.SourceURL, pageURL),
			StatusCode: 200,
			Records:    records,
		}, nil
	}

	return nil, Errorf("东航查询失败：验证码连续 %d 次未通过（%s）", attempts, lastErr)
}

// ---- HTTP 辅助 ----

func ceairGet(ctx context.Context, client *http.Client, target string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", ceairUA)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return io.ReadAll(response.Body)
}

func ceairPostForm(ctx context.Context, client *http.Client, target string, form url.Values) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", ceairUA)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return io.ReadAll(response.Body)
}

func decodeGBK(raw []byte) string {
	out, err := simplifiedchinese.GBK.NewDecoder().Bytes(raw)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

// ---- 解析 ----

// stripCEAIRCell 去掉标签与全部空白（东航页面的日期是 20261115 这种紧凑写法）。
func stripCEAIRCell(value string) string {
	text := ceairTagPattern.ReplaceAllString(value, "")
	text = strings.ReplaceAll(text, "&nbsp;", "")
	var builder strings.Builder
	for _, char := range text {
		if !unicode.IsSpace(char) {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

// parseCEAIRMilestones 从结果页解析里程碑（时间升序）。
func parseCEAIRMilestones(page string) []milestone {
	page = ceairStripScript.ReplaceAllString(page, "")

	type rowKey struct {
		event, when, station string
		pieces               int
	}
	seen := map[rowKey]bool{}
	milestones := make([]milestone, 0, 8)

	for _, row := range ceairRowPattern.FindAllStringSubmatch(page, -1) {
		cells := ceairCellsOf(row[1])
		if len(cells) == 0 || !ceairEvents[cells[0]] {
			continue
		}

		joined := strings.Join(cells, " ")
		dateMatch := ceairDatePattern.FindStringSubmatch(joined)
		timeMatch := ceairTimePattern.FindStringSubmatch(joined)
		if dateMatch == nil || timeMatch == nil {
			continue
		}
		hour, _ := strconv.Atoi(timeMatch[1])
		when := fmt.Sprintf("%s-%s-%s %02d:%s", dateMatch[1], dateMatch[2], dateMatch[3], hour, timeMatch[2])

		station, flight := "", ""
		tail := cells[1:]
		if len(tail) > 4 {
			tail = tail[:4]
		}
		for _, cell := range tail {
			if station == "" && ceairHanPattern.MatchString(cell) {
				station = cell
			}
			if flight == "" && ceairFlightPattern.MatchString(cell) && !ceairDigitsPattern.MatchString(cell) {
				flight = cell
			}
		}

		// 结果表固定 8 列：状态名称 | 航站 | 航班号 | 日期 | 时间 | 状态描述 | 件数 | 重量。
		// 旧夹具/简化页面只有 4 列，没有件数/重量，保持原行为。
		pieces, weight := 0, ""
		if len(cells) >= 8 {
			pieces = ceairLeadingInt(cells[6])
			weight = cells[7]
		}

		key := rowKey{event: cells[0], when: when, station: station, pieces: pieces}
		if seen[key] {
			continue
		}
		seen[key] = true
		milestones = append(milestones, milestone{
			Time:    when,
			Event:   cells[0],
			Station: station,
			Flight:  flight,
			Desc:    truncate(joined, 80),
			Pieces:  pieces,
			Weight:  weight,
		})
	}

	sortMilestones(milestones)
	return milestones
}

// ceairCellsOf 取出结果行里的单元格文本；空单元格保留，保证「件数/重量」列的下标不漂移。
func ceairCellsOf(row string) []string {
	cells := make([]string, 0, 8)
	for _, cell := range ceairCellPattern.FindAllStringSubmatch(row, -1) {
		cells = append(cells, stripCEAIRCell(cell[1]))
	}
	return cells
}

// ceairSummary 整票汇总表（件数 / 重量 / 始发地 / 目的地）。
type ceairSummary struct {
	Pieces      int
	Weight      string
	Origin      string
	Destination string
}

// parseCEAIRSummary 解析结果页顶部的整票汇总表。
func parseCEAIRSummary(page string) ceairSummary {
	rows := ceairRowPattern.FindAllStringSubmatch(page, -1)
	for index, row := range rows {
		cells := ceairCellsOf(row[1])
		if len(cells) < 2 || strings.ReplaceAll(cells[0], " ", "") != "件数" {
			continue
		}
		if !strings.Contains(cells[1], "重量") || index+1 >= len(rows) {
			continue
		}
		data := ceairCellsOf(rows[index+1][1])
		if len(data) < 4 {
			continue
		}
		return ceairSummary{
			Pieces:      ceairLeadingInt(data[0]),
			Weight:      data[1],
			Origin:      data[2],
			Destination: data[3],
		}
	}
	return ceairSummary{}
}

// ceairLeadingInt 取文本开头的一串数字（"&nbsp;143" / "1" / "2793"）。
func ceairLeadingInt(text string) int {
	var builder strings.Builder
	for _, char := range text {
		if char >= '0' && char <= '9' {
			builder.WriteRune(char)
			continue
		}
		if builder.Len() > 0 {
			break
		}
	}
	value, _ := strconv.Atoi(builder.String())
	return value
}

// buildCEAIRRecords 把东航里程碑转成「每批一条」记录。
//
// 东航结果页的「详细状态信息」每行带件数/重量：
//   - 收货/订舱确认带的是整票件数；
//   - 出发/货物到达/到达/理货完毕带的是本批件数。
//
// 据此把运输节点按件数分组：一组 = 一批。若运输节点件数合计小于整票件数，
// 说明还有一批尚未产生运输节点，补一条「运输中」的待运记录，避免把分批票显示成整票。
func buildCEAIRRecords(milestones []milestone, summary ceairSummary) []map[string]any {
	type batchGroup struct {
		pieces int
		items  []milestone
	}
	groups := make([]batchGroup, 0, 2)
	position := map[int]int{}
	for _, item := range milestones {
		if item.Pieces <= 0 || !ceairMovementEvents[item.Event] {
			continue
		}
		index, exists := position[item.Pieces]
		if !exists {
			index = len(groups)
			position[item.Pieces] = index
			groups = append(groups, batchGroup{pieces: item.Pieces})
		}
		groups[index].items = append(groups[index].items, item)
	}

	// 没有可用的批次件数：保持原来的整票一行。
	if len(groups) == 0 {
		record := milestoneRecord(milestones, commonStatusOf)
		if summary.Pieces > 0 {
			record["pieces"] = summary.Pieces
		}
		return []map[string]any{record}
	}

	moved := 0
	for _, group := range groups {
		moved += group.pieces
	}
	pending := 0
	if summary.Pieces > moved {
		pending = summary.Pieces - moved
	}

	// 只有一批且件数等于整票：不是分批，不增加批次号。
	if len(groups) == 1 && pending == 0 {
		record := milestoneRecord(groups[0].items, commonStatusOf)
		record["pieces"] = groups[0].pieces
		fillCEAIREmpty(record, summary)
		return []map[string]any{record}
	}

	records := make([]map[string]any, 0, len(groups)+1)
	for _, group := range groups {
		record := milestoneRecord(group.items, commonStatusOf)
		record["pieces"] = group.pieces
		fillCEAIREmpty(record, summary)
		records = append(records, record)
	}
	if pending > 0 {
		record := map[string]any{
			"flight_no": "", "origin": summary.Origin, "destination": summary.Destination,
			"departure_time": "", "arrival_time": "", "arrival_kind": "",
			"status": "运输中", "pieces": pending, "batch_label": "",
		}
		fillCEAIREmpty(record, summary)
		records = append(records, record)
	}

	for index := range records {
		records[index]["batch_label"] = fmt.Sprintf("%d/%d", index+1, len(records))
	}
	return records
}

// fillCEAIREmpty 批次记录缺始发/目的站时用整票汇总补齐。
func fillCEAIREmpty(record map[string]any, summary ceairSummary) {
	if strings.TrimSpace(anyval.AsString(record["origin"])) == "" {
		record["origin"] = summary.Origin
	}
	if strings.TrimSpace(anyval.AsString(record["destination"])) == "" {
		record["destination"] = summary.Destination
	}
}

// sortMilestones 按时间升序（字符串比较即可，格式已统一）。
func sortMilestones(items []milestone) {
	for index := 1; index < len(items); index++ {
		for position := index; position > 0 && items[position].Time < items[position-1].Time; position-- {
			items[position], items[position-1] = items[position-1], items[position]
		}
	}
}
