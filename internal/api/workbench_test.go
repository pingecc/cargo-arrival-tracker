package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/excel"
	"arrivaltracker/internal/workbench"
)

func workbenchRequest(t *testing.T, env *testEnv, method, path, token string, payload any) (int, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("序列化请求失败：%v", err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, env.http.URL+path, body)
	if err != nil {
		t.Fatalf("构造请求失败：%v", err)
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s 失败：%v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, _ := io.ReadAll(response.Body)
	return response.StatusCode, responseBody
}

func newWorkbenchEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWith(t, func(settings *config.Settings) {
		settings.WorkbenchToken = "secret-token"
		settings.TrackingEnabled = false
		settings.CaptureEnabled = false
		settings.TrackingInterval = 5
		settings.TrackingConcurrency = 1
	})
}

func TestWorkbenchRequiresToken(t *testing.T) {
	env := newWorkbenchEnv(t)
	status, _ := workbenchRequest(t, env, http.MethodGet, "/api/workbench/summary", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("无令牌状态码 = %d", status)
	}
	status, body := workbenchRequest(t, env, http.MethodGet, "/api/workbench/summary", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("带令牌状态码 = %d：%s", status, body)
	}
	var summary map[string]any
	if err := json.Unmarshal(body, &summary); err != nil {
		t.Fatalf("解析 summary 失败：%v", err)
	}
	if _, exists := summary["counts"]; !exists {
		t.Fatalf("summary 缺少 counts：%s", body)
	}

	// 原有查询接口不受工作台令牌影响。
	status, _ = workbenchRequest(t, env, http.MethodGet, "/api/health", "", nil)
	if status != http.StatusOK {
		t.Fatalf("health 状态码 = %d", status)
	}
}

