package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRules(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "airlines.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入规则文件失败：%v", err)
	}
	return path
}

const basicTableRule = `"extract": {"type": "table", "table": {"row_selector": "tr", "columns": {"arrival_time": "td"}}}`

func TestLoadAndMatch(t *testing.T) {
	path := writeRules(t, `{"airlines": [
		{"code": "888", "name": "演示航空", "adapter": "demo", "request": {"url": "http://x/{awb}"}, `+basicTableRule+`},
		{"code": "777", "name": "停用", "enabled": false, "adapter": "demo", `+basicTableRule+`}
	]}`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(registry.Rules) != 2 {
		t.Fatalf("规则数 = %d", len(registry.Rules))
	}
	if registry.Match("888-12345678") == nil || registry.Match("888-12345678").Name != "演示航空" {
		t.Fatal("888 应匹配到演示航空")
	}
	if registry.Match("777-12345678") != nil {
		t.Fatal("停用规则不应匹配")
	}
	if registry.Match("999-12345678") != nil {
		t.Fatal("未配置前缀不应匹配")
	}
	if registry.Match("HELLO") != nil {
		t.Fatal("非运单号不应匹配")
	}
	codes := registry.Codes()
	if len(codes) != 2 || codes[0] != "777" || codes[1] != "888" {
		t.Fatalf("codes = %v", codes)
	}
}

func TestAliases(t *testing.T) {
	path := writeRules(t, `{"airlines": [
		{"code": "888", "aliases": ["999"], "name": "演示航空", "adapter": "demo", `+basicTableRule+`}
	]}`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	rule := registry.Match("999-12345678")
	if rule == nil || rule.Code != "888" {
		t.Fatalf("别名匹配失败：%+v", rule)
	}
}

func TestInvalidEntriesAreSkipped(t *testing.T) {
	path := writeRules(t, `{"airlines": [
		{"code": "888", "adapter": "unknown", `+basicTableRule+`},
		{"name": "没有代码"},
		{"code": "777", "adapter": "demo", "extract": {"type": "json"}},
		{"code": "666", "name": "正常", "adapter": "demo", `+basicTableRule+`}
	]}`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(registry.Rules) != 1 || registry.Rules[0].Code != "666" {
		t.Fatalf("有效规则 = %+v", registry.Rules)
	}
	if len(registry.Warnings) != 3 {
		t.Fatalf("告警数 = %d：%v", len(registry.Warnings), registry.Warnings)
	}
}

func TestMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("应报文件不存在，实际：%v", err)
	}
}

func TestBadJSON(t *testing.T) {
	path := writeRules(t, "{oops")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "不是合法 JSON") {
		t.Fatalf("应报 JSON 非法，实际：%v", err)
	}
}

func TestDuplicateCodes(t *testing.T) {
	path := writeRules(t, `{"airlines": [
		{"code": "888", "name": "甲", "adapter": "demo", `+basicTableRule+`},
		{"code": "888", "name": "乙", "adapter": "demo", `+basicTableRule+`}
	]}`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if got := registry.Match("888-12345678").Name; got != "甲" {
		t.Fatalf("重复代码应保留第一条，实际 %q", got)
	}
	found := false
	for _, warning := range registry.Warnings {
		if strings.Contains(warning, "重复") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少重复代码告警：%v", registry.Warnings)
	}
}

func TestBareArrayPayload(t *testing.T) {
	path := writeRules(t, `[{"code": "888", "adapter": "demo", `+basicTableRule+`}]`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(registry.Rules) != 1 {
		t.Fatalf("规则数 = %d", len(registry.Rules))
	}
}

func TestUTF8BOM(t *testing.T) {
	path := writeRules(t, "\ufeff"+`{"airlines": [{"code": "888", "adapter": "demo", `+basicTableRule+`}]}`)
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(registry.Rules) != 1 {
		t.Fatalf("规则数 = %d", len(registry.Rules))
	}
}
