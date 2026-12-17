package adapters

import (
	"strings"
	"testing"
	"time"
)

// SHIPMENT 中华航空真实响应结构（iCargo Neo）。
const icargoShipmentJSON = `{
  "awb_number": "29712345675",
  "pieces": 14,
  "origin_airport_code": "TPE",
  "destination_airport_code": "LAX",
  "milestones": [
    {"milestone": "ACCEPTED", "status": "done"},
    {"milestone": "DEPARTED", "status": "done"},
    {"milestone": "ARRIVED", "status": "done"},
    {"milestone": "DELIVERED", "status": "to do"}
  ],
  "departure_time": "2026-11-11T14:38:00+08:00",
  "departure_time_postfix": "A",
  "arrival_time": "2026-11-11T20:22:00-08:00",
  "arrival_time_postfix": "A"
}`

const icargoSplitsJSON = `[
  {
    "split_number": 1,
    "pieces": 41,
    "milestone_status": "ARR",
    "split_details": [
      {"item_id": 1, "origin_airport_code": "TPE", "milestone_status": "DEP",
       "milestone_time": "2026-11-11T14:38:00+08:00", "milestone_time_postfix": "A",
       "pieces": 41, "carrier_code": "CI", "flight_number": "0062",
       "actual_flight_data": {"carrier_code": "CI", "flight_number": "0062",
                              "milestone_time": "2026-11-11T14:38:00+08:00"},
       "sub_splits": []},
      {"item_id": 2, "origin_airport_code": "LAX", "milestone_status": "ARR",
       "milestone_time": "2026-11-11T20:22:00-08:00", "milestone_time_postfix": "A",
       "pieces": 41, "carrier_code": "CI", "flight_number": "0062",
       "actual_flight_data": {"carrier_code": "CI", "flight_number": "0062",
                              "milestone_time": "2026-11-11T20:22:00-08:00"},
       "sub_splits": []}
    ]
  },
  {
    "split_number": 2,
    "pieces": 6,
    "milestone_status": "DEP",
    "split_details": [
      {"item_id": 3, "origin_airport_code": "TPE", "milestone_status": "DEP",
       "milestone_time": "2026-11-13T10:28:00+08:00", "milestone_time_postfix": "A",
       "pieces": 6, "carrier_code": "CI", "flight_number": "0062",
       "actual_flight_data": {"carrier_code": "CI", "flight_number": "0062",
                              "milestone_time": "2026-11-13T10:28:00+08:00"},
       "sub_splits": []}
    ]
  }
]`

