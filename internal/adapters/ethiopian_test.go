package adapters

import (
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

const ethiopianFixture = `<html><body>
<div class="mb-4"><span>AWB No : </span><strong>071-63166121</strong></div>
<div class="row">
  <div class="col"><p class="atomic-heading h6">Origin</p><p class="atomic-heading h6 strong">ICN</p></div>
  <div class="col"><p class="atomic-heading h6">Destination</p><p class="atomic-heading h6 strong">YYZ</p></div>
  <div class="col"><p class="atomic-heading h6">Pieces</p><p class="atomic-heading h6 strong">121 Pcs</p></div>
  <div class="col"><p class="atomic-heading h6">Weight</p><p class="atomic-heading h6 strong">850.0 Kg </p></div>
</div>
<h2 class="shipmet-history">Flight Schedule</h2>
<div class="card flight-card">
  <div class="route-text">ICN <span>→</span> HKG</div>
  <div class="flight-meta">ET3673 • 2026-11-26</div>
  <span class="status-badge badge-delivered">Delivered</span>
</div>
<div class="card flight-card">
  <div class="route-text">HKG <span>→</span> ADD</div>
  <div class="flight-meta">ET3685 • 2026-11-26</div>
  <span class="status-badge badge-delivered">Delivered</span>
</div>
<div class="card flight-card">
  <div class="route-text">ADD <span>→</span> YYZ</div>
  <div class="flight-meta">ET552 • 2026-12-01</div>
  <span class="status-badge badge-delivered">Delivered</span>
</div>
<h2 class="shipmet-history">Shipment History</h2>
<div class="status-container">
  <strong class="status-font">Consignee/Agent notified of arrival</strong>
  <div>121/121 Pcs | 4.88 m<sup>3</sup> | 850.0 Kg | from ADD to YYZ</div>
  <strong>01-Dec-26 09:51:00</strong>
</div>
<div class="status-container">
  <strong class="status-font">Received From Flight</strong>
  <div>121/121 Pcs | 4.88 m<sup>3</sup> | 850.0 Kg | from ADD to YYZ</div>
  <strong>01-Dec-26 09:02:00</strong>
</div>
<div class="status-container">
  <strong class="status-font">Departed on Flight</strong>
  <div>121/121 Pcs | 4.88 m<sup>3</sup> | 850.0 Kg | from ICN to HKG</div>
  <strong>26-Nov-26 12:12:00</strong>
</div>
</body></html>`

func TestParseEthiopian(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(ethiopianFixture))
	if err != nil {
		t.Fatalf("解析 HTML 失败：%v", err)
	}
	records, err := ParseEthiopian(doc, "071-63166121")
	if err != nil {
		t.Fatalf("解析埃塞俄比亚航空失败：%v", err)
	}
	if len(records) != 1 {
		t.Fatalf("应出 1 条记录，实际 %d", len(records))
	}
	record := records[0]
	if record["flight_no"] != "ET3673/ET3685/ET552" {
		t.Errorf("flight_no = %v", record["flight_no"])
	}
	if record["origin"] != "ICN" || record["destination"] != "YYZ" {
		t.Errorf("route = %v -> %v", record["origin"], record["destination"])
	}
	if record["departure_time"] != "2026-11-26 12:12" {
		t.Errorf("departure_time = %v", record["departure_time"])
	}
	if record["arrival_time"] != "2026-12-01 09:02" {
		t.Errorf("arrival_time = %v", record["arrival_time"])
	}
	if record["arrival_kind"] != "实际" {
		t.Errorf("arrival_kind = %v", record["arrival_kind"])
	}
	if record["pieces"] != 121 {
		t.Errorf("pieces = %v", record["pieces"])
	}
	if record["status"] != "已交付" {
		t.Errorf("status = %v", record["status"])
	}
}

func TestParseEthiopianNotFound(t *testing.T) {
	page := `<html><body><p>No records found for AWB 071-00000000</p></body></html>`
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(page))
	if _, err := ParseEthiopian(doc, "071-00000000"); err == nil {
		t.Fatal("没有数据时应返回错误")
	}
}
