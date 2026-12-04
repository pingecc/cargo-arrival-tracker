package excel

import (
	"bytes"
	"testing"

	"github.com/xuri/excelize/v2"
)

func sampleResults() []map[string]any {
	return []map[string]any{
		{
			"seq": 0, "awb": "888-12345678", "airline_code": "888",
			"airline_name": "演示航空", "flight_no": "D8123",
			"origin": "PVG", "destination": "FRA",
			"departure_time": "2026-11-13 08:30", "arrival_time": "2026-11-13 14:05",
			"arrival_kind": "实际", "status": "已落地",
			"source_url": "https://example.com/track",
			"fetched_at": "2026-11-13 15:00:00", "ok": true, "error": nil,
		},
		{
			"seq": 1, "awb": "999-12345678", "airline_code": "999",
			"airline_name": "", "flight_no": nil,
			"origin": nil, "destination": nil,
			"departure_time": nil, "arrival_time": nil,
			"arrival_kind": nil, "status": nil,
			"source_url": nil, "fetched_at": "2026-11-13 15:00:01",
			"ok": false, "error": "未配置航司代码 999 的抓取规则",
		},
	}
}

func openWorkbook(t *testing.T, data []byte) *excelize.File {
	t.Helper()
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("导出的文件无法打开：%v", err)
	}
	t.Cleanup(func() { _ = workbook.Close() })
	return workbook
}

func headerIndex(t *testing.T, workbook *excelize.File, sheet string) map[string]int {
	t.Helper()
	headers := map[string]int{}
	for index := 1; index <= len(Columns); index++ {
		cell, err := excelize.CoordinatesToCellName(index, 2)
		if err != nil {
			t.Fatalf("坐标计算失败：%v", err)
		}
		value, err := workbook.GetCellValue(sheet, cell)
		if err != nil {
			t.Fatalf("读取表头失败：%v", err)
		}
		headers[value] = index
	}
	return headers
}

func cellValue(t *testing.T, workbook *excelize.File, sheet string, headers map[string]int, label string, row int) string {
	t.Helper()
	index, exists := headers[label]
	if !exists {
		t.Fatalf("表头里没有 %q", label)
	}
	cell, err := excelize.CoordinatesToCellName(index, row)
	if err != nil {
		t.Fatalf("坐标计算失败：%v", err)
	}
	value, err := workbook.GetCellValue(sheet, cell)
	if err != nil {
		t.Fatalf("读取单元格失败：%v", err)
	}
	return value
}

func TestBuildWorkbookContents(t *testing.T) {
	data, err := BuildWorkbook(sampleResults(), "测试导出")
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	workbook := openWorkbook(t, data)

	title, err := workbook.GetCellValue(sheetName, "A1")
	if err != nil || title != "测试导出" {
		t.Fatalf("A1 = %q（err=%v）", title, err)
	}

	headers := headerIndex(t, workbook, sheetName)
	if headers["提单号"] != 2 {
		t.Fatalf("提单号列位置 = %d", headers["提单号"])
	}
	if headers["查询结果"] != len(Columns) {
		t.Fatalf("查询结果列位置 = %d", headers["查询结果"])
	}

	if got := cellValue(t, workbook, sheetName, headers, "提单号", 3); got != "888-12345678" {
		t.Errorf("提单号 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "落地时间", 3); got != "2026-11-13 14:05" {
		t.Errorf("落地时间 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "起飞时间", 3); got != "2026-11-13 08:30" {
		t.Errorf("起飞时间 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "查询结果", 3); got != "成功" {
		t.Errorf("查询结果 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "查询结果", 4); got != "未配置航司代码 999 的抓取规则" {
		t.Errorf("失败原因 = %q", got)
	}

	found := false
	for _, name := range workbook.GetSheetList() {
		if name == summaryName {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少「查询说明」sheet：%v", workbook.GetSheetList())
	}
}

func TestBuildWorkbookBatchColumns(t *testing.T) {
	results := []map[string]any{
		{
			"seq": 1, "awb": "180-65685314", "batch_label": "1/2",
			"airline_name": "大韩航空货运", "flight_no": "KE8314/KE0077",
			"origin": "HKG", "destination": "YYZ", "pieces": 41,
			"departure_time": "2026-11-11 17:24", "arrival_time": "2026-11-12 09:19",
			"arrival_kind": "实际", "status": "已通知收货人",
			"fetched_at": "2026-11-13 16:00:00", "ok": true,
		},
		{
			"seq": 2, "awb": "180-65685314", "batch_label": "2/2",
			"flight_no": "KE8314/KE0077", "origin": "HKG", "destination": "YYZ",
			"pieces": 6, "departure_time": "2026-11-11 17:24",
			"arrival_time": "2026-11-13 09:18", "arrival_kind": "预计",
			"status": "运输中", "fetched_at": "2026-11-13 16:00:00", "ok": true,
		},
	}
	data, err := BuildWorkbook(results, "分批测试")
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	workbook := openWorkbook(t, data)
	headers := headerIndex(t, workbook, sheetName)

	if got := cellValue(t, workbook, sheetName, headers, "批次", 3); got != "1/2" {
		t.Errorf("第 3 行批次 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "件数", 3); got != "41" {
		t.Errorf("第 3 行件数 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "落地类型", 3); got != "实际" {
		t.Errorf("第 3 行落地类型 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "批次", 4); got != "2/2" {
		t.Errorf("第 4 行批次 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "件数", 4); got != "6" {
		t.Errorf("第 4 行件数 = %q", got)
	}
	if got := cellValue(t, workbook, sheetName, headers, "落地类型", 4); got != "预计" {
		t.Errorf("第 4 行落地类型 = %q", got)
	}
}

func TestBuildWorkbookFreezeAndFilter(t *testing.T) {
	data, err := BuildWorkbook(sampleResults(), "冻结窗格")
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	workbook := openWorkbook(t, data)

	panes, err := workbook.GetPanes(sheetName)
	if err != nil {
		t.Fatalf("读取冻结窗格失败：%v", err)
	}
	if !panes.Freeze || panes.TopLeftCell != "A3" {
		t.Fatalf("冻结窗格设置不符合预期：%+v", panes)
	}
}

func TestBuildWorkbookDefaultTitle(t *testing.T) {
	data, err := BuildWorkbook(sampleResults(), "  ")
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	workbook := openWorkbook(t, data)
	title, _ := workbook.GetCellValue(sheetName, "A1")
	if title != "航司落地时间查询结果" {
		t.Fatalf("默认标题 = %q", title)
	}
}
