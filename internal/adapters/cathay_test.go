package adapters

import (
	"strings"
	"testing"
	"time"
)

// 国泰真实接口结构（160-19553936 实测）：bookingStatuses 里带 STD/ETD/ATD、STA/ETA/ATA。
const cathayRealShapeJSON = `{
  "airlineCodeNbr": "160",
  "AWBNumber": "12345675",
  "pieces": 14,
  "isEmptyBooking": false,
  "bookingInfo": [
    {"from": "NKG", "to": "HKG", "totalPcs": 14, "isSplit": false,
     "bookingStatuses": [
       {"status": "Confirmed", "flight": "CX357/11NOV", "pieces": 14,
        "STD": "2026-11-11T14:15:00+08:00",
        "ETD": "2026-11-11T14:20:00+08:00",
        "ATD": "2026-11-11T14:38:00+08:00",
        "STA": "2026-11-11T17:10:00+08:00",
        "ETA": "2026-11-11T17:07:00+08:00",
        "ATA": "2026-11-11T17:08:00+08:00"}]},
    {"from": "HKG", "to": "YVR", "totalPcs": 14, "isSplit": false,
     "bookingStatuses": [
       {"status": "Confirmed", "flight": "CX838/11NOV", "pieces": 14,
        "STD": "2026-11-11T23:50:00+08:00",
        "ETD": "",
        "ATD": "2026-11-12T00:05:00+08:00",
        "STA": "2026-11-11T20:30:00-08:00",
        "ETA": "2026-11-11T20:10:00-08:00",
        "ATA": "2026-11-11T20:22:00-08:00"}]}
  ],
  "latestStatus": {"status": "Delivered", "items": []}
}`

const cathaySplitShapeJSON = `{
  "airlineCodeNbr": "160",
  "AWBNumber": "12345675",
  "pieces": 47,
  "bookingInfo": [
    {"from": "HKG", "to": "YYZ", "totalPcs": 47, "isSplit": true,
     "bookingStatuses": [
       {"flight": "CX838/11NOV", "pieces": 41,
        "ATD": "2026-11-11T14:38:00+08:00", "ATA": "2026-11-12T09:19:00-05:00"},
       {"flight": "CX838/13NOV", "pieces": 6,
        "ATD": "2026-11-13T10:28:00+08:00", "ETA": "2026-11-13T09:18:00-05:00"}]}
  ],
  "latestStatus": {"status": "In Transit", "items": []}
}`

const cathayFallbackShapeJSON = `{
  "data": {
    "awbNumber": "12345675",
    "milestones": [
      {"flightNo": "CX254", "origin": {"iata": "HKG"}, "destination": {"iata": "FRA"},
       "departureDateTime": "2026-11-13T01:20:00", "eta": "2026-11-13 06:55"}
    ]
  }
}`

