package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"arrivaltracker/internal/config"
)

func TestPluginSettingsRoundTrip(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
		// 后端认定由插件接管的航司（面板据此只显示这些）
		settings.TrackingSkipPrefixes = []string{"112", "235"}
	})

	status, body := workbenchRequest(t, env, http.MethodGet, "/api/workbench/plugin-settings", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("读取插件配置状态码 = %d：%s", status, body)
	}
	var first struct {
		Settings     map[string]string `json:"settings"`
		SkipPrefixes []string          `json:"skip_prefixes"`
	}
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if first.Settings == nil {
		t.Fatal("settings 不应为 null")
	}
	if len(first.SkipPrefixes) != 2 || first.SkipPrefixes[0] != "112" {
		t.Fatalf("skip_prefixes = %v", first.SkipPrefixes)
	}

	status, body = workbenchRequest(t, env, http.MethodPut, "/api/workbench/plugin-settings", "secret-token",
		map[string]any{"panelRefreshSeconds": 30, "localScreenshot": false})
	if status != http.StatusOK {
		t.Fatalf("保存状态码 = %d：%s", status, body)
	}
	var saved struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatalf("解析保存结果失败：%v", err)
	}
	if saved.Settings["panelRefreshSeconds"] != "30" || saved.Settings["localScreenshot"] != "false" {
		t.Fatalf("保存结果 = %v", saved.Settings)
	}

	// 再读一次确认已落库
	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/plugin-settings", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("再次读取状态码 = %d", status)
	}
	var again struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(body, &again); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if again.Settings["panelRefreshSeconds"] != "30" {
		t.Fatalf("重启读到的配置 = %v", again.Settings)
	}
}

func TestPluginSettingsValidation(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
	})

	cases := []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{"刷新间隔超范围", map[string]any{"panelRefreshSeconds": 1}, http.StatusBadRequest},
		{"未知键", map[string]any{"somethingElse": 1}, http.StatusBadRequest},
		{"截图非布尔", map[string]any{"localScreenshot": "yes"}, http.StatusBadRequest},
		{"已下线的并发配置", map[string]any{"localConcurrency": 2}, http.StatusBadRequest},
	}
	for _, item := range cases {
		status, body := workbenchRequest(t, env, http.MethodPut, "/api/workbench/plugin-settings", "secret-token", item.payload)
		if status != item.want {
			t.Fatalf("%s 状态码 = %d，期望 %d：%s", item.name, status, item.want, body)
		}
	}

	// 无令牌不可读写
	if status, _ := workbenchRequest(t, env, http.MethodGet, "/api/workbench/plugin-settings", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("无令牌读取状态码 = %d，期望 401", status)
	}
}