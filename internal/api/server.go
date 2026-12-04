// Package api 提供 HTTP 接口（无前端页面），对应 Python 版 app/main.py 的路由层。
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/demo"
	"arrivaltracker/internal/excel"
	"arrivaltracker/internal/jobs"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/ocr"
	"arrivaltracker/internal/query"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/store"
	"arrivaltracker/internal/webui"
	"arrivaltracker/internal/workbench"
)

// Server 应用状态与路由。
type Server struct {
	Settings  *config.Settings
	History   *store.History
	Jobs      *jobs.Store
	Queryer   *query.Queryer
	Adapters  *adapters.Registry
	Workbench *workbench.Service

	registryMu    sync.RWMutex
	registry      *rules.Registry
	registryError *string
}

// New 初始化应用：打开历史库、加载规则、准备查询编排与任务表。
func New(settings *config.Settings) (*Server, error) {
	if settings == nil {
		settings = config.Get()
	}
	history, err := store.Open(settings.DBPath)
	if err != nil {
		return nil, err
	}

	server := &Server{
		Settings: settings,
		History:  history,
		Adapters: adapters.NewRegistry(),
	}
	server.loadRegistry()
	server.Queryer = query.New(server.Registry(), server.Adapters, settings)
	server.Jobs = jobs.NewStore(settings, server.Queryer, history)

	capturer := capture.New(settings)
	workbenchService, err := workbench.New(settings, server.Queryer, capturer)
	if err != nil {
		server.Adapters.CloseAll()
		_ = history.Close()
		return nil, err
	}
	server.Workbench = workbenchService
	server.Workbench.Start()
	return server, nil
}

// Close 释放资源。
func (s *Server) Close() {
	if s.Workbench != nil {
		s.Workbench.Close()
	}
	if s.Adapters != nil {
		s.Adapters.CloseAll()
	}
	ocr.Close()
	if s.History != nil {
		_ = s.History.Close()
	}
}

// Registry 返回当前规则集。
func (s *Server) Registry() *rules.Registry {
	s.registryMu.RLock()
	defer s.registryMu.RUnlock()
	return s.registry
}

// RegistryError 返回规则加载失败原因。
func (s *Server) RegistryError() *string {
	s.registryMu.RLock()
	defer s.registryMu.RUnlock()
	return s.registryError
}

func (s *Server) loadRegistry() {
	loaded, err := rules.Load(s.Settings.AirlinesFile)
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	if err != nil {
		s.registry = nil
		message := err.Error()
		s.registryError = &message
		log.Printf("航司规则加载失败：%v", err)
		return
	}
	s.registry = loaded
	s.registryError = nil
	log.Printf("已加载 %d 条航司规则", len(loaded.Rules))
	for _, rule := range loaded.Rules {
		if rule.Adapter == "ceair" {
			log.Printf("提示：东航 %s 需要 python3 + ddddocr 识别验证码（首次查询时自动拉起 OCR 子进程，"+
				"可用 OCR_PYTHON 指定解释器）", rule.Code)
		}
	}
}

// Handler 构建路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/ocr", s.handleOCR)
	mux.HandleFunc("GET /api/airlines", s.handleAirlines)
	mux.HandleFunc("POST /api/airlines/reload", s.handleReloadAirlines)
	mux.HandleFunc("POST /api/query", s.handleQuery)
	mux.HandleFunc("POST /api/batch", s.handleBatch)
	mux.HandleFunc("GET /api/batch/{job_id}", s.handleBatchStatus)
	mux.HandleFunc("POST /api/import", s.handleImport)
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("POST /api/export", s.handleExport)
	mux.HandleFunc("GET /demo/track/{code}/{awb}", s.handleDemoTrack)

	workbenchMux := http.NewServeMux()
	s.registerWorkbenchRoutes(workbenchMux)
	workbenchHandler := s.workbenchAuth(workbenchMux)
	for _, method := range []string{
		http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions,
	} {
		mux.Handle(method+" /api/workbench/", workbenchHandler)
	}

	// 页面只有内置工作台（go:embed），不依赖 Node/npm 或任何构建产物。
	// 旧版 React 查询页已移除。没有这条时它会被工作台的 SPA 回退悄悄渲染成首页，
// 容易让人以为旧页面还在，所以这里明确返回 404 并给出替代去处。
	removedPage := func(writer http.ResponseWriter, _ *http.Request) {
		writeError(writer, http.StatusNotFound,
			"旧版查询页已移除：请使用工作台首页 / 或浏览器插件 extension/")
	}
	mux.HandleFunc("GET /classic", removedPage)
	mux.HandleFunc("GET /classic/{rest...}", removedPage)
	mux.Handle("GET /", webui.Handler())
	return timingMiddleware(corsMiddleware(s.Settings.CorsOrigins, mux))
}

