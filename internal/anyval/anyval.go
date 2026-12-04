// Package anyval 提供 JSON 反序列化后的松散取值辅助函数。
//
// 规则文件（airlines.json）里的 request / extract 是任意 JSON 结构，
// 这里统一处理 map[string]any / []any / float64 等类型的取值与转换。
package anyval

import (
	"encoding/json"
	"strconv"
	"strings"
)

// AsMap 把任意值当成对象，失败返回空 map。
func AsMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case map[string]string:
		converted := make(map[string]any, len(typed))
		for key, item := range typed {
			converted[key] = item
		}
		return converted
	case nil:
		return map[string]any{}
	}
	return map[string]any{}
}

// AsString 把任意值当字符串（数字、布尔按 JSON 习惯转换）。
func AsString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return formatFloat(typed)
	case float32:
		return formatFloat(float64(typed))
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	}
	return ""
}

func formatFloat(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// StringValue 取字符串并去空白，空值用默认值。
func StringValue(value any, defaultValue string) string {
	text := strings.TrimSpace(AsString(value))
	if text == "" {
		return defaultValue
	}
	return text
}

// StringList 把 []any 转成 []string（去掉空项）。
func StringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		if list, isList := value.([]string); isList {
			return list
		}
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		text := strings.TrimSpace(AsString(item))
		if text != "" {
			result = append(result, text)
		}
	}
	return result
}

// RawList 把任意值当数组。
func RawList(value any) []any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	return items
}

// Int 把任意值转成整数（兼容 float64 与数字串），失败返回 (0,false)。
func Int(value any) (int, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case float32:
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

// IntPtr 把任意值转成 *int，失败返回 nil。
func IntPtr(value any) *int {
	if parsed, ok := Int(value); ok {
		return &parsed
	}
	return nil
}

// Float 把任意值转成浮点数。
func Float(value any) (float64, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// Truthy 用 Python 的「有内容」语义判断：非空串、非 0、非 nil。
func Truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	}
	return true
}

// IsEmpty 判断 JSON 值是否为空（null / 空串 / 空数组 / 空对象）。
func IsEmpty(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	}
	return false
}
