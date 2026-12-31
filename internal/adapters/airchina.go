package adapters

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/devices"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/ocr"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 中国国际货运航空（Air China Cargo，运单号前缀 999）适配器。
//
// 追踪页 https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html
// 是 Vue 2 页面，查询链路为「图形验证码 → 查询接口」：
//
//  1. 页面带 ?waybillPrefix=999&waybillContent=XXXXXXXX 打开时，mounted 会自动
//     触发查询，弹出 Security Verification 遮罩；
//  2. 验证码图片 GET /public/ghh-service/kaptcha?uid=<random>；
//  3. 校验 GET /admin/ams-service/task/exec?taskId=…&captcha=<code>&uid=<uid>，
//     返回 {"status":1} 表示通过（错误为 {"status":0,"message":"验证码错误"}）；
//  4. 查询 GET 同一接口（taskId 不同）→ data.task_8i3l1cv68nl[0].variableVal[]
//     （baseInfo + cargoDetails + linkedList），页面用它渲染 Cargo Details。
//
// 三条踩过的坑：
//   - 站点前置瑞数（Riverse）WAF：纯 HTTP 请求返回 412 + JS 挑战页，
//     所以必须用浏览器打开页面、由页面自己发请求（本适配器只监听响应）；
//   - 瑞数会把接口 URL 的查询串加密成 wIdRfeOA=…，无法靠 awbNumber 参数识别
//     哪一条是查询响应，只能按响应体形状（task_8i3l1cv68nl / variableVal）判断；
//   - 页面在提交前会做「运单号模 7 校验」，不通过就静默不查询（不弹遮罩），
//     因此适配器先用同一规则拦一遍，给出明确报错。
//
// 另外：页面自带的回车提交依赖 document keyup + activeElement 判定，用 CDP 发送
// 回车不稳定；这里直接调用页面自己的 verificationImage()（即 Confirm 的行为）。
const (
	// AirChinaPageURL 国航货运追踪页（不带参数也可，适配器会自己填单号查询）。
	AirChinaPageURL = "https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html"

	// 页面关键节点（读取状态时在 airChinaJSState 里按这些选择器取）：
	//   .mask 验证码遮罩、.captcha img.yanzhengma 验证码图、
	//   .waybill-result 结果区、.not-found-data 无数据提示、.captcha-error 验证码错误提示
	airChinaAPIMarker = "ams-service/task/exec"
	airChinaQueryKey  = "task_8i3l1cv68nl"

	// airChinaCaptchaLength 国航验证码固定 4 位字母数字；ddddocr 偶尔会多认出一位，
	// 这类结果必然错误，直接换图重试，省下一次提交（每次提交都会作废当前图片）。
	airChinaCaptchaLength = 4
	airChinaDefaultTries  = 8

	// airChinaEmptyRounds 站点偶发返回空 variableVal 时，整票重查的次数（含首次）。
	airChinaEmptyRounds = 2
)

// airChinaEmptyRetryDelay 空结果重查前的等待。
const airChinaEmptyRetryDelay = 800 * time.Millisecond

// 各阶段超时预算（整体预算由规则的 request.budget 兜底）。
const (
	airChinaDefaultTimeout = 75 * time.Second // 打开页面
	airChinaReadyTimeout   = 25 * time.Second // 等 Vue 挂载/验证码可用
	airChinaVerifyTimeout  = 12 * time.Second // 等验证码校验结果
	airChinaQueryTimeout   = 20 * time.Second // 等查询结果
)

// AirChinaAdapter 国航货运适配器（浏览器 + 验证码 OCR）。
type AirChinaAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
}

// NewAirChinaAdapter 构造适配器。
func NewAirChinaAdapter() *AirChinaAdapter { return &AirChinaAdapter{} }

// Close 关闭浏览器（应用退出时调用）。
func (a *AirChinaAdapter) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.browser != nil {
		_ = a.browser.Close()
		a.browser = nil
	}
	if a.launcher != nil {
		a.launcher.Kill()
		a.launcher = nil
	}
}

