package adapters

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"arrivaltracker/internal/rules"
)

// mustJSON 把 JSON 文本解析成 map（适配器的真实入参就是 JSON 反序列化结果）。
func mustJSON(t *testing.T, text string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("fixture JSON 解析失败：%v", err)
	}
	return payload
}

// mustAnyJSON 把 JSON 文本解析成任意类型（数组场景）。
func mustAnyJSON(t *testing.T, text string) any {
	t.Helper()
	var payload any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("fixture JSON 解析失败：%v", err)
	}
	return payload
}

// rule 构造一个测试用规则。
func rule(code, name, adapter string, request map[string]any) *rules.Rule {
	if request == nil {
		request = map[string]any{}
	}
	return &rules.Rule{
		Code:    code,
		Name:    name,
		Adapter: adapter,
		Enabled: true,
		Request: request,
		Extract: map[string]any{"type": "table"},
	}
}

// recordString 取记录里的字符串字段。
func recordString(record map[string]any, key string) string {
	value, exists := record[key]
	if !exists || value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// recordInt 取记录里的整数字段。
func recordInt(record map[string]any, key string) int {
	value, exists := record[key]
	if !exists || value == nil {
		return 0
	}
	switch typed := value.(type) {
	case int:
		return typed
	case *int:
		if typed == nil {
			return 0
		}
		return *typed
	case float64:
		return int(typed)
	}
	return 0
}

func contains(text, fragment string) bool {
	return strings.Contains(text, fragment)
}

// regexpReplace 简单的字符串替换（测试夹具用）。
func regexpReplace(text, old, replacement string) string {
	return strings.ReplaceAll(text, old, replacement)
}

// encodeGBK 把 UTF-8 文本编码成 GBK（模拟国内站点的响应）。
func encodeGBK(t *testing.T, raw []byte) []byte {
	t.Helper()
	encoded, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), raw)
	if err != nil {
		t.Fatalf("GBK 编码失败：%v", err)
	}
	return encoded
}
