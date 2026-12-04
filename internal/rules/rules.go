// Package rules 负责航司规则的加载、校验与运单号前缀匹配，对应 Python 版 app/airlines.py。
package rules

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/awb"
)

// SupportedAdapters 允许在规则里使用的适配器名称。
var SupportedAdapters = map[string]bool{
	"demo": true, "http": true, "playwright": true, "koreanair": true,
	"cathay": true, "chinaairlines": true, "evaair": true, "icargo": true,
	"aircanada":  true,
	"yunfreight": true, "cargojet": true, "xiamenair": true,
	"iagcargo": true, "westjet": true, "ceair": true, "csair": true,
	"pal": true, "airchina": true, "virgin": true, "turkish": true,
	"airnz": true, "awbhub": true, "ethiopian": true, "aircanada_portal": true,
}

// Rule 一条航司抓取规则。
type Rule struct {
	Code      string
	Name      string
	Adapter   string
	Enabled   bool
	Request   map[string]any
	Extract   map[string]any
	SourceURL string
	Aliases   []string
	// Capture 航司页面截图的采集配置（mode/steps/url/selector 等）；为空时默认 auto。
	Capture map[string]any
}

// Codes 该规则覆盖的全部航司代码（含别名）。
func (r *Rule) Codes() []string {
	return append([]string{r.Code}, r.Aliases...)
}

// Public 对外输出的规则摘要（/api/airlines 使用）。
func (r *Rule) Public() map[string]any {
	extractType := anyval.StringValue(r.Extract["type"], "regex")
	aliases := r.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	return map[string]any{
		"code":         r.Code,
		"name":         r.Name,
		"adapter":      r.Adapter,
		"enabled":      r.Enabled,
		"extract_type": extractType,
		"source_url":   r.SourceURL,
		"aliases":      aliases,
		"capture_mode": r.CaptureMode(),
	}
}

// CaptureMode 返回截图模式：steps / auto / off；未配置时为 auto。
func (r *Rule) CaptureMode() string {
	if r.Capture == nil {
		return "auto"
	}
	mode := strings.ToLower(strings.TrimSpace(anyval.AsString(r.Capture["mode"])))
	switch mode {
	case "steps", "auto", "off":
		return mode
	default:
		return "auto"
	}
}

// Registry 规则集合。
type Registry struct {
	Rules    []*Rule
	Warnings []string

	byCode map[string]*Rule
}

// NewRegistry 用已校验的规则构造注册表。
func NewRegistry(loaded []*Rule, warnings []string) *Registry {
	if warnings == nil {
		warnings = []string{}
	}
	registry := &Registry{Rules: loaded, Warnings: warnings, byCode: map[string]*Rule{}}
	for _, rule := range loaded {
		for _, code := range rule.Codes() {
			if _, exists := registry.byCode[code]; exists {
				registry.Warnings = append(registry.Warnings, "航司代码 "+code+" 重复，保留第一条规则")
				continue
			}
			registry.byCode[code] = rule
		}
	}
	return registry
}

// Load 从配置文件加载规则。
func Load(path string) (*Registry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("航司规则文件路径为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("航司规则文件不存在：%s", path)
		}
		return nil, fmt.Errorf("读取航司规则文件失败：%s（%v）", path, err)
	}

	text := strings.TrimPrefix(string(data), "\ufeff")
	var payload any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return nil, fmt.Errorf("航司规则文件不是合法 JSON：%s（%v）", path, err)
	}

	var entries []any
	switch typed := payload.(type) {
	case map[string]any:
		list, ok := typed["airlines"].([]any)
		if !ok {
			return nil, fmt.Errorf("航司规则文件应包含 airlines 数组")
		}
		entries = list
	case []any:
		entries = typed
	default:
		return nil, fmt.Errorf("航司规则文件应包含 airlines 数组")
	}

	loaded := make([]*Rule, 0, len(entries))
	warnings := make([]string, 0)
	for index, entry := range entries {
		rule, warning := validateEntry(entry, index)
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if rule != nil {
			loaded = append(loaded, rule)
		}
	}
	return NewRegistry(loaded, warnings), nil
}

