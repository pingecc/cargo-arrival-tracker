package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
)

// 1x1 透明 PNG，用来验证截图回传与下载链路。
const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestWorkbenchReportExternalResult(t *testing.T) {
	env := newWorkbenchEnv(t)
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678"}})
	if status != http.StatusOK {
		t.Fatalf("新增状态码 = %d：%s", status, body)
	}

	report := map[string]any{
		"ok":         true,
		"source":     "browser",
		"source_url": "https://example.com/track",
		"records": []map[string]any{
			{
				"flight_no": "KE0314/KE8283", "origin": "hkg", "destination": "yyz",
				"pieces": 26, "departure_time": "2026-11-10 03:16",
				"arrival_time": "2026-11-10 16:03", "arrival_kind": "实际",
				"status": "已交付", "batch_label": "1/2",
			},
			{
				"flight_no": "KE0077", "origin": "YYZ", "destination": "YVR",
				"pieces": 22, "departure_time": "2026-11-11 08:00",
				"arrival_time": "2026-11-11 11:30", "arrival_kind": "预计",
				"status": "运输中", "batch_label": "2/2",
			},
		},
		"screenshot_base64":       "data:image/png;base64," + tinyPNG,
		"screenshot_content_type": "image/png",
		"screenshot_width":        1280,
		"screenshot_height":       900,
	}
	status, body = workbenchRequest(t, env, http.MethodPost,
		"/api/workbench/shipments/888-12345678/report", "secret-token", report)
	if status != http.StatusOK {
		t.Fatalf("回传状态码 = %d：%s", status, body)
	}

	var response struct {
		Outcome struct {
			Found        bool   `json:"found"`
			Event        string `json:"event"`
			IsSplit      bool   `json:"is_split"`
			Landed       bool   `json:"landed"`
			OKCount      int    `json:"ok_count"`
			ScreenshotID string `json:"screenshot_id"`
		} `json:"outcome"`
		Shipment struct {
			AWB        string `json:"awb"`
			BatchCount int    `json:"batch_count"`
			IsSplit    bool   `json:"is_split"`
			Arrival    string `json:"arrival_time"`
			Kind       string `json:"arrival_kind"`
			Pieces     int    `json:"pieces"`
			Batches    []struct {
				FlightNo string `json:"flight_no"`
			} `json:"batches"`
			Screenshots []struct {
				ID    string `json:"id"`
				Bytes int    `json:"bytes"`
			} `json:"screenshots"`
		} `json:"shipment"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("解析回传响应失败：%v：%s", err, body)
	}
	if !response.Outcome.Found || response.Outcome.OKCount != 2 {
		t.Fatalf("outcome = %+v", response.Outcome)
	}
	if !response.Outcome.IsSplit || response.Outcome.Event != "split" {
		t.Fatalf("分批事件不对：%+v", response.Outcome)
	}
	if response.Shipment.BatchCount != 2 || len(response.Shipment.Batches) != 2 {
		t.Fatalf("批次条数 = %d / %d", response.Shipment.BatchCount, len(response.Shipment.Batches))
	}
	if response.Shipment.Batches[0].FlightNo != "KE0314/KE8283" {
		t.Fatalf("第一批航班号 = %q", response.Shipment.Batches[0].FlightNo)
	}
	if response.Shipment.Pieces != 48 {
		t.Fatalf("件数合计 = %d，期望 48", response.Shipment.Pieces)
	}
	// 没有全部实际落地：落地时间取最晚的预计，口径必须是「预计」。
	if response.Shipment.Arrival != "2026-11-11 11:30" || response.Shipment.Kind != "预计" {
		t.Fatalf("落地口径 = %s %s", response.Shipment.Arrival, response.Shipment.Kind)
	}
	if response.Outcome.ScreenshotID == "" || len(response.Shipment.Screenshots) != 1 {
		t.Fatalf("截图没有入库：%+v", response.Shipment.Screenshots)
	}
	if response.Shipment.Screenshots[0].Bytes == 0 {
		t.Fatalf("截图字节数 = 0")
	}

	// 截图可以通过接口取回
	status, image := workbenchRequest(t, env, http.MethodGet,
		"/api/workbench/screenshots/"+response.Outcome.ScreenshotID, "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("读取截图状态码 = %d：%s", status, image)
	}
	if len(image) == 0 {
		t.Fatal("截图内容为空")
	}
	want, _ := base64.StdEncoding.DecodeString(tinyPNG)
	if string(image) != string(want) {
		t.Fatalf("截图内容不一致：%d 字节", len(image))
	}
}

func TestWorkbenchReportFailureAndValidation(t *testing.T) {
	env := newWorkbenchEnv(t)
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678"}})
	if status != http.StatusOK {
		t.Fatalf("新增状态码 = %d：%s", status, body)
	}

	status, body = workbenchRequest(t, env, http.MethodPost,
		"/api/workbench/shipments/888-12345678/report", "secret-token",
		map[string]any{"ok": false, "error": "浏览器里会话失效"})
	if status != http.StatusOK {
		t.Fatalf("失败回传状态码 = %d：%s", status, body)
	}
	status, body = workbenchRequest(t, env, http.MethodGet,
		"/api/workbench/shipments/888-12345678", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("读取状态码 = %d", status)
	}
	var shipment struct {
		LastError    string `json:"last_error"`
		FailureCount int    `json:"failure_count"`
	}
	if err := json.Unmarshal(body, &shipment); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if shipment.LastError != "浏览器里会话失效" || shipment.FailureCount != 1 {
		t.Fatalf("失败记录 = %+v", shipment)
	}

	// 成功但没有 records：参数错误
	status, _ = workbenchRequest(t, env, http.MethodPost,
		"/api/workbench/shipments/888-12345678/report", "secret-token",
		map[string]any{"ok": true, "records": []map[string]any{}})
	if status != http.StatusBadRequest {
		t.Fatalf("空 records 状态码 = %d，期望 400", status)
	}

	// 不存在的提单：404
	status, _ = workbenchRequest(t, env, http.MethodPost,
		"/api/workbench/shipments/888-99999999/report", "secret-token",
		map[string]any{"ok": true, "records": []map[string]any{{"flight_no": "X"}}})
	if status != http.StatusNotFound {
		t.Fatalf("不存在提单状态码 = %d，期望 404", status)
	}

	// 没有令牌：401
	status, _ = workbenchRequest(t, env, http.MethodPost,
		"/api/workbench/shipments/888-12345678/report", "", map[string]any{"ok": false})
	if status != http.StatusUnauthorized {
		t.Fatalf("无令牌状态码 = %d，期望 401", status)
	}
}