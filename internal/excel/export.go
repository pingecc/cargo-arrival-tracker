// Package excel 负责查询结果的 Excel 导出与提单号导入，
// 对应 Python 版 app/exporter.py 与 app/importers.py。
package excel

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// Column 导出列定义（列序、表头、列宽与 Python 版一致）。
type Column struct {
	Key   string
	Label string
	Width float64
}

// Columns 导出表格的全部列。
var Columns = []Column{
	{"seq", "序号", 6},
	{"awb", "提单号", 16},
	{"batch_label", "批次", 8},
	{"airline_code", "航司代码", 10},
	{"airline_name", "航司名称", 22},
	{"flight_no", "航班号", 14},
	{"origin", "起飞站", 8},
	{"destination", "目的站", 8},
	{"pieces", "件数", 8},
	{"departure_time", "起飞时间", 17},
	{"arrival_time", "落地时间", 17},
	{"arrival_kind", "落地类型", 10},
	{"status", "航班状态", 12},
	{"source_url", "数据来源", 34},
	{"fetched_at", "查询时间", 19},
	{"result", "查询结果", 36},
}

const (
	sheetName   = "落地时间"
	summaryName = "查询说明"

	headerRow = 2

	headerFill = "0B4F8A"
	thinColor  = "D5DEE8"
	titleColor = "16324F"
	linkColor  = "1677C8"
	errorColor = "B42318"
	errorFill  = "FDECEA"
	okFill     = "EAF7F0"
	amberColor = "9A6700"
	bodyFont   = "微软雅黑"
)

var (
	centeredColumns = map[string]bool{
		"seq": true, "airline_code": true, "flight_no": true, "origin": true,
		"destination": true, "status": true, "arrival_kind": true,
	}
	wrapColumns = map[string]bool{"airline_name": true, "source_url": true, "result": true}
)

// BuildWorkbook 把查询结果导出成带样式的 Excel 字节流。
func BuildWorkbook(results []map[string]any, title string) ([]byte, error) {
	if strings.TrimSpace(title) == "" {
		title = "航司落地时间查询结果"
	}
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()

	if err := workbook.SetSheetName("Sheet1", sheetName); err != nil {
		return nil, fmt.Errorf("创建导出表失败：%w", err)
	}
	tabColor := headerFill
	if err := workbook.SetSheetProps(sheetName, &excelize.SheetPropsOptions{TabColorRGB: &tabColor}); err != nil {
		_ = err
	}

	lastColumn, err := excelize.ColumnNumberToName(len(Columns))
	if err != nil {
		return nil, fmt.Errorf("计算导出列失败：%w", err)
	}

	if err := writeTitle(workbook, lastColumn, title); err != nil {
		return nil, err
	}
	if err := writeHeader(workbook); err != nil {
		return nil, err
	}
	if err := writeRows(workbook, results); err != nil {
		return nil, err
	}

	if err := workbook.SetPanes(sheetName, &excelize.Panes{
		Freeze:      true,
		Split:       false,
		YSplit:      headerRow,
		TopLeftCell: fmt.Sprintf("A%d", headerRow+1),
		ActivePane:  "bottomLeft",
	}); err != nil {
		_ = err
	}
	filterRef := fmt.Sprintf("A%d:%s%d", headerRow, lastColumn, headerRow+len(results))
	if err := workbook.AutoFilter(sheetName, filterRef, nil); err != nil {
		_ = err
	}

	if err := writeSummary(workbook, results); err != nil {
		return nil, err
	}

	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("生成 Excel 失败：%w", err)
	}
	return buffer.Bytes(), nil
}

func writeTitle(workbook *excelize.File, lastColumn, title string) error {
	if err := workbook.MergeCell(sheetName, "A1", lastColumn+"1"); err != nil {
		return fmt.Errorf("合并标题单元格失败：%w", err)
	}
	if err := workbook.SetCellStr(sheetName, "A1", title); err != nil {
		return fmt.Errorf("写入标题失败：%w", err)
	}
	style, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 14, Bold: true, Color: titleColor},
		Alignment: &excelize.Alignment{Horizontal: "left", Vertical: "center"},
	})
	if err != nil {
		return fmt.Errorf("创建标题样式失败：%w", err)
	}
	if err := workbook.SetCellStyle(sheetName, "A1", "A1", style); err != nil {
		return fmt.Errorf("设置标题样式失败：%w", err)
	}
	if err := workbook.SetRowHeight(sheetName, 1, 30); err != nil {
		_ = err
	}
	return nil
}

