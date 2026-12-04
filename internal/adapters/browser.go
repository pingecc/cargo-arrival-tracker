package adapters

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

// 浏览器（Chrome/Edge）通过 CDP 驱动，无需下载 Playwright driver。

// browserBinary 依次探测可用的浏览器可执行文件。
func browserBinary() (string, error) {
	return BrowserBinaryFor(config.Get())
}

// BrowserBinary 依次探测本机可用的浏览器可执行文件（使用全局配置）。
func BrowserBinary() (string, error) {
	return browserBinary()
}

// BrowserBinaryFor 按给定配置探测浏览器，供截图模块在测试/独立配置下复用。
func BrowserBinaryFor(settings *config.Settings) (string, error) {
	if settings == nil {
		settings = config.Get()
	}
	if configured := strings.TrimSpace(settings.BrowserPath); configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured, nil
		}
		return "", Errorf("BROWSER_PATH 指向的浏览器不存在：%s", configured)
	}

	candidates := []string{}
	switch runtime.GOOS {
	case "windows":
		candidates = append(candidates,
			filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		)
	case "darwin":
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		)
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
		if path, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, path)
		}
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", Errorf("未找到可用的 Chrome/Edge 浏览器，请安装浏览器或设置 BROWSER_PATH 环境变量")
}

// launchChrome 启动一个本地浏览器实例；proxyURL 非空时浏览器走该代理。
//
// 后端被强杀（IDE 停止、任务管理器结束进程）时会留下占着用户目录的孤儿
// Chrome，下次启动就报「Failed to get the debug url」。这里带自愈：
// 先清掉残留的单例锁文件重试一次，仍被占用则退到本进程专用目录
// （与截图模块 launchCaptureBrowser 同一套逻辑）。
func launchChrome(binary, profileDir string, headless bool, proxyURL string) (*rod.Browser, *launcher.Launcher, error) {
	browser, controller, err := launchChromeOnce(binary, profileDir, headless, proxyURL)
	if err == nil {
		return browser, controller, nil
	}
	firstErr := err

	clearProfileSingleton(profileDir)
	if browser, controller, retryErr := launchChromeOnce(binary, profileDir, headless, proxyURL); retryErr == nil {
		return browser, controller, nil
	}

	fallback := fmt.Sprintf("%s-run%d", profileDir, os.Getpid())
	if browser, controller, fallbackErr := launchChromeOnce(binary, fallback, headless, proxyURL); fallbackErr == nil {
		log.Printf("[浏览器] 用户目录被占用（多半是上次没退干净的 Chrome），改用 %s", fallback)
		return browser, controller, nil
	}
	return nil, nil, firstErr
}

// launchChromeOnce 单次启动尝试。
func launchChromeOnce(binary, profileDir string, headless bool, proxyURL string) (*rod.Browser, *launcher.Launcher, error) {
	options := launcher.New().
		Bin(binary).
		Headless(headless).
		NoSandbox(true).
		Set("disable-blink-features", "AutomationControlled").
		Set("no-first-run", "").
		Set("no-default-browser-check", "").
		Set("window-size", "1440,900").
		Set("lang", "en-US")
	// 站方（如 Akamai 风控）对访问出口敏感时，可用代理指定出口
	if proxy := strings.TrimSpace(proxyURL); proxy != "" {
		options = options.Proxy(proxy)
	}
	if directory := strings.TrimSpace(profileDir); directory != "" {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return nil, nil, Errorf("创建浏览器用户目录失败：%v", err)
		}
		options = options.UserDataDir(directory)
	}

	controlURL, err := options.Launch()
	if err != nil {
		// Launch 失败也可能已经拉起了 Chrome 进程：杀掉，别留下占目录的孤儿
		options.Kill()
		return nil, nil, Errorf("启动浏览器失败：%v", err)
	}
	browser := rod.New().ControlURL(controlURL).NoDefaultDevice()
	if err := browser.Connect(); err != nil {
		options.Kill()
		return nil, nil, Errorf("连接浏览器失败：%v", err)
	}
	if err := browser.IgnoreCertErrors(true); err != nil {
		// 证书忽略失败不影响主流程
		_ = err
	}
	return browser, options, nil
}

