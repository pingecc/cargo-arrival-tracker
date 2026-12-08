package adapters

import (
	"encoding/json"
	"testing"
)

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
	// DOM 默认只展开第一段（HKG-AKL）时，AKL 只是中转站，不能当成落地：
	// 退回订舱末段（YVR）的计划到达，口径「计划」。
	// （2026-12-08 用户反馈：086 显示第一段的落地时间，要显示第二段的。）
	events := airNZParseEvents(airNZLinesSeg1)
	records := airNZBuildRecords(airNZBookings, events, airNZLinesSeg1)
	record := records[0]
	if got, _ := record["arrival_time"].(string); got != "2026-11-14 13:30" {
		t.Errorf("arrival_time = %v，期望订舱末段计划 2026-11-14 13:30", record["arrival_time"])
	}
	if got, _ := record["arrival_kind"].(string); got != "计划" {
		t.Errorf("arrival_kind = %v，期望 计划", record["arrival_kind"])
	}
	if got, _ := record["destination"].(string); got != "YVR" {
		t.Errorf("destination = %v，期望 YVR（最终目的港）", record["destination"])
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

// 2026-12-08 用户反馈：086-60431943 / 086-60431954 显示的是第一段（HKG→AKL）的
// 落地时间。第二段（AKL→YVR）的落地在**当地时钟**上比中转站到达更早（西飞跨时区），
// 所以「取最晚时间」会挑错段。落地必须按最终目的港认，不能按字符串最大时间挑。
func TestAirNZArrivalLockedToFinalDestination(t *testing.T) {
	lines := []string{
		"Track & trace",
		"HKG – YVR",
		"Booking information",
		"From\tTo\tFlight\tStatus\tScheduled Departure\tScheduled Arrival\tPieces\tWeight (Kg)",
		"Recorded history",
		// 第一段：AKL 当地 18:20 到达（数字上比 YVR 的 10:05 大）
		"Arrived at Destination",
		"•",
		"37 Pcs 780.00 kg Consignment arrived on flight NZ0080 at AKL",
		"AKL•06 Dec 2026•18:20",
		"Departed",
		"•",
		"37 Pcs 780.00 kg Consignment departed on flight NZ0080",
		"HKG•05 Dec 2026•17:58",
		// 第二段：YVR 当地 10:05 到达（真正的落地）
		"Arrived at Destination",
		"•",
		"37 Pcs 780.00 kg Consignment arrived on flight NZ0024 at YVR",
		"YVR•07 Dec 2026•10:05",
		"Departed",
		"•",
		"37 Pcs 780.00 kg Consignment departed on flight NZ0024",
		"AKL•06 Dec 2026•22:14",
	}
	records := airNZBuildRecords(nil, airNZParseEvents(lines), lines)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got, _ := record["destination"].(string); got != "YVR" {
		t.Errorf("destination = %v，期望 YVR（汇总行 HKG – YVR）", record["destination"])
	}
	if got, _ := record["arrival_time"].(string); got != "2026-12-07 10:05" {
		t.Errorf("arrival_time = %v，期望第二段 YVR 的 2026-12-07 10:05（不能取 AKL 的 18:20）", got)
	}
	if got, _ := record["arrival_kind"].(string); got != "实际" {
		t.Errorf("arrival_kind = %v，期望 实际", got)
	}
	if got, _ := record["status"].(string); got != "已落地" {
		t.Errorf("status = %v，期望 已落地", got)
	}
}

// 086-60431943 实测 cargoMultiTrack 响应（2026-12-08，HKG→AKL→YVR，37 件 / 780 kg）。
// 页面 DOM 的 Recorded history 默认只展开第一段，这一段 JSON 里两段都在。
const airNZAPI943 = `{
  "isOK": true,
  "data": {
    "trackingResult": {
      "awbResults": [
        {
          "awb": "086-60431943",
          "shipmentSummary": {"awb": "086-60431943", "origin": "HKG", "destination": "YVR", "pieces": 37, "weight": 780},
          "segments": [
            {
              "segmentOrigin": "HKG", "segmentDestination": "AKL",
              "segmentDepartureDateTime": "2026-12-05T17:50:00+08:00",
              "segmentArrivalDateTime": "2026-12-06T09:45:00+13:00",
              "flightNumber": "NZ0080", "status": "Confirmed", "noOfPieces": 37, "weight": 780,
              "events": [
                {"eventType": "RCS", "airportCode": "HKG", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-03T22:59:00+08:00", "flightNo": "NZ0080", "message": "37 Pcs 780.00 kg Consignment received from shipper~HKG~03 Dec 2026~22:59~RCS~"},
                {"eventType": "DEP", "airportCode": "HKG", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-05T17:58:55+08:00", "flightNo": "NZ0080", "message": "37 Pcs 780.00 kg Consignment departed on flight NZ0080~HKG~05 Dec 2026~17:58~DEP~"},
                {"eventType": "MAN", "airportCode": "HKG", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-05T18:23:00+08:00", "flightNo": "NZ0080", "message": "37 Pcs 780.00 kg Consignment manifested on flight NZ0080~HKG~05 Dec 2026~18:23~MAN~"},
                {"eventType": "ARR", "airportCode": "AKL", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-06T09:34:00+13:00", "flightNo": "NZ0080", "message": "37 Pcs 780.00 kg Consignment arrived on flight NZ0080 at AKL~AKL~06 Dec 2026~09:34~ARR~"}
              ]
            },
            {
              "segmentOrigin": "AKL", "segmentDestination": "YVR",
              "segmentDepartureDateTime": "2026-12-07T20:30:00+13:00",
              "segmentArrivalDateTime": "2026-12-07T14:30:00-08:00",
              "flightNumber": "NZ0024", "status": "Confirmed", "noOfPieces": 37, "weight": 780,
              "events": [
                {"eventType": "RCT", "airportCode": "AKL", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-06T13:46:37+13:00", "flightNo": "NZ0024", "message": "37 Pcs 780.00 kg Consignment received from carrier~AKL~06 Dec 2026~13:46~RCT~"},
                {"eventType": "MAN", "airportCode": "AKL", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-07T18:45:15+13:00", "flightNo": "NZ0024", "message": "37 Pcs 780.00 kg Consignment manifested on flight NZ0024~AKL~07 Dec 2026~18:45~MAN~"},
                {"eventType": "DEP", "airportCode": "AKL", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-07T22:14:00+13:00", "flightNo": "NZ0024", "message": "37 Pcs 780.00 kg Consignment departed on flight NZ0024~AKL~07 Dec 2026~22:14~DEP~"},
                {"eventType": "ARR", "airportCode": "YVR", "noOfPieces": 37, "weight": 780, "applicableDateTime": "2026-12-07T13:57:00-08:00", "flightNo": "NZ0024", "message": "37 Pcs 780.00 kg Consignment arrived on flight NZ0024 at YVR~YVR~07 Dec 2026~13:57~ARR~"}
              ]
            }
          ]
        }
      ],
      "notFoundAWBs": []
    }
  }
}`

func airNZAPI943Payload(t *testing.T) airNZAPIPayload {
	t.Helper()
	var payload airNZAPIPayload
	if err := json.Unmarshal([]byte(airNZAPI943), &payload); err != nil {
		t.Fatalf("样例接口响应解析失败：%v", err)
	}
	return payload
}

func TestAirNZAPIRecordsUseFinalSegment(t *testing.T) {
	records, notFound := airNZBuildRecordsFromAPI(airNZAPI943Payload(t), "086-60431943")
	if notFound {
		t.Fatalf("不该判成无单")
	}
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":      "NZ0080/NZ0024",
		"origin":         "HKG",
		"destination":    "YVR",
		"departure_time": "2026-12-05 17:58",
		"arrival_time":   "2026-12-07 13:57",
		"arrival_kind":   "实际",
		"status":         "已落地",
	}
	for key, want := range checks {
		if got, _ := record[key].(string); got != want {
			t.Errorf("%s = %v，期望 %s", key, record[key], want)
		}
	}
	if pieces, ok := record["pieces"].(*int); !ok || pieces == nil || *pieces != 37 {
		t.Errorf("pieces = %v，期望 37", record["pieces"])
	}
	milestones, ok := record["milestones"].([]map[string]any)
	if !ok || len(milestones) != 8 {
		t.Fatalf("里程碑 = %v，期望 8 条", record["milestones"])
	}
	first, last := milestones[0], milestones[len(milestones)-1]
	if first["time"] != "2026-12-03 22:59" || first["station"] != "HKG" || first["event"] != "已收货" {
		t.Errorf("第一条里程碑不对：%v", first)
	}
	if last["time"] != "2026-12-07 13:57" || last["station"] != "YVR" || last["event"] != "已落地" {
		t.Errorf("最后一条里程碑不对：%v", last)
	}
	if desc, _ := last["desc"].(string); desc != "Consignment arrived on flight NZ0024 at YVR" {
		t.Errorf("里程碑描述 = %q", desc)
	}
}