// ensureBrowser 懒启动浏览器（调用方需持有 a.mu）。
func (a *AirChinaAdapter) ensureBrowser(headless bool, profileDir, proxyURL string) (*rod.Browser, error) {
	if a.browser != nil {
		return a.browser, nil
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	browser, controller, err := launchChrome(binary, profileDir, headless, proxyURL)
	if err != nil {
		return nil, err
	}
	// launchChrome 里是 rod 的 NoDefaultDevice()（不做设备/UA 覆盖）。实测国航的瑞数
	// 风控只有「带设备覆盖」时才返回真正的 Vue 页面，否则给一个 39 字节的空壳页
	// （没有 title、没有脚本，页面永远不挂载），所以这里把 rod 的默认设备补回来。
	browser.DefaultDevice(devices.LaptopWithMDPIScreen.Landscape())
	a.browser = browser
	a.launcher = controller
	return browser, nil
}

// Fetch 查询一票国航货运单，返回「每张运单一条」的结构化记录。
func (a *AirChinaAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	serial = strings.TrimSpace(serial)
	if !isAllDigitsASCII(serial) || len(serial) != 8 {
		return nil, Errorf("国航提单号格式不合法：%s（应为 999-XXXXXXXX）", awb)
	}
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	// 页面在提交前会本地做模 7 校验，不通过就直接不查询（连验证码都不弹），
	// 所以这里先拦一道，避免出现「页面没反应」这种无解错误。
	if skip, _ := request["skip_check_digit"].(bool); !skip && !checkAWBCheckDigit(serial) {
		return nil, Errorf("国航提单号 %s 模7校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号", awb)
	}

	timeout := airChinaDefaultTimeout
	if raw, ok := anyval.Float(request["timeout"]); ok && raw > 0 {
		timeout = time.Duration(raw * float64(time.Second))
	}
	attempts := airChinaDefaultTries
	if raw, ok := anyval.Int(request["max_captcha_attempts"]); ok && raw > 0 {
		attempts = raw
	}
	captchaLength := airChinaCaptchaLength
	if raw, ok := anyval.Int(request["captcha_length"]); ok && raw >= 0 {
		captchaLength = raw
	}
	headless := config.Get().BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}
	profileDir := strings.TrimSpace(anyval.AsString(request["profile_dir"]))
	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), AirChinaPageURL)
	target := airChinaTrackURL(pageURL, prefix, serial)

	// 验证码与浏览器会话强绑定，同航司串行。
	// 国航偶发返回「空 variableVal」（同一票单号重查就有数据），所以空结果再查一轮。
	var (
		payload map[string]any
		rawBody string
		used    int
		records []map[string]any
	)
	for round := 1; round <= airChinaEmptyRounds; round++ {
		var queryErr error
		a.mu.Lock()
		payload, rawBody, used, queryErr = a.query(
			ctx, target, prefix, serial, timeout, attempts, captchaLength, headless, profileDir, resolveProxy(request),
		)
		a.mu.Unlock()
		if queryErr != nil {
			return nil, queryErr
		}
		records = buildAirChinaRecords(payload, time.Now())
		if len(records) > 0 {
			break
		}
		if round < airChinaEmptyRounds && !sleepWithContext(ctx, airChinaEmptyRetryDelay) {
			break
		}
	}
	if len(records) == 0 {
		return nil, NoDataf("未查询到该运单的轨迹（国航返回无数据）")
	}

	debug := rawBody
	if strings.TrimSpace(debug) == "" {
		if encoded, marshalErr := json.Marshal(records); marshalErr == nil {
			debug = string(encoded)
		}
	}
	source := firstNonEmpty(rule.SourceURL, pageURL)
	return &FetchResult{
		HTML: "<pre id='ca-result' data-attempts='" + itoaInt(used) + "'>" +
			strings.ReplaceAll(truncate(debug, 6000), "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// airChinaTrackURL 把前缀与序号拼进追踪页的查询参数（页面 mounted 会据此自动查询）。
func airChinaTrackURL(pageURL, prefix, serial string) string {
	target := strings.TrimSpace(pageURL)
	if target == "" {
		target = AirChinaPageURL
	}
	if strings.Contains(target, "waybillContent=") {
		return target
	}
	separator := "?"
	if strings.Contains(target, "?") {
		separator = "&"
	}
	return target + separator + "waybillPrefix=" + prefix + "&waybillContent=" + serial
}

// query 打开页面、过验证码，并截获页面自己发出的查询响应。
//
// 返回 (查询结果 JSON, 原始响应体, 用掉的验证码次数, error)。
func (a *AirChinaAdapter) query(
	ctx context.Context,
	target, prefix, serial string,
	timeout time.Duration,
	attempts, captchaLength int,
	headless bool,
	profileDir, proxyURL string,
) (map[string]any, string, int, error) {
	browser, err := a.ensureBrowser(headless, profileDir, proxyURL)
	if err != nil {
		return nil, "", 0, err
	}

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, "", 0, Errorf("创建浏览器页面失败：%v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx)

	sink := &airChinaSink{}
	if err := (proto.NetworkEnable{}).Call(page); err != nil {
		return nil, "", 0, Errorf("启用网络监听失败：%v", shortenError(err))
	}
	go page.EachEvent(func(event *proto.NetworkResponseReceived) bool {
		if event.Response == nil || !strings.Contains(event.Response.URL, airChinaAPIMarker) {
			return false
		}
		result, bodyErr := (proto.NetworkGetResponseBody{RequestID: event.RequestID}).Call(page)
		if bodyErr != nil {
			return false
		}
		body := result.Body
		if result.Base64Encoded {
			if decoded, decodeErr := base64.StdEncoding.DecodeString(result.Body); decodeErr == nil {
				body = string(decoded)
			}
		}
		sink.record(body)
		return false
	})()

	if err := page.Timeout(timeout).Navigate(target); err != nil {
		return nil, "", 0, Errorf("打开国航追踪页失败：%v", shortenError(err))
	}
	_ = page.WaitLoad()

	// 页面是 Vue 应用，且瑞数挑战可能触发一次整页重载：以「Vue 已挂载 + 验证码图片可用」
	// 为就绪信号，超时后刷新一次再试。
	if !airChinaWaitMounted(page, ctx, airChinaReadyTimeout) {
		_ = page.Reload()
		_ = page.WaitLoad()
		if !airChinaWaitMounted(page, ctx, airChinaReadyTimeout) {
			return nil, "", 0, Errorf("国航追踪页未加载出查询区（可能被瑞数风控拦截或网络异常），请稍后重试")
		}
	}

	// 不依赖「带参自动查询」这条时序：直接让页面重新校验单号并刷新验证码，
	// 这样带参打开与直接打开是同一套流程。
	if err := airChinaStartSearch(page, prefix, serial); err != nil {
		return nil, "", 0, err
	}

	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, "", attempt - 1, Errorf("国航查询已超时（已尝试 %d 次验证码）", attempt-1)
		}
		if payload, raw, ok := sink.result(); ok {
			return payload, raw, attempt - 1, nil
		}

		imageURL := airChinaCaptchaURL(page)
		if imageURL == "" {
			// 验证码还没刷新出来（页面重置/重渲染的空窗），补一次刷新
			airChinaRefreshCaptcha(page)
			if !sleepWithContext(ctx, 700*time.Millisecond) {
				return nil, "", attempt - 1, Errorf("国航查询已超时（已尝试 %d 次验证码）", attempt-1)
			}
			imageURL = airChinaCaptchaURL(page)
			if imageURL == "" {
				return nil, "", attempt - 1, Errorf("国航追踪页未渲染出验证码图片，请稍后重试")
			}
		}

		rawImage, fetchErr := airChinaFetchCaptcha(page, imageURL)
		if fetchErr != nil || !airChinaLooksLikeImage(rawImage) {
			// 图片没取到（风控挑战/网络抖动）：换图重来
			airChinaRefreshCaptcha(page)
			if !sleepWithContext(ctx, 500*time.Millisecond) {
				return nil, "", attempt - 1, Errorf("国航查询已超时（已尝试 %d 次验证码）", attempt-1)
			}
			continue
		}

		code, ocrErr := ocr.Recognize(rawImage)
		if ocrErr != nil {
			return nil, "", attempt - 1, Errorf("国航验证码识别不可用：%v（服务器需安装 python3 与 ddddocr，"+
				"或用 OCR_PYTHON 指定解释器）", ocrErr)
		}
		code = strings.TrimSpace(code)
		if !airChinaCaptchaSane(code, captchaLength) {
			// 认出多/少字符的结果必然不通过，直接换图，不消耗一次提交
			airChinaRefreshCaptcha(page)
			if !sleepWithContext(ctx, 400*time.Millisecond) {
				return nil, "", attempt - 1, Errorf("国航查询已超时（已尝试 %d 次验证码）", attempt-1)
			}
			continue
		}

		verifiedBefore, rejectedBefore := sink.counters()
		if submitErr := airChinaSubmitCaptcha(page, code); submitErr != nil {
			return nil, "", attempt - 1, submitErr
		}

		outcome, waitErr := airChinaAwaitVerification(ctx, sink, verifiedBefore, rejectedBefore, airChinaVerifyTimeout)
		if waitErr != nil {
			return nil, "", attempt, waitErr
		}
		if outcome == "rejected" {
			// 页面自己会 refreshCaptch()，等它把新图渲染出来再取
			_ = sleepWithContext(ctx, 600*time.Millisecond)
			continue
		}
		if outcome == "timeout" {
			// 校验请求没回来：万一是响应体没抓到而查询已经返回，先看一眼再换图重试
			if payload, raw, ok := sink.result(); ok {
				return payload, raw, attempt, nil
			}
			_ = sleepWithContext(ctx, 400*time.Millisecond)
			continue
		}
		payload, raw, found, queryErr := airChinaAwaitQuery(ctx, sink, airChinaQueryTimeout)
		if queryErr != nil {
			return nil, "", attempt, queryErr
		}
		if found {
			return payload, raw, attempt, nil
		}
		return nil, "", attempt, Errorf("国航验证码已通过，但查询结果没有返回，请稍后重试")
	}

	return nil, "", attempts, Errorf("国航查询失败：验证码连续 %d 次未通过（识别结果不被接受），请稍后重试", attempts)
}

// --------------------------------------------------------------------------
// 页面交互
// --------------------------------------------------------------------------

// airChinaPageState 页面关键状态（一次 Eval 读回，减少往返）。
type airChinaPageState struct {
	Mounted  bool   `json:"mounted"`
	ImageURL string `json:"imageUrl"`
	Result   bool   `json:"result"`
	NotFound bool   `json:"notFound"`
	Mask     bool   `json:"mask"`
}

// airChinaJSState 读取 Vue 实例与验证码图片地址。
//
// 用 vm.imgSrc 而不是 <img> 的 src 属性：页面提交验证码时用的是 vm.randonMumber，
// 两者由同一个 refreshCaptch() 写入，取 imgSrc 才能保证「识别的图」与「提交的 uid」一致。
const airChinaJSState = `() => {
	const root = document.querySelector('.waybill-main');
	const vm = root && root.__vue__;
	const shown = (el) => {
		if (!el) return false;
		const style = getComputedStyle(el);
		if (style.display === 'none' || style.visibility === 'hidden') return false;
		const rect = el.getBoundingClientRect();
		return rect.width > 0 && rect.height > 0;
	};
	return {
		mounted: !!vm,
		imageUrl: vm ? (vm.imgSrc || '') : '',
		result: shown(document.querySelector('.waybill-result')),
		notFound: shown(document.querySelector('.not-found-data')),
		mask: shown(document.querySelector('.mask'))
	};
}`

// airChinaJSFetchCaptcha 同源取验证码图片（必须走页面会话，独立 HTTP 会被瑞数拦）。
const airChinaJSFetchCaptcha = `async (url) => {
	const response = await fetch(url, {cache: 'no-store'});
	const buffer = await response.arrayBuffer();
	const bytes = new Uint8Array(buffer);
	let text = '';
	const chunk = 0x8000;
	for (let index = 0; index < bytes.length; index += chunk) {
		text += String.fromCharCode.apply(null, bytes.subarray(index, index + chunk));
	}
	return btoa(text);
}`

// airChinaJSSubmit 填值并调用页面自己的校验方法（等同点 Confirm）。
const airChinaJSSubmit = `(code) => {
	const root = document.querySelector('.waybill-main');
	const vm = root && root.__vue__;
	if (!vm) return 'no-vm';
	const input = document.querySelector('input.captcha-value');
	if (input && input.value !== code) {
		input.focus();
		input.value = code;
		input.dispatchEvent(new Event('input', {bubbles: true}));
		input.dispatchEvent(new Event('change', {bubbles: true}));
	}
	vm.captcha = code;
	vm.verificationImage();
	return 'ok';
}`

// airChinaJSRefresh 换一张验证码（页面的刷新图标行为）。
const airChinaJSRefresh = `() => {
	const root = document.querySelector('.waybill-main');
	const vm = root && root.__vue__;
	if (!vm) return '';
	vm.captcha = '';
	vm.refreshCaptch();
	return vm.imgSrc || '';
}`

// airChinaJSStart 让页面按「填单号 + 点搜索」的路径重新发起一次查询。
const airChinaJSStart = `(args) => {
	const root = document.querySelector('.waybill-main');
	const vm = root && root.__vue__;
	if (!vm) return 'no-vm';
	vm.waybillPrefix = args[0];
	vm.waybillContent = args[1];
	vm.captcha = '';
	vm.refreshCaptch();
	vm.onSearch();
	return vm.showError ? ('error:' + vm.errorMessage) : 'ok';
}`

// airChinaReadState 读一次页面状态。
func airChinaReadState(page *rod.Page) airChinaPageState {
	state := airChinaPageState{}
	result, err := page.Eval(airChinaJSState)
	if err != nil {
		return state
	}
	encoded, marshalErr := result.Value.MarshalJSON()
	if marshalErr != nil {
		return state
	}
	_ = json.Unmarshal(encoded, &state)
	return state
}

// airChinaWaitMounted 等 Vue 挂载完成（查询区可操作）。
func airChinaWaitMounted(page *rod.Page, ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if state := airChinaReadState(page); state.Mounted {
			return true
		}
		if !sleepWithContext(ctx, 250*time.Millisecond) {
			return false
		}
	}
	return false
}

