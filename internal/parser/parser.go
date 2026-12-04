// Package parser 按规则从航司结果页解析航班号、起降时间等字段，
// 对应 Python 版 app/parsers.py。
//
// 支持两种解析方式（配置在 airlines.json 的 extract 中）：
//
//   - regex：对页面文本（或原始 HTML）逐字段正则提取；
//   - table：用 CSS 选择器定位结果表格的每一行，再按列取值。
package parser

import (
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/timestr"
)

// FieldNames 解析输出的固定字段（顺序与 Python 版一致）。
var FieldNames = []string{
	"flight_no",
	"origin",
	"destination",
	"departure_time",
	"arrival_time",
	"status",
}

// ParseError 页面结构/内容不符合规则，无法解析。
type ParseError struct {
	Message string
}

func (e *ParseError) Error() string {
	return e.Message
}

// NewParseError 构造解析错误。
func NewParseError(message string) error {
	return &ParseError{Message: message}
}

// ExtractFields 按规则从页面中提取字段，返回已规范化的字段字典。
func ExtractFields(pageHTML string, extract map[string]any, now time.Time) (map[string]string, error) {
	if strings.TrimSpace(pageHTML) == "" {
		return nil, NewParseError("页面内容为空")
	}
	if now.IsZero() {
		now = time.Now()
	}

	kind := anyval.StringValue(extract["type"], "regex")
	var (
		fields map[string]string
		err    error
	)
	switch kind {
	case "regex":
		fields, err = extractRegex(pageHTML, extract)
	case "table":
		fields, err = extractTable(pageHTML, extract, now)
	default:
		return nil, NewParseError("不支持的解析类型：" + kind)
	}
	if err != nil {
		return nil, err
	}

	cleaned := make(map[string]string, len(FieldNames))
	for _, name := range FieldNames {
		cleaned[name] = timestr.Clean(fields[name])
	}
	for _, key := range []string{"flight_no", "origin", "destination"} {
		cleaned[key] = strings.ToUpper(cleaned[key])
	}

	extraLayouts := timestr.ParseLayouts(anyval.StringList(extract["date_formats"]))
	for _, key := range []string{"departure_time", "arrival_time"} {
		if cleaned[key] == "" {
			continue
		}
		display, _ := timestr.Normalize(cleaned[key], extraLayouts, now)
		cleaned[key] = display
	}

	if allEmpty(cleaned) {
		return nil, NewParseError("页面中没有解析到任何航班字段，请检查 extract 配置")
	}
	if cleaned["arrival_time"] == "" {
		return nil, NewParseError("未解析到落地时间（arrival_time），请检查选择器/正则")
	}
	return cleaned, nil
}

func extractRegex(pageHTML string, extract map[string]any) (map[string]string, error) {
	patterns := anyval.AsMap(extract["fields"])
	if len(patterns) == 0 {
		return nil, NewParseError("extract.fields 不能为空")
	}

	source := pageHTML
	if anyval.StringValue(extract["source"], "") != "html" {
		source = soupText(pageHTML)
	}

	result := make(map[string]string, len(FieldNames))
	for field, raw := range patterns {
		if !knownField(field) {
			continue
		}
		pattern := strings.TrimSpace(anyval.AsString(raw))
		if pattern == "" {
			continue
		}
		expression, err := regexp.Compile("(?is)" + pattern)
		if err != nil {
			return nil, NewParseError("字段 " + field + " 的正则无效：" + err.Error())
		}
		match := expression.FindStringSubmatch(source)
		if match == nil {
			continue
		}
		if index := expression.SubexpIndex("value"); index > 0 && index < len(match) {
			result[field] = match[index]
			continue
		}
		if len(match) > 1 {
			result[field] = match[1]
			continue
		}
		result[field] = match[0]
	}
	return result, nil
}

