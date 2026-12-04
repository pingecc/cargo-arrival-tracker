package adapters

import (
	"testing"
	"time"
)

// 长荣真实返回（695-57162420：HKG→TPE→YYZ，两段都已实际起飞/落地）。
const evaRealJSON = `{
  "AWBNo": "695-57162420",
  "From": "HKG",
  "To": "YYZ",
  "TotalPieces": 39,
  "CurrentStatus": "39P / 735.0kg arrived on flight BR0658 at 17:18 on 2026/11/14 in YYZ",
  "Status": "ARR",
  "FlightInfoList": [
    {"FlightNo": "BR6536 ", "DepartureDate": "2026/11/14", "DepartureTime": "04:17 (Actual)",
     "ArrivalDate": "2026/11/14 00:00", "ArrivalTime": "06:20 (Actual)",
     "Departure": "HKG", "Arrival": "TPE", "Pieces": 39, "Weight": 735, "Vehicle": "Air"},
    {"FlightNo": "BR0658 ", "DepartureDate": "2026/11/14", "DepartureTime": "10:05 (Actual)",
     "ArrivalDate": "2026/11/14 00:00", "ArrivalTime": "17:18 (Actual)",
     "Departure": "TPE", "Arrival": "YYZ", "Pieces": 39, "Weight": 735, "Vehicle": "Air"}
  ]
}`

func TestEvaRealResponseParsing(t *testing.T) {
	payload := mustJSON(t, evaRealJSON)
	records := buildEvaRecords(payload)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":      "BR6536/BR0658",
		"origin":         "HKG",
		"destination":    "YYZ",
		"departure_time": "2026-11-14 04:17",
		"arrival_time":   "2026-11-14 17:18",
		"arrival_kind":   "实际",
		"status":         "已落地",
		"batch_label":    "",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 39 {
		t.Errorf("pieces = %d", got)
	}
}

// 长荣真实返回（695-57873362：总 45 件；后两段都到 YVR——26 件 11-18、19 件 11-19，
// 第 1 段 HKG→TPE 是两批共用的中转）。
const evaSplitJSON = `{
  "AWBNo": "695-57873362",
  "From": "HKG",
  "To": "YVR",
  "TotalPieces": 45,
  "Status": "ARR",
  "CurrentStatus": "19P / 358.0kg arrived on flight BR0010 at 19:10 on 2026/11/19 in YVR",
  "FlightInfoList": [
    {"FlightNo": "BR0872 ", "DepartureDate": "2026/11/18", "DepartureTime": "20:17 (Actual)",
     "ArrivalDate": "2026/11/18 00:00", "ArrivalTime": "22:03 (Actual)",
     "Departure": "HKG", "Arrival": "TPE", "Pieces": 45, "Weight": 848, "Vehicle": "Air"},
    {"FlightNo": "BR0010 ", "DepartureDate": "2026/11/18", "DepartureTime": "23:55 (Actual)",
     "ArrivalDate": "2026/11/18 00:00", "ArrivalTime": "19:16 (Actual)",
     "Departure": "TPE", "Arrival": "YVR", "Pieces": 26, "Weight": 490, "Vehicle": "Air"},
    {"FlightNo": "BR0010 ", "DepartureDate": "2026/11/19", "DepartureTime": "23:59 (Actual)",
     "ArrivalDate": "2026/11/19 00:00", "ArrivalTime": "19:10 (Actual)",
     "Departure": "TPE", "Arrival": "YVR", "Pieces": 19, "Weight": 358, "Vehicle": "Air"}
  ]
}`

