package excel

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// TrackingColumns 跟踪提单列表导出的列（列序、表头、列宽）。
var TrackingColumns = []Column{
	{"seq", "序号", 6},
	{"awb", "提单号", 16},
	{"airline", "航司", 24},
	{"flight_no", "航班号", 16},
	{"origin", "起飞站", 8},
	{"destination", "目的站", 8},
	{"status", "航班状态", 14},
	{"batch", "分批", 12},
	{"pieces", "件数", 8},
	{"departure_time", "起飞时间", 17},
	{"arrival_time", "最新落地", 17},
	{"arrival_kind", "落地类型", 10},
	{"actual_arrival", "实际落地", 17},
	{"estimated_arrival", "预计落地", 17},
	{"planned_arrival", "计划落地", 17},
	{"last_checked_at", "最后查询", 19},
	{"tracking", "跟踪状态", 10},
	{"result", "结果", 32},
	{"note", "备注", 20},
	{"created_at", "加入时间", 19},
	{"next_check_at", "下次查询", 19},
	{"source_url", "数据来源", 34},
}

// TrackingRow 跟踪列表导出的一行（一条提单，分批只汇总不分行）。
type TrackingRow struct {
	Seq         int
	AWB         string
	Airline     string
	FlightNo    string
	Origin      string
	Destination string
	Status      string
	Batch       string
	Pieces      int
	PiecesSet   bool
	// DepartureTime 首程离港时间（分批票取第一批），与页面「起飞时间」列同口径。
	DepartureTime string
	ArrivalTime   string
	ArrivalKind   string
	// 三种口径分开给：实际落地未出时，预计落地能直接在表里看到。
	ActualArrival    string
	EstimatedArrival string
	PlannedArrival   string
	LastCheckedAt    string
	Tracking         string
	Result           string
	OK               bool
	Note             string
	CreatedAt        string
	NextCheckAt      string
	SourceURL        string
}

// TrackingMeta 导出说明表里的筛选条件与统计。
type TrackingMeta struct {
	Title       string
	Query       string
	FilterLabel string
	GeneratedAt string
	Total       int
	Active      int
	Paused      int
	// Untracked 实时查询导出里还没加入跟踪的票数；为 0 时说明表不显示这一行。
	Untracked int
	Split     int
	// NoData 航司端暂无数据的票数（不是查询失败）；为 0 时说明表不显示这一行。
	NoData int
	Error  int
}

const (
	trackingSheet   = "跟踪提单"
	trackingSummary = "导出说明"
)

// trackingCentered 导出里居中显示的列。
var trackingCentered = map[string]bool{
	"seq": true, "flight_no": true, "origin": true, "destination": true,
	"status": true, "batch": true, "arrival_kind": true, "tracking": true,
	"last_checked_at": true, "created_at": true, "next_check_at": true,
}

// trackingArrivalKinds 三列落地时间的口径，用于着色。
var trackingArrivalKinds = map[string]string{
	"actual_arrival":    "实际",
	"estimated_arrival": "预计",
	"planned_arrival":   "计划",
}