// capturedWriter 先把响应缓存下来，等处理完再写回，
// 这样才能在响应头里带上准确的 X-Response-Time。
type capturedWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *capturedWriter) Header() http.Header {
	return w.header
}

func (w *capturedWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *capturedWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(data)
}

func timingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		started := time.Now()
		captured := &capturedWriter{header: http.Header{}}
		next.ServeHTTP(captured, request)
		elapsed := time.Since(started).Milliseconds()

		for key, values := range captured.header {
			for _, value := range values {
				writer.Header().Add(key, value)
			}
		}
		writer.Header().Set("X-Response-Time", fmt.Sprintf("%dms", elapsed))

		status := captured.status
		if status == 0 {
			status = http.StatusOK
		}
		writer.WriteHeader(status)
		if _, err := writer.Write(captured.body.Bytes()); err != nil {
			log.Printf("写出响应失败：%v", err)
		}
	})
}

// ---------------- 处理函数 ----------------

// HealthPayload /api/health 的响应结构（字段顺序与 Python 版一致）。
type HealthPayload struct {
	OK       bool    `json:"ok"`
	Airlines int     `json:"airlines"`
	Error    *string `json:"error"`
	Time     string  `json:"time"`
}

func (s *Server) handleHealth(writer http.ResponseWriter, _ *http.Request) {
	registry := s.Registry()
	ok := registry != nil
	count := 0
	if registry != nil {
		count = len(registry.Rules)
	}
	writeJSON(writer, http.StatusOK, HealthPayload{
		OK:       ok,
		Airlines: count,
		Error:    s.RegistryError(),
		Time:     time.Now().Format("2006-01-02 15:04:05"),
	})
}

// OCRPayload /api/ocr 的响应结构（东航 112 的验证码识别依赖）。
type OCRPayload struct {
	OK    bool           `json:"ok"`
	OCR   map[string]any `json:"ocr"`
	Error string         `json:"error,omitempty"`
}

func (s *Server) handleOCR(writer http.ResponseWriter, _ *http.Request) {
	payload := OCRPayload{OCR: map[string]any{}}
	if err := ocr.Ping(); err != nil {
		payload.OK = false
		payload.Error = err.Error()
	} else {
		payload.OK = true
	}
	payload.OCR = ocr.Status()
	writeJSON(writer, http.StatusOK, payload)
}

func (s *Server) handleAirlines(writer http.ResponseWriter, _ *http.Request) {
	registry := s.Registry()
	if registry == nil {
		writeJSON(writer, http.StatusOK, map[string]any{
			"airlines": []any{},
			"error":    s.RegistryError(),
		})
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"airlines": registry.PublicList(),
		"warnings": registry.Warnings,
		"error":    nil,
	})
}

func (s *Server) handleReloadAirlines(writer http.ResponseWriter, _ *http.Request) {
	s.loadRegistry()
	registry := s.Registry()
	if registry == nil {
		detail := "航司规则未加载，请检查 config/airlines.json"
		if message := s.RegistryError(); message != nil {
			detail = *message
		}
		writeError(writer, http.StatusBadRequest, detail)
		return
	}
	s.Queryer.SetRegistry(registry)
	writeJSON(writer, http.StatusOK, map[string]any{
		"airlines": registry.PublicList(),
		"warnings": registry.Warnings,
	})
}

