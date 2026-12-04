package adapters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"arrivaltracker/internal/rules"
)

// 厦门航空真实返回（731-90271941）：dt 为北京时间，落地需换算成温哥华时间。
const xiamenAirRealJSON = `{
  "total": 1,
  "data": [{
    "TRABID": "73190271941",
    "SAIRPORT1": "XMN", "EAIRPORT1": "YVR",
    "dt": "2026-11-12 08:54",
    "node": "到达", "nodeENAME": "Arrival",
    "detail": "提货电话:配载航班:MF805/r/n航班日期:2026-11-11&nbsp58件1087KG<br/>",
    "orderNum": 4,
    "SAIRPORTEName": "XMN", "EAIRPORTEName": "YVR"
  }]
}`

const xiamenAirInTransitJSON = `{
  "total": 1,
  "data": [{
    "TRABID": "73190271941",
    "SAIRPORTEName": "XMN", "EAIRPORTEName": "YVR",
    "dt": "2026-11-15 20:00",
    "node": "收运", "nodeENAME": "Acceptance",
    "detail": "配载航班:MF801 航班日期:2026-11-16 12件300KG"
  }]
}`

// 航班动态（SearchDynamics）真实返回节选（2026-11-11 MF805）。
const xiamenAirDynamicsJSON = `{
  "Status": {"Status": "Success"},
  "ViewList": [
    {"Total": 0, "ViewList": []},
    {"Total": 1, "ViewList": [
      {"FlightDateString": "00:00", "STDString": "22:40", "ETDString": "",
       "ATDString": "22:52", "STAString": "09:40", "ATAString": "08:54",
       "Deft": 1, "Daft": 1, "Airline": "MF", "FlightNo": "MF805",
       "Departure": "XMN", "Arrival": "YVR"}
    ]}
  ]
}`

const xiamenAirDynamicsPlannedJSON = `{
  "Status": {"Status": "Success"},
  "ViewList": [
    {"Total": 1, "ViewList": [
      {"STDString": "22:40", "ETDString": "23:05", "ATDString": "", "FlightNo": "MF805"}
    ]}
  ]
}`

func TestXiamenAirDepartureActualFromDynamics(t *testing.T) {
	dep, kind := departureFromDynamics(mustJSON(t, xiamenAirDynamicsJSON), "MF805", "2026-11-11")
	if dep != "2026-11-11 22:52" || kind != "实际" {
		t.Fatalf("dep = (%q,%q)", dep, kind)
	}
}

func TestXiamenAirDepartureFallsBackToEstimated(t *testing.T) {
	dep, kind := departureFromDynamics(mustJSON(t, xiamenAirDynamicsPlannedJSON), "MF805", "2026-11-12")
	if dep != "2026-11-12 23:05" || kind != "预计" {
		t.Fatalf("dep = (%q,%q)", dep, kind)
	}
}

func TestXiamenAirDepartureFlightNotFound(t *testing.T) {
	if dep, kind := departureFromDynamics(mustJSON(t, xiamenAirDynamicsJSON), "MF999", "2026-11-11"); dep != "" || kind != "" {
		t.Fatalf("未匹配航班应返回空：(%q,%q)", dep, kind)
	}
	if dep, kind := departureFromDynamics(mustJSON(t, `{}`), "MF805", "2026-11-11"); dep != "" || kind != "" {
		t.Fatalf("空返回应返回空：(%q,%q)", dep, kind)
	}
}

func TestXiamenAirRealResponseParsing(t *testing.T) {
	records := buildXiamenAirRecords(mustJSON(t, xiamenAirRealJSON), "UTC-8")
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":    "MF805",
		"origin":       "XMN",
		"destination":  "YVR",
		"arrival_time": "2026-11-11 16:54", // 北京 08:54 → 温哥华冬令时
		"arrival_kind": "实际",
		"status":       "已落地",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 58 {
		t.Errorf("pieces = %d", got)
	}
}