// airChinaStartSearch 触发页面的查询流程（刷新验证码并准备提交）。
func airChinaStartSearch(page *rod.Page, prefix, serial string) error {
	result, err := page.Eval(airChinaJSStart, []any{prefix, serial})
	if err != nil {
		return Errorf("国航追踪页操作失败（页面脚本执行异常）：%v", shortenError(err))
	}
	if message := strings.TrimSpace(result.Value.Str()); strings.HasPrefix(message, "error:") {
		return Errorf("国航追踪页拒绝了该运单号：%s", strings.TrimPrefix(message, "error:"))
	}
	// 等页面把验证码图片地址换好（refreshCaptch 是同步的，留一点渲染时间）
	for wait := 0; wait < 20; wait++ {
		if airChinaCaptchaURL(page) != "" {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return Errorf("国航追踪页未渲染出验证码图片，请稍后重试")
}

// airChinaCaptchaURL 当前验证码图片地址。
func airChinaCaptchaURL(page *rod.Page) string {
	return airChinaReadState(page).ImageURL
}

// airChinaRefreshCaptcha 换一张验证码。
func airChinaRefreshCaptcha(page *rod.Page) {
	_, _ = page.Eval(airChinaJSRefresh)
}

// airChinaFetchCaptcha 在页面上下文里取验证码图片字节。
func airChinaFetchCaptcha(page *rod.Page, imageURL string) ([]byte, error) {
	result, err := page.Eval(airChinaJSFetchCaptcha, imageURL)
	if err != nil {
		return nil, err
	}
	encoded := strings.TrimSpace(result.Value.Str())
	if encoded == "" {
		return nil, Errorf("验证码图片内容为空")
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil {
		return nil, decodeErr
	}
	return decoded, nil
}

// airChinaSubmitCaptcha 填验证码并触发页面校验。
func airChinaSubmitCaptcha(page *rod.Page, code string) error {
	result, err := page.Eval(airChinaJSSubmit, code)
	if err != nil {
		return Errorf("国航验证码提交失败：%v", shortenError(err))
	}
	if message := strings.TrimSpace(result.Value.Str()); message == "no-vm" {
		return Errorf("国航追踪页的 Vue 实例已丢失（页面可能被风控重载），请稍后重试")
	}
	return nil
}

// airChinaAwaitVerification 等验证码校验结果：verified / rejected / timeout。
func airChinaAwaitVerification(
	ctx context.Context,
	sink *airChinaSink,
	verifiedBefore, rejectedBefore int,
	timeout time.Duration,
) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, _, ok := sink.result(); ok {
			return "verified", nil
		}
		verified, rejected := sink.counters()
		if rejected > rejectedBefore {
			return "rejected", nil
		}
		if verified > verifiedBefore {
			return "verified", nil
		}
		if ctx.Err() != nil {
			return "", Errorf("国航查询已超时（验证码校验未返回）")
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "timeout", nil
}

// airChinaAwaitQuery 等验证码通过后紧随其后的查询响应。
func airChinaAwaitQuery(
	ctx context.Context,
	sink *airChinaSink,
	timeout time.Duration,
) (map[string]any, string, bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if payload, raw, ok := sink.result(); ok {
			return payload, raw, true, nil
		}
		if ctx.Err() != nil {
			return nil, "", false, Errorf("国航查询已超时（验证码已通过但结果未返回）")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, "", false, nil
}

// airChinaSink 收集页面自己发出的接口响应。
//
// 接口 URL 的查询串被瑞数加密过，无法按参数区分请求，只能看响应体：
//   - 含 task_8i3l1cv68nl / variableVal → 查询结果；
//   - status=1 且 data 为空 → 验证码校验通过；
//   - status=0 → 验证码校验失败。
type airChinaSink struct {
	mu       sync.Mutex
	payload  map[string]any
	raw      string
	verified int
	rejected int
	message  string
}

func (s *airChinaSink) record(body string) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status, _ := anyval.Int(payload["status"])
	switch {
	case strings.Contains(trimmed, airChinaQueryKey) || strings.Contains(trimmed, `"variableVal"`):
		s.payload = payload
		s.raw = trimmed
	case status == 1:
		s.verified++
	case status == 0:
		s.rejected++
		s.message = firstNonEmpty(anyval.AsString(payload["message"]), s.message)
	default:
		// 埋点等其它接口：忽略
	}
}

func (s *airChinaSink) result() (map[string]any, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.payload) == 0 {
		return nil, "", false
	}
	return s.payload, s.raw, true
}

func (s *airChinaSink) counters() (verified, rejected int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.verified, s.rejected
}

// airChinaCaptchaSane 验证码识别结果是否值得提交。
func airChinaCaptchaSane(code string, length int) bool {
	if code == "" {
		return false
	}
	if length > 0 && len([]rune(code)) != length {
		return false
	}
	for _, char := range code {
		if char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' {
			continue
		}
		return false
	}
	return true
}

// airChinaLooksLikeImage 判断取回的是不是图片（瑞数拦截时会返回 HTML 挑战页）。
func airChinaLooksLikeImage(raw []byte) bool {
	switch {
	case bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'}):
		return true
	case bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}):
		return true
	case bytes.HasPrefix(raw, []byte("GIF8")):
		return true
	case bytes.HasPrefix(raw, []byte("RIFF")):
		return true
	}
	return false
}

