package adapters

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

// 人工辅助取数（Air Canada 专用）：
//
// 加航把航班级数据（含分批）放在 Akamai Bot Manager 后面的网关里，对
// CDP 自动化会话确定性拒绝（403 Access Denied），对真人浏览器放行
// （2026-11-26 实证：rod/IAB/CDP 注入窗口全部被拒，被动旁观窗口 200）。
// 因此自动化拿不到时，退到「正常 Chrome + 程序只旁听网络」的模式：
// 窗口由 Chrome 原生打开（URL 走命令行，不经 CDP 建页），用户手动点一次
// 查询，程序截获网关 200 返回并按真实报文解析。窗口不注入任何脚本，
// 不调 Runtime 域，对站点不可见。
const (
	acManualProfileDirRel = "data/browser/aircanada-manual"
	acManualWaitDefault   = 300 // 等人工点击的默认秒数
)

// ManualFetch 打开被动截获窗口等人工查询；返回与自动查询同构的 FetchResult。
// windowSeconds 控制等人工操作的最长时间；ctx 可提前取消。
func (a *AirCanadaAdapter) ManualFetch(
	ctx context.Context,
	rule *rules.Rule,
	awb string,
	windowSeconds int,
) (*FetchResult, error) {
	_, serial := splitAWB(awb)
	if !isAllDigitsASCII(serial) {
		return nil, Errorf("加拿大航空运单号缺少 8 位序号：%s", awb)
	}
	binary, err := browserBinary()
	if err != nil {
		return nil, err
	}
	profileDir := joinPath(config.Get().BaseDir, acManualProfileDirRel)
	profileDir = filepath.Join(profileDir, serial) // 每个单号独立目录，避免锁冲突
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return nil, Errorf("创建浏览器用户目录失败：%v", err)
	}
	if windowSeconds <= 0 {
		windowSeconds = acManualWaitDefault
	}

	proxy := config.Get().ProxyURL
	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	_ = os.Remove(portFile)
	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features", "AutomationControlled",
		"--lang=en-US",
		"--window-size=1440,900",
	}
	if proxy := strings.TrimSpace(proxy); proxy != "" {
		args = append(args, "--proxy-server="+proxy)
	}
	target := acTrackingURL(serial)
	args = append(args, target)
	command := exec.CommandContext(ctx, binary, args...)
	if err := command.Start(); err != nil {
		return nil, Errorf("启动浏览器失败：%v", err)
	}
	defer func() { _ = command.Process.Kill() }()

	// DevToolsActivePort：第一行端口，第二行浏览器 websocket 路径
	var controlURL string
	waitFor := time.Duration(windowSeconds+90) * time.Second
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(portFile); err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) >= 2 {
				controlURL = "ws://127.0.0.1:" + strings.TrimSpace(lines[0]) + strings.TrimSpace(lines[1])
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil, Errorf("人工辅助取数已取消")
		case <-time.After(400 * time.Millisecond):
		}
	}
	if controlURL == "" {
		return nil, Errorf("浏览器未就绪（DevToolsActivePort 未生成）")
	}

	browser := rod.New().ControlURL(controlURL).NoDefaultDevice()
	if err := browser.Connect(); err != nil {
		return nil, Errorf("连接浏览器失败：%v", err)
	}
	defer browser.Close()

	sessionCtx, cancelSession := context.WithTimeout(ctx, waitFor)
	defer cancelSession()

	// 附加到 Chrome 自启的第一个页面（只挂网络监听）
	var page *rod.Page
	for page == nil {
		if err := sessionCtx.Err(); err != nil {
			return nil, Errorf("等待人工查询超时（%d 秒），未截获网关返回", windowSeconds)
		}
		pages, err := browser.Pages()
		if err == nil && len(pages) > 0 {
			page = pages[0]
			break
		}
		select {
		case <-sessionCtx.Done():
			return nil, Errorf("等待人工查询超时（%d 秒），未截获网关返回", windowSeconds)
		case <-time.After(400 * time.Millisecond):
		}
	}
	// 只启用 Fetch 域做旁观截获（配合浏览器级事件流，不碰 Runtime）
	if err := (proto.FetchEnable{
		Patterns: []*proto.FetchRequestPattern{
			{URLPattern: "*" + acGatewayHost + "*", RequestStage: proto.FetchRequestStageResponse},
		},
	}).Call(page); err != nil {
		return nil, Errorf("启用网络截获失败：%v", err)
	}

	type capture struct {
		body string
	}
	found := make(chan capture, 2)
	go func() {
		wait := page.EachEvent(func(e *proto.FetchRequestPaused) {
			status := 0
			if e.ResponseStatusCode != nil {
				status = *e.ResponseStatusCode
			}
			body := ""
			if status == 200 && e.Request.Method == "GET" {
				if result, err := (proto.FetchGetResponseBody{RequestID: e.RequestID}).Call(page); err == nil {
					body = result.Body
					if result.Base64Encoded {
						if decoded, decodeErr := base64.StdEncoding.DecodeString(result.Body); decodeErr == nil {
							body = string(decoded)
						}
					}
				}
			}
			if status == 200 && e.Request.Method == "GET" && len(body) > 2 {
				found <- capture{body: body}
			}
			_ = (proto.FetchContinueRequest{RequestID: e.RequestID}).Call(page)
		})
		wait()
	}()

	fmt.Printf("[aircanada] %s 人工辅助取数：请在弹出的窗口里查询（输入 %s → 点 Track shipment，%d 秒内有效）\n",
		awb, serial, windowSeconds)
	var gatewayBody string
	select {
	case item := <-found:
		gatewayBody = item.body
	case <-sessionCtx.Done():
		return nil, Errorf("等待人工查询超时（%d 秒），未截获网关返回", windowSeconds)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(gatewayBody), &payload); err != nil {
		return nil, Errorf("网关返回解析失败：%v", err)
	}

	records := acRecordsFromGateway(payload)
	if len(records) == 0 {
		records = buildAirCanadaRecords(payload)
	}
	if len(records) == 0 {
		return nil, Errorf("加拿大航空返回已截获，但未解析出航班段")
	}

	debug := ""
	if encoded, err := json.Marshal(payload); err == nil {
		debug = "<pre id='ac-result'>" + strings.ReplaceAll(truncate(string(encoded), 4000), "<", "&lt;") + "</pre>"
	}
	return &FetchResult{
		HTML:       debug,
		URL:        target,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// acTrackingURL 加航追踪页地址（输入框只收 8 位序号，这里给整页让用户手查）。
func acTrackingURL(serial string) string {
	return AirCanadaPageURL
}

// acGatewayHost 加航航班级网关的域名（截获匹配用）。
const acGatewayHost = "akamai-gw-cargo.digital.aircanada.com"