func extractTable(pageHTML string, extract map[string]any, now time.Time) (map[string]string, error) {
	table := anyval.AsMap(extract["table"])
	rowSelector := strings.TrimSpace(anyval.AsString(table["row_selector"]))
	columns := anyval.AsMap(table["columns"])
	if rowSelector == "" || len(columns) == 0 {
		return nil, NewParseError("extract.table 需要 row_selector 与 columns")
	}

	document, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil, NewParseError("页面无法解析：" + err.Error())
	}
	rows := document.Find(rowSelector)
	if rows.Length() == 0 {
		return nil, NewParseError(
			"页面中没有匹配的结果行（" + rowSelector + "），可能无轨迹数据或页面已改版")
	}

	layoutValues := timestr.ParseLayouts(anyval.StringList(extract["date_formats"]))
	row := pickRow(rows, table, columns, layoutValues, now)

	result := make(map[string]string, len(FieldNames))
	for _, field := range FieldNames {
		spec, ok := columns[field]
		if !ok {
			continue
		}
		result[field] = cellText(row, spec)
	}
	return result, nil
}

func pickRow(
	rows *goquery.Selection,
	table map[string]any,
	columns map[string]any,
	layouts []string,
	now time.Time,
) *goquery.Selection {
	take := strings.ToLower(strings.TrimSpace(anyval.AsString(table["take"])))
	switch take {
	case "first":
		return rows.First()
	case "max_arrival":
		best := rows.Last()
		var bestTime *time.Time
		spec := columns["arrival_time"]
		rows.Each(func(_ int, row *goquery.Selection) {
			_, parsed := timestr.Normalize(cellText(row, spec), layouts, now)
			if parsed == nil {
				return
			}
			if bestTime == nil || parsed.After(*bestTime) {
				best = row
				bestTime = parsed
			}
		})
		return best
	default:
		return rows.Last()
	}
}

func cellText(row *goquery.Selection, spec any) string {
	switch typed := spec.(type) {
	case nil:
		return ""
	case string:
		if strings.TrimSpace(typed) == "" {
			return selectionText(row)
		}
		element := row.Find(typed).First()
		if element.Length() == 0 {
			return ""
		}
		return selectionText(element)
	case map[string]any:
		selector := strings.TrimSpace(anyval.AsString(typed["selector"]))
		element := row
		if selector != "" {
			element = row.Find(selector).First()
		}
		if element.Length() == 0 {
			return ""
		}
		if attribute, ok := typed["attr"]; ok && anyval.AsString(attribute) != "" {
			value, _ := element.Attr(anyval.AsString(attribute))
			return value
		}
		return selectionText(element)
	}
	return ""
}

// selectionText 用 " " 连接后代文本节点（对齐 BeautifulSoup 的 get_text(" ", strip=True)），
// 并跳过 script/style 里的脚本内容。
func selectionText(selection *goquery.Selection) string {
	parts := make([]string, 0, 8)
	selection.Each(func(_ int, item *goquery.Selection) {
		if len(item.Nodes) == 0 {
			return
		}
		collectText(item.Nodes[0], &parts)
	})
	return timestr.Clean(strings.Join(parts, " "))
}

func collectText(node *html.Node, parts *[]string) {
	if node.Type == html.TextNode {
		text := timestr.Clean(node.Data)
		if text != "" {
			*parts = append(*parts, text)
		}
		return
	}
	if node.Type == html.ElementNode {
		switch strings.ToLower(node.Data) {
		case "script", "style":
			return
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		collectText(child, parts)
	}
}

func soupText(pageHTML string) string {
	document, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return timestr.Clean(pageHTML)
	}
	return selectionText(document.Selection)
}

// PageText 提取页面可见文本摘要，便于排查解析失败原因。
func PageText(pageHTML string, limit int) string {
	text := soupText(pageHTML)
	runes := []rune(text)
	if limit > 0 && len(runes) > limit {
		text = string(runes[:limit])
	}
	return timestr.Clean(text)
}

// SelectionText 导出给适配器复用（与规则解析完全一致的文本口径）。
func SelectionText(selection *goquery.Selection) string {
	return selectionText(selection)
}

func knownField(name string) bool {
	for _, field := range FieldNames {
		if field == name {
			return true
		}
	}
	return false
}

func allEmpty(fields map[string]string) bool {
	for _, value := range fields {
		if value != "" {
			return false
		}
	}
	return true
}
