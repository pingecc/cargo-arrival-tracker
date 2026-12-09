package adapters

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// 维珍真实订单详情（932-78904291 于 2026-11-20 实测，只裁掉了与解析无关的
// 参与者地址、尺寸明细与海关信息，航段/里程碑/时间字段全部原样保留）。
const virginRealOrderJSON = `{
  "status": "success",
  "data": {
    "orderNumber": "1794357545251",
    "orderStatus": {"code": "C", "description": "Your order is confirmed"},
    "orderItems": {"orderItem": [{
      "orderSource": "WEB",
      "productInfo": {"airCapacity": {
        "documentInfo": {"documentNumber": "78904291", "documentPrefix": "932", "documentType": "AWB"},
        "origin": {"code": "ICN", "name": "SEOUL"},
        "destination": {"code": "YYZ", "name": "TORONTO"},
        "pickupDrop": {"type": "A2A"},
        "routes": [{"routingNumber": 1, "apt1": "ICN", "carrier1": "VS", "apt2": "LHR",
                    "carrier2": "VS", "apt20": "YYZ"}],
        "cargoInfo": {"cargoType": "AWB", "cargoCategory": "F",
          "goodsDescription": "LADYS BAG PHONE",
          "quantityInfo": [{"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}},
                            "volume": {"value": 3.42, "unit": {"code": "CM"}}}]},
        "offerItinerary": {"journeyTime": "67 Hour(s) 40 Minute(s)", "itinerary": [
          {"boardPoint": {"code": "ICN", "description": "SEOUL"},
           "offPoint": {"code": "LHR", "description": "LONDON"},
           "transportInfo": {"carrier": "VS", "number": "0209", "origin": "ICN",
                             "destination": "LHR", "date": "2026-11-12 00:00:00"},
           "departureDateTimeLocal": {"schedule": "2026-11-12 13:25:00",
                                      "estimated": "2026-11-12 13:25:00",
                                      "actual": "2026-11-12 13:09:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-12 18:55:00",
                                    "estimated": "2026-11-12 18:56:00",
                                    "actual": "2026-11-12 19:02:00"},
           "legNumber": 1, "quantity": {"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}}},
           "movementStatus": {"code": "RCF"}},
          {"boardPoint": {"code": "LHR", "description": "LONDON"},
           "offPoint": {"code": "YYZ", "description": "TORONTO"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR",
                             "destination": "YYZ", "date": "2026-11-14 00:00:00"},
           "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00",
                                      "estimated": "2026-11-14 16:10:00",
                                      "actual": "2026-11-14 16:10:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00",
                                    "estimated": "2026-11-14 18:28:00",
                                    "actual": "2026-11-14 18:38:00"},
           "legNumber": 2, "quantity": {"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}}},
           "movementStatus": {"code": "RCF"}}]}
      }},
      "fulfillmentInfo": {
        "documentInfo": {"awbInfo": [{"documentNumber": "78904291", "documentPrefix": "932",
                                      "participant": [], "hawbInfo": []}]},
        "serviceInfo": {"milestone": [
          {"code": {"code": "DLV", "description": "Delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00", "achievedUTC": 1794756060000},
           "latestMilestone": true, "id": 10976480, "importStatusMessage": "Shipment is Delivered"},
          {"code": {"code": "AWD", "description": "AWB Documentation has been delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00", "achievedUTC": 1794756060000},
           "latestMilestone": false, "id": 10976479},
          {"code": {"code": "NFD", "description": "Agent has been Notified of arrival of Shipment at YYZ "},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 20:00:00", "achievedUTC": 1794704400000},
           "latestMilestone": false, "id": 10975448},
          {"code": {"code": "RCF", "description": "Received at YYZ from Flight No. VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 20:00:00", "achievedUTC": 1794704400000},
           "latestMilestone": false, "id": 46683518,
           "statusData": {"itinerary": {"boardPoint": {"code": "LHR", "description": "LONDON HEATHROW"},
             "offPoint": {"code": "YYZ", "description": "PEARSON INTL."},
             "transportInfo": {"carrier": "VS", "number": "0147"},
             "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00",
                                        "estimated": "2026-11-14 16:10:00",
                                        "actual": "2026-11-14 16:10:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00",
                                      "estimated": "2026-11-14 18:28:00",
                                      "actual": "2026-11-14 18:38:00"}},
             "quantity": {"piece": 81}}},
          {"code": {"code": "ARR", "description": "Arrived at YYZ on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 18:38:15", "achievedUTC": 1794699495000},
           "latestMilestone": false, "id": 46683174,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"boardPoint": {"code": "LHR", "description": "LONDON HEATHROW"},
             "offPoint": {"code": "YYZ", "description": "PEARSON INTL."},
             "transportInfo": {"carrier": "VS", "number": "0147"}},
             "quantity": {"piece": 81}}},
          {"code": {"code": "DEP", "description": "Departed to YYZ on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-14 16:10:00", "achievedUTC": 1794672600000},
           "latestMilestone": false, "id": 46680652,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}},
          {"code": {"code": "MAN", "description": "Manifested on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-14 14:01:00", "achievedUTC": 1794664860000},
           "latestMilestone": false, "id": 46679658,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}},
          {"code": {"code": "RCF", "description": "Received at LHR from Flight No. VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 23:17:00", "achievedUTC": 1794525420000},
           "latestMilestone": false, "id": 46664347,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "ARR", "description": "Arrived at LHR on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 19:02:06", "achievedUTC": 1794510126000},
           "latestMilestone": false, "id": 46662251,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "DEP", "description": "Departed to LHR on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 07:41:01", "achievedUTC": 1794469261000},
           "latestMilestone": false, "id": 46653556,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "MAN", "description": "Manifested on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-12 22:54:00", "achievedUTC": 1794491640000},
           "latestMilestone": false, "id": 46651723,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "BKD", "description": "Booked on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 21:19:09", "achievedUTC": 1794399549000},
           "latestMilestone": false, "id": 46645657,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "RCS", "description": "Ready for Carriage at ICN"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 20:47:11", "achievedUTC": 1794397631000},
           "latestMilestone": false, "id": 10967414},
          {"code": {"code": "BKD", "description": "Booked on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 20:47:26", "achievedUTC": 1794397646000},
           "latestMilestone": false, "id": 46643271,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}}
        ]}
      },
      "reference": {"orderNumber": "1794357545251", "bookingReferenceNumber": "7591120",
                    "jobReferenceNumber": "6525777", "awbReferenceNumber": "5033283"},
      "status": {"cancelled": false, "completed": true, "voided": false}
    }]}
  }
}`

