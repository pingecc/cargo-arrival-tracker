package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
)

func testPolicySettings() *config.Settings {
	return &config.Settings{
		TrackingEnabled:               true,
		TrackingInterval:              45,
		TrackingBatchLimit:            30,
		TrackingScanSeconds:           15,
		TrackingBackoffFactor:         1.5,
		TrackingBackoffMaxMinutes:     240,
		TrackingBackoffMaxFailures:    3,
		TrackingNotifyMaxAttempts:     5,
		TrackingNotifyRetryMinutes:    2,
		TrackingNotifyIntervalSeconds: 10,
		TrackingNotifyBatchLimit:      25,
	}
}

// newTestPolicyService 构造一个未 Start 的服务（不跑后台轮询，测试更确定）。
func newTestPolicyService(t *testing.T) *Service {
	t.Helper()
	settings := testPolicySettings()
	settings.DBPath = filepath.Join(t.TempDir(), "workbench.db")
	settings.TrackingConcurrency = 1
	settings.CaptureEnabled = false
	settings.BaseDir = t.TempDir()
	service, err := New(settings, &fakeQueryer{}, &fakeCapturer{})
	if err != nil {
		t.Fatalf("初始化服务失败：%v", err)
	}
	t.Cleanup(service.Close)
	return service
}

func TestDefaultPolicyFromSettings(t *testing.T) {
	policy := DefaultPolicy(testPolicySettings())
	want := RuntimePolicy{
		Enabled: true, ScanSeconds: 15, IntervalMinutes: 45, BatchLimit: 30,
		BackoffFactor: 1.5, BackoffMaxMinutes: 240, BackoffMaxFailures: 3,
		NotifyMaxAttempts: 5, NotifyRetryMinutes: 2, NotifyIntervalSeconds: 10, NotifyBatchLimit: 25,
	}
	if policy != want {
		t.Fatalf("默认策略 = %+v，期望 %+v", policy, want)
	}
}

func TestPolicySanitizedFallsBackToDefaults(t *testing.T) {
	// 未配置（零值）时应回落到出厂默认值，而不是 0。
	policy := RuntimePolicy{}.Sanitized()
	if policy.ScanSeconds != DefaultScanSeconds || policy.IntervalMinutes != DefaultIntervalMinutes {
		t.Fatalf("零值策略未回落到默认：%+v", policy)
	}
	if policy.BatchLimit != DefaultBatchLimit || policy.BackoffFactor != DefaultBackoffFactor {
		t.Fatalf("零值策略未回落到默认：%+v", policy)
	}
	if policy.NotifyMaxAttempts != DefaultNotifyMaxAttempts || policy.NotifyBatchLimit != DefaultNotifyBatchLimit {
		t.Fatalf("零值策略未回落到默认：%+v", policy)
	}

	// 越界值夹回区间。
	clamped := RuntimePolicy{
		ScanSeconds: 1, IntervalMinutes: 99999, BatchLimit: 0,
		BackoffFactor: 99, BackoffMaxMinutes: 1, BackoffMaxFailures: 99,
		NotifyMaxAttempts: 0, NotifyRetryMinutes: 999, NotifyIntervalSeconds: 0, NotifyBatchLimit: 9999,
	}.Sanitized()
	if clamped.ScanSeconds != 5 || clamped.IntervalMinutes != 1440 || clamped.BatchLimit != DefaultBatchLimit {
		t.Fatalf("夹取结果异常：%+v", clamped)
	}
	if clamped.BackoffFactor != 10 || clamped.BackoffMaxMinutes != 5 || clamped.BackoffMaxFailures != 10 {
		t.Fatalf("退避夹取结果异常：%+v", clamped)
	}
	if clamped.NotifyMaxAttempts != DefaultNotifyMaxAttempts || clamped.NotifyRetryMinutes != 120 ||
		clamped.NotifyIntervalSeconds != DefaultNotifyIntervalSeconds || clamped.NotifyBatchLimit != 200 {
		t.Fatalf("通知夹取结果异常：%+v", clamped)
	}

	// 退避放大次数允许显式写 0（表示不放大）。
	if zero := (RuntimePolicy{BackoffMaxFailures: 0}).Sanitized(); zero.BackoffMaxFailures != 0 {
		t.Fatalf("退避放大次数 0 应保留，实际 %d", zero.BackoffMaxFailures)
	}
}