// --------------------------------------------------------------------------
// 解析（结构已用真实响应 999-96191351 / 999-99999992 验证）
// --------------------------------------------------------------------------

// airChinaStatusLabels 国航操作代码 → 中文状态。
var airChinaStatusLabels = map[string]string{
	"RCS": "已收货",
	"MAN": "已配载",
	"DEP": "已起飞",
	"RCF": "已落地",
	"NFD": "已通知提货",
	"DLV": "已交付",
	"ARR": "已落地",
	"TFD": "已转运",
	"CCR": "已清关",
}

// airChinaEvent Cargo Details 里的一行操作记录。
type airChinaEvent struct {
	When    string // YYYY-MM-DD HH:MM
	Code    string // RCS / MAN / DEP / RCF / NFD / DLV
	Site    string
	Flight  string
	Status  string // 原文 "DEP(Departed)"
	sortKey string
	// Pieces/Weight 是该事件对应的件数与重量（同一批货的每条事件相同）；
	// 分批运单靠它们把事件归到各自的批次。
	Pieces int
	Weight string
}

// buildAirChinaRecords 把查询接口 JSON 转成「每张运单一条」的记录。
//
// 真实结构（data 下节点名固定为 task_8i3l1cv68nl）：
//
//	{"status":1,"data":{"task_8i3l1cv68nl":[{"variableVal":[
//	  {"baseInfo": {"startAddress":"CAN","destination":"YVR","number":"48",
//	                "weight":"983","weightUnit":"K","awbNumber":"999-96191351"},
//	   "cargoDetails":[{"status":"DEP(Departed)","site":"CAN","number":"48",
//	                    "weight":"983","flight":"CA1328/14Nov",
//	                    "time":"2026-11-14 18:56","sortTime":"2026-11-14 18:56:00"}],
//	   "linkedList":[{"name":"DEP","children":[{"label":"DEP","labelName":"Departed",
//	                    "airportName":"CAN","time":"2026-11-14","count":"48",
//	                    "airpotName":"CA1328/14Nov","flightNumber":"1328"}]}]}]}]}}
//
// 运单查不到时 variableVal 里仍有一条，但 baseInfo 没有 startAddress/destination
// （件数/重量为 "0"）、cargoDetails 缺失，这里按「无记录」处理。
func buildAirChinaRecords(payload map[string]any, now time.Time) []map[string]any {
	shipments := airChinaShipments(payload)
	if len(shipments) == 0 {
		return nil
	}
	records := make([]map[string]any, 0, len(shipments))
	for _, shipment := range shipments {
		records = append(records, airChinaShipmentRecords(shipment, now)...)
	}
	return records
}

