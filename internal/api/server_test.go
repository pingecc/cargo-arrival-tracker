package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/excel"
	"arrivaltracker/internal/tracktrace"
)

// testRules 三个演示航司：888/777 启用，666 停用。
const testRules = `{
  "version": 1,
  "airlines": [
    {"code": "888", "name": "演示航空", "adapter": "demo",
     "source_url": "/demo/track/{code}/{awb}",
     "request": {"url": "http://demo.local/demo/track/{code}/{awb}"},
     "extract": {"type": "table", "table": {
        "row_selector": "#flight-table tbody tr", "take": "last",
        "columns": {"flight_no": "td:nth-child(1)", "origin": "td:nth-child(2)",
                    "departure_time": "td:nth-child(3)", "destination": "td:nth-child(4)",
                    "arrival_time": "td:nth-child(5)", "status": "td:nth-child(6)"}}}},
    {"code": "777", "name": "示例货运", "adapter": "demo",
     "request": {"url": "http://demo.local/demo/track/{code}/{awb}"},
     "extract": {"type": "table", "table": {
        "row_selector": "#flight-table tbody tr",
        "columns": {"arrival_time": "td:nth-child(5)", "flight_no": "td:nth-child(1)"}}}},
    {"code": "666", "name": "停用航空", "enabled": false, "adapter": "demo",
     "request": {"url": "http://demo.local/demo/track/{code}/{awb}"},
     "extract": {"type": "table", "table": {
        "row_selector": "tr", "columns": {"arrival_time": "td:nth-child(5)"}}}}
  ]
}`

type testEnv struct {
	server *Server
	http   *httptest.Server
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWith(t, nil)
}

// newTestEnvWith 允许测试改配置（如关闭 CORS、设置跟踪参数）。
func newTestEnvWith(t *testing.T, mutate func(*config.Settings)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "airlines.json")
	if err := os.WriteFile(configPath, []byte(testRules), 0o644); err != nil {
		t.Fatalf("写入测试规则失败：%v", err)
	}
	settings := &config.Settings{
		Host:              "127.0.0.1",
		Port:              0,
		AirlinesFile:      configPath,
		DBPath:            filepath.Join(dir, "history.db"),
		MaxConcurrency:    3,
		FetchTimeout:      10,
		PlaywrightTimeout: 10,
		HistoryLimit:      50,
	}
	if mutate != nil {
		mutate(settings)
	}
	server, err := New(settings)
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return &testEnv{server: server, http: httpServer}
}

// fakeResolver 替换 track-trace，避免测试依赖外网。
type fakeResolver struct {
	hint *tracktrace.Hint
}

func (f fakeResolver) Resolve(_ context.Context, _ string) *tracktrace.Hint {
	return f.hint
}

