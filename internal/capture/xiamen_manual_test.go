package capture

// 手动验证：用真实浏览器按 731 规则的 capture.steps 在厦航站点查询并截图。
// 运行：go test ./internal/capture -run TestManualXiamenCapture -v
// 依赖外网与 Chrome，普通 CI 不跑（文件名带 manual）。
//
// 该测试同时验证：steps 填城市对+运单号后，结果行 #tabGrid tr 能出现，
// 截图应为带航班/状态的查询结果页而不是表单页。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

func TestManualXiamenCapture(t *testing.T) {
	if os.Getenv("XIAMEN_CAPTURE_TEST") == "" {
		t.Skip("设置 XIAMEN_CAPTURE_TEST=1 才运行真实站点截图验证")
	}
	registry, err := rules.Load(filepath.Join("..", "..", "config", "airlines.json"))
	if err != nil {
		t.Fatalf("加载规则失败：%v", err)
	}
	rule := registry.Get("731")
	if rule == nil {
		t.Fatalf("缺少 731 规则")
	}
	base, _ := os.Getwd()
	capturer := New(&config.Settings{
		CaptureEnabled:  true,
		CaptureHeadless: true,
		CaptureTimeout:  45,
		CaptureDir:      filepath.Join(base, "..", "..", "data", "screenshots"),
		BaseDir:         filepath.Join(base, "..", ".."),
	})
	defer capturer.Close()
	if available, err := capturer.Available(); !available {
		t.Skipf("本机没有可用于截图的浏览器：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := capturer.Capture(ctx, Request{AWB: "731-90281623", Rule: rule, Event: "manual-test"})
	if err != nil {
		t.Fatalf("截图失败：%v", err)
	}
	t.Logf("截图成功：%s (%dx%d, %d bytes)", result.Path, result.Width, result.Height, result.Bytes)
}