// clearProfileSingleton 删掉 Chrome 用户目录里的单例锁文件（进程已退出时它们是残留）。
func clearProfileSingleton(profileDir string) {
	if strings.TrimSpace(profileDir) == "" {
		return
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie", "lockfile"} {
		path := filepath.Join(profileDir, name)
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			_ = os.Remove(path)
		}
	}
}

// LaunchChrome 启动一个本地浏览器实例，供截图模块复用同一套启动参数。
func LaunchChrome(binary, profileDir string, headless bool, proxyURL string) (*rod.Browser, *launcher.Launcher, error) {
	return launchChrome(binary, profileDir, headless, proxyURL)
}

// clickTextScript 在 selector 命中的元素里找第一个可见、文本包含 want 的元素并点击。
// 返回被点元素的文本；没找到返回空串。avoidText 非空时跳过所在卡片包含该文案的按钮
// （如维珍结果列表里「已取消」订单的 Tracking Details 卡不能点）。
const clickTextScript = `(selector, want, avoid) => {
  const visible = (el) => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const elements = Array.from(document.querySelectorAll(selector)).filter(visible);
  for (const el of elements) {
    const text = (el.innerText || el.textContent || '').trim();
    if (!text || !text.includes(want)) continue;
    if (avoid) {
      let scope = el.closest('li,article,section,div[class*="card"],div[class*="item"]') || el.parentElement;
      if (scope && (scope.innerText || '').includes(avoid)) continue;
    }
    el.click();
    return text;
  }
  return '';
}`

// keyByName 把步骤里的按键名转成 rod 的按键。
func keyByName(name string) (input.Key, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "enter", "return":
		return input.Enter, true
	case "tab":
		return input.Tab, true
	case "escape", "esc":
		return input.Escape, true
	case "backspace":
		return input.Backspace, true
	case "delete":
		return input.Delete, true
	case "space":
		return input.Space, true
	case "home":
		return input.Home, true
	case "end":
		return input.End, true
	case "pageup":
		return input.PageUp, true
	case "pagedown":
		return input.PageDown, true
	case "arrowup", "up":
		return input.ArrowUp, true
	case "arrowdown", "down":
		return input.ArrowDown, true
	case "arrowleft", "left":
		return input.ArrowLeft, true
	case "arrowright", "right":
		return input.ArrowRight, true
	}
	runes := []rune(strings.TrimSpace(name))
	if len(runes) == 1 {
		return input.Key(runes[0]), true
	}
	return 0, false
}

// PlaywrightAdapter 通用浏览器适配器：按规则里的 request.steps 操作页面。
//
// 规则示例：
//
//	"request": {"url": "https://cargo.example.com/track",
//	            "steps": [{"action": "fill", "selector": "#awb", "value": "{awb}"},
//	                      {"action": "click", "selector": "#search"},
//	                      {"action": "wait_for", "selector": ".result-table"}]}
type PlaywrightAdapter struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
}

// NewPlaywrightAdapter 构造适配器。
func NewPlaywrightAdapter() *PlaywrightAdapter { return &PlaywrightAdapter{} }

func (a *PlaywrightAdapter) ensureBrowser(headless bool, profileDir, proxyURL string) (*rod.Browser, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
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
	a.browser = browser
	a.launcher = controller
	return browser, nil
}