// 维珍真实订单检索返回（includeItinerary=true 的 summary 视图）。
const virginRealSearchJSON = `{
  "data": {
    "order": [{
      "orderNumber": "1794357545251",
      "orderStatus": {"code": "C", "description": "Your order is confirmed"},
      "orderItems": {"orderItem": [{
        "productInfo": {"airCapacity": {
          "documentInfo": {"documentNumber": "78904291", "documentPrefix": "932", "documentType": "AWB"},
          "origin": {"code": "ICN", "name": "SEOUL"},
          "destination": {"code": "YYZ", "name": "TORONTO"},
          "routes": [],
          "offerItinerary": {"itinerary": [
            {"boardPoint": {"code": "ICN"}, "offPoint": {"code": "LHR"},
             "transportInfo": {"carrier": "VS", "number": "0209"},
             "departureDateTimeLocal": {"schedule": "2026-11-12 13:25:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-12 18:55:00"},
             "legNumber": 1},
            {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
             "transportInfo": {"carrier": "VS", "number": "0147"},
             "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00"},
             "legNumber": 2}]}
        }},
        "fulfillmentInfo": {"serviceInfo": {"milestone": [
          {"code": {"code": "DLV", "description": "Delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00"},
           "latestMilestone": true}
        ]}},
        "reference": {"bookingReferenceNumber": "7591120", "jobReferenceNumber": "6525777"},
        "status": {"completed": true}
      }]}
    }],
    "pageInfo": {"pageNumber": 1, "totalCount": 1, "pageSize": 10, "totalElements": 1}
  },
  "status": "success"
}`

// 维珍「查无此单」的 404 返回（932-99999999 实测）。
const virginNoRecordJSON = `{"errors":[{"error_code":"BOOKING_NOT_FOUND",` +
	`"error_message":"There is no matching result found for your shipment reference.",` +
	`"display_message":"There is no matching result found for your shipment reference."}]}`