func (e *testEnv) get(t *testing.T, path string) (int, []byte, http.Header) {
	t.Helper()
	response, err := http.Get(e.http.URL + path)
	if err != nil {
		t.Fatalf("GET %s 失败：%v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, body, response.Header
}

func (e *testEnv) postJSON(t *testing.T, path string, payload any) (int, []byte) {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化请求失败：%v", err)
	}
	response, err := http.Post(e.http.URL+path, "application/json", bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("POST %s 失败：%v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, body
}

func decodeList(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var items []map[string]any
	if err := json.Unmarshal(body, &items); err != nil {
		t.Fatalf("响应不是数组：%s", string(body))
	}
	return items
}

func TestHealthAndAirlines(t *testing.T) {
	env := newTestEnv(t)
	status, body, header := env.get(t, "/api/health")
	if status != 200 {
		t.Fatalf("状态码 = %d", status)
	}
	if header.Get("X-Response-Time") == "" {
		t.Fatal("缺少 X-Response-Time 响应头")
	}

	var health map[string]any
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if health["ok"] != true {
		t.Fatalf("ok = %v", health["ok"])
	}
	if health["airlines"].(float64) != 3 {
		t.Fatalf("airlines = %v", health["airlines"])
	}

	_, body, _ = env.get(t, "/api/airlines")
	var airlines struct {
		Airlines []map[string]any `json:"airlines"`
		Warnings []string         `json:"warnings"`
		Error    any              `json:"error"`
	}
	if err := json.Unmarshal(body, &airlines); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	var codes []string
	for _, item := range airlines.Airlines {
		codes = append(codes, item["code"].(string))
	}
	if strings.Join(codes, ",") != "888,777,666" {
		t.Fatalf("codes = %v", codes)
	}
}

func TestQuerySuccess(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.postJSON(t, "/api/query", map[string]any{"awb": "88812345678"})
	if status != 200 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
	items := decodeList(t, body)
	if len(items) != 1 {
		t.Fatalf("结果数 = %d", len(items))
	}
	item := items[0]
	if item["ok"] != true {
		t.Fatalf("ok = %v（%v）", item["ok"], item["error"])
	}
	if item["awb"] != "888-12345678" {
		t.Errorf("awb = %v", item["awb"])
	}
	if item["airline_code"] != "888" {
		t.Errorf("airline_code = %v", item["airline_code"])
	}
	if item["airline_name"] != "演示航空" {
		t.Errorf("airline_name = %v", item["airline_name"])
	}
	if item["arrival_time"] == nil || item["arrival_time"] == "" {
		t.Errorf("arrival_time = %v", item["arrival_time"])
	}
	if item["source_url"] != "/demo/track/888/888-12345678" {
		t.Errorf("source_url = %v", item["source_url"])
	}
	if item["duration_ms"] == nil {
		t.Error("duration_ms 应有时长")
	}
	// 指针字段应输出 null 而不是被省略
	if _, exists := item["batch_label"]; !exists {
		t.Error("响应里缺少 batch_label 字段")
	}
}

func TestQueryUnknownAirline(t *testing.T) {
	env := newTestEnv(t)
	env.server.Queryer.Resolver = fakeResolver{}
	_, body := env.postJSON(t, "/api/query", map[string]any{"awb": "999-12345678"})
	items := decodeList(t, body)
	if items[0]["ok"] != false {
		t.Fatal("应查询失败")
	}
	if !strings.Contains(items[0]["error"].(string), "未配置航司代码 999") {
		t.Fatalf("error = %v", items[0]["error"])
	}
}

func TestQueryUnknownAirlineWithHint(t *testing.T) {
	env := newTestEnv(t)
	env.server.Queryer.Resolver = fakeResolver{hint: &tracktrace.Hint{
		AWB: "999-12345678", Name: "Air China", Code: "CA",
		URL: "https://example.com/track?awb=999-12345678",
	}}
	_, body := env.postJSON(t, "/api/query", map[string]any{"awb": "999-12345678"})
	message := decodeList(t, body)[0]["error"].(string)
	if !strings.Contains(message, "Air China") || !strings.Contains(message, "https://example.com/track") {
		t.Fatalf("error = %q", message)
	}
}

func TestQueryInvalidNumber(t *testing.T) {
	env := newTestEnv(t)
	env.server.Queryer.Resolver = fakeResolver{}
	_, body := env.postJSON(t, "/api/query", map[string]any{"awb": "abc"})
	message := decodeList(t, body)[0]["error"].(string)
	if !strings.Contains(message, "无法识别航司代码") {
		t.Fatalf("error = %q", message)
	}
}

func TestQueryNoTrack(t *testing.T) {
	env := newTestEnv(t)
	_, body := env.postJSON(t, "/api/query", map[string]any{"awb": "888-12345679"})
	item := decodeList(t, body)[0]
	if item["ok"] != false {
		t.Fatal("应查询失败")
	}
	if !strings.Contains(item["error"].(string), "没有匹配的结果行") {
		t.Fatalf("error = %v", item["error"])
	}
	if item["raw_excerpt"] == nil || item["raw_excerpt"] == "" {
		t.Fatal("失败时应带页面摘要")
	}
}

func TestQueryUpstreamFailure(t *testing.T) {
	env := newTestEnv(t)
	_, body := env.postJSON(t, "/api/query", map[string]any{"awb": "888-12345600"})
	message := decodeList(t, body)[0]["error"].(string)
	if !strings.Contains(message, "HTTP 502") {
		t.Fatalf("error = %q", message)
	}
}

func TestQueryEmptyAWB(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.postJSON(t, "/api/query", map[string]any{"awb": "  "})
	if status != 400 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), "提单号不能为空") {
		t.Fatalf("body = %s", body)
	}
}

func TestBatchDedupAndOrder(t *testing.T) {
	env := newTestEnv(t)
	env.server.Queryer.Resolver = fakeResolver{}
	status, body := env.postJSON(t, "/api/batch", map[string]any{
		"awbs": []string{"888-12345678", "88812345678", "777-87654321", "999-12345678"},
	})
	if status != 200 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
	var created struct {
		JobID string `json:"job_id"`
		Total int    `json:"total"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if created.Total != 3 {
		t.Fatalf("total = %d（应去重成 3 条）", created.Total)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		_, snapshotBody, _ := env.get(t, "/api/batch/"+created.JobID)
		var snapshot map[string]any
		if err := json.Unmarshal(snapshotBody, &snapshot); err != nil {
			t.Fatalf("解析快照失败：%v", err)
		}
		if snapshot["status"] == "running" {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if snapshot["status"] != "done" {
			t.Fatalf("status = %v", snapshot["status"])
		}
		if snapshot["done"].(float64) != 3 {
			t.Fatalf("done = %v", snapshot["done"])
		}
		results := snapshot["results"].([]any)
		if len(results) != 3 {
			t.Fatalf("rows = %d", len(results))
		}
		wantAWB := []string{"888-12345678", "777-87654321", "999-12345678"}
		for index, raw := range results {
			item := raw.(map[string]any)
			if item["awb"] != wantAWB[index] {
				t.Errorf("第 %d 条 awb = %v，want %s", index, item["awb"], wantAWB[index])
			}
			if item["seq"].(float64) != float64(index+1) {
				t.Errorf("第 %d 条 seq = %v", index, item["seq"])
			}
		}
		return
	}
	t.Fatal("批量任务超时")
}

func TestBatchEmpty(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.postJSON(t, "/api/batch", map[string]any{"awbs": []string{"", "  "}})
	if status != 400 || !strings.Contains(string(body), "没有可查询的提单号") {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
}

func TestBatchUnknownJob(t *testing.T) {
	env := newTestEnv(t)
	status, _, _ := env.get(t, "/api/batch/not-exist")
	if status != 404 {
		t.Fatalf("状态码 = %d", status)
	}
}

func buildTestXLSX(t *testing.T) []byte {
	t.Helper()
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()
	_ = workbook.SetCellStr("Sheet1", "A1", "提单号")
	_ = workbook.SetCellStr("Sheet1", "B1", "备注")
	_ = workbook.SetCellStr("Sheet1", "A2", "888-12345678")
	_ = workbook.SetCellStr("Sheet1", "B2", "测试")
	_ = workbook.SetCellStr("Sheet1", "A3", "777-87654321")
	_ = workbook.SetCellStr("Sheet1", "B3", "测试")
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("生成测试 Excel 失败：%v", err)
	}
	return buffer.Bytes()
}

func (e *testEnv) upload(t *testing.T, filename string, data []byte) (int, []byte) {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("构造上传请求失败：%v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("写入上传内容失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关闭上传请求失败：%v", err)
	}

	response, err := http.Post(e.http.URL+"/api/import", writer.FormDataContentType(), buffer)
	if err != nil {
		t.Fatalf("上传失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, body
}

func TestImportUpload(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.upload(t, "awbs.xlsx", buildTestXLSX(t))
	if status != 200 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
	var payload struct {
		AWBs   []string `json:"awbs"`
		Count  int      `json:"count"`
		Column string   `json:"column"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if strings.Join(payload.AWBs, ",") != "888-12345678,777-87654321" {
		t.Fatalf("awbs = %v", payload.AWBs)
	}
	if payload.Column != "提单号" {
		t.Fatalf("column = %q", payload.Column)
	}
}

func TestImportRejectsUnknownType(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.upload(t, "a.pdf", []byte("888-12345678"))
	if status != 400 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
}

// exportWorkbook 发一次 /api/export，返回响应头与工作簿（便于逐格断言）。
func exportWorkbook(t *testing.T, env *testEnv, payload map[string]any) (http.Header, *excelize.File) {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化导出请求失败：%v", err)
	}
	response, err := http.Post(env.http.URL+"/api/export", "application/json", bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	data, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d：%s", response.StatusCode, data)
	}
	if len(data) < 2 || data[0] != 'P' || data[1] != 'K' {
		t.Fatal("导出内容不是 xlsx（缺少 PK 头）")
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("导出的文件无法打开：%v", err)
	}
	t.Cleanup(func() { _ = workbook.Close() })
	return response.Header, workbook
}

func exportQueryRow(awb string) map[string]any {
	return map[string]any{
		"awb": awb, "airline_code": "888", "airline_name": "演示航空",
		"status": "预计到达", "is_split": true, "batch_count": 2, "pieces": 47,
		"flight_no": "D8123、D8456", "origin": "PVG", "destination": "FRA",
		"departure_time": "2026-11-11 18:40",
		"arrival_time":   "2026-11-13 14:05", "arrival_kind": "预计",
		"actual_arrival": "2026-11-11 21:25", "estimated_arrival": "2026-11-13 14:05",
		"planned_arrival": "",
		"last_checked_at": "2026-11-13 15:00:00",
		"source_url":      "/demo/track/888/888-12345678", "ok": true,
	}
}

// trackingExportValue 按表头名读导出的单元格：加列时不用改一串字母坐标。
func trackingExportValue(t *testing.T, workbook *excelize.File, label string, row int) string {
	t.Helper()
	for index := 1; index <= len(excel.TrackingColumns); index++ {
		headCell, err := excelize.CoordinatesToCellName(index, 2)
		if err != nil {
			t.Fatalf("计算表头单元格失败：%v", err)
		}
		value, err := workbook.GetCellValue("跟踪提单", headCell)
		if err != nil {
			t.Fatalf("读取表头失败：%v", err)
		}
		if value != label {
			continue
		}
		cell, err := excelize.CoordinatesToCellName(index, row)
		if err != nil {
			t.Fatalf("计算单元格失败：%v", err)
		}
		cellValue, err := workbook.GetCellValue("跟踪提单", cell)
		if err != nil {
			t.Fatalf("读取单元格失败：%v", err)
		}
		return cellValue
	}
	t.Fatalf("导出表头里没有 %q", label)
	return ""
}

// TestExportMatchesWorkbenchLayout 实时查询导出与工作台导出必须是同一套 sheet / 列。
func TestExportMatchesWorkbenchLayout(t *testing.T) {
	env := newTestEnv(t)
	header, workbook := exportWorkbook(t, env, map[string]any{
		"results":      []map[string]any{exportQueryRow("888-12345678")},
		"title":        "实时查询结果 · 1 票",
		"filename":     "实时查询-20261204-174512.xlsx",
		"filter_label": "实时查询结果",
	})

	if !strings.HasPrefix(header.Get("Content-Type"),
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet") {
		t.Fatalf("content-type = %q", header.Get("Content-Type"))
	}
	disposition := header.Get("Content-Disposition")
	if !strings.Contains(disposition, "attachment") {
		t.Fatalf("content-disposition = %q", disposition)
	}
	if _, params, err := mime.ParseMediaType(disposition); err != nil {
		t.Fatalf("解析 content-disposition 失败：%v", err)
	} else if params["filename"] != "实时查询-20261204-174512.xlsx" {
		t.Fatalf("下载文件名 = %q", params["filename"])
	}
	if rows := header.Get("X-Export-Rows"); rows != "1" {
		t.Fatalf("X-Export-Rows = %q", rows)
	}

	if sheets := workbook.GetSheetList(); len(sheets) != 2 || sheets[0] != "跟踪提单" || sheets[1] != "导出说明" {
		t.Fatalf("sheet = %v", sheets)
	}
	if title, _ := workbook.GetCellValue("跟踪提单", "A1"); title != "实时查询结果 · 1 票" {
		t.Fatalf("标题 = %q", title)
	}
	// 表头与工作台导出同源：由 excel.TrackingColumns 生成。
	for index, column := range excel.TrackingColumns {
		cell, err := excelize.CoordinatesToCellName(index+1, 2)
		if err != nil {
			t.Fatalf("计算表头单元格失败：%v", err)
		}
		if got, _ := workbook.GetCellValue("跟踪提单", cell); got != column.Label {
			t.Fatalf("第 %d 列表头 = %q，期望 %q", index+1, got, column.Label)
		}
	}

	want := map[string]string{
		"提单号":  "888-12345678",
		"航司":   "演示航空（888）",
		"航班号":  "D8123、D8456",
		"起飞时间": "2026-11-11 18:40:00",
		"最新落地": "2026-11-13 14:05:00",
		"落地类型": "预计",
		"实际落地": "2026-11-11 21:25:00",
		"预计落地": "2026-11-13 14:05:00",
		"分批":   "分批 2 批",
		"件数":   "47",
		"最后查询": "2026-11-13 15:00:00",
		"跟踪状态": "未加入跟踪",
		"结果":   "正常",
		"数据来源": "/demo/track/888/888-12345678",
	}
	for label, expected := range want {
		if got := trackingExportValue(t, workbook, label, 3); got != expected {
			t.Errorf("%s = %q，期望 %q", label, got, expected)
		}
	}
}

// TestExportMarksTrackedAndFailed 已加入跟踪的票补跟踪状态/备注；查询失败写进「结果」列。
func TestExportMarksTrackedAndFailed(t *testing.T) {
	env := newWorkbenchEnv(t)
	if status, body := workbenchRequest(t, env, http.MethodPost, "/api/workbench/shipments", "secret-token",
		map[string]any{"awbs": []string{"888-12345678"}, "note": "客户 A"}); status != http.StatusOK {
		t.Fatalf("新增状态码 = %d：%s", status, body)
	}

	_, workbook := exportWorkbook(t, env, map[string]any{
		"results": []map[string]any{
			exportQueryRow("888-12345678"),
			{"awb": "999-12345678", "ok": false, "error": "未找到该提单的航司规则"},
		},
		"title":        "实时查询结果 · 2 票",
		"filter_label": "实时查询结果",
	})

	if got := trackingExportValue(t, workbook, "跟踪状态", 3); got != "在跟" {
		t.Errorf("已加入跟踪的票 跟踪状态 = %q，期望「在跟」", got)
	}
	if got := trackingExportValue(t, workbook, "备注", 3); got != "客户 A" {
		t.Errorf("已加入跟踪的票 备注 = %q，期望「客户 A」", got)
	}
	if got := trackingExportValue(t, workbook, "加入时间", 3); got == "" {
		t.Error("已加入跟踪的票缺少加入时间")
	}
	if got := trackingExportValue(t, workbook, "跟踪状态", 4); got != "未加入跟踪" {
		t.Errorf("未加入跟踪的票 跟踪状态 = %q", got)
	}
	if got := trackingExportValue(t, workbook, "结果", 4); got != "异常：未找到该提单的航司规则" {
		t.Errorf("失败票 结果 = %q", got)
	}
	if got := trackingExportValue(t, workbook, "结果", 3); got != "正常" {
		t.Errorf("成功票 结果 = %q", got)
	}
}

func TestExportFileName(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 45, 12, 0, time.Local)
	cases := []struct {
		name string
		raw  any
		want string
	}{
		{"带中文的原样保留", "实时查询-20261204-174512.xlsx", "实时查询-20261204-174512.xlsx"},
		{"缺扩展名补 .xlsx", "报告", "报告.xlsx"},
		{"去掉目录与非法字符", "../ secrets/报告<1>.xlsx", "报告1.xlsx"},
		{"反斜杠路径也去掉", `windows\报告.xlsx`, "报告.xlsx"},
		{"空值退回默认名", "", "查询结果-20261204-174512.xlsx"},
		{"非字符串退回默认名", 42, "查询结果-20261204-174512.xlsx"},
	}
	for _, item := range cases {
		if got := exportFileName(item.raw, now); got != item.want {
			t.Errorf("%s：exportFileName(%v) = %q，期望 %q", item.name, item.raw, got, item.want)
		}
	}
}