func TestPolicyValidate(t *testing.T) {
	valid := DefaultPolicy(testPolicySettings())
	if err := valid.Validate(); err != nil {
		t.Fatalf("合法策略校验失败：%v", err)
	}

	cases := []struct {
		name   string
		mutate func(*RuntimePolicy)
	}{
		{"扫描节拍过小", func(p *RuntimePolicy) { p.ScanSeconds = 1 }},
		{"间隔过大", func(p *RuntimePolicy) { p.IntervalMinutes = 5000 }},
		{"退避倍数为 0", func(p *RuntimePolicy) { p.BackoffFactor = 0 }},
		{"通知次数为 0", func(p *RuntimePolicy) { p.NotifyMaxAttempts = 0 }},
		{"派发条数为 0", func(p *RuntimePolicy) { p.NotifyBatchLimit = 0 }},
	}
	for _, item := range cases {
		policy := valid
		item.mutate(&policy)
		err := policy.Validate()
		if err == nil {
			t.Fatalf("%s：应校验失败", item.name)
		}
		if !IsValidation(err) {
			t.Fatalf("%s：应返回校验错误，实际 %v", item.name, err)
		}
	}
}

// 策略落库后重启进程仍然生效（库里的值优先于环境变量默认值）。
func TestPolicyPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workbench.db")
	now := "2026-12-04 09:00:00"
	defaults := DefaultPolicy(testPolicySettings())

	store, err := Open(path)
	if err != nil {
		t.Fatalf("打开库失败：%v", err)
	}
	seeded, err := store.EnsurePolicy(defaults, now)
	if err != nil {
		t.Fatalf("播种策略失败：%v", err)
	}
	if seeded != defaults {
		t.Fatalf("播种结果 = %+v，期望 %+v", seeded, defaults)
	}

	changed := defaults
	changed.Enabled = false
	changed.ScanSeconds = 20
	changed.IntervalMinutes = 12
	changed.NotifyMaxAttempts = 4
	if _, err := store.SavePolicy(changed, now); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}
	if got := store.CurrentPolicy(); got != changed {
		t.Fatalf("内存策略 = %+v，期望 %+v", got, changed)
	}
	if store.PolicyUpdatedAt() != now {
		t.Fatalf("保存时间 = %q", store.PolicyUpdatedAt())
	}
	if err := store.Close(); err != nil {
		t.Fatalf("关闭库失败：%v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("重新打开库失败：%v", err)
	}
	defer func() { _ = reopened.Close() }()
	// 即使默认值变回 env 的值，也应读到库里保存的那份。
	effective, err := reopened.EnsurePolicy(defaults, now)
	if err != nil {
		t.Fatalf("读取策略失败：%v", err)
	}
	if effective != changed {
		t.Fatalf("重启后策略 = %+v，期望 %+v", effective, changed)
	}
}

// 退避倍数/封顶/放大次数都按当前策略计算。
func TestNextCheckFollowsPolicy(t *testing.T) {
	store := openTestStore(t)
	now := "2026-12-04 09:00:00"
	policy := DefaultPolicy(testPolicySettings())
	policy.BackoffFactor = 3
	policy.BackoffMaxMinutes = 120
	policy.BackoffMaxFailures = 2
	if _, err := store.SavePolicy(policy, now); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}

	cases := []struct {
		interval int
		failures int
		want     string
	}{
		{10, 0, "2026-12-04 09:10:00"}, // 成功：按间隔
		{10, 1, "2026-12-04 09:30:00"}, // 10×3
		{10, 2, "2026-12-04 10:30:00"}, // 10×9
		{10, 5, "2026-12-04 10:30:00"}, // 超过放大次数上限：仍按 2 次算
		{60, 3, "2026-12-04 11:00:00"}, // 60×27 超过封顶 120 分钟
		{3, 0, "2026-12-04 09:05:00"},  // 间隔下限 5 分钟
	}
	for _, item := range cases {
		if got := store.NextCheck(now, item.interval, item.failures); got != item.want {
			t.Fatalf("interval=%d failures=%d → %s，期望 %s", item.interval, item.failures, got, item.want)
		}
	}
}

