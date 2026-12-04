package workbench

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/rules"
)

type fakeQueryer struct {
	results []model.Result
}

func (f *fakeQueryer) Query(_ context.Context, _ string) []model.Result { return f.results }
func (f *fakeQueryer) QueryManual(_ context.Context, _ string, _ int) []model.Result {
	return f.results
}
func (f *fakeQueryer) Registry() *rules.Registry { return nil }

type fakeCapturer struct{}

func (f *fakeCapturer) Capture(_ context.Context, _ capture.Request) (*capture.Result, error) {
	return nil, context.Canceled
}
func (f *fakeCapturer) RenderEvidence(_ context.Context, _ *capture.Evidence) (*capture.Result, error) {
	return nil, context.Canceled
}
func (f *fakeCapturer) Available() (bool, error) { return false, context.Canceled }
func (f *fakeCapturer) Close()                   {}

func TestServiceExportListAndDeleteMany(t *testing.T) {
	settings := &config.Settings{
		DBPath:              filepath.Join(t.TempDir(), "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		CaptureEnabled:      false,
		BaseDir:             t.TempDir(),
	}
	// 不 Start：避免后台 worker 与批量清除并发，测试结果更确定。
	service, err := New(settings, &fakeQueryer{}, &fakeCapturer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	t.Cleanup(service.Close)

	if _, err := service.Add([]string{"160-19553936", "180-65710223", "999-12345678"}, "", "", 5); err != nil {
		t.Fatalf("新增失败：%v", err)
	}

	all, err := service.ExportList(ListFilter{}, 100)
	if err != nil || len(all) != 3 {
		t.Fatalf("导出读取失败：条数=%d err=%v", len(all), err)
	}
	// limit 必须真正生效：limit=2 时 3 条应报错而不是静默截断。
	if _, err := service.ExportList(ListFilter{}, 2); err == nil {
		t.Fatal("超过导出上限时应返回错误")
	} else if !IsValidation(err) {
		t.Fatalf("导出上限错误类型不对：%v", err)
	}
	filtered, err := service.ExportList(ListFilter{Query: "19553936"}, 100)
	if err != nil {
		t.Fatalf("按关键词导出失败：%v", err)
	}
	if len(filtered) != 1 || filtered[0].AWB != "160-19553936" {
		t.Fatalf("按关键词导出结果 = %+v", filtered)
	}

	// 空选择要给出明确提示，而不是静默成功。
	if _, err := service.DeleteMany(nil); !IsValidation(err) {
		t.Fatalf("空选择应返回参数错误，实际 %v", err)
	}

	result, err := service.DeleteMany([]string{"160-19553936", "999-12345678", "999-12345678", "bad", "111-00000001"})
	if err != nil {
		t.Fatalf("批量清除失败：%v", err)
	}
	if len(result.Deleted) != 2 || len(result.Missing) != 2 {
		t.Fatalf("批量清除结果 = %+v", result)
	}
	if result.Missing[0] != "BAD" || result.Missing[1] != "111-00000001" {
		t.Fatalf("缺失提单号 = %v", result.Missing)
	}

	list, err := service.List(ListFilter{})
	if err != nil {
		t.Fatalf("清除后读取列表失败：%v", err)
	}
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].AWB != "180-65710223" {
		t.Fatalf("清除后列表 = %+v", list)
	}
}

func TestServiceAddAndCheck(t *testing.T) {
	settings := &config.Settings{
		DBPath:              filepath.Join(t.TempDir(), "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		CaptureEnabled:      false,
		BaseDir:             t.TempDir(),
	}
	queryer := &fakeQueryer{results: []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}}
	service, err := New(settings, queryer, &fakeCapturer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	result, err := service.Add([]string{"16019553936", "160-19553936", "bad"}, "测试", "manual", 5)
	if err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	if len(result.Added) != 1 || result.Added[0] != "160-19553936" || len(result.Invalid) != 1 {
		t.Fatalf("新增结果 = %+v", result)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		shipment, err := service.Get("160-19553936")
		if err == nil && shipment != nil && len(shipment.Batches) == 2 {
			if !shipment.IsSplit || shipment.BatchCount != 2 {
				t.Fatalf("shipment = %+v", shipment)
			}
			summary, err := service.Summary()
			if err != nil {
				t.Fatalf("summary 失败：%v", err)
			}
			if summary.Counts.Total != 1 || summary.Counts.Split != 1 {
				t.Fatalf("summary counts = %+v", summary.Counts)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("等待后台查询超时")
}
