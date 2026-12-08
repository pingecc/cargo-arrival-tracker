package adapters

import (
	"encoding/json"
	"os"
	"testing"
)

// 用 2026-11-26 人工辅助取数拿到的真实网关 200 报文（014-24865153）校准专用解析。
// 该票 74 件在 YVR 拆批：60 件 AC114（11-20 到 YYZ）、14 件 AC122（11-21 到 YYZ）。
func TestACRecordsFromGatewaySplit(t *testing.T) {
	raw, err := os.ReadFile("testdata/aircanada_gateway_01424865153.json")
	if err != nil {
		t.Fatalf("读样本失败：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("样本 JSON 解析失败：%v", err)
	}

	records := acRecordsFromGateway(payload)
	if len(records) != 2 {
		t.Fatalf("应解析出 2 批，实际 %d 条", len(records))
	}

	first, second := records[0], records[1]

	if got := first["batch_label"]; got != "1/2" {
		t.Errorf("第一批 batch_label = %v，期望 1/2", got)
	}
	if got := second["batch_label"]; got != "2/2" {
		t.Errorf("第二批 batch_label = %v，期望 2/2", got)
	}
	if got := anyvalIntValue(first["pieces"]); got != 60 {
		t.Errorf("第一批件数 = %v，期望 60", got)
	}
	if got := anyvalIntValue(second["pieces"]); got != 14 {
		t.Errorf("第二批件数 = %v，期望 14", got)
	}
	if got := first["flight_no"]; got != "AC008/AC114" {
		t.Errorf("第一批航班 = %v，期望 AC008/AC114", got)
	}
	if got := second["flight_no"]; got != "AC008/AC122" {
		t.Errorf("第二批航班 = %v，期望 AC008/AC122", got)
	}
	if got := first["destination"]; got != "YYZ" {
		t.Errorf("目的地 = %v，期望 YYZ", got)
	}
	if got := first["arrival_kind"]; got != "实际" {
		t.Errorf("到达口径 = %v，期望 实际", got)
	}
	// 到达时间：AC114 11-20 20:03 在前，AC122 11-21 01:28 在后
	if got := first["arrival_time"]; got != "2026-11-20 20:03" {
		t.Errorf("第一批到达 = %v，期望 2026-11-20 20:03", got)
	}
	if got := second["arrival_time"]; got != "2026-11-21 01:28" {
		t.Errorf("第二批到达 = %v，期望 2026-11-21 01:28", got)
	}
	// 起飞取首段 AC008 的 DEP（2026-11-20 11:04）
	if got := first["departure_time"]; got != "2026-11-20 11:04" {
		t.Errorf("起飞 = %v，期望 2026-11-20 11:04", got)
	}
	// 里程碑带入（供兜底证据图与时间线使用）
	if milestones, ok := first["milestones"].([]map[string]any); !ok || len(milestones) < 20 {
		t.Errorf("里程碑条数异常：%v", len(milestones))
	}
}

func anyvalIntValue(value any) int {
	if typed, ok := value.(*int); ok && typed != nil {
		return *typed
	}
	return -1
}

// 2026-12-07 用户反馈：014 已落地但没显示落地时间——目的站的 FAR/AWA/NFD 事件
// 缺航班号或件数时，旧的分批解析直接落到「在途兜底」，落地时间是空或预计。
// 此时应按已到港处理：取目的站最新到达事件的实际时间。
func TestACGatewayLandedWithoutBatchDetails(t *testing.T) {
	payload := map[string]any{
		"trackingResponse": map[string]any{
			"shipmentDetails": map[string]any{
				"awb": "01424816956",
				"routing": map[string]any{
					"origin":      map[string]any{"station": "YVR"},
					"destination": map[string]any{"station": "YYZ"},
				},
				"awbInfo": map[string]any{
					"packageDetails": map[string]any{"pieces": 74},
				},
			},
			"statusHistory": []any{
				map[string]any{"statusDetail": map[string]any{
					"current": "DEP", "date": "2026-12-01", "time": "11:04",
					"stationCode": "YVR", "flight": "AC008/01DEC26"}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-02", "time": "07:10",
					"stationCode": "YYZ", "flight": ""}}, // 缺航班号/件数
			},
		},
	}
	records := acRecordsFromGateway(payload)
	if len(records) != 1 {
		t.Fatalf("应解析出 1 条整票记录，实际 %d", len(records))
	}
	record := records[0]
	if got := record["arrival_time"]; got != "2026-12-02 07:10" {
		t.Errorf("arrival_time = %v，期望目的站 FAR 实际 2026-12-02 07:10", got)
	}
	if got := record["arrival_kind"]; got != "实际" {
		t.Errorf("arrival_kind = %v，期望 实际", got)
	}
	if got := record["destination"]; got != "YYZ" {
		t.Errorf("destination = %v，期望 YYZ", got)
	}
	if got := anyvalIntValue(record["pieces"]); got != 74 {
		t.Errorf("pieces = %v，期望 74", got)
	}
}