func writeHeader(workbook *excelize.File) error {
	style, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: bodyFont, Size: 10, Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{headerFill}},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
		Border:    thinBorders(),
	})
	if err != nil {
		return fmt.Errorf("创建表头样式失败：%w", err)
	}
	for index, column := range Columns {
		cell, cellErr := excelize.CoordinatesToCellName(index+1, headerRow)
		if cellErr != nil {
			return fmt.Errorf("计算表头单元格失败：%w", cellErr)
		}
		if err := workbook.SetCellStr(sheetName, cell, column.Label); err != nil {
			return fmt.Errorf("写入表头失败：%w", err)
		}
		if err := workbook.SetCellStyle(sheetName, cell, cell, style); err != nil {
			return fmt.Errorf("设置表头样式失败：%w", err)
		}
		columnLetter, letterErr := excelize.ColumnNumberToName(index + 1)
		if letterErr != nil {
			return fmt.Errorf("计算列名失败：%w", letterErr)
		}
		if err := workbook.SetColWidth(sheetName, columnLetter, columnLetter, column.Width); err != nil {
			_ = err
		}
	}
	if err := workbook.SetRowHeight(sheetName, headerRow, 22); err != nil {
		_ = err
	}
	return nil
}

func writeRows(workbook *excelize.File, results []map[string]any) error {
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

	for offset, raw := range results {
		rowNumber := headerRow + 1 + offset
		row := normalizeRow(raw, offset+1)
		for index, column := range Columns {
			cell, cellErr := excelize.CoordinatesToCellName(index+1, rowNumber)
			if cellErr != nil {
				return fmt.Errorf("计算单元格失败：%w", cellErr)
			}
			value := row[column.Key]

			switch typed := value.(type) {
			case int:
				if column.Key == "pieces" && !row["pieces_set"].(bool) {
					if err := workbook.SetCellStr(sheetName, cell, ""); err != nil {
						return fmt.Errorf("写入单元格失败：%w", err)
					}
					break
				}
				if err := workbook.SetCellInt(sheetName, cell, int64(typed)); err != nil {
					return fmt.Errorf("写入单元格失败：%w", err)
				}
			default:
				if err := workbook.SetCellStr(sheetName, cell, fmt.Sprint(value)); err != nil {
					return fmt.Errorf("写入单元格失败：%w", err)
				}
			}

			style := bodyStyle
			switch {
			case wrapColumns[column.Key]:
				style = wrapStyle
			case centeredColumns[column.Key]:
				style = centeredStyle
			}

			switch column.Key {
			case "arrival_time":
				if fmt.Sprint(value) != "" {
					if fmt.Sprint(row["arrival_kind"]) == "实际" {
						style = actualArrivalStyle
					} else {
						style = plannedArrivalStyle
					}
				}
			case "arrival_kind":
				if fmt.Sprint(value) != "" {
					if fmt.Sprint(row["arrival_kind"]) == "实际" {
						style = actualKindStyle
					} else {
						style = plannedKindStyle
					}
				}
			case "source_url":
				urlText, isText := value.(string)
				if isText && (strings.HasPrefix(urlText, "http://") || strings.HasPrefix(urlText, "https://")) {
					if err := workbook.SetCellHyperLink(sheetName, cell, urlText, "External"); err != nil {
						_ = err
					}
					style = linkStyle
				}
			case "result":
				if ok, _ := row["ok"].(bool); ok {
					style = okResultStyle
				} else {
					style = failedResultStyle
				}
			}

			if err := workbook.SetCellStyle(sheetName, cell, cell, style); err != nil {
				return fmt.Errorf("设置单元格样式失败：%w", err)
			}
		}
	}
	return nil
}

