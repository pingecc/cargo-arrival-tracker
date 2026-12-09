// Package workbench 提供提单跟踪工作台：跟踪表、定时轮询、企微通知与截图编排。
package workbench

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNotFound 跟踪记录不存在。
var ErrNotFound = errors.New("提单不存在")

// 最近一次查询失败的两种性质，存在 workbench_shipments.last_error_kind。
const (
	// FailureKindError 查询本身失败：超时、风控、验证码、页面改版等，需要人工处理。
	FailureKindError = "error"
	// FailureKindNoData 航司系统里没有这票的数据：通常还没收运/录入，或单号有误。
	// 这是正常业务状态，不是系统故障，列表里显示「暂无数据」而不是「异常」。
	FailureKindNoData = "no_data"
)

// NormalizeFailureKind 把外部传入的失败性质收敛到两个枚举值（未知一律按 error）。
func NormalizeFailureKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), FailureKindNoData) {
		return FailureKindNoData
	}
	return FailureKindError
}

// ValidationError 调用方参数错误（HTTP 400）。
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// Invalid 构造参数错误。
func Invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// IsValidation 判断是否参数错误。
func IsValidation(err error) bool {
	var target *ValidationError
	return errors.As(err, &target)
}

// Shipment 一条跟踪提单。
type Shipment struct {
	AWB                 string         `json:"awb"`
	Note                *string        `json:"note"`
	Source              string         `json:"source"`
	Enabled             bool           `json:"enabled"`
	PollIntervalMinutes int            `json:"poll_interval_minutes"`
	CreatedAt           string         `json:"created_at"`
	UpdatedAt           string         `json:"updated_at"`
	LastCheckedAt       *string        `json:"last_checked_at"`
	LastSuccessAt       *string        `json:"last_success_at"`
	NextCheckAt         *string        `json:"next_check_at"`
	LastError           *string        `json:"last_error"`
	// LastErrorKind 最近一次失败的性质：error（查询失败）/ no_data（航司暂无数据）。
	// 没有失败记录时为 null。
	LastErrorKind       *string        `json:"last_error_kind"`
	FailureCount        int            `json:"failure_count"`
	AirlineCode         *string        `json:"airline_code"`
	AirlineName         *string        `json:"airline_name"`
	Status              *string        `json:"status"`
	ArrivalTime         *string        `json:"arrival_time"`
	ArrivalKind         *string        `json:"arrival_kind"`
	Pieces              *int           `json:"pieces"`
	BatchCount          int            `json:"batch_count"`
	IsSplit             bool           `json:"is_split"`
	Landed              bool           `json:"landed"`
	SourceURL           *string        `json:"source_url"`
	LastNotifiedAt      *string        `json:"last_notified_at"`
	StoppedAt           *string        `json:"stopped_at,omitempty"`
	StopReason          *string        `json:"stop_reason,omitempty"`
	Checking            bool           `json:"checking"`
	Batches             []Batch        `json:"batches"`
	Screenshots         []Screenshot   `json:"screenshots,omitempty"`
	Notifications       []Notification `json:"notifications,omitempty"`
}

// Batch 一趟航班/一个分批的落地信息。
type Batch struct {
	Position      int              `json:"position"`
	BatchLabel    *string          `json:"batch_label"`
	FlightNo      *string          `json:"flight_no"`
	Origin        *string          `json:"origin"`
	Destination   *string          `json:"destination"`
	Pieces        *int             `json:"pieces"`
	DepartureTime *string          `json:"departure_time"`
	ArrivalTime   *string          `json:"arrival_time"`
	ArrivalKind   *string          `json:"arrival_kind"`
	Status        *string          `json:"status"`
	SourceURL     *string          `json:"source_url"`
	FetchedAt     string           `json:"fetched_at"`
	OK            bool             `json:"ok"`
	Error         *string          `json:"error"`
	RawExcerpt    *string          `json:"raw_excerpt"`
	Milestones    []map[string]any `json:"milestones,omitempty"`
}

