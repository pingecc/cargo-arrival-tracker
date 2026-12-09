package workbench

// 浏览器插件回传查询结果的入口。
//
// 有些航司服务器查不到（风控 / 验证码 / 无头浏览器被识别），这些前缀在配置里
// 用 TRACKING_SKIP_PREFIXES 交给插件在用户浏览器里查；插件查完把记录和截图
// POST 回来，这里走与自动查询完全相同的入库 / 分批 / 通知链路，
// 所以工作台看到的数据口径不会因为「谁来查」而变。

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/model"
)

const (
	maxReportRecords        = 200
	maxReportScreenshotSize = 8 << 20 // 8MB
)

// ReportedRecord 插件回传的一条航班记录（字段与 model.Result 对齐）。
type ReportedRecord struct {
	FlightNo      *string          `json:"flight_no"`
	Origin        *string          `json:"origin"`
	Destination   *string          `json:"destination"`
	Pieces        *int             `json:"pieces"`
	DepartureTime *string          `json:"departure_time"`
	ArrivalTime   *string          `json:"arrival_time"`
	ArrivalKind   *string          `json:"arrival_kind"`
	Status        *string          `json:"status"`
	BatchLabel    *string          `json:"batch_label"`
	Milestones    []map[string]any `json:"milestones"`
}

// ExternalReport 一次插件查询的整体结果。
type ExternalReport struct {
	OK      bool             `json:"ok"`
	Error   string           `json:"error"`
	// FailureKind 失败性质：no_data 表示「航司页面显示没有这票」，其余按查询失败。
	FailureKind string       `json:"failure_kind"`
	Records []ReportedRecord `json:"records"`

	// SourceURL 结果来源页面（点开可核对）。
	SourceURL string `json:"source_url"`
	// Source 标记来源（browser / manual），只用于日志与排查。
	Source     string `json:"source"`
	DurationMs int    `json:"duration_ms"`

	// ScreenshotBase64 插件侧的整页截图（可选，可带 data URL 前缀）。
	ScreenshotBase64      string `json:"screenshot_base64"`
	ScreenshotContentType string `json:"screenshot_content_type"`
	ScreenshotWidth       int    `json:"screenshot_width"`
	ScreenshotHeight      int    `json:"screenshot_height"`
}

// ExternalOutcome 回传后的处理结果（面板据此提示「已落地 / 已分批 / 已入队通知」）。
type ExternalOutcome struct {
	Found        bool   `json:"found"`
	Event        string `json:"event"`
	Queued       int    `json:"queued"`
	OKCount      int    `json:"ok_count"`
	IsSplit      bool   `json:"is_split"`
	Landed       bool   `json:"landed"`
	ScreenshotID string `json:"screenshot_id,omitempty"`
}

