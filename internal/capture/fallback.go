package capture

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/go-rod/rod/lib/proto"

	"arrivaltracker/internal/adapters"
)

// 兜底证据图：航司实时页面截图失败时，把已经取到的分批数据
// 渲染成一个本地证据页再截图，保证企微通知永远带得上图。
//
// 为什么不重试实时页面：截图失败的原因（站点改版、风控、代理抖动、
// SPA 渲染不出结果）在当次通知的预算内基本不会自愈；而分批数据本身
// 已经从航司接口成功取到（分批事件就是用它判出来的），渲染成图比
// 「没有图只有一行（自动截图失败）」有用得多。图上明确标注生成方式，
// 不冒充航司页面。

// Evidence 兜底证据页的数据。
type Evidence struct {
	AWB         string // 提单号
	Airline     string // 航司名称
	Status      string // 整票状态
	SourceURL   string // 航司来源页地址
	GeneratedAt string // 生成时间
	Reason      string // 为什么用了兜底（原截图失败的简短原因）
	Batches     []EvidenceBatch
	Milestones  []EvidenceMilestone
}

// EvidenceBatch 一个分批。
type EvidenceBatch struct {
	Label       string // 第X批 / 1/2
	Flight      string // 航班号
	Route       string // ICN → YYZ
	Pieces      string // 84件
	Departure   string // 起飞时间
	Arrival     string // 到达时间
	Kind        string // 实际/预计/计划
	Status      string // 该批状态
	FetchedAt   string // 数据抓取时间
}

// EvidenceMilestone 一条里程碑。
type EvidenceMilestone struct {
	Time    string
	Station string
	Flight  string
	Event   string
}

// RenderEvidence 渲染兜底证据页并截图。
func (c *Capturer) RenderEvidence(ctx context.Context, ev *Evidence) (*Result, error) {
	if c == nil || c.settings == nil || !c.settings.CaptureEnabled {
		return nil, fmt.Errorf("截图未启用")
	}
	if ev == nil || strings.TrimSpace(ev.AWB) == "" {
		return nil, fmt.Errorf("兜底证据缺少提单号")
	}
	if _, err := adapters.BrowserBinaryFor(c.settings); err != nil {
		return nil, err
	}

	// 兜底页是本地渲染，不依赖网络：给个短超时即可
	page, err := c.newPage(ctx, nil, c.settings.CaptureHeadless, c.timeout(nil))
	if err != nil {
		return nil, err
	}
	defer func() { _ = page.Close() }()

	if err := page.Navigate("about:blank"); err != nil {
		return nil, fmt.Errorf("初始化兜底证据页失败：%s", shortError(err))
	}
	if err := page.SetDocumentContent(evidenceHTML(ev)); err != nil {
		return nil, fmt.Errorf("写入兜底证据页失败：%s", shortError(err))
	}
	// 字体与排版落定后再截
	_ = page.Timeout(5 * time.Second).WaitLoad()
	sleep(page.GetContext(), 300*time.Millisecond)

	// 按内容卡片实际尺寸收紧视口，避免整张图下面一大块空白
	// （scrollWidth/scrollHeight 会吃到视口本身的大小，量卡片才是内容真实尺寸）
	if sized, sizeErr := page.Eval(`() => {
		const card = document.querySelector('.card');
		if (!card) return { w: 0, h: 0 };
		const rect = card.getBoundingClientRect();
		return { w: Math.ceil(rect.right + 24), h: Math.ceil(rect.bottom + 24) };
	}`); sizeErr == nil && sized != nil {
		width := int(sized.Value.Get("w").Int())
		height := int(sized.Value.Get("h").Int())
		if width > 0 && height > 0 {
			if width > 1600 {
				width = 1600
			}
			if height > 4000 {
				height = 4000
			}
			_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
				Width: width, Height: height, DeviceScaleFactor: 1, Mobile: false,
			})
			sleep(page.GetContext(), 200*time.Millisecond)
		}
	}

	quality := 85
	data, err := page.Screenshot(true, &proto.PageCaptureScreenshot{
		Format:  proto.PageCaptureScreenshotFormatJpeg,
		Quality: &quality,
	})
	if err != nil {
		return nil, fmt.Errorf("兜底证据截图失败：%s", shortError(err))
	}
	compressed, width, height, err := compressJPEG(data, 2<<20)
	if err != nil {
		return nil, err
	}
	path, err := c.writeFile(ev.AWB, compressed)
	if err != nil {
		return nil, err
	}
	return &Result{
		Path:        path,
		ContentType: "image/jpeg",
		Width:       width,
		Height:      height,
		Bytes:       len(compressed),
	}, nil
}

