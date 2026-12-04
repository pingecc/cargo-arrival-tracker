package capture

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

func TestCompressJPEGUnderLimit(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 2200, 1400))
	for y := 0; y < 1400; y++ {
		for x := 0; x < 2200; x++ {
			// 生成不可压缩的噪声，迫使压缩逻辑真正缩小图片。
			source.Set(x, y, color.RGBA{
				R: uint8((x*37 + y*17) % 255),
				G: uint8((x*11 + y*29) % 255),
				B: uint8((x*7 + y*53) % 255),
				A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatalf("生成测试图片失败：%v", err)
	}
	compressed, width, height, err := compressJPEG(buffer.Bytes(), 200*1024)
	if err != nil {
		t.Fatalf("压缩失败：%v", err)
	}
	if len(compressed) > 200*1024 {
		t.Fatalf("压缩后仍超过限制：%d", len(compressed))
	}
	if width <= 0 || height <= 0 {
		t.Fatalf("尺寸 = %dx%d", width, height)
	}
	if width >= 2200 {
		t.Fatalf("应缩小图片，实际宽度 = %d", width)
	}
}

func TestCaptureURLPrefersConfigured(t *testing.T) {
	rule := &rules.Rule{
		Code:      "160",
		SourceURL: "https://example.com/source",
		Request:   map[string]any{"page_url": "https://example.com/page"},
		Capture:   map[string]any{"url": "https://example.com/capture/{awb}"},
	}
	target, err := captureURL(Request{AWB: "160-19553936", Rule: rule})
	if err != nil {
		t.Fatalf("解析截图地址失败：%v", err)
	}
	if target != "https://example.com/capture/160-19553936" {
		t.Fatalf("target = %q", target)
	}
}

// TestURLCarriesAWB 地址里已经带了单号时，页面会自己查询，不该再去填输入框。
func TestURLCarriesAWB(t *testing.T) {
	cases := []struct {
		target string
		awb    string
		want   bool
	}{
		// 维珍：hash 路由用 93278915966（不带横线）
		{"https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values=93278915966", "932-78915966", true},
		{"https://example.com/track?awb=932-78915966", "932-78915966", true},
		{"https://example.com/track", "932-78915966", false},
		{"https://example.com/track?x=1", "", false},
	}
	for _, item := range cases {
		if got := urlCarriesAWB(item.target, item.awb); got != item.want {
			t.Errorf("urlCarriesAWB(%q, %q) = %v，期望 %v", item.target, item.awb, got, item.want)
		}
	}
}

// TestCaptureAutofill 规则可以用 capture.autofill=false 关掉自动填单。
func TestCaptureAutofill(t *testing.T) {
	if !captureAutofill(nil) {
		t.Error("没有规则时应默认开启自动填单")
	}
	if !captureAutofill(&rules.Rule{}) {
		t.Error("没有 capture 配置时应默认开启")
	}
	if !captureAutofill(&rules.Rule{Capture: map[string]any{"mode": "auto"}}) {
		t.Error("未配置 autofill 时应默认开启")
	}
	if captureAutofill(&rules.Rule{Capture: map[string]any{"autofill": false}}) {
		t.Error("autofill=false 应关闭自动填单")
	}
	if !captureAutofill(&rules.Rule{Capture: map[string]any{"autofill": true}}) {
		t.Error("autofill=true 应开启自动填单")
	}
}

// TestCaptureFailureReason 判定「页面是不是真的查到了结果」。
func TestCaptureFailureReason(t *testing.T) {
	settings := map[string]any{}
	cases := []struct {
		name   string
		text   string
		failed bool
	}{
		{"空页面", "   ", true},
		{"只有查询表单", "Cargo Tracking\nAir waybill number\nSearch", true},
		{"明确没查到", "未找到该运单的数据，请稍后再试", true},
		{"英文没查到", "No tracking information found for this AWB", true},
		{"页面显示运单号", "运单号 014-24865153\n状态：已到达", true}, // 只有单号没有数据，仍算失败
		{"有单号也有数据", "运单号 014-24865153\n到达 2026-11-24 18:00", false},
		{"运单号连写", "AWB 01424865153 已到达 2026-11-24 18:00", false},
		{"字段齐全但没单号", "航班 CA1234\n到达时间 2026-11-24 18:00\n件数 41", false},
		// AWBHub 没有该运单时会跳回查询首页：满是「运单号/航班」这些词，但没有真实数据
		{"聚合站查询首页", "awbhub 查询 定价 工作台 空运货物追踪 不同航司，一个入口追踪。 " +
			"输入主运单号，集中查看航班动态、货量和运输事件。 MAWB 主运单号 开始查询 " +
			"请输入 3 位航司前缀和 8 位主运单序列号。", true},
		// 航司列表里的「AWB 112」不是航班号，不能当成结果数据
		{"聚合站航司列表", "查找航司 129 家航司 中国东方航空 IATA MU · AWB 112 " +
			"卡塔尔航空货运 IATA QR · AWB 157 汉莎货运航空 IATA LH · AWB 020 汉莎", true},
		// 真正的航班号仍然要能识别
		{"航班号无空格", "运单号 695-57873362 BR012 已到达 2026-11-24 18:00", false},
	}
	for _, item := range cases {
		reason := captureFailureReason(item.text, "014-24865153", settings)
		if item.failed && reason == "" {
			t.Fatalf("%s：应判失败", item.name)
		}
		if !item.failed && reason != "" {
			t.Fatalf("%s：不应判失败，原因 = %s", item.name, reason)
		}
	}

	// 有的航司结果页不显示单号：可以关掉 require_awb。
	relaxed := map[string]any{"require_awb": false}
	if reason := captureFailureReason("Cargo Tracking\nAir waybill number\nSearch", "014-24865153", relaxed); reason != "" {
		t.Fatalf("require_awb=false 时只有表单也算通过，原因 = %s", reason)
	}
	// 完全不校验运单号时，空页面仍然不能算成功（否则会存一张白图）。
	if reason := captureFailureReason("", "014-24865153", map[string]any{"require_awb": false}); reason == "" {
		t.Fatal("空页面无论怎么配都应判失败")
	}
}

func TestContainsSerial(t *testing.T) {
	cases := []struct {
		text   string
		serial string
		want   bool
	}{
		{"运单号 014-24865153", "24865153", true},
		{"运单号 014 24865153 已到", "24865153", true},
		{"AWB01424865153", "01424865153", true}, // 连写时用「航司代码+序号」匹配
		{"AWB01424865153", "24865153", false},   // 单独序号夹在数字里，边界不成立
		{"追踪号 91248651530", "24865153", false},
		{"", "24865153", false},
		{"没有单号", "", false},
	}
	for _, item := range cases {
		if got := containsSerial(item.text, item.serial); got != item.want {
			t.Errorf("containsSerial(%q, %q) = %v，期望 %v", item.text, item.serial, got, item.want)
		}
	}
}

func TestAwbSerial(t *testing.T) {
	if got := awbSerial("014-24865153"); got != "24865153" {
		t.Errorf("awbSerial = %q", got)
	}
	if got := awbSerial("01424865153"); got != "24865153" {
		t.Errorf("awbSerial = %q", got)
	}
	if got := awbSerial("ABC"); got != "" {
		t.Errorf("没有数字时应返回空串，实际 %q", got)
	}
}

// TestFallbackTargets 主站截不到时按 fallback_url → AWBHub → 门户跳转 的顺序兜底。
func TestFallbackTargets(t *testing.T) {
	capturer := New(&config.Settings{CaptureEnabled: true, AWBHubFallback: true, CapturePortalFallback: true})
	rule := &rules.Rule{
		Code:      "014",
		SourceURL: "https://www.aircanada.com/cargo/tracking",
		Request: map[string]any{
			"portal_url": "https://trackandtrace.com/zh-tw/track.html?track={awb}&carrier=aircargo",
		},
		Capture: map[string]any{
			"url":           "https://www.aircanada.com/cargo/tracking",
			"fallback_urls": []any{"https://fallback.example/track?awb={awb}"},
		},
	}
	targets := capturer.fallbackTargets(Request{AWB: "014-24865153", Rule: rule})
	if len(targets) != 3 {
		t.Fatalf("兜底目标数 = %d：%+v", len(targets), targets)
	}
	if targets[0].Label != "fallback" || !strings.Contains(targets[0].URL, "fallback.example") {
		t.Fatalf("第一个应是规则配置的兜底地址：%+v", targets[0])
	}
	if targets[1].Label != "awbhub" || targets[1].Jump {
		t.Fatalf("第二个应是 AWBHub（直接截图）：%+v", targets[1])
	}
	if !strings.Contains(targets[1].URL, "/zh-cn/track/014-24865153") {
		t.Fatalf("AWBHub 地址 = %s", targets[1].URL)
	}
	if targets[2].Label != "portal" || !targets[2].Jump {
		t.Fatalf("第三个应是门户跳转：%+v", targets[2])
	}
	if !strings.Contains(targets[2].URL, "trackandtrace.com") {
		t.Fatalf("门户地址 = %s", targets[2].URL)
	}

	// 没有 portal 的航司（如 180 大韩）：AWBHub 之后用内置门户地址跳转。
	korean := &rules.Rule{Code: "180", SourceURL: "https://cargo.koreanair.com/en/tracking"}
	koreanTargets := capturer.fallbackTargets(Request{AWB: "180-65710890", Rule: korean})
	if len(koreanTargets) != 2 {
		t.Fatalf("大韩兜底目标数 = %d：%+v", len(koreanTargets), koreanTargets)
	}
	if koreanTargets[0].Label != "awbhub" {
		t.Fatalf("第一个应是 AWBHub：%+v", koreanTargets[0])
	}
	if koreanTargets[1].Label != "portal" || !koreanTargets[1].Jump {
		t.Fatalf("第二个应是内置门户跳转：%+v", koreanTargets[1])
	}
	if !strings.Contains(koreanTargets[1].URL, "trackandtrace.com/zh-tw/") {
		t.Fatalf("内置门户地址 = %s", koreanTargets[1].URL)
	}

	// 关掉 AWBHub / 门户跳转后依次减少
	noHub := New(&config.Settings{CaptureEnabled: true, AWBHubFallback: false, CapturePortalFallback: true})
	if got := noHub.fallbackTargets(Request{AWB: "180-65710890", Rule: korean}); len(got) != 1 || got[0].Label != "portal" {
		t.Fatalf("关掉 AWBHub 后应只剩门户跳转：%+v", got)
	}
	noPortal := New(&config.Settings{CaptureEnabled: true, AWBHubFallback: true, CapturePortalFallback: false})
	if got := noPortal.fallbackTargets(Request{AWB: "180-65710890", Rule: korean}); len(got) != 1 || got[0].Label != "awbhub" {
		t.Fatalf("关掉门户跳转后应只剩 AWBHub：%+v", got)
	}

	// 规则里可以单独关掉门户跳转 / 整体关掉兜底
	korean.Capture = map[string]any{"portal_fallback": false}
	if got := capturer.fallbackTargets(Request{AWB: "180-65710890", Rule: korean}); len(got) != 1 || got[0].Label != "awbhub" {
		t.Fatalf("规则关掉门户跳转后应只剩 AWBHub：%+v", got)
	}
	korean.Capture["fallback"] = false
	if got := capturer.fallbackTargets(Request{AWB: "180-65710890", Rule: korean}); len(got) != 0 {
		t.Fatalf("capture.fallback=false 时不该有兜底目标：%+v", got)
	}
}

// TestAirlineDomain 从规则里推断航司域名，用于在兜底门户上找入口链接。
func TestAirlineDomain(t *testing.T) {
	cases := []struct {
		name string
		rule *rules.Rule
		want string
	}{
		{"子域取主域", &rules.Rule{SourceURL: "https://www.aircanada.com/cargo/tracking"}, "aircanada.com"},
		{"cargo 子域", &rules.Rule{SourceURL: "https://cargo.koreanair.com/en/tracking"}, "koreanair.com"},
		{"二级后缀保留三段", &rules.Rule{SourceURL: "https://prd.intcgo.ana.co.jp/app/"}, "ana.co.jp"},
		{"capture.url 优先", &rules.Rule{
			SourceURL: "https://example.com/x",
			Capture:   map[string]any{"url": "https://track.example.org/capture"},
		}, "example.org"},
		{"本地 IP 原样返回", &rules.Rule{SourceURL: "http://127.0.0.1:8080/track"}, "127.0.0.1"},
		{"没有地址", &rules.Rule{}, ""},
	}
	for _, item := range cases {
		if got := airlineDomain(item.rule); got != item.want {
			t.Errorf("%s：airlineDomain = %q，期望 %q", item.name, got, item.want)
		}
	}
}

// TestCaptureQueueSerializes 截图名额只有一个：第二个请求要排队等前一个释放。
func TestCaptureQueueSerializes(t *testing.T) {
	capturer := New(&config.Settings{CaptureEnabled: true, CaptureQueueWaitSeconds: 2})
	release, err := capturer.acquireSlot(context.Background(), "111-11111111")
	if err != nil {
		t.Fatalf("第一个应立刻拿到名额：%v", err)
	}

	second := make(chan error, 1)
	go func() {
		releaseSecond, acquireErr := capturer.acquireSlot(context.Background(), "222-22222222")
		if acquireErr == nil {
			releaseSecond()
		}
		second <- acquireErr
	}()

	select {
	case err := <-second:
		t.Fatalf("前面的截图没释放时不该拿到名额：%v", err)
	case <-time.After(300 * time.Millisecond):
	}

	release()
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("释放后应排队成功：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("释放后仍在排队（名额没有让出来）")
	}

	// 排队超时要给出明确错误，而不是一直挂着
	held, err := capturer.acquireSlot(context.Background(), "333-33333333")
	if err != nil {
		t.Fatalf("拿到名额失败：%v", err)
	}
	defer held()
	shortWait := New(&config.Settings{CaptureEnabled: true, CaptureQueueWaitSeconds: 1})
	if _, err := shortWait.acquireSlot(context.Background(), "444-44444444"); err != nil {
		t.Fatalf("另一个截图器不该被这个占住：%v", err)
	}
	blocked, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := capturer.acquireSlot(blocked, "555-55555555"); err == nil {
		t.Fatal("名额被占时应返回排队错误")
	}
}

// TestMinDuration 取较小值，避免 WaitLoad 吃掉整份预算。
func TestMinDuration(t *testing.T) {
	if got := minDuration(45*time.Second, 10*time.Second); got != 10*time.Second {
		t.Errorf("minDuration = %v", got)
	}
	if got := minDuration(5*time.Second, 10*time.Second); got != 5*time.Second {
		t.Errorf("minDuration = %v", got)
	}
}

// TestCropToBasicInfo 只保留顶部若干像素，宽度不变。
func TestCropToBasicInfo(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 200, 2000))
	for y := 0; y < 2000; y++ {
		shade := uint8(255)
		if y >= 800 {
			shade = 0 // 下方是「轨迹」，裁掉后不应出现
		}
		for x := 0; x < 200; x++ {
			source.Set(x, y, color.RGBA{R: shade, G: shade, B: shade, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, source, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("生成测试图片失败：%v", err)
	}
	original := buffer.Bytes()

	cropped, err := cropToBasicInfo(original, 800)
	if err != nil {
		t.Fatalf("裁剪失败：%v", err)
	}
	decoded, _, err := image.DecodeConfig(bytes.NewReader(cropped))
	if err != nil {
		t.Fatalf("裁剪结果不是有效图片：%v", err)
	}
	if decoded.Height != 800 || decoded.Width != 200 {
		t.Fatalf("裁剪后尺寸 = %dx%d，期望 200x800", decoded.Width, decoded.Height)
	}
	// 裁掉的那半（纯黑轨迹）不该还在图里。
	rest, _, err := image.Decode(bytes.NewReader(cropped))
	if err != nil {
		t.Fatalf("解码裁剪结果失败：%v", err)
	}
	if pixel := color.RGBAModel.Convert(rest.At(10, 799)).(color.RGBA); pixel.R < 200 {
		t.Fatalf("顶部内容被裁没了：%+v", pixel)
	}

	// 不裁剪的两种情形都原样返回（0 = 关闭，超出图片高度 = 无需裁剪）。
	for _, limit := range []int{0, -1, 5000} {
		same, err := cropToBasicInfo(original, limit)
		if err != nil {
			t.Fatalf("limit=%d 裁剪失败：%v", limit, err)
		}
		if !bytes.Equal(same, original) {
			t.Fatalf("limit=%d 不应改动图片", limit)
		}
	}

	if _, err := cropToBasicInfo([]byte("not an image"), 100); err == nil {
		t.Fatal("非图片数据应报错")
	}
}

// TestCaptureMaxHeightPrecedence 规则配置优先于全局配置，0 表示不裁剪。
func TestCaptureMaxHeightPrecedence(t *testing.T) {
	base := &config.Settings{CaptureMaxHeight: 900}

	if got := captureMaxHeight(base, map[string]any{"max_height": 600}); got != 600 {
		t.Errorf("规则 max_height 未生效：%d", got)
	}
	if got := captureMaxHeight(base, map[string]any{"max_height": 0}); got != 0 {
		t.Errorf("规则 max_height=0 应关闭裁剪：%d", got)
	}
	if got := captureMaxHeight(base, map[string]any{"max_height": "750"}); got != 750 {
		t.Errorf("字符串形式的 max_height 未生效：%d", got)
	}
	if got := captureMaxHeight(base, map[string]any{}); got != 900 {
		t.Errorf("未配规则时应跟随全局配置：%d", got)
	}
	if got := captureMaxHeight(&config.Settings{CaptureMaxHeight: 0}, map[string]any{}); got != 0 {
		t.Errorf("全局配置为 0 时应不裁剪：%d", got)
	}
	if got := captureMaxHeight(nil, map[string]any{}); got != defaultCaptureMaxHeight {
		t.Errorf("没有配置时应回落到出厂默认：%d", got)
	}
}
