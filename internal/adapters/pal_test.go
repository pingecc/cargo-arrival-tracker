package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"arrivaltracker/internal/rules"
)

// 菲律宾航空 GetAWBTrackingRecord 的真实返回（079-36582501，2026-11-20 抓取）。
//
// 站点返回的是「二次编码」：整个 JSON 对象被序列化成字符串，再作为响应体返回，
// 所以这里保留被引号包起来的外形，用来覆盖 palDecode 的两层解码。
const palRealPayload = `{
  "Table0": [
    {"AWBStatus": "BKD", "FlightNo": "PR-403", "FlightDate": "28 Oct 2026", "Origin": "SEL", "Destination": "YTO", "Pieces": "81", "GrossWeight": "651.000"},
    {"AWBStatus": "EXE", "FlightNo": "PR-118", "FlightDate": "31 Oct 2026", "Origin": "SEL", "Destination": "YTO", "Pieces": "81", "GrossWeight": "651.000"},
    {"AWBStatus": "DEP", "FlightNo": "PR-403", "FlightDate": "28 Oct 2026", "Origin": "SEL", "Destination": "YTO", "Pieces": "81", "GrossWeight": "651.000"},
    {"AWBStatus": "RCF", "FlightNo": "PR-403", "FlightDate": "28 Oct 2026", "Origin": "SEL", "Destination": "MNL", "Pieces": "81", "GrossWeight": "651.000"},
    {"AWBStatus": "DLV", "FlightNo": "PR-118", "FlightDate": "15 Nov 2026", "Origin": "SEL", "Destination": "YTO", "Pieces": "81", "GrossWeight": "651.000"}
  ],
  "Table1": [{"AWBNo": "36582501", "ReferenceNumber": "20261020054059470"}],
  "Table2": [{"AWBNo": "36582501", "AWBStatus": "11"}],
  "Table3": [
    {"Action": "BKD", "Station": "ICN", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:50", "ActualPieces": "81"},
    {"Action": "BKD", "Station": "MNL", "FlightNo": "PR-118", "ETD": "19:30 31 Oct 26", "ETA": "23:10 31 Oct 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "31 Oct 26 04:10", "ActualArrivalTime": "30 Oct 26 19:00", "ActualPieces": "81"},
    {"Action": "EXE", "Station": "ICN", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26", "ActualArrivalTime": "28 Oct 26", "ActualPieces": "81"},
    {"Action": "RCS", "Station": "ICN", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:50", "ActualPieces": "81"},
    {"Action": "MAN", "Station": "ICN", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:50", "ActualPieces": "81"},
    {"Action": "ARR", "Station": "MNL", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:30", "ActualPieces": "81"},
    {"Action": "RCF", "Station": "MNL", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:30", "ActualPieces": "81"},
    {"Action": "PRE", "Station": "MNL", "FlightNo": "PR-118", "ETD": "20:10 15 Nov 26", "ETA": "23:00 15 Nov 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "15 Nov 26 20:10", "ActualArrivalTime": "15 Nov 26 23:00", "ActualPieces": "81"},
    {"Action": "MAN", "Station": "MNL", "FlightNo": "PR-118", "ETD": "20:10 15 Nov 26", "ETA": "23:00 15 Nov 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "15 Nov 26 20:10", "ActualArrivalTime": "15 Nov 26 23:00", "ActualPieces": "81"},
    {"Action": "DEP", "Station": "MNL", "FlightNo": "PR-118", "ETD": "20:10 15 Nov 26", "ETA": "23:00 15 Nov 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "15 Nov 26 21:07", "ActualArrivalTime": "15 Nov 26 23:00", "ActualPieces": "81"},
    {"Action": "RCF", "Station": "YYZ", "FlightNo": "PR-118", "ETD": "20:10 15 Nov 26", "ETA": "23:00 15 Nov 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "15 Nov 26 21:07", "ActualArrivalTime": "15 Nov 26 22:37", "ActualPieces": "81"},
    {"Action": "DLV", "Station": "YYZ", "FlightNo": "PR-118", "ETD": "20:10 15 Nov 26", "ETA": "23:00 15 Nov 26", "Origin": "MNL", "Destination": "YYZ", "ActualDepTime": "15 Nov 26 21:07", "ActualArrivalTime": "15 Nov 26 22:37", "ActualPieces": "81"},
    {"Action": "DEP", "Station": "ICN", "FlightNo": "PR-403", "ETD": "20:30 28 Oct 26", "ETA": "23:50 28 Oct 26", "Origin": "ICN", "Destination": "MNL", "ActualDepTime": "28 Oct 26 20:30", "ActualArrivalTime": "28 Oct 26 23:50", "ActualPieces": "81"}
  ],
  "Table4": [{"LyingDetail": ""}]
}`

// 站点实际返回的外形：把上面的对象再包一层字符串。
func palDoubleEncoded(t *testing.T, payload string) string {
	t.Helper()
	compacted := strings.Join(strings.Fields(payload), " ")
	encoded, err := json.Marshal(compacted)
	if err != nil {
		t.Fatalf("构造夹具失败：%v", err)
	}
	return string(encoded)
}

func TestPALDecodeDoubleEncoded(t *testing.T) {
	payload, err := palDecode(palDoubleEncoded(t, palRealPayload))
	if err != nil {
		t.Fatalf("palDecode 失败：%v", err)
	}
	if got := len(anyvalRawList(payload["Table3"])); got != 13 {
		t.Fatalf("Table3 行数 = %d，期望 13", got)
	}
}