func writeSummary(workbook *excelize.File, results []map[string]any) error {
	if _, err := workbook.NewSheet(summaryName); err != nil {
		return fmt.Errorf("创建查询说明表失败：%w", err)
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

	if err := workbook.SetCellStr(summaryName, "A1", "导出说明"); err != nil {
		return fmt.Errorf("写入说明标题失败：%w", err)
	}
	if err := workbook.SetCellStyle(summaryName, "A1", "A1", titleStyle); err != nil {
		return fmt.Errorf("设置说明标题样式失败：%w", err)
	}

	success := 0
	for _, item := range results {
		if ok, _ := item["ok"].(bool); ok {
			success++
		}
	}
	notes := []struct {
		label string
		value string
	}{
		{"导出时间", time.Now().Format("2006-01-02 15:04:05")},
		{"记录数", strconv.Itoa(len(results))},
		{"成功", strconv.Itoa(success)},
		{"失败", strconv.Itoa(len(results) - success)},
		{"落地时间", "取航司轨迹页面中最后一个航段的目的站到达时间；页面显示为当地时间。"},
		{"数据来源", "结果来自各航司公开追踪页面，仅供关务参考，请以航司官方数据为准。"},
	}
	for index, note := range notes {
		row := index + 3
		labelCell := fmt.Sprintf("A%d", row)
		valueCell := fmt.Sprintf("B%d", row)
		if err := workbook.SetCellStr(summaryName, labelCell, note.label); err != nil {
			return fmt.Errorf("写入说明失败：%w", err)
		}
		if err := workbook.SetCellStyle(summaryName, labelCell, labelCell, labelStyle); err != nil {
			return fmt.Errorf("设置说明样式失败：%w", err)
		}
		if err := workbook.SetCellStr(summaryName, valueCell, note.value); err != nil {
			return fmt.Errorf("写入说明失败：%w", err)
		}
		if err := workbook.SetCellStyle(summaryName, valueCell, valueCell, bodyStyle); err != nil {
			return fmt.Errorf("设置说明样式失败：%w", err)
		}
	}
	if err := workbook.SetColWidth(summaryName, "A", "A", 14); err != nil {
		_ = err
	}
	if err := workbook.SetColWidth(summaryName, "B", "B", 80); err != nil {
		_ = err
	}
	return nil
}

func thinBorders() []excelize.Border {
	return []excelize.Border{
		{Type: "left", Color: thinColor, Style: 1},
		{Type: "right", Color: thinColor, Style: 1},
		{Type: "top", Color: thinColor, Style: 1},
		{Type: "bottom", Color: thinColor, Style: 1},
	}
}

// normalizeRow 把一条结果整理成导出用的行（缺字段补空、件数转整数）。
func normalizeRow(raw map[string]any, fallbackSeq int) map[string]any {
	text := func(key string) string {
		value, exists := raw[key]
		if !exists || value == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(value))
	}

	ok, _ := raw["ok"].(bool)
	if textOK, isText := raw["ok"].(string); isText {
		lowered := strings.ToLower(strings.TrimSpace(textOK))
		ok = lowered == "1" || lowered == "true" || lowered == "yes" || lowered == "是"
	}
	resultText := "成功"
	if !ok {
		resultText = text("error")
		if resultText == "" {
			resultText = "查询失败"
		}
	}

	pieces := 0
	piecesSet := false
	if value, exists := raw["pieces"]; exists && value != nil {
		if fmt.Sprint(value) != "" {
			if parsed, ok := toInt(value); ok {
				pieces = parsed
				piecesSet = true
			}
		}
	}

	seq := fallbackSeq
	if value, exists := raw["seq"]; exists && value != nil {
		if parsed, ok := toInt(value); ok {
			seq = parsed
		}
	}

	return map[string]any{
		"seq":            seq,
		"awb":            text("awb"),
		"batch_label":    text("batch_label"),
		"airline_code":   text("airline_code"),
		"airline_name":   text("airline_name"),
		"flight_no":      text("flight_no"),
		"origin":         text("origin"),
		"destination":    text("destination"),
		"pieces":         pieces,
		"pieces_set":     piecesSet,
		"departure_time": text("departure_time"),
		"arrival_time":   text("arrival_time"),
		"arrival_kind":   text("arrival_kind"),
		"status":         text("status"),
		"source_url":     text("source_url"),
		"fetched_at":     text("fetched_at"),
		"result":         resultText,
		"ok":             ok,
	}
}

func toInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return 0, false
		}
		if parsed, err := strconv.Atoi(text); err == nil {
			return parsed, true
		}
		if parsed, err := strconv.ParseFloat(text, 64); err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}