// 在途（第二段还没有 ARR）：落地退回最后一段的计划到达，口径「计划」。
func TestAirNZAPIInTransitFallsBackToSchedule(t *testing.T) {
	payload := airNZAPI943Payload(t)
	events := payload.Data.TrackingResult.AWBResults[0].Segments[1].Events
	payload.Data.TrackingResult.AWBResults[0].Segments[1].Events = events[:len(events)-1]

	records, notFound := airNZBuildRecordsFromAPI(payload, "086-60431943")
	if notFound || len(records) != 1 {
		t.Fatalf("记录数 = %d（notFound=%v），期望 1", len(records), notFound)
	}
	record := records[0]
	if got, _ := record["arrival_time"].(string); got != "2026-12-07 14:30" {
		t.Errorf("arrival_time = %v，期望第二段计划 2026-12-07 14:30", got)
	}
	if got, _ := record["arrival_kind"].(string); got != "计划" {
		t.Errorf("arrival_kind = %v，期望 计划", got)
	}
	if got, _ := record["status"].(string); got != "已起飞" {
		t.Errorf("status = %v，期望 已起飞（最后事件是 AKL 22:14 起飞）", got)
	}
}

// 分批：同一票分两趟飞到最终目的港，落地取最晚的那一票（整票到齐才算落地）。
func TestAirNZAPISplitBatchesTakeLatestArrival(t *testing.T) {
	const sample = `{
      "isOK": true,
      "data": {"trackingResult": {"awbResults": [{
        "awb": "086-60431943",
        "shipmentSummary": {"awb": "086-60431943", "origin": "HKG", "destination": "YVR", "pieces": 37},
        "segments": [
          {
            "segmentOrigin": "AKL", "segmentDestination": "YVR",
            "segmentDepartureDateTime": "2026-12-07T20:30:00+13:00",
            "segmentArrivalDateTime": "2026-12-07T14:30:00-08:00",
            "flightNumber": "NZ0024", "noOfPieces": 20,
            "events": [
              {"eventType": "ARR", "airportCode": "YVR", "noOfPieces": 20, "applicableDateTime": "2026-12-07T13:57:00-08:00", "flightNo": "NZ0024", "message": "20 Pcs 420.00 kg Consignment arrived on flight NZ0024 at YVR~YVR~07 Dec 2026~13:57~ARR~"}
            ]
          },
          {
            "segmentOrigin": "AKL", "segmentDestination": "YVR",
            "segmentDepartureDateTime": "2026-12-09T20:30:00+13:00",
            "segmentArrivalDateTime": "2026-12-09T14:30:00-08:00",
            "flightNumber": "NZ0026", "noOfPieces": 17,
            "events": [
              {"eventType": "ARR", "airportCode": "YVR", "noOfPieces": 17, "applicableDateTime": "2026-12-09T15:20:00-08:00", "flightNo": "NZ0026", "message": "17 Pcs 360.00 kg Consignment arrived on flight NZ0026 at YVR~YVR~09 Dec 2026~15:20~ARR~"}
            ]
          }
        ]
      }]}}
    }`
	var payload airNZAPIPayload
	if err := json.Unmarshal([]byte(sample), &payload); err != nil {
		t.Fatalf("样例解析失败：%v", err)
	}
	records, _ := airNZBuildRecordsFromAPI(payload, "086-60431943")
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got, _ := record["arrival_time"].(string); got != "2026-12-09 15:20" {
		t.Errorf("arrival_time = %v，期望最后一批 2026-12-09 15:20", got)
	}
	if got, _ := record["arrival_kind"].(string); got != "实际" {
		t.Errorf("arrival_kind = %v，期望 实际", got)
	}
	if got, _ := record["flight_no"].(string); got != "NZ0024/NZ0026" {
		t.Errorf("flight_no = %v，期望两批航班都保留", got)
	}
}