func TestExportEmpty(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.postJSON(t, "/api/export", map[string]any{"results": []any{}})
	if status != 400 || !strings.Contains(string(body), "没有可导出的数据") {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
}

func TestHistory(t *testing.T) {
	env := newTestEnv(t)
	env.postJSON(t, "/api/query", map[string]any{"awb": "888-12345678"})
	env.postJSON(t, "/api/query", map[string]any{"awb": "777-87654321"})

	status, body, _ := env.get(t, "/api/history?limit=10")
	if status != 200 {
		t.Fatalf("状态码 = %d", status)
	}
	var payload struct {
		Items []map[string]any `json:"items"`
		Count int              `json:"count"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if payload.Count != 2 {
		t.Fatalf("count = %d", payload.Count)
	}
	if payload.Items[0]["awb"] != "777-87654321" {
		t.Fatalf("应按时间倒序，首条 = %v", payload.Items[0]["awb"])
	}
	if payload.Items[0]["ok"] != true {
		t.Fatalf("ok = %v", payload.Items[0]["ok"])
	}

	// 按运单号过滤
	_, body, _ = env.get(t, "/api/history?limit=10&awb=88812345678")
	_ = json.Unmarshal(body, &payload)
	if payload.Count != 1 || payload.Items[0]["awb"] != "888-12345678" {
		t.Fatalf("过滤结果不对：%+v", payload.Items)
	}
}

func TestDemoPage(t *testing.T) {
	env := newTestEnv(t)
	status, body, _ := env.get(t, "/demo/track/888/888-12345678")
	if status != 200 {
		t.Fatalf("状态码 = %d", status)
	}
	if !strings.Contains(string(body), "运单号：888-12345678") {
		t.Fatal("演示页面内容缺失")
	}
	status, _, _ = env.get(t, "/demo/track/888/888-12345600")
	if status != 502 {
		t.Fatalf("尾号 00 应返回 502，实际 %d", status)
	}
}

func TestReloadAirlines(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.postJSON(t, "/api/airlines/reload", map[string]any{})
	if status != 200 {
		t.Fatalf("状态码 = %d：%s", status, body)
	}
	if !strings.Contains(string(body), "演示航空") {
		t.Fatalf("body = %s", body)
	}
}

func TestRegistryBrokenDoesNotBlockStartup(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "airlines.json")
	if err := os.WriteFile(configPath, []byte("{oops"), 0o644); err != nil {
		t.Fatalf("写入坏规则失败：%v", err)
	}
	settings := &config.Settings{
		AirlinesFile: configPath,
		DBPath:       filepath.Join(dir, "history.db"),
		HistoryLimit: 50,
		FetchTimeout: 10,
	}
	server, err := New(settings)
	if err != nil {
		t.Fatalf("规则损坏不应阻止启动：%v", err)
	}
	t.Cleanup(server.Close)

	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)

	response, err := http.Get(httpServer.URL + "/api/health")
	if err != nil {
		t.Fatalf("健康检查失败：%v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	if !strings.Contains(string(body), "\"ok\":false") {
		t.Fatalf("health = %s", body)
	}

	queryResponse, err := http.Post(httpServer.URL+"/api/query", "application/json",
		strings.NewReader(`{"awb":"888-12345678"}`))
	if err != nil {
		t.Fatalf("查询失败：%v", err)
	}
	defer func() { _ = queryResponse.Body.Close() }()
	if queryResponse.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("规则未加载时查询应返回 503，实际 %d", queryResponse.StatusCode)
	}
}