func TestPALBuildRecordsRealShipment(t *testing.T) {
	payload, err := palDecode(palDoubleEncoded(t, palRealPayload))
	if err != nil {
		t.Fatalf("palDecode 失败：%v", err)
	}
	records := palBuildRecords(payload)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got := record["flight_no"]; got != "PR-403/PR-118" {
		t.Errorf("flight_no = %v，期望 PR-403/PR-118", got)
	}
	if got := record["origin"]; got != "ICN" {
		t.Errorf("origin = %v，期望 ICN（订舱口径 SEL 不能当航段起点）", got)
	}
	if got := record["destination"]; got != "YYZ" {
		t.Errorf("destination = %v，期望 YYZ", got)
	}
	if got := record["departure_time"]; got != "2026-10-28 20:30" {
		t.Errorf("departure_time = %v，期望 2026-10-28 20:30", got)
	}
	if got := record["arrival_time"]; got != "2026-11-15 22:37" {
		t.Errorf("arrival_time = %v，期望最后一段实际到达 2026-11-15 22:37", got)
	}
	if got := record["arrival_kind"]; got != "实际" {
		t.Errorf("arrival_kind = %v，期望 实际", got)
	}
	if got := record["status"]; got != "已交付" {
		t.Errorf("status = %v，期望 已交付（最后一条 DLV）", got)
	}
	pieces, ok := record["pieces"].(*int)
	if !ok || pieces == nil || *pieces != 81 {
		t.Errorf("pieces = %v，期望 81", record["pieces"])
	}
	milestones, ok := record["milestones"].([]map[string]any)
	if !ok || len(milestones) == 0 {
		t.Fatalf("milestones 缺失")
	}
	// 时间必须按先后排序，且第一条是 10-28 的起飞前节点
	first := milestones[0]
	if !strings.HasPrefix(first["time"].(string), "2026-10-28") {
		t.Errorf("首条里程碑时间 = %v，期望 2026-10-28", first["time"])
	}
	for index := 1; index < len(milestones); index++ {
		previous := milestones[index-1]["time"].(string)
		current := milestones[index]["time"].(string)
		if previous > current {
			t.Errorf("里程碑未按时间排序：%s 在 %s 之前", previous, current)
		}
	}
}

func TestPALBuildRecordsEmptyPayload(t *testing.T) {
	if records := palBuildRecords(nil); records != nil {
		t.Fatalf("空数据应返回 nil，实际 %v", records)
	}
	if records := palBuildRecords(map[string]any{"Table0": []any{}}); records != nil {
		t.Fatalf("无节点应返回 nil，实际 %v", records)
	}
}

func TestPALFetchRejectsBadAWB(t *testing.T) {
	adapter := NewPALAdapter()
	rule := &rules.Rule{Code: "079"}
	if _, err := adapter.Fetch(context.Background(), rule, "079-123"); err == nil {
		t.Fatal("短运单号应报错")
	}
}

func TestPALFetchNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("AWBNo"); got != "12345678" {
			t.Errorf("AWBNo = %s，期望 12345678", got)
		}
		if got := r.URL.Query().Get("CarrierCode"); got != "079" {
			t.Errorf("CarrierCode = %s，期望 079", got)
		}
		_, _ = w.Write([]byte("null"))
	}))
	defer server.Close()

	adapter := NewPALAdapter()
	rule := &rules.Rule{Code: "079", Request: map[string]any{"api": server.URL}}
	_, err := adapter.Fetch(context.Background(), rule, "079-12345678")
	if err == nil {
		t.Fatal("无数据时应报错")
	}
	if !strings.Contains(err.Error(), "未查询到") {
		t.Fatalf("错误信息应包含「未查询到」，实际：%v", err)
	}
}

func TestPALFetchParsesRecords(t *testing.T) {
	body := palDoubleEncoded(t, palRealPayload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	adapter := NewPALAdapter()
	rule := &rules.Rule{Code: "079", Request: map[string]any{"api": server.URL}}
	result, err := adapter.Fetch(context.Background(), rule, "079-36582501")
	if err != nil {
		t.Fatalf("Fetch 失败：%v", err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(result.Records))
	}
	if got := result.Records[0]["arrival_time"]; got != "2026-11-15 22:37" {
		t.Errorf("arrival_time = %v", got)
	}
	if !strings.Contains(result.URL, "AWBNo=36582501") {
		t.Errorf("来源链接缺少 AWBNo：%s", result.URL)
	}
}

// anyvalRawList 是 anyval.RawList 的测试内联版（避免测试文件再引一个包）。
func anyvalRawList(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

// 规则里写 verify=false 时跳过证书校验（个别货站证书链不完整，服务器上会报
// x509: certificate signed by unknown authority）。
func TestPALFetchVerifySwitch(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("null"))
	}))
	defer server.Close()

	adapter := NewPALAdapter()
	// verify=false：自签证书也能发出去（返回「未查询到」而不是证书错误）
	relaxed := &rules.Rule{Code: "079", Request: map[string]any{"api": server.URL, "verify": false}}
	if _, err := adapter.Fetch(context.Background(), relaxed, "079-36582501"); err == nil ||
		strings.Contains(err.Error(), "certificate") {
		t.Fatalf("verify=false 时不该报证书错误，实际：%v", err)
	}

	// 不写 verify：默认校验证书，应报证书错误
	strict := &rules.Rule{Code: "079", Request: map[string]any{"api": server.URL}}
	if _, err := adapter.Fetch(context.Background(), strict, "079-36582501"); err == nil ||
		!strings.Contains(err.Error(), "certificate") {
		t.Fatalf("默认应校验证书，实际：%v", err)
	}
}
