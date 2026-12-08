package adapters

import (
	"strings"
	"testing"
)

// 土耳其航空 235-99368544 的真实「Status History」表格（2026-11-20 抓取），
// 列顺序：Status / Description / Station / Flight no / Planned pieces/weight /
// Actual pieces / weight / Actual time / ETA / ETD
var turkishRealRows = [][]string{
	{"BKD", "Shipment Booked", "CAN", "TK6577", "6 / 171 kg", "- / - kg", "14.11.2026 07:00", "13.11.2026 11:45", "13.11.2026 05:05"},
	{"BKD", "Shipment Booked", "IST", "TK0287", "6 / 171 kg", "- / - kg", "14.11.2026 07:00", "14.11.2026 21:00", "14.11.2026 18:05"},
	{"RCS", "Shipment Accepted", "CAN", "", "6 / 171 kg", "6 / 171 kg", "12.11.2026 22:11", "", ""},
	{"DEP", "Shipment Departed", "CAN", "TK6577", "6 / 171 kg", "6 / 171 kg", "13.11.2026 15:01", "13.11.2026 11:45", "13.11.2026 05:05"},
	{"RCF", "Shipment Received From Flight", "IST", "TK6577", "6 / 171 kg", "6 / 171 kg", "14.11.2026 05:28", "13.11.2026 11:45", "13.11.2026 05:05"},
	{"DEP", "Shipment Departed", "IST", "TK0287", "6 / 171 kg", "6 / 171 kg", "14.11.2026 18:29", "14.11.2026 21:00", "14.11.2026 18:05"},
	{"ARR", "Shipment Arrived", "YYZ", "TK0287", "6 / 171 kg", "6 / 171 kg", "14.11.2026 22:01", "14.11.2026 21:00", "14.11.2026 18:05"},
	{"RCF", "Shipment Received From Flight", "YYZ", "TK0287", "6 / 171 kg", "6 / 171 kg", "14.11.2026 22:01", "14.11.2026 21:00", "14.11.2026 18:05"},
	{"NFD", "Shipment Notified For Delivery", "YYZ", "", "6 / 171 kg", "6 / 171 kg", "14.11.2026 22:01", "", ""},
	{"DLV", "Shipment Delivered", "YYZ", "", "6 / 171 kg", "6 / 171 kg", "15.11.2026 12:21", "", ""},
}

func TestTurkishBuildRecordsRealShipment(t *testing.T) {
	records := turkishBuildRecords(turkishPayload{Rows: turkishRealRows})
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got := record["flight_no"]; got != "TK6577/TK0287" {
		t.Errorf("flight_no = %v，期望 TK6577/TK0287", got)
	}
	if got := record["origin"]; got != "CAN" {
		t.Errorf("origin = %v，期望 CAN", got)
	}
	if got := record["destination"]; got != "YYZ" {
		t.Errorf("destination = %v，期望 YYZ", got)
	}
	if got := record["departure_time"]; got != "2026-11-13 15:01" {
		t.Errorf("departure_time = %v，期望第一段实际起飞 2026-11-13 15:01", got)
	}
	if got := record["arrival_time"]; got != "2026-11-14 22:01" {
		t.Errorf("arrival_time = %v，期望到港实际时间 2026-11-14 22:01（不是交付时间）", got)
	}
	if got := record["arrival_kind"]; got != "实际" {
		t.Errorf("arrival_kind = %v，期望 实际", got)
	}
	if got := record["status"]; got != "已交付" {
		t.Errorf("status = %v，期望 已交付", got)
	}
	pieces, ok := record["pieces"].(*int)
	if !ok || pieces == nil || *pieces != 6 {
		t.Errorf("pieces = %v，期望 6", record["pieces"])
	}
	milestones, ok := record["milestones"].([]map[string]any)
	if !ok || len(milestones) != len(turkishRealRows) {
		t.Fatalf("milestones 数量 = %d，期望 %d", len(milestones), len(turkishRealRows))
	}
}

func TestTurkishBuildRecordsArrivalFallsBackToETA(t *testing.T) {
	rows := [][]string{
		{"RCS", "Shipment Accepted", "CAN", "", "6 / 171 kg", "6 / 171 kg", "12.11.2026 22:11", "", ""},
		{"DEP", "Shipment Departed", "CAN", "TK6577", "", "", "", "13.11.2026 11:45", "13.11.2026 05:05"},
		{"ARR", "Shipment Arrived", "IST", "TK6577", "", "", "", "13.11.2026 11:45", "13.11.2026 05:05"},
	}
	records := turkishBuildRecords(turkishPayload{Rows: rows})
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	if got := records[0]["arrival_time"]; got != "2026-11-13 11:45" {
		t.Errorf("arrival_time = %v，期望回退到 ETA", got)
	}
	if got := records[0]["arrival_kind"]; got != "预计" {
		t.Errorf("arrival_kind = %v，期望 预计", got)
	}
	if got := records[0]["departure_time"]; got != "2026-11-13 05:05" {
		t.Errorf("departure_time = %v，期望回退到 ETD", got)
	}
}

