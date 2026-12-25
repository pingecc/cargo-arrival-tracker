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
	// 整票件数随每批带出：工作台「总箱数」用整票值，不用已到批次合计。
	if got := anyvalIntValue(first["total_pieces"]); got != 74 {
		t.Errorf("第一批整票件数 = %v，期望 74", got)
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

// 2026-12-24 用户反馈 014-25097936：整票 106 件，先到两批共 42 件（28+14）。
// 各批件数之和小于整票时仍是真分批，各批各带整票件数 106，
// 不能把已到合计 42 当总箱数。
func TestACGatewayPartialArrivalKeepsTotalPieces(t *testing.T) {
	payload := map[string]any{
		"trackingResponse": map[string]any{
			"shipmentDetails": map[string]any{
				"awb": "01425097936",
				"routing": map[string]any{
					"origin":      map[string]any{"station": "HKG"},
					"destination": map[string]any{"station": "YYZ"},
				},
				"awbInfo": map[string]any{
					"packageDetails": map[string]any{"pieces": 106},
				},
			},
			"statusHistory": []any{
				map[string]any{"statusDetail": map[string]any{
					"current": "DEP", "date": "2026-12-21", "time": "11:00",
					"stationCode": "HKG", "flight": "KZ202/21DEC26", "pieces": 106}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-22", "time": "17:35",
					"stationCode": "YYZ", "flight": "AC114/22DEC26", "pieces": 14}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-23", "time": "06:28",
					"stationCode": "YYZ", "flight": "AC122/23DEC26", "pieces": 28}},
			},
		},
	}
	records := acRecordsFromGateway(payload)
	if len(records) != 2 {
		t.Fatalf("应解析出 2 批，实际 %d 条", len(records))
	}
	if got := anyvalIntValue(records[0]["pieces"]) + anyvalIntValue(records[1]["pieces"]); got != 42 {
		t.Errorf("各批件数合计 = %v，期望已到 42", got)
	}
	for index, record := range records {
		if got := anyvalIntValue(record["total_pieces"]); got != 106 {
			t.Errorf("第 %d 批整票件数 = %v，期望 106", index+1, got)
		}
	}
}

// 2026-12-22 用户反馈 014-24971074：41 件整票 HKG→YYZ，先配 AC114 后整票改配
// AC7310。YYZ 的 FAR 事件两条各带 41 件（41+41=82 > 整票 41），旧逻辑误判成
// 2 批共 82 件。改配应按整票一条记录，只保留最终承运航班。
func TestACGatewayRebookedNotSplit(t *testing.T) {
	payload := map[string]any{
		"trackingResponse": map[string]any{
			"shipmentDetails": map[string]any{
				"awb": "01424971074",
				"routing": map[string]any{
					"origin":      map[string]any{"station": "HKG"},
					"destination": map[string]any{"station": "YYZ"},
				},
				"awbInfo": map[string]any{
					"packageDetails": map[string]any{"pieces": 41},
				},
			},
			"statusHistory": []any{
				map[string]any{"statusDetail": map[string]any{
					"current": "DEP", "date": "2026-12-19", "time": "11:01",
					"stationCode": "HKG", "flight": "AC008/19DEC26", "pieces": 41}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-20", "time": "09:47",
					"stationCode": "YYZ", "flight": "AC114/20NOV26", "pieces": 41}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-21", "time": "04:09",
					"stationCode": "YYZ", "flight": "AC7310/20DEC26", "pieces": 41}},
				map[string]any{"statusDetail": map[string]any{
					"current": "NFD", "date": "2026-12-21", "time": "18:41",
					"stationCode": "YYZ", "flight": "AC7310/20DEC26", "pieces": 41}},
			},
		},
	}
	records := acRecordsFromGateway(payload)
	if len(records) != 1 {
		t.Fatalf("改配应输出 1 条整票记录，实际 %d 条", len(records))
	}
	record := records[0]
	if got := record["flight_no"]; got != "AC008/AC7310" {
		t.Errorf("flight_no = %v，期望 AC008/AC7310", got)
	}
	if got := record["batch_label"]; got != "" {
		t.Errorf("batch_label = %v，期望空（非分批）", got)
	}
	if got := anyvalIntValue(record["pieces"]); got != 41 {
		t.Errorf("pieces = %v，期望 41", got)
	}
	if got := record["arrival_time"]; got != "2026-12-21 04:09" {
		t.Errorf("arrival_time = %v，期望最终航班 FAR 2026-12-21 04:09", got)
	}
}

