// Package timestr 把航司页面上的时间文本规范成 "YYYY-MM-DD HH:MM"，
// 对应 Python 版 app/parsers.py 的 normalize_datetime。
//
// Python 版用 strptime 的格式串，Go 不支持，这里改成固定顺序的 Go 布局表；
// 无年份的写法沿用 Python 的「补当前年份，若明显早于现在则视为明年」策略。
package timestr

import (
	"regexp"
	"strings"
	"time"
)

// defaultLayouts 覆盖常见航司/货站页面的时间写法，顺序与 Python 版一致。
var defaultLayouts = []string{
	"2006-01-02T15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006/01/02 15:04:05",
	"2006/01/02 15:04",
	"2006.01.02 15:04",
	"02/01/2006 15:04:05",
	"02/01/2006 15:04",
	"02-01-2006 15:04:05",
	"02-01-2006 15:04",
	"01/02/2006 15:04",
	"01/02/2006 03:04 PM",
	"02.01.2006 15:04",
	"02-Jan-2006 15:04",
	"02Jan2006 15:04",
	"02 Jan 2006 15:04",
	"02Jan2006 15:04:05",
	"02 Jan 2006 15:04:05",
	"02Jan 15:04",
	"02 Jan 15:04",
	"Jan 02, 2006 15:04",
	"Jan 02 2006 15:04",
	"200601021504",
	"15:04",
}

// isoLayouts 对应 Python 的 _ISO_RE 分支。
var isoLayouts = []string{
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02T15:04Z07:00",
	"2006-01-02T15:04:05",
	"2006-01-02T15:04",
}

var (
	timeOnlyPattern = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
	chinesePattern  = regexp.MustCompile(`(\d{4})\s*年\s*(\d{1,2})\s*月\s*(\d{1,2})\s*日\s*(\d{1,2})\s*[:：]\s*(\d{2})`)
	isoPattern      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(:\d{2})?([+-]\d{2}:?\d{2}|Z)?$`)
	trailingZone    = regexp.MustCompile(`\s*(UTC|GMT|LOCAL|当地时间)\s*$`)
	monthAbbr       = regexp.MustCompile(`(?i)\b(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)\b`)
)

// Clean 折叠空白（含全角空格）并去除首尾空白。
func Clean(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// Normalize 把时间文本规范成 "YYYY-MM-DD HH:MM"。
//
// 返回 (展示文本, 解析结果)；无法识别时展示文本为原文、时间为 nil。
func Normalize(value string, extraLayouts []string, now time.Time) (string, *time.Time) {
	text := Clean(value)
	if text == "" {
		return "", nil
	}

	if match := timeOnlyPattern.FindStringSubmatch(text); match != nil {
		hour := atoi(match[1])
		minute := atoi(match[2])
		if hour >= 0 && hour < 24 && minute >= 0 && minute < 60 {
			parsed := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
			return format(parsed), &parsed
		}
	}

	if match := chinesePattern.FindStringSubmatch(text); match != nil {
		parsed := time.Date(
			atoi(match[1]), time.Month(atoi(match[2])), atoi(match[3]),
			atoi(match[4]), atoi(match[5]), 0, 0, now.Location(),
		)
		if valid(parsed) {
			return format(parsed), &parsed
		}
	}

	candidate := strings.ToUpper(text)
	candidate = strings.ReplaceAll(candidate, ",", " ")
	candidate = strings.ReplaceAll(candidate, "，", " ")
	candidate = trailingZone.ReplaceAllString(candidate, "")
	candidate = Clean(candidate)

	if isoPattern.MatchString(candidate) {
		target := strings.ReplaceAll(candidate, " ", "T")
		target = strings.ReplaceAll(target, "Z", "+00:00")
		for _, layout := range isoLayouts {
			if parsed, err := time.ParseInLocation(layout, target, now.Location()); err == nil {
				// 保留页面所示当地时间，不做时区换算
				local := time.Date(parsed.Year(), parsed.Month(), parsed.Day(),
					parsed.Hour(), parsed.Minute(), 0, 0, now.Location())
				return format(local), &local
			}
		}
	}

	layouts := make([]string, 0, len(defaultLayouts)+len(extraLayouts))
	layouts = append(layouts, defaultLayouts...)
	layouts = append(layouts, extraLayouts...)

	for _, layout := range layouts {
		if strings.Contains(layout, "2006") {
			if parsed, ok := tryParse(candidate, layout, now); ok {
				return format(parsed), &parsed
			}
			continue
		}
		// 无年份：先补当前年份，再判断是否跨年
		probe := itoa(now.Year()) + " " + candidate
		parsed, ok := tryParse(probe, "2006 "+layout, now)
		if !ok {
			continue
		}
		if parsed.Before(now.AddDate(0, 0, -180)) {
			if shifted := parsed.AddDate(1, 0, 0); valid(shifted) {
				parsed = shifted
			}
		}
		if parsed.Year() < 1900 {
			continue
		}
		return format(parsed), &parsed
	}

	return text, nil
}

func tryParse(candidate, layout string, now time.Time) (time.Time, bool) {
	target := candidate
	if strings.Contains(layout, "Jan") {
		target = titleMonths(candidate)
	}
	parsed, err := time.ParseInLocation(layout, target, now.Location())
	if err != nil {
		return time.Time{}, false
	}
	if parsed.Year() < 1900 {
		return time.Time{}, false
	}
	return parsed, true
}

func titleMonths(text string) string {
	return monthAbbr.ReplaceAllStringFunc(text, func(match string) string {
		lower := strings.ToLower(match)
		return strings.ToUpper(lower[:1]) + lower[1:]
	})
}

func valid(value time.Time) bool {
	return value.Year() >= 1900
}

func format(value time.Time) string {
	return value.Format("2006-01-02 15:04")
}

func atoi(text string) int {
	result := 0
	for _, char := range text {
		if char < '0' || char > '9' {
			return result
		}
		result = result*10 + int(char-'0')
	}
	return result
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 6)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// ParseLayouts 把配置里 strptime 风格的格式串（如 %Y-%m-%d %H:%M）转成 Go 布局；
// 已经是 Go 布局（含 2006）的原样返回。
func ParseLayouts(values []string) []string {
	layouts := make([]string, 0, len(values))
	for _, value := range values {
		text := strings.TrimSpace(value)
		if text == "" {
			continue
		}
		if !strings.Contains(text, "%") {
			layouts = append(layouts, text)
			continue
		}
		layouts = append(layouts, strptimeToLayout(text))
	}
	return layouts
}

var strptimeTokens = []struct {
	token  string
	layout string
}{
	{"%Y", "2006"}, {"%y", "06"}, {"%m", "01"}, {"%d", "02"},
	{"%H", "15"}, {"%I", "03"}, {"%M", "04"}, {"%S", "05"},
	{"%b", "Jan"}, {"%B", "January"}, {"%p", "PM"}, {"%e", "2"},
}

func strptimeToLayout(text string) string {
	result := text
	for _, item := range strptimeTokens {
		result = strings.ReplaceAll(result, item.token, item.layout)
	}
	return result
}
