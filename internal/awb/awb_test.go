package awb

import "testing"

func TestCanonicalize(t *testing.T) {
	cases := []struct {
		raw      string
		expected string
	}{
		{"888-12345678", "888-12345678"},
		{"88812345678", "888-12345678"},
		{" 888 12345678 ", "888-12345678"},
		{"AWB: 888-12345678", "888-12345678"},
		{"运单号 888/12345678", "888-12345678"},
		{"888-12345678\r\n", "888-12345678"},
		{"８８８－１２３４５６７８", "888-12345678"},
		{"abc123", "ABC123"},
		{"", ""},
		{"999-1234567", "9991234567"},
	}
	for _, item := range cases {
		if got := Canonicalize(item.raw); got != item.expected {
			t.Errorf("Canonicalize(%q) = %q, want %q", item.raw, got, item.expected)
		}
	}
}

func TestCanonicalizeKeepsLongerDigitRunsUntouched(t *testing.T) {
	// 12 位连续数字不应被截成 11 位运单号（Python 的 (?<!\d)(?!\d) 语义）
	if got := Canonicalize("123456789012"); got != "123456789012" {
		t.Fatalf("got %q", got)
	}
}

func TestParse(t *testing.T) {
	parsed := Parse("88812345678")
	if parsed.Canonical != "888-12345678" {
		t.Fatalf("canonical = %q", parsed.Canonical)
	}
	if parsed.Prefix != "888" || parsed.Serial != "12345678" {
		t.Fatalf("prefix/serial = %q/%q", parsed.Prefix, parsed.Serial)
	}
	if !parsed.IsStandard() {
		t.Fatal("应该是标准运单号")
	}
}

func TestParseInvalid(t *testing.T) {
	parsed := Parse("hello")
	if parsed.Canonical != "HELLO" {
		t.Fatalf("canonical = %q", parsed.Canonical)
	}
	if parsed.Prefix != "" || parsed.Serial != "" {
		t.Fatalf("非法运单号不应拆分：%+v", parsed)
	}
	if parsed.IsStandard() {
		t.Fatal("不应判定为标准运单号")
	}
}

func TestIsValid(t *testing.T) {
	if !IsValid("888-12345678") {
		t.Fatal("标准运单号应通过校验")
	}
	if IsValid("888-1234567") || IsValid("") {
		t.Fatal("非法运单号不应通过校验")
	}
}