func virginFixtureItem(t *testing.T) virginOrderItem {
	t.Helper()
	var parsed virginDetailResponse
	if err := json.Unmarshal([]byte(virginRealOrderJSON), &parsed); err != nil {
		t.Fatalf("维珍详情夹具解析失败：%v", err)
	}
	if len(parsed.Data.OrderItems.OrderItem) != 1 {
		t.Fatalf("夹具条目数 = %d", len(parsed.Data.OrderItems.OrderItem))
	}
	return parsed.Data.OrderItems.OrderItem[0]
}

func TestVirginRecordsFromRealOrder(t *testing.T) {
	item := virginFixtureItem(t)
	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	records := virginRecords(item, "1794357545251", "Your order is confirmed", now)

	// 一票一行：两程航班聚合成一条，落地取最后一程目的站
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，一票应只有一行", len(records))
	}
	record := records[0]

	checks := map[string]string{
		"flight_no":      "VS0209/VS0147", // 按航段顺序、去重拼接
		"origin":         "ICN",
		"destination":    "YYZ", // 最深一段的终点，不是第一程的 LHR
		"departure_time": "2026-11-12 13:09",
		"arrival_time":   "2026-11-14 18:38",
		"arrival_kind":   "实际",
		"status":         "Delivered to the Consignee",
		"document_no":    "932-78904291",
		"job_no":         "6525777",
		"booking_no":     "7591120",
		"order_no":       "1794357545251",
		"cargo_type":     "Hard Freight", // cargoCategory=F
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 81 {
		t.Errorf("pieces = %d", got)
	}
	if got := len(recordMilestones(t, record)); got != 14 {
		t.Errorf("里程碑 = %d 条，want 14（一票一行的里程碑不做分段裁剪）", got)
	}
}

func TestVirginMilestonesAreChronological(t *testing.T) {
	item := virginFixtureItem(t)
	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	records := virginRecords(item, "", "", now)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	events := recordMilestones(t, records[0])
	if len(events) == 0 {
		t.Fatal("记录没有里程碑")
	}

	previous := ""
	for _, event := range events {
		current := recordString(event, "time")
		if current == "" {
			t.Errorf("里程碑缺少时间：%v", event)
			continue
		}
		if previous != "" && current < previous {
			t.Errorf("里程碑未按时间升序：%q 在 %q 之后", current, previous)
		}
		previous = current
	}

	// DLV 与 AWD 同一时刻（2026-11-15 10:21），末条是哪一个都算对，
	// 关键是时间早于它的都要排在它前面，且 DLV 本身在列表里。
	final := events[len(events)-1]
	if got := recordString(final, "time"); got != "2026-11-15 10:21" {
		t.Errorf("最后一个里程碑时间 = %q", got)
	}
	if got := recordString(final, "station"); got != "YYZ" {
		t.Errorf("最后一个里程碑站点 = %q", got)
	}
	var delivered bool
	for _, event := range events {
		if recordString(event, "event") == "Delivered to the Consignee" {
			delivered = true
		}
	}
	if !delivered {
		t.Error("缺少 Delivered to the Consignee 事件")
	}

	// 带航班的里程碑要填 flight，On Time 落到 desc
	var withFlight, withDesc int
	for _, event := range events {
		if recordString(event, "flight") != "" {
			withFlight++
		}
		if recordString(event, "desc") == "On Time" {
			withDesc++
		}
	}
	if withFlight == 0 {
		t.Error("里程碑缺少航班号")
	}
	if withDesc == 0 {
		t.Error("里程碑缺少准点信息（desc=On Time）")
	}
}

func TestVirginStatusComesFromLatestMilestone(t *testing.T) {
	item := virginFixtureItem(t)
	if got := virginShipmentStatus(item, "Your order is confirmed"); got != "Delivered to the Consignee" {
		t.Fatalf("status = %q", got)
	}
	// 接口没有 latestMilestone 标记时退回最新（数组首条）事件，最后退回订单状态
	empty := virginOrderItem{}
	if got := virginShipmentStatus(empty, "Your order is confirmed"); got != "Your order is confirmed" {
		t.Fatalf("空里程碑时的 status = %q", got)
	}
	if got := virginShipmentStatus(virginSearchFixtureItem(t), "你的订单已确认"); got != "Delivered to the Consignee" {
		t.Fatalf("摘要视图 status = %q", got)
	}
}

