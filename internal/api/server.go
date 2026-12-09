// Package api 提供 HTTP 接口（无前端页面），对应 Python 版 app/main.py 的路由层。
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"path"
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

// handleExport 把实时查询页当前的「每票一行」结果导出成 Excel。
//
// 工作台列表走 /api/workbench/shipments/export（后端按条件查库）；
// 这里只渲染请求里带来的行、不重新查航司，所以导出内容与页面一致。
// 版式与工作台导出**完全相同**（同一个 excel.BuildTrackingWorkbook：同样的 sheet、
// 同样的列），所以两份文件可以直接拼在一起看。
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
	if len(rows) > workbenchExportLimit {
		writeError(writer, http.StatusBadRequest, "单次最多导出 10000 条")
		return
	}

	meta := excel.TrackingMeta{
		Title:       strings.TrimSpace(asString(payload["title"])),
		Query:       strings.TrimSpace(asString(payload["query"])),
		FilterLabel: strings.TrimSpace(asString(payload["filter_label"])),
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	if meta.Title == "" {
		meta.Title = "实时查询结果"
	}
	if meta.FilterLabel == "" {
		meta.FilterLabel = "实时查询"
	}
	tracking := s.buildExportTrackingRows(rows, &meta)

	data, err := excel.BuildTrackingWorkbook(tracking, meta)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	writer.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	writer.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": exportFileName(payload["filename"], time.Now()),
	}))
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Export-Rows", strconv.Itoa(len(tracking)))
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(data); err != nil {
		log.Printf("写出导出文件失败：%v", err)
	}
}

// buildExportTrackingRows 把实时查询页的一票映射成跟踪列表导出行。
//
// 字段名与前端 groupQueryRows 的输出一一对应；已经在跟踪表里的提单，
// 顺手补上「跟踪状态 / 备注 / 加入时间 / 下次查询」，拼进工作台导出里也说得通。
func (s *Server) buildExportTrackingRows(rows []map[string]any, meta *excel.TrackingMeta) []excel.TrackingRow {
	tracked, lookupOK := s.trackedByAWB()
	out := make([]excel.TrackingRow, 0, len(rows))
	for index, raw := range rows {
		awbNumber := strings.ToUpper(exportText(raw, "awb"))
		isSplit := truthy(raw["is_split"])
		batchCount := exportInt(raw["batch_count"])
		row := excel.TrackingRow{
			Seq:              index + 1,
			AWB:              awbNumber,
			Airline:          exportAirline(exportText(raw, "airline_name"), exportText(raw, "airline_code")),
			FlightNo:         exportText(raw, "flight_no"),
			Origin:           exportText(raw, "origin"),
			Destination:      exportText(raw, "destination"),
			Status:           exportText(raw, "status"),
			Batch:            exportBatchText(isSplit, batchCount),
			DepartureTime:    exportText(raw, "departure_time"),
			ArrivalTime:      exportText(raw, "arrival_time"),
			ArrivalKind:      exportText(raw, "arrival_kind"),
			ActualArrival:    exportText(raw, "actual_arrival"),
			EstimatedArrival: exportText(raw, "estimated_arrival"),
			PlannedArrival:   exportText(raw, "planned_arrival"),
			LastCheckedAt:    exportText(raw, "last_checked_at"),
			SourceURL:        exportText(raw, "source_url"),
			Note:             exportText(raw, "note"),
			OK:               true,
		}
		// 读不到跟踪表时留空，别把在跟的票说成「未加入跟踪」。
		if lookupOK {
			row.Tracking = "未加入跟踪"
		}
		// 前端显式带 ok:false 时才是失败；缺字段视为成功（与首页结果一致）。
		if _, exists := raw["ok"]; exists {
			row.OK = truthy(raw["ok"])
		}
		if pieces, ok := exportPieces(raw["pieces"]); ok {
			row.Pieces = pieces
			row.PiecesSet = true
		}
		noDataRow := false
		if row.OK {
			row.Result = "正常"
		} else {
			detail := exportText(raw, "error")
			if detail == "" {
				detail = "查询失败"
			}
			// 前端汇总行会带 last_error_kind：no_data = 航司端暂无此票数据，不是故障。
			if strings.EqualFold(exportText(raw, "last_error_kind"), workbench.FailureKindNoData) {
				row.Result = "暂无数据：" + detail
				noDataRow = true
			} else {
				row.Result = "异常：" + detail
			}
		}
		if item, found := tracked[awbNumber]; found {
			row.Tracking = trackingState(*item)
			if note := trackingText(item.Note); note != "" {
				row.Note = note
			}
			row.CreatedAt = item.CreatedAt
			row.NextCheckAt = trackingText(item.NextCheckAt)
		}

		out = append(out, row)
		if meta != nil {
			meta.Total++
			item, found := tracked[awbNumber]
			switch {
			case found && item.Enabled:
				meta.Active++
			case found:
				meta.Paused++
			case lookupOK:
				meta.Untracked++
			}
			if isSplit {
				meta.Split++
			}
			if !row.OK {
				if noDataRow {
					meta.NoData++
				} else {
					meta.Error++
				}
			}
		}
	}
	return out
}

