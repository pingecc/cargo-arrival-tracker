package adapters

// 手动联调探针：用真实浏览器打开新西兰航空货运追踪页，把 Booking information 表、
// 每个航段（Recorded history）的正文行，以及页面自己发的 cargoMultiTrack 响应
// 原样落盘到 .tmp_airnz_probe/，用来核对分批/多段票的真实页面结构。
//
// 运行：AIRNZ_MANUAL_TEST=1 AIRNZ_AWBS=086-60431943,086-60431954 \
//
//	go test ./internal/adapters -run TestManualAirNZProbe -v -count=1
//
// 依赖外网 + Chrome，普通 CI 不跑（文件名带 manual）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

type airNZProbeSegment struct {
	Label string  `json:"label"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

type airNZProbePayload struct {
	Bookings [][]string          `json:"bookings"`
	Lines    []string            `json:"lines"`
	Segments []airNZProbeSegment `json:"segments"`
}

func airNZProbeRead(page *rod.Page) (airNZProbePayload, error) {
	var payload airNZProbePayload
	value, err := page.Eval(airNZExtractJS)
	if err != nil {
		return payload, err
	}
	encoded, err := json.Marshal(value.Value)
	if err != nil {
		return payload, err
	}
	err = json.Unmarshal(encoded, &payload)
	return payload, err
}

func airNZProbeText(page *rod.Page) string {
	value, err := page.Eval(`() => (document.body && document.body.innerText) || ''`)
	if err != nil {
		return ""
	}
	return value.Value.Str()
}

func airNZProbeExcerpt(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

func TestManualAirNZProbe(t *testing.T) {
	if os.Getenv("AIRNZ_MANUAL_TEST") == "" {
		t.Skip("设置 AIRNZ_MANUAL_TEST=1 才运行真实站点探针")
	}
	raw := strings.TrimSpace(os.Getenv("AIRNZ_AWBS"))
	if raw == "" {
		raw = "086-60431943"
	}
	awbs := strings.Split(raw, ",")
	for index := range awbs {
		awbs[index] = strings.TrimSpace(awbs[index])
	}

	binary, err := browserBinary()
	if err != nil {
		t.Fatalf("找不到浏览器：%v", err)
	}
	outDir := filepath.Join("..", "..", ".tmp_airnz_probe")
	profile := filepath.Join(outDir, "profile")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建输出目录失败：%v", err)
	}

	browser, controller, err := launchChrome(binary, profile, false, "")
	if err != nil {
		t.Fatalf("启动浏览器失败：%v", err)
	}
	defer func() {
		_ = browser.Close()
		if controller != nil {
			controller.Kill()
		}
	}()

	// 抓页面自己发的 cargoMultiTrack 响应（分批/多段结构以这里为准）。
	var mu sync.Mutex
	apiBodies := map[string][]string{}

	for _, awb := range awbs {
		func() {
			page, err := browser.Page(proto.TargetCreateTarget{})
			if err != nil {
				t.Errorf("%s 打开页面失败：%v", awb, err)
				return
			}
			defer func() { _ = page.Close() }()
			page = page.Timeout(60 * time.Second)
			if err := (proto.NetworkEnable{}).Call(page); err == nil {
				go page.EachEvent(func(event *proto.NetworkResponseReceived) {
					if !strings.Contains(event.Response.URL, "cargoMultiTrack") {
						return
					}
					body, err := (proto.NetworkGetResponseBody{RequestID: event.RequestID}).Call(page)
					if err != nil {
						return
					}
					mu.Lock()
					apiBodies[event.Response.URL] = append(apiBodies[event.Response.URL], body.Body)
					mu.Unlock()
				})()
			}

			if err := page.Navigate("https://www.airnewzealandcargo.com/self-service/widget?locale=en-NZ"); err == nil {
				_ = page.WaitLoad()
				time.Sleep(1500 * time.Millisecond)
			}
			target := fmt.Sprintf("%s?awb=%s", AirNZTrackingUI, awb)
			if err := page.Navigate(target); err != nil {
				t.Errorf("%s 导航失败：%v", awb, err)
				return
			}
			_ = page.WaitLoad()

			deadline := time.Now().Add(30 * time.Second)
			for {
				text := airNZProbeText(page)
				if strings.Contains(text, "Booking information") && strings.Contains(text, "Recorded history") {
					break
				}
				if strings.Contains(text, "Human Verification") || strings.Contains(text, "Request blocked") {
					t.Errorf("%s 被 WAF 拦截", awb)
					return
				}
				if time.Now().After(deadline) {
					t.Errorf("%s 等待结果超时，当前页面：%s", awb, airNZProbeExcerpt(text, 300))
					return
				}
				time.Sleep(800 * time.Millisecond)
			}
			time.Sleep(1500 * time.Millisecond)

			dump := func(name string) {
				payload, err := airNZProbeRead(page)
				if err != nil {
					t.Logf("%s %s 读取失败：%v", awb, name, err)
					return
				}
				data := map[string]any{
					"awb":      awb,
					"step":     name,
					"bookings": payload.Bookings,
					"lines":    payload.Lines,
					"segments": payload.Segments,
				}
				encoded, _ := json.MarshalIndent(data, "", "  ")
				file := filepath.Join(outDir, fmt.Sprintf("%s-%s.json", awb, name))
				if err := os.WriteFile(file, encoded, 0o644); err != nil {
					t.Logf("%s 写文件失败：%v", awb, err)
					return
				}
				t.Logf("%s %s -> %s（bookings=%d lines=%d segments=%d）", awb, name, file,
					len(payload.Bookings), len(payload.Lines), len(payload.Segments))
			}

			dump("00-default")

			// 逐段切换 + 按 DOM 口径汇总一遍：验证「切得动」且落地取第二段。
			var allEvents []airNZEvent
			seenEvent := map[string]bool{}
			collect := func(payload airNZProbePayload, segment int) {
				for _, event := range airNZParseEvents(payload.Lines) {
					key := event.Label + "|" + event.Time + "|" + event.Station
					if seenEvent[key] {
						continue
					}
					seenEvent[key] = true
					event.Segment = segment
					allEvents = append(allEvents, event)
				}
			}
			first, err := airNZProbeRead(page)
			if err != nil {
				t.Errorf("%s 读取结果失败：%v", awb, err)
				return
			}
			collect(first, 0)

			tabCount := 0
			if value, err := page.Eval(airNZTabCountJS); err == nil {
				tabCount = int(value.Value.Num())
			}
			for index := 1; index < tabCount; index++ {
				label := airNZSelectSegment(page, index)
				if label == "" {
					t.Logf("%s 段 %d 切换失败", awb, index)
					continue
				}
				if payload, err := airNZProbeRead(page); err == nil {
					collect(payload, index)
				}
				dump(fmt.Sprintf("%02d-after-%s", index, strings.ReplaceAll(label, "/", "_")))
			}
			if records := airNZBuildRecords(first.Bookings, allEvents, first.Lines); len(records) > 0 {
				t.Logf("%s DOM 口径记录：%v", awb, summaryOf(records[0]))
			}

			mu.Lock()
			api := map[string][]string{}
			for key, value := range apiBodies {
				api[key] = append([]string{}, value...)
			}
			mu.Unlock()
			if len(api) > 0 {
				encoded, _ := json.MarshalIndent(api, "", "  ")
				_ = os.WriteFile(filepath.Join(outDir, awb+"-api.json"), encoded, 0o644)
				t.Logf("%s 抓到 %d 个接口响应", awb, len(api))
			}
		}()
	}
}
