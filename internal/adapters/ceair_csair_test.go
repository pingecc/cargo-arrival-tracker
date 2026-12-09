package adapters

import (
	"strings"
	"testing"
	"time"
)

// 东航 112 结果页：节点名 + 紧凑日期（20261115 14:20）。
const ceairResultHTML = `
<html><body>
<table id="tblResult">
  <tr><td>出发</td><td>20261115 14:20</td><td>重庆</td><td>CK621</td></tr>
  <tr><td>货物到达</td><td>20261116 04:50</td><td>多伦多</td><td>CK621</td></tr>
  <tr><td>货物提取</td><td>20261116 07:50</td><td>多伦多</td><td></td></tr>
  <tr><td>表头</td><td>无关行</td></tr>
</table>
</body></html>
`

func TestCEAIRParseMilestones(t *testing.T) {
	milestones := parseCEAIRMilestones(ceairResultHTML)
	if len(milestones) != 3 {
		t.Fatalf("里程碑数 = %d（%+v）", len(milestones), milestones)
	}
	if milestones[0].Event != "出发" || milestones[0].Time != "2026-11-15 14:20" ||
		milestones[0].Station != "重庆" || milestones[0].Flight != "CK621" {
		t.Fatalf("第一条里程碑不对：%+v", milestones[0])
	}
	if milestones[1].Event != "货物到达" || milestones[1].Station != "多伦多" {
		t.Fatalf("第二条里程碑不对：%+v", milestones[1])
	}
	if milestones[2].Event != "货物提取" {
		t.Fatalf("第三条里程碑不对：%+v", milestones[2])
	}
}

