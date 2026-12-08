package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/workbench"
)

func (s *Server) registerWorkbenchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/workbench/summary", s.handleWorkbenchSummary)
	mux.HandleFunc("GET /api/workbench/shipments", s.handleWorkbenchList)
	mux.HandleFunc("POST /api/workbench/shipments", s.handleWorkbenchAdd)
	// 放在 /shipments/{awb} 之前更好读；ServeMux 里字面量段本来就比通配段更具体。
	mux.HandleFunc("GET /api/workbench/shipments/export", s.handleWorkbenchExport)
	mux.HandleFunc("POST /api/workbench/shipments/delete", s.handleWorkbenchDeleteMany)
	mux.HandleFunc("GET /api/workbench/shipments/{awb}", s.handleWorkbenchGet)
	mux.HandleFunc("PATCH /api/workbench/shipments/{awb}", s.handleWorkbenchPatch)
	mux.HandleFunc("DELETE /api/workbench/shipments/{awb}", s.handleWorkbenchDelete)
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/refresh", s.handleWorkbenchRefreshOne)
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/manual-check", s.handleWorkbenchManualCheck)
	// 浏览器插件把「后端查不到的航司」的结果回传进来，走同一套入库/通知链路。
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/report", s.handleWorkbenchReport)
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/screenshot", s.handleWorkbenchScreenshot)
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/preview", s.handleWorkbenchPreview)
	mux.HandleFunc("POST /api/workbench/shipments/{awb}/notify", s.handleWorkbenchNotify)
	mux.HandleFunc("POST /api/workbench/refresh", s.handleWorkbenchRefresh)
	mux.HandleFunc("GET /api/workbench/webhooks", s.handleWorkbenchWebhooks)
	mux.HandleFunc("POST /api/workbench/webhooks", s.handleWorkbenchWebhookCreate)
	mux.HandleFunc("PATCH /api/workbench/webhooks/{id}", s.handleWorkbenchWebhookUpdate)
	mux.HandleFunc("DELETE /api/workbench/webhooks/{id}", s.handleWorkbenchWebhookDelete)
	mux.HandleFunc("POST /api/workbench/webhooks/{id}/test", s.handleWorkbenchWebhookTest)
	mux.HandleFunc("GET /api/workbench/notifications", s.handleWorkbenchNotifications)
	mux.HandleFunc("GET /api/workbench/screenshots/{id}", s.handleWorkbenchScreenshotFile)
	mux.HandleFunc("GET /api/workbench/plugin-settings", s.handlePluginSettings)
	mux.HandleFunc("PUT /api/workbench/plugin-settings", s.handlePluginSettingsSave)
	// 轮询/通知策略：设置页可改，保存后立即生效（不需要重启）。
	mux.HandleFunc("GET /api/workbench/tracking-settings", s.handleTrackingSettings)
	mux.HandleFunc("PUT /api/workbench/tracking-settings", s.handleTrackingSettingsSave)
	mux.HandleFunc("POST /api/workbench/tracking-settings/reset", s.handleTrackingSettingsReset)
	// 按当前默认间隔重排全部提单（历史数据收口用）。
	mux.HandleFunc("POST /api/workbench/tracking-settings/apply-interval", s.handleTrackingIntervalApply)
	// 截图能力与兜底规则（设置页展示用，只读）。
	mux.HandleFunc("GET /api/workbench/capture-settings", s.handleCaptureSettings)
}

