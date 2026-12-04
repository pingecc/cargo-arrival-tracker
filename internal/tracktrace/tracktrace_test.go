package tracktrace

import (
	"strings"
	"testing"
)

// 真实结果页片段（999-96191351 → 国航）。
const htmlAirChina = `
<h1>999-96191351 - Air cargo tracking result - track-trace</h1>
<div class="multi-header">Air cargo tracking for: <b>999-96191351</b></div>
<div class="multi-origin">Origin:</div><div class="multi-origin-value">Air China(CA)</div>
<div class="tools">Tools</div>
<form action="https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html"
      method="get" target="_blank">
  <input name="waybillPrefix" value="999" type="hidden">
  <input name="waybillContent" value="96191351" type="hidden">
</form>
`

// 土耳其航空：带斜杠的代码。
const htmlTurkish = `
<div>Origin:</div><div>Turkish Airlines(TK)</div>
<form action="https://www.turkishcargo.com/en/cargo-tracking" method="get" target="_blank">
  <input name="awbPrefix" value="235" type="hidden">
  <input name="awbNumber" value="99368544" type="hidden">
</form>
`

const htmlUnknown = "<html><body>nothing useful</body></html>"

func TestParseAirChina(t *testing.T) {
	hint := ParseResult(htmlAirChina, "999-96191351")
	if hint == nil {
		t.Fatal("应解析出航司")
	}
	if hint.Name != "Air China" || hint.Code != "CA" {
		t.Fatalf("hint = %+v", hint)
	}
	if !strings.HasPrefix(hint.URL, "https://www.airchinacargo.com/") {
		t.Fatalf("url = %q", hint.URL)
	}
	if !strings.Contains(hint.URL, "waybillPrefix=999") ||
		!strings.Contains(hint.URL, "waybillContent=96191351") {
		t.Fatalf("url 缺少参数：%q", hint.URL)
	}
}

func TestParseTurkish(t *testing.T) {
	hint := ParseResult(htmlTurkish, "235-99368544")
	if hint == nil {
		t.Fatal("应解析出航司")
	}
	if hint.Name != "Turkish Airlines" || hint.Code != "TK" {
		t.Fatalf("hint = %+v", hint)
	}
	if !strings.Contains(hint.URL, "awbNumber=99368544") {
		t.Fatalf("url = %q", hint.URL)
	}
}

func TestParseWithoutFormKeepsName(t *testing.T) {
	hint := ParseResult("<div>Origin:</div><div>Virgin Atlantic(VS)</div>", "932-78904291")
	if hint == nil {
		t.Fatal("应解析出航司")
	}
	if hint.Name != "Virgin Atlantic" {
		t.Fatalf("name = %q", hint.Name)
	}
	if hint.URL != "" {
		t.Fatalf("url = %q", hint.URL)
	}
}

func TestParseUnknownReturnsNil(t *testing.T) {
	if hint := ParseResult(htmlUnknown, "999-00000000"); hint != nil {
		t.Fatalf("hint = %+v", hint)
	}
	if hint := ParseResult("", "999-00000000"); hint != nil {
		t.Fatalf("空页面不应有结果：%+v", hint)
	}
}

func TestDescribeMessage(t *testing.T) {
	hint := &Hint{AWB: "999-96191351", Name: "Air China", Code: "CA",
		URL: "https://example.com/track"}
	text := hint.Describe()
	for _, fragment := range []string{"Air China", "CA", "https://example.com/track"} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("提示缺少 %q：%s", fragment, text)
		}
	}
}

func TestPlainTextStripsMarkup(t *testing.T) {
	text := plainText(`<script>var a = 1;</script><style>.x{}</style><div>Origin:</div><b>Air China(CA)</b>`)
	if strings.Contains(text, "var a") || strings.Contains(text, ".x{") {
		t.Fatalf("脚本/样式没有被剥离：%q", text)
	}
	if !strings.Contains(text, "Origin:") || !strings.Contains(text, "Air China(CA)") {
		t.Fatalf("正文被误删：%q", text)
	}
}