// airChinaShipments 从接口返回里取出 variableVal（每张运单一条）。
func airChinaShipments(payload map[string]any) []map[string]any {
	if len(payload) == 0 {
		return nil
	}
	nodes := make([]any, 0, 2)
	if data := anyval.AsMap(payload["data"]); len(data) > 0 {
		if node, exists := data[airChinaQueryKey]; exists && node != nil {
			nodes = append(nodes, node)
		} else {
			// 节点名以后若变了，退回按形状扫描
			keys := make([]string, 0, len(data))
			for key := range data {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				nodes = append(nodes, data[key])
			}
		}
	} else if raw, exists := payload["data"]; exists && raw != nil {
		nodes = append(nodes, raw)
	}

	for _, node := range nodes {
		for _, group := range anyval.RawList(node) {
			object := anyval.AsMap(group)
			items := anyval.RawList(object["variableVal"])
			if len(items) == 0 {
				continue
			}
			shipments := make([]map[string]any, 0, len(items))
			for _, raw := range items {
				item := anyval.AsMap(raw)
				if len(item) > 0 {
					shipments = append(shipments, item)
				}
			}
			if len(shipments) > 0 {
				return shipments
			}
		}
	}
	return nil
}

// airChinaRecord 单张运单 → 一条记录（起飞取首个出发节点、落地取目的地到达节点）。
func airChinaRecord(shipment map[string]any, now time.Time) map[string]any {
	return airChinaRecordFromEvents(shipment, airChinaEvents(shipment, now), "", 0, now)
}

