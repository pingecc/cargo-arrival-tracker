package adapters

import (
	"strings"
	"time"

	"github.com/go-rod/rod"

	"arrivaltracker/internal/ocr"
)

// 截图前准备（capture.prepare）。
//
// 有些航司的追踪页必须「填单号 → 过验证码 → 查一次」才会出现结果区，
// 光靠填输入框（capture 的自动填单）到不了结果页，比如国航（瑞数风控 + 4 位图形验证码）。
// 这里把航司自己的查询流程复用一遍，让页面停在结果页，截图器再去截图。

// PrepareCapture 按名字执行航司专用的截图前准备。
func PrepareCapture(page *rod.Page, name, awb string, timeout time.Duration) error {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "airchina":
		return airChinaPrepareCapture(page, awb, timeout)
	case "csair":
		return csairPrepareCapture(page, awb, timeout)
	case "":
		return nil
	default:
		return Errorf("未知的截图准备器：%s", name)
	}
}

// airChinaPrepareCapture 在国航追踪页上完成「查询 + 验证码」，直到结果区出现。
func airChinaPrepareCapture(page *rod.Page, awb string, timeout time.Duration) error {
	prefix, serial := splitAWB(strings.TrimSpace(awb))
	if strings.TrimSpace(serial) == "" {
		return Errorf("国航运单号不合法：%s", awb)
	}
	ctx := page.GetContext()
	deadline := time.Now().Add(timeout)

	// 瑞数挑战可能触发整页重载：以「Vue 已挂载 + 验证码图片可用」为就绪信号
	if !airChinaWaitMounted(page, ctx, airChinaReadyTimeout) {
		_ = page.Reload()
		_ = page.WaitLoad()
		if !airChinaWaitMounted(page, ctx, airChinaReadyTimeout) {
			return Errorf("国航追踪页未加载出查询区（可能被瑞数风控拦截或网络异常），请稍后重试")
		}
	}
	if err := airChinaStartSearch(page, prefix, serial); err != nil {
		return err
	}

	const attempts = 8
	for attempt := 1; attempt <= attempts; attempt++ {
		if airChinaResultShown(page) {
			return nil
		}
		if time.Now().After(deadline) {
			return Errorf("国航截图准备超时（%d 秒内验证码没有通过）", int(timeout.Seconds()))
		}

		imageURL := airChinaCaptchaURL(page)
		if imageURL == "" {
			airChinaRefreshCaptcha(page)
			sleepWithContext(ctx, 700*time.Millisecond)
			imageURL = airChinaCaptchaURL(page)
			if imageURL == "" {
				continue
			}
		}

		rawImage, fetchErr := airChinaFetchCaptcha(page, imageURL)
		if fetchErr != nil || !airChinaLooksLikeImage(rawImage) {
			airChinaRefreshCaptcha(page)
			sleepWithContext(ctx, 500*time.Millisecond)
			continue
		}

		code, ocrErr := ocr.Recognize(rawImage)
		if ocrErr != nil {
			return Errorf("国航验证码识别不可用：%v（服务器需安装 python3 与 ddddocr，"+
				"或用 OCR_PYTHON 指定解释器）", ocrErr)
		}
		code = strings.TrimSpace(code)
		if !airChinaCaptchaSane(code, airChinaCaptchaLength) {
			airChinaRefreshCaptcha(page)
			sleepWithContext(ctx, 400*time.Millisecond)
			continue
		}

		if submitErr := airChinaSubmitCaptcha(page, code); submitErr != nil {
			return submitErr
		}
		// 通过后页面会渲染结果区；没通过则验证码换图，下一轮重试
		if airChinaWaitResult(page, ctx, airChinaVerifyTimeout+airChinaQueryTimeout) {
			return nil
		}
	}
	return Errorf("国航验证码连续 %d 次未通过，放弃截图", attempts)
}

// airChinaResultShown 结果区（或「查无此单」）已渲染，且验证码遮罩已经收起。
func airChinaResultShown(page *rod.Page) bool {
	state := airChinaReadState(page)
	if state.Mask {
		return false
	}
	return state.Result || state.NotFound
}

// airChinaWaitResult 等结果区出现。
func airChinaWaitResult(page *rod.Page, ctx interface{ Done() <-chan struct{} }, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if airChinaResultShown(page) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		default:
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}
