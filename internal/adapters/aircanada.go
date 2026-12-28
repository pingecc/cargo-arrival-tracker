package adapters

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/parser"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 加拿大航空货运（Air Canada Cargo，运单号前缀 014）适配器。
//
// 页面 https://www.aircanada.com/cargo/tracking 是 Angular 应用，由 Akamai
// Bot Manager 把守，两道限制导致无法用普通 HTTP 客户端直连：
//  1. 网关接口 https://akamai-gw-cargo.digital.aircanada.com/cargo/flights/tracking/{awb}
//     直接请求返回 403 Access Denied（校验 TLS 指纹 + _abck 传感器 Cookie，
//     从浏览器里导出 Cookie 重放也会被拒）；
//  2. 同域另有免登录接口 rest-api/guest/tracking/station-detail/{awb}
//     （只需 AC-Transaction-ID 头），但只给站点件数、无航班与时间。
//
// 因此本适配器「像用户一样操作页面」：打开追踪页 → 填运单号 → 点查询 →
// 截获官网自己发出的网关响应 JSON → 解析。浏览器用 rod（CDP）驱动本机 Chrome/Edge。
//
// 注意：页面提交后 Angular 路由原地导航会清掉 Network 域缓存的响应体，
// 响应体要在事件到达时尽快读取（带短暂重试）；拿不到响应时回退解析页面渲染结果。
const (
	AirCanadaPageURL = "https://www.aircanada.com/cargo/tracking"
	// acPortalURL 经 trackandtrace 查 014：门户会给出带 ?awbnb= 的加航官方链接，
	// 从门户点过去之后加航的成功率明显更高。
	acPortalURL      = "https://trackandtrace.com/track.html?track={awb}&carrier=aircargo&autodetect=true"
	acAWBField       = `input[formcontrolname="airwayNumber"]`
	acSubmitButton   = `.loading-button-wrapper button`
	acAPIMarker      = "flights/tracking"
	acGuestURL       = "https://cargoservices.aircanadacargo.com/rest-api/guest/tracking/station-detail/"
	acStationMarker  = "station-detail"
	acProfileDirRel  = "data/browser/aircanada"
	acErrGenericText = "Sorry, something went wrong"
)

// AirCanadaAdapter 加拿大航空货运适配器（浏览器）。
type AirCanadaAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
}

// NewAirCanadaAdapter 构造适配器。
func NewAirCanadaAdapter() *AirCanadaAdapter { return &AirCanadaAdapter{} }

