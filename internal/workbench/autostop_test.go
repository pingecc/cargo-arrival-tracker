package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/rules"
)

// 造一条「已通知」的通知记录（自动停止要求至少有一条发送成功的通知）。
func markNotified(t *testing.T, store *Store, awb string) {
	t.Helper()
	items, err := store.ListNotifications(10, awb, "")
	if err != nil {
		t.Fatalf("读取通知失败：%v", err)
	}
	if len(items) == 0 {
		t.Fatalf("%s 没有待发送通知", awb)
	}
	if err := store.MarkNotificationSent(items[0].ID, "2026-11-24 14:05:00"); err != nil {
		t.Fatalf("标记通知已发送失败：%v", err)
	}
}

// TestServiceStartSweepsCompletedShipments 服务启动时把历史里已完成并通知过的分批票停掉
// （老数据不会再有新通知，不主动扫就会一直轮询）。
func TestServiceStartSweepsCompletedShipments(t *testing.T) {
	dir := t.TempDir()
	settings := &config.Settings{
		DBPath:              filepath.Join(dir, "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		TrackingAutoStop:    true,
		BaseDir:             dir,
		WeComAllowedHosts:   []string{"127.0.0.1"},
	}
	service, err := New(settings, splitLandedQueryer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}

	// 先造一条「已分批落地 + 已通知」的历史数据（不启动轮询）
	now := NowText()
	if _, err := service.store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := service.store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	if _, err := service.store.ApplySuccess("160-19553936", splitLandedQueryer{}.Query(nil, ""), now); err != nil {
		t.Fatalf("保存结果失败：%v", err)
	}
	markNotified(t, service.store, "160-19553936")

	service.Start()
	t.Cleanup(service.Close)

	shipment, err := service.Get("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("读取跟踪失败：%v", err)
	}
	if shipment.Enabled {
		t.Fatalf("启动后应把历史里完成并通知过的分批票停掉：%+v", shipment)
	}
	if shipment.StopReason == nil || *shipment.StopReason != StopAutoReason {
		t.Errorf("停止原因 = %v", shipment.StopReason)
	}
}

// TestManualResumeDisablesAutoStop 手动恢复后被停的票不该再被扫停。
func TestManualResumeDisablesAutoStop(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	if _, err := store.ApplySuccess("160-19553936", []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-23 19:23", "实际", true),
	}, now); err != nil {
		t.Fatalf("保存结果失败：%v", err)
	}
	markNotified(t, store, "160-19553936")

	if stopped, err := store.AutoStopCompleted("2026-11-24 14:10:00"); err != nil || len(stopped) != 1 {
		t.Fatalf("应先被自动停止：%v err=%v", stopped, err)
	}

	// 用户手动恢复
	enabled := true
	updated, err := store.UpdateShipment("160-19553936", PatchShipment{Enabled: &enabled}, "2026-11-24 14:20:00")
	if err != nil || updated == nil || !updated.Enabled {
		t.Fatalf("恢复跟踪失败：%+v err=%v", updated, err)
	}
	if updated.StopReason != nil || updated.StoppedAt != nil {
		t.Errorf("恢复后应清空停止原因：%v / %v", updated.StopReason, updated.StoppedAt)
	}
	if updated.NextCheckAt == nil {
		t.Error("恢复后应立即安排一次检查")
	}

	// 再扫一次不应把它停掉
	stopped, err := store.AutoStopCompleted("2026-11-24 14:30:00")
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if len(stopped) != 0 {
		t.Fatalf("手动恢复后不该再被自动停止：%v", stopped)
	}
}

// TestStoreAutoStopCompletedSweepsAll 批量扫描一次把所有满足条件的票停掉。
func TestStoreAutoStopCompletedSweepsAll(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	if _, err := store.ApplySuccess("160-19553936", []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-23 19:23", "实际", true),
	}, now); err != nil {
		t.Fatalf("保存结果失败：%v", err)
	}
	markNotified(t, store, "160-19553936")

	stopped, err := store.AutoStopCompleted("2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("批量停止失败：%v", err)
	}
	if len(stopped) != 1 || stopped[0] != "160-19553936" {
		t.Fatalf("被停的提单 = %v", stopped)
	}
	// 再扫一次不应重复命中
	stopped, err = store.AutoStopCompleted("2026-11-24 14:20:00")
	if err != nil || len(stopped) != 0 {
		t.Fatalf("重复扫描 = %v，err=%v", stopped, err)
	}
}

