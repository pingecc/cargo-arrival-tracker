package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"arrivaltracker/internal/config"
)

type trackingPolicyView struct {
	Policy struct {
		Enabled               bool    `json:"enabled"`
		ScanSeconds           int     `json:"scan_seconds"`
		IntervalMinutes       int     `json:"interval_minutes"`
		BatchLimit            int     `json:"batch_limit"`
		BackoffFactor         float64 `json:"backoff_factor"`
		BackoffMaxMinutes     int     `json:"backoff_max_minutes"`
		BackoffMaxFailures    int     `json:"backoff_max_failures"`
		NotifyMaxAttempts     int     `json:"notify_max_attempts"`
		NotifyRetryMinutes    int     `json:"notify_retry_minutes"`
		NotifyIntervalSeconds int     `json:"notify_interval_seconds"`
		NotifyBatchLimit      int     `json:"notify_batch_limit"`
	} `json:"policy"`
	Defaults struct {
		ScanSeconds     int `json:"scan_seconds"`
		IntervalMinutes int `json:"interval_minutes"`
	} `json:"defaults"`
	Ranges struct {
		ScanSeconds     [2]int `json:"scan_seconds"`
		IntervalMinutes [2]int `json:"interval_minutes"`
	} `json:"ranges"`
	UpdatedAt string `json:"updated_at"`
}

func TestTrackingSettingsRoundTrip(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = true
		settings.TrackingInterval = 30
		settings.TrackingScanSeconds = 30
		settings.TrackingBatchLimit = 20
		settings.TrackingBackoffFactor = 2
		settings.TrackingBackoffMaxMinutes = 360
		settings.TrackingBackoffMaxFailures = 4
		settings.TrackingNotifyMaxAttempts = 3
		settings.TrackingNotifyRetryMinutes = 1
		settings.TrackingNotifyIntervalSeconds = 3
		settings.TrackingNotifyBatchLimit = 10
		settings.CaptureEnabled = false
	})

	if status, _ := workbenchRequest(t, env, http.MethodGet, "/api/workbench/tracking-settings", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("不带令牌应 401，实际 %d", status)
	}

	status, body := workbenchRequest(t, env, http.MethodGet, "/api/workbench/tracking-settings", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("读取轮询设置 = %d：%s", status, body)
	}
	var view trackingPolicyView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if !view.Policy.Enabled || view.Policy.ScanSeconds != 30 || view.Policy.IntervalMinutes != 30 {
		t.Fatalf("默认策略 = %+v", view.Policy)
	}
	if view.Policy.NotifyMaxAttempts != 3 || view.Policy.NotifyBatchLimit != 10 {
		t.Fatalf("默认通知策略 = %+v", view.Policy)
	}
	if view.Ranges.ScanSeconds != [2]int{5, 600} || view.Ranges.IntervalMinutes != [2]int{5, 1440} {
		t.Fatalf("区间 = %+v", view.Ranges)
	}
	if view.Defaults.ScanSeconds != 30 || view.Defaults.IntervalMinutes != 30 {
		t.Fatalf("默认值 = %+v", view.Defaults)
	}

	// 保存新策略：应立刻反映到 summary（说明是运行时生效，不是等重启）。
	status, body = workbenchRequest(t, env, http.MethodPut, "/api/workbench/tracking-settings", "secret-token",
		map[string]any{
			"enabled":                 false,
			"scan_seconds":            7,
			"interval_minutes":        12,
			"batch_limit":             40,
			"backoff_factor":          3,
			"backoff_max_minutes":     90,
			"backoff_max_failures":    2,
			"notify_max_attempts":     5,
			"notify_retry_minutes":    2,
			"notify_interval_seconds": 5,
			"notify_batch_limit":      30,
		})
	if status != http.StatusOK {
		t.Fatalf("保存轮询设置 = %d：%s", status, body)
	}
	var saved trackingPolicyView
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatalf("解析保存结果失败：%v", err)
	}
	if saved.Policy.ScanSeconds != 7 || saved.Policy.BatchLimit != 40 || saved.Policy.Enabled {
		t.Fatalf("保存结果 = %+v", saved.Policy)
	}
	if saved.Policy.BackoffFactor != 3 || saved.Policy.NotifyMaxAttempts != 5 {
		t.Fatalf("保存结果（退避/通知）= %+v", saved.Policy)
	}

	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/summary", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("读取总览 = %d：%s", status, body)
	}
	var summary struct {
		Tracking struct {
			Enabled         bool `json:"enabled"`
			ScanSeconds     int  `json:"scan_seconds"`
			IntervalMinutes int  `json:"interval_minutes"`
			BatchLimit      int  `json:"batch_limit"`
		} `json:"tracking"`
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		t.Fatalf("解析总览失败：%v", err)
	}
	if summary.Tracking.Enabled || summary.Tracking.ScanSeconds != 7 ||
		summary.Tracking.IntervalMinutes != 12 || summary.Tracking.BatchLimit != 40 {
		t.Fatalf("总览里的轮询状态 = %+v（应已按新设置生效）", summary.Tracking)
	}

	// 再读一次确认已落库
	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/tracking-settings", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("再次读取 = %d：%s", status, body)
	}
	var again trackingPolicyView
	if err := json.Unmarshal(body, &again); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if again.Policy.ScanSeconds != 7 || again.Policy.NotifyBatchLimit != 30 {
		t.Fatalf("落库结果 = %+v", again.Policy)
	}
	if again.UpdatedAt == "" {
		t.Fatal("保存后应有 updated_at")
	}

	// 恢复默认：回到环境变量里的值
	status, body = workbenchRequest(t, env, http.MethodPost, "/api/workbench/tracking-settings/reset", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("恢复默认 = %d：%s", status, body)
	}
	var reset trackingPolicyView
	if err := json.Unmarshal(body, &reset); err != nil {
		t.Fatalf("解析恢复结果失败：%v", err)
	}
	if !reset.Policy.Enabled || reset.Policy.ScanSeconds != 30 || reset.Policy.IntervalMinutes != 30 {
		t.Fatalf("恢复后策略 = %+v", reset.Policy)
	}
}

func TestTrackingSettingsRejectsInvalid(t *testing.T) {
	env := newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
	})

	cases := []struct {
		name    string
		payload map[string]any
	}{
		{"扫描节拍过小", map[string]any{"scan_seconds": 1}},
		{"间隔过大", map[string]any{"interval_minutes": 5000}},
		{"退避倍数为 0", map[string]any{"backoff_factor": 0}},
		{"通知次数为 0", map[string]any{"notify_max_attempts": 0}},
	}
	for _, item := range cases {
		status, body := workbenchRequest(t, env, http.MethodPut, "/api/workbench/tracking-settings",
			"secret-token", item.payload)
		if status != http.StatusBadRequest {
			t.Fatalf("%s：应 400，实际 %d：%s", item.name, status, body)
		}
	}

	// 非法 JSON 也应 400
	status, _ := workbenchRequestRaw(t, env, http.MethodPut, "/api/workbench/tracking-settings", "secret-token", "{oops")
	if status != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400，实际 %d", status)
	}
}

// workbenchRequestRaw 发一段原始请求体（用于验证非法 JSON 的处理）。
func workbenchRequestRaw(t *testing.T, env *testEnv, method, path, token, body string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(method, env.http.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败：%v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s 失败：%v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, payload
}