func TestTurkishBuildRecordsEmpty(t *testing.T) {
	if records := turkishBuildRecords(turkishPayload{}); records != nil {
		t.Fatalf("空行应返回 nil，实际 %v", records)
	}
}

// 2026-12-07 用户反馈：CAN→IST→YYZ 多程票，中转 IST 已 RCF（实际），
// 终点 YYZ 还没落地。落地时间应显示终点段的预计（DEP 行带的 ETA），
// 而不是把中转 IST 的实际到港当成最终落地。
func TestTurkishTransitArrivalNotFinalDestination(t *testing.T) {
	rows := [][]string{
		{"RCS", "Shipment Accepted", "CAN", "", "48 / 873 kg", "48 / 873 kg", "01.12.2026 18:59", "", ""},
		{"DEP", "Shipment Departed", "CAN", "TK6575", "48 / 873 kg", "48 / 873 kg", "03.12.2026 22:10", "04.12.2026 01:56", "03.12.2026 20:00"},
		{"RCF", "Shipment Received From Flight", "IST", "TK6575", "48 / 873 kg", "48 / 873 kg", "04.12.2026 01:56", "04.12.2026 01:56", "03.12.2026 20:00"},
		{"DEP", "Shipment Departed", "IST", "TK6019", "48 / 873 kg", "48 / 873 kg", "05.12.2026 03:48", "05.12.2026 21:00", "04.12.2026 18:05"},
	}
	payload := turkishPayload{Rows: rows, Summary: turkishSummary{To: "Toronto (YYZ)"}}
	records := turkishBuildRecords(payload)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := record["destination"]; got != "YYZ" {
		t.Errorf("destination = %v，期望 YYZ", got)
	}
	if got := record["arrival_time"]; got != "2026-12-05 21:00" {
		t.Errorf("arrival_time = %v，期望终点段预计 2026-12-05 21:00（不能是中转 2026-12-04 01:56）", got)
	}
	if got := record["arrival_kind"]; got != "预计" {
		t.Errorf("arrival_kind = %v，期望 预计", got)
	}
}

// 概览没拿到 To 时，也不能用中转站的 RCF 当落地；用最深一段的 ETA。
func TestTurkishTransitArrivalWithoutSummaryTo(t *testing.T) {
	rows := [][]string{
		{"RCS", "Shipment Accepted", "CAN", "", "48 / 873 kg", "48 / 873 kg", "01.12.2026 18:59", "", ""},
		{"RCF", "Shipment Received From Flight", "IST", "TK6575", "48 / 873 kg", "48 / 873 kg", "04.12.2026 01:56", "04.12.2026 01:56", "03.12.2026 20:00"},
		{"DEP", "Shipment Departed", "IST", "TK6019", "48 / 873 kg", "48 / 873 kg", "05.12.2026 03:48", "05.12.2026 21:00", "04.12.2026 18:05"},
	}
	records := turkishBuildRecords(turkishPayload{Rows: rows})
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	if got := records[0]["arrival_time"]; got != "2026-12-05 21:00" {
		t.Errorf("arrival_time = %v，期望最深一段预计 2026-12-05 21:00", got)
	}
}

// 终点已实际落地时，中转 RCF 不能覆盖终点的实际时间。
func TestTurkishFinalArrivalWinsOverTransit(t *testing.T) {
	rows := [][]string{
		turkishRealRows[4], // RCF IST 14.11 05:28（实际）
		turkishRealRows[7], // RCF YYZ 14.11 22:01（实际）
	}
	payload := turkishPayload{Rows: rows, Summary: turkishSummary{To: "Toronto (YYZ)"}}
	records := turkishBuildRecords(payload)
	if got := records[0]["arrival_time"]; got != "2026-11-14 22:01" {
		t.Errorf("arrival_time = %v，期望终点实际 2026-11-14 22:01", got)
	}
}


func TestTurkishStatusLabels(t *testing.T) {
	cases := map[string]string{
		"Shipment Delivered":             "已交付",
		"Shipment Notified For Delivery": "已通知提货",
		"Shipment Arrived":               "已落地",
		"Shipment Received From Flight":  "已到港",
		"Shipment Departed":              "已起飞",
		"Shipment Accepted":              "已收货",
		"Shipment Booked":                "已订舱",
	}
	for description, want := range cases {
		if got := turkishStatusFromDescription(description); got != want {
			t.Errorf("turkishStatusFromDescription(%q) = %q，期望 %q", description, got, want)
		}
	}
}

func TestTurkishNormalizeTime(t *testing.T) {
	cases := map[string]string{
		"14.11.2026 22:01":  "2026-11-14 22:01",
		"15 Nov 2026 12:21": "2026-11-15 12:21",
		"":                  "",
	}
	for input, want := range cases {
		if got := turkishNormalizeTime(input); got != want {
			t.Errorf("turkishNormalizeTime(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestTurkishFetchRejectsBadAWB(t *testing.T) {
	adapter := NewTurkishAdapter()
	defer adapter.Close()
	if _, err := adapter.Fetch(nil, nil, "235-123"); err == nil || !strings.Contains(err.Error(), "格式不合法") {
		t.Fatalf("非法运单号应报格式错误，实际：%v", err)
	}
}
