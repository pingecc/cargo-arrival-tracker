package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/rules"
)

// rejectingCapturer 模拟「航司拒绝自动化会话」（如大韩的 ESC401）：截图必然失败。
type rejectingCapturer struct {
	mu            sync.Mutex
	evidenceCalls int
	evidencePath  string
}

func (c *rejectingCapturer) Capture(_ context.Context, _ capture.Request) (*capture.Result, error) {
	return nil, errors.New("页面出现「ESC401」，说明航司拒绝了这次查询（不是结果页），已跳过截图")
}

func (c *rejectingCapturer) RenderEvidence(_ context.Context, _ *capture.Evidence) (*capture.Result, error) {
	c.mu.Lock()
	c.evidenceCalls++
	c.mu.Unlock()
	return &capture.Result{Path: c.evidencePath, ContentType: "image/jpeg", Width: 10, Height: 10, Bytes: 100}, nil
}

func (c *rejectingCapturer) Available() (bool, error) { return true, nil }
func (c *rejectingCapturer) Close()                   {}

func (c *rejectingCapturer) evidenceCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.evidenceCalls
}

// sourceURLQueryer 返回一条分批结果，航司规则带来源链接。
type sourceURLQueryer struct{}

func (sourceURLQueryer) Query(_ context.Context, _ string) []model.Result {
	return []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}
}
func (q sourceURLQueryer) QueryManual(ctx context.Context, raw string, _ int) []model.Result {
	return q.Query(ctx, raw)
}
func (sourceURLQueryer) Registry() *rules.Registry {
	return rules.NewRegistry([]*rules.Rule{{
		Code: "180", Name: "大韩航空货运", Adapter: "demo", Enabled: true,
		SourceURL: "https://cargo.koreanair.com/en/tracking",
		Capture:   map[string]any{"mode": "steps"},
	}}, nil)
}

// runNotification 跑一轮通知，返回收到的 webhook 消息体。
func runNotification(t *testing.T, evidenceFallback bool) ([]map[string]any, *rejectingCapturer) {
	t.Helper()
	var mu sync.Mutex
	var payloads []map[string]any
	seenImage := func() bool {
		for _, payload := range payloads {
			if payload["msgtype"] == "image" {
				return true
			}
		}
		return false
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		payloads = append(payloads, payload)
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	settings := &config.Settings{
		DBPath:                  filepath.Join(dir, "workbench.db"),
		TrackingEnabled:         false,
		TrackingInterval:        5,
		TrackingConcurrency:     1,
		TrackingBatchLimit:      10,
		CaptureEnabled:          true,
		CaptureDir:              dir,
		BaseDir:                 dir,
		WeComAllowedHosts:       []string{"127.0.0.1"},
		CaptureEvidenceFallback: evidenceFallback,
	}
	capturer := &rejectingCapturer{evidencePath: writeTinyJPEG(t, dir)}
	service, err := New(settings, sourceURLQueryer{}, capturer)
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	if _, err := service.CreateWebhook("测试群", server.URL+"/webhook", true, []string{"split"}); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := service.Add([]string{"180-65710890"}, "测试", "manual", 5); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(payloads)
		gotImage := seenImage()
		mu.Unlock()
		// 开启快照时等图片消息也到齐，避免提前关服务把发送打断。
		if count > 0 && (!evidenceFallback || gotImage || count >= 2) {
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			return append([]map[string]any(nil), payloads...), capturer
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等待通知超时")
	return nil, capturer
}

// TestNotificationWithoutSyntheticScreenshot 截图失败时默认不再自己画图：
// 只发一条 markdown，截图行改成航司来源链接。
func TestNotificationWithoutSyntheticScreenshot(t *testing.T) {
	payloads, capturer := runNotification(t, false)
	if len(payloads) != 1 {
		t.Fatalf("应只发一条 markdown（不带图），实际 %d 条：%+v", len(payloads), payloads)
	}
	if payloads[0]["msgtype"] != "markdown" {
		t.Fatalf("第一条不是 markdown：%+v", payloads[0])
	}
	content := markdownContent(t, payloads[0])
	if !strings.Contains(content, "自动截图失败") {
		t.Fatalf("截图行应说明截图失败并给出来源链接：\n%s", content)
	}
	if strings.Contains(content, "来源数据快照") {
		t.Fatalf("不该再提数据快照：\n%s", content)
	}
	if calls := capturer.evidenceCount(); calls != 0 {
		t.Fatalf("默认不该生成数据快照，实际调用 %d 次", calls)
	}
}

// TestNotificationWithSyntheticScreenshotWhenEnabled 显式开启时才允许生成快照。
func TestNotificationWithSyntheticScreenshotWhenEnabled(t *testing.T) {
	payloads, capturer := runNotification(t, true)
	if calls := capturer.evidenceCount(); calls != 1 {
		t.Fatalf("开启后应生成一次数据快照，实际 %d 次", calls)
	}
	if len(payloads) < 2 {
		t.Fatalf("开启时应连图一起发，实际 %d 条：%+v", len(payloads), payloads)
	}
	if payloads[1]["msgtype"] != "image" {
		t.Fatalf("第二条不是 image：%+v", payloads[1])
	}
}

func markdownContent(t *testing.T, payload map[string]any) string {
	t.Helper()
	markdown, ok := payload["markdown"].(map[string]any)
	if !ok {
		t.Fatalf("payload 里没有 markdown：%+v", payload)
	}
	content, _ := markdown["content"].(string)
	return content
}

// writeTinyJPEG 生成一张真实存在的测试图片（数据快照要能读出来才会发图）。
func writeTinyJPEG(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "evidence.jpg")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建测试图片失败：%v", err)
	}
	source := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			source.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	if err := jpeg.Encode(file, source, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatalf("编码测试图片失败：%v", err)
	}
	_ = file.Close()
	return path
}
