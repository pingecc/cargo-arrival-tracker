package adapters

import "testing"

// 086-60419166 实测样本（2026-11-20，HKG→AKL→YVR，34 件 / 734 kg）。
// lines 为两段 Recorded history 合并后的行序列（页面默认 Newest，段内倒序）。
var airNZLinesSeg1 = []string{
	"Track & trace",
	"Enter your air waybill(5 AWB max, use \",\" to separate each AWB number)",
	"086-60419166",
	"HKG – YVR",
	"34 pcs",
	"734 kg",
	"Booking information",
	"HKG-AKL",
	"AKL-YVR",
	"Recorded history",
	"Arrived at Destination",
	"•",
	"34 Pcs 734.00 kg Consignment arrived on flight NZ0080 at AKL",
	"AKL•14 Nov 2026•09:41",
	"Departed",
	"•",
	"34 Pcs 734.00 kg Consignment departed on flight NZ0080",
	"HKG•13 Nov 2026•17:52",
	"Assigned to flight",
	"•",
	"34 Pcs 734.00 kg Consignment manifested on flight NZ0080",
	"HKG•13 Nov 2026•18:13",
	"Accepted",
	"•",
	"34 Pcs 734.00 kg Consignment received from shipper",
	"HKG•13 Nov 2026•04:33",
}

var airNZLinesSeg2 = []string{
	"Collected",
	"•",
	"34 Pcs 734.00 kg Consignment delivered at YVR",
	"YVR•15 Nov 2026•16:48",
	"Ready for collection",
	"•",
	"34 Pcs 734.00 kg Consignment arrival notification sent",
	"YVR•14 Nov 2026•17:58",
	"Arrived at Destination",
	"•",
	"34 Pcs 734.00 kg Consignment arrived on flight NZ0024 at YVR",
	"YVR•14 Nov 2026•12:29",
	"Departed",
	"•",
	"34 Pcs 734.00 kg Consignment departed on flight NZ0024",
	"AKL•14 Nov 2026•20:25",
	"Assigned to flight",
	"•",
	"34 Pcs 734.00 kg Consignment manifested on flight NZ0024",
	"AKL•14 Nov 2026•19:01",
}

var airNZBookings = [][]string{
	{"HKG", "AKL", "NZ0080", "Confirmed", "13 Nov 2026•17:50", "14 Nov 2026•09:45", "34", "734.00 kg"},
	{"AKL", "YVR", "NZ0024", "Confirmed", "14 Nov 2026•20:30", "14 Nov 2026•13:30", "34", "734.00 kg"},
}

func TestAirNZParseDeliveredShipment(t *testing.T) {
	events := airNZParseEvents(airNZLinesSeg1)
	events = append(events, airNZParseEvents(airNZLinesSeg2)...)
	if len(events) != 9 {
		t.Fatalf("事件数 = %d，期望 9", len(events))
	}
	records := airNZBuildRecords(airNZBookings, events, airNZLinesSeg1)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":    "NZ0080/NZ0024",
		"origin":       "HKG",
		"destination":  "YVR",
		"arrival_time": "2026-11-14 12:29",
		"arrival_kind": "实际",
		"status":       "已提货",
	}
	for key, want := range checks {
		if got, _ := record[key].(string); got != want {
			t.Errorf("%s = %v，期望 %s", key, record[key], want)
		}
	}
	if pieces, ok := record["pieces"].(*int); !ok || pieces == nil || *pieces != 34 {
		t.Errorf("pieces = %v，期望 34", record["pieces"])
	}
	if dep, _ := record["departure_time"].(string); dep != "2026-11-13 17:52" {
		t.Errorf("departure_time = %v，期望 2026-11-13 17:52（最早 Departed）", record["departure_time"])
	}
}

func TestAirNZParseSingleLegOnly(t *testing.T) {
	// 只有第一段可见时（没点到 AKL-YVR），落地仍是 AKL，
	// 且 booking 表末段计划到达作为兜底不会覆盖实际到达。
	events := airNZParseEvents(airNZLinesSeg1)
	records := airNZBuildRecords(airNZBookings, events, airNZLinesSeg1)
	record := records[0]
	if got, _ := record["arrival_time"].(string); got != "2026-11-14 09:41" {
		t.Errorf("arrival_time = %v，期望 2026-11-14 09:41", record["arrival_time"])
	}
	if got, _ := record["destination"].(string); got != "AKL" {
		t.Errorf("destination = %v，期望 AKL", record["destination"])
	}
}

func TestAirNZNoEventsNoBookings(t *testing.T) {
	if records := airNZBuildRecords(nil, nil, nil); len(records) != 0 {
		t.Fatalf("空输入应返回 0 条记录，实际 %d", len(records))
	}
}

func TestAirNZPlanOnlyFallback(t *testing.T) {
	// 没有任何事件（例如新单刚订舱），用 booking 末段计划到达兜底。
	records := airNZBuildRecords(airNZBookings, nil, airNZLinesSeg1)
	if len(records) == 0 {
		t.Fatalf("应有计划记录")
	}
	record := records[0]
	if got, _ := record["arrival_kind"].(string); got != "计划" {
		t.Errorf("arrival_kind = %v，期望 计划", record["arrival_kind"])
	}
}

// 2026-12-07 用户反馈：086 还没到最终港就显示了落地时间——
// 中转站 AKL 的 Received（RCF）被当成了落地。中转的 Received 不算落地，
// 只认最终目的站（YVR）；在途时退回 booking 末段计划到达。
func TestAirNZTransitReceivedIsNotArrival(t *testing.T) {
	lines := []string{
		"Track & trace",
		"HKG – YVR",
		"Booking information",
		"HKG-AKL",
		"AKL-YVR",
		"Recorded history",
		"Received",
		"•",
		"34 Pcs 734.00 kg Consignment received on flight NZ0080 at AKL",
		"AKL•14 Nov 2026•09:41",
		"Departed",
		"•",
		"34 Pcs 734.00 kg Consignment departed on flight NZ0080",
		"HKG•13 Nov 2026•17:52",
	}
	events := airNZParseEvents(lines)
	records := airNZBuildRecords(airNZBookings, events, lines)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got, _ := record["arrival_time"].(string); got == "2026-11-14 09:41" {
		t.Errorf("arrival_time = %v，中转 AKL 的 Received 不能当成落地时间", got)
	}
	if got, _ := record["arrival_time"].(string); got != "2026-11-14 13:30" {
		t.Errorf("arrival_time = %v，期望 booking 末段计划 2026-11-14 13:30", got)
	}
	if got, _ := record["arrival_kind"].(string); got != "计划" {
		t.Errorf("arrival_kind = %v，期望 计划", got)
	}
	if got, _ := record["destination"].(string); got != "YVR" {
		t.Errorf("destination = %v，期望 YVR", got)
	}
}

