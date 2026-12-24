package workbench

import (
	"path/filepath"
	"sort"
	"testing"

	"arrivaltracker/internal/model"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "workbench.db"))
	if err != nil {
		t.Fatalf("打开测试库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testResult(label string, pieces int, arrival string, kind string, ok bool) model.Result {
	return model.Result{
		AWB:         "160-19553936",
		AirlineCode: "160",
		AirlineName: "国泰货运 Cathay Cargo",
		BatchLabel:  model.Str(label),
		Pieces:      model.Int(pieces),
		FlightNo:    model.StrAlways("CX357"),
		Origin:      model.StrAlways("NKG"),
		Destination: model.StrAlways("YVR"),
		ArrivalTime: model.Str(arrival),
		ArrivalKind: model.Str(kind),
		Status:      model.StrAlways("运输中"),
		SourceURL:   model.StrAlways("https://example.com/track"),
		FetchedAt:   "2026-11-24 14:00:00",
		OK:          ok,
		Error:       nil,
		DurationMs:  model.Int(120),
		RawExcerpt:  nil,
	}
}

// 分批只到了一部分时，总箱数必须是提单整票件数，而不是已到批次的合计
// （2026-12-24 用户反馈 014-25097936：整票 106 件，先到两批共 42 件）。
func TestSummarizeResultsPrefersTotalPieces(t *testing.T) {
	first := testResult("1/3", 28, "2026-12-22 16:04", "实际", true)
	second := testResult("2/3", 14, "2026-12-23 06:28", "实际", true)
	third := testResult("3/3", 64, "2026-12-26 10:00", "预计", true)
	results := []model.Result{first, second, third}
	for i := range results {
		results[i].TotalPieces = model.Int(106)
	}
	summary := summarizeResults(results)
	if summary.pieces == nil || *summary.pieces != 106 {
		t.Fatalf("总箱数 = %v，期望整票 106", summary.pieces)
	}

	// 没有整票件数时退回各批合计。
	plain := []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}
	if summary := summarizeResults(plain); summary.pieces == nil || *summary.pieces != 47 {
		t.Fatalf("无整票件数时总箱数 = %v，期望合计 47", summary.pieces)
	}
}