// 2026-12-25 用户反馈 014-24865842：整票 20 件 HKG→YYZ，12 件已到（FAR 实际），
// 剩余 8 件改配 AC7310，订舱计划 12-28 04:10 到。应补一条在途批次（8 件、
// 计划到达），整票不算已落地。
func TestACGatewayPartialArrivalAppendsRemaining(t *testing.T) {
	payload := map[string]any{
		"trackingResponse": map[string]any{
			"shipmentDetails": map[string]any{
				"awb": "01424865842",
				"routing": map[string]any{
					"origin":      map[string]any{"station": "HKG"},
					"destination": map[string]any{"station": "YYZ"},
				},
				"awbInfo": map[string]any{
					"packageDetails": map[string]any{"pieces": 20},
				},
			},
			"statusHistory": []any{
				map[string]any{"statusDetail": map[string]any{
					"current": "DEP", "date": "2026-12-22", "time": "11:27",
					"stationCode": "HKG", "flight": "AC008/22DEC26", "pieces": 20}},
				map[string]any{"statusDetail": map[string]any{
					"current": "FAR", "date": "2026-12-23", "time": "01:55",
					"stationCode": "YYZ", "flight": "AC7304/23DEC26", "pieces": 12}},
			},
			"bookingInfo": map[string]any{
				"segments": []any{
					map[string]any{
						"destination": map[string]any{"station": "YVR"},
						"flightInfo": map[string]any{
							"flight": "AC008/22DEC26", "date": "2026-12-22",
							"departure": map[string]any{"time": "11:27"},
							"arrival":   map[string]any{"time": "07:34"},
						},
					},
					map[string]any{
						"destination": map[string]any{"station": "YYZ"},
						"flightInfo": map[string]any{
							"flight": "AC7310/27DEC26", "date": "2026-12-27",
							"departure": map[string]any{"time": "21:30"},
							"arrival":   map[string]any{"time": "04:10"},
						},
					},
				},
			},
		},
	}
	records := acRecordsFromGateway(payload)
	if len(records) != 2 {
		t.Fatalf("应输出 2 批（已到 12 件 + 在途 8 件），实际 %d 条", len(records))
	}
	first, second := records[0], records[1]
	if got := anyvalIntValue(first["pieces"]); got != 12 {
		t.Errorf("第一批件数 = %v，期望 12", got)
	}
	if got := anyvalIntValue(second["pieces"]); got != 8 {
		t.Errorf("第二批件数 = %v，期望 8（整票 20 减已到 12）", got)
	}
	if got := second["flight_no"]; got != "AC008/AC7310" {
		t.Errorf("第二批航班 = %v，期望 AC008/AC7310", got)
	}
	if got := second["arrival_time"]; got != "2026-12-28 04:10" {
		t.Errorf("第二批到达 = %v，期望订舱计划 2026-12-28 04:10", got)
	}
	if got := second["arrival_kind"]; got != "计划" {
		t.Errorf("第二批到达口径 = %v，期望 计划", got)
	}
	if got := second["batch_label"]; got != "2/2" {
		t.Errorf("第二批 batch_label = %v，期望 2/2", got)
	}
	if got := anyvalIntValue(first["total_pieces"]); got != 20 {
		t.Errorf("整票件数 = %v，期望 20", got)
	}
}