// minuteTimePattern 匹配只到分钟的 "YYYY-MM-DD HH:MM"。
var minuteTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`)

// exportTime 把导出时间列统一成 "YYYY-MM-DD HH:MM:SS"：
// 航司页面归一化的时间只到分钟（timestr 包），这里补上 ":00" 秒位。
func exportTime(value string) string {
	text := strings.TrimSpace(value)
	if minuteTimePattern.MatchString(text) {
		return text + ":00"
	}
	return text
}

// BuildTrackingWorkbook 把跟踪提单列表导出成带样式的 Excel 字节流。
func BuildTrackingWorkbook(rows []TrackingRow, meta TrackingMeta) ([]byte, error) {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "跟踪提单列表"
	}
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()

	if err := workbook.SetSheetName("Sheet1", trackingSheet); err != nil {
		return nil, fmt.Errorf("创建导出表失败：%w", err)
	}
	tabColor := headerFill
	if err := workbook.SetSheetProps(trackingSheet, &excelize.SheetPropsOptions{TabColorRGB: &tabColor}); err != nil {
		_ = err
	}

	lastColumn, err := excelize.ColumnNumberToName(len(TrackingColumns))
	if err != nil {
		return nil, fmt.Errorf("计算导出列失败：%w", err)
	}
	if err := writeTrackingTitle(workbook, lastColumn, title); err != nil {
		return nil, err
	}
	if err := writeTrackingHeader(workbook); err != nil {
		return nil, err
	}
	if err := writeTrackingRows(workbook, rows); err != nil {
		return nil, err
	}

	if err := workbook.SetPanes(trackingSheet, &excelize.Panes{
		Freeze:      true,
		YSplit:      headerRow,
		TopLeftCell: fmt.Sprintf("A%d", headerRow+1),
		ActivePane:  "bottomLeft",
	}); err != nil {
		_ = err
	}
	filterRef := fmt.Sprintf("A%d:%s%d", headerRow, lastColumn, headerRow+len(rows))
	if err := workbook.AutoFilter(trackingSheet, filterRef, nil); err != nil {
		_ = err
	}
	if err := writeTrackingSummary(workbook, meta); err != nil {
		return nil, err
	}

	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("生成 Excel 失败：%w", err)
	}
	return buffer.Bytes(), nil
}

func writeTrackingTitle(workbook *excelize.File, lastColumn, title string) error {
	if err := workbook.MergeCell(trackingSheet, "A1", lastColumn+"1"); err != nil {
		return fmt.Errorf("合并标题单元格失败：%w", err)
	}
	if err := workbook.SetCellStr(trackingSheet, "A1", title); err != nil {
		return fmt.Errorf("写入标题失败：%w", err)
	}
	style, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 14, Bold: true, Color: titleColor},
		Alignment: &excelize.Alignment{Horizontal: "left", Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建标题样式失败：%w", err)
	}
	if err := workbook.SetCellStyle(trackingSheet, "A1", "A1", style); err != nil {
		return fmt.Errorf("设置标题样式失败：%w", err)
	}
	if err := workbook.SetRowHeight(trackingSheet, 1, 30); err != nil {
		_ = err
	}
	return nil
}

func writeTrackingHeader(workbook *excelize.File) error {
	style, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{headerFill}},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
		Border:    thinBorders(),
	})
	if err != nil {
		return fmt.Errorf("创建表头样式失败：%w", err)
	}
	for index, column := range TrackingColumns {
		cell, cellErr := excelize.CoordinatesToCellName(index+1, headerRow)
		if cellErr != nil {
			return fmt.Errorf("计算表头单元格失败：%w", cellErr)
		}
		if err := workbook.SetCellStr(trackingSheet, cell, column.Label); err != nil {
			return fmt.Errorf("写入表头失败：%w", err)
		}
		if err := workbook.SetCellStyle(trackingSheet, cell, cell, style); err != nil {
			return fmt.Errorf("设置表头样式失败：%w", err)
		}
		columnLetter, letterErr := excelize.ColumnNumberToName(index + 1)
		if letterErr != nil {
			return fmt.Errorf("计算列名失败：%w", letterErr)
		}
		if err := workbook.SetColWidth(trackingSheet, columnLetter, columnLetter, column.Width); err != nil {
			_ = err
		}
	}
	if err := workbook.SetRowHeight(trackingSheet, headerRow, 22); err != nil {
		_ = err
	}
	return nil
}

func writeTrackingRows(workbook *excelize.File, rows []TrackingRow) error {
	bodyStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建正文样式失败：%w", err)
	}
	centeredStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建居中样式失败：%w", err)
	}
	wrapStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true},
	})
	if err != nil {
		return fmt.Errorf("创建折行样式失败：%w", err)
	}
	actualArrivalStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Bold: true, Color: headerFill},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建落地时间样式失败：%w", err)
	}
	plannedArrivalStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Color: amberColor},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建落地时间样式失败：%w", err)
	}
	actualKindStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Bold: true, Color: headerFill},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建落地类型样式失败：%w", err)
	}
	plannedKindStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Color: amberColor},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建落地类型样式失败：%w", err)
	}
	linkStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Color: linkColor, Underline: "single"},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建链接样式失败：%w", err)
	}
	okResultStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{okFill}},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true},
	})
	if err != nil {
		return fmt.Errorf("创建结果样式失败：%w", err)
	}
	failedResultStyle, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Color: errorColor},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{errorFill}},
		Border:    thinBorders(),
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true},
	})
	if err != nil {
		return fmt.Errorf("创建结果样式失败：%w", err)
	}

	for offset, row := range rows {
		rowNumber := headerRow + 1 + offset
		values := trackingValues(row)
		for index, column := range TrackingColumns {
			cell, cellErr := excelize.CoordinatesToCellName(index+1, rowNumber)
			if cellErr != nil {
				return fmt.Errorf("计算单元格失败：%w", cellErr)
			}
			value := values[column.Key]
			if column.Key == "pieces" && !row.PiecesSet {
				if err := workbook.SetCellStr(trackingSheet, cell, ""); err != nil {
					return fmt.Errorf("写入单元格失败：%w", err)
				}
			} else if column.Key == "pieces" {
				if err := workbook.SetCellInt(trackingSheet, cell, int64(row.Pieces)); err != nil {
					return fmt.Errorf("写入单元格失败：%w", err)
				}
			} else if err := workbook.SetCellStr(trackingSheet, cell, value); err != nil {
				return fmt.Errorf("写入单元格失败：%w", err)
			}

			style := bodyStyle
			switch {
			case column.Key == "result" || column.Key == "note":
				style = wrapStyle
			case trackingCentered[column.Key]:
				style = centeredStyle
			}

			switch column.Key {
			case "arrival_time":
				if row.ArrivalTime != "" {
					if row.ArrivalKind == "实际" {
						style = actualArrivalStyle
					} else {
						style = plannedArrivalStyle
					}
				}
			case "actual_arrival", "estimated_arrival", "planned_arrival":
				// 三列分开着色，空值保持普通样式。
				if values[column.Key] != "" {
					if trackingArrivalKinds[column.Key] == "实际" {
						style = actualArrivalStyle
					} else {
						style = plannedArrivalStyle
					}
				}
			case "arrival_kind":
				if row.ArrivalKind != "" {
					if row.ArrivalKind == "实际" {
						style = actualKindStyle
					} else {
						style = plannedKindStyle
					}
				}
			case "source_url":
				if strings.HasPrefix(row.SourceURL, "http://") || strings.HasPrefix(row.SourceURL, "https://") {
					if err := workbook.SetCellHyperLink(trackingSheet, cell, row.SourceURL, "External"); err != nil {
						_ = err
					}
					style = linkStyle
				}
			case "result":
				if row.OK {
					style = okResultStyle
				} else {
					style = failedResultStyle
				}
			}

			if err := workbook.SetCellStyle(trackingSheet, cell, cell, style); err != nil {
				return fmt.Errorf("设置单元格样式失败：%w", err)
			}
		}
	}
	return nil
}

func trackingValues(row TrackingRow) map[string]string {
	seq := row.Seq
	if seq < 1 {
		seq = 1
	}
	return map[string]string{
		"seq":               strconv.Itoa(seq),
		"awb":               row.AWB,
		"airline":           row.Airline,
		"flight_no":         row.FlightNo,
		"origin":            row.Origin,
		"destination":       row.Destination,
		"status":            row.Status,
		"batch":             row.Batch,
		"pieces":            strconv.Itoa(row.Pieces),
		"departure_time":    exportTime(row.DepartureTime),
		"arrival_time":      exportTime(row.ArrivalTime),
		"arrival_kind":      row.ArrivalKind,
		"actual_arrival":    exportTime(row.ActualArrival),
		"estimated_arrival": exportTime(row.EstimatedArrival),
		"planned_arrival":   exportTime(row.PlannedArrival),
		"last_checked_at":   exportTime(row.LastCheckedAt),
		"tracking":          row.Tracking,
		"result":            row.Result,
		"note":              row.Note,
		"created_at":        exportTime(row.CreatedAt),
		"next_check_at":     exportTime(row.NextCheckAt),
		"source_url":        row.SourceURL,
	}
}

func writeTrackingSummary(workbook *excelize.File, meta TrackingMeta) error {
	if _, err := workbook.NewSheet(trackingSummary); err != nil {
		return fmt.Errorf("创建导出说明表失败：%w", err)
	}
	titleStyle, err := workbook.NewStyle(&excelize.Style{
		Font: &excelize.Font{Family: bodyFont, Size: 14, Bold: true, Color: titleColor},
	})
	if err != nil {
		return fmt.Errorf("创建说明标题样式失败：%w", err)
	}
	labelStyle, err := workbook.NewStyle(&excelize.Style{
		Font: &excelize.Font{Family: bodyFont, Size: 10, Bold: true},
	})
	if err != nil {
		return fmt.Errorf("创建说明标签样式失败：%w", err)
	}
	bodyStyle, err := workbook.NewStyle(&excelize.Style{
		Font: &excelize.Font{Family: bodyFont, Size: 10},
	})
	if err != nil {
		return fmt.Errorf("创建说明正文样式失败：%w", err)
	}

	if err := workbook.SetCellStr(trackingSummary, "A1", "导出说明"); err != nil {
		return fmt.Errorf("写入说明标题失败：%w", err)
	}
	if err := workbook.SetCellStyle(trackingSummary, "A1", "A1", titleStyle); err != nil {
		return fmt.Errorf("设置说明标题样式失败：%w", err)
	}

	query := strings.TrimSpace(meta.Query)
	if query == "" {
		query = "（未按关键词搜索）"
	}
	filterLabel := strings.TrimSpace(meta.FilterLabel)
	if filterLabel == "" {
		filterLabel = "全部"
	}
	type summaryNote struct {
		label string
		value string
	}
	notes := []summaryNote{
		{"导出时间", meta.GeneratedAt},
		{"记录数", strconv.Itoa(meta.Total)},
		{"搜索关键词", query},
		{"筛选条件", filterLabel},
		{"在跟提单", strconv.Itoa(meta.Active)},
		{"已暂停", strconv.Itoa(meta.Paused)},
	}
	if meta.Untracked > 0 {
		notes = append(notes, summaryNote{"未加入跟踪", strconv.Itoa(meta.Untracked)})
	}
	notes = append(notes,
		summaryNote{"分批", strconv.Itoa(meta.Split)},
	)
	if meta.NoData > 0 {
		notes = append(notes, summaryNote{"暂无数据", strconv.Itoa(meta.NoData) + "（航司端还没有这票数据，不是查询失败）"})
	}
	notes = append(notes,
		summaryNote{"异常", strconv.Itoa(meta.Error)},
		summaryNote{"起飞时间", "取首程离港节点（货物离开始发地）的时间；分批票取第一批，页面悬停提单号可看各批明细。"},
		summaryNote{"落地时间", "取航司轨迹页面中最后一个航段的目的站到达时间；页面显示为当地时间。"},
		summaryNote{"数据来源", "结果来自各航司公开追踪页面，仅供关务参考，请以航司官方数据为准。"},
	)
	for index, note := range notes {
		row := index + 3
		labelCell := fmt.Sprintf("A%d", row)
		valueCell := fmt.Sprintf("B%d", row)
		if err := workbook.SetCellStr(trackingSummary, labelCell, note.label); err != nil {
			return fmt.Errorf("写入说明失败：%w", err)
		}
		if err := workbook.SetCellStyle(trackingSummary, labelCell, labelCell, labelStyle); err != nil {
			return fmt.Errorf("设置说明样式失败：%w", err)
		}
		if err := workbook.SetCellStr(trackingSummary, valueCell, note.value); err != nil {
			return fmt.Errorf("写入说明失败：%w", err)
		}
		if err := workbook.SetCellStyle(trackingSummary, valueCell, valueCell, bodyStyle); err != nil {
			return fmt.Errorf("设置说明样式失败：%w", err)
		}
	}
	if err := workbook.SetColWidth(trackingSummary, "A", "A", 14); err != nil {
		_ = err
	}
	if err := workbook.SetColWidth(trackingSummary, "B", "B", 80); err != nil {
		_ = err
	}
	return nil
}