func TestStoreAddApplyAndNotify(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"

	webhook, err := store.CreateWebhook("测试群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test", true, []string{"split"}, now)
	if err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if webhook == nil || len(webhook.Events) != 1 {
		t.Fatalf("webhook = %+v", webhook)
	}

	added, err := store.InsertShipment("160-19553936", model.Str("测试"), "manual", 30, now)
	if err != nil || !added {
		t.Fatalf("新增跟踪失败：added=%v err=%v", added, err)
	}
	added, err = store.InsertShipment("160-19553936", nil, "manual", 30, now)
	if err != nil || added {
		t.Fatalf("重复新增应返回 false：added=%v err=%v", added, err)
	}

	due, err := store.DueShipments(now, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("到期列表 = %v，err = %v", due, err)
	}

	results := []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}
	outcome, err := store.ApplySuccess("160-19553936", results, now)
	if err != nil {
		t.Fatalf("保存成功结果失败：%v", err)
	}
	if !outcome.IsSplit || outcome.Event != "split" || outcome.Queued != 1 {
		t.Fatalf("outcome = %+v", outcome)
	}

	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("读取跟踪失败：%v", err)
	}
	if !shipment.IsSplit || shipment.BatchCount != 2 || len(shipment.Batches) != 2 {
		t.Fatalf("shipment = %+v", shipment)
	}
	if shipment.Pieces == nil || *shipment.Pieces != 47 {
		t.Fatalf("pieces = %v", shipment.Pieces)
	}
	if shipment.ArrivalTime == nil || *shipment.ArrivalTime != "2026-11-13 08:10" {
		t.Fatalf("arrival = %v", shipment.ArrivalTime)
	}

	pending, err := store.PendingNotifications(now, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("待发送通知 = %d，err = %v", len(pending), err)
	}
	if pending[0].WebhookID == nil || *pending[0].WebhookID != webhook.ID {
		t.Fatalf("通知 webhook = %v", pending[0].WebhookID)
	}

	// 相同指纹不应重复入队。
	outcome, err = store.ApplySuccess("160-19553936", results, "2026-11-24 14:05:00")
	if err != nil {
		t.Fatalf("重复保存失败：%v", err)
	}
	if outcome.Event != "" || outcome.Queued != 0 {
		t.Fatalf("重复结果不应再通知：%+v", outcome)
	}

	// 分批通知只自动发一次：批次件数变化后也不再入队。
	changed := []model.Result{
		testResult("1/2", 42, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}
	outcome, err = store.ApplySuccess("160-19553936", changed, "2026-11-24 14:10:00")
	if err != nil || outcome.Event != "" || outcome.Queued != 0 {
		t.Fatalf("已通知后变化不应再通知：outcome=%+v err=%v", outcome, err)
	}
	pending, err = store.PendingNotifications("2026-11-24 14:10:00", 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("变化后待发送通知应仍为 1 条：%d err=%v", len(pending), err)
	}

	// 失败不应清空上次成功批次。
	if err := store.RecordFailure("160-19553936", "航司站点超时", FailureKindError, "2026-11-24 14:15:00"); err != nil {
		t.Fatalf("记录失败：%v", err)
	}
	afterFailure, err := store.GetShipment("160-19553936")
	if err != nil || afterFailure == nil {
		t.Fatalf("读取失败后的跟踪：%v", err)
	}
	if len(afterFailure.Batches) != 2 || afterFailure.LastError == nil {
		t.Fatalf("失败后应保留批次：%+v", afterFailure)
	}

	list, err := store.ListShipments(ListFilter{Query: "19553936", Page: 1, PageSize: 20})
	if err != nil || list.Total != 1 {
		t.Fatalf("搜索失败：total=%d err=%v", list.Total, err)
	}
	if list.Counts.Split != 1 {
		t.Fatalf("counts = %+v", list.Counts)
	}

	note := "改备注"
	enabled := false
	updated, err := store.UpdateShipment("160-19553936", PatchShipment{Note: &note, Enabled: &enabled}, "2026-11-24 14:20:00")
	if err != nil || updated == nil || updated.Enabled || updated.Note == nil || *updated.Note != "改备注" {
		t.Fatalf("修改失败：%+v err=%v", updated, err)
	}

	if err := store.DeleteShipment("160-19553936"); err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	deleted, err := store.GetShipment("160-19553936")
	if err != nil || deleted != nil {
		t.Fatalf("删除后仍能读到：%+v err=%v", deleted, err)
	}
}

