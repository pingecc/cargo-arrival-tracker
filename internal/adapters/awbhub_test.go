package adapters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"arrivaltracker/internal/rules"
)

const awbhubFixture = `<!doctype html><html lang="zh-CN"><body>
<table data-slot="table">
  <caption>按路线、时刻、货量和状态对比每个实际运输航班</caption>
  <thead><tr>
    <th>航班</th><th>路线</th><th>起飞时间</th><th>到达时间</th><th>飞行时长</th><th>货量分配</th><th>状态</th>
  </tr></thead>
  <tbody>
    <tr><td colspan="7"><div><span>01</span><strong>运输段 1</strong><small>CAN → IST</small></div></td></tr>
    <tr>
      <td>TK6577 FLIGHT</td>
      <td>CAN 广州 IST 伊斯坦布尔</td>
      <td>ATD 2026-11-13 · 15:01 ETD 2026-11-13 · 05:05 STD 2026年11月13日</td>
      <td>ATA 2026-11-13 · 20:52 ETA 2026-11-13 · 11:45</td>
      <td>10小时 51分 实际</td>
      <td>计划装载 6 件 · 171 kg · 1.44 m³</td>
      <td>Received at IST 事件 4</td>
    </tr>
    <tr><td colspan="7"><div><span>02</span><strong>运输段 2</strong><small>IST → YYZ</small></div></td></tr>
    <tr>
      <td>TK0287 FLIGHT</td>
      <td>IST 伊斯坦布尔 YYZ 多伦多</td>
      <td>ATD 2026-11-14 · 18:29 ETD 2026-11-14 · 18:05 STD 2026年11月14日</td>
      <td>ATA 2026-11-14 · 20:46 ETA 2026-11-14 · 21:00</td>
      <td>10小时 17分 实际</td>
      <td>计划装载 6 件 · 171 kg · 1.44 m³</td>
      <td>Delivered at YYZ 事件 6</td>
    </tr>
  </tbody>
</table>
<p>6 件 / 171 kg / 1.44 m³</p>
<p>已交付</p>
</body></html>`

func TestParseAWBHub(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(awbhubFixture))
	if err != nil {
		t.Fatalf("解析 HTML 失败：%v", err)
	}
	records, found, err := ParseAWBHub(doc, awbhubFixture)
	if err != nil {
		t.Fatalf("解析 AWBHub 失败：%v", err)
	}
	if !found || len(records) != 1 {
		t.Fatalf("found=%v records=%d", found, len(records))
	}
	record := records[0]
	if record["flight_no"] != "TK6577/TK0287" {
		t.Errorf("flight_no = %v", record["flight_no"])
	}
	if record["origin"] != "CAN" || record["destination"] != "YYZ" {
		t.Errorf("route = %v -> %v", record["origin"], record["destination"])
	}
	if record["departure_time"] != "2026-11-13 15:01" {
		t.Errorf("departure_time = %v", record["departure_time"])
	}
	if record["arrival_time"] != "2026-11-14 20:46" {
		t.Errorf("arrival_time = %v", record["arrival_time"])
	}
	if record["arrival_kind"] != "实际" {
		t.Errorf("arrival_kind = %v", record["arrival_kind"])
	}
	if record["status"] != "已交付" {
		t.Errorf("status = %v", record["status"])
	}
	if record["pieces"] != 6 {
		t.Errorf("pieces = %v", record["pieces"])
	}
}

func TestParseAWBHubIgnoresScriptTemplates(t *testing.T) {
	// Next.js 会把模板文案塞进 <script>，其中可能包含「未找到」字样，不能据此判定无数据
	page := strings.Replace(awbhubFixture, "</body>",
		`<script>self.__next_f.push([1,"no data template: 未找到该运单"])</script></body>`, 1)
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(page))
	records, found, err := ParseAWBHub(doc, page)
	if err != nil || !found || len(records) != 1 {
		t.Fatalf("不应被 script 模板误判：found=%v records=%d err=%v", found, len(records), err)
	}
}