func TestVirginSearchSummaryShape(t *testing.T) {
	item := virginSearchFixtureItem(t)
	if got := item.Reference.BookingReferenceNumber; got != "7591120" {
		t.Fatalf("bookingReferenceNumber = %q", got)
	}
	if got := item.Reference.JobReferenceNumber; got != "6525777" {
		t.Fatalf("jobReferenceNumber = %q", got)
	}

	// 摘要没有逐条事件：单条记录，落地时间退化到 schedule（计划）
	records := virginRecords(item, "1794357545251", "Your order is confirmed",
		time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := recordString(record, "flight_no"); got != "VS0209/VS0147" {
		t.Errorf("flight_no = %q", got)
	}
	if got := recordString(record, "destination"); got != "YYZ" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-11-14 19:05" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "计划" {
		t.Errorf("arrival_kind = %q", got)
	}
}

func TestVirginPickTimePriority(t *testing.T) {
	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		times virginDateTimes
		want  string
		kind  string
	}{
		{"实际优先", virginDateTimes{Schedule: "2026-11-14 19:05:00", Estimated: "2026-11-14 18:28:00", Actual: "2026-11-14 18:38:00"},
			"2026-11-14 18:38", "实际"},
		{"其次预计", virginDateTimes{Schedule: "2026-11-14 19:05:00", Estimated: "2026-11-14 18:28:00"},
			"2026-11-14 18:28", "预计"},
		{"最后计划", virginDateTimes{Schedule: "2026-11-14 19:05:00"}, "2026-11-14 19:05", "计划"},
		{"占位值视为空", virginDateTimes{Schedule: "0000-00-00 00:00:00"}, "", ""},
		{"全空", virginDateTimes{}, "", ""},
	}
	for _, testCase := range cases {
		got, kind := virginPickTime(testCase.times, now)
		if got != testCase.want || kind != testCase.kind {
			t.Errorf("%s: (%q,%q), want (%q,%q)", testCase.name, got, kind, testCase.want, testCase.kind)
		}
	}
}

func TestVirginFlightNoAndDocumentNo(t *testing.T) {
	if got := virginFlightNo("VS", "0147"); got != "VS0147" {
		t.Errorf("flight_no = %q", got)
	}
	if got := virginFlightNo("vs", ""); got != "VS" {
		t.Errorf("只有承运人时 = %q", got)
	}
	if got := virginFlightNo("", "0147"); got != "0147" {
		t.Errorf("只有航班号时 = %q", got)
	}
	document := virginDocumentNumber(virginDocumentInfo{DocumentPrefix: "932", DocumentNumber: "78904291"})
	if document != "932-78904291" {
		t.Errorf("document_no = %q", document)
	}
}

func TestVirginNoRecordErrorDetection(t *testing.T) {
	var payload struct {
		Errors []virginAPIError `json:"errors"`
	}
	if err := json.Unmarshal([]byte(virginNoRecordJSON), &payload); err != nil {
		t.Fatalf("404 夹具解析失败：%v", err)
	}
	if !virginNoRecordError(payload.Errors) {
		t.Fatal("BOOKING_NOT_FOUND 应判为无记录")
	}
	if got := virginErrorMessage(payload.Errors, ""); !strings.Contains(got, "no matching result") {
		t.Errorf("错误文案 = %q", got)
	}
	if virginNoRecordError(nil) {
		t.Fatal("空错误列表不应判为无记录")
	}
}

// virginTestServer 用三个真实接口的路径模拟维珍网关（离线，不联网）。
type virginTestServer struct {
	*httptest.Server

	mu          sync.Mutex
	searchBody  string
	headers     []http.Header
	tokenCalls  int
	noRecord    bool
	detailCalls int
}