// TestStoreSplitNotificationOnlyOnce 分批通知只自动发一次：指纹变化、已发送、
// 全部批次实际落地都不再重复入队；手动补发仍然允许。
func TestStoreSplitNotificationOnlyOnce(t *testing.T) {
	store := openTestStore(t)
	awb := "160-19553936"
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("分批群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test",
		true, []string{"split", "landed"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment(awb, nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	first := []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-25 09:20", "预计", true),
	}
	outcome, err := store.ApplySuccess(awb, first, now)
	if err != nil || outcome.Event != "split" || outcome.Queued != 1 {
		t.Fatalf("首次识别分批应入队一次：outcome=%+v err=%v", outcome, err)
	}

	changed := []model.Result{
		testResult("1/2", 42, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-25 09:20", "预计", true),
	}
	outcome, err = store.ApplySuccess(awb, changed, "2026-11-24 14:10:00")
	if err != nil || outcome.Event != "" || outcome.Queued != 0 {
		t.Fatalf("指纹变化不应再次通知：outcome=%+v err=%v", outcome, err)
	}

	items, err := store.ListNotifications(10, awb, "")
	if err != nil || len(items) != 1 {
		t.Fatalf("通知记录应为 1 条：%d err=%v", len(items), err)
	}
	if err := store.MarkNotificationSent(items[0].ID, "2026-11-24 14:11:00"); err != nil {
		t.Fatalf("标记通知已发送失败：%v", err)
	}
	outcome, err = store.ApplySuccess(awb, first, "2026-11-24 14:12:00")
	if err != nil || outcome.Event != "" || outcome.Queued != 0 {
		t.Fatalf("已发送后变化不应再次通知：outcome=%+v err=%v", outcome, err)
	}

	landed := []model.Result{
		testResult("1/2", 41, "2026-11-21 18:49", "实际", true),
		testResult("2/2", 6, "2026-11-25 09:20", "实际", true),
	}
	outcome, err = store.ApplySuccess(awb, landed, "2026-11-24 14:20:00")
	if err != nil || outcome.Event != "" || outcome.Queued != 0 {
		t.Fatalf("分批票已通知后全部落地不应再通知：outcome=%+v err=%v", outcome, err)
	}

	queued, err := store.EnqueueManualNotification(awb, "split", "2026-11-24 14:30:00")
	if err != nil || queued != 1 {
		t.Fatalf("手动补发应仍可入队：queued=%d err=%v", queued, err)
	}
}

func TestStoreListAllShipments(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	for _, item := range []string{"160-19553936", "180-65710223", "999-12345678"} {
		added, err := store.InsertShipment(item, nil, "manual", 30, now)
		if err != nil || !added {
			t.Fatalf("新增 %s 失败：added=%v err=%v", item, added, err)
		}
	}
	// 给其中一条写入批次，导出时要能带出航班信息。
	if _, err := store.ApplySuccess("160-19553936", []model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	}, now); err != nil {
		t.Fatalf("写入批次失败：%v", err)
	}

	all, err := store.ListAllShipments(ListFilter{}, 10)
	if err != nil {
		t.Fatalf("全量读取失败：%v", err)
	}
	if len(all) != 3 {
		t.Fatalf("全量读取条数 = %d", len(all))
	}

	limited, err := store.ListAllShipments(ListFilter{}, 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limit 生效失败：条数=%d err=%v", len(limited), err)
	}

	split, err := store.ListAllShipments(ListFilter{Status: "split"}, 10)
	if err != nil || len(split) != 1 {
		t.Fatalf("按筛选读取失败：%+v err=%v", split, err)
	}
	if split[0].AWB != "160-19553936" || len(split[0].Batches) != 2 {
		t.Fatalf("分批票批次未带出：%+v", split[0])
	}

	searched, err := store.ListAllShipments(ListFilter{Query: "65710223"}, 10)
	if err != nil || len(searched) != 1 || searched[0].AWB != "180-65710223" {
		t.Fatalf("按关键词读取失败：%+v err=%v", searched, err)
	}
}

// TestStoreListAllShipmentsBatchQuery 关键词批量搜索：空格 / 逗号 / 换行分隔的
// 多个关键词，任一命中即显示；重复关键词去重不影响结果。
func TestStoreListAllShipmentsBatchQuery(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	for _, item := range []string{"160-19553936", "180-65710223", "999-12345678"} {
		if _, err := store.InsertShipment(item, nil, "manual", 30, now); err != nil {
			t.Fatalf("新增 %s 失败：%v", item, err)
		}
	}
	cases := map[string][]string{
		"19553936 65710223":          {"160-19553936", "180-65710223"},
		"160-19553936,999-12345678":  {"160-19553936", "999-12345678"},
		"65710223\n12345678":         {"180-65710223", "999-12345678"},
		"19553936 65710223 19553936": {"160-19553936", "180-65710223"},                 // 重复去重
		"，； ,":                       {"160-19553936", "180-65710223", "999-12345678"}, // 全是分隔符：等同于不过滤
	}
	for query, want := range cases {
		items, err := store.ListAllShipments(ListFilter{Query: query}, 10)
		if err != nil {
			t.Fatalf("批量搜索 %q 失败：%v", query, err)
		}
		got := make([]string, 0, len(items))
		for _, item := range items {
			got = append(got, item.AWB)
		}
		sort.Strings(got)
		if len(got) != len(want) {
			t.Fatalf("批量搜索 %q = %v，期望 %v", query, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("批量搜索 %q = %v，期望 %v", query, got, want)
			}
		}
	}
}

// 落地时间展示口径：整票没实际落地时显示预计，且时间与类型必须来自同一批。
func TestSummarizeResultsPrefersEstimatedWhenNotLanded(t *testing.T) {
	// 未落地：预计晚于计划，应取预计。
	pending := summarizeResults([]model.Result{
		testResult("", 10, "2026-11-25 08:00", "计划", true),
		testResult("", 10, "2026-11-25 10:30", "预计", true),
	})
	if pending.arrivalTime != "2026-11-25 10:30" || pending.arrivalKind != "预计" {
		t.Fatalf("未落地票 = (%q,%q)", pending.arrivalTime, pending.arrivalKind)
	}
	if pending.landed {
		t.Fatal("预计落地不应算已落地")
	}

	// 分批：第一批实际、第二批预计 → 整票最新落地是预计，类型必须也是预计。
	mixed := summarizeResults([]model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "预计", true),
	})
	if mixed.arrivalTime != "2026-11-13 08:10" || mixed.arrivalKind != "预计" {
		t.Fatalf("分批混合 = (%q,%q)", mixed.arrivalTime, mixed.arrivalKind)
	}
	if mixed.landed {
		t.Fatal("还有预计批次时不应算已落地")
	}

	// 全部实际：取最晚的实际时间。
	landed := summarizeResults([]model.Result{
		testResult("1/2", 41, "2026-11-11 21:25", "实际", true),
		testResult("2/2", 6, "2026-11-13 08:10", "实际", true),
	})
	if landed.arrivalTime != "2026-11-13 08:10" || landed.arrivalKind != "实际" || !landed.landed {
		t.Fatalf("全部落地 = (%q,%q,landed=%v)", landed.arrivalTime, landed.arrivalKind, landed.landed)
	}

	// 只有计划：也要显示出来，类型是计划。
	planned := summarizeResults([]model.Result{
		testResult("", 10, "2026-11-25 08:00", "计划", true),
	})
	if planned.arrivalTime != "2026-11-25 08:00" || planned.arrivalKind != "计划" {
		t.Fatalf("只有计划 = (%q,%q)", planned.arrivalTime, planned.arrivalKind)
	}

	// 完全没时间：保持为空，不要凭空造。
	empty := summarizeResults([]model.Result{testResult("", 0, "", "", true)})
	if empty.arrivalTime != "" || empty.arrivalKind != "" {
		t.Fatalf("无时间 = (%q,%q)", empty.arrivalTime, empty.arrivalKind)
	}
}