// airChinaShipmentRecords 一张运单 → 一条或多条记录。
//
// cargoDetails 每行都带件数（number）与重量（weight），同一批货的每条事件相同；
// 一票分几趟飞时不同批次的件数/重量不同，据此把事件分组、每批一行。
// 分组不出来（只有一批）时沿用整票一行。
func airChinaShipmentRecords(shipment map[string]any, now time.Time) []map[string]any {
	events := airChinaEvents(shipment, now)
	// 只有 cargoDetails 里的件数是按批给的；linkedList 的 count 常是整票汇总
	// （实测 999-96191351 的 RCF count=96，而 cargoDetails 是 48），不能用来分批。
	if len(anyval.RawList(shipment["cargoDetails"])) == 0 {
		if record := airChinaRecordFromEvents(shipment, events, "", 0, now); record != nil {
			return []map[string]any{record}
		}
		return nil
	}
	pieces := make([]int, len(events))
	weights := make([]string, len(events))
	flights := make([]string, len(events))
	for index, event := range events {
		pieces[index] = event.Pieces
		weights[index] = event.Weight
		flights[index] = event.Flight
	}
	groups := groupRowsByBatch(pieces, weights, flights)
	if len(groups) <= 1 {
		if record := airChinaRecordFromEvents(shipment, events, "", 0, now); record != nil {
			return []map[string]any{record}
		}
		return nil
	}

	records := make([]map[string]any, 0, len(groups))
	for index, group := range groups {
		if len(group.Rows) == 0 {
			continue
		}
		batchEvents := make([]airChinaEvent, 0, len(group.Rows))
		for _, row := range group.Rows {
			batchEvents = append(batchEvents, events[row])
		}
		record := airChinaRecordFromEvents(shipment, batchEvents,
			batchLabelOf(index, len(groups)), group.Pieces, now)
		if record != nil {
			records = append(records, record)
		}
	}
	if len(records) < 2 {
		if record := airChinaRecordFromEvents(shipment, events, "", 0, now); record != nil {
			return []map[string]any{record}
		}
		return nil
	}
	return records
}

