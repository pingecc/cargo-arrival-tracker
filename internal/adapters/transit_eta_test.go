package adapters

import (
	"os"
	"testing"
	"time"
)

// 在途票：statusHistory 里还没有到达目的站的事件，落地时间应来自
// flightinfo 的 onTime（预计）而不是留空 / 整票失败。
func TestACGatewayInTransitUsesEstimatedArrival(t *testing.T) {
	payload := mustJSON(t, `{
  "trackingResponse": {
    "shipmentDetails": {
      "awb": "01424865153",
      "awbInfo": {"packageDetails": {"pieces": 74}},
      "routing": {
        "origin": {"station": "HKG"},
        "destination": {"station": "YVR"}
      }
    },
    "statusHistory": [
      {"statusDetail": {"current": "DEP", "date": "2026-11-20", "time": "10:44",
                        "stationCode": "HKG", "flight": "AC008", "pieces": 74}}
    ],
    "flightinfo": {"segments": [{
      "flight": "AC008",
      "legs": [{
        "origin": {"station": "HKG", "offTime": {"date": "2026-11-20", "time": "11:01"},
                   "outTime": {"date": "2026-11-20", "time": "10:44"},
                   "schedule": {"date": "2026-11-20", "time": "10:45"}},
        "destination": {"station": "YVR",
                        "onTime": {"date": "2026-11-20", "time": "06:30"},
                        "schedule": {"date": "2026-11-20", "time": "07:15"}}
      }]
    }]},
    "bookingInfo": {"segments": [{
      "flightInfo": {"flight": "AC008", "date": "2026-11-20",
                     "departure": {"time": "11:01"}, "arrival": {"time": "06:30"}},
      "origin": {"station": "HKG"}, "destination": {"station": "YVR"}
    }]}
  }
}`)

	records := acRecordsFromGateway(payload)
	if len(records) != 1 {
		t.Fatalf("在途票应解析出 1 条记录，实际 %d 条", len(records))
	}
	record := records[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-20 06:30" {
		t.Errorf("arrival_time = %q，期望 onTime", got)
	}
	if got := recordString(record, "arrival_kind"); got != "预计" {
		t.Errorf("arrival_kind = %q，期望 预计", got)
	}
	if got := recordString(record, "departure_time"); got != "2026-11-20 11:01" {
		t.Errorf("departure_time = %q，期望 offTime", got)
	}
	if got := recordString(record, "departure_kind"); got != "实际" {
		t.Errorf("departure_kind = %q，期望 实际", got)
	}
	if got := recordString(record, "destination"); got != "YVR" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(record, "status"); got == "" {
		t.Error("status 不应为空")
	}
}

// 连 flightinfo 都没有时，退到 bookingInfo 的订舱计划（计划口径）。
func TestACGatewayInTransitFallsBackToBookingPlan(t *testing.T) {
	payload := mustJSON(t, `{
  "trackingResponse": {
    "shipmentDetails": {
      "routing": {"origin": {"station": "HKG"}, "destination": {"station": "YVR"}}
    },
    "statusHistory": [],
    "flightinfo": {"segments": []},
    "bookingInfo": {"segments": [{
      "flightInfo": {"flight": "AC008", "date": "2026-12-01",
                     "departure": {"time": "10:45"}, "arrival": {"time": "07:15"}},
      "origin": {"station": "HKG"}, "destination": {"station": "YVR"}
    }]}
  }
}`)

	records := acRecordsFromGateway(payload)
	if len(records) != 1 {
		t.Fatalf("订舱阶段应解析出 1 条记录，实际 %d 条", len(records))
	}
	if got := recordString(records[0], "arrival_time"); got != "2026-12-01 07:15" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(records[0], "arrival_kind"); got != "计划" {
		t.Errorf("arrival_kind = %q，期望 计划", got)
	}
	if got := recordString(records[0], "status"); got != "已订舱（待起飞）" {
		t.Errorf("status = %q", got)
	}
}

