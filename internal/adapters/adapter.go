// Package adapters 实现各航司追踪页的抓取适配器。
//
// 适配器只负责把页面（或接口返回）取回来；解析规则由 config/airlines.json
// 的 extract 决定，个别站点（分批运单、纯 JSON 接口）由适配器直接给出
// 已规范化的记录（FetchResult.Records）。
package adapters

import (
	"context"
	"fmt"

	"arrivaltracker/internal/rules"
)

// FetchResult 一次抓取的结果。
//
// Records 用于「一趟航班一行」的适配器（如分批运单）：适配器直接给出已经
// 规范化的字段字典列表，抓取编排层就直接采用，不再走 HTML 解析。
// 普通适配器留空，仍按 extract 规则解析 HTML。
type FetchResult struct {
	HTML       string
	URL        string
	StatusCode int
	Records    []map[string]any
}

// Adapter 抓取适配器接口。
type Adapter interface {
	Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error)
}

// AdapterError 抓取阶段的可预期失败（网络、状态码、配置等）。
type AdapterError struct {
	Message string
}

func (e *AdapterError) Error() string {
	return e.Message
}

// Errorf 构造可预期的适配器错误。
func Errorf(format string, args ...any) error {
	return &AdapterError{Message: fmt.Sprintf(format, args...)}
}

// IsAdapterError 判断是否属于可预期的适配器错误。
func IsAdapterError(err error) bool {
	_, ok := err.(*AdapterError)
	return ok
}

// Render 替换 URL/参数里的 {awb} {code} {serial} 占位符。
func Render(template string, rule *rules.Rule, awb string) string {
	serial := ""
	if index := indexByte(awb, '-'); index >= 0 {
		serial = awb[index+1:]
	} else if len(awb) > 3 {
		serial = awb[3:]
	}
	result := template
	result = replaceAll(result, "{awb}", awb)
	result = replaceAll(result, "{code}", rule.Code)
	result = replaceAll(result, "{serial}", serial)
	return result
}

// RenderValue 递归替换任意 JSON 结构里的占位符。
func RenderValue(value any, rule *rules.Rule, awb string) any {
	switch typed := value.(type) {
	case string:
		return Render(typed, rule, awb)
	case map[string]any:
		rendered := make(map[string]any, len(typed))
		for key, item := range typed {
			rendered[key] = RenderValue(item, rule, awb)
		}
		return rendered
	case []any:
		rendered := make([]any, 0, len(typed))
		for _, item := range typed {
			rendered = append(rendered, RenderValue(item, rule, awb))
		}
		return rendered
	}
	return value
}

func indexByte(text string, target byte) int {
	for index := 0; index < len(text); index++ {
		if text[index] == target {
			return index
		}
	}
	return -1
}

func replaceAll(text, old, replacement string) string {
	if old == "" {
		return text
	}
	for {
		index := indexOf(text, old)
		if index < 0 {
			return text
		}
		text = text[:index] + replacement + text[index+len(old):]
	}
}

func indexOf(text, target string) int {
	if len(target) == 0 || len(target) > len(text) {
		return -1
	}
	for index := 0; index+len(target) <= len(text); index++ {
		if text[index:index+len(target)] == target {
			return index
		}
	}
	return -1
}
