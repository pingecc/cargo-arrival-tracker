package excel

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func buildXLSX(t *testing.T, rows [][]string) []byte {
	t.Helper()
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()
	for rowIndex, row := range rows {
		for cellIndex, value := range row {
			cell, err := excelize.CoordinatesToCellName(cellIndex+1, rowIndex+1)
			if err != nil {
				t.Fatalf("坐标计算失败：%v", err)
			}
			if err := workbook.SetCellStr("Sheet1", cell, value); err != nil {
				t.Fatalf("写入测试数据失败：%v", err)
			}
		}
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("生成测试 Excel 失败：%v", err)
	}
	return buffer.Bytes()
}

func TestImportWithHeader(t *testing.T) {
	data := buildXLSX(t, [][]string{
		{"序号", "提单号", "备注"},
		{"1", "888-12345678", "a"},
		{"2", "88812345679", "b"},
		{"3", "888-12345678", "重复"},
		{"4", "", "空"},
	})
	result, err := ParseImport("awbs.xlsx", data)
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if strings.Join(result.AWBs, ",") != "888-12345678,888-12345679" {
		t.Fatalf("awbs = %v", result.AWBs)
	}
	if result.DetectedColumn != "提单号" {
		t.Fatalf("detected_column = %q", result.DetectedColumn)
	}
}

func TestImportWithoutHeaderUsesFirstAWBColumn(t *testing.T) {
	data := buildXLSX(t, [][]string{
		{"888-12345678"},
		{"777-87654321"},
		{"无关内容"},
	})
	result, err := ParseImport("awbs.xlsx", data)
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if strings.Join(result.AWBs, ",") != "888-12345678,777-87654321" {
		t.Fatalf("awbs = %v", result.AWBs)
	}
}

func TestImportCSVGBK(t *testing.T) {
	raw := "提单号,客户\n888-12345678,甲公司\n777-87654321,乙公司\n"
	encoded, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), []byte(raw))
	if err != nil {
		t.Fatalf("GBK 编码失败：%v", err)
	}
	result, err := ParseImport("awbs.csv", encoded)
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if strings.Join(result.AWBs, ",") != "888-12345678,777-87654321" {
		t.Fatalf("awbs = %v", result.AWBs)
	}
}

func TestImportCSVUTF8BOM(t *testing.T) {
	content := "\ufeffAWB\n888-12345678\n"
	result, err := ParseImport("awbs.csv", []byte(content))
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if len(result.AWBs) != 1 || result.AWBs[0] != "888-12345678" {
		t.Fatalf("awbs = %v", result.AWBs)
	}
}

func TestImportCSVSemicolonDelimiter(t *testing.T) {
	content := "提单号;客户\n888-12345678;甲公司\n"
	result, err := ParseImport("awbs.csv", []byte(content))
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if len(result.AWBs) != 1 || result.AWBs[0] != "888-12345678" {
		t.Fatalf("awbs = %v", result.AWBs)
	}
}

func TestImportUnsupportedExtension(t *testing.T) {
	if _, err := ParseImport("awbs.pdf", []byte("whatever")); err == nil {
		t.Fatal("不支持的扩展名应报错")
	}
}

func TestImportXLSRejected(t *testing.T) {
	_, err := ParseImport("awbs.xls", []byte("whatever"))
	if err == nil || !strings.Contains(err.Error(), "xls") {
		t.Fatalf("应提示 .xls 不支持，实际：%v", err)
	}
}

func TestImportEmptyWorkbook(t *testing.T) {
	workbook := excelize.NewFile()
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("生成空工作簿失败：%v", err)
	}
	_ = workbook.Close()
	if _, err := ParseImport("awbs.xlsx", buffer.Bytes()); err == nil {
		t.Fatal("空工作簿应报错")
	}
}

func TestImportBrokenXLSX(t *testing.T) {
	if _, err := ParseImport("awbs.xlsx", []byte("not a zip")); err == nil {
		t.Fatal("损坏的 xlsx 应报错")
	}
}

func TestDecodeTextFallsBackToUTF8(t *testing.T) {
	raw := []byte("提单号,备注\n888-12345678,测试\n")
	if got := decodeText(raw); !strings.Contains(got, "提单号") {
		t.Fatalf("decodeText = %q", got)
	}
	_ = bytes.MinRead
}
