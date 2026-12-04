package workbench

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/rules"
)

type splitQueryer struct{}

func (s splitQueryer) QueryManual(_ context.Context, _ string, _ int) []model.Result {
	return s.Query(context.Background(), "")
}

func (splitQueryer) Query(_ context.Context, _ string) []model.Result {
	return []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}
}
func (splitQueryer) Registry() *rules.Registry {
	return rules.NewRegistry([]*rules.Rule{{
		Code: "160", Name: "测试航司", Adapter: "demo", Enabled: true,
		Capture: map[string]any{"mode": "steps"},
	}}, nil)
}

type imageCapturer struct {
	path string
}

func (c *imageCapturer) Capture(_ context.Context, _ capture.Request) (*capture.Result, error) {
	return &capture.Result{Path: c.path, ContentType: "image/jpeg", Width: 10, Height: 10, Bytes: 100}, nil
}
func (c *imageCapturer) RenderEvidence(_ context.Context, _ *capture.Evidence) (*capture.Result, error) {
	return &capture.Result{Path: c.path, ContentType: "image/jpeg", Width: 10, Height: 10, Bytes: 100}, nil
}
func (c *imageCapturer) Available() (bool, error) { return true, nil }
func (c *imageCapturer) Close()                   {}

func TestNotificationOutboxSendsMarkdownAndImage(t *testing.T) {
	var mu sync.Mutex
	var payloads []map[string]any
	webhookServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		payloads = append(payloads, payload)
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer webhookServer.Close()

	dir := t.TempDir()
	shotPath := filepath.Join(dir, "shot.jpg")
	source := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			source.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	file, err := os.Create(shotPath)
	if err != nil {
		t.Fatalf("创建测试截图失败：%v", err)
	}
	if err := jpeg.Encode(file, source, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatalf("编码测试截图失败：%v", err)
	}
	_ = file.Close()

	settings := &config.Settings{
		DBPath:              filepath.Join(dir, "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		CaptureEnabled:      true,
		CaptureDir:          dir,
		BaseDir:             dir,
		WeComAllowedHosts:   []string{"127.0.0.1"},
	}
	service, err := New(settings, splitQueryer{}, &imageCapturer{path: shotPath})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	webhook, err := service.CreateWebhook("测试群", webhookServer.URL+"/webhook", true, []string{"split"})
	if err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if webhook == nil {
		t.Fatal("webhook 为空")
	}
	if _, err := service.Add([]string{"160-19553936"}, "测试", "manual", 5); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(payloads)
		mu.Unlock()
		if count >= 2 {
			mu.Lock()
			first := payloads[0]
			second := payloads[1]
			mu.Unlock()
			if first["msgtype"] != "markdown" {
				t.Fatalf("第一条不是 markdown：%+v", first)
			}
			if second["msgtype"] != "image" {
				t.Fatalf("第二条不是 image：%+v", second)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等待通知发送超时，已收到 %d 条", len(payloads))
}