func TestAirNZAPINotFound(t *testing.T) {
	var empty airNZAPIPayload
	if _, notFound := airNZBuildRecordsFromAPI(empty, "086-60431943"); !notFound {
		t.Errorf("awbResults 为空应判成无单")
	}
	var listed airNZAPIPayload
	if err := json.Unmarshal([]byte(`{"isOK":true,"data":{"trackingResult":{"awbResults":[{"awb":"086-11111111","segments":[]}],"notFoundAWBs":["086-60431943"]}}}`), &listed); err != nil {
		t.Fatalf("样例解析失败：%v", err)
	}
	if _, notFound := airNZBuildRecordsFromAPI(listed, "086-60431943"); !notFound {
		t.Errorf("notFoundAWBs 列出该单时应判成无单")
	}
	// 响应里有别的单（页面可能还停在上一次查询上）：不判无单，交给 DOM 兜底。
	var other airNZAPIPayload
	if err := json.Unmarshal([]byte(`{"isOK":true,"data":{"trackingResult":{"awbResults":[{"awb":"086-11111111","segments":[]}],"notFoundAWBs":[]}}}`), &other); err != nil {
		t.Fatalf("样例解析失败：%v", err)
	}
	if records, notFound := airNZBuildRecordsFromAPI(other, "086-60431943"); len(records) != 0 || notFound {
		t.Errorf("别的单不该判成无单：records=%v notFound=%v", len(records), notFound)
	}
}