// airChinaRecordFromEvents 用给定的事件集合拼一条记录。
//
// batchLabel 非空表示这是分批运单里的一批；piecesOverride > 0 时件数用该批的件数
// （整票时用 baseInfo.number）。
func airChinaRecordFromEvents(
	shipment map[string]any,
	events []airChinaEvent,
	batchLabel string,
	piecesOverride int,
	now time.Time,
) map[string]any {
	base := anyval.AsMap(shipment["baseInfo"])
	origin := strings.ToUpper(strings.TrimSpace(anyval.AsString(base["startAddress"])))
	destination := strings.ToUpper(strings.TrimSpace(anyval.AsString(base["destination"])))

	// 查不到运单：baseInfo 里没有起降站、也没有任何操作记录
	if origin == "" && destination == "" && len(events) == 0 {
		return nil
	}

	milestones := make([]milestone, 0, len(events))
	for _, event := range events {
		milestones = append(milestones, milestone{
			Time:    event.When,
			Station: event.Site,
			Flight:  event.Flight,
			Event:   event.Status,
		})
	}

	departureTime := ""
	for _, event := range events {
		if event.Code == "DEP" && event.When != "" {
			departureTime = event.When
			break
		}
	}
	destination = airChinaFinalDestination(events, destination)
	arrivalTime := airChinaArrivalTime(events, destination, departureTime)
	arrivalKind := ""
	if arrivalTime != "" {
		arrivalKind = arrivalKindFromEvent(airChinaArrivalEventText(events, arrivalTime))
	}

	flights := make([]string, 0, 4)
	for _, event := range events {
		if event.Code == "DEP" && event.Flight != "" {
			flights = append(flights, event.Flight)
		}
	}
	if len(flights) == 0 {
		for _, event := range events {
			if event.Flight != "" {
				flights = append(flights, event.Flight)
			}
		}
	}
	if len(flights) == 0 {
		// 还没起飞时 cargoDetails 没有航班号，退到订舱信息
		for _, raw := range anyval.RawList(shipment["bookingInfos"]) {
			if flight := airChinaFlightNo(anyval.AsString(anyval.AsMap(raw)["flight"])); flight != "" {
				flights = append(flights, flight)
			}
		}
	}

	var pieces *int
	if piecesOverride > 0 {
		value := piecesOverride
		pieces = &value
	} else if value := anyval.IntPtr(base["number"]); value != nil && *value > 0 {
		pieces = value
	}
	if origin == "" && len(events) > 0 {
		origin = events[0].Site
	}

	status := ""
	if len(events) > 0 {
		last := events[len(events)-1]
		status = firstNonEmpty(airChinaStatusLabels[last.Code], last.Status)
	}

	return map[string]any{
		"flight_no":      strings.Join(dedupeStrings(flights), "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": departureTime,
		"arrival_time":   arrivalTime,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         pieces,
		"batch_label":    batchLabel,
		"milestones":     milestoneMaps(milestones),
	}
}

// airChinaEvents 取操作记录：优先 cargoDetails（带时分），缺失时退回 linkedList（只有日期）。
func airChinaEvents(shipment map[string]any, now time.Time) []airChinaEvent {
	details := anyval.RawList(shipment["cargoDetails"])
	events := make([]airChinaEvent, 0, len(details))
	for _, raw := range details {
		item := anyval.AsMap(raw)
		status := strings.TrimSpace(anyval.AsString(item["status"]))
		if status == "" {
			continue
		}
		code, _ := airChinaSplitStatus(status)
		sortKey := firstNonEmpty(anyval.AsString(item["sortTime"]), anyval.AsString(item["time"]))
		events = append(events, airChinaEvent{
			When:    airChinaNormalizeTime(firstNonEmpty(anyval.AsString(item["time"]), sortKey), now),
			Code:    code,
			Site:    strings.ToUpper(strings.TrimSpace(anyval.AsString(item["site"]))),
			Flight:  airChinaFlightNo(anyval.AsString(item["flight"])),
			Status:  status,
			sortKey: sortKey,
			Pieces:  airChinaInt(item["number"]),
			Weight:  strings.TrimSpace(anyval.AsString(item["weight"])),
		})
	}
	if len(events) == 0 {
		return airChinaLinkedEvents(shipment, now)
	}
	sort.SliceStable(events, func(first, second int) bool {
		left, right := events[first].sortKey, events[second].sortKey
		if left == "" {
			return false
		}
		if right == "" {
			return true
		}
		return left < right
	})
	return events
}

// airChinaLinkedEvents 从里程碑图（Milestone plan）里取事件；节点带 active=false 的是占位。
func airChinaLinkedEvents(shipment map[string]any, now time.Time) []airChinaEvent {
	nodes := anyval.RawList(shipment["linkedList"])
	events := make([]airChinaEvent, 0, len(nodes))
	for _, raw := range nodes {
		node := anyval.AsMap(raw)
		code := strings.ToUpper(strings.TrimSpace(anyval.AsString(node["name"])))
		for _, rawChild := range anyval.RawList(node["children"]) {
			child := anyval.AsMap(rawChild)
			site := strings.ToUpper(strings.TrimSpace(anyval.AsString(child["airportName"])))
			flight := airChinaFlightNo(firstNonEmpty(
				anyval.AsString(child["airpotName"]),
				anyval.AsString(child["airportFlight"]),
			))
			when := airChinaNormalizeTime(anyval.AsString(child["time"]), now)
			if site == "" && flight == "" && when == "" {
				continue
			}
			events = append(events, airChinaEvent{
				When:    when,
				Code:    code,
				Site:    site,
				Flight:  flight,
				Status:  airChinaStatusText(code, anyval.AsString(child["labelName"])),
				sortKey: when,
				Pieces:  airChinaInt(child["count"]),
				Weight:  strings.TrimSpace(anyval.AsString(child["weight"])),
			})
		}
	}
	return events
}

// airChinaInt 取整数（件数可能是字符串或数字）。
func airChinaInt(value any) int {
	if parsed, ok := anyval.Int(value); ok {
		return parsed
	}
	return 0
}

// airChinaNormalizeTime 统一成 "YYYY-MM-DD HH:MM"；只有日期或无法识别时保留原文。
func airChinaNormalizeTime(value string, now time.Time) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	if display, parsed := timestr.Normalize(text, nil, now); parsed != nil {
		return display
	}
	return text
}