func TestXiamenAirFixedOffsetIgnoresDST(t *testing.T) {
	payload := mustJSON(t, xiamenAirRealJSON)
	data := payload["data"].([]any)[0].(map[string]any)
	data["dt"] = "2026-07-12 08:54"
	records := buildXiamenAirRecords(payload, "UTC-8")
	if got := recordString(records[0], "arrival_time"); got != "2026-07-11 16:54" {
		t.Fatalf("arrival_time = %q", got)
	}
}

func TestXiamenAirIANATimezone(t *testing.T) {
	records := buildXiamenAirRecords(mustJSON(t, xiamenAirRealJSON), "America/Vancouver")
	if got := recordString(records[0], "arrival_time"); got == "" {
		t.Fatal("IANA 时区应能换算")
	}
}

// 在途票（只有收运节点）：收运时刻不能当落地时间，落地留给航班动态的到达侧补。
func TestXiamenAirInTransitHasNoArrival(t *testing.T) {
	records := buildXiamenAirRecords(mustJSON(t, xiamenAirInTransitJSON), "UTC-8")
	record := records[0]
	if got := recordString(record, "arrival_time"); got != "" {
		t.Errorf("收运节点不应产出落地时间，实际 %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "status"); got != "收运" {
		t.Errorf("status = %q", got)
	}
	if got := recordString(record, "flight_no"); got != "MF801" {
		t.Errorf("flight_no = %q", got)
	}
	if got := recordInt(record, "pieces"); got != 12 {
		t.Errorf("pieces = %d", got)
	}
}

// 航班动态的到达侧：ATA 优先于 STA，且跨天到达要按次日算，再换算目的站时区。
func TestXiamenAirArrivalFromDynamics(t *testing.T) {
	payload := mustJSON(t, xiamenAirDynamicsJSON)
	// MF805 实际 22:52 起飞、08:54 到达（北京时间次日）→ 温哥华 11-11 16:54
	arrival, kind := arrivalFromDynamics(payload, "MF805", "2026-11-11", "22:52", "UTC-8")
	if arrival != "2026-11-11 16:54" || kind != "实际" {
		t.Fatalf("实际到达 = (%q,%q)", arrival, kind)
	}

	// 只有计划到达（STA 09:40）时，应返回预计/计划口径而不是空。
	planned := mustJSON(t, `{"ViewList": [{"FlightNo": "MF805", "STDString": "22:40",
      "ETDString": "23:05", "ATDString": "", "STAString": "09:40", "ATAString": ""}]}`)
	arrival, kind = arrivalFromDynamics(planned, "MF805", "2026-11-11", "23:05", "UTC-8")
	if arrival != "2026-11-11 17:40" || kind != "计划" {
		t.Fatalf("计划到达 = (%q,%q)", arrival, kind)
	}

	// 预计到达（ETAString）优先级高于计划。
	estimated := mustJSON(t, `{"ViewList": [{"FlightNo": "MF805", "ETDString": "23:05",
      "ETAString": "08:30", "STAString": "09:40"}]}`)
	arrival, kind = arrivalFromDynamics(estimated, "MF805", "2026-11-11", "23:05", "UTC-8")
	if arrival != "2026-11-11 16:30" || kind != "预计" {
		t.Fatalf("预计到达 = (%q,%q)", arrival, kind)
	}

	if arrival, kind := arrivalFromDynamics(payload, "MF999", "2026-11-11", "", "UTC-8"); arrival != "" || kind != "" {
		t.Fatalf("未匹配航班应返回空：(%q,%q)", arrival, kind)
	}
}

func TestXiamenAirInvalidTimezoneFallsBackToRaw(t *testing.T) {
	records := buildXiamenAirRecords(mustJSON(t, xiamenAirRealJSON), "Not/AZone")
	if got := recordString(records[0], "arrival_time"); got != "2026-11-12 08:54" {
		t.Fatalf("arrival_time = %q", got)
	}
}

func TestXiamenAirEmptyPayload(t *testing.T) {
	if records := buildXiamenAirRecords(mustJSON(t, `{"total": 0, "data": []}`), "UTC-8"); len(records) != 0 {
		t.Fatal("total=0 不应产出记录")
	}
	if records := buildXiamenAirRecords(mustJSON(t, `{"total": 1, "data": []}`), "UTC-8"); len(records) != 0 {
		t.Fatal("空 data 不应产出记录")
	}
	if records := buildXiamenAirRecords(nil, "UTC-8"); len(records) != 0 {
		t.Fatal("空返回不应产出记录")
	}
}

// IAG Cargo：按 UI 数据模型构造。
const iagArrivedJSON = `{
  "awb": {"awbNumber": "125-12345675", "totalPackages": 12, "totalWeight": 480.5,
          "originCode": "LHR", "originCity": "London",
          "destinationCode": "JFK", "destinationCity": "New York"},
  "journeyStations": [{
    "flightNumber": "BA0175",
    "location": {"locationCode": "LHR", "cityName": "London"},
    "milestones": [
      {"milestoneCode": "RCS", "entries": [
        {"eventTime": "2026-11-14T08:00:00+00:00", "status": "A", "packages": 12}]},
      {"milestoneCode": "DEP", "entries": [
        {"eventTime": "2026-11-14T10:20:00+00:00", "status": "A", "flightNumber": "BA0175"}]},
      {"milestoneCode": "ARR", "entries": [
        {"eventTime": "2026-11-14T13:45:00-05:00", "status": "A", "flightNumber": "BA0175"}]}
    ]
  }]
}`

const iagPlannedJSON = `{
  "awb": {"awbNumber": "125-12345675", "totalPackages": 3,
          "originCode": "LHR", "destinationCode": "HKG"},
  "journeyStations": [{
    "flightNumber": "BA032",
    "milestones": [
      {"milestoneCode": "DEP", "entries": [
        {"eventTime": "2026-11-15T20:00:00+00:00", "status": "A"}]},
      {"milestoneCode": "ARR", "entries": [
        {"arrivalTime": "2026-11-16T15:30:00+08:00", "status": "S"}]}
    ]
  }]
}`

const iagDeliveredJSON = `{
  "awb": {"awbNumber": "125-12345675", "totalPackages": 5,
          "originCode": "MAD", "destinationCode": "FRA"},
  "journeyStations": [{
    "flightNumber": "IB3210",
    "milestones": [
      {"milestoneCode": "DEP", "entries": [
        {"eventTime": "2026-11-10T06:30:00+01:00", "status": "A"}]},
      {"milestoneCode": "ARR", "entries": []},
      {"milestoneCode": "DLV", "entries": [
        {"eventTime": "2026-11-10T14:10:00+01:00", "status": "A"}]}
    ]
  }]
}`

func TestIAGArrivedParsing(t *testing.T) {
	records := buildIAGRecords(mustJSON(t, iagArrivedJSON), time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"flight_no":      "BA0175",
		"origin":         "LHR",
		"destination":    "JFK",
		"departure_time": "2026-11-14 10:20",
		"arrival_time":   "2026-11-14 13:45",
		"arrival_kind":   "实际",
		"status":         "已落地",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 12 {
		t.Errorf("pieces = %d", got)
	}
}

func TestIAGPlannedArrival(t *testing.T) {
	record := buildIAGRecords(mustJSON(t, iagPlannedJSON), time.Now())[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-16 15:30" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "计划" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "status"); got != "已落地" {
		t.Errorf("status = %q", got)
	}
}

func TestIAGDeliveredFallback(t *testing.T) {
	record := buildIAGRecords(mustJSON(t, iagDeliveredJSON), time.Now())[0]
	checks := map[string]string{
		"arrival_time": "2026-11-10 14:10",
		"arrival_kind": "实际",
		"status":       "已交付",
		"origin":       "MAD",
		"destination":  "FRA",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestIAGEmptyPayload(t *testing.T) {
	if records := buildIAGRecords(mustJSON(t, `{"awb": {}, "journeyStations": []}`), time.Now()); len(records) != 0 {
		t.Fatal("空返回不应产出记录")
	}
	if records := buildIAGRecords(map[string]any{}, time.Now()); len(records) != 0 {
		t.Fatal("空对象不应产出记录")
	}
}

// YunFreight：按实测接口结构构造。
const yunFreightArrivedJSON = `{
  "AirwayBillNumber": "36912345675",
  "Status": "1",
  "LatestEvent": {"TrackCode": "ARR", "ProcessTime": "2026-11-14 09:20:00",
                  "ProcessContent": "Arrived at destination"},
  "FlightDetail": {
    "OriginAirport": "CAN", "StopoverAirport": "HND", "DestAirport": "YVR",
    "FlightNo": "NH0924", "ExpectDepartTime": "2026-11-13 15:06",
    "ExpectArrivalTime": "2026-11-14 10:47", "Piece": 28, "Carrier": "NH"},
  "TrackDetails": [
    {"TrackCode": "DEP", "ProcessTime": "2026-11-13 15:06:00",
     "ProcessContent": "Departed from origin", "Piece": 28, "FlightNo": "NH0924"},
    {"TrackCode": "ARR", "ProcessTime": "2026-11-14 09:20:00",
     "ProcessContent": "Arrived at destination", "Piece": 28, "FlightNo": "NH0116"}
  ]
}`

const yunFreightInTransitJSON = `{
  "AirwayBillNumber": "36912345675",
  "Status": "1",
  "LatestEvent": {"TrackCode": "DEP", "ProcessContent": "Departed"},
  "FlightDetail": {
    "OriginAirport": "HKG", "DestAirport": "LAX", "FlightNo": "CX880",
    "ExpectDepartTime": "2026-11-15 08:00", "ExpectArrivalTime": "2026-11-15 20:30", "Piece": 5},
  "TrackDetails": [
    {"TrackCode": "DEP", "ProcessTime": "2026-11-15 08:05:00", "ProcessContent": "Departed from origin"}
  ]
}`

func TestYunFreightArrivedUsesActualArrival(t *testing.T) {
	records := buildYunFreightRecords(mustJSON(t, yunFreightArrivedJSON), time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"arrival_time":   "2026-11-14 09:20",
		"arrival_kind":   "实际",
		"origin":         "CAN",
		"destination":    "YVR",
		"departure_time": "2026-11-13 15:06",
		"flight_no":      "NH0924",
		"status":         "ARR",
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

func TestYunFreightInTransitUsesExpectedArrival(t *testing.T) {
	record := buildYunFreightRecords(mustJSON(t, yunFreightInTransitJSON), time.Now())[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-15 20:30" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "预计" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "status"); got != "DEP" {
		t.Errorf("status = %q", got)
	}
	if got := recordString(record, "flight_no"); got != "CX880" {
		t.Errorf("flight_no = %q", got)
	}
}

func TestYunFreightNotFound(t *testing.T) {
	payload := mustJSON(t, `{"AirwayBillNumber": "36900000000", "Status": "0",
		"TrackDetails": null, "LatestEvent": null, "FlightDetail": null}`)
	if records := buildYunFreightRecords(payload, time.Now()); len(records) != 0 {
		t.Fatal("Status=0 不应产出记录")
	}
}

func TestYunFreightFallsBackToEvents(t *testing.T) {
	item := mustJSON(t, `{
	  "AirwayBillNumber": "36912345675", "Status": "1",
	  "LatestEvent": {"TrackCode": "ARR"},
	  "FlightDetail": null,
	  "TrackDetails": [
	    {"TrackCode": "ARR", "ProcessTime": "2026-11-16 07:15:00",
	     "ProcessContent": "Arrived", "Piece": 3, "FlightNo": "NH0116"}
	  ]
	}`)
	record := buildYunFreightRecords(item, time.Now())[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-16 07:15" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "实际" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "flight_no"); got != "NH0116" {
		t.Errorf("flight_no = %q", got)
	}
	if got := recordInt(record, "pieces"); got != 3 {
		t.Errorf("pieces = %d", got)
	}
}

// HTTP 适配器：本地服务覆盖正常页面、故障状态码、GBK 页面。
func TestHTTPAdapterAndQueryRendering(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/fail":
			writer.WriteHeader(http.StatusServiceUnavailable)
		case "/gbk":
			body := []byte("<html><body>到达时间：13NOV2026 14:05</body></html>")
			encoded := encodeGBK(t, body)
			writer.Header().Set("Content-Type", "text/html")
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(encoded)
		default:
			awbNumber := request.URL.Query().Get("awb")
			page := `<html><body><table><tbody><tr><td>ZZ101</td><td>PVG</td><td>FRA</td>` +
				`<td>13NOV2026 14:05</td></tr></tbody></table><p>` + awbNumber + `</p></body></html>`
			writer.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = writer.Write([]byte(page))
		}
	}))
	defer server.Close()

	adapter := &HTTPAdapter{}
	result, err := adapter.Fetch(context.Background(),
		rule("123", "测试航空", "http", map[string]any{
			"url":    server.URL + "/track",
			"params": map[string]any{"awb": "{awb}"},
		}), "123-12345678")
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	if !contains(result.HTML, "123-12345678") {
		t.Fatalf("占位符没有被替换：%s", result.HTML)
	}
	if !contains(result.HTML, "ZZ101") {
		t.Fatal("页面内容缺失")
	}
}

func TestHTTPAdapterErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	adapter := &HTTPAdapter{}
	_, err := adapter.Fetch(context.Background(),
		rule("123", "测试航空", "http", map[string]any{"url": server.URL + "/fail"}), "123-12345678")
	if err == nil || !contains(err.Error(), "HTTP 503") {
		t.Fatalf("应报 HTTP 503，实际：%v", err)
	}
}

func TestHTTPAdapterGBKWithoutCharset(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		encoded := encodeGBK(t, []byte("<html><body>到达时间：13NOV2026 14:05</body></html>"))
		writer.Header().Set("Content-Type", "text/html")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write(encoded)
	}))
	defer server.Close()

	adapter := &HTTPAdapter{}
	result, err := adapter.Fetch(context.Background(),
		rule("123", "测试航空", "http", map[string]any{"url": server.URL + "/gbk"}), "123-12345678")
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	if !contains(result.HTML, "到达时间") {
		t.Fatalf("GBK 页面解码失败：%q", result.HTML)
	}
}