// 默认策略下的退避要和改造前完全一致（2 倍、最多 4 次、封顶 360 分钟）。
func TestNextCheckDefaultMatchesLegacy(t *testing.T) {
	store := openTestStore(t)
	now := "2026-12-04 09:00:00"
	policy := DefaultPolicy(testPolicySettings())
	policy.BackoffFactor = 2
	policy.BackoffMaxMinutes = 360
	policy.BackoffMaxFailures = 4
	if _, err := store.SavePolicy(policy, now); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}

	want := map[int]string{
		0: "2026-12-04 09:30:00",
		1: "2026-12-04 10:00:00",
		2: "2026-12-04 11:00:00",
		3: "2026-12-04 13:00:00",
		4: "2026-12-04 15:00:00", // 30×16=480 → 封顶 360
		5: "2026-12-04 15:00:00",
	}
	for failures, expected := range want {
		if got := store.NextCheck(now, 30, failures); got != expected {
			t.Fatalf("failures=%d → %s，期望 %s", failures, got, expected)
		}
	}
}

// 通知重试次数达到策略上限后标记 failed。
func TestMarkNotificationFailedUsesPolicy(t *testing.T) {
	store := openTestStore(t)
	now := "2026-12-04 09:00:00"
	if _, err := store.db.Exec(`INSERT INTO workbench_notifications(awb, event, status, attempts, created_at)
        VALUES('160-19553936', 'split', 'pending', 0, ?)`, now); err != nil {
		t.Fatalf("插入通知失败：%v", err)
	}
	var id int64
	if err := store.db.QueryRow(`SELECT id FROM workbench_notifications`).Scan(&id); err != nil {
		t.Fatalf("读取通知 id 失败：%v", err)
	}

	statusOf := func() string {
		var status string
		if err := store.db.QueryRow(`SELECT status FROM workbench_notifications WHERE id = ?`, id).Scan(&status); err != nil {
			t.Fatalf("读取状态失败：%v", err)
		}
		return status
	}

	if err := store.MarkNotificationFailed(id, "超时", now, 1, 2); err != nil {
		t.Fatalf("标记失败：%v", err)
	}
	if status := statusOf(); status != "pending" {
		t.Fatalf("第 1 次失败后状态 = %s，期望 pending", status)
	}
	if err := store.MarkNotificationFailed(id, "超时", now, 2, 2); err != nil {
		t.Fatalf("标记失败：%v", err)
	}
	if status := statusOf(); status != "failed" {
		t.Fatalf("达到上限后状态 = %s，期望 failed", status)
	}
}

// 保存策略后服务会发出唤醒信号，调度循环据此立刻按新参数工作。
func TestSavePolicySignalsLoops(t *testing.T) {
	service := newTestPolicyService(t)
	if service.policyChanged == nil {
		t.Fatal("服务未初始化策略变更通道")
	}
	policy := service.Policy()
	policy.ScanSeconds = 45
	if _, err := service.SavePolicy(policy); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}
	select {
	case <-service.policyChanged:
	default:
		t.Fatal("保存策略后应发出唤醒信号")
	}
	if got := service.Policy().ScanSeconds; got != 45 {
		t.Fatalf("内存策略未更新：%d", got)
	}
	if view := service.PolicyView(); view.Policy.ScanSeconds != 45 || view.Ranges.ScanSeconds[0] != 5 {
		t.Fatalf("PolicyView = %+v", view)
	}
	if _, err := service.ResetPolicy(); err != nil {
		t.Fatalf("恢复默认失败：%v", err)
	}
	if got := service.Policy().ScanSeconds; got != service.DefaultPolicy().ScanSeconds {
		t.Fatalf("恢复默认后 = %d", got)
	}
}