// 已落地票（真实报文）仍然以 statusHistory 的实际到达为准，不受兜底影响。
func TestACGatewayLandedStillUsesActual(t *testing.T) {
	raw, err := os.ReadFile("testdata/aircanada_gateway_01424865153.json")
	if err != nil {
		t.Fatalf("读样本失败：%v", err)
	}
	payload := mustJSON(t, string(raw))
	records := acRecordsFromGateway(payload)
	if len(records) != 2 {
		t.Fatalf("记录数 = %d", len(records))
	}
	for _, record := range records {
		if got := recordString(record, "arrival_kind"); got != "实际" {
			t.Errorf("已落地票口径 = %q，期望 实际", got)
		}
		if recordString(record, "arrival_time") == "" {
			t.Error("已落地票应有落地时间")
		}
	}
}

// Cargojet：表头带口径时按「实际 > 预计」选列并标注。
func TestCargoJetArrivalKindFromHeader(t *testing.T) {
	page := `
<html><body><table class="report">
  <tr>
    <th>Flight No.</th><th>Origin</th><th>Destination</th>
    <th>Arrival (Estimated)</th><th>Arrival (Actual)</th>
  </tr>
  <tr>
    <td>CJ 612</td><td>YHM</td><td>YYZ</td>
    <td>2026-11-15 18:00</td><td>2026-11-15 18:40</td>
  </tr>
</table></body></html>`
	records, err := parseCargoJetHTML(page, time.Now())
	if err != nil || len(records) != 1 {
		t.Fatalf("解析失败：%v records=%d", err, len(records))
	}
	if got := recordString(records[0], "arrival_time"); got != "2026-11-15 18:40" {
		t.Errorf("arrival_time = %q，期望实际列", got)
	}
	if got := recordString(records[0], "arrival_kind"); got != "实际" {
		t.Errorf("arrival_kind = %q，期望 实际", got)
	}

	// 只有预计列时，落地时间用预计并标注口径。
	estimatedOnly := `
<html><body><table class="report">
  <tr><th>Flight No.</th><th>Origin</th><th>Destination</th><th>Arrival (Estimated)</th></tr>
  <tr><td>CJ 612</td><td>YHM</td><td>YYZ</td><td>2026-11-15 18:00</td></tr>
</table></body></html>`
	records, err = parseCargoJetHTML(estimatedOnly, time.Now())
	if err != nil || len(records) != 1 {
		t.Fatalf("解析失败：%v", err)
	}
	if got := recordString(records[0], "arrival_time"); got != "2026-11-15 18:00" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(records[0], "arrival_kind"); got != "预计" {
		t.Errorf("arrival_kind = %q，期望 预计", got)
	}
}

// 土航在途票（只有 BKD/DEP 行）用最深一段的 ETA 作为预计落地时间。
func TestTurkishInTransitUsesETA(t *testing.T) {
	payload := turkishPayload{
		Rows: [][]string{
			{"BKD", "Booked", "IST", "TK0287", "", "", "-", "14.11.2026 21:00", "14.11.2026 10:00"},
			{"DEP", "Departed", "IST", "TK0287", "", "", "14.11.2026 10:20", "", ""},
		},
	}
	records := turkishBuildRecords(payload)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-14 21:00" {
		t.Errorf("arrival_time = %q，期望 ETA", got)
	}
	if got := recordString(record, "arrival_kind"); got != "预计" {
		t.Errorf("arrival_kind = %q，期望 预计", got)
	}
	if got := recordString(record, "destination"); got != "IST" {
		t.Errorf("destination = %q", got)
	}
}

// 长荣：只给口径、没给钟面值时不要留下「预计到达时间：空」。
func TestEvaClearsKindWhenArrivalTimeMissing(t *testing.T) {
	payload := mustJSON(t, `{
  "AWBNo": "695-12345675", "From": "TPE", "To": "YYZ", "TotalPieces": 10,
  "FlightInfoList": [{
    "FlightNo": "BR 035", "Departure": "TPE", "Arrival": "YYZ",
    "DepartureDate": "2026-11-18", "DepartureTime": "20:30 (Estimated)",
    "ArrivalDate": "2026-11-19", "ArrivalTime": "(Estimated)"
  }]
}`)
	records := buildEvaRecords(payload)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	if got := recordString(records[0], "arrival_time"); got != "" {
		t.Fatalf("arrival_time = %q", got)
	}
	if got := recordString(records[0], "arrival_kind"); got != "" {
		t.Fatalf("无落地时间时口径应为空，实际 %q", got)
	}
	if got := recordString(records[0], "departure_kind"); got != "预计" {
		t.Errorf("departure_kind = %q", got)
	}
}