func TestCathayRealShapeSingleBatch(t *testing.T) {
	payload := mustJSON(t, cathayRealShapeJSON)
	records := buildCathayRecords(payload, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"origin":         "NKG",
		"destination":    "YVR",
		"departure_time": "2026-11-11 14:38", // ATD
		"arrival_time":   "2026-11-11 20:22", // ATA（当地时间）
		"arrival_kind":   "实际",
		"flight_no":      "CX357/CX838",
		"status":         "已交付",
		"batch_label":    "",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 14 {
		t.Errorf("pieces = %d", got)
	}
}

func TestCathaySplitProducesOneRowPerBatch(t *testing.T) {
	payload := mustJSON(t, cathaySplitShapeJSON)
	records := buildCathayRecords(payload, time.Now())
	if len(records) != 2 {
		t.Fatalf("记录数 = %d", len(records))
	}
	first, second := records[0], records[1]

	if got := recordString(first, "batch_label"); got != "1/2" {
		t.Errorf("first batch_label = %q", got)
	}
	if got := recordInt(first, "pieces"); got != 41 {
		t.Errorf("first pieces = %d", got)
	}
	if got := recordString(first, "arrival_time"); got != "2026-11-12 09:19" {
		t.Errorf("first arrival_time = %q", got)
	}
	if got := recordString(first, "arrival_kind"); got != "实际" {
		t.Errorf("first arrival_kind = %q", got)
	}

	if got := recordString(second, "batch_label"); got != "2/2" {
		t.Errorf("second batch_label = %q", got)
	}
	if got := recordInt(second, "pieces"); got != 6 {
		t.Errorf("second pieces = %d", got)
	}
	if got := recordString(second, "arrival_time"); got != "2026-11-13 09:18" {
		t.Errorf("second arrival_time = %q", got)
	}
	if got := recordString(second, "arrival_kind"); got != "预计" {
		t.Errorf("second arrival_kind = %q", got)
	}
}

// 160-12788090 实况：HKG→YVR 旧航程（13 Dec）取消 Not confirm，重新订到
// 14 Dec 全量 50 件确认——这是改签不是分批，应只出一条记录。
const cathayRebookedShapeJSON = `{
  "airlineCodeNbr": "160",
  "AWBNumber": "12788090",
  "pieces": 50,
  "bookingInfo": [
    {"from": "CAN", "to": "HKG", "totalPcs": 47, "isSplit": false,
     "bookingStatuses": [
       {"status": "Confirmed (allotment)", "flight": "CX923/12DEC", "pieces": 47,
        "ATD": "2026-12-12T05:37:00+08:00", "ATA": "2026-12-12T07:06:00+08:00"}]},
    {"from": "HKG", "to": "YVR", "totalPcs": 50, "isSplit": false,
     "bookingStatuses": [
       {"status": "Not confirm", "flight": "CX838/13DEC", "pieces": 50,
        "STD": "2026-12-13T15:35:00+08:00", "STA": "2026-12-13T10:51:00-08:00"},
       {"status": "Confirmed (allotment)", "flight": "CX838/14DEC", "pieces": 50,
        "STD": "2026-12-14T15:30:00+08:00", "STA": "2026-12-14T10:40:00-08:00"}]}
  ],
  "latestStatus": {"status": "In Transit", "items": []}
}`

func TestCathayRebookedLegIsNotSplit(t *testing.T) {
	payload := mustJSON(t, cathayRebookedShapeJSON)
	records := buildCathayRecords(payload, time.Now())
	if len(records) != 1 {
		t.Fatalf("改签不应拆成分批，记录数 = %d：%v", len(records), records)
	}
	record := records[0]
	if got := recordString(record, "flight_no"); got != "CX923/CX838" {
		t.Errorf("flight_no = %q，应保留新订舱 CX838/14DEC", got)
	}
	if got := recordString(record, "departure_time"); got != "2026-12-12 05:37" {
		t.Errorf("departure_time = %q，起飞应取首程（CAN→HKG）时间", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-12-14 10:40" {
		t.Errorf("arrival_time = %q，应取新航程时间", got)
	}
	if got := recordString(record, "batch_label"); got != "" {
		t.Errorf("batch_label = %q，改签不应有批次号", got)
	}
	if got := recordInt(record, "pieces"); got != 50 {
		t.Errorf("pieces = %d", got)
	}
}

func TestCathayTimePriority(t *testing.T) {
	build := func(status string) map[string]any {
		payload := mustJSON(t, `{"bookingInfo": [{"from": "HKG", "to": "YVR", "totalPcs": 1,
			"bookingStatuses": [`+status+`]}]}`)
		records := buildCathayRecords(payload, time.Now())
		if len(records) != 1 {
			t.Fatalf("记录数 = %d", len(records))
		}
		return records[0]
	}

	actual := build(`{"flight": "CX1/11NOV", "ATD": "2026-11-11T10:00:00+08:00",
		"ATA": "2026-11-11T20:00:00-08:00", "ETA": "2026-11-11T20:30:00-08:00",
		"STA": "2026-11-11T21:00:00-08:00"}`)
	if got := recordString(actual, "departure_time"); got != "2026-11-11 10:00" {
		t.Errorf("actual departure = %q", got)
	}
	if got := recordString(actual, "arrival_kind"); got != "实际" {
		t.Errorf("actual kind = %q", got)
	}

	estimated := build(`{"flight": "CX1/11NOV", "ETA": "2026-11-11T20:30:00-08:00",
		"STA": "2026-11-11T21:00:00-08:00"}`)
	if got := recordString(estimated, "arrival_time"); got != "2026-11-11 20:30" {
		t.Errorf("estimated arrival = %q", got)
	}
	if got := recordString(estimated, "arrival_kind"); got != "预计" {
		t.Errorf("estimated kind = %q", got)
	}

	scheduled := build(`{"flight": "CX1/11NOV", "STA": "2026-11-11T21:00:00-08:00"}`)
	if got := recordString(scheduled, "arrival_time"); got != "2026-11-11 21:00" {
		t.Errorf("scheduled arrival = %q", got)
	}
	if got := recordString(scheduled, "arrival_kind"); got != "计划" {
		t.Errorf("scheduled kind = %q", got)
	}
}

func TestCathayEmptyBooking(t *testing.T) {
	if records := buildCathayRecords(mustJSON(t, `{"AWBNumber": "1", "isEmptyBooking": true}`), time.Now()); len(records) != 0 {
		t.Fatalf("空订舱不应产出记录：%v", records)
	}
	if records := buildCathayRecords(mustJSON(t, `{}`), time.Now()); len(records) != 0 {
		t.Fatalf("空对象不应产出记录：%v", records)
	}
}

func TestCathayFallbackScanning(t *testing.T) {
	records := buildCathayRecords(mustJSON(t, cathayFallbackShapeJSON), time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := recordString(record, "origin"); got != "HKG" {
		t.Errorf("origin = %q", got)
	}
	if got := recordString(record, "destination"); got != "FRA" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-11-13 06:55" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "预计" {
		t.Errorf("arrival_kind = %q", got)
	}
}

func TestCathayErrorPayloadDetection(t *testing.T) {
	// fetch 层会把 error 字段映射成中文错误（这里只验证解析层不吞掉错误结构）
	payload := mustJSON(t, `{"error": {"code": "5200", "message": "The AWB is already marked as USE"}}`)
	if _, exists := payload["error"]; !exists {
		t.Fatal("error 字段丢失")
	}
	if records := buildCathayRecords(payload, time.Now()); len(records) != 0 {
		t.Fatalf("错误返回不应产出记录")
	}
}

func TestCathayLooksLikeDateTime(t *testing.T) {
	if !cathayLooksLikeDateTime("2026-11-13T01:20:00") {
		t.Fatal("ISO 时间应被识别")
	}
	if !cathayLooksLikeDateTime("13 NOV 2026 14:05") {
		t.Fatal("英文月份时间应被识别")
	}
	if cathayLooksLikeDateTime("") || cathayLooksLikeDateTime(nil) {
		t.Fatal("空值不应被识别为时间")
	}
	if cathayLooksLikeDateTime("CX357") {
		t.Fatal("航班号不应被识别为时间")
	}
}

func TestCathayFlightNoFromObject(t *testing.T) {
	leg := mustJSON(t, `{"fltNo": {"carCode": "CX", "fltNo": "357"}}`)
	if got := cathayFlightNo(leg); got != "CX357" {
		t.Fatalf("flight_no = %q", got)
	}
	if !strings.HasPrefix(cathayStatusLabels["delivered"], "已交付") {
		t.Fatal("状态映射缺失")
	}
}

// 国泰接口会把在途货态返回成英文「In progress」；映射缺失时界面会直接显示英文。
func TestCathayInProgressStatusIsTranslated(t *testing.T) {
	payload := mustJSON(t, `{"latestStatus": {"status": "In progress", "items": []}}`)
	if got := cathayShipmentStatus(payload); got != "运输中" {
		t.Fatalf("In progress 状态 = %q，期望「运输中」", got)
	}
}