// evidenceHTML 拼兜底证据页。样式保持和企微图片尺寸友好：900px 宽、内容自适应高。
func evidenceHTML(ev *Evidence) string {
	var body strings.Builder
	body.WriteString(`<div class="card">`)
	body.WriteString(`<div class="title">` + esc(ev.AWB) + ` 分批落地` + `</div>`)
	if ev.Airline != "" {
		body.WriteString(`<div class="subtitle">航司：` + esc(ev.Airline) + `</div>`)
	}
	if ev.Status != "" {
		body.WriteString(`<div class="subtitle">整票状态：` + esc(ev.Status) + `</div>`)
	}

	if len(ev.Batches) > 0 {
		body.WriteString(`<table><thead><tr><th>批次</th><th>航班</th><th>航线</th><th>件数</th><th>起飞</th><th>到达</th></tr></thead><tbody>`)
		for _, batch := range ev.Batches {
			kind := ""
			if batch.Kind != "" {
				kind = batch.Kind + " "
			}
			arrival := batch.Arrival
			if arrival == "" {
				arrival = "待更新"
			}
			pieces := batch.Pieces
			if pieces == "" {
				pieces = "待确认"
			}
			flight := batch.Flight
			if flight == "" {
				flight = "-"
			}
			route := batch.Route
			if route == "" {
				route = "-"
			}
			body.WriteString(`<tr>`)
			body.WriteString(`<td>` + esc(batch.Label) + `</td>`)
			body.WriteString(`<td>` + esc(flight) + `</td>`)
			body.WriteString(`<td>` + esc(route) + `</td>`)
			body.WriteString(`<td>` + esc(pieces) + `</td>`)
			body.WriteString(`<td>` + esc(batch.Departure) + `</td>`)
			body.WriteString(`<td class="strong">` + esc(kind) + esc(arrival) + `</td>`)
			body.WriteString(`</tr>`)
		}
		body.WriteString(`</tbody></table>`)
	} else if ev.Status != "" {
		body.WriteString(`<div class="subtitle">` + esc(ev.Status) + `</div>`)
	}

	if len(ev.Milestones) > 0 {
		body.WriteString(`<div class="section">运输事件</div><table class="ms"><tbody>`)
		for _, item := range ev.Milestones {
			prefix := item.Time
			if item.Station != "" {
				prefix += " " + item.Station
			}
			if item.Flight != "" {
				prefix += " " + item.Flight
			}
			body.WriteString(`<tr><td class="mono">` + esc(prefix) + `</td><td>` + esc(item.Event) + `</td></tr>`)
		}
		body.WriteString(`</tbody></table>`)
	}

	body.WriteString(`<div class="foot">`)
	if ev.Reason != "" {
		body.WriteString(`<div class="warn">实时页面截图失败（` + esc(ev.Reason) + `）。本图由已从航司接口取回的数据生成，非航司页面截图。</div>`)
	} else {
		body.WriteString(`<div class="warn">本图由已从航司接口取回的数据生成，非航司页面截图。</div>`)
	}
	if ev.SourceURL != "" {
		body.WriteString(`<div>来源：` + esc(ev.SourceURL) + `</div>`)
	}
	if ev.GeneratedAt != "" {
		body.WriteString(`<div>生成时间：` + esc(ev.GeneratedAt) + `</div>`)
	}
	body.WriteString(`</div></div>`)

	return `<!DOCTYPE html><html><head><meta charset="utf-8"><style>
	* { box-sizing: border-box; }
	body { margin: 0; padding: 24px; background: #f2f4f8;
	       font-family: "Microsoft YaHei", "PingFang SC", "Segoe UI", sans-serif; }
	.card { background: #fff; border-radius: 10px; padding: 22px 26px;
	        box-shadow: 0 1px 4px rgba(0,0,0,.12); width: 860px; }
	.title { font-size: 24px; font-weight: 700; color: #1a2333; margin-bottom: 8px; }
	.subtitle { font-size: 14px; color: #45506b; margin-top: 2px; }
	table { border-collapse: collapse; width: 100%; margin-top: 14px; font-size: 14px; }
	th, td { border: 1px solid #dde3ee; padding: 8px 10px; text-align: left; }
	th { background: #eef2f9; color: #24304d; }
	td.strong { font-weight: 700; color: #0b3ba0; }
	.mono { white-space: nowrap; color: #24304d; }
	.section { margin-top: 18px; font-size: 15px; font-weight: 700; color: #1a2333; }
	.ms td { border: none; border-bottom: 1px dashed #e3e8f2; padding: 5px 10px 5px 0; vertical-align: top; }
	.foot { margin-top: 18px; font-size: 12px; color: #6b7590; line-height: 1.6;
	        border-top: 1px solid #e3e8f2; padding-top: 10px; word-break: break-all; }
	.warn { color: #a05a00; font-weight: 600; }
	</style></head><body>` + body.String() + `</body></html>`
}

// esc HTML 转义，防数据里的字符破坏页面。
func esc(text string) string {
	return html.EscapeString(strings.TrimSpace(text))
}
