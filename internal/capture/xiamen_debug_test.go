package capture

// 临时诊断：跑 731 截图步骤，失败时把页面文本和整页截图留下来看。
// 运行：XIAMEN_CAPTURE_TEST=1 go test ./internal/capture -run TestDebugXiamen -v

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

// rodPage 只是为了给 evalText 一个可读的类型名。
type rodPage = rod.Page

func evalText(page *rodPage, script string) string {
	result, err := page.Eval(script)
	if err != nil || result == nil {
		return "<eval 失败>"
	}
	return result.Value.Str()
}

func TestDebugXiamen(t *testing.T) {
	if os.Getenv("XIAMEN_CAPTURE_TEST") == "" {
		t.Skip("设置 XIAMEN_CAPTURE_TEST=1 才运行")
	}
	registry, err := rules.Load(filepath.Join("..", "..", "config", "airlines.json"))
	if err != nil {
		t.Fatalf("加载规则失败：%v", err)
	}
	rule := registry.Get("731")
	binary, err := adapters.BrowserBinaryFor(&config.Settings{})
	if err != nil {
		t.Fatalf("找不到浏览器：%v", err)
	}
	base, _ := os.Getwd()
	profile := filepath.Join(base, "..", "..", "data", "browser", "capture-debug")
	browser, controller, err := adapters.LaunchChrome(binary, profile, true, "")
	if err != nil {
		t.Fatalf("启动浏览器失败：%v", err)
	}
	defer controller.Kill()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatalf("打开页面失败：%v", err)
	}
	defer page.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	page = page.Context(ctx).Timeout(60 * time.Second)

	target := adapters.Render(rule.Capture["url"].(string), rule, "731-90281623")
	if err := page.Navigate(target); err != nil {
		t.Fatalf("导航失败：%v", err)
	}
	_ = page.WaitLoad()

	for i, raw := range rule.Capture["steps"].([]any) {
		step := adapters.RenderValue(raw, rule, "731-90281623").(map[string]any)
		if err := adapters.RunBrowserStep(page, step, 30*time.Second); err != nil {
			t.Logf("步骤 %d 失败：%v", i, err)
			t.Logf("页面文本：%s", evalText(page, `() => document.body ? document.body.innerText.slice(0, 1500) : ''`))
			if data, shotErr := page.Screenshot(true, nil); shotErr == nil {
				out := filepath.Join(base, "..", "..", "data", "screenshots", "debug-731.jpg")
				_ = os.WriteFile(out, data, 0o644)
				t.Logf("诊断截图：%s", out)
			}
			t.Fatalf("停止于步骤 %d", i)
		}
		t.Logf("步骤 %d 完成：%v", i, step["action"])
	}

	grid := evalText(page, `() => document.querySelector('#tabGrid') ? document.querySelector('#tabGrid').innerText.slice(0, 800) : '(无 #tabGrid)'`)
	t.Logf("结果区内容：%s", grid)
	ids := evalText(page, `() => { var d=document.querySelector('#DepartureAwb'); var a=document.querySelector('#ArrivalAwb'); var v=document.querySelector('#Ids'); return 'dep='+d.value+' code='+d.getAttribute('code')+' arr='+a.value+' code='+a.getAttribute('code')+' ids='+v.value }`)
	t.Logf("表单状态：%s", ids)
	fmt.Fprint(os.Stderr, "")
}