// Close 关闭浏览器（应用退出时调用）。
func (a *AirCanadaAdapter) Close() {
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

func (a *AirCanadaAdapter) ensureBrowser(headless bool, proxyURL string) (*rod.Browser, error) {
	if a.browser != nil {
		return a.browser, nil
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	profileDir := config.Get().BaseDir
	if profileDir != "" {
		profileDir = joinPath(profileDir, acProfileDirRel)
	} else {
		profileDir = acProfileDirRel
	}
	browser, controller, err := launchChrome(binary, profileDir, headless, proxyURL)
	if err != nil {
		return nil, err
	}
	a.browser = browser
	a.launcher = controller
	return browser, nil
}

// Fetch 查询一个运单。
func (a *AirCanadaAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	pageURL := firstNonEmpty(anyval.AsString(request["page_url"]), AirCanadaPageURL)
	timeout := time.Duration(config.Get().PlaywrightTimeout * float64(time.Second))
	if raw, ok := anyval.Float(request["timeout"]); ok && raw > 0 {
		timeout = time.Duration(raw * float64(time.Second))
	}
	headless := config.Get().BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}

	// 站方风控依赖浏览器指纹，串行执行
	proxy := resolveProxy(request)
	a.mu.Lock()
	log.Printf("[aircanada] %s 开始查询（timeout=%.0fs headless=%v proxy=%s）", awb, timeout.Seconds(), headless, proxy)
	payload, pageHTML, attemptErr := a.query(ctx, pageURL, awb, timeout, headless, proxy, false, "")
	log.Printf("[aircanada] %s 查询结束：payload=%v err=%v", awb, payload != nil, attemptErr)
	a.mu.Unlock()

	records := []map[string]any{}
	if len(payload) > 0 {
		if rawError, exists := payload["error"]; exists && rawError != nil {
			message := firstNonEmpty(anyval.AsString(anyval.AsMap(rawError)["message"]),
				anyval.AsString(anyval.AsMap(rawError)["code"]), "未知错误")
			return nil, Errorf("加拿大航空返回错误：%s", message)
		}
		// 专用解析（2026-11-26 用真实 200 报文校准）；解析不出再退通用字段扫描
		records = acRecordsFromGateway(payload)
		if len(records) == 0 {
			records = buildAirCanadaRecords(payload)
		}
		if len(records) == 0 {
			snippet := ""
			if encoded, err := json.Marshal(payload); err == nil {
				snippet = truncate(string(encoded), 400)
			}
			message := "未从加拿大航空返回中解析到航班段（该运单可能暂无轨迹）"
			if snippet != "" {
				message += "；原始返回片段：" + snippet
			}
			return nil, Errorf("%s", message)
		}
	} else {
		// 网关接口不可用时，退回免登录站点接口（纯 HTTP）：给不出航班与时间，
		// 但能判断运单是否存在、是否已到达目的地并放行。
		fallback, fallbackErr := acGuestStations(ctx, awb, resolveProxy(request))
		if fallbackErr == nil {
			if len(fallback) == 0 {
				return nil, NoDataf("站方未查询到运单 %s 的追踪信息", awb)
			}
			records = acRecordsFromStations(fallback)
			if len(records) > 0 {
				source := firstNonEmpty(anyval.AsString(request["source_url"]), rule.SourceURL, AirCanadaPageURL)
				return &FetchResult{
					URL:        source,
					StatusCode: 200,
					Records:    records,
				}, nil
			}
		}
		if attemptErr != nil {
			return nil, attemptErr
		}
		// 回退：接口响应拿不到时，直接解析页面渲染出的结果区
		if extracted, err := parser.ExtractFields(pageHTML, rule.Extract, time.Now()); err == nil {
			records = append(records, map[string]any{
				"flight_no":      extracted["flight_no"],
				"origin":         extracted["origin"],
				"destination":    extracted["destination"],
				"departure_time": extracted["departure_time"],
				"arrival_time":   extracted["arrival_time"],
				"arrival_kind":   "",
				"status":         extracted["status"],
				"pieces":         nil,
				"batch_label":    "",
			})
		} else {
			return nil, Errorf("加拿大航空查询未取得接口响应（页面可能加载不完整或被风控拦截），请稍后重试")
		}
	}

	debug := ""
	if encoded, err := json.Marshal(payload); err == nil {
		debug = truncate(string(encoded), 2000)
	}
	source := firstNonEmpty(anyval.AsString(request["source_url"]), rule.SourceURL, AirCanadaPageURL)
	return &FetchResult{
		HTML:       "<pre id='ac-result'>" + strings.ReplaceAll(debug, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// FetchViaPortal 先经 trackandtrace 门户跳到加航，再截获加航自己发出的查询响应。
// 用户实测：从门户点过去之后，加航的成功率明显更高。
func (a *AirCanadaAdapter) FetchViaPortal(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	timeout := time.Duration(config.Get().PlaywrightTimeout * float64(time.Second))
	if raw, ok := anyval.Float(request["timeout"]); ok && raw > 0 {
		timeout = time.Duration(raw * float64(time.Second))
	}
	headless := config.Get().BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}
	proxy := resolveProxy(request)
	portalURL := firstNonEmpty(anyval.AsString(request["portal_url"]), acPortalURL)
	portalURL = Render(portalURL, rule, awb)

	a.mu.Lock()
	log.Printf("[aircanada] %s 经 trackandtrace 兜底（headless=%v proxy=%s）", awb, headless, proxy)
	payload, _, attemptErr := a.query(ctx, AirCanadaPageURL, awb, timeout, headless, proxy, true, portalURL)
	a.mu.Unlock()

	if len(payload) == 0 {
		if attemptErr != nil {
			return nil, attemptErr
		}
		return nil, Errorf("经 trackandtrace 打开加拿大航空后仍未取得查询响应")
	}
	records := acRecordsFromGateway(payload)
	if len(records) == 0 {
		records = buildAirCanadaRecords(payload)
	}
	if len(records) == 0 {
		return nil, Errorf("经 trackandtrace 查询加拿大航空仍未解析到航班段")
	}
	return &FetchResult{URL: portalURL, StatusCode: 200, Records: records}, nil
}

// AirCanadaPortalAdapter 把「经门户跳转」包装成独立适配器，供规则兜底使用。
type AirCanadaPortalAdapter struct {
	inner *AirCanadaAdapter
}

// NewAirCanadaPortalAdapter 构造门户兜底适配器。
func NewAirCanadaPortalAdapter(inner *AirCanadaAdapter) *AirCanadaPortalAdapter {
	return &AirCanadaPortalAdapter{inner: inner}
}

// Fetch 实现 Adapter。
func (p *AirCanadaPortalAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	return p.inner.FetchViaPortal(ctx, rule, awb)
}

// query 打开页面、填表提交，并截获官网自己发出的接口响应；整体重试一轮。
func (a *AirCanadaAdapter) query(
	ctx context.Context,
	pageURL, awb string,
	timeout time.Duration,
	headless bool,
	proxyURL string,
	viaPortal bool,
	portalURL string,
) (map[string]any, string, error) {
	browser, err := a.ensureBrowser(headless, proxyURL)
	if err != nil {
		return nil, "", err
	}

	var (
		lastErr  error
		lastHTML string
	)
	attempts := 2
	if viaPortal {
		attempts = 1
	}
	for attempt := 0; attempt < attempts; attempt++ {
		payload, pageHTML, err := a.queryOnce(ctx, browser, pageURL, awb, timeout, proxyURL, viaPortal, portalURL)
		if len(payload) > 0 {
			return payload, pageHTML, nil
		}
		if pageHTML != "" {
			lastHTML = pageHTML
		}
		if err != nil {
			lastErr = err
		}
		if err == nil {
			// 没拿到响应但也没报错：交给回退逻辑解析页面
			return nil, pageHTML, nil
		}
		sleepWithContext(ctx, time.Second)
	}
	if lastErr != nil {
		return nil, lastHTML, lastErr
	}
	return nil, lastHTML, nil
}

// acSnapshot 页面快照：组件文本、HTML、错误信息。
type acSnapshot struct {
	text string
	html string
	err  string // 页面自己展示的错误（若有）
}

func (a *AirCanadaAdapter) queryOnce(
	ctx context.Context,
	browser *rod.Browser,
	pageURL, awb string,
	timeout time.Duration,
	proxyURL string,
	viaPortal bool,
	portalURL string,
) (map[string]any, string, error) {
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, "", Errorf("创建浏览器页面失败：%v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx)

	// 官网自己发出的请求，用 CDP 的 responseReceived 事件收集。
	// 经门户跳转时加航页面会自动查询，所以监听必须在导航前开启。
	var bodiesMu sync.Mutex
	bodies := make(map[string]string) // URL 标记 -> 最新可读响应体
	requestIDs := make(chan proto.NetworkRequestID, 4)
	problems := make(chan string, 4)
	done := make(chan struct{})
	if err := (proto.NetworkEnable{}).Call(page); err != nil {
		return nil, "", Errorf("启用网络监听失败：%v", shortenError(err))
	}
	go page.EachEvent(func(event *proto.NetworkResponseReceived) bool {
		if event.Response == nil {
			select {
			case <-done:
				return true
			default:
				return false
			}
		}
		url := event.Response.URL
		isTarget := strings.Contains(url, acAPIMarker) || strings.Contains(url, acStationMarker)
		if !isTarget {
			select {
			case <-done:
				return true
			default:
				return false
			}
		}
		if event.Response.Status >= 400 {
			select {
			case problems <- "HTTP " + itoaInt(event.Response.Status):
			default:
			}
		}
		// 立即读响应体，短重试（尚未传输完时读会得到 -32000）
		body := ""
		for attempt := 0; attempt < 6; attempt++ {
			result, err := (proto.NetworkGetResponseBody{RequestID: event.RequestID}).Call(page)
			if err == nil {
				body = result.Body
				if result.Base64Encoded {
					if decoded, decodeErr := base64.StdEncoding.DecodeString(result.Body); decodeErr == nil {
						body = string(decoded)
					}
				}
				break
			}
			select {
			case <-done:
				return true
			default:
			}
			time.Sleep(200 * time.Millisecond)
		}
		if strings.TrimSpace(body) != "" {
			bodiesMu.Lock()
			if strings.Contains(url, acAPIMarker) {
				bodies[acAPIMarker] = body
			}
			bodies[acStationMarker] = body
			bodiesMu.Unlock()
		}
		// 主接口的响应体优先送给等待方
		if strings.Contains(url, acAPIMarker) && strings.TrimSpace(body) != "" {
			select {
			case requestIDs <- event.RequestID:
			default:
			}
		}
		select {
		case <-done:
			return true
		default:
			return false
		}
	})()
	defer close(done)

	if viaPortal {
		log.Printf("[aircanada] 经 trackandtrace 跳转（%s）", portalURL)
		if err := page.Timeout(timeout).Navigate(portalURL); err != nil {
			return nil, "", Errorf("打开 trackandtrace 失败：%v", shortenError(err))
		}
		link, linkErr := page.Timeout(25 * time.Second).Element(`a[href*="aircanada.com"]`)
		if linkErr != nil {
			return nil, "", Errorf("trackandtrace 没有给出加拿大航空入口：%v", shortenError(linkErr))
		}
		href, _ := link.Attribute("href")
		if href == nil || strings.TrimSpace(*href) == "" {
			return nil, "", Errorf("trackandtrace 的加拿大航空入口地址为空")
		}
		target := strings.TrimSpace(*href)
		log.Printf("[aircanada] 跳转到加航：%s", target)
		// 直接跳转（带 Referer 的额外头在部分环境会被 Chrome 以 ERR_BLOCKED_BY_CLIENT 拦掉，
		// 这里改用页面内点击链接，浏览器会自己带上来源）
		if err := link.Timeout(10*time.Second).Click(proto.InputMouseButtonLeft, 1); err != nil {
			_ = page.Timeout(timeout).Navigate(target)
		}
		// 点击可能开新标签页：主页面没动就主动导航过去
		if current, _ := page.Info(); current != nil && strings.Contains(current.URL, "trackandtrace.com") {
			if err := page.Timeout(timeout).Navigate(target); err != nil {
				return nil, "", Errorf("经门户打开加拿大航空追踪页失败：%v", shortenError(err))
			}
		}
	} else {
		log.Printf("[aircanada] 打开页面 %s", pageURL)
		if err := page.Timeout(timeout).Navigate(pageURL); err != nil {
			return nil, "", Errorf("打开加拿大航空追踪页失败：%v", shortenError(err))
		}
		log.Printf("[aircanada] 页面已打开，等待表单")

		// 以「表单可用」为就绪信号；被风控卡住时整页重载一次
		if !acWaitForm(page, 20*time.Second) {
			log.Printf("[aircanada] 首次未出现表单，整页重载")
			_ = page.Reload()
			if !acWaitForm(page, 25*time.Second) {
				return nil, "", Errorf("加拿大航空追踪页未加载出查询表单（可能被 Akamai 风控拦截）。可稍后重试，" +
					"或设置 BROWSER_HEADLESS=1 切换无头模式")
			}
		}

		log.Printf("[aircanada] 表单就绪，填入运单号")
		if err := acFillAWB(page, acAWBField, awb, timeout); err != nil {
			return nil, "", err
		}
		log.Printf("[aircanada] 已填入，点击查询")

		submit, submitErr := page.Timeout(8 * time.Second).Element(acSubmitButton)
		if submitErr == nil {
			if clickErr := submit.Timeout(5*time.Second).Click(proto.InputMouseButtonLeft, 1); clickErr != nil {
				_ = page.Timeout(5 * time.Second).Keyboard.Press(input.Enter)
			}
		} else {
			_ = page.Timeout(5 * time.Second).Keyboard.Press(input.Enter)
		}
	}

	log.Printf("[aircanada] 已提交，等待响应（最多 25s）")
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-requestIDs:
			log.Printf("[aircanada] 截获主接口响应")
			// 主接口响应已可读：优先走 bodies 里的完整 JSON
			bodiesMu.Lock()
			raw := bodies[acAPIMarker]
			bodiesMu.Unlock()
			if strings.TrimSpace(raw) == "" {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				select {
				case problems <- truncate(strings.TrimSpace(raw), 120):
				default:
				}
				continue
			}
			// 调试钩子：设置 AC_GATEWAY_DUMP=<目录> 时把网关原始报文落盘，
			// 用于排查「站方返回了什么 / 解析漏了什么」。
			if dumpDir := strings.TrimSpace(os.Getenv("AC_GATEWAY_DUMP")); dumpDir != "" {
				name := fmt.Sprintf("acgw_%s_%d.json", strings.ReplaceAll(awb, "-", ""), time.Now().Unix())
				if err := os.WriteFile(filepath.Join(dumpDir, name), []byte(raw), 0o600); err != nil {
					log.Printf("[aircanada] 落盘网关报文失败：%v", err)
				}
			}
			pageHTML, _ := page.HTML()
			return payload, pageHTML, nil
		case <-deadline.C:
			pageHTML, _ := page.HTML()
			snapshot := acInspect(page)
			select {
			case problem := <-problems:
				if snapshot.err != "" {
					return nil, pageHTML, Errorf("加拿大航空接口未返回有效数据：%s（页面提示：%s）", problem, snapshot.err)
				}
				return nil, pageHTML, Errorf("加拿大航空接口未返回有效数据（可能是 Akamai 风控挑战，稍后重试通常可恢复）：%s", problem)
			default:
				if snapshot.err != "" {
					return nil, pageHTML, Errorf("加拿大航空查询失败：%s", snapshot.err)
				}
				return nil, pageHTML, nil
			}
		case <-ctx.Done():
			return nil, "", Errorf("加拿大航空查询超时，请稍后重试")
		}
	}
}

// acInspect 读取追踪组件的渲染文本，识别页面自己展示的错误文案。
func acInspect(page *rod.Page) acSnapshot {
	result, err := page.Eval(`() => {
		const t = document.querySelector("cargo-tracking");
		if (!t) return null;
		const wrap = t.querySelector(".loading-button-wrapper");
		const text = (t.innerText || "").replace(/\s+/g, " ").trim();
		return { text, loading: !!(wrap && wrap.getAttribute("data-status") === "loading") };
	}`)
	if err != nil || result == nil || result.Value.Get("text").Nil() {
		return acSnapshot{}
	}
	text := result.Value.Get("text").String()
	loading := result.Value.Get("loading").Bool()
	switch {
	case strings.Contains(text, acErrGenericText):
		// 页面上的 "(502)" 是加航应用的错误模板：航班级网关被 Akamai 拒绝时
		// 自动化会话必然走到这里（2026-11-26 实证）。这不影响提单更新——
		// 外层会退回站点级数据；要拿分批请走人工辅助查询通道。
		message := "加航航班级接口被风控拒绝（页面提示 " + extractCode(text) +
			"），已降级用站点级数据；分批需走人工辅助查询（manual-check）"
		if !loading {
			return acSnapshot{err: message}
		}
	case strings.Contains(text, "not found") || strings.Contains(text, "No results"):
		return acSnapshot{err: "站方未查询到该运单的追踪信息", text: text}
	}
	return acSnapshot{text: text}
}

// extractCode 从错误文案里抽出括号里的代码（如 "(502)"）。
func extractCode(text string) string {
	start := strings.LastIndex(text, "(")
	end := strings.LastIndex(text, ")")
	if start >= 0 && end > start && end-start <= 6 {
		return text[start : end+1]
	}
	return "未知错误"
}

func acWaitForm(page *rod.Page, timeout time.Duration) bool {
	if _, err := page.Timeout(timeout).Element(acAWBField); err != nil {
		return false
	}
	return true
}

// acFillAWB 填写运单号（页面输入框只收 8 位序号）；Angular 重渲染会让节点
// 失效（Node is detached），因此带重试。
func acFillAWB(page *rod.Page, selector, awb string, timeout time.Duration) error {
	serial := acNumberFieldValue(awb)
	if serial == "" {
		return Errorf("加拿大航空运单号缺少 8 位序号：%s", awb)
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		element, err := page.Timeout(timeout).Element(selector)
		if err != nil {
			lastErr = err
			sleepWithContext(page.GetContext(), 300*time.Millisecond)
			continue
		}
		// 点击/键入都带独立短超时：页面被风控浮层或弹窗占住输入时，
		// 无超时的键盘/鼠标派发会无限期阻塞（整体预算无法打断）
		_ = element.Timeout(5*time.Second).Click(proto.InputMouseButtonLeft, 1)
		if inputErr := element.Timeout(5 * time.Second).Input(serial); inputErr == nil {
			return nil
		} else {
			lastErr = inputErr
		}
		sleepWithContext(page.GetContext(), 300*time.Millisecond)
	}
	return Errorf("填写运单号失败：%v", shortenError(lastErr))
}

// acNumberFieldValue 追踪页输入框里该填的值：只要 8 位序号。
//
// 页面的航司代码固定是 014（Air Canada Cargo），输入框自己只保留 8 位；
// 填完整「014-24865153」会被截成前 8 位、再被页面拼一次前缀，
// 站点实际请求的是 .../flights/tracking/014014-2486（错单号，查不到数据）。
func acNumberFieldValue(awbText string) string {
	_, serial := splitAWB(strings.TrimSpace(awbText))
	return strings.TrimSpace(serial)
}

// --------------------------------------------------------------------------
// 解析（首版按通用字段扫描实现，待真实响应后可固化为专用结构解析）
// --------------------------------------------------------------------------

// buildAirCanadaRecords 把接口 JSON 转成「每趟航班一条」的记录。
// 站方结构未知，先做递归扫描：挑出带航班号与时间键的对象作为航班段。
func buildAirCanadaRecords(payload map[string]any) []map[string]any {
	legs := make([]map[string]any, 0)
	acCollectLegs(payload, &legs, 0)
	if len(legs) == 0 {
		return nil
	}
	status := acShipmentStatus(payload)
	records := make([]map[string]any, 0, len(legs))
	now := time.Now()
	label := ""
	if len(legs) > 1 {
		// 站方对分批运单会返回多段；每段单独一行
	}
	for index, leg := range legs {
		departureValue, _ := cathayPickTimeValue(leg, cathayDepTimeKeys)
		arrivalValue, arrivalKind := cathayPickTimeValue(leg, cathayArrTimeKeys)
		if len(legs) > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(len(legs))
		}
		records = append(records, map[string]any{
			"flight_no":      acFlightNo(leg),
			"origin":         acStation(leg, cathayLegKeys["origin"]),
			"destination":    acStation(leg, cathayLegKeys["destination"]),
			"departure_time": acFormatDateTime(departureValue, now),
			"arrival_time":   acFormatDateTime(arrivalValue, now),
			"arrival_kind":   arrivalKind,
			"status":         status,
			"pieces":         anyval.IntPtr(firstKey(leg, "pieces", "totalPcs", "pcs")),
			"batch_label":    label,
		})
	}
	return records
}

// acCollectLegs 递归收集「像航班段」的对象：有航班键，或（有起降机场键且带时间键）。
func acCollectLegs(value any, legs *[]map[string]any, depth int) {
	if depth > 8 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		if acLooksLikeLeg(typed) {
			*legs = append(*legs, typed)
			// 不再深入该对象内部，避免把同一段的时间子对象重复收集
			return
		}
		for _, item := range typed {
			acCollectLegs(item, legs, depth+1)
		}
	case []any:
		for _, item := range typed {
			acCollectLegs(item, legs, depth+1)
		}
	}
}

