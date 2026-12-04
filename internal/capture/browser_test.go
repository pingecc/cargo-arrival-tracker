package capture

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

func TestCaptureLocalPage(t *testing.T) {
	page := `<!doctype html><html><head><meta charset="utf-8"><style>
	body{font-family:sans-serif;padding:20px}
	#result{display:none;margin-top:20px;padding:20px;border:1px solid #0b4f8a}
	</style></head><body>
	<h1>Local Cargo Tracking</h1>
	<input id="awb" placeholder="AWB number">
	<button id="search">Search</button>
	<div id="result">AWB <b id="shown"></b><br>Arrival: 2026-11-24 18:00<br>Pieces: 41</div>
	<script>
	document.getElementById('search').addEventListener('click', function () {
	  document.getElementById('shown').textContent = document.getElementById('awb').value;
	  document.getElementById('result').style.display = 'block';
	});
	</script></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(page))
	}))
	defer server.Close()

	base := t.TempDir()
	capturer := New(&config.Settings{
		CaptureEnabled:  true,
		CaptureHeadless: true,
		CaptureTimeout:  20,
		CaptureDir:      filepath.Join(base, "screenshots"),
		BaseDir:         base,
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图测试的浏览器：%v", err)
	}

	rule := &rules.Rule{
		Code:      "888",
		Name:      "本地测试",
		Adapter:   "http",
		SourceURL: server.URL,
		Capture: map[string]any{
			"mode": "steps",
			"steps": []any{
				map[string]any{"action": "fill", "selector": "#awb", "value": "{awb}"},
				map[string]any{"action": "click", "selector": "#search"},
				map[string]any{"action": "wait_for", "selector": "#result"},
			},
			"selector": "#result",
			"wait_ms":  200,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := capturer.Capture(ctx, Request{AWB: "888-12345678", Rule: rule, Event: "test"})
	if err != nil {
		t.Fatalf("截图失败：%v", err)
	}
	if result.Bytes <= 0 || result.Width <= 0 || result.Height <= 0 {
		t.Fatalf("截图结果 = %+v", result)
	}
	if !strings.HasSuffix(result.Path, ".jpg") {
		t.Fatalf("截图路径 = %s", result.Path)
	}
	info, err := os.Stat(result.Path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("截图文件不可用：%v", err)
	}
}

// TestCaptureRejectsEmptyPageAndFallsBack 查询失败（空表单页）不能截图；
// 配了兜底地址时，自动改用兜底站点截一张真的结果页。
func TestCaptureRejectsEmptyPageAndFallsBack(t *testing.T) {
	formPage := `<!doctype html><html><head><meta charset="utf-8"></head><body>
	<h1>Cargo Tracking</h1>
	<input id="awb" placeholder="Air waybill number"><button id="go">Search</button>
	<script>document.getElementById('go').addEventListener('click', function () {});</script>
	</body></html>`
	// 航司直接拒绝自动化会话（大韩 ESC401 那种）。
	rejectPage := `<!doctype html><html><head><meta charset="utf-8"></head><body>
	<h1>Cargo Tracking</h1>
	<div>Session expired (ESC401)</div>
	</body></html>`

	mux := http.NewServeMux()
	mux.HandleFunc("/form", func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(formPage))
	})
	mux.HandleFunc("/reject", func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(rejectPage))
	})
	// 兜底页按地址里的运单号渲染结果，模拟 trackandtrace 这类聚合站。
	mux.HandleFunc("/result", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		awb := request.URL.Query().Get("awb")
		_, _ = writer.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"></head><body>
	<h1>Cargo Tracking</h1>
	<div id="result">运单号 ` + awb + ` · 航班 AC008 · 到达 2026-11-24 18:00 · 件数 41</div>
	</body></html>`))
	})
	// 门户页：只有「去航司查询」的链接（相对地址），必须点进去才有真实数据。
	mux.HandleFunc("/portal", func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"></head><body>
	<h1>Track and Trace</h1>
	<p>查询结果：180-65710890</p>
	<a href="/carrier?awb=180-65710890">Air Canada Cargo 追踪</a>
	</body></html>`))
	})
	mux.HandleFunc("/carrier", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		awb := request.URL.Query().Get("awb")
		_, _ = writer.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"></head><body>
	<h1>Air Canada Cargo Tracking</h1>
	<div id="result">运单号 ` + awb + ` · 航班 AC008 · 到达 2026-11-24 18:00 · 件数 74</div>
	</body></html>`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	base := t.TempDir()
	shotDir := filepath.Join(base, "screenshots")
	capturer := New(&config.Settings{
		CaptureEnabled:        true,
		CaptureHeadless:       true,
		CaptureTimeout:        15,
		CaptureDir:            shotDir,
		BaseDir:               base,
		AWBHubFallback:        false, // 测试里不走真实聚合站，改用本地兜底地址 / 门户
		CapturePortalFallback: false, // 由第 4 个场景在规则里单独打开，避免测试访问外网
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图测试的浏览器：%v", err)
	}

	steps := []any{
		map[string]any{"action": "fill", "selector": "#awb", "value": "{awb}"},
		map[string]any{"action": "click", "selector": "#go"},
	}

	// 1) 只有主站（查询页面永远出不来结果）：应判失败，且不留下截图文件。
	emptyRule := &rules.Rule{
		Code: "014", Name: "本地空页面", Adapter: "http", SourceURL: server.URL + "/form",
		Capture: map[string]any{
			"mode": "steps", "url": server.URL + "/form", "steps": steps, "wait_ms": 100,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if _, err := capturer.Capture(ctx, Request{AWB: "014-24865153", Rule: emptyRule}); err == nil {
		t.Fatal("查询没结果时不该截图")
	}
	if files := countFiles(t, shotDir); files != 0 {
		t.Fatalf("失败时不该留下截图文件，实际 %d 个", files)
	}

	// 2) 配了兜底地址：应改截兜底站点的结果页，并标明来源。
	fallbackRule := &rules.Rule{
		Code: "014", Name: "本地兜底", Adapter: "http", SourceURL: server.URL + "/form",
		Capture: map[string]any{
			"mode": "steps", "url": server.URL + "/form", "steps": steps, "wait_ms": 100,
			"fallback_url": server.URL + "/result?awb={awb}",
		},
	}
	result, err := capturer.Capture(ctx, Request{AWB: "014-24865153", Rule: fallbackRule})
	if err != nil {
		t.Fatalf("兜底截图失败：%v", err)
	}
	if result.Source != "fallback" {
		t.Fatalf("截图来源 = %q，期望 fallback", result.Source)
	}
	if result.Width <= 0 || result.Height <= 0 || result.Bytes <= 0 {
		t.Fatalf("兜底截图结果 = %+v", result)
	}
	if files := countFiles(t, shotDir); files != 1 {
		t.Fatalf("兜底成功应只有 1 张图，实际 %d 个", files)
	}

	// 3) 航司直接拒绝自动化会话（ESC401）：也不该自己画图，应改用兜底站点。
	rejectRule := &rules.Rule{
		Code: "180", Name: "本地拒绝页", Adapter: "http", SourceURL: server.URL + "/reject",
		Capture: map[string]any{
			"mode": "auto", "autofill": false, "url": server.URL + "/reject",
			"wait_ms": 100, "fail_on_text": "ESC401",
			"fallback_url": server.URL + "/result?awb={awb}",
		},
	}
	rejected, err := capturer.Capture(ctx, Request{AWB: "180-65710890", Rule: rejectRule})
	if err != nil {
		t.Fatalf("航司拒绝后应改用兜底站点截图：%v", err)
	}
	if rejected.Source != "fallback" {
		t.Fatalf("拒绝场景的截图来源 = %q，期望 fallback", rejected.Source)
	}
	if files := countFiles(t, shotDir); files != 2 {
		t.Fatalf("应累计 2 张图（014 + 180），实际 %d 个", files)
	}

	// 4) 门户跳转：门户页本身没有航司信息，必须点进航司页面再截。
	portalRule := &rules.Rule{
		Code: "180", Name: "本地门户", Adapter: "http", SourceURL: server.URL + "/reject",
		Request: map[string]any{"portal_url": server.URL + "/portal"},
		Capture: map[string]any{
			"mode": "auto", "autofill": false, "url": server.URL + "/reject",
			"wait_ms": 100, "fail_on_text": "ESC401", "portal_fallback": true,
		},
	}
	jumped, err := capturer.Capture(ctx, Request{AWB: "180-65710890", Rule: portalRule})
	if err != nil {
		t.Fatalf("门户跳转截图失败：%v", err)
	}
	if jumped.Source != "portal" {
		t.Fatalf("门户跳转的截图来源 = %q，期望 portal", jumped.Source)
	}
	if files := countFiles(t, shotDir); files != 3 {
		t.Fatalf("门户跳转成功应累计 3 张图，实际 %d 个", files)
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("读取截图目录失败：%v", err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			count++
		}
	}
	return count
}

// TestCaptureRunsOneAtATime 两票同时截图会排队串行执行，不会并行抢浏览器。
func TestCaptureRunsOneAtATime(t *testing.T) {
	pageHTML := `<!doctype html><html><head><meta charset="utf-8"></head><body>
	<div id="result" style="display:none">运单号 888-12345678 · 航班 BR012 · 到达 2026-11-24 18:00 · 件数 41</div>
	<script>setTimeout(function () { document.getElementById('result').style.display = 'block'; }, 600);</script>
	</body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(pageHTML))
	}))
	defer server.Close()

	base := t.TempDir()
	capturer := New(&config.Settings{
		CaptureEnabled:          true,
		CaptureHeadless:         true,
		CaptureTimeout:          20,
		CaptureDir:              filepath.Join(base, "screenshots"),
		BaseDir:                 base,
		CaptureQueueWaitSeconds: 60,
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图测试的浏览器：%v", err)
	}

	rule := &rules.Rule{
		Code: "888", Name: "本地慢页面", Adapter: "http", SourceURL: server.URL,
		Capture: map[string]any{"mode": "auto", "autofill": false, "wait_ms": 900},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	singleStart := time.Now()
	if _, err := capturer.Capture(ctx, Request{AWB: "888-12345678", Rule: rule}); err != nil {
		t.Fatalf("单次截图失败：%v", err)
	}
	single := time.Since(singleStart)

	// 两票同时截图：同一票会被去重，所以用两个不同航司前缀
	twoStart := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, awb := range []string{"888-12345678", "889-12345678"} {
		wg.Add(1)
		go func(awbNumber string) {
			defer wg.Done()
			_, err := capturer.Capture(ctx, Request{AWB: awbNumber, Rule: rule})
			errs <- err
		}(awb)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("排队截图失败：%v", err)
		}
	}
	two := time.Since(twoStart)

	if two < single*3/2 {
		t.Fatalf("两票应串行排队：单次 %v，并发两次 %v", single, two)
	}
}
func TestCaptureClicksCookieConsent(t *testing.T) {
	pageHTML := `<!doctype html><html><head><meta charset="utf-8"><style>
	body{margin:0;font-family:sans-serif}
	#banner{position:fixed;left:0;right:0;bottom:0;height:120px;background:#0b4f8a;color:#fff;padding:20px}
	#result{display:none;padding:20px}
	</style></head><body>
	<div id="banner"><span>We use cookies to improve your experience.</span>
	  <button id="onetrust-accept-btn-handler">Accept Cookies</button></div>
	<div id="result">运单号 695-57873362 · 航班 BR012 · 到达 2026-11-24 18:00 · 件数 41</div>
	<script>
	document.getElementById('onetrust-accept-btn-handler').addEventListener('click', function () {
	  document.getElementById('banner').remove();
	  document.getElementById('result').style.display = 'block';
	});
	</script></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(pageHTML))
	}))
	defer server.Close()

	base := t.TempDir()
	capturer := New(&config.Settings{
		CaptureEnabled:  true,
		CaptureHeadless: true,
		CaptureTimeout:  20,
		CaptureDir:      filepath.Join(base, "screenshots"),
		BaseDir:         base,
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图测试的浏览器：%v", err)
	}

	rule := &rules.Rule{
		Code: "695", Name: "本地 cookie 页面", Adapter: "http", SourceURL: server.URL,
		Capture: map[string]any{"mode": "auto", "autofill": false, "wait_ms": 200},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	result, err := capturer.Capture(ctx, Request{AWB: "695-57873362", Rule: rule})
	if err != nil {
		t.Fatalf("点了 cookie 同意条后应该能截图：%v", err)
	}
	if result.Source != "primary" {
		t.Fatalf("截图来源 = %q", result.Source)
	}

	// 同意条是深蓝色，点掉后图里不该再有它（否则会盖住结果区）。
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("读取截图失败：%v", err)
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码截图失败：%v", err)
	}
	bounds := decoded.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 5 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 5 {
			pixel := color.RGBAModel.Convert(decoded.At(x, y)).(color.RGBA)
			if pixel.R < 40 && pixel.G > 55 && pixel.G < 105 && pixel.B > 115 && pixel.B < 165 {
				t.Fatalf("截图里还有 cookie 同意条：(%d,%d)=%+v", x, y, pixel)
			}
		}
	}
}
func TestCaptureKeepsOnlyBasicInfo(t *testing.T) {
	page := `<!doctype html><html><head><meta charset="utf-8"><style>
	body{margin:0;font-family:sans-serif;background:#fff}
	#header{height:60px;background:#eee;padding:10px}
	#summary{padding:20px;margin:10px;border:1px solid #0b4f8a}
	#timeline{height:2000px;background:#c00000}
	</style></head><body>
	<div id="header">Cargo Tracking</div>
	<div id="summary">AWB 888-12345678 · Arrival 2026-11-24 18:00 · Pieces 41</div>
	<div id="timeline"></div>
	</body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(page))
	}))
	defer server.Close()

	base := t.TempDir()
	capturer := New(&config.Settings{
		CaptureEnabled:   true,
		CaptureHeadless:  true,
		CaptureTimeout:   20,
		CaptureDir:       filepath.Join(base, "screenshots"),
		BaseDir:          base,
		CaptureMaxHeight: 700,
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图测试的浏览器：%v", err)
	}

	// 1) 截全页 + 全局高度上限：结果只剩顶部 700 像素。
	croppedRule := &rules.Rule{
		Code: "888", Name: "本地测试", Adapter: "http", SourceURL: server.URL,
		Capture: map[string]any{"mode": "auto", "autofill": false, "wait_ms": 200, "full_page": true},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	result, err := capturer.Capture(ctx, Request{AWB: "888-12345678", Rule: croppedRule, Event: "test"})
	if err != nil {
		t.Fatalf("截图失败：%v", err)
	}
	if result.Height != 700 {
		t.Fatalf("应只保留顶部 700 像素，实际 %dx%d", result.Width, result.Height)
	}

	// 2) 关掉裁剪、改用 trim_selectors 隐藏轨迹：图片应明显变短且不含轨迹色块。
	trimRule := &rules.Rule{
		Code: "888", Name: "本地测试", Adapter: "http", SourceURL: server.URL,
		Capture: map[string]any{
			"mode": "auto", "autofill": false, "wait_ms": 200, "full_page": true,
			"max_height": 0, "trim_selectors": []any{"#timeline"},
		},
	}
	result, err = capturer.Capture(ctx, Request{AWB: "888-12345678", Rule: trimRule, Event: "test"})
	if err != nil {
		t.Fatalf("隐藏轨迹后截图失败：%v", err)
	}
	if result.Height >= 1000 {
		t.Fatalf("轨迹区块没被隐藏，图片仍是 %dx%d", result.Width, result.Height)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("读取截图失败：%v", err)
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码截图失败：%v", err)
	}
	bounds := decoded.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 7 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 7 {
			pixel := color.RGBAModel.Convert(decoded.At(x, y)).(color.RGBA)
			if pixel.R > 150 && pixel.G < 90 && pixel.B < 90 {
				t.Fatalf("截图里仍有轨迹色块：(%d,%d)=%+v", x, y, pixel)
			}
		}
	}
}