// airChinaArrivalTime 落地时间：只认「目的地机场的到达节点」。
//
// 在途运单（只到中转过站）必须返回空，否则会被误判成已落地；另外国航数据里偶见
// 早于起飞的到达流水（同航班多票混排），所以优先取不早于起飞的那条。
// 只有「数据里完全没有站点信息」或「规则里没有目的港」时，才退到最后一个到达节点。
func airChinaArrivalTime(events []airChinaEvent, destination, departure string) string {
	latest := func(match func(airChinaEvent) bool) string {
		for index := len(events) - 1; index >= 0; index-- {
			event := events[index]
			if event.When == "" || !airChinaIsArrival(event.Code) {
				continue
			}
			if match(event) {
				return event.When
			}
		}
		return ""
	}

	hasSite := false
	for _, event := range events {
		if event.Site != "" {
			hasSite = true
			break
		}
	}

	if destination != "" && hasSite {
		if value := latest(func(event airChinaEvent) bool {
			return event.Site == destination && (departure == "" || event.When >= departure)
		}); value != "" {
			return value
		}
		if value := latest(func(event airChinaEvent) bool {
			return event.Site == destination
		}); value != "" {
			return value
		}
		return ""
	}

	if value := latest(func(event airChinaEvent) bool {
		return departure == "" || event.When >= departure
	}); value != "" {
		return value
	}
	return latest(func(airChinaEvent) bool { return true })
}

// airChinaFinalDestination 纠正过期的目的站：货到过 baseInfo 的目的站之后又被改配
// 继续飞（2026-12 999-98287232：baseInfo.destination=PEK，货到 PEK 后 MAN/DEP CA993
// 转飞 YYZ 并已 DLV 签收），此时目的站跟着实际流向走到最后一站的到达。
// 没到过目的站（在途）、或到了之后没有再起飞，都保持原目的站不动。
func airChinaFinalDestination(events []airChinaEvent, destination string) string {
	if destination == "" {
		return ""
	}
	final := destination
	arrivedAtDestination := false
	departedAgain := false
	for _, event := range events {
		if event.When == "" {
			continue
		}
		if !arrivedAtDestination {
			if airChinaIsArrival(event.Code) && event.Site == destination {
				arrivedAtDestination = true
			}
			continue
		}
		if event.Code == "DEP" && event.Site == destination {
			departedAgain = true
			continue
		}
		if departedAgain && airChinaIsArrival(event.Code) &&
			event.Site != "" && event.Site != destination {
			final = event.Site
		}
	}
	return final
}

// airChinaArrivalEventText 找出产生该落地时间的到达节点文案，用于判断口径。
// 目前只认 RCF/ARR（都是已发生的到达），文案里没有「预计」时按「实际」处理。
func airChinaArrivalEventText(events []airChinaEvent, arrivalTime string) string {
	for index := len(events) - 1; index >= 0; index-- {
		event := events[index]
		if event.When != arrivalTime || !airChinaIsArrival(event.Code) {
			continue
		}
		return strings.TrimSpace(event.Status)
	}
	return ""
}

// airChinaIsArrival 只有 RCF(Received) / ARR(Arrived) 才算落地。
func airChinaIsArrival(code string) bool {
	return code == "RCF" || code == "ARR"
}

// airChinaSplitStatus 拆分 "DEP(Departed)" → ("DEP", "Departed")。
func airChinaSplitStatus(text string) (string, string) {
	value := strings.TrimSpace(text)
	for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
		if index := strings.Index(value, pair[0]); index >= 0 {
			code := strings.ToUpper(strings.TrimSpace(value[:index]))
			label := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value[index+len(pair[0]):]), pair[1]))
			return code, label
		}
	}
	return strings.ToUpper(value), ""
}

// airChinaStatusText 组装 "DEP(Departed)"；没有英文名称时只留代码。
func airChinaStatusText(code, label string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	label = strings.TrimSpace(label)
	if code == "" {
		return label
	}
	if label == "" {
		return code
	}
	return code + "(" + label + ")"
}

// airChinaFlightNo 把 "CA1328/14Nov" 规整成 "CA1328"（斜杠后是航班日期）。
func airChinaFlightNo(text string) string {
	value := strings.TrimSpace(text)
	if value == "" {
		return ""
	}
	if index := strings.IndexByte(value, '/'); index >= 0 {
		value = value[:index]
	}
	return strings.Join(strings.Fields(value), "")
}
