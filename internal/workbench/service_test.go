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

// 「航司暂无数据」不能和查询失败混在一起：前者是正常业务状态（没收到货/单号有误），
// 列表里要显示「暂无数据」，也不能计入「异常」统计。
func TestServiceCheckMarksNoDataSeparately(t *testing.T) {
	settings := &config.Settings{
		DBPath:              filepath.Join(t.TempDir(), "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		CaptureEnabled:      false,
		BaseDir:             t.TempDir(),
	}
	queryer := &fakeQueryer{results: []model.Result{{
		AWB:         "112-96045143",
		AirlineCode: "112",
		FetchedAt:   NowText(),
		OK:          false,
		NoData:      true,
		Error:       model.Str("东航未查询到运单 112-96045143 的追踪信息（请核对单号，或稍后重试）"),
	}}}
	service, err := New(settings, queryer, &fakeCapturer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	if _, err := service.Add([]string{"112-96045143"}, "", "manual", 5); err != nil {
		t.Fatalf("新增失败：%v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		shipment, err := service.Get("112-96045143")
		if err == nil && shipment != nil && shipment.LastErrorKind != nil {
			if *shipment.LastErrorKind != FailureKindNoData {
				t.Fatalf("失败性质 = %q，期望 %q", *shipment.LastErrorKind, FailureKindNoData)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待后台查询超时")
		}
		time.Sleep(30 * time.Millisecond)
	}

	summary, err := service.Summary()
	if err != nil {
		t.Fatalf("summary 失败：%v", err)
	}
	if summary.Counts.NoData != 1 || summary.Counts.Error != 0 {
		t.Fatalf("统计口径不对：no_data=%d error=%d", summary.Counts.NoData, summary.Counts.Error)
	}

	noDataList, err := service.List(ListFilter{Status: "no_data"})
	if err != nil || noDataList.Total != 1 {
		t.Fatalf("按「暂无数据」筛选 = %+v err=%v", noDataList, err)
	}
	errorList, err := service.List(ListFilter{Status: "error"})
	if err != nil || errorList.Total != 0 {
		t.Fatalf("暂无数据不应计入异常筛选：total=%d err=%v", errorList.Total, err)
	}

	// 真正的查询失败仍然按「异常」记录。
	queryer.results = []model.Result{{
		AWB: "112-96045143", OK: false, FetchedAt: NowText(),
		Error: model.Str("查询超时（120 秒），请稍后重试"),
	}}
	if queued, skipped := service.Refresh([]string{"112-96045143"}); queued == 0 {
		t.Logf("立即刷新没有入队（可能上一次还在跑）：skipped=%v", skipped)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		shipment, err := service.Get("112-96045143")
		if err == nil && shipment != nil && shipment.LastErrorKind != nil &&
			*shipment.LastErrorKind == FailureKindError {
			summary, err := service.Summary()
			if err != nil {
				t.Fatalf("summary 失败：%v", err)
			}
			if summary.Counts.Error != 1 || summary.Counts.NoData != 0 {
				t.Fatalf("失败后统计口径不对：no_data=%d error=%d",
					summary.Counts.NoData, summary.Counts.Error)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("等待失败重查超时")
		}
		time.Sleep(30 * time.Millisecond)
	}
}
