package excel

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"arrivaltracker/internal/awb"
)

// HeaderKeywords 表头里可能出现的关键词（小写比较）。
var HeaderKeywords = []string{
	"提单号", "提单", "运单号", "运单", "空运单", "主单号", "分单号", "单号",
	"awb", "mawb", "hawb", "bill", "tracking",
}

var awbHintPattern = regexp.MustCompile(`\d{3}[\s-]?\d{8}`)

// ImportFileError 导入文件内容不合法。
type ImportFileError struct {
	Message string
}

func (e *ImportFileError) Error() string {
	return e.Message
}

func importError(format string, args ...any) error {
	return &ImportFileError{Message: fmt.Sprintf(format, args...)}
}

// ImportResult 导入结果。
type ImportResult struct {
	AWBs           []string
	TotalRows      int
	DetectedColumn string
	Skipped        []map[string]any
}

// ParseImport 解析 Excel / CSV 里的提单号。
func ParseImport(filename string, data []byte) (*ImportResult, error) {
	suffix := strings.ToLower(filepath.Ext(filename))
	var (
		rows [][]string
		err  error
	)
	switch suffix {
	case ".xlsx", ".xlsm":
		rows, err = readXLSX(data)
	case ".csv", ".txt":
		rows, err = readCSV(data)
	case ".xls":
		return nil, importError("暂不支持旧版 .xls，请在 Excel 中另存为 .xlsx 或 CSV 后重试")
	default:
		return nil, importError("仅支持 .xlsx / .xlsm / .csv 文件")
	}
	if err != nil {
		return nil, err
	}
	return rowsToAWBs(rows)
}

func readXLSX(data []byte) ([][]string, error) {
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, importError("无法读取 Excel 文件：%v", err)
	}
	defer func() { _ = workbook.Close() }()

	for _, sheet := range workbook.GetSheetList() {
		rows, err := workbook.GetRows(sheet, excelize.Options{RawCellValue: true})
		if err != nil {
			// 空表或损坏的表直接跳过，交给后面的 sheet
			continue
		}
		cleaned := make([][]string, 0, len(rows))
		hasContent := false
		for _, row := range rows {
			converted := make([]string, 0, len(row))
			for _, cell := range row {
				text := normalizeCellText(cell)
				if text != "" {
					hasContent = true
				}
				converted = append(converted, text)
			}
			cleaned = append(cleaned, converted)
		}
		if hasContent {
			return cleaned, nil
		}
	}
	return nil, nil
}

func readCSV(data []byte) ([][]string, error) {
	text := decodeText(data)
	delimiter := sniffDelimiter(text)
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	rows := make([][]string, 0, 32)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, importError("无法解析 CSV：%v", err)
		}
		converted := make([]string, 0, len(record))
		for _, cell := range record {
			converted = append(converted, strings.TrimSpace(cell))
		}
		rows = append(rows, converted)
	}
	return rows, nil
}

// decodeText 依次尝试 UTF-8(BOM)、GB18030，最后按 UTF-8 容错解码。
func decodeText(data []byte) string {
	trimmed := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if utf8Valid(trimmed) {
		return string(trimmed)
	}
	decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(trimmed), simplifiedchinese.GB18030.NewDecoder()))
	if err == nil {
		return string(decoded)
	}
	return string(trimmed)
}

func utf8Valid(data []byte) bool {
	return utf8.Valid(data)
}

// sniffDelimiter 用首行里 , ; \t 的出现次数猜分隔符。
func sniffDelimiter(text string) rune {
	firstLine := text
	if index := strings.IndexAny(firstLine, "\r\n"); index >= 0 {
		firstLine = firstLine[:index]
	}
	best, bestCount := ',', 0
	for _, candidate := range []rune{',', ';', '\t'} {
		count := strings.Count(firstLine, string(candidate))
		if count > bestCount {
			best, bestCount = candidate, count
		}
	}
	return best
}

// normalizeCellText 把单元格原始值转成文本（去掉整数多余的小数位）。
func normalizeCellText(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	if strings.HasSuffix(text, ".0") {
		trimmed := strings.TrimSuffix(text, ".0")
		if _, err := strconv.Atoi(trimmed); err == nil {
			return trimmed
		}
	}
	return text
}

func rowsToAWBs(rows [][]string) (*ImportResult, error) {
	cleaned := make([][]string, 0, len(rows))
	for _, row := range rows {
		hasContent := false
		for _, cell := range row {
			if cell != "" {
				hasContent = true
				break
			}
		}
		if hasContent {
			cleaned = append(cleaned, row)
		}
	}
	if len(cleaned) == 0 {
		return nil, importError("文件中没有可读取的数据")
	}

	headerIndex, columnIndex, columnName := findHeader(cleaned)
	start := 0
	if headerIndex >= 0 {
		start = headerIndex + 1
	}

	numbers := make([]string, 0, len(cleaned))
	seen := map[string]bool{}
	skipped := make([]map[string]any, 0)
	for offset, row := range cleaned[start:] {
		rowNumber := start + offset + 1
		value := ""
		if columnIndex < len(row) {
			value = row[columnIndex]
		}
		if value == "" {
			continue
		}
		if headerIndex < 0 && !looksLikeAWB(value) {
			continue
		}
		canonical := awb.Canonicalize(value)
		if canonical == "" {
			skipped = append(skipped, map[string]any{
				"row": rowNumber, "value": value, "reason": "空值或无法识别",
			})
			continue
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		numbers = append(numbers, canonical)
	}

	if len(numbers) == 0 && len(skipped) > 0 {
		return nil, importError("未识别到有效提单号，请确认文件中有“提单号/运单号/AWB”列")
	}
	if len(skipped) > 20 {
		skipped = skipped[:20]
	}
	return &ImportResult{
		AWBs:           numbers,
		TotalRows:      len(cleaned),
		DetectedColumn: columnName,
		Skipped:        skipped,
	}, nil
}

// findHeader 在前 10 行里找提单号表头列。
func findHeader(rows [][]string) (int, int, string) {
	limit := len(rows)
	if limit > 10 {
		limit = 10
	}
	for rowIndex := 0; rowIndex < limit; rowIndex++ {
		for cellIndex, cell := range rows[rowIndex] {
			text := strings.ToLower(strings.TrimSpace(cell))
			if text == "" {
				continue
			}
			for _, keyword := range HeaderKeywords {
				if strings.Contains(text, keyword) {
					return rowIndex, cellIndex, cell
				}
			}
		}
	}
	return -1, 0, "第 1 列（未检测到表头）"
}

func looksLikeAWB(value string) bool {
	return awbHintPattern.MatchString(value)
}
