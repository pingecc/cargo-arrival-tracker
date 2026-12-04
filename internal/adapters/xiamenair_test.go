package adapters

import "testing"

// 分批运单：detail 里带多段「配载航班」，应展开成多条批次记录。
func TestBuildXiamenAirRecordsSplitsBatches(t *testing.T) {
	payload := map[string]any{
		"total": 1,
		"data": []any{
			map[string]any{
				"TRABID":        "73190281623",
				"SAIRPORT1":     "XMN",
				"EAIRPORT1":     "YVR",
				"dt":            "2026-12-03 09:04",
				"node":          "到达",
				"nodeENAME":     "Arrival",
				"detail":        "提货电话:配载航班:MF805/r/n航班日期:2026-11-30&nbsp&nbsp&nbsp&nbsp3件53KG<br/>配载航班:MF805/r/n航班日期:2026-12-02&nbsp&nbsp&nbsp&nbsp32件561KG<br/>",
				"SAIRPORTEName": "XMN",
				"EAIRPORTEName": "YVR",
			},
		},
	}
	records := buildXiamenAirRecords(payload, "UTC-8")
	if len(records) != 2 {
		t.Fatalf("应展开成 2 条批次记录，实际 %d：%v", len(records), records)
	}
	first, second := records[0], records[1]
	if first["flight_no"] != "MF805" || second["flight_no"] != "MF805" {
		t.Fatalf("航班号应为 MF805：%v / %v", first["flight_no"], second["flight_no"])
	}
	if got := first["batch_label"]; got != "1/2" {
		t.Fatalf("第一条批次标应为 1/2，实际 %v", got)
	}
	if got := second["batch_label"]; got != "2/2" {
		t.Fatalf("第二条批次标应为 2/2，实际 %v", got)
	}
	if pieces, ok := first["pieces"].(*int); !ok || pieces == nil || *pieces != 3 {
		t.Fatalf("第一批件数应为 3，实际 %v", first["pieces"])
	}
	if pieces, ok := second["pieces"].(*int); !ok || pieces == nil || *pieces != 32 {
		t.Fatalf("第二批件数应为 32，实际 %v", second["pieces"])
	}
	if first["arrival_time"] == "" || first["arrival_kind"] == "" {
		t.Fatalf("到达时间/口径不应为空：%v", first)
	}
}

// 未分批运单：detail 只有单段配载航班，保持一行、无批次标。
func TestBuildXiamenAirRecordsSingleBatch(t *testing.T) {
	payload := map[string]any{
		"total": 1,
		"data": []any{
			map[string]any{
				"TRABID":        "73190281624",
				"SAIRPORT1":     "XMN",
				"EAIRPORT1":     "YVR",
				"dt":            "2026-12-03 09:04",
				"node":          "到达",
				"detail":        "提货电话:配载航班:MF805/r/n航班日期:2026-11-30&nbsp&nbsp&nbsp&nbsp3件53KG<br/>",
				"SAIRPORTEName": "XMN",
				"EAIRPORTEName": "YVR",
			},
		},
	}
	records := buildXiamenAirRecords(payload, "UTC-8")
	if len(records) != 1 {
		t.Fatalf("未分批应保持 1 条记录，实际 %d", len(records))
	}
	if records[0]["batch_label"] != "" {
		t.Fatalf("未分批不应有批次标，实际 %v", records[0]["batch_label"])
	}
	if pieces, ok := records[0]["pieces"].(*int); !ok || pieces == nil || *pieces != 3 {
		t.Fatalf("件数应为 3，实际 %v", records[0]["pieces"])
	}
}
