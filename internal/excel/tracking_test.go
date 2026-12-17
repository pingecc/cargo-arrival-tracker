package excel

import (
	"bytes"
	"testing"

	"github.com/xuri/excelize/v2"
)

func sampleTrackingRows() []TrackingRow {
	return []TrackingRow{
		{
			Seq: 1, AWB: "160-19553936", Airline: "国泰货运 Cathay Cargo（160）",
			FlightNo: "CX357", Origin: "NKG", Destination: "YVR",
			Status: "运输中", Batch: "分批 2 批", Pieces: 47, PiecesSet: true,
			DepartureTime: "2026-11-11 18:40",
			ArrivalTime:   "2026-11-13 08:10", ArrivalKind: "预计",
			ActualArrival: "2026-11-11 21:25", EstimatedArrival: "2026-11-13 08:10",
			LastCheckedAt: "2026-11-24 14:00:00", Tracking: "在跟", Result: "正常", OK: true,
			Note: "客户 A", CreatedAt: "2026-11-20 09:00:00",
			NextCheckAt: "2026-11-24 14:30:00", SourceURL: "https://example.com/track",
		},
		{
			Seq: 2, AWB: "999-12345678", Airline: "999",
			Status: "—", Batch: "整票", Tracking: "已暂停（自动停止）",
			Result: "异常：航司站点超时", OK: false, CreatedAt: "2026-11-21 10:00:00",
		},
	}
}

func openTrackingWorkbook(t *testing.T, data []byte) *excelize.File {
	t.Helper()
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("导出的文件无法打开：%v", err)
	}
	t.Cleanup(func() { _ = workbook.Close() })
	return workbook
}

func TestBuildTrackingWorkbookContents(t *testing.T) {
	meta := TrackingMeta{
		Title: "跟踪提单列表 · 关键词：160", Query: "160", FilterLabel: "在跟",
		GeneratedAt: "2026-12-02 10:20:00", Total: 2, Active: 1, Paused: 1, Split: 1, Error: 1,
	}
	data, err := BuildTrackingWorkbook(sampleTrackingRows(), meta)
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	workbook := openTrackingWorkbook(t, data)

	if title, _ := workbook.GetCellValue(trackingSheet, "A1"); title != meta.Title {
		t.Fatalf("A1 = %q", title)
	}

	headers := map[string]int{}
	for index := 1; index <= len(TrackingColumns); index++ {
		cell, err := excelize.CoordinatesToCellName(index, 2)
		if err != nil {
			t.Fatalf("坐标计算失败：%v", err)
		}
		value, err := workbook.GetCellValue(trackingSheet, cell)
		if err != nil {
			t.Fatalf("读取表头失败：%v", err)
		}
		headers[value] = index
	}
	if headers["提单号"] != 2 || headers["数据来源"] != len(TrackingColumns) {
		t.Fatalf("表头位置不符合预期：%v", headers)
	}

	read := func(label string, row int) string {
		index, exists := headers[label]
		if !exists {
			t.Fatalf("表头里没有 %q", label)
		}
		cell, err := excelize.CoordinatesToCellName(index, row)
		if err != nil {
			t.Fatalf("坐标计算失败：%v", err)
		}
		value, err := workbook.GetCellValue(trackingSheet, cell)
		if err != nil {
			t.Fatalf("读取单元格失败：%v", err)
		}
		return value
	}

	if got := read("提单号", 3); got != "160-19553936" {
		t.Errorf("第 3 行提单号 = %q", got)
	}
	if got := read("分批", 3); got != "分批 2 批" {
		t.Errorf("第 3 行分批 = %q", got)
	}
	if got := read("件数", 3); got != "47" {
		t.Errorf("第 3 行件数 = %q", got)
	}
	// 起飞时间在落地时间前面，两列都要在（用户反馈过导出里缺起飞时间）。
	if got := read("起飞时间", 3); got != "2026-11-11 18:40:00" {
		t.Errorf("第 3 行起飞时间 = %q", got)
	}
	if got := read("起飞时间", 4); got != "" {
		t.Errorf("第 4 行起飞时间应为空，实际 %q", got)
	}
	if got := read("最新落地", 3); got != "2026-11-13 08:10:00" {
		t.Errorf("第 3 行最新落地 = %q", got)
	}
	if got := read("落地类型", 3); got != "预计" {
		t.Errorf("第 3 行落地类型 = %q", got)
	}
	// 没有实际落地时，实际列为空、预计列有值——收到表的人能直接看出区别。
	if got := read("实际落地", 3); got != "2026-11-11 21:25:00" {
		t.Errorf("第 3 行实际落地 = %q", got)
	}
	if got := read("预计落地", 3); got != "2026-11-13 08:10:00" {
		t.Errorf("第 3 行预计落地 = %q", got)
	}
	if got := read("计划落地", 3); got != "" {
		t.Errorf("第 3 行计划落地应为空，实际 %q", got)
	}
	if got := read("实际落地", 4); got != "" {
		t.Errorf("第 4 行实际落地应为空，实际 %q", got)
	}
	if got := read("跟踪状态", 3); got != "在跟" {
		t.Errorf("第 3 行跟踪状态 = %q", got)
	}
	if got := read("结果", 4); got != "异常：航司站点超时" {
		t.Errorf("第 4 行结果 = %q", got)
	}
	if got := read("跟踪状态", 4); got != "已暂停（自动停止）" {
		t.Errorf("第 4 行跟踪状态 = %q", got)
	}
	if got := read("件数", 4); got != "" {
		t.Errorf("件数缺失时应为空，实际 %q", got)
	}

	// 说明表要带上筛选条件，收到文件的人能看出导出范围。
	if keyword, err := workbook.GetCellValue(trackingSummary, "B5"); err != nil || keyword != "160" {
		t.Fatalf("搜索关键词 = %q（err=%v）", keyword, err)
	}
	if note, err := workbook.GetCellValue(trackingSummary, "B6"); err != nil || note != "在跟" {
		t.Fatalf("筛选条件 = %q（err=%v）", note, err)
	}
	panicIfMissingSheet(t, workbook, trackingSummary)
}

func TestBuildTrackingWorkbookEmptyRows(t *testing.T) {
	data, err := BuildTrackingWorkbook(nil, TrackingMeta{GeneratedAt: "2026-12-02 10:20:00"})
	if err != nil {
		t.Fatalf("空数据导出失败：%v", err)
	}
	workbook := openTrackingWorkbook(t, data)
	if title, _ := workbook.GetCellValue(trackingSheet, "A1"); title != "跟踪提单列表" {
		t.Fatalf("默认标题 = %q", title)
	}
}

func panicIfMissingSheet(t *testing.T, workbook *excelize.File, name string) {
	t.Helper()
	for _, sheet := range workbook.GetSheetList() {
		if sheet == name {
			return
		}
	}
	t.Fatalf("缺少 sheet %q：%v", name, workbook.GetSheetList())
}