func TestAirNZAPILocalTime(t *testing.T) {
	local, instant := airNZAPILocalTime("2026-12-07T13:57:00-08:00")
	if local != "2026-12-07 13:57" {
		t.Errorf("当地时间 = %q，期望 2026-12-07 13:57", local)
	}
	if instant.IsZero() || instant.UTC().Format("2006-01-02 15:04") != "2026-12-07 21:57" {
		t.Errorf("绝对时刻 = %v，期望 2026-12-07 21:57Z", instant.UTC())
	}
	if local, _ := airNZAPILocalTime(""); local != "" {
		t.Errorf("空值应返回空串，实际 %q", local)
	}
}

// 086-60431943 真实 DOM 的完整两段（2026-12-08 抓取，Recorded history 切到第二段
// 之后的内容）。DOM 兜底路径也必须落到 YVR 13:57，不能停在第一段 AKL。
func TestAirNZDOMTwoSegmentsRealSample(t *testing.T) {
	bookings := [][]string{
		{"HKG", "AKL", "NZ0080", "Confirmed", "05 Dec 2026•17:50", "06 Dec 2026•09:45", "37", "780.00 kg"},
		{"AKL", "YVR", "NZ0024", "Confirmed", "07 Dec 2026•20:30", "07 Dec 2026•14:30", "37", "780.00 kg"},
	}
	seg1 := []string{
		"Recorded history",
		"HKG-AKL",
		"AKL-YVR",
		"Arrived at Destination",
		"•",
		"37 Pcs 780.00 kg Consignment arrived on flight NZ0080 at AKL",
		"AKL•06 Dec 2026•09:34",
		"Departed",
		"•",
		"37 Pcs 780.00 kg Consignment departed on flight NZ0080",
		"HKG•05 Dec 2026•17:58",
		"Assigned to flight",
		"•",
		"37 Pcs 780.00 kg Consignment manifested on flight NZ0080",
		"HKG•05 Dec 2026•18:23",
		"Accepted",
		"•",
		"37 Pcs 780.00 kg Consignment received from shipper",
		"HKG•03 Dec 2026•22:59",
	}
	seg2 := []string{
		"Recorded history",
		"HKG-AKL",
		"AKL-YVR",
		"Arrived at Destination",
		"•",
		"37 Pcs 780.00 kg Consignment arrived on flight NZ0024 at YVR",
		"YVR•07 Dec 2026•13:57",
		"Departed",
		"•",
		"37 Pcs 780.00 kg Consignment departed on flight NZ0024",
		"AKL•07 Dec 2026•22:14",
		"Assigned to flight",
		"•",
		"37 Pcs 780.00 kg Consignment manifested on flight NZ0024",
		"AKL•07 Dec 2026•18:45",
		"Received",
		"•",
		"37 Pcs 780.00 kg Consignment received from carrier",
		"AKL•06 Dec 2026•13:46",
	}
	events := airNZParseEvents(seg1)
	for _, event := range airNZParseEvents(seg2) {
		event.Segment = 1
		events = append(events, event)
	}
	records := airNZBuildRecords(bookings, events, seg1)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":      "NZ0080/NZ0024",
		"origin":         "HKG",
		"destination":    "YVR",
		"departure_time": "2026-12-05 17:58",
		"arrival_time":   "2026-12-07 13:57",
		"arrival_kind":   "实际",
		"status":         "已落地",
	}
	for key, want := range checks {
		if got, _ := record[key].(string); got != want {
			t.Errorf("%s = %v，期望 %s", key, record[key], want)
		}
	}
	if pieces, ok := record["pieces"].(*int); !ok || pieces == nil || *pieces != 37 {
		t.Errorf("pieces = %v，期望 37", record["pieces"])
	}
}
