package workbench

// 浏览器插件回传查询结果的入口。
//
// 有些航司服务器查不到（风控 / 验证码 / 无头浏览器被识别），这些前缀在配置里
// 用 TRACKING_SKIP_PREFIXES 交给插件在用户浏览器里查；插件查完把记录
// POST 回来，这里走与自动查询完全相同的入库 / 分批 / 通知链路，
// 所以工作台看到的数据口径不会因为「谁来查」而变。

import (
	"fmt"
	"strings"

	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/model"
)

const maxReportRecords = 200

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
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	// FailureKind 失败性质：no_data 表示「航司页面显示没有这票」，其余按查询失败。
	FailureKind string           `json:"failure_kind"`
	Records     []ReportedRecord `json:"records"`

	// SourceURL 结果来源页面（点开可核对）。
	SourceURL string `json:"source_url"`
	// Source 标记来源（browser / manual），只用于日志与排查。
	Source     string `json:"source"`
	DurationMs int    `json:"duration_ms"`
}

// ExternalOutcome 回传后的处理结果（面板据此提示「已落地 / 已分批 / 已入队通知」）。
type ExternalOutcome struct {
	Found   bool   `json:"found"`
	Event   string `json:"event"`
	Queued  int    `json:"queued"`
	OKCount int    `json:"ok_count"`
	IsSplit bool   `json:"is_split"`
	Landed  bool   `json:"landed"`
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

	if outcome.Landed {
		s.autoStopIfComplete(canonical, now)
	}
	return outcome, nil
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