// 手动「重排全部提单」会把所有启用中的票都改成当前默认间隔。
func TestApplyIntervalToAll(t *testing.T) {
	service := newTestPolicyService(t)
	for _, awb := range []string{"160-11111111", "160-22222222"} {
		if _, err := service.Add([]string{awb}, "", "manual", 30); err != nil {
			t.Fatalf("新增 %s 失败：%v", awb, err)
		}
	}
	policy := service.Policy()
	policy.IntervalMinutes = 90
	if _, err := service.SavePolicy(policy); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}
	changed, err := service.ApplyIntervalToAll()
	if err != nil {
		t.Fatalf("重排失败：%v", err)
	}
	if changed != 2 {
		t.Fatalf("应重排 2 票，实际 %d", changed)
	}
	for _, awb := range []string{"160-11111111", "160-22222222"} {
		shipment, err := service.store.GetShipment(awb)
		if err != nil || shipment == nil {
			t.Fatalf("读取 %s 失败：%v", awb, err)
		}
		if shipment.PollIntervalMinutes != 90 {
			t.Fatalf("%s 的间隔 = %d，期望 90", awb, shipment.PollIntervalMinutes)
		}
		if shipment.NextCheckAt == nil {
			t.Fatalf("%s 没有下次查询时间", awb)
		}
	}
}

// 删除提单要把批次、截图（含文件路径）、通知记录一起清掉，其它提单不受影响。
func TestDeleteShipmentCascadesEverything(t *testing.T) {
	store := openTestStore(t)
	now := "2026-12-04 11:00:00"
	if _, err := store.CreateWebhook("测试群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	for _, awbNumber := range []string{"160-19553936", "160-99999999"} {
		if _, err := store.InsertShipment(awbNumber, nil, "manual", 30, now); err != nil {
			t.Fatalf("新增 %s 失败：%v", awbNumber, err)
		}
	}
	// 造一条分批结果，顺带写出批次与待发通知
	if _, err := store.ApplySuccess("160-19553936", []model.Result{
		testResult("1/2", 41, "2026-12-04 09:30", "实际", true),
		testResult("2/2", 6, "2026-12-04 12:30", "预计", true),
	}, now); err != nil {
		t.Fatalf("写入结果失败：%v", err)
	}
	shotPath := filepath.Join(t.TempDir(), "shot.jpg")
	if err := store.InsertScreenshot(Screenshot{
		ID: "shot-1", AWB: "160-19553936", Path: shotPath,
		ContentType: "image/jpeg", Width: 10, Height: 10, Bytes: 100, CreatedAt: now,
	}); err != nil {
		t.Fatalf("写入截图失败：%v", err)
	}

	countOf := func(query string, args ...any) int {
		t.Helper()
		var total int
		if err := store.db.QueryRow(query, args...).Scan(&total); err != nil {
			t.Fatalf("统计失败：%v", err)
		}
		return total
	}
	if total := countOf(`SELECT COUNT(*) FROM workbench_notifications WHERE awb = ?`, "160-19553936"); total == 0 {
		t.Fatal("测试前置：应已产生通知记录")
	}

	paths, err := store.DeleteShipment("160-19553936")
	if err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	if len(paths) != 1 || paths[0] != shotPath {
		t.Fatalf("应返回截图文件路径，实际 %v", paths)
	}
	for _, table := range []string{"workbench_shipments", "workbench_batches", "workbench_notifications", "workbench_screenshots"} {
		if total := countOf(`SELECT COUNT(*) FROM `+table+` WHERE awb = ?`, "160-19553936"); total != 0 {
			t.Fatalf("%s 里还残留 %d 条记录", table, total)
		}
	}
	// 其它提单的数据不能被误删
	if got, err := store.GetShipment("160-99999999"); err != nil || got == nil {
		t.Fatalf("其它提单被误删：%v", err)
	}
}