func TestCEAIRRecordSummary(t *testing.T) {
	milestones := parseCEAIRMilestones(ceairResultHTML)
	record := milestoneRecord(milestones, commonStatusOf)

	checks := map[string]string{
		"origin":         "重庆",
		"destination":    "多伦多",
		"departure_time": "2026-11-15 14:20",
		"arrival_time":   "2026-11-16 04:50",
		"arrival_kind":   "实际",
		"status":         "已交付",
		"flight_no":      "CK621",
		"batch_label":    "",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	items := record["milestones"].([]map[string]any)
	if len(items) != 3 {
		t.Fatalf("里程碑明细条数 = %d", len(items))
	}
	if items[0]["time"] != "2026-11-15 14:20" || items[0]["station"] != "重庆" {
		t.Fatalf("里程碑明细不对：%+v", items[0])
	}
}

func TestCEAIRArrivalOnlyStatus(t *testing.T) {
	page := `<table>
	  <tr><td>出发</td><td>20261115 14:20</td><td>重庆</td><td>CK621</td></tr>
	  <tr><td>到达</td><td>20261116 04:50</td><td>多伦多</td><td>CK621</td></tr>
	</table>`
	record := milestoneRecord(parseCEAIRMilestones(page), commonStatusOf)
	if got := recordString(record, "status"); got != "已落地" {
		t.Fatalf("status = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "实际" {
		t.Fatalf("arrival_kind = %q", got)
	}
}

func TestCEAIRAcceptsDashedDate(t *testing.T) {
	page := `<table>
	  <tr><td>出发</td><td>2026-11-15 14:20</td><td>重庆</td><td>CK621</td></tr>
	  <tr><td>货物到达</td><td>2026-11-16 04:50</td><td>多伦多</td><td>CK621</td></tr>
	</table>`
	milestones := parseCEAIRMilestones(page)
	if len(milestones) != 2 {
		t.Fatalf("带分隔符的日期也应能解析，实际 %d 条", len(milestones))
	}
	if milestones[1].Time != "2026-11-16 04:50" {
		t.Fatalf("时间 = %q", milestones[1].Time)
	}
}

func TestCEAIRNoMilestones(t *testing.T) {
	if items := parseCEAIRMilestones("<html><body>验证码输入错误</body></html>"); len(items) != 0 {
		t.Fatalf("应解析不到里程碑：%+v", items)
	}
}

// 东航分批：整票 143 件，但运输节点只带 1 件/19kg，剩余 142 件尚未产生运输节点。
// 结果应拆成 2 批（1 件已落地 + 142 件待运），而不是显示成整票。
const ceairSplitPage = `
<table border="1" width="600">
  <tr><td>件 数</td><td>重 量(KG)</td><td>始发地</td><td>目的地</td><td>特殊品</td></tr>
  <tr><td>&nbsp;143</td><td>&nbsp;2793</td><td>&nbsp;重庆</td><td>&nbsp;多伦多</td><td>&nbsp;ECC-电子运单</td></tr>
</table>
<table border="1" width="600" class="more">
  <tr><td>状态名称</td><td>航站</td><td>航班号</td><td>日期</td><td>时间</td><td>状态描述</td><td>件数</td><td>重量</td></tr>
  <tr><td>&nbsp;到达</td><td>&nbsp;多伦多</td><td>&nbsp;CK621</td><td>&nbsp;20261130</td><td>&nbsp;12:36</td><td>&nbsp;货物和文件已由指定航班运达并被接收</td><td>&nbsp;1</td><td>&nbsp;19</td></tr>
  <tr><td>&nbsp;货物到达</td><td>&nbsp;多伦多</td><td>&nbsp;CK621</td><td>&nbsp;20261129</td><td>&nbsp;20:47</td><td>&nbsp;货物已由指定航班运达并被接收</td><td>&nbsp;1</td><td>&nbsp;19</td></tr>
  <tr><td>&nbsp;出发</td><td>&nbsp;重庆</td><td>&nbsp;CK621</td><td>&nbsp;20261129</td><td>&nbsp;17:29</td><td>&nbsp;货物已由指定航班从重庆运出</td><td>&nbsp;1</td><td>&nbsp;19</td></tr>
  <tr><td>&nbsp;收货</td><td>&nbsp;重庆</td><td>&nbsp;</td><td>&nbsp;20261129</td><td>&nbsp;00:56</td><td>&nbsp;从发货人或其代理手中收到出港货物和文件</td><td>&nbsp;143</td><td>&nbsp;2793</td></tr>
  <tr><td>&nbsp;订舱确认</td><td>&nbsp;重庆</td><td>&nbsp;CK621</td><td>&nbsp;20261129</td><td>&nbsp;12:55</td><td>&nbsp;货物已订妥指定航班的舱位</td><td>&nbsp;143</td><td>&nbsp;2793</td></tr>
</table>`

func TestCEAIRSplitDetectsPendingRemainder(t *testing.T) {
	summary := parseCEAIRSummary(ceairSplitPage)
	if summary.Pieces != 143 || summary.Weight != "2793" ||
		summary.Origin != "重庆" || summary.Destination != "多伦多" {
		t.Fatalf("整票汇总解析不对：%+v", summary)
	}

	milestones := parseCEAIRMilestones(ceairSplitPage)
	records := buildCEAIRRecords(milestones, summary)
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d：%+v", len(records), records)
	}

	first := records[0]
	for key, want := range map[string]string{
		"batch_label":    "1/2",
		"flight_no":      "CK621",
		"origin":         "重庆",
		"destination":    "多伦多",
		"departure_time": "2026-11-29 17:29",
		"arrival_time":   "2026-11-29 20:47",
		"arrival_kind":   "实际",
		"status":         "已落地",
	} {
		if got := recordString(first, key); got != want {
			t.Errorf("第 1 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(first, "pieces"); got != 1 {
		t.Errorf("第 1 批 pieces = %d，期望 1", got)
	}

	second := records[1]
	if got := recordString(second, "batch_label"); got != "2/2" {
		t.Errorf("第 2 批 batch_label = %q", got)
	}
	if got := recordInt(second, "pieces"); got != 142 {
		t.Errorf("第 2 批 pieces = %d，期望 142", got)
	}
	if got := recordString(second, "status"); got != "运输中" {
		t.Errorf("第 2 批 status = %q", got)
	}
	if got := recordString(second, "arrival_time"); got != "" {
		t.Errorf("第 2 批还没有落地时间，实际 %q", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 143 {
		t.Errorf("两批件数合计 = %d，期望 143", total)
	}
}

// 整票 85 件、所有运输节点也都是 85 件：不应拆批。
func TestCEAIRSingleBatchStaysOneRow(t *testing.T) {
	page := `
<table>
  <tr><td>件 数</td><td>重 量(KG)</td><td>始发地</td><td>目的地</td><td>特殊品</td></tr>
  <tr><td>85</td><td>1623</td><td>重庆</td><td>多伦多</td><td>ECC-电子运单</td></tr>
</table>
<table>
  <tr><td>出发</td><td>重庆</td><td>CK621</td><td>20261115</td><td>14:20</td><td>货物已由指定航班从重庆运出</td><td>85</td><td>1623</td></tr>
  <tr><td>货物到达</td><td>多伦多</td><td>CK621</td><td>20261115</td><td>18:05</td><td>货物已由指定航班运达并被接收</td><td>85</td><td>1623</td></tr>
</table>`
	records := buildCEAIRRecords(parseCEAIRMilestones(page), parseCEAIRSummary(page))
	if len(records) != 1 {
		t.Fatalf("整票不应拆批，实际 %d 行", len(records))
	}
	if got := recordInt(records[0], "pieces"); got != 85 {
		t.Errorf("pieces = %d，期望 85", got)
	}
	if got := recordString(records[0], "batch_label"); got != "" {
		t.Errorf("整票不应有批次号，实际 %q", got)
	}
}

// 同一时刻/同一航站的两次出发，件数不同 = 两批，不能按「事件+时间+航站」去重掉。
func TestCEAIRSameSnapshotDifferentPiecesKept(t *testing.T) {
	page := `
<table>
  <tr><td>件 数</td><td>重 量(KG)</td><td>始发地</td><td>目的地</td><td>特殊品</td></tr>
  <tr><td>3</td><td>56</td><td>重庆</td><td>多伦多</td><td>ECC-电子运单</td></tr>
</table>
<table>
  <tr><td>出发</td><td>重庆</td><td>CK621</td><td>20261129</td><td>17:29</td><td>第一批</td><td>1</td><td>19</td></tr>
  <tr><td>出发</td><td>重庆</td><td>CK621</td><td>20261129</td><td>17:29</td><td>第二批</td><td>2</td><td>37</td></tr>
</table>`
	milestones := parseCEAIRMilestones(page)
	if len(milestones) != 2 {
		t.Fatalf("不同件数的两批应保留 2 行，实际 %d：%+v", len(milestones), milestones)
	}
	records := buildCEAIRRecords(milestones, parseCEAIRSummary(page))
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d", len(records))
	}
	if got := recordInt(records[0], "pieces"); got != 1 {
		t.Errorf("第 1 批 pieces = %d", got)
	}
	if got := recordInt(records[1], "pieces"); got != 2 {
		t.Errorf("第 2 批 pieces = %d", got)
	}
}

// 真分批：75 件走一班、6 件走另一班，没有待运余量。
func TestCEAIRTwoMeasuredBatches(t *testing.T) {
	page := `
<table>
  <tr><td>件 数</td><td>重 量(KG)</td><td>始发地</td><td>目的地</td><td>特殊品</td></tr>
  <tr><td>81</td><td>1524</td><td>重庆</td><td>多伦多</td><td>ECC-电子运单</td></tr>
</table>
<table>
  <tr><td>出发</td><td>重庆</td><td>CK621</td><td>20261115</td><td>14:20</td><td>第一班</td><td>75</td><td>1298</td></tr>
  <tr><td>货物到达</td><td>多伦多</td><td>CK621</td><td>20261115</td><td>19:56</td><td>第一班到达</td><td>75</td><td>1298</td></tr>
  <tr><td>出发</td><td>重庆</td><td>CK623</td><td>20261117</td><td>15:43</td><td>第二班</td><td>6</td><td>226</td></tr>
  <tr><td>货物到达</td><td>多伦多</td><td>CK623</td><td>20261117</td><td>18:38</td><td>第二班到达</td><td>6</td><td>226</td></tr>
</table>`
	records := buildCEAIRRecords(parseCEAIRMilestones(page), parseCEAIRSummary(page))
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d", len(records))
	}
	if got := recordInt(records[0], "pieces"); got != 75 {
		t.Errorf("第 1 批 pieces = %d", got)
	}
	if got := recordInt(records[1], "pieces"); got != 6 {
		t.Errorf("第 2 批 pieces = %d", got)
	}
	if got := recordString(records[0], "batch_label"); got != "1/2" {
		t.Errorf("第 1 批 label = %q", got)
	}
	if got := recordString(records[1], "flight_no"); got != "CK623" {
		t.Errorf("第 2 批 flight_no = %q", got)
	}
}

// 南航 784 结果页：Local Time | City | FlightNo | Goods Status。
const csairResultHTML = `
<html><body>
<table id="gvResult">
  <tr><td>Local Time</td><td>City</td><td>FlightNo</td><td>Goods Status</td><td>Pieces</td></tr>
  <tr><td>2026-11-15 14:20</td><td>Chongqing</td><td>CK621</td><td>Departed</td><td>45</td></tr>
  <tr><td>2026-11-16 04:50</td><td>Toronto</td><td>CK621</td><td>Flight has arrived</td><td>45</td></tr>
  <tr><td>2026-11-16 07:50</td><td>Toronto</td><td></td><td>Picked up by consignee</td><td>45</td></tr>
</table>
</body></html>
`

// 南航真实结果表节选（784-85834906）：整票 81 件，分 75 + 6 两批；
// 表头固定 6 列 Local Time | City | FlightNo | Goods Status | Piece | Weight，
// 「Cargo has been received 81/1524」是整票合计行。
const csairSplitResultHTML = `
<html><body>
<table id="ctl00_ContentPlaceHolder1_gvCargoState">
  <tr><th>Local Time</th><th>City</th><th>FlightNo</th><th>Goods Status</th><th>Piece</th><th>Weight</th></tr>
  <tr><td>2026-11-15 07:28:00</td><td>PUDONG</td><td></td><td>Air Waybill has been received.</td><td></td><td></td></tr>
  <tr><td>2026-11-15 07:28:00</td><td>PUDONG</td><td></td><td>Cargo has been received.</td><td>81</td><td>1524</td></tr>
  <tr><td>2026-11-15 15:54:54</td><td>PUDONG</td><td>CZ487</td><td>Cargo has been loaded.</td><td>75</td><td>1298</td></tr>
  <tr><td>2026-11-15 15:54:54</td><td>PUDONG</td><td>CZ487</td><td>Flight has taken off.</td><td></td><td></td></tr>
  <tr><td>2026-11-15 19:56:00</td><td>TORONTO PE</td><td></td><td>Air Waybill has been received.</td><td></td><td></td></tr>
  <tr><td>2026-11-15 19:56:00</td><td>TORONTO PE</td><td></td><td>Cargo has been received.</td><td>75</td><td>1298</td></tr>
  <tr><td>2026-11-17 15:43:00</td><td>PUDONG</td><td>CZ485</td><td>Flight has taken off.</td><td></td><td></td></tr>
  <tr><td>2026-11-17 15:53:37</td><td>PUDONG</td><td>CZ485</td><td>Cargo has been loaded.</td><td>6</td><td>226</td></tr>
  <tr><td>2026-11-17 17:39:00</td><td>TORONTO PE</td><td>CZ485</td><td>Flight has arrived.</td><td></td><td></td></tr>
  <tr><td>2026-11-17 18:38:00</td><td>TORONTO PE</td><td></td><td>Cargo has been received.</td><td>6</td><td>226</td></tr>
  <tr><td>2026-11-17 22:38:00</td><td>TORONTO PE</td><td></td><td>Delivery notification has been issued.</td><td></td><td></td></tr>
  <tr><td>2026-11-18 07:34:00</td><td>TORONTO PE</td><td></td><td>Cargo has been picked up by PUROLATOR INC</td><td>75</td><td>1298</td></tr>
  <tr><td>2026-11-18 07:35:00</td><td>TORONTO PE</td><td></td><td>Cargo has been picked up by PUROLATOR INC</td><td>6</td><td>226</td></tr>
</table>
</body></html>
`

// TestCSAIRSplitShipmentBatches 南航分批：75 件走 CZ487、6 件走 CZ485，各一批。
func TestCSAIRSplitShipmentBatches(t *testing.T) {
	milestones := parseCSAIRMilestones(csairSplitResultHTML)
	if len(milestones) == 0 {
		t.Fatal("没有解析到里程碑")
	}
	records := csairSplitRecords(milestones)
	if len(records) != 2 {
		t.Fatalf("分批运单应拆成 2 批，实际 %d", len(records))
	}

	first, second := records[0], records[1]
	for key, want := range map[string]string{
		"batch_label":    "1/2",
		"flight_no":      "CZ487",
		"origin":         "PUDONG",
		"destination":    "TORONTO PE",
		"departure_time": "2026-11-15 15:54",
		"arrival_time":   "2026-11-15 19:56",
		"arrival_kind":   "实际",
		"status":         "已交付",
	} {
		if got := recordString(first, key); got != want {
			t.Errorf("第 1 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(first, "pieces"); got != 75 {
		t.Errorf("第 1 批 pieces = %d，期望 75（不能取整票合计 81）", got)
	}

	for key, want := range map[string]string{
		"batch_label":    "2/2",
		"flight_no":      "CZ485",
		"departure_time": "2026-11-17 15:43",
		"arrival_time":   "2026-11-17 17:39",
		"arrival_kind":   "实际",
	} {
		if got := recordString(second, key); got != want {
			t.Errorf("第 2 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(second, "pieces"); got != 6 {
		t.Errorf("第 2 批 pieces = %d，期望 6", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 81 {
		t.Errorf("两批件数合计 = %d，期望 81", total)
	}
}

// 784-69701612 用户反馈：Goods Status 里「Flight has arrived」对应的才是落地。
// 目的站更早的「Air Waybill has been received」（单据接收）可能早于飞机落地，
// 不能当成落地时间；每批都要取自己那趟航班的到达节点。
const csairDestinationPaperworkFirstHTML = `
<html><body>
<table id="ctl00_ContentPlaceHolder1_gvCargoState">
  <tr><th>Local Time</th><th>City</th><th>FlightNo</th><th>Goods Status</th><th>Piece</th><th>Weight</th></tr>
  <tr><td>2026-12-01 01:20:00</td><td>PUDONG</td><td>CZ487</td><td>Cargo has been loaded.</td><td>75</td><td>1298</td></tr>
  <tr><td>2026-12-01 01:20:00</td><td>PUDONG</td><td>CZ487</td><td>Flight has taken off.</td><td></td><td></td></tr>
  <tr><td>2026-12-01 07:28:00</td><td>PUDONG</td><td></td><td>Cargo has been received.</td><td>81</td><td>1524</td></tr>
  <tr><td>2026-12-01 09:00:00</td><td>TORONTO PE</td><td></td><td>Air Waybill has been received.</td><td></td><td></td></tr>
  <tr><td>2026-12-01 12:45:00</td><td>TORONTO PE</td><td>CZ487</td><td>Flight has arrived.</td><td></td><td></td></tr>
  <tr><td>2026-12-01 13:30:00</td><td>TORONTO PE</td><td></td><td>Cargo has been received.</td><td>75</td><td>1298</td></tr>
  <tr><td>2026-12-03 15:43:00</td><td>PUDONG</td><td>CZ485</td><td>Flight has taken off.</td><td></td><td></td></tr>
  <tr><td>2026-12-03 15:53:00</td><td>PUDONG</td><td>CZ485</td><td>Cargo has been loaded.</td><td>6</td><td>226</td></tr>
  <tr><td>2026-12-03 17:39:00</td><td>TORONTO PE</td><td>CZ485</td><td>Flight has arrived.</td><td></td><td></td></tr>
  <tr><td>2026-12-03 18:38:00</td><td>TORONTO PE</td><td></td><td>Cargo has been received.</td><td>6</td><td>226</td></tr>
</table>
</body></html>
`

// TestCSAIRArrivalPrefersFlightHasArrived 落地取「Flight has arrived」，
// 不能被目的站更早的单据接收（09:00）抢走。
func TestCSAIRArrivalPrefersFlightHasArrived(t *testing.T) {
	records := csairSplitRecords(parseCSAIRMilestones(csairDestinationPaperworkFirstHTML))
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d", len(records))
	}
	first, second := records[0], records[1]
	if got := recordString(first, "arrival_time"); got != "2026-12-01 12:45" {
		t.Errorf("第 1 批落地 = %q，期望 Flight has arrived 的 2026-12-01 12:45", got)
	}
	if got := recordString(first, "arrival_kind"); got != "实际" {
		t.Errorf("第 1 批落地类型 = %q", got)
	}
	if got := recordString(first, "destination"); got != "TORONTO PE" {
		t.Errorf("第 1 批目的站 = %q", got)
	}
	if got := recordString(second, "arrival_time"); got != "2026-12-03 17:39" {
		t.Errorf("第 2 批落地 = %q，期望 Flight has arrived 的 2026-12-03 17:39", got)
	}
	if got := recordInt(first, "pieces"); got != 75 {
		t.Errorf("第 1 批件数 = %d", got)
	}
	if got := recordInt(second, "pieces"); got != 6 {
		t.Errorf("第 2 批件数 = %d", got)
	}
}

// 整票只有一批时，落地同样只认「Flight has arrived」，
// 目的站更早的「Air Waybill has been received」不参与。
func TestCSAIRSingleArrivalPrefersFlightHasArrived(t *testing.T) {
	page := `<table>
	  <tr><td>2026-12-01 01:20</td><td>PUDONG</td><td>CZ487</td><td>Flight has taken off.</td><td>45</td><td>850</td></tr>
	  <tr><td>2026-12-01 09:00</td><td>TORONTO PE</td><td></td><td>Air Waybill has been received.</td><td>45</td><td>850</td></tr>
	  <tr><td>2026-12-01 12:45</td><td>TORONTO PE</td><td>CZ487</td><td>Flight has arrived.</td><td>45</td><td>850</td></tr>
	  <tr><td>2026-12-01 13:30</td><td>TORONTO PE</td><td></td><td>Cargo has been received.</td><td>45</td><td>850</td></tr>
	</table>`
	milestones := parseCSAIRMilestones(page)
	if records := csairSplitRecords(milestones); len(records) != 0 {
		t.Fatalf("单批运单不应拆批，实际 %d 行", len(records))
	}
	record := milestoneRecord(milestones, commonStatusOf)
	if got := recordString(record, "arrival_time"); got != "2026-12-01 12:45" {
		t.Errorf("落地 = %q，期望 Flight has arrived 的 2026-12-01 12:45", got)
	}
	if got := recordString(record, "arrival_kind"); got != "实际" {
		t.Errorf("落地类型 = %q", got)
	}
}

// 到达节点没有件数、按件数分组时被分到别的批：仍要按航班号在全票里回查，
// 不能因为它在别的批里就把同批的「Cargo has been received」当落地。
func TestCSAIRArrivalPointRecoversCrossBatchArrival(t *testing.T) {
	arrived := milestone{
		Time: "2026-12-01 12:45", Station: "TORONTO PE", Flight: "CZ487", Event: "Flight has arrived.",
	}
	group := []milestone{
		{Time: "2026-12-01 01:20", Station: "PUDONG", Flight: "CZ487", Event: "Flight has taken off."},
		{Time: "2026-12-01 13:30", Station: "TORONTO PE", Event: "Cargo has been received."},
	}
	all := append(append([]milestone{}, group...), arrived)
	if got, _ := csairArrivalPoint(group, all, "TORONTO PE"); got != "2026-12-01 12:45" {
		t.Errorf("落地 = %q，期望按航班号回查到 2026-12-01 12:45", got)
	}
	// 全票里也没有该批航班的到达节点时，才退回目的站第一条事件（保持旧兜底）。
	if got, _ := csairArrivalPoint(group, group, "TORONTO PE"); got != "2026-12-01 13:30" {
		t.Errorf("兜底落地 = %q，期望 2026-12-01 13:30", got)
	}
}

// 784-69701575 用户反馈（截图）：整票 45 件在始发站收货，第一批 CZ329 只装了
// 31 件（12-09 01:00 起飞 / 02:22 装载），剩 14 件还没飞。旧的「件数=其它批次之和」
// 合计判定不成立（45 ≠ 31），收货总数行被误当成件数 45 的一批。
// 正确结果：1/2 = 31 件（还没落地），2/2 = 14 件待运。
const csairReceiptTotalPendingHTML = `
<html><body>
<table id="ctl00_ContentPlaceHolder1_gvCargoState">
  <tr><th>Local Time</th><th>City</th><th>FlightNo</th><th>Goods Status</th><th>Piece</th><th>Weight</th></tr>
  <tr><td>2026-12-08 13:49:30</td><td>GUANGZHOU</td><td></td><td>Air Waybill has been received.</td><td></td><td></td></tr>
  <tr><td>2026-12-08 13:49:30</td><td>GUANGZHOU</td><td></td><td>Cargo has been received.</td><td>45</td><td>888</td></tr>
  <tr><td>2026-12-09 01:00:00</td><td>GUANGZHOU</td><td>CZ329</td><td>Flight has taken off.</td><td></td><td></td></tr>
  <tr><td>2026-12-09 02:22:06</td><td>GUANGZHOU</td><td>CZ329</td><td>Cargo has been loaded.</td><td>31</td><td>648</td></tr>
</table>
</body></html>
`

// TestCSAIRReceiptTotalIsNotABatch 收货总数行不算一批：第一批取装载的 31 件，
// 剩余 14 件补一条待运记录；第一批还没起飞到目的站，落地时间必须为空。
func TestCSAIRReceiptTotalIsNotABatch(t *testing.T) {
	records := csairSplitRecords(parseCSAIRMilestones(csairReceiptTotalPendingHTML))
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d：%+v", len(records), records)
	}
	first, second := records[0], records[1]
	if got := recordInt(first, "pieces"); got != 31 {
		t.Errorf("第 1 批件数 = %d，期望装载的 31（不能取收货总数 45）", got)
	}
	if got := recordString(first, "flight_no"); got != "CZ329" {
		t.Errorf("第 1 批航班 = %q", got)
	}
	if got := recordString(first, "departure_time"); got != "2026-12-09 01:00" {
		t.Errorf("第 1 批起飞 = %q，期望 Flight has taken off 的 2026-12-09 01:00", got)
	}
	if got := recordString(first, "arrival_time"); got != "" {
		t.Errorf("第 1 批还没到目的站，落地应为空，实际 %q", got)
	}
	if got := recordString(first, "arrival_kind"); got != "" {
		t.Errorf("第 1 批落地类型应为空，实际 %q", got)
	}
	if got := recordString(second, "batch_label"); got != "2/2" {
		t.Errorf("第 2 批批次号 = %q", got)
	}
	if got := recordInt(second, "pieces"); got != 14 {
		t.Errorf("第 2 批件数 = %d，期望剩余的 14", got)
	}
	if got := recordString(second, "status"); got != "运输中" {
		t.Errorf("第 2 批状态 = %q，期望 运输中", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 45 {
		t.Errorf("两批件数合计 = %d，期望 45", total)
	}
}

// 组合表（Status Of Combine）的 Cargo Assembly 行也被解析出来时（件数 14 也在
// 里程碑里），合计判定照常生效，不能再叠加一条待运批次。
func TestCSAIRReceiptTotalWithCombineRows(t *testing.T) {
	page := strings.Replace(csairReceiptTotalPendingHTML,
		"</table>", `  <tr><td>2026-12-08 14:09:29</td><td>GUANGZHOU</td><td></td><td>Cargo Assembly. (ZCO2)</td><td>14</td><td>240</td></tr>
  <tr><td>2026-12-08 22:32:14</td><td>GUANGZHOU</td><td></td><td>Cargo Assembly. (FLA20879CZ)</td><td>31</td><td>648</td></tr>
</table>`, 1)
	records := csairSplitRecords(parseCSAIRMilestones(page))
	if len(records) != 2 {
		t.Fatalf("应拆成 2 批，实际 %d", len(records))
	}
	if got := recordInt(records[0], "pieces"); got != 31 {
		t.Errorf("第 1 批件数 = %d，期望 31", got)
	}
	if got := recordInt(records[1], "pieces"); got != 14 {
		t.Errorf("第 2 批件数 = %d，期望 14", got)
	}
	if got := recordString(records[1], "batch_label"); got != "2/2" {
		t.Errorf("第 2 批批次号 = %q", got)
	}
}

// 整票只有收货、还没装运时（只有一种件数）不拆批，保持整票一行。
func TestCSAIRReceiptOnlyStaysWhole(t *testing.T) {
	page := `<table>
	  <tr><td>2026-12-08 13:49:30</td><td>GUANGZHOU</td><td></td><td>Cargo has been received.</td><td>45</td><td>888</td></tr>
	</table>`
	milestones := parseCSAIRMilestones(page)
	if records := csairSplitRecords(milestones); len(records) != 0 {
		t.Fatalf("未装运的整票不应拆批，实际 %d 行", len(records))
	}
}

// TestCSAIRSingleShipmentStaysOneRow 只有一种件数时不拆批。
func TestCSAIRSingleShipmentStaysOneRow(t *testing.T) {
	milestones := parseCSAIRMilestones(csairResultHTML)
	if records := csairSplitRecords(milestones); len(records) != 0 {
		t.Fatalf("单批运单不应拆批，实际 %d 行", len(records))
	}
}

func TestCSAIRParseMilestones(t *testing.T) {
	milestones := parseCSAIRMilestones(csairResultHTML)
	if len(milestones) != 3 {
		t.Fatalf("里程碑数 = %d（%+v）", len(milestones), milestones)
	}
	if milestones[0].Time != "2026-11-15 14:20" || milestones[0].Station != "Chongqing" ||
		milestones[0].Flight != "CK621" || milestones[0].Event != "Departed" {
		t.Fatalf("第一条里程碑不对：%+v", milestones[0])
	}
	if milestones[1].Event != "Flight has arrived" {
		t.Fatalf("第二条里程碑不对：%+v", milestones[1])
	}
	if milestones[2].Event != "Picked up by consignee" {
		t.Fatalf("第三条里程碑不对：%+v", milestones[2])
	}
}

func TestCSAIRRecordSummary(t *testing.T) {
	record := milestoneRecord(parseCSAIRMilestones(csairResultHTML), commonStatusOf)
	checks := map[string]string{
		"origin":         "Chongqing",
		"destination":    "Toronto",
		"departure_time": "2026-11-15 14:20",
		"arrival_time":   "2026-11-16 04:50",
		"arrival_kind":   "实际",
		"status":         "已交付",
		"flight_no":      "CK621",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestCSAIRSkipsNonTimeRows(t *testing.T) {
	page := `<table>
	  <tr><td>Local Time</td><td>City</td><td>FlightNo</td><td>Goods Status</td></tr>
	  <tr><td>No Records Found</td><td></td><td></td><td></td></tr>
	</table>`
	if items := parseCSAIRMilestones(page); len(items) != 0 {
		t.Fatalf("表头/空行不应被当成里程碑：%+v", items)
	}
}

func TestCheckAWBCheckDigit(t *testing.T) {
	cases := map[string]bool{
		"12345675": true, // 1234567 % 7 = 5
		"12345674": false,
		"1234567":  false, // 位数不足
		"95642621": true,  // 9564262 % 7 = 1（东航真实运单）
	}
	for serial, want := range cases {
		if got := checkAWBCheckDigit(serial); got != want {
			t.Errorf("checkAWBCheckDigit(%q) = %v, want %v", serial, got, want)
		}
	}
}

func TestCEAIRFetchRejectsBadAWB(t *testing.T) {
	adapter := NewCEAIRAdapter()
	if _, err := adapter.Fetch(t.Context(), rule("112", "中国东方航空", "ceair", nil), "112-1234"); err == nil ||
		!contains(err.Error(), "格式不合法") {
		t.Fatalf("位数不足应报格式错误，实际：%v", err)
	}
	if _, err := adapter.Fetch(t.Context(), rule("112", "中国东方航空", "ceair", nil), "112-12345674"); err == nil ||
		!contains(err.Error(), "模7校验") {
		t.Fatalf("模7不过应报校验错误，实际：%v", err)
	}
}

func TestCSAIRFetchRejectsBadAWB(t *testing.T) {
	adapter := NewCSAIRAdapter()
	if _, err := adapter.Fetch(t.Context(), rule("784", "中国南方航空", "csair", nil), "784-12345674"); err == nil ||
		!contains(err.Error(), "模7校验") {
		t.Fatalf("模7不过应报校验错误，实际：%v", err)
	}
}

func TestCSAIRFetchRejectsBadAWBWithSkip(t *testing.T) {
	// skip_check_digit 时不做模7校验，但会进入网络流程；这里只验证不返回校验错误。
	adapter := NewCSAIRAdapter()
	request := map[string]any{"skip_check_digit": true, "page_url": "http://127.0.0.1:1/never"}
	_, err := adapter.Fetch(t.Context(), rule("784", "中国南方航空", "csair", request), "784-12345674")
	if err == nil {
		t.Fatal("不可达地址应报错")
	}
	if contains(err.Error(), "模7校验") {
		t.Fatalf("跳过校验时不应报模7错误：%v", err)
	}
}

// 112-95642116/120 页面同构（用户确认口径 2026-11-20：起飞=首程出发，
// 即货物离开始发地的时间）。既不能取到收货（00:17），也不能取到
// 中转段之后的出发（CK621 12:52）；出发地取首程的香港。
func TestCEAIRDeparturePrefersDepartOverReceipt(t *testing.T) {
	page := `<table>
	  <tr><td>收货</td><td>20261119 00:17</td><td>香港</td><td></td></tr>
	  <tr><td>理货完毕</td><td>20261119 00:00</td><td>重庆</td><td></td></tr>
	  <tr><td>出发</td><td>20261119 07:00</td><td>香港</td><td>CK264</td></tr>
	  <tr><td>出发</td><td>20261120 12:52</td><td>重庆</td><td>CK621</td></tr>
	  <tr><td>货物到达</td><td>20261121 06:40</td><td>多伦多</td><td>CK621</td></tr>
	</table>`
	record := milestoneRecord(parseCEAIRMilestones(page), commonStatusOf)
	if got := recordString(record, "departure_time"); got != "2026-11-19 07:00" {
		t.Errorf("departure_time = %q, want 首程出发时间", got)
	}
	if got := recordString(record, "origin"); got != "香港" {
		t.Errorf("origin = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-11-21 06:40" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "flight_no"); got != "CK264/CK621" {
		t.Errorf("flight_no = %q", got)
	}
}

// 112-95099605 实测形态：落地必须取「货物到达」（11-18 21:47），
// 不能被次日晚于它的「到达/理货完毕」（11-19 06:20）抢走；起飞=首程出发 08:40。
func TestCEAIRArrivalPrefersCargoArrival(t *testing.T) {
	page := `<table>
	  <tr><td>收货</td><td>20261117 01:47</td><td>香港</td><td></td></tr>
	  <tr><td>出发</td><td>20261117 08:40</td><td>香港</td><td>CK264</td></tr>
	  <tr><td>出发</td><td>20261118 17:57</td><td>重庆</td><td>CK621</td></tr>
	  <tr><td>货物到达</td><td>20261118 21:47</td><td>多伦多</td><td>CK621</td></tr>
	  <tr><td>到达</td><td>20261119 06:20</td><td>多伦多</td><td>CK621</td></tr>
	  <tr><td>理货完毕</td><td>20261119 06:20</td><td>多伦多</td><td></td></tr>
	  <tr><td>货物提取</td><td>20261119 10:11</td><td>多伦多</td><td></td></tr>
	</table>`
	record := milestoneRecord(parseCEAIRMilestones(page), commonStatusOf)
	if got := recordString(record, "departure_time"); got != "2026-11-17 08:40" {
		t.Errorf("departure_time = %q, want 首程出发", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-11-18 21:47" {
		t.Errorf("arrival_time = %q, want 货物到达时间", got)
	}
	if got := recordString(record, "destination"); got != "多伦多" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(record, "status"); got != "已交付" {
		t.Errorf("status = %q", got)
	}
}

// 单程直飞只有一段出发时，首程=唯一段，不受影响。
func TestCEAIRDepartureSingleLegUnaffected(t *testing.T) {
	page := `<table>
	  <tr><td>收货</td><td>20261119 00:17</td><td>上海</td><td></td></tr>
	  <tr><td>出发</td><td>20261119 08:00</td><td>上海</td><td>MU588</td></tr>
	  <tr><td>货物到达</td><td>20261119 20:00</td><td>洛杉矶</td><td>MU588</td></tr>
	</table>`
	record := milestoneRecord(parseCEAIRMilestones(page), commonStatusOf)
	if got := recordString(record, "departure_time"); got != "2026-11-19 08:00" {
		t.Errorf("departure_time = %q", got)
	}
	if got := recordString(record, "origin"); got != "上海" {
		t.Errorf("origin = %q", got)
	}
}

// 尚未起飞、只有收运节点时，仍回退用收货时间近似（保持 784 等旧行为）。
func TestMilestoneDepartureFallsBackToReceipt(t *testing.T) {
	items := []milestone{
		{Time: "2026-11-15 10:00", Event: "收货", Station: "重庆"},
		{Time: "2026-11-15 12:00", Event: "订舱确认", Station: "重庆"},
	}
	record := milestoneRecord(items, commonStatusOf)
	if got := recordString(record, "departure_time"); got != "2026-11-15 10:00" {
		t.Errorf("departure_time = %q, want 收货兜底", got)
	}
}

func TestMilestoneStatusFallsBackToLastEvent(t *testing.T) {
	items := []milestone{
		{Time: "2026-11-15 10:00", Event: "收货", Station: "重庆"},
		{Time: "2026-11-15 12:00", Event: "订舱确认", Station: "重庆"},
	}
	record := milestoneRecord(items, commonStatusOf)
	if got := recordString(record, "status"); got != "订舱确认" {
		t.Fatalf("status = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "" {
		t.Fatalf("没有到达节点时 arrival_time 应为空：%q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "" {
		t.Fatalf("没有到达时间时不应标类型：%q", got)
	}
}

func TestMilestoneNormalizesTimes(t *testing.T) {
	items := []milestone{{Time: "2026-11-15 14:20", Event: "出发", Station: "重庆"}}
	record := milestoneRecord(items, commonStatusOf)
	if got := recordString(record, "departure_time"); got != "2026-11-15 14:20" {
		t.Fatalf("departure_time = %q", got)
	}
	if _, err := time.Parse("2006-01-02 15:04", recordString(record, "departure_time")); err != nil {
		t.Fatalf("时间格式不对：%v", err)
	}
}