func (s *Server) workbenchAuth(next http.Handler) http.Handler {
	token := strings.TrimSpace(s.Settings.WorkbenchToken)
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		got := strings.TrimSpace(request.Header.Get("Authorization"))
		if len(got) >= 7 && strings.EqualFold(got[:7], "Bearer ") {
			got = strings.TrimSpace(got[7:])
		}
		if len(got) != len(token) || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="workbench"`)
			writeError(writer, http.StatusUnauthorized, "未授权：请检查工作台令牌")
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func (s *Server) workbenchOrError(writer http.ResponseWriter) *workbench.Service {
	if s.Workbench == nil {
		writeError(writer, http.StatusServiceUnavailable, "工作台未启用")
		return nil
	}
	return s.Workbench
}

func (s *Server) handleWorkbenchSummary(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	summary, err := service.Summary()
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, summary)
}

func (s *Server) handleWorkbenchList(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	query := request.URL.Query()
	limit := parsePositiveInt(query.Get("page_size"), 50)
	if limit > 200 {
		limit = 200
	}
	filter := workbench.ListFilter{
		Query:    query.Get("q"),
		Status:   query.Get("filter"),
		Sort:     query.Get("sort"),
		Page:     parsePositiveInt(query.Get("page"), 1),
		PageSize: limit,
	}
	result, err := service.List(filter)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) handleWorkbenchAdd(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	raws := toStringSlice(payload["awbs"])
	if single, ok := payload["awb"].(string); ok && strings.TrimSpace(single) != "" {
		raws = append(raws, single)
	}
	if len(raws) == 0 {
		writeError(writer, http.StatusBadRequest, "请提供 awbs 或 awb")
		return
	}
	note, _ := payload["note"].(string)
	source, _ := payload["source"].(string)
	interval := 0
	if value, ok := numberValue(payload["poll_interval_minutes"]); ok {
		interval = int(value)
	}
	result, err := service.Add(raws, note, source, interval)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) handleWorkbenchGet(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	shipment, err := service.Get(canonical)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, shipment)
}

func (s *Server) handleWorkbenchPatch(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	patch := workbench.PatchShipment{}
	if raw, exists := payload["enabled"]; exists {
		value := truthy(raw)
		patch.Enabled = &value
	}
	if raw, exists := payload["note"]; exists {
		value := strings.TrimSpace(asString(raw))
		patch.Note = &value
	}
	if raw, exists := payload["poll_interval_minutes"]; exists {
		if value, ok := numberValue(raw); ok {
			converted := int(value)
			patch.PollIntervalMinutes = &converted
		}
	}
	if patch.Enabled == nil && patch.Note == nil && patch.PollIntervalMinutes == nil {
		writeError(writer, http.StatusBadRequest, "没有可修改的字段")
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	updated, err := service.Update(canonical, patch)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, updated)
}

func (s *Server) handleWorkbenchDelete(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	if err := service.Delete(canonical); err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"ok": true})
}

// handleWorkbenchDeleteMany 批量清除跟踪：前端勾选多条后调用。
// 与单条删除一致，截图文件一并删除，历史通知记录保留。
func (s *Server) handleWorkbenchDeleteMany(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	raws := toStringSlice(payload["awbs"])
	if len(raws) == 0 {
		writeError(writer, http.StatusBadRequest, "请提供要清除的 awbs")
		return
	}
	result, err := service.DeleteMany(raws)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) handleWorkbenchRefreshOne(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	queued, skipped, reasons := service.RefreshWithReasons([]string{canonical})
	// reasons 让界面能直接回答「为什么点了刷新没反应」。
	writeJSON(writer, http.StatusAccepted, map[string]any{
		"queued":  queued,
		"skipped": skipped,
		"reasons": reasons,
	})
}

// handleWorkbenchManualCheck 人工辅助查询（风控回退通道）：弹出正常浏览器窗口，
// 等人工点击航司页面的查询按钮，程序旁听截获网关返回并按自动查询同链路入库。
// 当前仅加拿大航空（014）支持。请求体可选 {"window_seconds": 300}。
// 请求会阻塞到截获完成或超时，调用方需要设置足够长的客户端超时。
func (s *Server) handleWorkbenchManualCheck(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	if canonical == "" {
		writeError(writer, http.StatusBadRequest, "提单号为空")
		return
	}
	windowSeconds := 300
	var body struct {
		WindowSeconds int `json:"window_seconds"`
	}
	if request.Body != nil {
		_ = json.NewDecoder(io.LimitReader(request.Body, 4096)).Decode(&body)
	}
	if body.WindowSeconds > 0 {
		windowSeconds = body.WindowSeconds
	}
	if windowSeconds > 1800 {
		windowSeconds = 1800
	}
	if err := service.ManualCheck(canonical, windowSeconds); err != nil {
		writeError(writer, http.StatusBadGateway, err.Error())
		return
	}
	shipment, err := service.Get(canonical)
	if err != nil {
		writeJSON(writer, http.StatusAccepted, map[string]any{"status": "ok"})
		return
	}
	writeJSON(writer, http.StatusOK, shipment)
}

// handleWorkbenchReport 接收浏览器插件回传的查询结果。
//
// 请求体：{"ok":true,"records":[{...}],"source_url":"…","screenshot_base64":"…"}
// 失败时：{"ok":false,"error":"失败原因"}（同样入库，面板能看到最近错误）。
func (s *Server) handleWorkbenchReport(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	if canonical == "" {
		writeError(writer, http.StatusBadRequest, "提单号为空")
		return
	}
	var report workbench.ExternalReport
	decoder := json.NewDecoder(io.LimitReader(request.Body, 12<<20))
	if err := decoder.Decode(&report); err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	outcome, err := service.ReportExternal(canonical, report)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	shipment, getErr := service.Get(canonical)
	if getErr != nil {
		writeJSON(writer, http.StatusOK, map[string]any{"outcome": outcome})
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"outcome": outcome, "shipment": shipment})
}

func (s *Server) handleWorkbenchRefresh(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeOptionalBody(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	raws := toStringSlice(payload["awbs"])
	if len(raws) == 0 {
		queued, err := service.RefreshAll()
		if err != nil {
			s.writeWorkbenchError(writer, err)
			return
		}
		writeJSON(writer, http.StatusAccepted, map[string]any{"queued": queued, "skipped": []string{}})
		return
	}
	queued, skipped := service.Refresh(raws)
	writeJSON(writer, http.StatusAccepted, map[string]any{"queued": queued, "skipped": skipped})
}

func (s *Server) handleWorkbenchScreenshot(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	canonical := awb.Canonicalize(request.PathValue("awb"))
	screenshot, err := service.Screenshot(request.Context(), canonical)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, screenshot)
}

func (s *Server) handleWorkbenchPreview(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, _ := decodeOptionalBody(request)
	event, _ := payload["event"].(string)
	canonical := awb.Canonicalize(request.PathValue("awb"))
	message, err := service.Preview(canonical, event)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	if event == "" {
		event = "split"
	}
	writeJSON(writer, http.StatusOK, map[string]any{"event": event, "message": message})
}

func (s *Server) handleWorkbenchNotify(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, _ := decodeOptionalBody(request)
	event, _ := payload["event"].(string)
	canonical := awb.Canonicalize(request.PathValue("awb"))
	result, err := service.NotifyNow(canonical, event)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) handleWorkbenchWebhooks(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	items, err := service.Webhooks()
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleWorkbenchWebhookCreate(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	name, _ := payload["name"].(string)
	rawURL, _ := payload["url"].(string)
	enabled := true
	if raw, exists := payload["enabled"]; exists {
		enabled = truthy(raw)
	}
	events := toStringSlice(payload["events"])
	item, err := service.CreateWebhook(name, rawURL, enabled, events)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, item)
}

func (s *Server) handleWorkbenchWebhookUpdate(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	patch := workbench.PatchWebhook{}
	if raw, exists := payload["name"]; exists {
		value := asString(raw)
		patch.Name = &value
	}
	if raw, exists := payload["url"]; exists {
		value := asString(raw)
		patch.URL = &value
	}
	if raw, exists := payload["enabled"]; exists {
		value := truthy(raw)
		patch.Enabled = &value
	}
	if raw, exists := payload["events"]; exists {
		items := toStringSlice(raw)
		patch.Events = &items
	}
	if patch.Name == nil && patch.URL == nil && patch.Enabled == nil && patch.Events == nil {
		writeError(writer, http.StatusBadRequest, "没有可修改的字段")
		return
	}
	updated, err := service.UpdateWebhook(request.PathValue("id"), patch)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, updated)
}

func (s *Server) handleWorkbenchWebhookDelete(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	if err := service.DeleteWebhook(request.PathValue("id")); err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWorkbenchWebhookTest(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	if err := service.TestWebhook(request.Context(), request.PathValue("id")); err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWorkbenchNotifications(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	query := request.URL.Query()
	limit := parsePositiveInt(query.Get("limit"), 100)
	items, err := service.Notifications(limit, awb.Canonicalize(query.Get("awb")), query.Get("status"))
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleWorkbenchScreenshotFile(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	data, contentType, err := service.ScreenshotBytes(request.PathValue("id"))
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	if contentType == "" {
		contentType = "image/jpeg"
	}
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("Content-Disposition", `inline; filename="screenshot.jpg"`)
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(data); err != nil {
		log.Printf("写出截图失败：%v", err)
	}
}

// handlePluginSettings 读取插件配置 + 后端认定「由插件接管」的前缀。
func (s *Server) handlePluginSettings(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	settings, err := service.PluginSettings()
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, settings)
}

// handlePluginSettingsSave 合并保存插件配置（只接受白名单键）。
func (s *Server) handlePluginSettingsSave(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	payload, err := decodeBody(request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	settings, err := service.SavePluginSettings(payload)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, settings)
}

// handleTrackingSettings 读取轮询/通知策略：当前值 + 环境变量默认值 + 合法区间。
func (s *Server) handleTrackingSettings(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	writeJSON(writer, http.StatusOK, service.PolicyView())
}

// handleTrackingSettingsSave 保存整套策略；校验失败返回 400，成功后立即生效。
func (s *Server) handleTrackingSettingsSave(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	policy, err := decodeJSONBodyInto[workbench.RuntimePolicy](request, 1<<20)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	view, err := service.SavePolicy(policy)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, view)
}

// handleTrackingSettingsReset 恢复为环境变量里的默认值。
func (s *Server) handleTrackingSettingsReset(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	view, err := service.ResetPolicy()
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, view)
}

// handleTrackingIntervalApply 按当前默认间隔重排全部提单。
func (s *Server) handleTrackingIntervalApply(writer http.ResponseWriter, _ *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	changed, err := service.ApplyIntervalToAll()
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"changed": changed, "view": service.PolicyView()})
}

// handleCaptureSettings 返回截图能力、兜底顺序与判定规则（只读，给设置页展示）。
func (s *Server) handleCaptureSettings(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, capture.Describe(s.Settings))
}

// decodeJSONBodyInto 把请求体解码进指定结构（限长），空体视为错误。
func decodeJSONBodyInto[T any](request *http.Request, limit int64) (T, error) {
	var value T
	body, err := io.ReadAll(io.LimitReader(request.Body, limit))
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return value, err
	}
	return value, nil
}

func (s *Server) writeWorkbenchError(writer http.ResponseWriter, err error) {
	if err == nil {
		writeError(writer, http.StatusInternalServerError, "未知错误")
		return
	}
	switch {
	case errors.Is(err, workbench.ErrNotFound):
		writeError(writer, http.StatusNotFound, err.Error())
	case workbench.IsValidation(err):
		writeError(writer, http.StatusBadRequest, err.Error())
	case errors.Is(err, context.Canceled):
		writeError(writer, http.StatusRequestTimeout, "请求已取消")
	default:
		log.Printf("工作台接口错误：%v", err)
		writeError(writer, http.StatusInternalServerError, err.Error())
	}
}

func decodeOptionalBody(request *http.Request) (map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(request.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return map[string]any{}, nil
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func parsePositiveInt(raw string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || parsed < 1 {
		return fallback
	}
	return parsed
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	}
	return 0, false
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "1", "true", "yes", "on":
			return true
		}
	case float64:
		return typed != 0
	}
	return false
}

func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