var acFlightKeys = []string{"flightno", "flightnumber", "fltno", "carrierfltno", "flightdesignator", "flight", "fltid"}
var acStationKeys = []string{"origin", "originairport", "depairport", "departureairport", "from", "pol",
	"destination", "destinationairport", "arrairport", "arrivalairport", "to", "pod"}

func acLooksLikeLeg(object map[string]any) bool {
	hasFlight := false
	for _, key := range acFlightKeys {
		if _, exists := object[key]; exists {
			hasFlight = true
			break
		}
	}
	hasStation := false
	for _, key := range acStationKeys {
		if _, exists := object[key]; exists {
			hasStation = true
			break
		}
	}
	hasTime := false
	for _, aliases := range cathayLegKeys {
		for _, key := range aliases {
			if _, exists := object[key]; exists {
				hasTime = true
				break
			}
		}
		if hasTime {
			break
		}
	}
	// 航班号 + 时间，或 机场对 + 时间
	return (hasFlight && hasTime) || (hasStation && hasTime)
}

func acFlightNo(leg map[string]any) string {
	for _, key := range acFlightKeys {
		if value, exists := leg[key]; exists && value != nil {
			text := normalizeFlightNo(anyval.AsString(value))
			if text != "" {
				return text
			}
		}
	}
	// 航班号可能嵌在子对象里（如 {"designator":{"carrierCode":"AC","flightNumber":"123"}}）
	for _, key := range acFlightKeys {
		if nested, exists := leg[key]; exists {
			if object, ok := nested.(map[string]any); ok {
				carrier := firstNonEmpty(acUpper(object["carrierCode"]), acUpper(object["carrier"]))
				number := firstNonEmpty(acUpper(object["flightNumber"]), acUpper(object["number"]), acUpper(object["suffix"]))
				if carrier != "" || number != "" {
					return strings.TrimPrefix(carrier+number, "/")
				}
			}
		}
	}
	return ""
}

