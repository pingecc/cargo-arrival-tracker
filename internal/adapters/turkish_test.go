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
