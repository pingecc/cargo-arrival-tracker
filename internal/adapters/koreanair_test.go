package adapters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const koreanAirPageHTML = `<html><script>
drupalSettings = {"session_id": "abc,DEF1234567890123456789012345678901234",
                  "region": "China", "user_type": "GUEST", "language": "EN"};
</script></html>`

// 单票两程：HKG->ICN->YYZ，两段都已实际起降。
const koreanAirSingleJSON = `{
  "payLoad": [{
    "awbPrefix": "180", "awbDocNo": "65685314",
    "origin": "HKG", "destination": "YYZ", "pieces": 47,
    "shipmentStatus": "Consignee Notified",
    "transportPlanDetails": [
      {"eventCode": "RCS", "arpCode": "HKG",
       "plannedDetail": [{"eventDate": "11 Nov 2026 13:45:00"}]}
    ],
    "fltDetails": [
      {"fltDetail": {"carCode": "KE", "fltNo": "8314"},
       "origin": "HKG", "destination": "ICN", "pieces": 47, "routeNo": "0",
       "depDate": "10 Nov 2026 03:35", "arrvlDate": "10 Nov 2026 07:50",
       "estimatedArrvlDate": "10 Nov 2026 07:36",
       "actualDepDate": "10 Nov 2026 03:16", "actualArrvlDate": "10 Nov 2026 07:41"},
      {"fltDetail": {"carCode": "KE", "fltNo": "0077"},
       "origin": "ICN", "destination": "YYZ", "pieces": 47, "routeNo": "0",
       "depDate": "10 Nov 2026 12:05", "arrvlDate": "10 Nov 2026 17:55",
       "estimatedArrvlDate": "10 Nov 2026 15:51",
       "actualDepDate": "10 Nov 2026 11:59", "actualArrvlDate": "10 Nov 2026 16:03"}
    ]
  }],
  "messages": [{"type": "INFO", "code": "IET600", "text": "No temperature history details available."}]
}`

// 分批：同一票 41 件 + 6 件，走同一航线的两趟航班。
const koreanAirSplitJSON = `{
  "payLoad": [{
    "awbPrefix": "180", "awbDocNo": "65685314",
    "origin": "HKG", "destination": "YYZ", "pieces": 47,
    "shipmentStatus": "Consignee Notified",
    "fltDetails": [
      {"fltDetail": {"carCode": "KE", "fltNo": "8314"},
       "origin": "HKG", "destination": "ICN", "pieces": 47, "routeNo": "0",
       "depDate": "11 Nov 2026 17:45", "arrvlDate": "11 Nov 2026 22:10",
       "actualDepDate": "11 Nov 2026 17:24", "actualArrvlDate": "11 Nov 2026 21:45"},
      {"fltDetail": {"carCode": "KE", "fltNo": "0077"},
       "origin": "ICN", "destination": "YYZ", "pieces": 41, "routeNo": "0",
       "depDate": "12 Nov 2026 10:20", "arrvlDate": "12 Nov 2026 09:20",
       "estimatedArrvlDate": "12 Nov 2026 09:20",
       "actualDepDate": "12 Nov 2026 10:25", "actualArrvlDate": "12 Nov 2026 09:19"},
      {"fltDetail": {"carCode": "KE", "fltNo": "0077"},
       "origin": "ICN", "destination": "YYZ", "pieces": 6, "routeNo": "0",
       "depDate": "13 Nov 2026 10:20", "arrvlDate": "13 Nov 2026 09:20",
       "estimatedArrvlDate": "13 Nov 2026 09:18",
       "actualDepDate": "13 Nov 2026 10:28"}
    ]
  }]
}`