func TestEvaSplitShipmentBatches(t *testing.T) {
	records := buildEvaRecords(mustJSON(t, evaSplitJSON))
	if len(records) != 2 {
		t.Fatalf("分批运单应拆成 2 趟，实际 %d", len(records))
	}

	first, second := records[0], records[1]
	for key, want := range map[string]string{
		"batch_label":    "1/2",
		"flight_no":      "BR0872/BR0010",
		"origin":         "HKG",
		"destination":    "YVR",
		"departure_time": "2026-11-18 20:17",
		"arrival_time":   "2026-11-18 19:16",
		"arrival_kind":   "实际",
		"status":         "已落地",
	} {
		if got := recordString(first, key); got != want {
			t.Errorf("第 1 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(first, "pieces"); got != 26 {
		t.Errorf("第 1 批 pieces = %d，期望 26", got)
	}

	for key, want := range map[string]string{
		"batch_label":  "2/2",
		"flight_no":    "BR0872/BR0010",
		"arrival_time": "2026-11-19 19:10",
		"arrival_kind": "实际",
	} {
		if got := recordString(second, key); got != want {
			t.Errorf("第 2 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(second, "pieces"); got != 19 {
		t.Errorf("第 2 批 pieces = %d，期望 19", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 45 {
		t.Errorf("两批件数合计 = %d，期望 45", total)
	}
}

func TestEvaParseTimeField(t *testing.T) {
	cases := []struct {
		input string
		clock string
		kind  string
	}{
		{"04:17 (Actual)", "04:17", "实际"},
		{"06:20 (Estimated)", "06:20", "预计"},
		{"08:00 (Scheduled)", "08:00", "计划"},
		{"17:18", "17:18", ""},
		{"", "", ""},
	}
	for _, item := range cases {
		clock, kind := evaParseTimeField(item.input)
		if clock != item.clock || kind != item.kind {
			t.Errorf("parseTimeField(%q) = (%q,%q), want (%q,%q)",
				item.input, clock, kind, item.clock, item.kind)
		}
	}
	if clock, kind := evaParseTimeField(nil); clock != "" || kind != "" {
		t.Errorf("nil = (%q,%q)", clock, kind)
	}
}

func TestEvaLegTime(t *testing.T) {
	leg := mustJSON(t, `{"DepartureDate": "2026/11/20", "DepartureTime": "23:50 (Scheduled)",
		"ArrivalDate": "2026/11/21 00:00", "ArrivalTime": "06:30 (Estimated)"}`)
	if dep, kind := evaLegTime(leg, "dep"); dep != "2026-11-20 23:50" || kind != "计划" {
		t.Errorf("dep = (%q,%q)", dep, kind)
	}
	if arr, kind := evaLegTime(leg, "arr"); arr != "2026-11-21 06:30" || kind != "预计" {
		t.Errorf("arr = (%q,%q)", arr, kind)
	}

	withoutArrivalDate := mustJSON(t, `{"DepartureDate": "2026/11/20",
		"DepartureTime": "08:00 (Actual)", "ArrivalTime": "12:30 (Actual)"}`)
	if arr, kind := evaLegTime(withoutArrivalDate, "arr"); arr != "2026-11-20 12:30" || kind != "实际" {
		t.Errorf("fallback arr = (%q,%q)", arr, kind)
	}
}

func TestEvaFlightNoFormatting(t *testing.T) {
	cases := []struct {
		leg  string
		want string
	}{
		{`{"FlightNo": "BR6536 ", "Vehicle": "Air"}`, "BR6536"},
		{`{"FlightNo": "0658", "Vehicle": "Air"}`, "BR0658"},
		{`{"FlightNo": "T5", "Vehicle": "Truck"}`, "BR / T5"},
	}
	for _, item := range cases {
		if got := evaFlightNo(mustJSON(t, item.leg)); got != item.want {
			t.Errorf("flight_no(%s) = %q, want %q", item.leg, got, item.want)
		}
	}
}

func TestEvaStatusLabels(t *testing.T) {
	cases := map[string]string{
		`{"Status": "ARR"}`: "已落地",
		`{"Status": "DEP"}`: "运输中",
		`{"Status": "DLV"}`: "已交付",
		`{"Status": "XYZ", "CurrentStatus": "something"}`: "something",
	}
	for payload, want := range cases {
		if got := evaStatusLabel(mustJSON(t, payload)); got != want {
			t.Errorf("statusLabel(%s) = %q, want %q", payload, got, want)
		}
	}
}

func TestEvaMissingFlightInfo(t *testing.T) {
	if records := buildEvaRecords(mustJSON(t, `{"AWBNo": "695-1", "FlightInfoList": []}`)); len(records) != 0 {
		t.Fatal("空航班段不应产出记录")
	}
	if records := buildEvaRecords(mustJSON(t, `{"AWBNo": "695-1"}`)); len(records) != 0 {
		t.Fatal("缺字段不应产出记录")
	}
}

// Cargojet：APEX 结果表（按表头文本定位列）。
const cargojetResultHTML = `
<html><body>
<div id="report">
  <table class="report">
    <thead>
      <tr>
        <th>AWB No.</th><th>Flight No.</th><th>Origin</th><th>Destination</th>
        <th>Arrival Date / Time</th><th>Status</th>
      </tr>
    </thead>
    <tbody>
      <tr>
        <td>489-12345675</td><td>CJ 612</td><td>YHM</td><td>YYZ</td>
        <td>2026-11-15 18:40</td><td>ARRIVED</td>
      </tr>
    </tbody>
  </table>
</div>
</body></html>
`

const cargojetMultiLegHTML = `
<html><body>
<table class="report">
  <tr>
    <th>Flight</th><th>From</th><th>To</th><th>Departure</th><th>Arrival</th>
  </tr>
  <tr><td>CJ 100</td><td>YVR</td><td>YHM</td><td>2026-11-15 08:00</td><td>2026-11-15 12:30</td></tr>
  <tr><td>CJ 200</td><td>YHM</td><td>YYZ</td><td>2026-11-15 14:00</td><td>2026-11-15 18:40</td></tr>
</table>
</body></html>
`

func TestCargoJetParseSingleRow(t *testing.T) {
	records, err := parseCargoJetHTML(cargojetResultHTML, time.Now())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"origin":       "YHM",
		"destination":  "YYZ",
		"arrival_time": "2026-11-15 18:40",
		"status":       "ARRIVED",
		"flight_no":    "CJ 612",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestCargoJetParseMultiLegTakesLastArrival(t *testing.T) {
	records, err := parseCargoJetHTML(cargojetMultiLegHTML, time.Now())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	record := records[0]
	checks := map[string]string{
		"origin":         "YVR",
		"destination":    "YYZ",
		"departure_time": "2026-11-15 08:00",
		"arrival_time":   "2026-11-15 18:40",
		"flight_no":      "CJ 100/CJ 200",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestCargoJetInvalidAWB(t *testing.T) {
	page := `<html><body><div class="uMessage">The AWB number you have entered is not valid,
please enter a valid AWB number.</div></body></html>`
	_, err := parseCargoJetHTML(page, time.Now())
	if err == nil || !contains(err.Error(), "无效") {
		t.Fatalf("应报运单号无效，实际：%v", err)
	}
}

func TestCargoJetNoTableReturnsEmpty(t *testing.T) {
	records, err := parseCargoJetHTML("<html><body><p>nothing here</p></body></html>", time.Now())
	if err != nil || len(records) != 0 {
		t.Fatalf("records=%v err=%v", records, err)
	}
}

func TestCargoJetTimeNormalizationApplied(t *testing.T) {
	page := cargojetResultHTML[:0] + regexpReplace(cargojetResultHTML, "2026-11-15 18:40", "15-11-2026 18:40")
	records, err := parseCargoJetHTML(page, time.Now())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if got := recordString(records[0], "arrival_time"); got != "2026-11-15 18:40" {
		t.Fatalf("arrival_time = %q", got)
	}
}

// WestJet：顶部标签 + gvBkAcInfo 表格（Booked 计划段 + Milestone 实际段）。
func westjetPage(labels map[string]string, rows string) string {
	labelHTML := ""
	for key, value := range labels {
		labelHTML += `<span id="ctl00_ContentPlaceHolder1_` + key + `">` + value + `</span>`
	}
	return `
<html><body>
<h1>Document not found</h1>
` + labelHTML + `
<table id="ctl00_ContentPlaceHolder1_gvBkAcInfo">
` + rows + `
</table>
</body></html>`
}

func TestWestJetInTransitUsesPlannedArrival(t *testing.T) {
	page := westjetPage(map[string]string{
		"lblAWBNo": "838-30387674", "lblOrigin": "ICN", "lblDestination": "YYZ",
		"lblPcs": "127 P", "lblGrossWt": "983.00 Kgs",
	}, `
    <tr><td>Status</td><td>Station</td><td>Dest</td><td>Pcs</td><td>Weight</td>
        <td>Flight#</td><td>Event Date-Time</td></tr>
    <tr><td>Booked</td><td>ICN</td><td>NRT</td><td>127</td><td>983.00 Kgs</td>
        <td>WE503 ICN -NRT</td><td>10/28/2026 07:33</td></tr>
    <tr><td>Booked</td><td>NRT</td><td>YYC</td><td>127</td><td>983.00 Kgs</td>
        <td>WS081 NRT 11/11/2026 18:30-YYC 11/11/2026 12:35</td>
        <td>10/28/2026 07:33</td></tr>
    <tr><td>Booked</td><td>YYC</td><td>YYZ</td><td>127</td><td>983.00 Kgs</td>
        <td>WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00</td>
        <td>10/28/2026 07:33</td></tr>
    <tr><td>Station</td><td>Milestone</td><td>Pcs</td><td>Weight</td><td>Flight#</td>
        <td>Flight DateTime (LT)</td><td>Event DateTime(LT)</td><td>Org</td><td>Dest</td>
        <td>ULD</td></tr>
    <tr><td>YYC</td><td>Arrived</td><td>17</td><td>134.00 Kgs</td><td>WS081</td>
        <td>11/11/2026 12:35</td><td>11/11/2026 17:16</td><td>NRT</td><td>YYC</td>
        <td>PMC30247WS</td></tr>
    `)

	records, err := parseWestJetHTML(page)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":      "WE503/WS081/WS620",
		"origin":         "ICN",
		"destination":    "YYZ",
		"departure_time": "2026-11-11 18:30",
		"arrival_time":   "2026-11-13 05:00",
		"arrival_kind":   "计划",
		"status":         "运输中",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 127 {
		t.Errorf("pieces = %d", got)
	}
}

func TestWestJetArrivedUsesActualAtDestination(t *testing.T) {
	page := westjetPage(map[string]string{
		"lblAWBNo": "838-30387674", "lblOrigin": "ICN", "lblDestination": "YYZ",
		"lblPcs": "127 P",
	}, `
    <tr><td>Status</td><td>Station</td><td>Dest</td><td>Pcs</td><td>Weight</td>
        <td>Flight#</td><td>Event Date-Time</td></tr>
    <tr><td>Booked</td><td>YYC</td><td>YYZ</td><td>127</td><td>983.00 Kgs</td>
        <td>WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00</td>
        <td>10/28/2026 07:33</td></tr>
    <tr><td>Station</td><td>Milestone</td><td>Pcs</td><td>Weight</td><td>Flight#</td>
        <td>Flight DateTime (LT)</td><td>Event DateTime(LT)</td><td>Org</td><td>Dest</td>
        <td>ULD</td></tr>
    <tr><td>YYZ</td><td>Arrived</td><td>127</td><td>983.00 Kgs</td><td>WS620</td>
        <td>11/13/2026 05:12</td><td>11/13/2026 06:40</td><td>YYC</td><td>YYZ</td>
        <td>PMC1</td></tr>
    `)

	records, err := parseWestJetHTML(page)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	record := records[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-13 05:12" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "实际" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "status"); got != "已落地" {
		t.Errorf("status = %q", got)
	}
}

func TestWestJetNotFound(t *testing.T) {
	page := `<html><body><h1>Document not found</h1><p>No Records Found</p>
<table id="ctl00_ContentPlaceHolder1_gvBkAcInfo"></table></body></html>`
	_, err := parseWestJetHTML(page)
	if err == nil || !contains(err.Error(), "No Records Found") {
		t.Fatalf("应报 No Records Found，实际：%v", err)
	}
}

func TestWestJetEmptyHTML(t *testing.T) {
	records, err := parseWestJetHTML("<html><body></body></html>")
	if err != nil || len(records) != 0 {
		t.Fatalf("records=%v err=%v", records, err)
	}
}
