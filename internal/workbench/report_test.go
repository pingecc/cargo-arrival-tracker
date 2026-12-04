package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"arrivaltracker/internal/config"
)

func newReportTestService(t *testing.T, skip []string) *Service {
	t.Helper()
	return newReportTestServiceWith(t, skip, false)
}

func newReportTestServiceWith(t *testing.T, skip []string, start bool) *Service {
	t.Helper()
	settings := &config.Settings{
		DBPath:               filepath.Join(t.TempDir(), "workbench.db"),
		TrackingEnabled:      false,
		TrackingInterval:     5,
		TrackingConcurrency:  1,
		TrackingBatchLimit:   10,
		TrackingSkipPrefixes: skip,
		CaptureEnabled:       false,
		BaseDir:              t.TempDir(),
	}
	service, err := New(settings, &fakeQueryer{}, &fakeCapturer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	if start {
		service.Start()
	}
	t.Cleanup(service.Close)
	return service
}

func TestReportExternalRejectsUnknownAWB(t *testing.T) {
	service := newReportTestService(t, nil)
	if _, err := service.ReportExternal("888-12345678", ExternalReport{OK: true}); err != ErrNotFound {
		t.Fatalf("未知提单应返回 ErrNotFound，实际 %v", err)
	}
}

func TestReportExternalFailureKeepsBatches(t *testing.T) {
	service := newReportTestService(t, nil)
	if _, err := service.Add([]string{"888-12345678"}, "", "test", 5); err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	text := func(value string) *string { return &value }
	pieces := 10
	if _, err := service.ReportExternal("888-12345678", ExternalReport{
		OK: true,
		Records: []ReportedRecord{{
			FlightNo: text("KE001"), Origin: text("hkg"), Destination: text("yyz"),
			Pieces: &pieces, ArrivalTime: text("2026-11-12 09:19"), ArrivalKind: text("实际"),
		}},
	}); err != nil {
		t.Fatalf("回传失败：%v", err)
	}
	before, err := service.Get("888-12345678")
	if err != nil || before == nil || before.BatchCount != 1 || !before.Landed {
		t.Fatalf("首次回传后 = %+v, err=%v", before, err)
	}

	if _, err := service.ReportExternal("888-12345678", ExternalReport{OK: false, Error: "会话失效"}); err != nil {
		t.Fatalf("失败回传出错：%v", err)
	}
	after, err := service.Get("888-12345678")
	if err != nil || after == nil {
		t.Fatalf("读取失败：%v", err)
	}
	if after.BatchCount != 1 || len(after.Batches) != 1 {
		t.Fatalf("失败不应清空已有批次：%+v", after.Batches)
	}
	if after.LastError == nil || *after.LastError != "会话失效" {
		t.Fatalf("最近错误 = %v", after.LastError)
	}
}

func TestSkipPrefixesKeepBackendHandsOff(t *testing.T) {
	// 起了 worker 才能区分「跳过」与「排队失败」。
	service := newReportTestServiceWith(t, []string{"888"}, true)
	if _, err := service.Add([]string{"888-12345678", "180-65710223"}, "", "test", 5); err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	// Add 会把新增的票立刻入队，先等 worker 跑完，避免 inflight 占用导致 Refresh 排队失败。
	deadline := time.Now().Add(3 * time.Second)
	for {
		pending := false
		service.inflight.Range(func(_, _ any) bool { pending = true; return false })
		if !pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 worker 清空 inflight 超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	queued, skipped := service.Refresh([]string{"888-12345678", "180-65710223"})
	if queued != 1 {
		t.Fatalf("排队数 = %d，期望只有非跳过前缀的 1 条", queued)
	}
	if len(skipped) != 1 || skipped[0] != "888-12345678" {
		t.Fatalf("跳过列表 = %v", skipped)
	}
	if !service.usesBrowserAgent("888-12345678") {
		t.Fatal("888 应判定为插件接管")
	}
	if service.usesBrowserAgent("180-65710223") {
		t.Fatal("180 不应判定为插件接管")
	}
}