func TestStoreLandingEventAndBackoff(t *testing.T) {
	store := openTestStore(t)
	now := "2026-11-24 14:00:00"
	if _, err := store.CreateWebhook("落地群", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test", true, []string{"landed"}, now); err != nil {
		t.Fatalf("创建 webhook 失败：%v", err)
	}
	if _, err := store.InsertShipment("160-19553936", nil, "manual", 30, now); err != nil {
		t.Fatalf("新增跟踪失败：%v", err)
	}

	estimated := []model.Result{testResult("", 10, "2026-11-25 10:00", "预计", true)}
	outcome, err := store.ApplySuccess("160-19553936", estimated, now)
	if err != nil || outcome.Event != "" {
		t.Fatalf("预计落地不应触发 landed：%+v err=%v", outcome, err)
	}
	actual := []model.Result{testResult("", 10, "2026-11-25 09:40", "实际", true)}
	outcome, err = store.ApplySuccess("160-19553936", actual, "2026-11-24 14:10:00")
	if err != nil || outcome.Event != "landed" || outcome.Queued != 1 {
		t.Fatalf("实际落地应触发 landed：%+v err=%v", outcome, err)
	}

	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil || !shipment.Landed {
		t.Fatalf("landed = %+v", shipment)
	}
	if err := store.RecordFailure("160-19553936", "超时", FailureKindError, "2026-11-24 14:20:00"); err != nil {
		t.Fatalf("记录失败：%v", err)
	}
	shipment, _ = store.GetShipment("160-19553936")
	if shipment.FailureCount != 1 || shipment.NextCheckAt == nil {
		t.Fatalf("失败退避未记录：%+v", shipment)
	}
}
