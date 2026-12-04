// Package capture 用 rod 驱动本机浏览器，截取航司追踪结果页作为企微通知证据。
package capture

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/devices"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

const autoFillScript = `(awb) => {
  const visible = (el) => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const inputs = Array.from(document.querySelectorAll('input[type="text"],input[type="search"],input:not([type])')).filter(visible);
  if (!inputs.length) return false;
  const score = (el) => {
    const text = [el.name, el.id, el.placeholder, el.getAttribute('aria-label'), el.className].join(' ').toLowerCase();
    let n = 0;
    if (/awb|airway|track|shipment|booking|consign|waybill|运单|提单/.test(text)) n += 10;
    if (/search|query|number|no/.test(text)) n += 2;
    return n;
  };
  inputs.sort((a, b) => score(b) - score(a));
  const input = inputs[0];
  input.focus();
  input.value = awb;
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.dispatchEvent(new Event('change', { bubbles: true }));
  const visibleButtons = Array.from(document.querySelectorAll('button,input[type="submit"],a')).filter(visible);
  const button = visibleButtons.find((el) => /search|track|query|查|提交/i.test((el.innerText || el.value || '') + ' ' + (el.id || '') + ' ' + (el.className || '')));
  if (button) { button.click(); return true; }
  if (input.form) {
    if (input.form.requestSubmit) input.form.requestSubmit(); else input.form.submit();
    return true;
  }
  input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', keyCode: 13, bubbles: true }));
  return true;
}`

// Result 一次截图结果。
type Result struct {
	Path        string
	ContentType string
	Width       int
	Height      int
	Bytes       int
	// Source 截图来自哪个站点。"primary" 航司自己的页面；"portal"/"awbhub" 兜底站点。
	Source string
}

// Request 一次截图请求。
type Request struct {
	AWB   string
	Rule  *rules.Rule
	Event string
}

// Capturer 串行截图器。
type Capturer struct {
	settings *config.Settings

	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	closed   bool

	// capturing 正在截图的运单号（同一票并发截图会重复起浏览器、白等超时）。
	capturing sync.Map

	// slots 截图并发闸门（容量 1）：截图串行执行，多票同时截会互相拖慢、也容易触发站点限流。
	slots chan struct{}
}

// New 构造截图器。
func New(settings *config.Settings) *Capturer {
	if settings == nil {
		settings = config.Get()
	}
	return &Capturer{settings: settings, slots: make(chan struct{}, 1)}
}

// Available 检查截图能力是否可用。
func (c *Capturer) Available() (bool, error) {
	if c == nil || c.settings == nil || !c.settings.CaptureEnabled {
		return false, fmt.Errorf("截图未启用")
	}
	if _, err := adapters.BrowserBinaryFor(c.settings); err != nil {
		return false, err
	}
	return true, nil
}

// Close 释放浏览器。
func (c *Capturer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.browser != nil {
		_ = c.browser.Close()
		c.browser = nil
	}
	if c.launcher != nil {
		c.launcher.Kill()
		c.launcher = nil
	}
}

// Capture 打开航司页面、执行查询步骤并截图。
//
// 只截「真的查到了结果」的页面：空查询页/拦截页一律判失败。主站截不到时的顺序：
// 规则里显式配的兜底地址 → AWBHub 聚合站 → trackandtrace 门户跳转（点进航司页再截）。
//
// 每一段都有独立预算：主站导航慢（ERR_TIMED_OUT）时不能再把兜底站的时间吃光。
// 否则兜底一上来就是「context deadline exceeded」。
func (c *Capturer) Capture(ctx context.Context, request Request) (*Result, error) {
	if err := c.ready(request); err != nil {
		return nil, err
	}
	if !c.beginCapture(request.AWB) {
		return nil, fmt.Errorf("该票正在截图（上一次还没结束），请稍后重试")
	}
	defer c.endCapture(request.AWB)

	// 截图串行排队：前面的票没截完就等，避免多个页面同时抢浏览器和航司站点。
	release, err := c.acquireSlot(ctx, request.AWB)
	if err != nil {
		return nil, friendlyCaptureError(err)
	}
	defer release()

	deadline := time.Now().Add(captureTotalBudget)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	primary, primaryErr := c.captureStage(ctx, deadline, primaryCaptureMax, func(stageCtx context.Context) (*Result, error) {
		return c.capturePrimary(stageCtx, request)
	})
	if primaryErr == nil {
		return primary, nil
	}
	primaryErr = friendlyCaptureError(primaryErr)
	targets := c.fallbackTargets(request)
	if len(targets) == 0 {
		return nil, primaryErr
	}
	log.Printf("[截图] %s 主站截图失败：%v；改用兜底站点再试", request.AWB, primaryErr)
	lastErr := error(nil)
	for _, target := range targets {
		if time.Until(deadline) < 5*time.Second {
			log.Printf("[截图] %s 截图总预算用尽（%s），不再尝试后面的兜底站", request.AWB, captureTotalBudget)
			break
		}
		stageBudget := fallbackCaptureTimeout
		if target.Jump {
			stageBudget = portalJumpTimeout
		}
		result, err := c.captureStage(ctx, deadline, stageBudget, func(stageCtx context.Context) (*Result, error) {
			if target.Jump {
				return c.capturePortalJump(stageCtx, request, target)
			}
			return c.captureFallback(stageCtx, request, target)
		})
		if err == nil {
			log.Printf("[截图] %s 已改用兜底站点截图：%s（%s）", request.AWB, target.URL, result.Source)
			return result, nil
		}
		if err != nil {
			err = friendlyCaptureError(err)
			lastErr = err
			log.Printf("[截图] %s 兜底站点截图失败（%s）：%v", request.AWB, target.URL, err)
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("%s；兜底站点也没截到结果（%s）", primaryErr.Error(), shortError(lastErr))
	}
	return nil, primaryErr
}

// stageTimeout 把本段超时压到「剩余预算」以内，避免兜底站一上来就 context deadline exceeded。
func (c *Capturer) stageTimeout(ctx context.Context, configured time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < configured {
			return remaining
		}
	}
	return configured
}

// captureStage 用「本段预算」和「总 deadline」的较小值跑一段截图。
func (c *Capturer) captureStage(
	parent context.Context,
	deadline time.Time,
	stageBudget time.Duration,
	run func(context.Context) (*Result, error),
) (*Result, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, fmt.Errorf("截图总预算用尽")
	}
	if stageBudget > remaining {
		stageBudget = remaining
	}
	stageCtx, cancel := context.WithTimeout(parent, stageBudget)
	defer cancel()
	return run(stageCtx)
}

// beginCapture 同一票同时只允许一次截图（手动点两下/通知与手点撞车时不做重复功）。
func (c *Capturer) beginCapture(awbNumber string) bool {
	_, loaded := c.capturing.LoadOrStore(awbNumber, struct{}{})
	return !loaded
}