func newVirginTestServer(t *testing.T, noRecord bool) *virginTestServer {
	t.Helper()
	fake := &virginTestServer{noRecord: noRecord}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/uaa/guest/oauth/token", func(writer http.ResponseWriter, request *http.Request) {
		fake.mu.Lock()
		fake.tokenCalls++
		fake.headers = append(fake.headers, request.Header.Clone())
		fake.mu.Unlock()
		if request.Method != http.MethodPost {
			t.Errorf("令牌接口方法 = %s", request.Method)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"access_token":"fake-token","token_type":"bearer","expires_in":1799}`))
	})

	mux.HandleFunc("/api/order/services/cargo/v1/orders/actions/search", func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		fake.mu.Lock()
		fake.searchBody = string(body)
		fake.headers = append(fake.headers, request.Header.Clone())
		fake.mu.Unlock()
		if fake.noRecord {
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(virginNoRecordJSON))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(virginRealSearchJSON))
	})

	mux.HandleFunc("/api/order/services/cargo/v1/orders/", func(writer http.ResponseWriter, request *http.Request) {
		fake.mu.Lock()
		fake.detailCalls++
		fake.headers = append(fake.headers, request.Header.Clone())
		fake.mu.Unlock()
		if got := request.URL.Path; got != "/api/order/services/cargo/v1/orders/b7591120" {
			t.Errorf("详情路径 = %q（应为 b + 订舱号）", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(virginRealOrderJSON))
	})

	fake.Server = httptest.NewServer(mux)
	t.Cleanup(fake.Close)
	return fake
}

func TestVirginFetchOffline(t *testing.T) {
	fake := newVirginTestServer(t, false)
	adapter := NewVirginAdapter()
	t.Cleanup(adapter.Close)

	testRule := rule("932", "维珍大西洋货运", "virgin", map[string]any{
		"base_url": fake.URL,
		"timeout":  5,
	})
	result, err := adapter.Fetch(context.Background(), testRule, "932-78904291")
	if err != nil {
		t.Fatalf("Fetch 失败：%v", err)
	}
	if result.StatusCode != 200 {
		t.Errorf("StatusCode = %d", result.StatusCode)
	}
	if len(result.Records) != 1 {
		t.Fatalf("记录数 = %d，一票应只有一行", len(result.Records))
	}
	if !strings.Contains(result.URL, "#/shipments/list?type=D&values=93278904291") {
		t.Errorf("URL = %q", result.URL)
	}
	if !strings.Contains(result.HTML, "932-78904291") {
		t.Errorf("HTML 摘要缺少运单号：%q", result.HTML)
	}

	final := result.Records[0]
	for key, want := range map[string]string{
		"flight_no":    "VS0209/VS0147",
		"origin":       "ICN",
		"destination":  "YYZ",
		"arrival_time": "2026-11-14 18:38",
		"arrival_kind": "实际",
	} {
		if got := recordString(final, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	// 检索请求必须带 app-id / x-tenant 与 Bearer 令牌，且单号不带横线
	fake.mu.Lock()
	searchBody := fake.searchBody
	headers := append([]http.Header{}, fake.headers...)
	fake.mu.Unlock()

	if !strings.Contains(searchBody, `"documentNumbers":["93278904291"]`) {
		t.Errorf("检索请求体 = %s", searchBody)
	}
	if !strings.Contains(searchBody, `"includeItinerary":true`) {
		t.Errorf("检索请求体缺少 includeItinerary：%s", searchBody)
	}
	var sawAppID, sawTenant, sawBearer bool
	for _, header := range headers {
		if header.Get("app-id") == "OO002" {
			sawAppID = true
		}
		if header.Get("x-tenant") == "VS" {
			sawTenant = true
		}
		if strings.HasPrefix(header.Get("Authorization"), "Bearer ") {
			sawBearer = true
		}
	}
	if !sawAppID || !sawTenant {
		t.Errorf("缺少 app-id/x-tenant 头：app-id=%t x-tenant=%t", sawAppID, sawTenant)
	}
	if !sawBearer {
		t.Error("缺少 Authorization: Bearer 头")
	}

	// 令牌只取一次（缓存复用）
	_, _ = adapter.Fetch(context.Background(), testRule, "932-78904291")
	fake.mu.Lock()
	tokenCalls := fake.tokenCalls
	fake.mu.Unlock()
	if tokenCalls != 1 {
		t.Errorf("令牌请求次数 = %d，第二次查询应复用缓存", tokenCalls)
	}
}

func TestVirginFetchNoRecord(t *testing.T) {
	fake := newVirginTestServer(t, true)
	adapter := NewVirginAdapter()
	t.Cleanup(adapter.Close)

	_, err := adapter.Fetch(context.Background(),
		rule("932", "维珍大西洋货运", "virgin", map[string]any{"base_url": fake.URL, "timeout": 5}),
		"932-99999999")
	if err == nil {
		t.Fatal("查无此单应返回错误")
	}
	if !IsNoData(err) {
		t.Errorf("查无此单应标记为「航司暂无数据」，实际：%T", err)
	}
	if !strings.Contains(err.Error(), "未查询到该运单的轨迹（维珍返回无记录）") {
		t.Errorf("错误文案 = %q", err.Error())
	}
}

func TestVirginFetchRejectsBadAWB(t *testing.T) {
	adapter := NewVirginAdapter()
	t.Cleanup(adapter.Close)
	if _, err := adapter.Fetch(context.Background(),
		rule("932", "维珍大西洋货运", "virgin", nil), "932-1234"); err == nil {
		t.Fatal("序号不足 8 位应报错")
	}
}

func TestVirginRecordsFallBackToMilestoneItinerary(t *testing.T) {
	// 详情里没有 offerItinerary 时，用里程碑自带的航段反推
	item := virginFixtureItem(t)
	item.ProductInfo.AirCapacity.OfferItinerary = virginItinerary{}
	records := virginRecords(item, "1794357545251", "Your order is confirmed",
		time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d（一票仍只一行）", len(records))
	}
	if got := recordString(records[0], "flight_no"); got != "VS0209/VS0147" {
		t.Errorf("flight_no = %q", got)
	}
	if got := recordString(records[0], "origin"); got != "ICN" {
		t.Errorf("origin = %q", got)
	}
	if got := recordString(records[0], "destination"); got != "YYZ" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(records[0], "arrival_time"); got != "2026-11-14 18:38" {
		t.Errorf("arrival_time = %q", got)
	}
}

func TestVirginRecordsFallBackToRoutes(t *testing.T) {
	// 既没有 offerItinerary 也没有里程碑航段时，用 routes[] 兜底（只有航点）
	var item virginOrderItem
	item.ProductInfo.AirCapacity.DocumentInfo = virginDocumentInfo{DocumentPrefix: "932", DocumentNumber: "78904291"}
	item.ProductInfo.AirCapacity.Origin.Code = "ICN"
	item.ProductInfo.AirCapacity.Destination.Code = "YYZ"
	item.ProductInfo.AirCapacity.Routes = []virginRoute{
		{RoutingNumber: 1, Apt1: "ICN", Carrier1: "VS", Apt2: "LHR", Carrier2: "VS", Apt20: "YYZ"},
	}
	item.FulfillmentInfo.ServiceInfo.Milestone = []virginMilestone{dummyVirginMilestone()}

	records := virginRecords(item, "", "", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	if got := recordString(records[0], "origin"); got != "ICN" {
		t.Errorf("origin = %q", got)
	}
	if got := recordString(records[0], "destination"); got != "YYZ" {
		t.Errorf("destination = %q", got)
	}
}

func TestVirginRecordsWithoutLegsUsesEvents(t *testing.T) {
	// 完全没有航段：退回「单条记录 + 事件」，落地取最后一个到达事件
	item := virginFixtureItem(t)
	item.ProductInfo.AirCapacity.OfferItinerary = virginItinerary{}
	item.ProductInfo.AirCapacity.Routes = nil
	for index := range item.FulfillmentInfo.ServiceInfo.Milestone {
		item.FulfillmentInfo.ServiceInfo.Milestone[index].StatusData.Itinerary = nil
	}
	records := virginRecords(item, "1794357545251", "", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := recordString(record, "arrival_time"); got != "2026-11-14 18:38" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "实际" {
		t.Errorf("arrival_kind = %q", got)
	}
	if got := recordString(record, "destination"); got != "YYZ" {
		t.Errorf("destination = %q", got)
	}
	if got := len(recordMilestones(t, record)); got != 14 {
		t.Errorf("里程碑 = %d 条", got)
	}
	if pieces := virginPieces(item); pieces == nil || *pieces != 81 {
		t.Errorf("pieces = %v", pieces)
	}
}

func TestVirginOrderLegsPicksDeepestDestination(t *testing.T) {
	// 接口把航段顺序打乱、又没给 legNumber 时，仍要按航段链排出「最深一段」
	item := virginFixtureItem(t)
	legs := item.ProductInfo.AirCapacity.OfferItinerary.Itinerary
	if len(legs) != 2 {
		t.Fatalf("夹具航段数 = %d", len(legs))
	}
	shuffled := []virginLeg{legs[1], legs[0]}
	for index := range shuffled {
		shuffled[index].LegNumber = 0
	}
	ordered := virginOrderLegs(shuffled)
	if len(ordered) != 2 {
		t.Fatalf("排序后航段数 = %d", len(ordered))
	}
	if got := virginFlightNo(ordered[0].TransportInfo.Carrier, ordered[0].TransportInfo.Number); got != "VS0209" {
		t.Errorf("第一程 = %q", got)
	}
	if got := ordered[len(ordered)-1].OffPoint.Code; got != "YYZ" {
		t.Errorf("最深一段终点 = %q", got)
	}

	item.ProductInfo.AirCapacity.OfferItinerary.Itinerary = shuffled
	records := virginRecords(item, "", "", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	for key, want := range map[string]string{
		"flight_no":      "VS0209/VS0147",
		"origin":         "ICN",
		"destination":    "YYZ",
		"departure_time": "2026-11-12 13:09",
		"arrival_time":   "2026-11-14 18:38",
		"arrival_kind":   "实际",
	} {
		if got := recordString(records[0], key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestVirginArrivalIgnoresTransitLeg(t *testing.T) {
	// 最深一段没排到达时刻时，不能拿中转站（LHR）的到达冒充最终落地
	item := virginFixtureItem(t)
	item.ProductInfo.AirCapacity.OfferItinerary.Itinerary[1].ArrivalDateTimeLocal = virginDateTimes{}
	records := virginRecords(item, "", "", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	if got := recordString(record, "destination"); got != "YYZ" {
		t.Errorf("destination = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "" {
		t.Errorf("arrival_time = %q（YYZ 没有到达时刻时应留空，而不是取 LHR 的 19:02）", got)
	}
	if got := recordString(record, "departure_time"); got != "2026-11-12 13:09" {
		t.Errorf("departure_time = %q", got)
	}
}

// 维珍真实订单详情（932-78915966：总 156 件；ICN→LHR 一程后，
// LHR→YYZ 飞了两趟——84 件 11-21、72 件 11-23，属于分批）。
const virginSplitOrderJSON = `{
  "status": "success",
  "data": {
    "orderNumber": "1794543139266",
    "orderStatus": {"code": "C", "description": "Your order is confirmed"},
    "orderItems": {"orderItem": [{
      "productInfo": {"airCapacity": {
        "documentInfo": {"documentNumber": "78915966", "documentPrefix": "932", "documentType": "AWB"},
        "origin": {"code": "ICN", "name": "SEOUL"},
        "destination": {"code": "YYZ", "name": "TORONTO"},
        "cargoInfo": {"cargoType": "AWB", "cargoCategory": "F",
          "quantityInfo": [{"piece": 156, "weight": {"value": 1560, "unit": {"code": "K"}}}]},
        "offerItinerary": {"itinerary": [
          {"boardPoint": {"code": "ICN"}, "offPoint": {"code": "LHR"},
           "transportInfo": {"carrier": "VS", "number": "0209", "origin": "ICN", "destination": "LHR"},
           "departureDateTimeLocal": {"schedule": "2026-11-17 13:25:00", "actual": "2026-11-17 13:38:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-17 18:55:00", "actual": "2026-11-17 18:48:00"},
           "legNumber": 1, "quantity": {"piece": 156}},
          {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR", "destination": "YYZ"},
           "departureDateTimeLocal": {"schedule": "2026-11-21 16:10:00", "actual": "2026-11-21 16:05:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-21 19:05:00", "actual": "2026-11-21 18:49:00"},
           "legNumber": 2, "quantity": {"piece": 84}},
          {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR", "destination": "YYZ"},
           "departureDateTimeLocal": {"schedule": "2026-11-23 16:10:00", "actual": "2026-11-23 16:16:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-23 19:05:00", "actual": "2026-11-23 19:23:00"},
           "legNumber": 3, "quantity": {"piece": 72}}
        ]}
      }},
      "fulfillmentInfo": {"serviceInfo": {"milestone": []}},
      "reference": {"orderNumber": "1794543139266", "bookingReferenceNumber": "7595566",
                    "jobReferenceNumber": "6530217", "awbReferenceNumber": "7465395"},
      "status": {"completed": true}
    }]}
  }
}`

func TestVirginSplitShipmentBatches(t *testing.T) {
	var parsed virginDetailResponse
	if err := json.Unmarshal([]byte(virginSplitOrderJSON), &parsed); err != nil {
		t.Fatalf("夹具解析失败：%v", err)
	}
	if len(parsed.Data.OrderItems.OrderItem) != 1 {
		t.Fatalf("夹具条目数异常")
	}
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	records := virginRecords(parsed.Data.OrderItems.OrderItem[0],
		"1794543139266", "Your order is confirmed", now)
	if len(records) != 2 {
		t.Fatalf("分批运单应拆成 2 趟，实际 %d", len(records))
	}

	first, second := records[0], records[1]
	for key, want := range map[string]string{
		"batch_label":    "1/2",
		"flight_no":      "VS0209/VS0147",
		"origin":         "ICN",
		"destination":    "YYZ",
		"departure_time": "2026-11-17 13:38",
		"arrival_time":   "2026-11-21 18:49",
		"arrival_kind":   "实际",
	} {
		if got := recordString(first, key); got != want {
			t.Errorf("第 1 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(first, "pieces"); got != 84 {
		t.Errorf("第 1 批 pieces = %d，期望 84", got)
	}

	for key, want := range map[string]string{
		"batch_label":  "2/2",
		"flight_no":    "VS0209/VS0147",
		"arrival_time": "2026-11-23 19:23",
		"arrival_kind": "实际",
	} {
		if got := recordString(second, key); got != want {
			t.Errorf("第 2 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(second, "pieces"); got != 72 {
		t.Errorf("第 2 批 pieces = %d，期望 72", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 156 {
		t.Errorf("两批件数合计 = %d，期望 156", total)
	}
}

func TestVirginPickSkipsCancelled(t *testing.T) {
	// 同一运单会同时挂着确认单和取消单：优先取有有效条目的订单/条目
	var confirmed, cancelled virginOrderItem
	cancelled.Status.Cancelled = true

	if got := virginPickItem([]virginOrderItem{cancelled, confirmed}); got.Status.Cancelled {
		t.Error("应跳过已取消的订单条目")
	}
	if got := virginPickItem([]virginOrderItem{cancelled}); !got.Status.Cancelled {
		t.Error("全部取消时应退回第一条")
	}

	var cancelledOrder, confirmedOrder virginOrder
	cancelledOrder.OrderItems.OrderItem = []virginOrderItem{cancelled}
	confirmedOrder.OrderItems.OrderItem = []virginOrderItem{confirmed}
	picked := virginPickOrder([]virginOrder{cancelledOrder, confirmedOrder})
	if picked == nil || picked.OrderItems.OrderItem[0].Status.Cancelled {
		t.Error("应优先选择有有效条目的订单")
	}
	if virginPickOrder(nil) != nil {
		t.Error("没有订单时应返回 nil")
	}
}

// dummyVirginMilestone 造一条最小可用的事件（给只有 routes 的场景用）。
func dummyVirginMilestone() virginMilestone {
	var entry virginMilestone
	entry.Code.Code = "RCS"
	entry.Code.Description = "Ready for Carriage at ICN"
	entry.Station.Code = "ICN"
	entry.StatusDate.Achieved = "2026-11-11 20:47:11"
	return entry
}

func virginSearchFixtureItem(t *testing.T) virginOrderItem {
	t.Helper()
	var parsed virginSearchResponse
	if err := json.Unmarshal([]byte(virginRealSearchJSON), &parsed); err != nil {
		t.Fatalf("检索夹具解析失败：%v", err)
	}
	if len(parsed.Data.Order) != 1 || len(parsed.Data.Order[0].OrderItems.OrderItem) != 1 {
		t.Fatalf("检索夹具条目数异常")
	}
	if parsed.Data.PageInfo.TotalCount != 1 {
		t.Fatalf("totalCount = %d", parsed.Data.PageInfo.TotalCount)
	}
	return parsed.Data.Order[0].OrderItems.OrderItem[0]
}

// recordMilestones 取记录里的里程碑（用测试友好的断言方式）。
func recordMilestones(t *testing.T, record map[string]any) []map[string]any {
	t.Helper()
	raw, exists := record["milestones"]
	if !exists || raw == nil {
		return nil
	}
	items, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("milestones 类型 = %T", raw)
	}
	return items
}
