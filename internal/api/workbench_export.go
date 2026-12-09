package api

import (
	"fmt"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"arrivaltracker/internal/excel"
	"arrivaltracker/internal/workbench"
)

// workbenchExportLimit 单次导出上限（与 /api/export 保持一致）。
const workbenchExportLimit = 10000

// handleWorkbenchExport 按当前搜索/筛选条件导出跟踪提单列表（不分页）。
func (s *Server) handleWorkbenchExport(writer http.ResponseWriter, request *http.Request) {
	service := s.workbenchOrError(writer)
	if service == nil {
		return
	}
	query := request.URL.Query()
	filter := workbench.ListFilter{
		Query:    query.Get("q"),
		Status:   query.Get("filter"),
		Sort:     query.Get("sort"),
		Page:     1,
		PageSize: workbenchExportLimit,
	}
	items, err := service.ExportList(filter, workbenchExportLimit)
	if err != nil {
		s.writeWorkbenchError(writer, err)
		return
	}
	if len(items) == 0 {
		writeError(writer, http.StatusBadRequest, "当前搜索条件下没有可导出的提单")
		return
	}

	meta := excel.TrackingMeta{
		Title:       trackingTitle(query.Get("q"), query.Get("filter")),
		Query:       strings.TrimSpace(query.Get("q")),
		FilterLabel: trackingFilterLabel(query.Get("filter")),
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	rows := buildTrackingRows(items, &meta)

	data, err := excel.BuildTrackingWorkbook(rows, meta)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err.Error())
		return
	}

	filename := "跟踪提单-" + time.Now().Format("20060102-150405") + ".xlsx"
	writer.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	writer.Header().Set("Content-Disposition",
		mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Export-Rows", strconv.Itoa(len(items)))
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(data); err != nil {
		log.Printf("写出跟踪导出文件失败：%v", err)
	}
}

// trackingTitle 导出表标题里带上筛选条件，方便收到文件的人一眼看出范围。
func trackingTitle(query, filter string) string {
	parts := []string{"跟踪提单列表"}
	if value := strings.TrimSpace(query); value != "" {
		parts = append(parts, "关键词："+value)
	}
	if label := trackingFilterLabel(filter); label != "" && label != "全部" {
		parts = append(parts, "筛选："+label)
	}
	return strings.Join(parts, " · ")
}

// trackingFilterLabel 把接口里的 filter 枚举转成中文标签。
func trackingFilterLabel(filter string) string {
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "active":
		return "在跟"
	case "landed":
		return "已落地"
	case "split":
		return "分批"
	case "error":
		return "异常"
	case "no_data":
		return "暂无数据"
	case "paused":
		return "已暂停"
	default:
		return "全部"
	}
}

// trackingNoData 最近一次失败是不是「航司暂无数据」（不是查询失败）。
func trackingNoData(item workbench.Shipment) bool {
	if item.LastErrorKind == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(*item.LastErrorKind), workbench.FailureKindNoData)
}

// buildTrackingRows 把工作台提单整理成导出行，同时累加导出说明里的统计。
func buildTrackingRows(items []workbench.Shipment, meta *excel.TrackingMeta) []excel.TrackingRow {
	rows := make([]excel.TrackingRow, 0, len(items))
	for index, item := range items {
		row := excel.TrackingRow{
			Seq:           index + 1,
			AWB:           item.AWB,
			Airline:       trackingAirline(item),
			FlightNo:      trackingFlights(item.Batches),
			Origin:        trackingOrigin(item.Batches),
			Destination:   trackingDestination(item.Batches),
			Status:        trackingText(item.Status),
			Batch:         trackingBatch(item),
			DepartureTime: trackingDeparture(item.Batches),
			ArrivalTime:   trackingText(item.ArrivalTime),
			ArrivalKind:   trackingText(item.ArrivalKind),
			LastCheckedAt: trackingText(item.LastCheckedAt),
			Tracking:      trackingState(item),
			Note:          trackingText(item.Note),
			CreatedAt:     item.CreatedAt,
			NextCheckAt:   trackingText(item.NextCheckAt),
			SourceURL:     trackingText(item.SourceURL),
			OK:            item.LastError == nil || strings.TrimSpace(*item.LastError) == "",
		}
		if item.Pieces != nil {
			row.Pieces = *item.Pieces
			row.PiecesSet = true
		}
		row.ActualArrival = trackingArrivalOf(item, "实际")
		row.EstimatedArrival = trackingArrivalOf(item, "预计")
		row.PlannedArrival = trackingArrivalOf(item, "计划")
		if row.OK {
			row.Result = "正常"
		} else if trackingNoData(item) {
			row.Result = "暂无数据：" + strings.TrimSpace(*item.LastError)
		} else {
			row.Result = "异常：" + strings.TrimSpace(*item.LastError)
		}
		rows = append(rows, row)

		if meta != nil {
			meta.Total++
			if item.Enabled {
				meta.Active++
			} else {
				meta.Paused++
			}
			if item.IsSplit {
				meta.Split++
			}
			if !row.OK {
				if trackingNoData(item) {
					meta.NoData++
				} else {
					meta.Error++
				}
			}
		}
	}
	return rows
}