// acquireSlot 排队拿截图名额：截图串行执行，同一时刻只跑一票。
//
// 排队上限来自 CAPTURE_QUEUE_WAIT_SECONDS（默认 90 秒），也可以用调用方 ctx 提前取消。
func (c *Capturer) acquireSlot(ctx context.Context, awbNumber string) (func(), error) {
	if c == nil || c.slots == nil {
		return func() {}, nil
	}
	started := time.Now()
	wait := c.queueWait()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case c.slots <- struct{}{}:
		if waited := time.Since(started); waited > time.Second {
			log.Printf("[截图] %s 排队 %.1fs 后开始截图", awbNumber, waited.Seconds())
		}
		return func() { <-c.slots }, nil
	case <-timer.C:
		return nil, fmt.Errorf("前面还有截图没完成（已排队 %s），请稍后重试", formatSeconds(wait))
	case <-ctx.Done():
		return nil, fmt.Errorf("排队等截图被取消：%w", ctx.Err())
	}
}

// queueWait 排队等待上限。
func (c *Capturer) queueWait() time.Duration {
	seconds := 90
	if c.settings != nil && c.settings.CaptureQueueWaitSeconds > 0 {
		seconds = c.settings.CaptureQueueWaitSeconds
	}
	return time.Duration(seconds) * time.Second
}

func (c *Capturer) endCapture(awbNumber string) {
	c.capturing.Delete(awbNumber)
}

// friendlyCaptureError 把「上下文被取消/超时」这类技术错误翻成看得懂的话。
//
// 服务重启时正在跑的截图会被取消，日志里原来只写 context canceled，看着像截图坏了。
func friendlyCaptureError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("截图被取消（服务停止或重启时会这样），可稍后重试")
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("截图超时（站点太慢或网络不通），可稍后重试或调大该航司的 capture.timeout")
	}
	return err
}

// ready 检查截图能力与规则是否可用。
func (c *Capturer) ready(request Request) error {
	if c == nil || c.settings == nil || !c.settings.CaptureEnabled {
		return fmt.Errorf("截图未启用")
	}
	if request.Rule == nil {
		return fmt.Errorf("缺少航司规则")
	}
	if strings.EqualFold(request.Rule.CaptureMode(), "off") {
		return fmt.Errorf("该航司已关闭截图")
	}
	return nil
}