// ReportExternal 接收浏览器插件查到的结果并入库。
func (s *Service) ReportExternal(awbNumber string, report ExternalReport) (*ExternalOutcome, error) {
	if s.closed.Load() {
		return nil, fmt.Errorf("服务已停止")
	}
	canonical := awb.Canonicalize(awbNumber)
	if !awb.IsValid(canonical) {
		return nil, Invalid("运单号不合法：%s", awbNumber)
	}
	shipment, err := s.store.GetShipment(canonical)
	if err != nil {
		return nil, err
	}
	if shipment == nil {
		return nil, ErrNotFound
	}

	now := NowText()
	outcome := &ExternalOutcome{}

	if !report.OK {
		message := strings.TrimSpace(report.Error)
		if message == "" {
			message = "浏览器插件查询失败"
		}
		if err := s.store.RecordFailure(canonical, message, NormalizeFailureKind(report.FailureKind), now); err != nil {
			return nil, err
		}
		return outcome, nil
	}

	if len(report.Records) == 0 {
		return nil, Invalid("没有可保存的查询结果")
	}
	records := report.Records
	if len(records) > maxReportRecords {
		records = records[:maxReportRecords]
	}

	rule := s.ruleFor(canonical)
	airlineCode := strings.TrimSpace(awbNumber[:3])
	airlineName := ""
	sourceURL := strings.TrimSpace(report.SourceURL)
	if rule != nil {
		airlineCode = strings.TrimSpace(rule.Code)
		airlineName = strings.TrimSpace(rule.Name)
		if sourceURL == "" {
			sourceURL = strings.TrimSpace(rule.SourceURL)
		}
	}

	results := make([]model.Result, 0, len(records))
	for _, record := range records {
		results = append(results, model.Result{
			AWB:           canonical,
			AirlineCode:   airlineCode,
			AirlineName:   airlineName,
			FlightNo:      cleanText(record.FlightNo),
			Origin:        upper(record.Origin),
			Destination:   upper(record.Destination),
			Pieces:        record.Pieces,
			DepartureTime: cleanText(record.DepartureTime),
			ArrivalTime:   cleanText(record.ArrivalTime),
			ArrivalKind:   normalizeArrivalKind(record.ArrivalKind),
			Status:        cleanText(record.Status),
			BatchLabel:    cleanText(record.BatchLabel),
			SourceURL:     model.Str(sourceURL),
			FetchedAt:     now,
			OK:            true,
			DurationMs:    model.Int(report.DurationMs),
			Milestones:    record.Milestones,
		})
	}

	screenshot, screenshotErr := s.saveExternalScreenshot(canonical, report)
	if screenshotErr != nil {
		// 截图失败不阻塞结果入库
		_ = screenshotErr
	}

	outcomeData, err := s.store.ApplySuccess(canonical, results, now)
	if err != nil {
		return nil, err
	}
	outcome.Found = outcomeData.Found
	outcome.Event = outcomeData.Event
	outcome.Queued = outcomeData.Queued
	outcome.OKCount = outcomeData.OKCount
	outcome.IsSplit = outcomeData.IsSplit
	outcome.Landed = outcomeData.Landed
	if screenshot != nil {
		outcome.ScreenshotID = screenshot.ID
		if outcome.Queued > 0 {
			// 有截图就用插件的截图发群，避免服务器再抓一次又抓不到
			s.store.AttachScreenshotToPending(canonical, screenshot.ID)
		}
	}

	if outcome.Landed {
		s.autoStopIfComplete(canonical, now)
	}
	return outcome, nil
}

func (s *Service) saveExternalScreenshot(awbNumber string, report ExternalReport) (*Screenshot, error) {
	raw := strings.TrimSpace(report.ScreenshotBase64)
	if raw == "" {
		return nil, nil
	}
	if comma := strings.Index(raw, ","); comma >= 0 && strings.Contains(raw[:comma], "base64") {
		raw = raw[comma+1:]
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("截图不是合法的 base64：%w", err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	if len(data) > maxReportScreenshotSize {
		return nil, fmt.Errorf("截图超过 %d MB", maxReportScreenshotSize>>20)
	}

	contentType := strings.TrimSpace(report.ScreenshotContentType)
	if contentType == "" {
		contentType = "image/jpeg"
	}
	extension := ".jpg"
	if strings.Contains(contentType, "png") {
		extension = ".png"
	}

	directory := strings.TrimSpace(s.settings.CaptureDir)
	if directory == "" {
		directory = filepath.Join(s.settings.BaseDir, "data", "screenshots")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return nil, fmt.Errorf("创建截图目录失败：%w", err)
	}
	name := fmt.Sprintf("%s-%s-%s%s", time.Now().Format("20060102-150405"),
		strings.ReplaceAll(awbNumber, "/", "_"), newID(), extension)
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return nil, fmt.Errorf("写入截图失败：%w", err)
	}

	item := Screenshot{
		ID:          newID(),
		AWB:         awbNumber,
		Path:        path,
		ContentType: contentType,
		Width:       report.ScreenshotWidth,
		Height:      report.ScreenshotHeight,
		Bytes:       len(data),
		CreatedAt:   NowText(),
	}
	if err := s.store.InsertScreenshot(item); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	s.trimScreenshots(awbNumber)
	return &item, nil
}

func cleanText(value *string) *string {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(*value)
	if text == "" {
		return nil
	}
	return &text
}

func upper(value *string) *string {
	text := cleanText(value)
	if text == nil {
		return nil
	}
	result := strings.ToUpper(*text)
	return &result
}

// normalizeArrivalKind 只接受 实际 / 预计 / 计划，其它值一律视为未知。
func normalizeArrivalKind(value *string) *string {
	text := cleanText(value)
	if text == nil {
		return nil
	}
	switch *text {
	case "实际", "预计", "计划":
		return text
	}
	return nil
}