// trackedByAWB 读出跟踪表里的提单（一次查询），导出时用来补跟踪状态与备注。
// 第二个返回值是「是否真的读到了」：读不到时导出留空，不假装未加入跟踪。
func (s *Server) trackedByAWB() (map[string]*workbench.Shipment, bool) {
	result := map[string]*workbench.Shipment{}
	if s.Workbench == nil {
		return result, false
	}
	items, err := s.Workbench.ExportList(
		workbench.ListFilter{Page: 1, PageSize: workbenchExportLimit}, workbenchExportLimit)
	if err != nil {
		log.Printf("导出时读取跟踪表失败：%v", err)
		return result, false
	}
	for index := range items {
		result[items[index].AWB] = &items[index]
	}
	return result, true
}

// exportText 取导出用的文本字段（缺字段、null、空白都返回空串）。
func exportText(row map[string]any, key string) string {
	value, exists := row[key]
	if !exists || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// exportInt 取导出用的整数字段（缺字段按 0）。
func exportInt(value any) int {
	number, ok := numberValue(value)
	if !ok {
		return 0
	}
	return int(number)
}

// exportPieces 取件数；没有件数时返回 false，Excel 里留空而不是写 0。
func exportPieces(value any) (int, bool) {
	if value == nil {
		return 0, false
	}
	if text, isText := value.(string); isText && strings.TrimSpace(text) == "" {
		return 0, false
	}
	number, ok := numberValue(value)
	if !ok {
		return 0, false
	}
	return int(number), true
}

// exportAirline 航司名称 + 代码，例如「国泰货运 Cathay Cargo（160）」。
func exportAirline(name, code string) string {
	switch {
	case name != "" && code != "":
		return fmt.Sprintf("%s（%s）", name, code)
	case name != "":
		return name
	default:
		return code
	}
}

// exportBatchText 分批列：与工作台跟踪列出的写法保持一致。
func exportBatchText(isSplit bool, count int) string {
	switch {
	case isSplit:
		return fmt.Sprintf("分批 %d 批", count)
	case count > 1:
		return fmt.Sprintf("多记录 %d 行", count)
	default:
		return "整票"
	}
}

// exportFileName 用前端给的下载文件名（例如「实时查询-20261204-174512.xlsx」）；
// 只保留文件名本身，去掉目录与 Windows 非法字符，过滤成空时退回默认名。
func exportFileName(raw any, now time.Time) string {
	fallback := "查询结果-" + now.Format("20060102-150405") + ".xlsx"
	text, _ := raw.(string)
	text = strings.ReplaceAll(strings.TrimSpace(text), `\`, "/")
	if base := path.Base(text); base != "." && base != "/" {
		text = base
	}
	text = strings.Map(func(char rune) rune {
		if char < 0x20 || char == 0x7f || strings.ContainsRune(`<>:"|?*`, char) {
			return -1
		}
		return char
	}, text)
	text = strings.TrimSpace(strings.Trim(text, "."))
	if text == "" {
		return fallback
	}
	if !strings.HasSuffix(strings.ToLower(text), ".xlsx") {
		text += ".xlsx"
	}
	if runes := []rune(text); len(runes) > 80 {
		text = string(runes[:76]) + ".xlsx"
	}
	return text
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