// capturePrimary 在航司自己的站点上截图（原有流程 + 结果校验）。
func (c *Capturer) capturePrimary(ctx context.Context, request Request) (*Result, error) {
	target, err := captureURL(request)
	if err != nil {
		return nil, err
	}
	settings := captureSettings(request.Rule)
	timeout := c.stageTimeout(ctx, c.timeout(settings))
	headless := c.settings.CaptureHeadless
	if raw, exists := request.Rule.Capture["headless"]; exists {
		headless = anyval.Truthy(raw)
	}

	page, err := c.newPage(ctx, request.Rule, headless, timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = page.Close() }()

	if err := page.Timeout(timeout).Navigate(target); err != nil {
		return nil, fmt.Errorf("打开航司页面失败：%s", shortError(err))
	}
	// SPA（如维珍）可能永远不触发 load 事件：这里只等一小会儿，
	// 不能把整份超时预算耗在 WaitLoad 上，否则后面的步骤都没有时间可用。
	_ = page.Timeout(minDuration(timeout, 10*time.Second)).WaitLoad()

	// 先点掉 cookie 同意条：有的站点会用它盖住结果区，甚至拦住填单/点击。
	acceptCookieConsent(page, timeout)

	steps := captureSteps(request.Rule)
	for _, raw := range steps {
		step := anyval.AsMap(adapters.RenderValue(raw, request.Rule, request.AWB))
		if err := adapters.RunBrowserStep(page, step, timeout); err != nil {
			return nil, err
		}
	}
	if len(steps) == 0 && captureAutofill(request.Rule) {
		filled, evalErr := autofill(page, request.AWB, timeout)
		if !filled {
			// 有些站点（维珍）的追踪地址里已经带了单号，打开即自动查询，
			// 页面上没有可填的输入框是正常现象；这种情况继续等结果就行。
			if !urlCarriesAWB(target, request.AWB) {
				if evalErr != nil {
					return nil, fmt.Errorf("自动填单失败：页面没有响应（%s），"+
						"通常是站点加载太慢，可调大该航司 capture.timeout", shortError(evalErr))
				}
				return nil, fmt.Errorf("自动填单失败：页面上找不到运单输入框（如需按 URL 自动查询，" +
					"可在规则里设置 capture.autofill=false）")
			}
		}
	}

	// 有的航司（如国航）必须过验证码才会出结果区：交给适配器里的专用流程把页面带到结果页。
	if prepare := strings.TrimSpace(anyval.AsString(settings["prepare"])); prepare != "" {
		if err := adapters.PrepareCapture(page, prepare, request.AWB, timeout); err != nil {
			return nil, fmt.Errorf("截图前准备失败：%s", shortError(err))
		}
	}

	if err := waitForResult(page, settings, request, timeout); err != nil {
		return nil, err
	}

	// 有的航司会对自动化会话回一个「会话失效」之类的错误页（如大韩的 ESC401）：
	// 这种页面截下来只会误导人。站点自己写着「刷新后重试」时，先按它说的做一次。
	if failureText := strings.TrimSpace(anyval.AsString(settings["fail_on_text"])); failureText != "" {
		found, checkErr := pageTextContains(page, failureText)
		if checkErr == nil && found && captureRetryOnReject(settings) {
			log.Printf("[截图] %s 页面出现「%s」，按站点提示刷新后重试一次", request.AWB, failureText)
			if reloadErr := page.Reload(); reloadErr == nil {
				_ = page.Timeout(minDuration(timeout, 15*time.Second)).WaitLoad()
				c.runCaptureSteps(page, request, timeout)
				_ = waitForResult(page, settings, request, timeout)
				found, checkErr = pageTextContains(page, failureText)
			}
		}
		if checkErr == nil && found {
			return nil, fmt.Errorf("页面出现「%s」，说明航司拒绝了这次查询（不是结果页），已跳过截图", failureText)
		}
	}

	// 页面必须真的展示了这票的结果：查询失败/被拦时页面停在空表单上，
	// 截下来既没有航司信息也没有落地时间，只会误导人。
	if err := verifyCapturedContent(page, request.AWB, settings, timeout); err != nil {
		return nil, err
	}

	// 需要时先把「详细轨迹」区块隐藏掉，截出来的图比事后裁剪更干净。
	trimCaptureBlocks(page, settings, timeout)

	quality := 75
	var data []byte
	if selector := strings.TrimSpace(anyval.AsString(settings["selector"])); selector != "" {
		element, elementErr := page.Timeout(timeout).Element(selector)
		if elementErr != nil {
			return nil, fmt.Errorf("找不到截图区域：%s", selector)
		}
		data, err = element.Screenshot(proto.PageCaptureScreenshotFormatJpeg, quality)
	} else {
		fullPage := true
		if raw, exists := settings["full_page"]; exists {
			fullPage = anyval.Truthy(raw)
		}
		data, err = page.Screenshot(fullPage, &proto.PageCaptureScreenshot{
			Format:  proto.PageCaptureScreenshotFormatJpeg,
			Quality: &quality,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("截图失败：%s", shortError(err))
	}
	// 只留「航司基本信息」：截全页会把下方冗长的轨迹一起带上，图片又长又糊。
	// 企微里还要整体缩放才塞得进 2MB，字反而看不清。
	data, err = cropToBasicInfo(data, captureMaxHeight(c.settings, settings))
	if err != nil {
		return nil, err
	}
	compressed, width, height, err := compressJPEG(data, 2<<20)
	if err != nil {
		return nil, err
	}
	path, err := c.writeFile(request.AWB, compressed)
	if err != nil {
		return nil, err
	}
	return &Result{
		Path:        path,
		ContentType: "image/jpeg",
		Width:       width,
		Height:      height,
		Bytes:       len(compressed),
		Source:      "primary",
	}, nil
}

// captureFallback 在兜底站点上截一张结果页（不跑航司的填单步骤，直接等结果渲染）。
func (c *Capturer) captureFallback(ctx context.Context, request Request, target fallbackTarget) (*Result, error) {
	settings := captureSettings(request.Rule)
	timeout := c.stageTimeout(ctx, minDuration(c.timeout(settings), fallbackCaptureTimeout))
	headless := c.settings.CaptureHeadless
	if raw, exists := request.Rule.Capture["headless"]; exists {
		headless = anyval.Truthy(raw)
	}

	page, err := c.newPage(ctx, request.Rule, headless, timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = page.Close() }()

	if err := page.Timeout(timeout).Navigate(target.URL); err != nil {
		return nil, fmt.Errorf("打开兜底站点失败：%s", shortError(err))
	}
	_ = page.Timeout(minDuration(timeout, 8*time.Second)).WaitLoad()
	acceptCookieConsent(page, timeout)

	return c.waitAndShoot(page, request, settings, timeout, target.Label)
}

// capturePortalJump 经兜底门户跳到航司页面再截图。
//
// trackandtrace 这类门户只给「去航司查询」的链接（还带上运单号）。
// 直接截门户页等于没有航司信息，必须点进去（或按链接导航）后在航司页面上截。
func (c *Capturer) capturePortalJump(ctx context.Context, request Request, target fallbackTarget) (*Result, error) {
	settings := captureSettings(request.Rule)
	timeout := c.stageTimeout(ctx, minDuration(c.timeout(settings), portalJumpTimeout))
	headless := c.settings.CaptureHeadless
	if raw, exists := request.Rule.Capture["headless"]; exists {
		headless = anyval.Truthy(raw)
	}

	page, err := c.newPage(ctx, request.Rule, headless, timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = page.Close() }()

	if err := page.Timeout(timeout).Navigate(target.URL); err != nil {
		return nil, fmt.Errorf("打开兜底门户失败：%s", shortError(err))
	}
	_ = page.Timeout(minDuration(timeout, 10*time.Second)).WaitLoad()
	acceptCookieConsent(page, timeout)

	domain := airlineDomain(request.Rule)
	if domain == "" {
		return nil, fmt.Errorf("规则里没有航司域名，无法从兜底门户跳转")
	}
	portalHost := hostFromURL(target.URL)
	current, _ := page.Info()
	currentHost := ""
	if current != nil {
		currentHost = hostFromURL(current.URL)
	}
	// 门户自己也可能因为地址里带域名而「看起来」在航司站上，必须排除门户主机。
	alreadyOnAirline := currentHost != "" && currentHost != portalHost &&
		strings.Contains(currentHost, domain)
	if !alreadyOnAirline {
		// 门户的入口链接是前端渲染出来的，必须轮询等它出现（只查一次会扑空）。
		href, linkErr := waitPortalLink(page, domain, minDuration(timeout, 20*time.Second))
		if linkErr != nil {
			return nil, linkErr
		}
		log.Printf("[截图] 经兜底门户跳转到航司页面：%s", href)
		if navErr := page.Timeout(timeout).Navigate(href); navErr != nil {
			return nil, fmt.Errorf("经门户打开航司页面失败：%s", shortError(navErr))
		}
		_ = page.Timeout(minDuration(timeout, 10*time.Second)).WaitLoad()
		acceptCookieConsent(page, timeout)
	}

	// 门户只负责把页面带过去；落地页如果还要填单，补跑一遍航司自己的步骤（失败不致命）。
	c.runCaptureSteps(page, request, timeout)

	return c.waitAndShoot(page, request, settings, timeout, "portal")
}

// runCaptureSteps 在落地页上补跑航司的填单步骤（先等表单渲染出来，SPA 需要时间）。
func (c *Capturer) runCaptureSteps(page *rod.Page, request Request, timeout time.Duration) {
	steps := captureSteps(request.Rule)
	if len(steps) == 0 {
		return
	}
	// 第一个步骤的 selector 通常就是表单字段：等它出现再动手。
	if selector := anyval.AsString(anyval.AsMap(adapters.RenderValue(steps[0], request.Rule, request.AWB))["selector"]); selector != "" {
		if _, err := page.Timeout(minDuration(timeout, 20*time.Second)).Element(selector); err != nil {
			log.Printf("[截图] 门户落地页没等到表单（%s），直接等结果", selector)
			return
		}
	}
	for _, raw := range steps {
		step := anyval.AsMap(adapters.RenderValue(raw, request.Rule, request.AWB))
		if err := adapters.RunBrowserStep(page, step, timeout); err != nil {
			log.Printf("[截图] 门户落地页执行步骤失败（忽略，继续等结果）：%v", err)
			return
		}
	}
}

// waitPortalLink 轮询门户页上的航司入口链接（前端渲染，出现时间不定）。
func waitPortalLink(page *rod.Page, domain string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for {
		found, err := page.Timeout(minDuration(timeout, 10*time.Second)).Eval(findPortalLinkScript, domain)
		if err == nil && found != nil {
			if href := strings.TrimSpace(found.Value.Str()); href != "" {
				return href, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("兜底门户上没有 %s 的入口链接", domain)
		}
		sleep(page.GetContext(), 500*time.Millisecond)
	}
}

// findPortalLinkScript 在门户页上找指向航司域名的入口（返回解析后的绝对地址）。
const findPortalLinkScript = `(domain) => {
  const links = Array.from(document.querySelectorAll('a[href]'));
  const hit = links.find((link) => (link.href || '').toLowerCase().includes(domain));
  return hit ? hit.href : '';
}`

// waitAndShoot 等页面真正出现结果，然后按「只留基本信息」的规则截图落盘。
func (c *Capturer) waitAndShoot(
	page *rod.Page,
	request Request,
	settings map[string]any,
	timeout time.Duration,
	source string,
) (*Result, error) {
	// 不能「一看到没查到就放弃」：SPA 加载中会先显示「暂无数据」，
	// 过早判定会把本来能截到的页面放弃掉；这里统一等到超时再报原因。
	deadline := time.Now().Add(timeout)
	lastReason := ""
	for {
		if text, textErr := pageVisibleText(page, timeout); textErr == nil {
			if reason := captureFailureReason(text, request.AWB, settings); reason == "" {
				// 记一行画面摘要：出问题时能一眼看出截到的是结果页还是查询页。
				log.Printf("[截图] %s 兜底站点画面：%s", request.AWB, trimForLog(text, 90))
				break
			} else {
				lastReason = reason
			}
		}
		if time.Now().After(deadline) {
			if lastReason == "" {
				lastReason = "兜底站点没有返回结果"
			}
			return nil, fmt.Errorf("%s", lastReason)
		}
		sleep(page.GetContext(), 500*time.Millisecond)
	}

	quality := 75
	data, err := page.Screenshot(true, &proto.PageCaptureScreenshot{
		Format:  proto.PageCaptureScreenshotFormatJpeg,
		Quality: &quality,
	})
	if err != nil {
		return nil, fmt.Errorf("兜底站点截图失败：%s", shortError(err))
	}
	data, err = cropToBasicInfo(data, captureMaxHeight(c.settings, settings))
	if err != nil {
		return nil, err
	}
	compressed, width, height, err := compressJPEG(data, 2<<20)
	if err != nil {
		return nil, err
	}
	path, err := c.writeFile(request.AWB, compressed)
	if err != nil {
		return nil, err
	}
	return &Result{
		Path:        path,
		ContentType: "image/jpeg",
		Width:       width,
		Height:      height,
		Bytes:       len(compressed),
		Source:      source,
	}, nil
}

// fallbackTarget 兜底站点。
type fallbackTarget struct {
	// Label 来源标识：portal（门户跳转）/ fallback（规则显式配置）/ awbhub。
	Label string
	URL   string
	// Jump 是否需要先点进航司入口再截图（门户页必须跳转）。
	Jump bool
}

// fallbackCaptureTimeout 单个兜底站点的最长等待。
const fallbackCaptureTimeout = 20 * time.Second

// portalJumpTimeout 门户跳转要额外留出「点进去 + 航司页面加载」的时间。
const portalJumpTimeout = 45 * time.Second

// portalJumpURL 兜底门户的查询结果页：必须再点进航司入口才有真实数据。
// 直接截门户页只有「去航司查询」的链接，等于没有航司信息。
const portalJumpURL = "https://trackandtrace.com/zh-tw/track.html?track={awb}&carrier=aircargo&autodetect=true"

// fallbackTargets 主站截不到结果时依次尝试的兜底站点。
//
// 顺序（按运维要求）：规则里显式配的 fallback_url(s) → AWBHub 聚合站 →
// trackandtrace 门户跳转（打开门户 → 点航司入口 → 截航司结果页）。
func (c *Capturer) fallbackTargets(request Request) []fallbackTarget {
	settings := captureSettings(request.Rule)
	if raw, exists := settings["fallback"]; exists && !anyval.Truthy(raw) {
		return nil
	}
	primary, _ := captureURL(request)
	seen := map[string]bool{}
	if primary != "" {
		seen[primary] = true
	}
	targets := make([]fallbackTarget, 0, 4)
	add := func(label string, raw any, jump bool) {
		text := strings.TrimSpace(adapters.Render(anyval.AsString(raw), request.Rule, request.AWB))
		if !strings.HasPrefix(text, "http://") && !strings.HasPrefix(text, "https://") {
			return
		}
		if seen[text] {
			return
		}
		seen[text] = true
		targets = append(targets, fallbackTarget{Label: label, URL: text, Jump: jump})
	}
	for _, raw := range anyval.StringList(settings["fallback_urls"]) {
		add("fallback", raw, false)
	}
	add("fallback", settings["fallback_url"], false)
	// 1) AWBHub：真实聚合结果，优先。
	if c.settings != nil && c.settings.AWBHubFallback {
		add("awbhub", adapters.AWBHubTrackURL(request.AWB), false)
	}
	// 2) trackandtrace 门户跳转：规则里配了门户就用它，否则用内置地址。
	if capturePortalFallback(c.settings, settings) {
		entry := any("")
		if request.Rule != nil {
			entry = request.Rule.Request["portal_url"]
		}
		if strings.TrimSpace(anyval.AsString(entry)) == "" {
			entry = portalJumpURL
		}
		add("portal", entry, true)
	}
	return targets
}

// captureTotalBudget 单次截图（主站 + 所有兜底站）的总预算。
const captureTotalBudget = 120 * time.Second

// primaryCaptureMax 主站最多能占用的时间：导航挂住的站点（ERR_TIMED_OUT）不能吃光兜底预算。
const primaryCaptureMax = 75 * time.Second

// captureRetryOnReject 撞到「航司拒绝」时是否刷新重试一次（默认重试）。
func captureRetryOnReject(settings map[string]any) bool {
	if raw, exists := settings["retry_on_reject"]; exists {
		return anyval.Truthy(raw)
	}
	return true
}

// capturePortalFallback 是否允许走「门户跳转」兜底（规则里可单独关掉）。
func capturePortalFallback(base *config.Settings, settings map[string]any) bool {
	if raw, exists := settings["portal_fallback"]; exists {
		return anyval.Truthy(raw)
	}
	if base == nil {
		return true
	}
	return base.CapturePortalFallback
}

/* ------------------------------------------------------- 截图内容校验 */

// captureNotFoundPatterns 页面上出现这些字样就说明「没查到」，不该截图。
//
// 只收强信号：结果页里偶尔出现的「暂无」之类不算，否则会把正常的图判没。
var captureNotFoundPatterns = []string{
	"未找到", "没有找到", "未查询到", "无此运单", "查无此单", "查询无结果",
	"no data", "no results", "no tracking information", "not found", "invalid air waybill",
}

// captureResultSignals 结果页常见字段；命中两个以上算「像结果页」。
var captureResultSignals = []string{
	"航班", "班次", "起飞", "到达", "落地", "件数", "运单号", "批次", "目的地",
	"flight", "departure", "arrival", "pieces", "milestone", "shipment",
}

// captureDataMarkers 只有真正的结果页才会出现的数据痕迹：
// 航班号、件数、时间、日期。查询页/落地页只有表单和说明文字，这些一个都没有。
//
// 航班号必须用 \b 卡住词边界：AWBHub 的查询首页/航司列表里有「AWB 112」「IATA MU · AWB 112」
// 这类文字，不加边界会被当成航班号（曾因此把查询首页当成结果页截下来）。
var captureDataMarkers = []*regexp.Regexp{
	regexp.MustCompile(`\b[A-Z]{2}\s?\d{2,4}\b`),
	regexp.MustCompile(`\d+\s*(?:件|pcs|pieces)`),
	regexp.MustCompile(`\d{1,2}:\d{2}`),
	regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`),
	regexp.MustCompile(`\d{1,2}\s*月\s*\d{1,2}\s*日`),
}

// hasDataMarker 页面里有没有航班号/件数/时间这类真实结果数据。
func hasDataMarker(text string) bool {
	for _, marker := range captureDataMarkers {
		if marker.MatchString(text) {
			return true
		}
	}
	return false
}

const visibleTextScript = `() => (document.body ? document.body.innerText : '')`

// verifyCapturedContent 截图前确认页面真的展示了这票的结果。
func verifyCapturedContent(page *rod.Page, awbNumber string, settings map[string]any, timeout time.Duration) error {
	if raw, exists := settings["verify"]; exists && !anyval.Truthy(raw) {
		return nil
	}
	text, err := pageVisibleText(page, timeout)
	if err != nil {
		return fmt.Errorf("读取页面内容失败：%s", shortError(err))
	}
	if reason := captureFailureReason(text, awbNumber, settings); reason != "" {
		// 失败时把页面画面前 90 字打进日志：一眼能看出是空表单、拦截页还是查询首页。
		url := ""
		if info, infoErr := page.Info(); infoErr == nil && info != nil {
			url = info.URL
		}
		log.Printf("[截图] %s 页面没有结果：%s（%s）画面：%s", awbNumber, reason, url, trimForLog(text, 90))
		return fmt.Errorf("%s", reason)
	}
	return nil
}

// pageVisibleText 取页面上看得见的文字（innerText 不含隐藏元素与输入框里的值）。
func pageVisibleText(page *rod.Page, timeout time.Duration) (string, error) {
	result, err := page.Timeout(minDuration(timeout, 10*time.Second)).Eval(visibleTextScript)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", nil
	}
	return result.Value.Str(), nil
}

// captureFailureReason 判断截图内容是否算「没查到结果」；返回空串表示有结果。
func captureFailureReason(text, awbNumber string, settings map[string]any) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "页面没有内容（可能加载失败或被拦了），已跳过截图"
	}
	if pattern, found := matchNotFound(trimmed); found {
		return fmt.Sprintf("页面提示「%s」，说明没查到结果，已跳过截图", pattern)
	}
	if !captureRequireAWB(settings) {
		return ""
	}
	// 光有运单号/字段名不算：聚合站没有数据时会跳回查询页，页面里照样有「运单号」「查询」这些字。
	// 必须有航班号、件数、时间、日期这类真实数据，才认为截到了结果。
	if !hasDataMarker(trimmed) {
		return "页面上没有航班/时间/件数这类结果数据（多半还停在查询页），已跳过截图"
	}
	if containsSerial(trimmed, awbSerial(awbNumber)) || containsSerial(trimmed, awbDigits(awbNumber)) {
		return ""
	}
	// 运单号没显示出来时退一步：结果页一般会有航班/落地/件数这些字段。
	if countResultSignals(strings.ToLower(trimmed)) >= 2 {
		return ""
	}
	return "页面上没看到这票的查询结果（多半是空表单页或站点没返回数据），已跳过截图"
}

// matchNotFound 命中「没查到」的强信号。
func matchNotFound(text string) (string, bool) {
	lowered := strings.ToLower(text)
	for _, pattern := range captureNotFoundPatterns {
		if strings.Contains(lowered, pattern) {
			return pattern, true
		}
	}
	return "", false
}

// captureRequireAWB 页面是否必须显示运单号（默认必须）。
func captureRequireAWB(settings map[string]any) bool {
	if raw, exists := settings["require_awb"]; exists {
		return anyval.Truthy(raw)
	}
	return true
}

func countResultSignals(lowered string) int {
	count := 0
	for _, signal := range captureResultSignals {
		if strings.Contains(lowered, signal) {
			count++
		}
	}
	return count
}

// awbSerial 取运单号里的 8 位序号（014-24865153 → 24865153）。
func awbSerial(awbNumber string) string {
	digits := awbDigits(awbNumber)
	if len(digits) < 8 {
		return digits
	}
	return digits[len(digits)-8:]
}

// awbDigits 取运单号里的全部数字（014-24865153 → 01424865153）。
func awbDigits(awbNumber string) string {
	digits := make([]byte, 0, len(awbNumber))
	for index := 0; index < len(awbNumber); index++ {
		if awbNumber[index] >= '0' && awbNumber[index] <= '9' {
			digits = append(digits, awbNumber[index])
		}
	}
	return string(digits)
}

// containsSerial 在文本里找 8 位序号，要求前后不是数字
// （014-24865153 / 014 24865153 / 01424865153 都算命中，11 位快递单号里的片段不算）。
func containsSerial(text, serial string) bool {
	if serial == "" {
		return false
	}
	for offset := 0; offset < len(text); {
		index := strings.Index(text[offset:], serial)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(serial)
		beforeOK := start == 0 || !isDigitByte(text[start-1])
		afterOK := end >= len(text) || !isDigitByte(text[end])
		if beforeOK && afterOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func isDigitByte(char byte) bool { return char >= '0' && char <= '9' }

func (c *Capturer) newPage(ctx context.Context, rule *rules.Rule, headless bool, timeout time.Duration) (*rod.Page, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("截图器已关闭")
	}
	if c.browser == nil {
		binary, err := adapters.BrowserBinaryFor(c.settings)
		if err != nil {
			c.mu.Unlock()
			return nil, err
		}
		profileDir := filepath.Join(c.settings.BaseDir, "data", "browser", "capture")
		proxy := proxyFor(rule, c.settings)
		browser, controller, err := launchCaptureBrowser(binary, profileDir, headless, proxy)
		if err != nil {
			c.mu.Unlock()
			return nil, err
		}
		c.browser = browser
		c.launcher = controller
	}
	browser := c.browser
	c.mu.Unlock()

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, fmt.Errorf("创建截图页面失败：%s", shortError(err))
	}
	// 页面本身留出富余：某一步超时只应该让那一步失败，
	// 不能把整页的 context 一起取消（否则后面所有 CDP 调用都会立刻报超时）。
	page = page.Context(ctx).Timeout(timeout + 60*time.Second)
	if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width: 1440, Height: 900, DeviceScaleFactor: 1, Mobile: false,
	}); err != nil {
		_ = page.Close()
		return nil, fmt.Errorf("设置截图视口失败：%s", shortError(err))
	}
	return page, nil
}

// autofill 尝试往运单输入框填单号并提交；返回是否成功，以及评估失败的原始错误。
func autofill(page *rod.Page, awb string, timeout time.Duration) (bool, error) {
	result, err := page.Timeout(minDuration(timeout, 15*time.Second)).Eval(autoFillScript, awb)
	if err != nil {
		return false, err
	}
	if result == nil || !result.Value.Bool() {
		return false, nil
	}
	return true, nil
}

// captureAutofill 规则可用 capture.autofill=false 关掉「自动填单。
// （页面靠 URL 里的单号自动查询时，去填框反而会打乱结果）。
func captureAutofill(rule *rules.Rule) bool {
	if rule == nil || rule.Capture == nil {
		return true
	}
	if raw, exists := rule.Capture["autofill"]; exists {
		return anyval.Truthy(raw)
	}
	return true
}

// urlCarriesAWB 判断截图地址里是否已经带了运单号（带横线或不带都算）。
func urlCarriesAWB(target, awb string) bool {
	compact := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(awb)), "-", "")
	if compact == "" {
		return false
	}
	lowered := strings.ToUpper(target)
	if strings.Contains(lowered, compact) {
		return true
	}
	// 有的站点把前缀和序号分开拼（如 932-78915966 写成 93278915966 之外的形式）
	_, serial := splitAWBParts(compact)
	return serial != "" && strings.Contains(lowered, serial)
}

// splitAWBParts 拆出 3 位航司代码与 8 位序号。
func splitAWBParts(compact string) (string, string) {
	if len(compact) <= 3 {
		return compact, ""
	}
	return compact[:3], compact[3:]
}

// waitForResult 等结果渲染出来：优先 wait_for 选择器，其次 wait_for_text 文案。
// 都没配就按 wait_ms 固定等待。
func waitForResult(page *rod.Page, settings map[string]any, request Request, timeout time.Duration) error {
	waitMS := 0
	if parsed, ok := anyval.Int(settings["wait_ms"]); ok && parsed >= 0 {
		waitMS = parsed
	}

	if selector := strings.TrimSpace(anyval.AsString(settings["wait_for"])); selector != "" {
		element, waitErr := page.Timeout(timeout).Element(selector)
		if waitErr != nil {
			return fmt.Errorf("等待结果区域超时：%s", selector)
		}
		if waitErr := element.WaitVisible(); waitErr != nil {
			return fmt.Errorf("结果区域未显示：%s", selector)
		}
		settle(page, waitMS, 1200)
		return nil
	}

	if text := strings.TrimSpace(adapters.Render(
		anyval.AsString(settings["wait_for_text"]), request.Rule, request.AWB)); text != "" {
		deadline := time.Now().Add(timeout)
		for {
			found, err := pageTextContains(page, text)
			if err == nil && found {
				settle(page, waitMS, 1200)
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("等待页面出现「%s」超时（%s）", text, formatSeconds(timeout))
			}
			sleep(page.GetContext(), 500*time.Millisecond)
		}
	}

	if waitMS == 0 {
		waitMS = 2500
	}
	if waitMS > 0 {
		sleep(page.GetContext(), time.Duration(waitMS)*time.Millisecond)
	}
	return nil
}

// settle 命中等待条件后再停一会儿，等结果区域把内容真正画出来
// （结果容器刚显示时里面的文字/表格往往还差一帧）。
func settle(page *rod.Page, configured, fallback int) {
	waitMS := configured
	if waitMS <= 0 {
		waitMS = fallback
	}
	if waitMS > 0 {
		sleep(page.GetContext(), time.Duration(waitMS)*time.Millisecond)
	}
}

// pageTextContains 页面可见文本里是否已包含目标文案。
func pageTextContains(page *rod.Page, text string) (bool, error) {
	expression := fmt.Sprintf(
		`() => !!(document.body && document.body.innerText && document.body.innerText.indexOf(%s) >= 0)`,
		strconv.Quote(text))
	result, err := page.Timeout(5 * time.Second).Eval(expression)
	if err != nil {
		return false, err
	}
	if result == nil {
		return false, nil
	}
	return result.Value.Bool(), nil
}

// minDuration 取较小的那个时长。
func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

// formatSeconds 输出「120s」这类可读文案。
func formatSeconds(value time.Duration) string {
	return strconv.FormatFloat(value.Seconds(), 'g', -1, 64) + "s"
}

// launchCaptureBrowser 启动截图浏览器，并在 profile 被占用时自愈。
//
// 后端被强杀（IDE 停止、任务管理器结束进程）时，截图用的 Chrome 会留成孤儿进程，
// 一直占着 data/browser/capture：下次启动就会报
// 「启动浏览器失败：[launcher] Failed to get the debug url」。这里依次尝试：
//  1. 直接用主 profile。
//  2. 清掉上次残留的单例锁文件后重试；
//  3. 仍被占用则退到本进程专用 profile（截图能出，只是没有历史登录态）。
func launchCaptureBrowser(
	binary, profileDir string,
	headless bool,
	proxyURL string,
) (*rod.Browser, *launcher.Launcher, error) {
	browser, controller, err := adapters.LaunchChrome(binary, profileDir, headless, proxyURL)
	if err == nil {
		applyCaptureDevice(browser)
		return browser, controller, nil
	}
	firstErr := err

	clearProfileSingleton(profileDir)
	if browser, controller, retryErr := adapters.LaunchChrome(binary, profileDir, headless, proxyURL); retryErr == nil {
		applyCaptureDevice(browser)
		return browser, controller, nil
	}

	fallback := fmt.Sprintf("%s-run%d", profileDir, os.Getpid())
	if browser, controller, fallbackErr := adapters.LaunchChrome(binary, fallback, headless, proxyURL); fallbackErr == nil {
		log.Printf("[截图] 主 profile 被占用（多半是上次没退干净的 Chrome），改用 %s", fallback)
		applyCaptureDevice(browser)
		return browser, controller, nil
	}
	return nil, nil, firstErr
}

// applyCaptureDevice 给截图浏览器一个常规笔记本设备指纹。
//
// 国航（瑞数风控）只对「带设备覆盖」的浏览器返回真正的 Vue 页面，否则给一个空壳页。
// 截图就永远等不到结果区；其它航司用同一套指纹也没有副作用。
func applyCaptureDevice(browser *rod.Browser) {
	if browser == nil {
		return
	}
	// rod 的这个调用不返回错误，只把设备指纹挂到浏览器上，新开的页面都会用。
	browser.DefaultDevice(devices.LaptopWithMDPIScreen.Landscape())
}

// clearProfileSingleton 删掉 Chrome 用户目录里的单例锁文件（进程已退出时它们是残留）。
func clearProfileSingleton(profileDir string) {
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie", "lockfile"} {
		path := filepath.Join(profileDir, name)
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			_ = os.Remove(path)
		}
	}
}

func (c *Capturer) timeout(settings map[string]any) time.Duration {
	seconds := c.settings.CaptureTimeout
	if parsed, ok := anyval.Float(settings["timeout"]); ok && parsed > 0 {
		seconds = parsed
	}
	if seconds <= 0 {
		seconds = 45
	}
	return time.Duration(seconds * float64(time.Second))
}

func (c *Capturer) writeFile(awb string, data []byte) (string, error) {
	directory := strings.TrimSpace(c.settings.CaptureDir)
	if directory == "" {
		directory = filepath.Join(c.settings.BaseDir, "data", "screenshots")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", fmt.Errorf("创建截图目录失败：%w", err)
	}
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		random = []byte{0, 0, 0, 0}
	}
	name := fmt.Sprintf("%s-%s-%s.jpg", time.Now().Format("20060102-150405"),
		strings.ReplaceAll(awb, "/", "_"), hex.EncodeToString(random))
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("写入截图失败：%w", err)
	}
	return path, nil
}

// airlineDomain 从规则里推断航司域名（在兜底门户上找入口链接用）。
func airlineDomain(rule *rules.Rule) string {
	if rule == nil {
		return ""
	}
	candidates := []string{
		anyval.AsString(rule.Capture["url"]),
		rule.SourceURL,
		anyval.AsString(rule.Request["page_url"]),
	}
	for _, raw := range candidates {
		if host := hostFromURL(raw); host != "" {
			return registrableDomain(host)
		}
	}
	return ""
}

func hostFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Hostname()))
}

// registrableDomain 取可匹配的域名：cargo.koreanair.com → koreanair.com；
// ana.co.jp → ana.co.jp（二级后缀保留三段）；IP 原样返回。
func registrableDomain(host string) string {
	host = strings.TrimPrefix(host, "www.")
	if isIPv4(host) {
		return host
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	if second := parts[len(parts)-2]; len(second) <= 3 {
		return strings.Join(parts[len(parts)-3:], ".")
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

func isIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil || number < 0 || number > 255 {
			return false
		}
	}
	return true
}

// FallbackStep 兜底链路上的一步（设置页展示用，与实际执行顺序一致）。
type FallbackStep struct {
	Order   int    `json:"order"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	Detail  string `json:"detail"`
}

// Info 设置页要展示的截图能力与兜底规则。
type Info struct {
	Enabled          bool           `json:"enabled"`
	Headless         bool           `json:"headless"`
	MaxHeight        int            `json:"max_height"`
	EvidenceFallback bool           `json:"evidence_fallback"`
	Steps            []FallbackStep `json:"steps"`
	Checks           []string       `json:"checks"`
	Notes            []string       `json:"notes"`
}

// Describe 汇总截图能力、兜底顺序和判定规则（设置页展示用）。
func Describe(settings *config.Settings) Info {
	if settings == nil {
		settings = config.Get()
	}
	maxHeight := settings.CaptureMaxHeight
	if maxHeight <= 0 {
		maxHeight = 0 // 0 表示不裁剪
	}
	return Info{
		Enabled:          settings.CaptureEnabled,
		Headless:         settings.CaptureHeadless,
		MaxHeight:        maxHeight,
		EvidenceFallback: settings.CaptureEvidenceFallback,
		Steps: []FallbackStep{
			{Order: 1, Label: "航司自己的查询页", Enabled: settings.CaptureEnabled,
				Detail: "按航司规则里的 capture 步骤填单、等结果；空页面/被拦页面直接判失败"},
			{Order: 2, Label: "AWBHub 聚合站", Enabled: settings.CaptureEnabled && settings.AWBHubFallback,
				Detail: "https://awbhub.com/zh-cn/track/{awb}（真实聚合结果，优先）"},
			{Order: 3, Label: "trackandtrace 门户跳转", Enabled: settings.CaptureEnabled && settings.CapturePortalFallback,
				Detail: "打开 https://trackandtrace.com/zh-tw/ 的查询结果页 → 点航司入口 → 截航司结果页"},
		},
		Checks: []string{
			"页面必须有航班号、件数、时间或日期这类真实数据，只有「运单号/航班」这些字不算（挡住聚合站的查询首页）",
			"页面要能看到该运单号（或 8 位序号），或至少 2 个结果字段（航班/到达/件数…）",
			"页面出现「未找到 / 无数据 / not found」这类字样直接判失败",
			"航司拒绝查询（如大韩 ESC401）先按提示刷新重试一次，仍失败则不截图",
			"截图只保留顶部若干像素，详细轨迹不截",
			"截图失败不自己生成图片，通知里改为航司来源链接",
		},
		Notes: []string{
			"规则里可用 capture.fallback=false 关闭兜底、portal_fallback=false 关闭门户跳转",
			"单家航司可配 fallback_url / fallback_urls 指定自己的兜底地址",
		},
	}
}

// cookieConsentScript 点掉页面上的 cookie 同意条。
//
// 不少航司站点用同意条盖住结果区（甚至拦住点击），不点掉截出来的图就没有航司信息。
// 先按常见组件的固定 id 点，再退到按按钮文案匹配。
const cookieConsentScript = `() => {
  const known = [
    '#onetrust-accept-btn-handler',
    '#CybotCookiebotDialogBodyButtonAccept',
    '#CybotCookiebotDialogBodyLevelButtonLevelOptinAllowAll',
    '#didomi-notice-agree-button',
    '#hs-eu-confirmation-button',
    'button.cc-allow',
    '[data-testid="cookie-accept"]',
    '[data-cy="cookie-accept"]',
    '[aria-label*="accept" i]',
    '[aria-label*="同意"]',
    '[aria-label*="Accept"]'
  ];
  const pattern = /^(accept( all)?( cookies)?|accept all cookies|i accept|allow all|agree|got it|同意|接受|允許|允许全部|全部接受|我知道了)$/i;
  const visible = (el) => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const clickIfAny = (el) => { try { el.click(); return true; } catch (error) { return false; } };
  for (const selector of known) {
    for (const el of document.querySelectorAll(selector)) {
      if (visible(el) && clickIfAny(el)) return 'selector:' + selector;
    }
  }
  for (const el of document.querySelectorAll('button, a, [role=button], input[type=button], input[type=submit]')) {
    if (!visible(el)) continue;
    const label = ((el.innerText || el.value || el.getAttribute('aria-label') || '') + '').trim();
    if (label && pattern.test(label) && clickIfAny(el)) return 'text:' + label;
  }
  return '';
}`

// cookieHideScript 兜底：同意条点不掉（自定义组件/点了也没消失）时把它隐藏掉，别挡住结果区。
const cookieHideScript = `() => {
  const selectors = [
    '#onetrust-banner-sdk', '#onetrust-consent-sdk', '#CybotCookiebotDialog',
    '.cc-window', '#didomi-host', '#hs-eu-cookie-confirmation',
    '[class*="cookie-banner"]', '[class*="cookie-consent"]', '[class*="cookie-notice"]',
    '[id*="cookie-banner"]', '[id*="cookie-consent"]'
  ];
  let hidden = 0;
  for (const selector of selectors) {
    for (const el of document.querySelectorAll(selector)) {
      const style = getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      if (style.display === 'none') continue;
	      // 只处理浮层/横条，避免误伤正文里的「cookie 政策」段落
        el.style.setProperty('display', 'none', 'important');
        hidden++;
      }
    }
  }
  return hidden;
}`

// acceptCookieConsent 尽量点掉 cookie 同意条（点不掉就隐藏），避免挡住截图。
func acceptCookieConsent(page *rod.Page, timeout time.Duration) {
	if page == nil {
		return
	}
	if result, err := page.Timeout(minDuration(timeout, 10*time.Second)).Eval(cookieConsentScript); err == nil {
		if clicked := result.Value.Str(); clicked != "" {
			log.Printf("[截图] 已点掉 cookie 同意条：%s", clicked)
			sleep(page.GetContext(), 300*time.Millisecond)
		}
	}
	if result, err := page.Timeout(minDuration(timeout, 5*time.Second)).Eval(cookieHideScript); err == nil {
		if hidden := result.Value.Int(); hidden > 0 {
			log.Printf("[截图] 已隐藏 %d 处 cookie 提示条", hidden)
		}
	}
}

// trimForLog 把页面文字压成一行短摘要，方便日志里核对截到了什么。
func trimForLog(text string, limit int) string {
	cleaned := strings.Join(strings.Fields(text), " ")
	runes := []rune(cleaned)
	if len(runes) <= limit {
		return cleaned
	}
	return string(runes[:limit]) + "…"
}

// captureURL 规则里配置的截图地址（优先 capture.url，其次 source_url / request.page_url）。
func captureURL(request Request) (string, error) {
	rule := request.Rule
	candidates := []string{}
	if raw := strings.TrimSpace(anyval.AsString(rule.Capture["url"])); raw != "" {
		candidates = append(candidates, raw)
	}
	if raw := strings.TrimSpace(rule.SourceURL); raw != "" {
		candidates = append(candidates, raw)
	}
	if raw := strings.TrimSpace(anyval.AsString(rule.Request["page_url"])); raw != "" {
		candidates = append(candidates, raw)
	}
	for _, candidate := range candidates {
		rendered := adapters.Render(candidate, rule, request.AWB)
		if strings.HasPrefix(rendered, "http://") || strings.HasPrefix(rendered, "https://") {
			return rendered, nil
		}
	}
	return "", fmt.Errorf("航司规则没有可用的绝对截图地址")
}

func captureSettings(rule *rules.Rule) map[string]any {
	if rule == nil || rule.Capture == nil {
		return map[string]any{}
	}
	return rule.Capture
}

func captureSteps(rule *rules.Rule) []any {
	if rule == nil {
		return nil
	}
	if steps := anyval.RawList(rule.Capture["steps"]); len(steps) > 0 {
		return steps
	}
	if strings.EqualFold(rule.Adapter, "playwright") {
		return anyval.RawList(rule.Request["steps"])
	}
	return nil
}

func proxyFor(rule *rules.Rule, settings *config.Settings) string {
	if rule != nil {
		if raw := strings.TrimSpace(anyval.AsString(rule.Capture["proxy"])); raw != "" {
			return raw
		}
		if proxy := adapters.ResolveProxy(rule.Request); proxy != "" {
			return proxy
		}
	}
	if settings != nil && strings.TrimSpace(settings.ProxyURL) != "" {
		return settings.ProxyURL
	}
	// 环境变量里没有代理时，回退读 Windows 系统代理（注册表）：
	// Go 的 http.ProxyFromEnvironment 在 Windows 上也会用它，这样
	// 截图浏览器与数据抓取走同一个出口（如维珍 932 直连打不开接口）。
	return systemProxyURL()
}

func shortError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	return text
}

func sleep(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// 截图只保留「航司基本信息」：截全页会把下方的详细轨迹一起带上，
// 图片又长又糊（超 2MB 还会整体缩小，文字更难读）。
const defaultCaptureMaxHeight = 1200

// hideBlocksScript 把配置里的轨迹区块隐藏掉（display:none 会收掉占位，页面变短）。
const hideBlocksScript = `(selectors) => {
  let hidden = 0;
  for (const selector of selectors) {
    let nodes = [];
    try { nodes = document.querySelectorAll(selector); } catch (error) { continue; }
    for (const node of nodes) {
      if (!node) continue;
      node.style.setProperty('display', 'none', 'important');
      hidden++;
    }
  }
  return hidden;
}`

// captureMaxHeight 解析本次截图的保留高度：规则里的 max_height 优先。
// 其次看全局配置；0 表示不裁剪（要完整长图时用）。
func captureMaxHeight(base *config.Settings, capture map[string]any) int {
	if parsed, ok := anyval.Int(capture["max_height"]); ok {
		if parsed < 0 {
			return 0
		}
		return parsed
	}
	if base == nil {
		return defaultCaptureMaxHeight
	}
	if base.CaptureMaxHeight < 0 {
		return 0
	}
	return base.CaptureMaxHeight
}

// trimCaptureBlocks 截图前隐藏「详细轨迹」这类区块（规则里的 trim_selectors）。
func trimCaptureBlocks(page *rod.Page, capture map[string]any, timeout time.Duration) {
	selectors := anyval.StringList(capture["trim_selectors"])
	if len(selectors) == 0 {
		return
	}
	result, err := page.Timeout(minDuration(timeout, 10*time.Second)).Eval(hideBlocksScript, selectors)
	if err != nil {
		log.Printf("[截图] 隐藏轨迹区块失败（忽略，继续截图）：%s", shortError(err))
		return
	}
	if result == nil {
		return
	}
	if hidden := result.Value.Int(); hidden > 0 {
		log.Printf("[截图] 已隐藏 %d 处轨迹区块：%v", hidden, selectors)
	}
}

// cropToBasicInfo 只保留图片顶部 maxHeight 像素；maxHeight<=0 或图片本来更矮时原样返回。
func cropToBasicInfo(data []byte, maxHeight int) ([]byte, error) {
	if maxHeight <= 0 {
		return data, nil
	}
	decoded, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("截图不是有效图片：%w", err)
	}
	if decoded.Height <= maxHeight {
		return data, nil
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("读取截图失败：%w", err)
	}
	bounds := source.Bounds()
	target := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), maxHeight))
	draw.Draw(target, target.Bounds(), source, bounds.Min, draw.Src)
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, target, &jpeg.Options{Quality: 82}); err != nil {
		return nil, fmt.Errorf("编码精简截图失败：%w", err)
	}
	return buffer.Bytes(), nil
}