func (s *Server) handleQuery(writer http.ResponseWriter, request *http.Request) {
	if s.Registry() == nil {
		writeError(writer, http.StatusServiceUnavailable, s.registryDetail())
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	raw, _ := payload["awb"].(string)
	if strings.TrimSpace(raw) == "" {
		writeError(writer, http.StatusBadRequest, "提单号不能为空")
		return
	}

	results := s.Queryer.Query(request.Context(), raw)
	if err := s.History.Save(results, nil); err != nil {
		log.Printf("保存查询历史失败：%v", err)
	}
	writeJSON(writer, http.StatusOK, results)
}

func (s *Server) handleBatch(writer http.ResponseWriter, request *http.Request) {
	if s.Registry() == nil {
		writeError(writer, http.StatusServiceUnavailable, s.registryDetail())
		return
	}
	payload, err := decodeBody(request, 4<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}

	rawList := toStringSlice(payload["awbs"])
	cleaned := make([]string, 0, len(rawList))
	seen := map[string]bool{}
	for _, raw := range rawList {
		canonical := awb.Canonicalize(raw)
		if canonical == "" || seen[canonical] {
			continue
		}
		seen[canonical] = true
		cleaned = append(cleaned, canonical)
	}
	if len(cleaned) == 0 {
		writeError(writer, http.StatusBadRequest, "没有可查询的提单号")
		return
	}
	if len(cleaned) > 1000 {
		writeError(writer, http.StatusBadRequest, "单次最多查询 1000 条，请分批处理")
		return
	}

	job := s.Jobs.Start(cleaned)
	writeJSON(writer, http.StatusOK, map[string]any{"job_id": job.ID, "total": job.Total})
}

func (s *Server) handleBatchStatus(writer http.ResponseWriter, request *http.Request) {
	jobID := request.PathValue("job_id")
	job := s.Jobs.Get(jobID)
	if job == nil {
		writeError(writer, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJSON(writer, http.StatusOK, job.Snapshot())
}

func (s *Server) handleImport(writer http.ResponseWriter, request *http.Request) {
	if err := request.ParseMultipartForm(32 << 20); err != nil {
		writeError(writer, http.StatusBadRequest, "请使用 multipart/form-data 上传文件")
		return
	}
	file, header, err := request.FormFile("file")
	if err != nil {
		writeError(writer, http.StatusBadRequest, "未找到上传文件（字段名应为 file）")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, 20<<20+1))
	if err != nil {
		writeError(writer, http.StatusBadRequest, "读取上传文件失败")
		return
	}
	if len(data) == 0 {
		writeError(writer, http.StatusBadRequest, "文件为空")
		return
	}
	if len(data) > 20<<20 {
		writeError(writer, http.StatusBadRequest, "文件过大（上限 20MB）")
		return
	}

	result, err := excel.ParseImport(header.Filename, data)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"awbs":       result.AWBs,
		"count":      len(result.AWBs),
		"total_rows": result.TotalRows,
		"column":     result.DetectedColumn,
		"skipped":    result.Skipped,
	})
}

func (s *Server) handleHistory(writer http.ResponseWriter, request *http.Request) {
	limit := 100
	if raw := request.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	historyLimit := s.Settings.HistoryLimit
	if historyLimit <= 0 {
		historyLimit = 200
	}
	if limit < 1 {
		limit = 1
	}
	if limit > historyLimit {
		limit = historyLimit
	}

	var awbNumber *string
	if raw := strings.TrimSpace(request.URL.Query().Get("awb")); raw != "" {
		canonical := awb.Canonicalize(raw)
		awbNumber = &canonical
	}

	items, err := s.History.List(limit, derefString(awbNumber))
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleExport(writer http.ResponseWriter, request *http.Request) {
	payload, err := decodeBody(request, 32<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	rows := toMapSlice(payload["results"])
	if len(rows) == 0 {
		writeError(writer, http.StatusBadRequest, "没有可导出的数据")
		return
	}
	if len(rows) > 10000 {
		writeError(writer, http.StatusBadRequest, "单次最多导出 10000 条")
		return
	}
	title, _ := payload["title"].(string)
	if strings.TrimSpace(title) == "" {
		title = "航司落地时间查询结果"
	}

	data, err := excel.BuildWorkbook(rows, title)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	filename := "arrival-times-" + time.Now().Format("20060102-150405") + ".xlsx"
	writer.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	writer.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(data); err != nil {
		log.Printf("写出导出文件失败：%v", err)
	}
}

func (s *Server) handleDemoTrack(writer http.ResponseWriter, request *http.Request) {
	code := request.PathValue("code")
	awbNumber := request.PathValue("awb")
	name := "演示航空"
	if registry := s.Registry(); registry != nil {
		if rule := registry.Get(code); rule != nil && rule.Adapter == "demo" {
			name = rule.Name
		}
	}
	status, pageHTML := demo.RenderPage(code, awbNumber, name)
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.WriteHeader(status)
	if _, err := io.WriteString(writer, pageHTML); err != nil {
		log.Printf("写出演示页面失败：%v", err)
	}
}

func (s *Server) registryDetail() string {
	if message := s.RegistryError(); message != nil {
		return *message
	}
	return "航司规则未加载，请检查 config/airlines.json"
}

// ---------------- 辅助函数 ----------------

func writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		log.Printf("写出响应失败：%v", err)
	}
}

func writeError(writer http.ResponseWriter, status int, detail string) {
	writeJSON(writer, status, map[string]any{"detail": detail})
}

func decodeBody(request *http.Request, limit int64) (map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(request.Body, limit))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, fmt.Errorf("请求体为空")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func toStringSlice(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if text, isText := item.(string); isText {
			result = append(result, text)
			continue
		}
		result = append(result, fmt.Sprint(item))
	}
	return result
}

func toMapSlice(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, isObject := item.(map[string]any); isObject {
			result = append(result, object)
		}
	}
	return result
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// 编译期确认结果类型可用于 JSON 输出。
var _ = model.Result{}