// Close 关闭浏览器（应用退出时调用）。
func (a *PlaywrightAdapter) Close() {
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

// Fetch 打开页面、执行步骤、返回最终 HTML。
func (a *PlaywrightAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	target := strings.TrimSpace(anyval.AsString(request["url"]))
	if target == "" {
		return nil, Errorf("规则缺少 request.url")
	}

	settings := config.Get()
	headless := settings.BrowserHeadless
	if raw, exists := request["headless"]; exists && raw != nil {
		headless = anyval.Truthy(raw)
	}
	profileDir := firstNonEmpty(anyval.AsString(request["profile_dir"]), "")
	browser, err := a.ensureBrowser(headless, profileDir, resolveProxy(request))
	if err != nil {
		return nil, err
	}

	timeout := time.Duration(settings.PlaywrightTimeout * float64(time.Second))
	if raw, ok := anyval.Float(request["timeout"]); ok && raw > 0 {
		timeout = time.Duration(raw * float64(time.Second))
	}

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, Errorf("创建浏览器页面失败：%v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx)

	if err := page.Timeout(timeout).Navigate(target); err != nil {
		return nil, Errorf("打开页面失败：%v", shortenError(err))
	}
	if err := page.WaitLoad(); err != nil {
		// 页面加载慢时继续执行步骤，交给后续 wait_for 判定
		_ = err
	}

	for _, raw := range anyval.RawList(request["steps"]) {
		step := anyval.AsMap(raw)
		if err := runBrowserStep(page, step, timeout); err != nil {
			return nil, err
		}
	}

	pageHTML, err := page.HTML()
	if err != nil {
		return nil, Errorf("读取页面内容失败：%v", err)
	}
	if strings.TrimSpace(pageHTML) == "" {
		return nil, Errorf("页面内容为空")
	}

	finalURL := target
	if info, infoErr := page.Info(); infoErr == nil && info.URL != "" {
		finalURL = info.URL
	}
	return &FetchResult{HTML: pageHTML, URL: finalURL, StatusCode: 200}, nil
}

// RunBrowserStep 执行一条浏览器步骤，供截图模块复用 fill/click/wait_for 等动作。
func RunBrowserStep(page *rod.Page, step map[string]any, timeout time.Duration) error {
	return runBrowserStep(page, step, timeout)
}

func runBrowserStep(page *rod.Page, step map[string]any, timeout time.Duration) error {
	action := strings.ToLower(strings.TrimSpace(anyval.AsString(step["action"])))
	selector := strings.TrimSpace(anyval.AsString(step["selector"]))
	value := anyval.AsString(step["value"])

	requireSelector := func() (string, error) {
		if selector == "" {
			return "", Errorf("步骤 %s 缺少 selector", action)
		}
		return selector, nil
	}

	switch action {
	case "fill":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		element, err := page.Timeout(timeout).Element(chosen)
		if err != nil {
			return Errorf("页面操作失败：找不到元素 %s", chosen)
		}
		// 先全选再输入：有的站点输入框自带默认值（如大韩的航司代码 180），
		// 直接 Input 会变成「180180」，页面就报 invalid_prefix。
		if err := element.SelectAllText(); err != nil {
			_ = element.Focus() // 非输入框元素拿不到选区，退回直接输入
		}
		if err := element.Input(value); err != nil {
			return Errorf("页面操作失败：填写 %s 失败：%v", chosen, shortenError(err))
		}
	case "click":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		element, err := page.Timeout(timeout).Element(chosen)
		if err != nil {
			return Errorf("页面操作失败：找不到元素 %s", chosen)
		}
		if err := element.Click(proto.InputMouseButtonLeft, 1); err != nil {
			return Errorf("页面操作失败：点击 %s 失败：%v", chosen, shortenError(err))
		}
	case "press":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		if _, err := page.Timeout(timeout).Element(chosen); err != nil {
			return Errorf("页面操作失败：找不到元素 %s", chosen)
		}
		keyName := value
		if keyName == "" {
			keyName = "Enter"
		}
		key, ok := keyByName(keyName)
		if !ok {
			return Errorf("不支持的按键：%s", keyName)
		}
		if err := page.Keyboard.Press(key); err != nil {
			return Errorf("页面操作失败：按键 %s 失败：%v", keyName, shortenError(err))
		}
	case "select":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		element, err := page.Timeout(timeout).Element(chosen)
		if err != nil {
			return Errorf("页面操作失败：找不到元素 %s", chosen)
		}
		if err := element.Select([]string{value}, true, rod.SelectorTypeText); err != nil {
			return Errorf("页面操作失败：选择 %s 失败：%v", chosen, shortenError(err))
		}
	case "wait_for":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		element, err := page.Timeout(timeout).Element(chosen)
		if err != nil {
			return Errorf("页面操作失败：等待元素 %s 超时", chosen)
		}
		if err := element.WaitVisible(); err != nil {
			return Errorf("页面操作失败：元素 %s 未显示", chosen)
		}
	case "wait_ms":
		milliseconds := 500
		if parsed, ok := anyval.Int(step["value"]); ok && parsed >= 0 {
			milliseconds = parsed
		}
		sleepWithContext(page.GetContext(), time.Duration(milliseconds)*time.Millisecond)
	case "eval":
		// 在页面上下文里执行一小段 JS：有些站点（如厦航的 citypicker）只有
		// 下拉选中才会写入隐藏属性（$("#DepartureAwb").attr("code")），
		// 常规 fill 模拟不出来，只能直接设。JS 来自本地规则配置。
		if strings.TrimSpace(value) == "" {
			return Errorf("步骤 eval 缺少 value（要执行的 JS）")
		}
		script := "() => { " + value + " }"
		if _, err := page.Timeout(timeout).Eval(script); err != nil {
			return Errorf("页面操作失败：执行 JS 失败：%v", shortenError(err))
		}
	case "goto":
		if value == "" {
			return Errorf("步骤 goto 缺少 value")
		}
		if err := page.Timeout(timeout).Navigate(value); err != nil {
			return Errorf("页面操作失败：跳转 %s 失败：%v", value, shortenError(err))
		}
	case "check":
		chosen, err := requireSelector()
		if err != nil {
			return err
		}
		element, err := page.Timeout(timeout).Element(chosen)
		if err != nil {
			return Errorf("页面操作失败：找不到元素 %s", chosen)
		}
		if err := element.Click(proto.InputMouseButtonLeft, 1); err != nil {
			return Errorf("页面操作失败：勾选 %s 失败：%v", chosen, shortenError(err))
		}
	case "click_text":
		// 按「元素文本」点按钮：SPA 页面上按钮往往没有稳定的 id/class，
		// 但文字是稳定的（如维珍结果卡上的「Tracking Details」按钮）。
		// 在 selector 命中的元素里找第一个可见、文本包含 value 的元素点击；
		// 元素由 SPA 异步渲染出来，所以这里要轮询等待出现。
		if value == "" {
			return Errorf("步骤 click_text 缺少 value（要点的按钮文字）")
		}
		skipAbsent := true
		if raw, exists := step["skip_on_absent"]; exists {
			skipAbsent = anyval.Truthy(raw)
		}
		avoidText := anyval.AsString(step["avoid_text"])
		deadline := time.Now().Add(timeout)
		clicked := ""
		for {
			result, evalErr := page.Timeout(10 * time.Second).Eval(clickTextScript, selector, value, avoidText)
			if evalErr == nil && result != nil {
				if text := result.Value.Str(); text != "" {
					clicked = text
					break
				}
			}
			if time.Now().After(deadline) {
				break
			}
			if !sleepWithContext(page.GetContext(), 500*time.Millisecond) {
				break
			}
		}
		if clicked == "" {
			if skipAbsent {
				// 页面上确实没有这个按钮也算正常路径（如查询无结果），
				// 交给后续 wait_for 判定要不要失败
				return nil
			}
			return Errorf("页面操作失败：找不到文本包含「%s」的元素 %s", value, selector)
		}
		// 点击触发 SPA 路由切换时给一点过渡时间
		sleepWithContext(page.GetContext(), 300*time.Millisecond)
	case "type":
		// type 用于「先点开自定义输入区，再直接向页面键入」的站点（如国泰的分段输入）。
		if selector != "" {
			element, err := page.Timeout(timeout).Element(selector)
			if err != nil {
				return Errorf("页面操作失败：找不到元素 %s", selector)
			}
			if err := element.Click(proto.InputMouseButtonLeft, 1); err != nil {
				return Errorf("页面操作失败：点击 %s 失败：%v", selector, shortenError(err))
			}
			sleepWithContext(page.GetContext(), 150*time.Millisecond)
		}
		if err := page.InsertText(value); err != nil {
			return Errorf("页面操作失败：键入失败：%v", shortenError(err))
		}
	default:
		if action == "" {
			return Errorf("不支持的步骤：(空)")
		}
		return Errorf("不支持的步骤：%s", action)
	}
	return nil
}

// shortenError 只取错误的第一行，便于在页面上展示。
func shortenError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	return text
}
