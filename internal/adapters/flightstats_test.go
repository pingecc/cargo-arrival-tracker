package adapters

import (
	"os"
	"strings"
	"testing"
)

// 用 2026-12-28 抓到的 FlightStats 真实页面（AC34，SYD→YVR→YYZ 多航段）校准解析。
// 夹具：testdata/flightstats_ac34_20261227.html
func loadFlightStatsFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/flightstats_ac34_20261227.html")
	if err != nil {
		t.Fatalf("读取夹具失败：%v", err)
	}
	return string(raw)
}

func TestFlightStatsNormalizeFlight(t *testing.T) {
	cases := map[string][2]string{
		"AC034":     {"AC", "34"},
		"AC34":      {"AC", "34"},
		"ac008":     {"AC", "8"},
		" CA0987 ":  {"CA", "987"},
		"34":        {"", ""},
		"AC":        {"", ""},
		"AC000":     {"", ""},
	}
	for input, want := range cases {
		code, number := fsNormalizeFlight(input)
		if code != want[0] || number != want[1] {
			t.Errorf("fsNormalizeFlight(%q) = (%q,%q)，期望 (%q,%q)", input, code, number, want[0], want[1])
		}
	}
}

func TestFlightStatsParseStampDate(t *testing.T) {
	if got := fsParseStampDate("29-Dec-2026"); got != "2026-12-29" {
		t.Errorf("fsParseStampDate = %q", got)
	}
	if got := fsParseStampDate("不存在"); got != "" {
		t.Errorf("无效输入应返回空，实际 %q", got)
	}
}

func TestFlightStatsParseRows(t *testing.T) {
	page := loadFlightStatsFixture(t)
	rows := fsParseRows(page, "27-Dec-2026")
	if len(rows) != 2 {
		t.Fatalf("27-Dec 航段行数 = %d，期望 2（SYD→YVR、YVR→YYZ）", len(rows))
	}
	last := rows[len(rows)-1]
	if last.origin != "YVR" || last.destination != "YYZ" {
		t.Errorf("末段 = %s→%s，期望 YVR→YYZ", last.origin, last.destination)
	}
	if last.href == "" || !strings.Contains(last.href, "flightId=") {
		t.Errorf("末段 href 缺少 flightId：%q", last.href)
	}
}

func TestFlightStatsArrivalFromPage(t *testing.T) {
	page := loadFlightStatsFixture(t)
	arrival, kind, tz := fsArrivalFromPage(page)
	// 夹具抓取时该航班在途（29-Dec SYD→YVR 航段），到达区块只有 Scheduled+Estimated
	if arrival != "2026-12-29 07:30" {
		t.Errorf("到达时间 = %q，期望 2026-12-29 07:30（Estimated 优先于 Scheduled）", arrival)
	}
	if kind != "预计" {
		t.Errorf("口径 = %q，期望 预计", kind)
	}
	if tz != "PST" {
		t.Errorf("时区 = %q，期望 PST", tz)
	}
}

func TestFlightStatsArrivalKindPriority(t *testing.T) {
	page := `<div>Flight Arrival Times</div><div class="x">15-Jan-2027</div>` +
		`<div class="a">Scheduled</div><div class="b">10:00<span class="s"> EST</span></div>` +
		`<div class="a">Actual</div><div class="b">10:12<span class="s"> EST</span></div>`
	arrival, kind, tz := fsArrivalFromPage(page)
	if arrival != "2027-01-15 10:12" || kind != "实际" || tz != "EST" {
		t.Errorf("= (%q,%q,%q)，期望 (2027-01-15 10:12, 实际, EST)", arrival, kind, tz)
	}
}