func TestParseAWBHubBatchesAndShortDates(t *testing.T) {
	page := `<html><body>
<table>
  <thead><tr><th>航班</th><th>路线</th><th>起飞时间</th><th>到达时间</th><th>飞行时长</th><th>货量分配</th><th>状态</th></tr></thead>
  <tbody>
    <tr><td>AC008 FLIGHT</td><td>HKG 香港 YVR 温哥华</td>
        <td>ATD 11月20日 · 11:04 STD 2026年11月20日</td><td>—</td><td>—</td>
        <td>计划装载 74 件 · 817 kg</td><td>Departed from HKG</td></tr>
    <tr><td>AC122 FLIGHT 批次 1/2</td><td>YVR 温哥华 YYZ 多伦多</td>
        <td>ATD 11月20日 · 19:43 STD 2026年11月20日</td><td>—</td><td>—</td>
        <td>计划装载 14 件</td><td>FBW at YYZ</td></tr>
    <tr><td>AC114 FLIGHT 批次 2/2</td><td>YVR 温哥华 YYZ 多伦多</td>
        <td>ATD 11月20日 · 14:10 STD 2026年11月20日</td><td>—</td><td>—</td>
        <td>计划装载 60 件</td><td>FBW at YYZ</td></tr>
  </tbody>
</table>
<p>74 件 / 817 kg</p><p>已到目的站</p>
</body></html>`

	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(page))
	records, found, err := ParseAWBHub(doc, page)
	if err != nil || !found {
		t.Fatalf("解析失败：found=%v err=%v", found, err)
	}
	if len(records) != 2 {
		t.Fatalf("分批应出 2 条记录，实际 %d：%+v", len(records), records)
	}
	if records[0]["flight_no"] != "AC008/AC122" || records[1]["flight_no"] != "AC008/AC114" {
		t.Fatalf("分批航班号 = %v / %v", records[0]["flight_no"], records[1]["flight_no"])
	}
	if records[0]["batch_label"] != "1/2" || records[1]["batch_label"] != "2/2" {
		t.Fatalf("批次标签 = %v / %v", records[0]["batch_label"], records[1]["batch_label"])
	}
	if records[0]["pieces"] != 14 || records[1]["pieces"] != 60 {
		t.Fatalf("分批件数 = %v / %v", records[0]["pieces"], records[1]["pieces"])
	}
	departure := records[0]["departure_time"].(string)
	if !strings.Contains(departure, "11-20 11:04") {
		t.Fatalf("短日期起飞时间 = %q", departure)
	}
	if records[0]["status"] != "已交付" {
		t.Fatalf("状态 = %v", records[0]["status"])
	}
}

func TestParseAWBHubEmptyShell(t *testing.T) {
	// AWBHub 对没有数据的运单会返回一个空壳页（正文为空），应判定为「没有数据」
	page := `<html><body></body></html>`
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(page))
	records, found, err := ParseAWBHub(doc, page)
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if found || len(records) != 0 {
		t.Fatalf("空壳页应视为没有数据：found=%v records=%d", found, len(records))
	}
}

func TestParseAWBHubNotFound(t *testing.T) {
	page := `<html><body><h1>没有找到该运单</h1></body></html>`
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(page))
	records, found, err := ParseAWBHub(doc, page)
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if found || len(records) != 0 {
		t.Fatalf("没有数据时 found=%v records=%d", found, len(records))
	}
}

func TestAWBHubAdapterFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/zh-cn/track/235-99368544" {
			http.NotFound(writer, request)
			return
		}
		_, _ = writer.Write([]byte(awbhubFixture))
	}))
	defer server.Close()

	previous := awbhubBaseURL
	awbhubBaseURL = server.URL
	defer func() { awbhubBaseURL = previous }()

	adapter := NewAWBHubAdapter()
	result, err := adapter.Fetch(context.Background(), &rules.Rule{Code: "235", Name: "土耳其航空货运"}, "235-99368544")
	if err != nil {
		t.Fatalf("抓取失败：%v", err)
	}
	if len(result.Records) != 1 || result.URL == "" {
		t.Fatalf("结果异常：%+v", result)
	}

	if _, err := adapter.Fetch(context.Background(), &rules.Rule{Code: "235"}, "235-00000000"); err == nil {
		t.Fatal("404 时应当返回错误")
	}
}

// 2026-12-24 AWBHub 改版后的真实行：日期是「12月23日」，目的地还没到所以
// 到达时间是「—」，状态列是航司事件文案（CIE at YVR / Departed from YVR）。
func TestAWBHubNewFlightRows(t *testing.T) {
	rows := [][]string{
		{"AC008 FLIGHT", "HKG 香港 YVR 温哥华", "ATD 12月23日 · 11:13 STD 2026年12月23日", "—", "—", "计划装载 27 件 · 660 kg 已起飞 — 已到达 —", "CIE at YVR 事件 7"},
		{"AC112 FLIGHT 当前运输段", "YVR 温哥华 YYZ 多伦多", "ATD 12月23日 · 12:45 STD 2026年12月23日", "—", "—", "计划装载 27 件 · 660 kg 已起飞 — 已到达 —", "Departed from YVR 事件 2"},
	}
	legs := awbhubParseRows(rows)
	if len(legs) != 2 {
		t.Fatalf("应解析出 2 段航班，实际 %d", len(legs))
	}
	records := awbhubBuildRecord(legs, "HKG YYZ 27 件 / 660 kg 运输途中 已完成 运输中 计划中")
	if len(records) != 1 {
		t.Fatalf("应合并成 1 条记录，实际 %d: %+v", len(records), records)
	}
	record := records[0]
	if record["flight_no"] != "AC008/AC112" {
		t.Errorf("flight_no = %v", record["flight_no"])
	}
	if record["origin"] != "HKG" || record["destination"] != "YYZ" {
		t.Errorf("route = %v -> %v", record["origin"], record["destination"])
	}
	if departure, _ := record["departure_time"].(string); !strings.Contains(departure, "-12-23 11:13") {
		t.Errorf("departure_time = %q", departure)
	}
	if arrival, _ := record["arrival_time"].(string); arrival != "" {
		t.Errorf("最终目的站还没到，arrival_time 应为空，实际 %q", arrival)
	}
	if record["pieces"] != 27 {
		t.Errorf("pieces = %v", record["pieces"])
	}
	if record["status"] != "运输中" {
		t.Errorf("status = %v", record["status"])
	}
}