// compressJPEG 保证图片不超过企微限制；必要时按 0.75 逐步缩放并重编码。
func compressJPEG(data []byte, maxBytes int) ([]byte, int, int, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("截图不是有效图片：%w", err)
	}
	width, height := config.Width, config.Height
	if len(data) <= maxBytes && format == "jpeg" {
		return data, width, height, nil
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("读取截图失败：%w", err)
	}
	if format != "jpeg" {
		// 统一存 JPEG，避免文件名/Content-Type 与实际格式不一致。
		var buffer bytes.Buffer
		if err := jpeg.Encode(&buffer, source, &jpeg.Options{Quality: 82}); err != nil {
			return nil, 0, 0, fmt.Errorf("编码截图失败：%w", err)
		}
		data = buffer.Bytes()
		if len(data) <= maxBytes {
			return data, width, height, nil
		}
	}
	for attempt := 0; attempt < 8; attempt++ {
		width = int(float64(width) * 0.75)
		height = int(float64(height) * 0.75)
		if width < 320 || height < 200 {
			break
		}
		scaled := scaleNearest(source, width, height)
		quality := 72 - attempt*4
		if quality < 45 {
			quality = 45
		}
		var buffer bytes.Buffer
		if err := jpeg.Encode(&buffer, scaled, &jpeg.Options{Quality: quality}); err != nil {
			return nil, 0, 0, fmt.Errorf("压缩截图失败：%w", err)
		}
		if buffer.Len() <= maxBytes {
			return buffer.Bytes(), width, height, nil
		}
		source = scaled
	}
	return nil, 0, 0, fmt.Errorf("截图超过企微 2MB 限制，压缩后仍过大")
}

func scaleNearest(source image.Image, width, height int) *image.RGBA {
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	bounds := source.Bounds()
	sourceWidth := bounds.Dx()
	sourceHeight := bounds.Dy()
	if sourceWidth <= 0 || sourceHeight <= 0 || width <= 0 || height <= 0 {
		return target
	}
	for y := 0; y < height; y++ {
		sy := bounds.Min.Y + y*sourceHeight/height
		for x := 0; x < width; x++ {
			sx := bounds.Min.X + x*sourceWidth/width
			target.Set(x, y, source.At(sx, sy))
		}
	}
	return target
}