// 服务层删除要把截图磁盘文件也删掉。
func TestDeleteRemovesScreenshotFile(t *testing.T) {
	service := newTestPolicyService(t)
	now := NowText()
	if _, err := service.store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	path := filepath.Join(t.TempDir(), "shot.jpg")
	if err := os.WriteFile(path, []byte("fake-jpeg"), 0o644); err != nil {
		t.Fatalf("写测试文件失败：%v", err)
	}
	if err := service.store.InsertScreenshot(Screenshot{
		ID: "shot-1", AWB: "160-19553936", Path: path,
		ContentType: "image/jpeg", Width: 10, Height: 10, Bytes: 9, CreatedAt: now,
	}); err != nil {
		t.Fatalf("写入截图失败：%v", err)
	}

	if err := service.Delete("160-19553936"); err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("截图文件应已删除，stat err = %v", err)
	}
}

// 改默认间隔时，还在用旧默认值的提单要一起重排；单独设过间隔的、停用的不动。
func TestApplyDefaultInterval(t *testing.T) {
	store := openTestStore(t)
	now := "2026-12-04 10:00:00"
	for _, item := range []struct {
		awb      string
		interval int
	}{
		{"160-11111111", 30},
		{"160-22222222", 45},
		{"160-33333333", 30},
	} {
		if _, err := store.InsertShipment(item.awb, nil, "manual", item.interval, now); err != nil {
			t.Fatalf("新增 %s 失败：%v", item.awb, err)
		}
	}
	disabled := false
	if _, err := store.UpdateShipment("160-33333333", PatchShipment{Enabled: &disabled}, now); err != nil {
		t.Fatalf("停用失败：%v", err)
	}
	// 111 先成功查过一次，排期要从「最后查询时间」往后算
	if _, err := store.ApplySuccess("160-11111111", []model.Result{
		testResult("1/1", 10, "2026-12-04 09:30", "实际", true),
	}, "2026-12-04 10:05:00"); err != nil {
		t.Fatalf("写入成功结果失败：%v", err)
	}

	changed, err := store.ApplyDefaultInterval(30, 60, "2026-12-04 10:10:00")
	if err != nil {
		t.Fatalf("同步默认间隔失败：%v", err)
	}
	if changed != 1 {
		t.Fatalf("应只重排 1 票（停用的不算），实际 %d", changed)
	}

	updated, err := store.GetShipment("160-11111111")
	if err != nil || updated == nil {
		t.Fatalf("读取失败：%v", err)
	}
	if updated.PollIntervalMinutes != 60 {
		t.Fatalf("间隔未同步：%d", updated.PollIntervalMinutes)
	}
	if updated.NextCheckAt == nil || *updated.NextCheckAt != "2026-12-04 11:05:00" {
		t.Fatalf("下次查询应 = 最后查询 + 60 分钟，实际 %v", updated.NextCheckAt)
	}

	custom, err := store.GetShipment("160-22222222")
	if err != nil || custom == nil {
		t.Fatalf("读取失败：%v", err)
	}
	if custom.PollIntervalMinutes != 45 {
		t.Fatalf("单独设置的间隔被改掉了：%d", custom.PollIntervalMinutes)
	}

	paused, err := store.GetShipment("160-33333333")
	if err != nil || paused == nil {
		t.Fatalf("读取失败：%v", err)
	}
	if paused.PollIntervalMinutes != 30 {
		t.Fatalf("停用的提单不该被重排：%d", paused.PollIntervalMinutes)
	}

	if changed, err := store.ApplyDefaultInterval(60, 60, now); err != nil || changed != 0 {
		t.Fatalf("间隔未变时不应重排：changed=%d err=%v", changed, err)
	}
}

// 保存轮询设置时，默认间隔变化要作用到已有提单（只对未单独设置过的）。
func TestSavePolicyReappliesInterval(t *testing.T) {
	service := newTestPolicyService(t)
	if _, err := service.Add([]string{"160-19553936"}, "", "manual", 0); err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	policy := service.Policy()
	policy.IntervalMinutes = 60
	if _, err := service.SavePolicy(policy); err != nil {
		t.Fatalf("保存策略失败：%v", err)
	}
	shipment, err := service.store.GetShipment("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("读取提单失败：%v", err)
	}
	if shipment.PollIntervalMinutes != 60 {
		t.Fatalf("已有提单的间隔应同步为 60，实际 %d", shipment.PollIntervalMinutes)
	}
	if shipment.NextCheckAt == nil {
		t.Fatal("应重新算出下次查询时间")
	}
}