// trackingArrivalOf 取该票在某一口径下最晚的落地时间（分批各批对比）。
// 没有批次明细时退回整票汇总字段。
func trackingArrivalOf(item workbench.Shipment, kind string) string {
	latest := ""
	for _, batch := range item.Batches {
		if !batch.OK || trackingText(batch.ArrivalKind) != kind {
			continue
		}
		if value := trackingText(batch.ArrivalTime); value > latest {
			latest = value
		}
	}
	if latest == "" && trackingText(item.ArrivalKind) == kind {
		latest = trackingText(item.ArrivalTime)
	}
	return latest
}

// trackingAirline 航司名称 + 代码，例如「国泰货运 Cathay Cargo（160）」。
func trackingAirline(item workbench.Shipment) string {
	name := trackingText(item.AirlineName)
	code := trackingText(item.AirlineCode)
	switch {
	case name != "" && code != "":
		return fmt.Sprintf("%s（%s）", name, code)
	case name != "":
		return name
	default:
		return code
	}
}

// trackingFlights 分批票的航班号，按批次顺序去重后用「、」连接。
func trackingFlights(batches []workbench.Batch) string {
	seen := map[string]bool{}
	flights := make([]string, 0, len(batches))
	for _, batch := range batches {
		flight := trackingText(batch.FlightNo)
		if flight == "" || seen[flight] {
			continue
		}
		seen[flight] = true
		flights = append(flights, flight)
	}
	if len(flights) == 0 {
		return ""
	}
	if len(flights) > 6 {
		return strings.Join(flights[:6], "、") + fmt.Sprintf(" 等 %d 个航班", len(flights))
	}
	return strings.Join(flights, "、")
}

// trackingOrigin 第一趟有航站的批次作为起飞站。
func trackingOrigin(batches []workbench.Batch) string {
	for _, batch := range batches {
		if origin := trackingText(batch.Origin); origin != "" {
			return origin
		}
	}
	return ""
}

// trackingDeparture 起飞时间：首程离港时间（与页面「起飞时间」列同口径），
// 分批票取第一批有时间的批次。
func trackingDeparture(batches []workbench.Batch) string {
	for _, batch := range batches {
		if departure := trackingText(batch.DepartureTime); departure != "" {
			return departure
		}
	}
	return ""
}

// trackingDestination 最后一趟有航站的批次作为目的站（分批取最终落地站）。
func trackingDestination(batches []workbench.Batch) string {
	for index := len(batches) - 1; index >= 0; index-- {
		if destination := trackingText(batches[index].Destination); destination != "" {
			return destination
		}
	}
	return ""
}

// trackingBatch 分批列：与页面一致（分批 N 批 / 多记录 N 行 / 整票）。
func trackingBatch(item workbench.Shipment) string {
	if item.IsSplit {
		return fmt.Sprintf("分批 %d 批", item.BatchCount)
	}
	if len(item.Batches) > 1 {
		return fmt.Sprintf("多记录 %d 行", len(item.Batches))
	}
	return "整票"
}

// trackingState 跟踪状态：在跟 / 已暂停（自动停止时补充原因）。
func trackingState(item workbench.Shipment) string {
	if item.Enabled {
		return "在跟"
	}
	if item.StopReason != nil && strings.TrimSpace(*item.StopReason) != "" {
		return "已暂停（自动停止）"
	}
	return "已暂停"
}

// trackingText 统一把可空字段转成导出用的文本。
func trackingText(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}