func TestICargoSingleShipmentRecord(t *testing.T) {
	shipment := mustJSON(t, icargoShipmentJSON)
	records := buildICargoRecords(shipment, nil, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"origin":         "TPE",
		"destination":    "LAX",
		"departure_time": "2026-11-11 14:38",
		"arrival_time":   "2026-11-11 20:22",
		"arrival_kind":   "实际",
		"status":         "已落地",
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

func TestICargoSplitShipmentRecords(t *testing.T) {
	shipment := mustJSON(t, icargoShipmentJSON)
	// 该夹具的整票件数沿用单票场景的 14，这里按真实分批改为两批合计 47
	shipment["pieces"] = 47
	splits := mustAnyJSON(t, icargoSplitsJSON).([]any)
	records := buildICargoRecords(shipment, splits, time.Now())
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
	if got := recordString(first, "flight_no"); got != "CI0062" {
		t.Errorf("first flight_no = %q", got)
	}
	if got := recordString(first, "departure_time"); got != "2026-11-11 14:38" {
		t.Errorf("first departure_time = %q", got)
	}
	if got := recordString(first, "arrival_time"); got != "2026-11-11 20:22" {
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
	// 第二批只有起飞、还没落地 → 回退到整票的落地时间
	if got := recordString(second, "departure_time"); got != "2026-11-13 10:28" {
		t.Errorf("second departure_time = %q", got)
	}
	if got := recordString(second, "arrival_time"); got != "2026-11-11 20:22" {
		t.Errorf("second arrival_time = %q", got)
	}
}

func TestICargoStatusByMilestone(t *testing.T) {
	cases := []struct {
		milestones string
		want       string
	}{
		{`[{"milestone": "DELIVERED", "status": "done"}]`, "已交付"},
		{`[{"milestone": "ARRIVED", "status": "done"}]`, "已落地"},
		{`[{"milestone": "DEPARTED", "status": "done"}]`, "运输中"},
		{`[{"milestone": "ACCEPTED", "status": "done"}]`, "已收货"},
		{`[{"milestone": "ACCEPTED", "status": "to do"}]`, "待运输"},
		{`[]`, ""},
	}
	for _, item := range cases {
		payload := mustAnyJSON(t, item.milestones)
		if got := icargoShipmentStatus(payload); got != item.want {
			t.Errorf("status(%s) = %q, want %q", item.milestones, got, item.want)
		}
	}
}

func TestICargoPostfixKind(t *testing.T) {
	cases := map[string]string{"A": "实际", "E": "预计", "S": "计划", "X": "", "": ""}
	for postfix, want := range cases {
		if got := icargoPostfixKind[postfix]; got != want {
			t.Errorf("postfix %q = %q, want %q", postfix, got, want)
		}
	}
}

// 297-67856165 真实场景：整票 52 件只有一个 split，但 split 内部的航段树
// 在 TPE 分叉成 28 件与 24 件两批（各一班 CI-0032 飞往 YVR）。应拆成两批：
// 第一批 28 件落地取目的站 Partially Arrived 的 17-12 19:00（预计），
// 第二批 24 件落地取自身 Arrived 的 17-12 23:35（预计）。
// 另外整票里程碑 ARRIVED 是 in progress（部分到达），状态必须是运输中而非已落地。
func TestICargoPartialSplitInsideOneSplit(t *testing.T) {
	shipment := mustJSON(t, `{
	  "awb_number": "29767856165",
	  "pieces": 52,
	  "origin_airport_code": "CAN",
	  "destination_airport_code": "YVR",
	  "milestones": [
	    {"milestone": "ACCEPTED", "status": "done"},
	    {"milestone": "DEPARTED", "status": "done"},
	    {"milestone": "ARRIVED", "status": "in progress"},
	    {"milestone": "DELIVERED", "status": "to do"}
	  ],
	  "departure_time": "16-12-2026 08:16:00",
	  "departure_time_postfix": "A",
	  "arrival_time": null,
	  "arrival_time_postfix": null
	}`)
	splits := mustAnyJSON(t, `[
	  {
	    "split_number": 1,
	    "pieces": 52,
	    "milestone_status": "In Progress",
	    "split_details": [
	      {"item_id": "149995630", "origin_airport_code": "CAN", "milestone_status": "Departed",
	       "milestone_time": "16-12-2026 08:16:00", "milestone_time_postfix": "A",
	       "pieces": 52, "carrier_code": "CI", "flight_number": "5894",
	       "actual_flight_data": null, "sub_splits": []},
	      {"item_id": "149995644", "origin_airport_code": "TPE", "milestone_status": "Partially Departed",
	       "milestone_time": "16-12-2026 23:43:01", "milestone_time_postfix": "A",
	       "pieces": 52, "carrier_code": null, "flight_number": null,
	       "actual_flight_data": null,
	       "sub_splits": [
	         {"item_id": "149995644_149995645", "origin_airport_code": "TPE", "milestone_status": "Departed",
	          "milestone_time": "16-12-2026 23:43:01", "milestone_time_postfix": "A",
	          "pieces": 28, "carrier_code": "CI", "flight_number": "0032",
	          "actual_flight_data": null, "sub_splits": []},
	         {"item_id": "149995644_149995646", "origin_airport_code": "TPE", "milestone_status": "Arrived",
	          "milestone_time": "17-12-2026 23:35:00", "milestone_time_postfix": "E",
	          "pieces": 24, "carrier_code": "CI", "flight_number": "0032",
	          "actual_flight_data": null, "sub_splits": []}
	       ]},
	      {"item_id": "149995638", "origin_airport_code": "YVR", "milestone_status": "Partially Arrived",
	       "milestone_time": "17-12-2026 19:00:00", "milestone_time_postfix": "E",
	       "pieces": 28, "carrier_code": null, "flight_number": null,
	       "actual_flight_data": null, "sub_splits": []}
	    ]
	  }
	]`).([]any)

	records := buildICargoRecords(shipment, splits, time.Now())
	if len(records) != 2 {
		t.Fatalf("分叉应拆成 2 批，实际 %d：%v", len(records), records)
	}

	first, second := records[0], records[1]
	if got := recordString(first, "batch_label"); got != "1/2" {
		t.Errorf("first batch_label = %q", got)
	}
	if got := recordInt(first, "pieces"); got != 28 {
		t.Errorf("first pieces = %d，期望 28", got)
	}
	if got := recordString(first, "flight_no"); got != "CI5894/CI0032" {
		t.Errorf("first flight_no = %q", got)
	}
	if got := recordString(first, "departure_time"); got != "2026-12-16 08:16" {
		t.Errorf("first departure_time = %q", got)
	}
	if got := recordString(first, "arrival_time"); got != "2026-12-17 19:00" {
		t.Errorf("first 落地应取 28 件目的站节点的 19:00，实际 %q", got)
	}
	if got := recordString(first, "arrival_kind"); got != "预计" {
		t.Errorf("first arrival_kind = %q", got)
	}

	if got := recordString(second, "batch_label"); got != "2/2" {
		t.Errorf("second batch_label = %q", got)
	}
	if got := recordInt(second, "pieces"); got != 24 {
		t.Errorf("second pieces = %d，期望 24", got)
	}
	if got := recordString(second, "arrival_time"); got != "2026-12-17 23:35" {
		t.Errorf("second 落地应取 24 件自身 Arrived 的 23:35，实际 %q", got)
	}
	if got := recordString(second, "arrival_kind"); got != "预计" {
		t.Errorf("second arrival_kind = %q", got)
	}

	// in progress 的 ARRIVED 不算已落地：整票状态退回 DEPARTED → 运输中。
	if got := recordString(first, "status"); got != "运输中" {
		t.Errorf("status = %q，期望运输中（ARRIVED 还是 in progress）", got)
	}
	if got := recordString(second, "status"); got != "运输中" {
		t.Errorf("second status = %q，期望运输中", got)
	}
}

func TestICargoChinaAirlinesDefaults(t *testing.T) {
	adapter := NewChinaAirlinesAdapter()
	if adapter.gateway != ICargoGateway || adapter.label != "华航" || adapter.sendBearer {
		t.Fatalf("华航默认参数不对：%+v", adapter)
	}
	if NewICargoAdapter().label != "iCargo" {
		t.Fatal("iCargo 默认显示名不对")
	}
}

// ANA 真实返回：日期为 DD-MM-YYYY，拆分明细带航班号。
const anaShipmentJSON = `{
  "awb_number": "20533910413",
  "pieces": 28,
  "origin_airport_code": "CAN",
  "destination_airport_code": "YVR",
  "milestones": [
    {"milestone": "ACCEPTED", "status": "done"},
    {"milestone": "DEPARTED", "status": "done"},
    {"milestone": "ARRIVED", "status": "done"},
    {"milestone": "DELIVERED", "status": "to do"}
  ],
  "departure_time": "13-11-2026 15:06:00",
  "departure_time_postfix": "A",
  "arrival_time": "14-11-2026 10:47:00",
  "arrival_time_postfix": "A"
}`

const anaSplitsJSON = `[
  {
    "split_number": 1,
    "pieces": 28,
    "milestone_status": "In Progress",
    "split_details": [
      {"item_id": "1", "origin_airport_code": "CAN", "milestone_status": "Departed",
       "milestone_time": "13-11-2026 15:06:00", "milestone_time_postfix": "A",
       "pieces": 28, "carrier_code": "NH", "flight_number": "0924",
       "actual_flight_data": null,
       "sub_splits": [
         {"item_id": "2", "origin_airport_code": "HND", "milestone_status": "Arrived",
          "milestone_time": "14-11-2026 10:47:00", "milestone_time_postfix": "A",
          "pieces": 28, "carrier_code": "NH", "flight_number": "0116",
          "actual_flight_data": null, "sub_splits": []}
       ]}
    ]
  }
]`

func TestICargoANARealShape(t *testing.T) {
	shipment := mustJSON(t, anaShipmentJSON)
	splits := mustAnyJSON(t, anaSplitsJSON).([]any)
	records := buildICargoRecords(shipment, splits, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"origin":         "CAN",
		"destination":    "YVR",
		"arrival_kind":   "实际",
		"status":         "已落地",
		"flight_no":      "NH0924/NH0116",
		"departure_time": "2026-11-13 15:06",
		"arrival_time":   "2026-11-14 10:47",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 28 {
		t.Errorf("pieces = %d", got)
	}
}

// ANA 205-34748781 真实场景：改签不是分批。旧直飞航程（NH8490 直达，已作废）
// 与新中转航程（NH8490/NH8059/NH0116 经 NRT-HND）各带全量 54 件，两条合计
// 超过整票总量——应合并回一条，保留有效航程（航段更多的那条）。
func TestICargoRebookedRoutingIsNotSplit(t *testing.T) {
	shipment := mustJSON(t, `{
	  "awb_number": "20534748781",
	  "pieces": 54,
	  "origin_airport_code": "CAN",
	  "destination_airport_code": "YVR",
	  "milestones": [
	    {"milestone": "ACCEPTED", "status": "done"},
	    {"milestone": "DEPARTED", "status": "done"}
	  ]
	}`)
	splits := mustAnyJSON(t, `[
	  {
	    "split_number": 1,
	    "pieces": 54,
	    "milestone_status": "In Progress",
	    "split_details": [
	      {"item_id": "1", "origin_airport_code": "CAN", "milestone_status": "DEP",
	       "milestone_time": "16-12-2026 02:45:00", "milestone_time_postfix": "S",
	       "pieces": 54, "carrier_code": "NH", "flight_number": "8490",
	       "actual_flight_data": null, "sub_splits": []}
	    ]
	  },
	  {
	    "split_number": 2,
	    "pieces": 54,
	    "milestone_status": "In Progress",
	    "split_details": [
	      {"item_id": "1", "origin_airport_code": "CAN", "milestone_status": "DEP",
	       "milestone_time": "16-12-2026 02:45:00", "milestone_time_postfix": "S",
	       "pieces": 54, "carrier_code": "NH", "flight_number": "8490",
	       "actual_flight_data": null,
	       "sub_splits": [
	         {"item_id": "2", "origin_airport_code": "NRT", "milestone_status": "ARR",
	          "milestone_time": "16-12-2026 16:00:00", "milestone_time_postfix": "S",
	          "pieces": 54, "carrier_code": "NH", "flight_number": "8059",
	          "actual_flight_data": null,
	          "sub_splits": [
	            {"item_id": "3", "origin_airport_code": "HND", "milestone_status": "ARR",
	             "milestone_time": "16-12-2026 21:50:00", "milestone_time_postfix": "S",
	             "pieces": 54, "carrier_code": "NH", "flight_number": "0116",
	             "actual_flight_data": null, "sub_splits": []}
	          ]}
	       ]}
	    ]
	  }
	]`).([]any)

	records := buildICargoRecords(shipment, splits, time.Now())
	if len(records) != 1 {
		t.Fatalf("改签不应拆成分批，记录数 = %d：%v", len(records), records)
	}
	record := records[0]
	if got := recordString(record, "flight_no"); got != "NH8490/NH8059/NH0116" {
		t.Errorf("应保留有效航程（3 段中转），flight_no = %q", got)
	}
	if got := recordString(record, "batch_label"); got != "" {
		t.Errorf("合并后不应再带批次号，batch_label = %q", got)
	}
	if got := recordInt(record, "pieces"); got != 54 {
		t.Errorf("pieces = %d, want 54", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-12-16 21:50" {
		t.Errorf("落地时间应取末段，arrival_time = %q", got)
	}
}

func TestICargoNoTimeKeepsKindEmpty(t *testing.T) {
	shipment := mustJSON(t, `{"origin_airport_code": "TPE", "destination_airport_code": "LAX",
		"arrival_time_postfix": "S", "milestones": []}`)
	records := buildICargoRecords(shipment, nil, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	if got := recordString(records[0], "arrival_kind"); got != "" {
		t.Fatalf("没有时间时不应标类型，实际 %q", got)
	}
}

func TestICargoFlattenNestedSplits(t *testing.T) {
	legs := flattenSplitDetails(mustAnyJSON(t, `[
	  {"milestone_status": "DEP", "item_id": 1,
	   "sub_splits": [{"milestone_status": "ARR", "item_id": 2,
	                   "sub_splits": [{"milestone_status": "ARR", "item_id": 3}]}]}
	]`))
	if len(legs) != 3 {
		t.Fatalf("展平后段数 = %d", len(legs))
	}
	if !strings.EqualFold(recordString(legs[2], "milestone_status"), "ARR") {
		t.Fatal("最内层航段丢失")
	}
}

// 两个 GraphQL 查询并发返回，完成顺序不固定；结果归位必须按 operation 而不是到达顺序。
func TestPairICargoResultsHandlesEitherOrder(t *testing.T) {
	shipments := icargoQueryResult{
		operation: icargoShipmentsOperation,
		data:      map[string]any{"GetShipmentsByAwbs": []any{map[string]any{"awb_number": "20533911544"}}},
	}
	splits := icargoQueryResult{
		operation: icargoSplitsOperation,
		data:      map[string]any{"GetShipmentSplitsByAwb": []any{map[string]any{"pieces": 81}}},
	}

	for name, pair := range map[string][2]icargoQueryResult{
		"shipments first": {shipments, splits},
		"splits first":    {splits, shipments},
	} {
		first, second := pairICargoResults(pair[0], pair[1])
		if first.operation != icargoShipmentsOperation || second.operation != icargoSplitsOperation {
			t.Fatalf("%s: 归位错误 %q/%q", name, first.operation, second.operation)
		}
		if list, ok := first.data["GetShipmentsByAwbs"].([]any); !ok || len(list) != 1 {
			t.Fatalf("%s: shipments 数据丢失", name)
		}
		if list, ok := second.data["GetShipmentSplitsByAwb"].([]any); !ok || len(list) != 1 {
			t.Fatalf("%s: splits 数据丢失", name)
		}
	}
}