// Screenshot 航司页面截图元数据。
type Screenshot struct {
	ID          string  `json:"id"`
	AWB         string  `json:"awb"`
	Path        string  `json:"-"`
	ContentType string  `json:"content_type"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	Bytes       int     `json:"bytes"`
	CreatedAt   string  `json:"created_at"`
	Error       *string `json:"error,omitempty"`
}

// Notification 一条通知投递记录。
type Notification struct {
	ID              int64   `json:"id"`
	AWB             string  `json:"awb"`
	Event           string  `json:"event"`
	WebhookID       *string `json:"webhook_id"`
	WebhookName     *string `json:"webhook_name"`
	Fingerprint     *string `json:"fingerprint"`
	Status          string  `json:"status"`
	Attempts        int     `json:"attempts"`
	Error           *string `json:"error"`
	ScreenshotError *string `json:"screenshot_error,omitempty"`
	Message         *string `json:"message"`
	ScreenshotID    *string `json:"screenshot_id"`
	CreatedAt       string  `json:"created_at"`
	SentAt          *string `json:"sent_at"`
}

// Webhook 企微群机器人配置。
type Webhook struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Enabled    bool     `json:"enabled"`
	Events     []string `json:"events"`
	CreatedAt  string   `json:"created_at"`
	UpdatedAt  string   `json:"updated_at"`
	LastSentAt *string  `json:"last_sent_at"`
	LastError  *string  `json:"last_error"`
}

// HasEvent 判断 webhook 是否订阅某事件。
func (w *Webhook) HasEvent(event string) bool {
	for _, item := range w.Events {
		if strings.EqualFold(strings.TrimSpace(item), event) {
			return true
		}
	}
	return false
}

// Counts 工作台统计。
type Counts struct {
	Total       int `json:"total"`
	Active      int `json:"active"`
	Landed      int `json:"landed"`
	Split       int `json:"split"`
	Error       int `json:"error"`
	// NoData 航司端暂无数据（不是查询失败）的提单数，单独统计避免混进「异常」。
	NoData      int `json:"no_data"`
	Paused      int `json:"paused"`
	TodayLanded int `json:"today_landed"`
}

// ListFilter 列表查询条件。
type ListFilter struct {
	Query    string
	Status   string
	Sort     string
	Page     int
	PageSize int
}

// ListResult 列表响应。
type ListResult struct {
	Items    []Shipment `json:"items"`
	Total    int        `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
	Counts   Counts     `json:"counts"`
}

// InvalidAWB 新增时被拒绝的提单号。
type InvalidAWB struct {
	Raw    string `json:"raw"`
	Reason string `json:"reason"`
}

// AddResult 批量新增结果。
type AddResult struct {
	Added    []string     `json:"added"`
	Existing []string     `json:"existing"`
	Invalid  []InvalidAWB `json:"invalid"`
	Queued   int          `json:"queued"`
}

// DeleteResult 批量清除跟踪的结果。
type DeleteResult struct {
	Deleted []string `json:"deleted"`
	Missing []string `json:"missing"`
}

// PatchShipment 修改跟踪提单的可选字段。
type PatchShipment struct {
	Enabled             *bool
	Note                *string
	PollIntervalMinutes *int
}

// TrackingStatus 轮询运行状态。
type TrackingStatus struct {
	Enabled         bool    `json:"enabled"`
	IntervalMinutes int     `json:"interval_minutes"`
	ScanSeconds     int     `json:"scan_seconds"`
	BatchLimit      int     `json:"batch_limit"`
	Running         bool    `json:"running"`
	LastTickAt      *string `json:"last_tick_at"`
	Queue           int     `json:"queue"`
	InFlight        int     `json:"in_flight"`
}

// CaptureStatus 截图能力状态。
type CaptureStatus struct {
	Enabled          bool    `json:"enabled"`
	Headless         bool    `json:"headless"`
	BrowserAvailable bool    `json:"browser_available"`
	Error            *string `json:"error"`
}

// WebhookStatus webhook 统计。
type WebhookStatus struct {
	Total   int `json:"total"`
	Enabled int `json:"enabled"`
}

// Summary 工作台总览。
type Summary struct {
	Counts   Counts         `json:"counts"`
	Tracking TrackingStatus `json:"tracking"`
	Capture  CaptureStatus  `json:"capture"`
	Webhooks WebhookStatus  `json:"webhooks"`
}

// Outcome 一次成功检查造成的变更。
type Outcome struct {
	Found       bool
	Enabled     bool
	OKCount     int
	FailCount   int
	IsSplit     bool
	Landed      bool
	Event       string
	Fingerprint string
	Queued      int
}
