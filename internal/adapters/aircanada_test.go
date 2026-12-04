package adapters

import "testing"

// 加航追踪页的输入框只收 8 位序号（航司代码 014 由页面自带）。
//
// 实测（2026-11 的 014-24865153）：填 "014-24865153" 会被截成 8 位再拼一次前缀，
// 站点实际请求 .../flights/tracking/014014-2486（错单号，查不到数据）；
// 只填 "24865153" 时请求才是 01424865153。
func TestAirCanadaNumberFieldValue(t *testing.T) {
	cases := map[string]string{
		"014-24865153":   "24865153",
		"01424865153":    "24865153",
		" 014-24865153 ": "24865153",
		"014-24865153\n": "24865153",
	}
	for input, want := range cases {
		if got := acNumberFieldValue(input); got != want {
			t.Errorf("acNumberFieldValue(%q) = %q，期望 %q", input, got, want)
		}
	}
	if got := acNumberFieldValue("014-"); got != "" {
		t.Errorf("缺序号时应返回空串，实际 %q", got)
	}
}