// Demo 适配器：走进程内演示站点。
func TestDemoAdapter(t *testing.T) {
	adapter := &DemoAdapter{}
	demoRule := &rules.Rule{
		Code:      "888",
		Name:      "演示航空",
		Adapter:   "demo",
		Enabled:   true,
		Request:   map[string]any{"url": "http://demo.local/demo/track/{code}/{awb}"},
		SourceURL: "/demo/track/{code}/{awb}",
		Extract: map[string]any{"type": "table", "table": map[string]any{
			"row_selector": "#flight-table tbody tr",
			"columns": map[string]any{
				"flight_no":      "td:nth-child(1)",
				"origin":         "td:nth-child(2)",
				"departure_time": "td:nth-child(3)",
				"destination":    "td:nth-child(4)",
				"arrival_time":   "td:nth-child(5)",
				"status":         "td:nth-child(6)",
			},
		}},
	}
	result, err := adapter.Fetch(context.Background(), demoRule, "888-12345678")
	if err != nil {
		t.Fatalf("演示适配器失败：%v", err)
	}
	if !contains(result.HTML, "flight-table") {
		t.Fatal("演示页面结构缺失")
	}
	if got := result.URL; !contains(got, "/demo/track/888/888-12345678") {
		t.Fatalf("source_url = %q", got)
	}

	if _, err := adapter.Fetch(context.Background(), demoRule, "888-12345600"); err == nil ||
		!contains(err.Error(), "HTTP 502") {
		t.Fatalf("尾号 00 应模拟上游故障，实际：%v", err)
	}
}