func validateEntry(entry any, index int) (*Rule, string) {
	position := index + 1
	object, ok := entry.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("第 %d 条规则不是对象，已跳过", position)
	}
	code := strings.TrimSpace(anyval.AsString(object["code"]))
	if code == "" {
		return nil, fmt.Sprintf("第 %d 条规则缺少 code，已跳过", position)
	}
	name := strings.TrimSpace(anyval.AsString(object["name"]))
	if name == "" {
		name = code
	}
	adapter := strings.ToLower(strings.TrimSpace(anyval.StringValue(object["adapter"], "http")))
	if !SupportedAdapters[adapter] {
		return nil, fmt.Sprintf("航司 %s 的 adapter=%q 不支持（可用：%s），已跳过",
			code, adapter, strings.Join(sortedAdapters(), ", "))
	}
	extract := anyval.AsMap(object["extract"])
	extractType := anyval.StringValue(extract["type"], "")
	if extractType != "regex" && extractType != "table" {
		return nil, fmt.Sprintf("航司 %s 的 extract.type 必须是 regex 或 table，已跳过", code)
	}
	request := anyval.AsMap(object["request"])
	if raw, exists := object["request"]; exists && !anyval.IsEmpty(raw) {
		if _, isObject := raw.(map[string]any); !isObject {
			return nil, fmt.Sprintf("航司 %s 的 request 必须是对象，已跳过", code)
		}
	}
	capture := anyval.AsMap(object["capture"])
	if raw, exists := object["capture"]; exists && !anyval.IsEmpty(raw) {
		if _, isObject := raw.(map[string]any); !isObject {
			return nil, fmt.Sprintf("航司 %s 的 capture 必须是对象，已跳过", code)
		}
	}
	aliases := make([]string, 0)
	if raw, exists := object["aliases"]; exists && raw != nil {
		list, isList := raw.([]any)
		if !isList {
			return nil, fmt.Sprintf("航司 %s 的 aliases 必须是数组，已跳过", code)
		}
		for _, item := range list {
			text := strings.TrimSpace(anyval.AsString(item))
			if text != "" {
				aliases = append(aliases, text)
			}
		}
	}

	enabled := true
	if raw, exists := object["enabled"]; exists {
		enabled = anyval.Truthy(raw)
	}

	return &Rule{
		Code:      code,
		Name:      name,
		Adapter:   adapter,
		Enabled:   enabled,
		Request:   request,
		Extract:   extract,
		SourceURL: strings.TrimSpace(anyval.AsString(object["source_url"])),
		Aliases:   aliases,
		Capture:   capture,
	}, ""
}

func sortedAdapters() []string {
	names := make([]string, 0, len(SupportedAdapters))
	for name := range SupportedAdapters {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Match 按运单号前缀匹配规则；未配置或已停用时返回 nil。
func (r *Registry) Match(canonical string) *Rule {
	prefix := awb.Parse(canonical).Prefix
	if prefix == "" {
		return nil
	}
	rule := r.byCode[prefix]
	if rule != nil && !rule.Enabled {
		return nil
	}
	return rule
}

// Get 按航司代码取规则（不区分是否启用）。
func (r *Registry) Get(code string) *Rule {
	return r.byCode[strings.TrimSpace(code)]
}

// Codes 返回全部已注册的航司代码（排序）。
func (r *Registry) Codes() []string {
	names := make([]string, 0, len(r.byCode))
	for code := range r.byCode {
		names = append(names, code)
	}
	sort.Strings(names)
	return names
}

// PublicList 对外输出的规则列表。
func (r *Registry) PublicList() []map[string]any {
	items := make([]map[string]any, 0, len(r.Rules))
	for _, rule := range r.Rules {
		items = append(items, rule.Public())
	}
	return items
}