func TestKoreanAirSingleShipment(t *testing.T) {
	body := mustJSON(t, koreanAirSingleJSON)
	shipment := koreanAirFirstShipment(body)
	if shipment == nil {
		t.Fatal("未取到运单")
	}
	records := buildKoreanAirRecords(shipment)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d", len(records))
	}
	record := records[0]
	checks := map[string]string{
		"origin":         "HKG",
		"destination":    "YYZ",
		"departure_time": "2026-11-10 03:16",
		"arrival_time":   "2026-11-10 16:03",
		"arrival_kind":   "实际",
		"flight_no":      "KE8314/KE0077",
		"status":         "已通知收货人",
		"batch_label":    "",
	}
	for key, want := range checks {
		if got := recordString(record, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := recordInt(record, "pieces"); got != 47 {
		t.Errorf("pieces = %d", got)
	}
}

func TestKoreanAirSplitShipment(t *testing.T) {
	body := mustJSON(t, koreanAirSplitJSON)
	records := buildKoreanAirRecords(koreanAirFirstShipment(body))
	if len(records) != 2 {
		t.Fatalf("分批运单应拆成 2 趟航班，实际 %d", len(records))
	}
	first, second := records[0], records[1]

	if got := recordString(first, "departure_time"); got != "2026-11-11 17:24" {
		t.Errorf("first departure = %q（两批都应从 HKG 起飞）", got)
	}
	if got := recordString(second, "departure_time"); got != "2026-11-11 17:24" {
		t.Errorf("second departure = %q", got)
	}
	if got := recordString(first, "arrival_time"); got != "2026-11-12 09:19" {
		t.Errorf("first arrival = %q", got)
	}
	if got := recordString(second, "arrival_time"); got != "2026-11-13 09:18" {
		t.Errorf("second arrival = %q", got)
	}
	if got := recordString(first, "arrival_kind"); got != "实际" {
		t.Errorf("first kind = %q", got)
	}
	if got := recordString(second, "arrival_kind"); got != "预计" {
		t.Errorf("second kind = %q", got)
	}
	if got := recordString(first, "batch_label"); got != "1/2" {
		t.Errorf("first batch_label = %q", got)
	}
	if got := recordString(second, "batch_label"); got != "2/2" {
		t.Errorf("second batch_label = %q", got)
	}
	if got := recordInt(first, "pieces"); got != 41 {
		t.Errorf("first pieces = %d", got)
	}
	if got := recordInt(second, "pieces"); got != 6 {
		t.Errorf("second pieces = %d", got)
	}
	if got := recordString(first, "status"); got != "已通知收货人" {
		t.Errorf("first status = %q", got)
	}
	if got := recordString(second, "status"); got != "运输中" {
		t.Errorf("second status = %q", got)
	}
}

func TestKoreanAirArrivalKindPriority(t *testing.T) {
	build := func(extra string) map[string]any {
		leg := `{"fltDetail": {"carCode": "KE", "fltNo": "0077"},
			"origin": "ICN", "destination": "YYZ", "pieces": 1,
			"depDate": "12 Nov 2026 10:20", "arrvlDate": "12 Nov 2026 09:20"` + extra + `}`
		shipment := mustJSON(t, `{"origin": "HKG", "destination": "YYZ", "fltDetails": [`+leg+`]}`)
		records := buildKoreanAirRecords(shipment)
		if len(records) != 1 {
			t.Fatalf("记录数 = %d", len(records))
		}
		return records[0]
	}

	actual := build(`, "estimatedArrvlDate": "12 Nov 2026 09:30", "actualArrvlDate": "12 Nov 2026 09:19"`)
	if got := recordString(actual, "arrival_time"); got != "2026-11-12 09:19" {
		t.Errorf("actual arrival = %q", got)
	}
	if got := recordString(actual, "arrival_kind"); got != "实际" {
		t.Errorf("actual kind = %q", got)
	}

	estimated := build(`, "estimatedArrvlDate": "12 Nov 2026 09:18"`)
	if got := recordString(estimated, "arrival_time"); got != "2026-11-12 09:18" {
		t.Errorf("estimated arrival = %q", got)
	}
	if got := recordString(estimated, "arrival_kind"); got != "预计" {
		t.Errorf("estimated kind = %q", got)
	}

	scheduled := build("")
	if got := recordString(scheduled, "arrival_time"); got != "2026-11-12 09:20" {
		t.Errorf("scheduled arrival = %q", got)
	}
	if got := recordString(scheduled, "arrival_kind"); got != "计划" {
		t.Errorf("scheduled kind = %q", got)
	}
}

func TestKoreanAirSplitBatchesBySegment(t *testing.T) {
	legs := []map[string]any{
		{"origin": "HKG", "destination": "ICN", "fltDetail": map[string]any{"fltNo": "8314"}},
		{"origin": "ICN", "destination": "YYZ", "fltDetail": map[string]any{"fltNo": "0077"}},
		{"origin": "ICN", "destination": "YYZ", "fltDetail": map[string]any{"fltNo": "0077"}},
	}
	batches, splitAt := koreanAirSplitBatches(legs)
	if len(batches) != 2 {
		t.Fatalf("批次数 = %d", len(batches))
	}
	if len(batches[0]) != 2 || len(batches[1]) != 2 {
		t.Fatalf("每批应含两程：%d / %d", len(batches[0]), len(batches[1]))
	}
	if batches[1][0]["origin"] != "HKG" {
		t.Fatal("只出现一次的航段应被所有批次复用")
	}
	if splitAt != 1 {
		t.Fatalf("拆批航段下标 = %d，期望 1（ICN-YYZ 出现两条）", splitAt)
	}
}

// TestKoreanAirSplitOnFirstLeg 180-60538052 用户反馈：头程 PVG-ICN 分批
// （KE0316 14 件 + KE0886 4 件），二程 ICN-YYZ 复用同一趟 KE0285（18 件）。
// 件数必须按各批头程算（14/4，合计 18），不能每批都取二程的整票 18 件。
func TestKoreanAirSplitOnFirstLeg(t *testing.T) {
	body := mustJSON(t, `{
	  "payLoad": [{
	    "awbPrefix": "180", "awbDocNo": "60538052",
	    "origin": "PVG", "destination": "YYZ", "pieces": 18,
	    "fltDetails": [
	      {"fltDetail": {"carCode": "KE", "fltNo": "0316"},
	       "origin": "PVG", "destination": "ICN", "pieces": 14, "routeNo": "0",
	       "actualDepDate": "25 Dec 2026 03:05", "actualArrvlDate": "25 Dec 2026 06:10"},
	      {"fltDetail": {"carCode": "KE", "fltNo": "0886"},
	       "origin": "PVG", "destination": "ICN", "pieces": 4, "routeNo": "0",
	       "actualDepDate": "25 Dec 2026 13:35", "actualArrvlDate": "25 Dec 2026 16:38"},
	      {"fltDetail": {"carCode": "KE", "fltNo": "0285"},
	       "origin": "ICN", "destination": "YYZ", "pieces": 18, "routeNo": "0",
	       "depDate": "25 Dec 2026 23:40", "arrvlDate": "26 Dec 2026 05:05"}
	    ]
	  }]
	}`)
	records := buildKoreanAirRecords(koreanAirFirstShipment(body))
	if len(records) != 2 {
		t.Fatalf("应按头程拆成 2 批，实际 %d", len(records))
	}
	first, second := records[0], records[1]
	if got := recordInt(first, "pieces"); got != 14 {
		t.Errorf("第一批件数 = %d，期望 14（本批头程 KE0316）", got)
	}
	if got := recordInt(second, "pieces"); got != 4 {
		t.Errorf("第二批件数 = %d，期望 4（本批头程 KE0886）", got)
	}
	if got := recordString(first, "flight_no"); got != "KE0316/KE0285" {
		t.Errorf("第一批航班 = %q", got)
	}
	if got := recordString(second, "flight_no"); got != "KE0886/KE0285" {
		t.Errorf("第二批航班 = %q", got)
	}
	// 二程是共享航段：两批的到达时间都取 KE0285 的计划到达。
	for index, record := range records {
		if got := recordString(record, "arrival_time"); got != "2026-12-26 05:05" {
			t.Errorf("第 %d 批到达 = %q，期望 KE0285 的 2026-12-26 05:05", index+1, got)
		}
	}
}

func TestKoreanAirSplitBatchesByRouteNo(t *testing.T) {
	legs := []map[string]any{
		{"origin": "HKG", "destination": "ICN", "routeNo": "0"},
		{"origin": "HKG", "destination": "ICN", "routeNo": "1"},
	}
	if batches, _ := koreanAirSplitBatches(legs); len(batches) != 2 {
		t.Fatalf("按 routeNo 应拆成 2 批，实际 %d", len(batches))
	}
}

func TestKoreanAirDateTimeFormats(t *testing.T) {
	cases := map[string]string{
		"11 Nov 2026 17:24": "2026-11-11 17:24",
		"1311260000000730":  "2026-11-13 07:30",
		"1311260830":        "2026-11-13 08:30",
		"131126":            "2026-11-13",
		"":                  "",
	}
	for input, want := range cases {
		if got := koreanAirDateTime(input); got != want {
			t.Errorf("koreanAirDateTime(%q) = %q, want %q", input, got, want)
		}
	}
	if got := koreanAirDateTime(nil); got != "" {
		t.Errorf("nil = %q", got)
	}
}

func TestKoreanAirStatusLabel(t *testing.T) {
	cases := map[string]string{
		"Cargo Delivered":    "已交付",
		"cargo arrived":      "已落地",
		"Consignee Notified": "已通知收货人",
		"In Transit":         "运输中",
		"Something New":      "Something New",
		"":                   "",
	}
	for input, want := range cases {
		if got := koreanAirStatusLabel(input); got != want {
			t.Errorf("statusLabel(%q) = %q, want %q", input, got, want)
		}
	}
	if got := koreanAirStatusLabel(nil); got != "" {
		t.Errorf("nil = %q", got)
	}
}

func TestKoreanAirParseSettings(t *testing.T) {
	html := `<script>{"session_id":"a,b","region":"Korea","user_type":"GUEST","language":"EN"}</script>`
	settings := parseKoreanAirSettings(html)
	if settings["session_id"] != "a,b" || settings["region"] != "Korea" ||
		settings["user_type"] != "GUEST" || settings["language"] != "EN" {
		t.Fatalf("settings = %v", settings)
	}
}

// TestKoreanAirFetchFlow 用本地 HTTP 服务模拟「取页面建会话 + 调接口」全流程。
func TestKoreanAirFetchFlow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/tracking"):
			http.SetCookie(writer, &http.Cookie{
				Name: "Authorization", Value: "eyJhbGciOiJIUzUxMiJ9.payload.sig", Path: "/",
			})
			writer.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = writer.Write([]byte(koreanAirPageHTML))
		case strings.HasSuffix(request.URL.Path, "/trackawb"):
			if got := request.Header.Get("Authorization"); !strings.HasPrefix(got, "Bearer ") {
				writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(koreanAirSingleJSON))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	adapter := NewKoreanAirAdapter()
	adapter.minInterval = 0
	rule := rule("180", "大韩航空货运", "koreanair", map[string]any{
		"page_url": server.URL + "/tracking",
		"api_url":  server.URL + "/trackawb",
	})
	result, err := adapter.Fetch(context.Background(), rule, "180-65685314")
	if err != nil {
		t.Fatalf("查询失败：%v", err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("记录数 = %d", len(result.Records))
	}
	if got := recordString(result.Records[0], "arrival_time"); got != "2026-11-10 16:03" {
		t.Fatalf("arrival_time = %q", got)
	}
	if !strings.Contains(result.HTML, "ke-result") {
		t.Fatal("调试 HTML 缺失")
	}
}

func TestKoreanAirFetchBusinessError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/tracking") {
			http.SetCookie(writer, &http.Cookie{Name: "Authorization", Value: "jwt", Path: "/"})
			_, _ = writer.Write([]byte(koreanAirPageHTML))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"payLoad": [{"awbPrefix": "180", "awbDocNo": "65698940",
			"bookingMessages": [{"type": "ERROR", "code": "EIC508",
			                     "text": "Non-standard AWB number."}]}]}`))
	}))
	defer server.Close()

	adapter := NewKoreanAirAdapter()
	adapter.minInterval = 0
	rule := rule("180", "大韩航空货运", "koreanair", map[string]any{
		"page_url": server.URL + "/tracking",
		"api_url":  server.URL + "/trackawb",
	})
	_, err := adapter.Fetch(context.Background(), rule, "180-65698940")
	if err == nil || !strings.Contains(err.Error(), "Non-standard AWB number") {
		t.Fatalf("应报业务错误，实际：%v", err)
	}
}
