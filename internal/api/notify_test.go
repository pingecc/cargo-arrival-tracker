package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"arrivaltracker/internal/config"
)

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestWorkbenchNotifyNow(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
	})

	if status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/webhooks", "secret-token", map[string]any{
		"name": "测试群", "url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		"events": []string{"split", "landed"}, "enabled": true,
	}); status != http.StatusOK {
		t.Fatalf("创建 webhook = %d：%s", status, body)
	}

	if status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678"}, "source": "test"}); status != http.StatusOK {
		t.Fatalf("新增提单 = %d：%s", status, body)
	}

	// 先回传一次分批结果 + 截图（插件链路），让该票有一张最新截图
	report := map[string]any{
		"ok":     true,
		"source": "browser",
		"records": []map[string]any{
			{"flight_no": "AC008/AC122", "origin": "HKG", "destination": "YYZ", "batch_label": "1/2",
				"pieces": 14, "arrival_time": "2026-11-20 20:03", "arrival_kind": "实际", "status": "已到达"},
			{"flight_no": "AC008/AC114", "origin": "HKG", "destination": "YYZ", "batch_label": "2/2",
				"pieces": 60, "arrival_time": "2026-11-21 01:28", "arrival_kind": "实际", "status": "已到达"},
		},
		"screenshot_base64":       tinyPNGBase64,
		"screenshot_content_type": "image/png",
	}
	if status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/888-12345678/report", "secret-token", report); status != http.StatusOK {
		t.Fatalf("回传结果 = %d：%s", status, body)
	}

	// 手动重新通知：应入队，并带上最新截图
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/888-12345678/notify", "secret-token",
		map[string]any{"event": "split"})
	if status != http.StatusOK {
		t.Fatalf("补发通知 = %d：%s", status, body)
	}
	var first struct {
		Queued       int    `json:"queued"`
		Event        string `json:"event"`
		ScreenshotID string `json:"screenshot_id"`
	}
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatalf("解析补发结果失败：%v", err)
	}
	if first.Queued != 1 || first.Event != "split" {
		t.Fatalf("补发结果 = %+v", first)
	}
	if first.ScreenshotID == "" {
		t.Fatalf("有截图时应带上最新截图：%+v", first)
	}

	// 再点一次：允许重复发送
	status, body = workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/888-12345678/notify", "secret-token",
		map[string]any{"event": "split"})
	if status != http.StatusOK {
		t.Fatalf("再次补发 = %d：%s", status, body)
	}
	var second struct {
		Queued int `json:"queued"`
	}
	if err := json.Unmarshal(body, &second); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if second.Queued != 1 {
		t.Fatalf("重复点击也应再次入队：%+v", second)
	}
}

func TestWorkbenchNotifyNowNotFound(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
	})
	status, _ := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/999-00000000/notify", "secret-token",
		map[string]any{"event": "split"})
	if status != http.StatusNotFound {
		t.Fatalf("不存在的提单状态码 = %d，期望 404", status)
	}
}