func TestWorkbenchShipmentLifecycle(t *testing.T) {
	env := newWorkbenchEnv(t)
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678", "bad"}, "note": "测试"})
	if status != http.StatusOK {
		t.Fatalf("新增状态码 = %d：%s", status, body)
	}
	var added struct {
		Added   []string `json:"added"`
		Invalid []any    `json:"invalid"`
	}
	if err := json.Unmarshal(body, &added); err != nil {
		t.Fatalf("解析新增结果失败：%v", err)
	}
	if len(added.Added) != 1 || added.Added[0] != "888-12345678" || len(added.Invalid) != 1 {
		t.Fatalf("新增结果 = %+v", added)
	}

	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/shipments?q=888", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("列表状态码 = %d：%s", status, body)
	}
	var list struct {
		Items  []map[string]any `json:"items"`
		Total  int              `json:"total"`
		Counts map[string]any   `json:"counts"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("解析列表失败：%v", err)
	}
	if list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("列表 = %+v", list)
	}

	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/shipments/88812345678", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("详情状态码 = %d：%s", status, body)
	}

	status, body = workbenchRequest(t, env, http.MethodPatch, "/api/workbench/shipments/888-12345678", "secret-token",
		map[string]any{"note": "新备注", "enabled": false})
	if status != http.StatusOK {
		t.Fatalf("修改状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), "新备注") || !strings.Contains(string(body), `"enabled":false`) {
		t.Fatalf("修改结果 = %s", body)
	}

	status, body = workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/888-12345678/preview", "secret-token",
		map[string]any{"event": "split"})
	if status != http.StatusOK {
		t.Fatalf("预览状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), "888-12345678") {
		t.Fatalf("预览消息 = %s", body)
	}

	status, body = workbenchRequest(t, env, http.MethodDelete, "/api/workbench/shipments/888-12345678", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("删除状态码 = %d：%s", status, body)
	}
	status, _ = workbenchRequest(t, env, http.MethodGet, "/api/workbench/shipments/888-12345678", "secret-token", nil)
	if status != http.StatusNotFound {
		t.Fatalf("删除后状态码 = %d", status)
	}
}

func TestWorkbenchExportAndBulkDelete(t *testing.T) {
	env := newWorkbenchEnv(t)
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678", "777-87654321"}})
	if status != http.StatusOK {
		t.Fatalf("新增状态码 = %d：%s", status, body)
	}

	// 按搜索条件导出：q=888 只应导出 1 条。
	request, err := http.NewRequest(http.MethodGet, env.http.URL+"/api/workbench/shipments/export?q=888", nil)
	if err != nil {
		t.Fatalf("构造导出请求失败：%v", err)
	}
	request.Header.Set("Authorization", "Bearer secret-token")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("导出请求失败：%v", err)
	}
	payload, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("导出状态码 = %d：%s", response.StatusCode, payload)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.Contains(contentType, "spreadsheetml") {
		t.Fatalf("导出 Content-Type = %q", contentType)
	}
	if disposition := response.Header.Get("Content-Disposition"); !strings.Contains(disposition, "attachment") {
		t.Fatalf("导出 Content-Disposition = %q", disposition)
	}
	if rows := response.Header.Get("X-Export-Rows"); rows != "1" {
		t.Fatalf("导出条数 = %q，期望 1", rows)
	}
	if !bytes.HasPrefix(payload, []byte("PK")) {
		t.Fatalf("导出内容不是 xlsx：%q", payload[:min(len(payload), 16)])
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("导出的 Excel 无法打开：%v", err)
	}
	defer func() { _ = workbook.Close() }()
	rows, err := workbook.GetRows("跟踪提单")
	if err != nil {
		t.Fatalf("读取导出内容失败：%v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("导出表行数 = %d（应为标题+表头+1 条数据）：%v", len(rows), rows)
	}
	// 用户反馈：导出的表里必须有「起飞时间」这一列（列序在「件数」与「最新落地」之间）。
	header := rows[1]
	if len(header) != len(excel.TrackingColumns) {
		t.Fatalf("表头列数 = %d，期望 %d：%v", len(header), len(excel.TrackingColumns), header)
	}
	departureIndex := -1
	for index, label := range header {
		if label == "起飞时间" {
			departureIndex = index
		}
	}
	if departureIndex < 0 {
		t.Fatalf("导出表头缺少「起飞时间」：%v", header)
	}
	if next := header[departureIndex+1]; next != "最新落地" {
		t.Errorf("「起飞时间」后面应为「最新落地」，实际 %q", next)
	}

	// 没有命中数据时应给出明确错误，而不是空文件。
	status, body = workbenchRequest(t, env, http.MethodGet,
		"/api/workbench/shipments/export?q=no-such-awb", "secret-token", nil)
	if status != http.StatusBadRequest || !strings.Contains(string(body), "没有可导出") {
		t.Fatalf("空结果导出状态码 = %d：%s", status, body)
	}

	// 批量清除：1 条存在、1 条不存在。
	status, body = workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/delete", "secret-token",
		map[string]any{"awbs": []string{"888-12345678", "111-00000001"}})
	if status != http.StatusOK {
		t.Fatalf("批量清除状态码 = %d：%s", status, body)
	}
	var deleted struct {
		Deleted []string `json:"deleted"`
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal(body, &deleted); err != nil {
		t.Fatalf("解析批量清除结果失败：%v", err)
	}
	if len(deleted.Deleted) != 1 || len(deleted.Missing) != 1 {
		t.Fatalf("批量清除结果 = %+v", deleted)
	}

	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/shipments", "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("清除后列表状态码 = %d：%s", status, body)
	}
	var list struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("解析列表失败：%v", err)
	}
	if list.Total != 1 {
		t.Fatalf("清除后剩余 = %d，期望 1", list.Total)
	}

	status, _ = workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments/delete", "secret-token",
		map[string]any{"awbs": []string{}})
	if status != http.StatusBadRequest {
		t.Fatalf("空 awbs 状态码 = %d，期望 400", status)
	}

	// 导出接口同样受工作台令牌保护。
	status, _ = workbenchRequest(t, env, http.MethodGet, "/api/workbench/shipments/export", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("无令牌导出状态码 = %d", status)
	}
}

func TestWorkbenchWebhookLifecycle(t *testing.T) {
	env := newWorkbenchEnv(t)
	webhookURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test"
	status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/webhooks", "secret-token",
		map[string]any{"name": "测试群", "url": webhookURL, "events": []string{"split"}})
	if status != http.StatusOK {
		t.Fatalf("新增 webhook 状态码 = %d：%s", status, body)
	}
	var created struct {
		ID     string   `json:"id"`
		Events []string `json:"events"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("解析 webhook 失败：%v", err)
	}
	if created.ID == "" || len(created.Events) != 1 {
		t.Fatalf("webhook = %+v", created)
	}

	status, body = workbenchRequest(t, env, http.MethodPatch, "/api/workbench/webhooks/"+created.ID, "secret-token",
		map[string]any{"enabled": false, "events": []string{"split", "landed"}})
	if status != http.StatusOK {
		t.Fatalf("修改 webhook 状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), `"enabled":false`) {
		t.Fatalf("修改 webhook = %s", body)
	}

	status, body = workbenchRequest(t, env, http.MethodGet, "/api/workbench/webhooks", "secret-token", nil)
	if status != http.StatusOK || !strings.Contains(string(body), created.ID) {
		t.Fatalf("webhook 列表状态码 = %d：%s", status, body)
	}

	status, _ = workbenchRequest(t, env, http.MethodDelete, "/api/workbench/webhooks/"+created.ID, "secret-token", nil)
	if status != http.StatusOK {
		t.Fatalf("删除 webhook 状态码 = %d", status)
	}

	status, body = workbenchRequest(t, env, http.MethodPost, "/api/workbench/webhooks", "secret-token",
		map[string]any{"url": "https://evil.example.com/hook"})
	if status != http.StatusBadRequest {
		t.Fatalf("非法 webhook 状态码 = %d：%s", status, body)
	}
}

// TestTrackingDeparture 导出的起飞时间取首程离港（分批票取第一批有时间的批次），
// 与页面「起飞时间」列同口径。
func TestTrackingDeparture(t *testing.T) {
	text := func(value string) *string { return &value }
	batches := []workbench.Batch{
		{},                        // 老数据没有起飞时间
		{DepartureTime: text("")}, // 空串跳过
		{DepartureTime: text("2026-11-17 15:43")},
		{DepartureTime: text("2026-11-19 08:00")},
	}
	if got := trackingDeparture(batches); got != "2026-11-17 15:43" {
		t.Errorf("起飞时间 = %q，期望第一批有时间的批次", got)
	}
	if got := trackingDeparture(nil); got != "" {
		t.Errorf("没有批次时起飞时间应为空，实际 %q", got)
	}
}
