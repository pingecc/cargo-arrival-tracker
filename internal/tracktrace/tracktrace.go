// Package tracktrace 用 track-trace.com 识别运单号归属的航司（未配置前缀时的兜底）。
//
// https://www.track-trace.com/aircargo 本身不存轨迹数据，它是一个「路由器」：
// 提交运单号后按前缀识别出承运航司，再把该航司自己的追踪页嵌进 iframe
// （多数航司禁止 iframe，于是给出一个带参数的直链）。
//
// 所以这里只用它做两件事：
//  1. 识别 932-78904291 这类未配置前缀属于哪家航司；
//  2. 顺带取出该航司的查询直链，方便用户手动核对。
//
// 真正的落地时间仍要逐家适配航司自己的网站。
package tracktrace

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/config"
)

const (
	Base      = "https://www.track-trace.com"
	SubmitURL = Base + "/aircargo"
)

var (
	originPattern = regexp.MustCompile(`(?i)Origin:\s*(.{2,60}?)\(([^)]+)\)`)
	formPattern   = regexp.MustCompile(`(?is)<form\b([^>]*)>(.*?)</form>`)
	actionPattern = regexp.MustCompile(`(?i)action="([^"]+)"`)
	inputPattern  = regexp.MustCompile(`name="([^"]+)"\s+value="([^"]*)"`)
	tagPattern    = regexp.MustCompile(`(?is)<[^>]+>`)
	scriptPattern = regexp.MustCompile(`(?is)<script.*?</script>`)
	stylePattern  = regexp.MustCompile(`(?is)<style.*?</style>`)
	spacePattern  = regexp.MustCompile(`\s+`)
)

// Hint track-trace 给出的航司识别结果。
type Hint struct {
	AWB  string
	Name string
	Code string
	URL  string
}

// Describe 生成给用户看的中文提示。
func (h *Hint) Describe() string {
	text := "该运单归属 " + h.Name
	if h.Code != "" {
		text += "（" + h.Code + "）"
	}
	text += "，暂未适配其追踪网站"
	if h.URL != "" {
		text += "，可先手动核查：" + h.URL
	}
	return text
}

func plainText(pageHTML string) string {
	text := scriptPattern.ReplaceAllString(pageHTML, " ")
	text = stylePattern.ReplaceAllString(text, " ")
	text = tagPattern.ReplaceAllString(text, " ")
	return spacePattern.ReplaceAllString(text, " ")
}

// ParseResult 从 track-trace 的结果页解析出航司名称、代码与直链。
func ParseResult(pageHTML, awbNumber string) *Hint {
	if strings.TrimSpace(pageHTML) == "" {
		return nil
	}

	name, code := "", ""
	if match := originPattern.FindStringSubmatch(plainText(pageHTML)); match != nil {
		name = strings.Join(strings.Fields(match[1]), " ")
		code = strings.TrimSpace(match[2])
	}
	if name == "" {
		return nil
	}

	target := ""
	for _, form := range formPattern.FindAllStringSubmatch(pageHTML, -1) {
		attributes, inner := form[1], form[2]
		if !strings.Contains(strings.ToLower(attributes), "get") {
			continue
		}
		action := actionPattern.FindStringSubmatch(attributes)
		if action == nil {
			continue
		}
		params := url.Values{}
		for _, input := range inputPattern.FindAllStringSubmatch(inner, -1) {
			params.Set(input[1], input[2])
		}
		if len(params) > 0 {
			target = action[1] + "?" + params.Encode()
		} else {
			target = action[1]
		}
		break
	}

	return &Hint{AWB: awbNumber, Name: name, Code: code, URL: target}
}

// Resolver 调用 track-trace 提交运单号并解析结果（失败不影响主流程）。
type Resolver struct {
	once   sync.Once
	client *adapters.SharedClient
}

// Default 返回进程级解析器。
func Default() *Resolver {
	return &Resolver{}
}

func (r *Resolver) getClient() *adapters.SharedClient {
	r.once.Do(func() {
		timeout := 10 * time.Second
		if configured := config.Get().FetchTimeout; configured > 0 && configured < 10 {
			timeout = time.Duration(configured * float64(time.Second))
		}
		r.client = adapters.NewSharedClient(timeout, DefaultHeaders())
	})
	return r.client
}

// DefaultHeaders 与 Python 版一致的请求头。
func DefaultHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      adapters.DefaultUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
		"Referer":         SubmitURL,
		"Origin":          Base,
	}
}

// Resolve 查询失败一律返回 nil，由调用方回退到默认提示。
func (r *Resolver) Resolve(ctx context.Context, awbNumber string) *Hint {
	defer func() {
		// 兜底：识别失败绝不能影响主查询
		_ = recover()
	}()

	client := r.getClient()
	form := url.Values{
		"number": {awbNumber},
		"config": {"207700"},
		"commit": {"Track"},
	}
	response, err := client.PostForm(ctx, SubmitURL, form, nil, 0)
	if err != nil {
		return nil
	}
	if response.Status >= 400 {
		return nil
	}
	return ParseResult(response.Text, awbNumber)
}