func normalizeFlightNo(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return strings.ToUpper(text)
}

func acStation(leg map[string]any, aliases []string) string {
	for _, key := range aliases {
		if value, exists := leg[key]; exists && value != nil {
			return strings.ToUpper(acAsStationText(value))
		}
	}
	// 机场代码可能嵌在子对象里（如 {"origin":{"airportCode":"YYZ"}}）
	for _, key := range aliases {
		if nested, exists := leg[key]; exists {
			if object, ok := nested.(map[string]any); ok {
				for _, sub := range []string{"airportCode", "code", "stationCode", "station"} {
					if value, exists := object[sub]; exists && value != nil {
						return strings.ToUpper(acAsStationText(value))
					}
				}
			}
		}
	}
	return ""
}

func acAsStationText(value any) string {
	if object, ok := value.(map[string]any); ok {
		for _, sub := range []string{"airportCode", "code", "stationCode", "station"} {
			if inner, exists := object[sub]; exists && inner != nil {
				return anyval.AsString(inner)
			}
		}
		return ""
	}
	return anyval.AsString(value)
}

func acUpper(value any) string {
	text := strings.ToUpper(strings.TrimSpace(anyval.AsString(value)))
	if text == "" {
		return ""
	}
	return text
}

func acShipmentStatus(payload map[string]any) string {
	// 优先找 status 类的字符串字段（含嵌套一层）
	var found string
	var walk func(value any, depth int)
	walk = func(value any, depth int) {
		if found != "" || depth > 4 {
			return
		}
		switch typed := value.(type) {
		case map[string]any:
			for _, key := range []string{"shipmentStatus", "status", "awbStatus", "statusDescription", "latestStatus"} {
				if value, exists := typed[key]; exists && value != nil {
					if text := strings.TrimSpace(anyval.AsString(value)); text != "" && anyval.AsMap(value) == nil {
						found = acStatusLabel(text)
						return
					}
				}
			}
			for _, item := range typed {
				walk(item, depth+1)
			}
		case []any:
			for _, item := range typed {
				walk(item, depth+1)
			}
		}
	}
	walk(payload, 0)
	return found
}

