package parser

import (
	"strings"
	"testing"
	"time"
)

const tableHTML = `
<html><body>
<table id="flight-table">
  <thead><tr><th>航班号</th><th>起飞站</th><th>起飞</th><th>目的站</th><th>落地</th><th>状态</th></tr></thead>
  <tbody>
    <tr><td>CA101</td><td>PVG</td><td>13NOV2026 08:30</td><td>FRA</td><td>13NOV2026 14:05</td><td>已起飞</td></tr>
    <tr><td>CA102</td><td>FRA</td><td>13NOV2026 18:00</td><td>JFK</td><td>14NOV2026 01:10</td><td>运输中</td></tr>
  </tbody>
</table>
</body></html>
`

func tableRule() map[string]any {
	return map[string]any{
		"type": "table",
		"table": map[string]any{
			"row_selector": "#flight-table tbody tr",
			"take":         "last",
			"columns": map[string]any{
				"flight_no":      "td:nth-child(1)",
				"origin":         "td:nth-child(2)",
				"departure_time": "td:nth-child(3)",
				"destination":    "td:nth-child(4)",
				"arrival_time":   "td:nth-child(5)",
				"status":         "td:nth-child(6)",
			},
		},
	}
}

func testNow() time.Time {
	return time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local)
}

func TestExtractTableLastLeg(t *testing.T) {
	fields, err := ExtractFields(tableHTML, tableRule(), testNow())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	expected := map[string]string{
		"flight_no":      "CA102",
		"origin":         "FRA",
		"destination":    "JFK",
		"departure_time": "2026-11-13 18:00",
		"arrival_time":   "2026-11-14 01:10",
		"status":         "运输中",
	}
	for key, want := range expected {
		if fields[key] != want {
			t.Errorf("%s = %q, want %q", key, fields[key], want)
		}
	}
}

func TestExtractTableMaxArrival(t *testing.T) {
	rule := tableRule()
	table := rule["table"].(map[string]any)
	table["take"] = "max_arrival"
	fields, err := ExtractFields(tableHTML, rule, testNow())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if fields["arrival_time"] != "2026-11-14 01:10" {
		t.Fatalf("arrival_time = %q", fields["arrival_time"])
	}
}

func TestExtractRegex(t *testing.T) {
	rule := map[string]any{
		"type": "regex",
		"fields": map[string]any{
			"flight_no":    `航班\s*[:：]\s*([A-Z0-9]+)`,
			"arrival_time": `落地时间\s*[:：]\s*(?P<value>[0-9A-Za-z:：/\- ]+)`,
			"status":       `状态\s*[:：]\s*(\S+)`,
		},
	}
	page := "<div>航班：CA981<br>落地时间：2026-11-13 18:20<br>状态：已落地</div>"
	fields, err := ExtractFields(page, rule, testNow())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if fields["flight_no"] != "CA981" {
		t.Errorf("flight_no = %q", fields["flight_no"])
	}
	if fields["arrival_time"] != "2026-11-13 18:20" {
		t.Errorf("arrival_time = %q", fields["arrival_time"])
	}
	if fields["status"] != "已落地" {
		t.Errorf("status = %q", fields["status"])
	}
}

func TestExtractRequiresArrival(t *testing.T) {
	page := `<table><tbody><tr><td>CA101</td><td>PVG</td><td>13NOV2026 08:30</td></tr></tbody></table>`
	rule := map[string]any{
		"type": "table",
		"table": map[string]any{
			"row_selector": "tbody tr",
			"columns": map[string]any{
				"flight_no":      "td:nth-child(1)",
				"departure_time": "td:nth-child(3)",
			},
		},
	}
	_, err := ExtractFields(page, rule, testNow())
	if err == nil || !strings.Contains(err.Error(), "落地时间") {
		t.Fatalf("应报落地时间缺失，实际：%v", err)
	}
}

func TestExtractNoRows(t *testing.T) {
	_, err := ExtractFields("<html></html>", tableRule(), testNow())
	if err == nil || !strings.Contains(err.Error(), "没有匹配") {
		t.Fatalf("应报无匹配行，实际：%v", err)
	}
}

func TestExtractEmptyPage(t *testing.T) {
	_, err := ExtractFields("   ", tableRule(), testNow())
	if err == nil || !strings.Contains(err.Error(), "页面内容为空") {
		t.Fatalf("应报页面内容为空，实际：%v", err)
	}
}

func TestPageText(t *testing.T) {
	if text := PageText(tableHTML, 500); !strings.Contains(text, "CA102") {
		t.Fatalf("page_text 缺少内容：%q", text)
	}
}

func TestCellAttrSpec(t *testing.T) {
	page := `<table id="t"><tbody><tr><td><a href="https://example.com/a">链接</a></td><td>13NOV2026 10:00</td></tr></tbody></table>`
	rule := map[string]any{
		"type": "table",
		"table": map[string]any{
			"row_selector": "#t tbody tr",
			"columns": map[string]any{
				"flight_no":    map[string]any{"selector": "a", "attr": "href"},
				"arrival_time": "td:nth-child(2)",
			},
		},
	}
	fields, err := ExtractFields(page, rule, testNow())
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if fields["flight_no"] != "HTTPS://EXAMPLE.COM/A" {
		t.Fatalf("attr 取值 = %q", fields["flight_no"])
	}
}
