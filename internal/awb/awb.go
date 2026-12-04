// Package awb 处理航空运单号（提单号）的清洗、校验与前缀拆分，对应 Python 版 app/awb.py。
package awb

import (
	"regexp"
	"strings"
	"unicode"
)

// 标准运单号：3 位航司代码 + 8 位序号，允许中间有一个 - 或空白。
// Python 用 (?<!\d)…(?!\d) 的环视，RE2 不支持，这里改为匹配后手工校验边界。
var pattern = regexp.MustCompile(`(\d{3})[\s\-]?(\d{8})`)

var fullmatch = regexp.MustCompile(`^(\d{3})[\s\-]?(\d{8})$`)

// AWB 拆分后的运单号。
type AWB struct {
	Raw       string
	Canonical string // 999-12345678 或清洗后的原始值
	Prefix    string // 999（无法识别时为空）
	Serial    string // 12345678
}

// IsStandard 是否为标准 11 位运单号。
func (a AWB) IsStandard() bool {
	return len(a.Canonical) == 12 && a.Canonical[3] == '-'
}

// fullwidth 全角字符 -> 半角（从中文文档复制时常见）。
var fullwidth = map[rune]rune{
	'０': '0', '１': '1', '２': '2', '３': '3', '４': '4',
	'５': '5', '６': '6', '７': '7', '８': '8', '９': '9',
	'－': '-', '　': ' ',
}

func translate(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	for _, char := range text {
		if mapped, ok := fullwidth[char]; ok {
			builder.WriteRune(mapped)
			continue
		}
		builder.WriteRune(char)
	}
	return builder.String()
}

// Canonicalize 把用户输入 / Excel 单元格清洗成规范运单号。
//
// 支持 999-12345678、99912345678、"AWB: 999 12345678" 等写法；
// 非 11 位数字串原样保留（去分隔符、转大写），无法识别时返回空串。
func Canonicalize(raw string) string {
	text := strings.TrimSpace(translate(raw))
	if text == "" {
		return ""
	}

	runes := []rune(text)
	for _, match := range pattern.FindAllStringSubmatchIndex(text, -1) {
		start, end := match[0], match[1]
		if hasDigitBefore(runes, start) || hasDigitAfter(text, end) {
			continue
		}
		return text[match[2]:match[3]] + "-" + text[match[4]:match[5]]
	}

	compact := compactASCII(text)
	if len(compact) == 11 && isAllDigits(compact) {
		return compact[:3] + "-" + compact[3:]
	}
	return compact
}

func hasDigitBefore(runes []rune, byteIndex int) bool {
	// byteIndex 是字节偏移；找出它对应的字符处，再检查前一个字符。
	position := 0
	for index, char := range runes {
		width := len(string(char))
		if position == byteIndex {
			if index == 0 {
				return false
			}
			return unicode.IsDigit(runes[index-1])
		}
		position += width
	}
	return false
}

func hasDigitAfter(text string, byteIndex int) bool {
	runes := []rune(text[byteIndex:])
	if len(runes) == 0 {
		return false
	}
	return unicode.IsDigit(runes[0])
}

func compactASCII(text string) string {
	var builder strings.Builder
	for _, char := range text {
		if char >= '0' && char <= '9' {
			builder.WriteRune(char)
			continue
		}
		if char >= 'a' && char <= 'z' {
			builder.WriteRune(unicode.ToUpper(char))
			continue
		}
		if char >= 'A' && char <= 'Z' {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

func isAllDigits(text string) bool {
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return len(text) > 0
}

// Parse 拆分运单号；无法识别时 Prefix/Serial 为空。
func Parse(raw string) AWB {
	canonical := Canonicalize(raw)
	if fullmatch.MatchString(canonical) {
		return AWB{Raw: raw, Canonical: canonical, Prefix: canonical[:3], Serial: canonical[4:]}
	}
	return AWB{Raw: raw, Canonical: canonical}
}

// IsValid 是否为标准 11 位运单号。
func IsValid(canonical string) bool {
	return fullmatch.MatchString(canonical)
}