var acStatusLabels = map[string]string{
	"delivered":              "已交付",
	"delivered to consignee": "已交付收货人",
	"released":               "已放行",
	"arrived":                "已落地",
	"arrival":                "已落地",
	"in transit":             "运输中",
	"transit":                "运输中",
	"departed":               "运输中",
	"departure":              "已起飞",
	"accepted":               "已收货",
	"freight on hand":        "货站待运",
	"booked":                 "已订舱",
	"confirmed":              "已确认",
	"not yet departed":       "待起飞",
	"shipment information":   "已订舱",
	"pending":                "待运",
	"in flight":              "飞行中",
	"manifested":             "已配载",
	"routed":                 "已订舱",
	"documents received":     "已收单",
}

func acStatusLabel(text string) string {
	key := strings.ToLower(strings.TrimSpace(text))
	for needle, label := range acStatusLabels {
		if strings.Contains(key, needle) {
			return label
		}
	}
	return text
}

func acFormatDateTime(value any, now time.Time) string {
	if !cathayLooksLikeDateTime(value) {
		return ""
	}
	display, _ := timestr.Normalize(acTimeText(value), nil, now)
	return display
}

// acTimeText 时间值可能是字符串，也可能是 {"date":..,"time":..} 之类的对象。
func acTimeText(value any) string {
	if object, ok := value.(map[string]any); ok {
		for _, sub := range []string{"dateTime", "datetime", "date", "time", "value"} {
			if inner, exists := object[sub]; exists && inner != nil {
				if anyval.AsMap(inner) == nil {
					return anyval.AsString(inner)
				}
			}
		}
		return ""
	}
	return anyval.AsString(value)
}

