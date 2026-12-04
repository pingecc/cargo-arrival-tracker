package timestr

import (
	"testing"
	"time"
)

func fixedNow() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
}

func TestNormalizeFormats(t *testing.T) {
	cases := []struct {
		raw      string
		expected string
	}{
		{"2026-11-13 14:05", "2026-11-13 14:05"},
		{"2026/11/13 14:05", "2026-11-13 14:05"},
		{"13/11/2026 14:05", "2026-11-13 14:05"},
		{"13NOV2026 14:05", "2026-11-13 14:05"},
		{"13 NOV 2026 14:05", "2026-11-13 14:05"},
		{"2026年11月13日 14:05", "2026-11-13 14:05"},
		{"2026-11-13T14:05:00+08:00", "2026-11-13 14:05"},
		{"2026-11-13T14:05:00Z", "2026-11-13 14:05"},
		{"202611131405", "2026-11-13 14:05"},
		{"13-11-2026 15:06:00", "2026-11-13 15:06"},
		{"14-11-2026 10:47", "2026-11-14 10:47"},
	}
	for _, item := range cases {
		display, parsed := Normalize(item.raw, nil, fixedNow())
		if display != item.expected {
			t.Errorf("Normalize(%q) = %q, want %q", item.raw, display, item.expected)
		}
		if parsed == nil {
			t.Errorf("Normalize(%q) 应该解析成功", item.raw)
		}
	}
}

func TestNormalizeTimeOnly(t *testing.T) {
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.Local)
	display, parsed := Normalize("14:05", nil, now)
	if display != "2026-11-13 14:05" {
		t.Fatalf("display = %q", display)
	}
	if parsed == nil {
		t.Fatal("应该解析成功")
	}
}

func TestNormalizeWithoutYear(t *testing.T) {
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local)
	display, parsed := Normalize("13NOV 14:05", nil, now)
	if display != "2026-11-13 14:05" {
		t.Fatalf("display = %q", display)
	}
	if parsed == nil {
		t.Fatal("应该解析成功")
	}
}

func TestNormalizeGarbage(t *testing.T) {
	display, parsed := Normalize("待定", nil, fixedNow())
	if display != "待定" {
		t.Fatalf("display = %q", display)
	}
	if parsed != nil {
		t.Fatal("无法识别的时间不应解析成功")
	}
}

func TestNormalizeTrailingZoneSuffix(t *testing.T) {
	display, _ := Normalize("13NOV2026 14:05 UTC", nil, fixedNow())
	if display != "2026-11-13 14:05" {
		t.Fatalf("display = %q", display)
	}
}

func TestParseLayoutsConvertsStrptime(t *testing.T) {
	layouts := ParseLayouts([]string{"%Y/%m/%d %H:%M", "2006-01-02 15:04"})
	if len(layouts) != 2 || layouts[0] != "2006/01/02 15:04" || layouts[1] != "2006-01-02 15:04" {
		t.Fatalf("layouts = %#v", layouts)
	}
}