// TestServiceAutoStopsAfterSplitNotification 通知真发出去之后，服务层把跟踪停掉。
func TestServiceAutoStopsAfterSplitNotification(t *testing.T) {
	var delivered atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		delivered.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer server.Close()

	dir := t.TempDir()
	settings := &config.Settings{
		DBPath:              filepath.Join(dir, "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		TrackingAutoStop:    true,
		BaseDir:             dir,
		WeComAllowedHosts:   []string{"127.0.0.1"},
	}
	service, err := New(settings, splitLandedQueryer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	if _, err := service.CreateWebhook("分批群", server.URL+"/webhook", true, []string{"split"}); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := service.Add([]string{"160-19553936"}, "", "manual", 5); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		shipment, err := service.Get("160-19553936")
		if err == nil && shipment != nil && !shipment.Enabled && delivered.Load() > 0 {
			if shipment.StopReason == nil || *shipment.StopReason != StopAutoReason {
				t.Fatalf("停止原因 = %v", shipment.StopReason)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	shipment, _ := service.Get("160-19553936")
	t.Fatalf("通知已发出（%d 条）后仍未被自动停止：%+v", delivered.Load(), shipment)
}

// TestServiceKeepsTrackingWhenAutoStopDisabled 关掉开关时保持原行为。
func TestServiceKeepsTrackingWhenAutoStopDisabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer server.Close()

	dir := t.TempDir()
	settings := &config.Settings{
		DBPath:              filepath.Join(dir, "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		TrackingAutoStop:    false,
		BaseDir:             dir,
		WeComAllowedHosts:   []string{"127.0.0.1"},
	}
	service, err := New(settings, splitLandedQueryer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	if _, err := service.CreateWebhook("分批群", server.URL+"/webhook", true, []string{"split"}); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := service.Add([]string{"160-19553936"}, "", "manual", 5); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		shipment, err := service.Get("160-19553936")
		if err == nil && shipment != nil && shipment.LastNotifiedAt != nil {
			if !shipment.Enabled {
				t.Fatal("关闭自动停止开关后不应擅自停跟踪")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("等待通知发送超时")
}

// splitLandedQueryer 两批都已实际落地。
type splitLandedQueryer struct{}

func (splitLandedQueryer) Query(_ context.Context, _ string) []model.Result {
	return []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-23 19:23", "实际", true),
	}
}

func (splitLandedQueryer) QueryManual(_ context.Context, _ string, _ int) []model.Result {
	return splitLandedQueryer{}.Query(context.Background(), "")
}

func (splitLandedQueryer) Registry() *rules.Registry {
	return rules.NewRegistry([]*rules.Rule{{
		Code: "160", Name: "测试航司", Adapter: "demo", Enabled: true,
	}}, nil)
}

// TestAutoStopWhenSplitLandedAndNotified 分批 + 每批实际落地 + 已通知 → 停止跟踪。
func TestAutoStopWhenSplitLandedAndNotified(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	// 两批都实际落地
	splitLanded := []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-23 19:23", "实际", true),
	}
	outcome, err := store.ApplySuccess("160-19553936", splitLanded, now)
	if err != nil || !outcome.IsSplit || !outcome.Landed {
		t.Fatalf("保存失败：outcome=%+v err=%v", outcome, err)
	}

	// 还没通知：不该停
	stopped, err := store.AutoStopIfComplete("160-19553936", now)
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("还没成功通知时不应停止跟踪")
	}

	markNotified(t, store, "160-19553936")
	stopped, err = store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if !stopped {
		t.Fatal("分批全部实际落地且已通知，应停止跟踪")
	}

	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("读取跟踪失败：%v", err)
	}
	if shipment.Enabled {
		t.Error("停止后 enabled 应为 false")
	}
	if shipment.NextCheckAt != nil {
		t.Errorf("停止后不该再有下次检查时间：%v", *shipment.NextCheckAt)
	}
	if shipment.StopReason == nil || *shipment.StopReason != StopAutoReason {
		t.Errorf("停止原因 = %v", shipment.StopReason)
	}
	if shipment.StoppedAt == nil || *shipment.StoppedAt != "2026-11-24 14:10:00" {
		t.Errorf("停止时间 = %v", shipment.StoppedAt)
	}

	// 停止后不应再出现在到期队列里
	due, err := store.DueShipments("2026-11-24 15:00:00", 10)
	if err != nil {
		t.Fatalf("读取到期列表失败：%v", err)
	}
	if len(due) != 0 {
		t.Errorf("停止后仍会被轮询：%v", due)
	}

	// 再判断一次不应重复命中
	stopped, err = store.AutoStopIfComplete("160-19553936", "2026-11-24 14:20:00")
	if err != nil || stopped {
		t.Errorf("已停止的票不应再次命中：stopped=%v err=%v", stopped, err)
	}
}

// TestAutoStopSkipsIncomplete 只落一批（另一批预计）时不能停。
func TestAutoStopSkipsIncomplete(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	partial := []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-25 09:20", "预计", true),
	}
	if _, err := store.ApplySuccess("160-19553936", partial, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	markNotified(t, store, "160-19553936")

	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("还有批次是「预计」时不应停止跟踪")
	}
}

// TestAutoStopSingleShipmentLandedWithoutNotification 整票实际落地后先留观察期，
// 满观察期（72 小时）才停；不要求通知（整票本来就不发通知），停止原因用整票文案。
func TestAutoStopSingleShipmentLandedWithoutNotification(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	// 不建 webhook、不产生任何通知
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	single := []model.Result{testResult("", 47, "2026-11-23 19:23", "实际", true)}
	if _, err := store.ApplySuccess("160-19553936", single, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	// 落地（11-23 19:23）后 43 小时：还在观察期内，不该停
	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("落地还在观察期内不应停止跟踪")
	}

	// 落地满 72 小时后：可以停了（不要求通知）
	stopped, err = store.AutoStopIfComplete("160-19553936", "2026-11-27 10:00:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if !stopped {
		t.Fatal("整票实际落地满观察期后应停止跟踪（不要求通知）")
	}

	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("读取跟踪失败：%v", err)
	}
	if shipment.Enabled {
		t.Error("停止后 enabled 应为 false")
	}
	if shipment.NextCheckAt != nil {
		t.Errorf("停止后不该再有下次检查时间：%v", *shipment.NextCheckAt)
	}
	if shipment.StopReason == nil || *shipment.StopReason != StopSingleReason {
		t.Errorf("停止原因 = %v", shipment.StopReason)
	}
	due, err := store.DueShipments("2026-11-24 15:00:00", 10)
	if err != nil || len(due) != 0 {
		t.Errorf("停止后仍会被轮询：%v err=%v", due, err)
	}
}

// TestAutoStopSingleShipmentExpectedStaysTracked 整票还是「预计」时继续跟踪。
func TestAutoStopSingleShipmentExpectedStaysTracked(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	single := []model.Result{testResult("", 47, "2026-11-25 09:20", "预计", true)}
	if _, err := store.ApplySuccess("160-19553936", single, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("还没实际落地时不应停止跟踪")
	}
}

// TestAutoStopSingleShipmentFailedBatchStaysTracked 有批次查询失败说明信息没拿全，继续跟踪。
func TestAutoStopSingleShipmentFailedBatchStaysTracked(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	results := []model.Result{
		testResult("", 47, "2026-11-23 19:23", "实际", true),
		testResult("", 3, "", "", false),
	}
	if _, err := store.ApplySuccess("160-19553936", results, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("有批次失败时不应停止跟踪")
	}
}

// TestAutoStopMultiSegmentWithoutBatchLabel 多程但无批次号（不算分批）实际落地满观察期后同样停。
func TestAutoStopMultiSegmentWithoutBatchLabel(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	results := []model.Result{
		testResult("", 41, "2026-11-21 18:49", "实际", true),
		testResult("", 6, "2026-11-23 19:23", "实际", true),
	}
	outcome, err := store.ApplySuccess("160-19553936", results, now)
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if outcome.IsSplit {
		t.Fatalf("无批次号的多程不应算分批：%+v", outcome)
	}
	// 落地（11-23 19:23）后 43 小时：还在观察期内，不该停
	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-24 14:10:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if stopped {
		t.Fatal("多程落地还在观察期内不应停止跟踪")
	}
	stopped, err = store.AutoStopIfComplete("160-19553936", "2026-11-27 10:00:00")
	if err != nil {
		t.Fatalf("判断自动停止失败：%v", err)
	}
	if !stopped {
		t.Fatal("多程全部实际落地满观察期后应停止跟踪")
	}
}

// TestAutoStopSingleObservationWindowCatchesLateBatch 整票落地后观察期内冒出第二批：
// 不应被自动停掉，且重新判定为分批（国航 999-97484273 的真实场景）。
func TestAutoStopSingleObservationWindowCatchesLateBatch(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}
	single := []model.Result{testResult("", 47, "2026-11-23 19:23", "实际", true)}
	if _, err := store.ApplySuccess("160-19553936", single, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	// 观察期内查询一次：不应被停
	stopped, err := store.AutoStopIfComplete("160-19553936", "2026-11-25 14:10:00")
	if err != nil || stopped {
		t.Fatalf("观察期内不应停止跟踪：stopped=%v err=%v", stopped, err)
	}
	// 第二批冒出来了：重新保存后应判定为分批
	split := []model.Result{
		testResult("1/2", 41, "2026-11-23 19:23", "实际", true),
		testResult("2/2", 6, "2026-11-25 09:20", "预计", true),
	}
	outcome, err := store.ApplySuccess("160-19553936", split, "2026-11-25 15:00:00")
	if err != nil || !outcome.IsSplit {
		t.Fatalf("应判定为分批：outcome=%+v err=%v", outcome, err)
	}
	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil || !shipment.Enabled {
		t.Fatalf("分批票应继续跟踪：shipment=%+v err=%v", shipment, err)
	}
}

// singleLandedQueryer 整票、已实际落地。
type singleLandedQueryer struct{}

func (singleLandedQueryer) Query(_ context.Context, _ string) []model.Result {
	return []model.Result{testResult("", 47, "2026-11-23 19:23", "实际", true)}
}

func (singleLandedQueryer) QueryManual(_ context.Context, _ string, _ int) []model.Result {
	return singleLandedQueryer{}.Query(context.Background(), "")
}

func (singleLandedQueryer) Registry() *rules.Registry {
	return rules.NewRegistry([]*rules.Rule{{
		Code: "160", Name: "测试航司", Adapter: "demo", Enabled: true,
	}}, nil)
}

// TestServiceStopsSingleShipmentAfterLanded 查询成功且实际落地后，服务层不等通知直接停跟踪。
func TestServiceStopsSingleShipmentAfterLanded(t *testing.T) {
	dir := t.TempDir()
	settings := &config.Settings{
		DBPath:              filepath.Join(dir, "workbench.db"),
		TrackingEnabled:     false,
		TrackingInterval:    5,
		TrackingConcurrency: 1,
		TrackingBatchLimit:  10,
		TrackingAutoStop:    true,
		BaseDir:             dir,
		WeComAllowedHosts:   []string{"127.0.0.1"},
	}
	service, err := New(settings, singleLandedQueryer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	service.Start()
	t.Cleanup(service.Close)

	if _, err := service.Add([]string{"160-19553936"}, "", "manual", 5); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		shipment, err := service.Get("160-19553936")
		if err == nil && shipment != nil && !shipment.Enabled {
			if shipment.StopReason == nil || *shipment.StopReason != StopSingleReason {
				t.Fatalf("停止原因 = %v", shipment.StopReason)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	shipment, _ := service.Get("160-19553936")
	t.Fatalf("整票落地后未被自动停止：%+v", shipment)
}