func firstKey(object map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, exists := object[key]; exists && value != nil {
			return value
		}
	}
	return nil
}

// joinPath 小工具：BaseDir + 相对路径。
func joinPath(base, relative string) string {
	if base == "" {
		return relative
	}
	return filepath.Join(base, relative)
}

// --------------------------------------------------------------------------
// 免登录站点接口（纯 HTTP，不走浏览器）
// --------------------------------------------------------------------------

// acStationItem 站点接口的单站数据。
type acStationItem struct {
	Station      string `json:"station"`
	PcsAtStation int    `json:"pcsAtStation"`
	PcsReleased  int    `json:"pcsReleased"`
}

// acTransactionID 生成一次性事务 ID（站方按该 ID 去重，重用会被拒绝）。
func acTransactionID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d-acargo", time.Now().UnixNano())
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

// acGuestStations 调用免登录站点接口（每次调用用新事务 ID）。
// 返回空切片且无错误表示站方无此运单。
func acGuestStations(ctx context.Context, awb, proxyURL string) ([]acStationItem, error) {
	canonical := strings.ReplaceAll(strings.TrimSpace(awb), "-", "")
	target := acGuestURL + url.PathEscape(canonical)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	request.Header.Set("AC-Transaction-ID", acTransactionID())

	var client *http.Client
	if parsed, parseErr := url.Parse(strings.TrimSpace(proxyURL)); parseErr == nil && parsed.Scheme != "" {
		client = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}}
	} else {
		client = NewClient(15*time.Second, false)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = io.Copy(io.Discard, response.Body); _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, Errorf("站点接口 HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var stations []acStationItem
	if err := json.Unmarshal(body, &stations); err != nil {
		return nil, Errorf("站点接口返回不是运单数组：%s", truncate(string(body), 120))
	}
	return stations, nil
}

// acRecordsFromStations 把站点数据转成一条降级记录：判断「是否已到达目的地并放行」。
//
// 站点接口没有航班号与时间，因此 flight_no / departure_time / arrival_time 留空，
// status 给出结论性描述，route 放在 origin/destination（首末站）。
// 注意：分批判定需要航班级数据（每趟航班各自到达目的站的段），站点级汇总
// 看不出分批——网关不可用期间只能如实说明「无法判断分批」。
func acRecordsFromStations(stations []acStationItem) []map[string]any {
	if len(stations) == 0 {
		return nil
	}
	first, last := stations[0], stations[len(stations)-1]
	// 同一批货会按途径站重复出现，总件数取各站（在场+已放行）的最大值
	total := 0
	for _, item := range stations {
		if count := item.PcsAtStation + item.PcsReleased; count > total {
			total = count
		}
	}
	released := total
	const caveat = "加航航班级接口暂不可用，暂无法判断分批"
	status := "运输中（站方接口暂无时间数据；" + caveat + "）"
	if len(stations) >= 2 && last.PcsReleased > 0 {
		status = fmt.Sprintf("已到达 %s 并放行 %d 件（站方接口暂无时间数据；%s）", last.Station, last.PcsReleased, caveat)
	} else if total == 0 && released == 0 {
		status = "站方暂无货物动态（站方接口暂无时间数据；" + caveat + "）"
	}
	pieces := anyval.IntPtr(total)
	return acWithTotalPieces([]map[string]any{{
		"flight_no":      "",
		"origin":         first.Station,
		"destination":    last.Station,
		"departure_time": "",
		"arrival_time":   "",
		"arrival_kind":   "",
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
	}}, total)
}
