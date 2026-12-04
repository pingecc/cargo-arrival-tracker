package query

import (
	"testing"

	"arrivaltracker/internal/model"
)

// 适配器没给口径时，用状态文案补「预计 / 计划」，但绝不补「实际」。
func TestFillArrivalKind(t *testing.T) {
	results := []model.Result{
		{AWB: "888-12345678", ArrivalTime: model.Str("2026-12-04 06:33"), ArrivalKind: nil},
		{ArrivalTime: model.Str("2026-12-05 08:00"), ArrivalKind: model.Str("")},
		{ArrivalTime: model.Str("2026-12-06 09:00"), ArrivalKind: model.Str("实际")},
		{ArrivalTime: nil, Status: model.Str("预计到达")},
	}
	results[0].Status = model.Str("预计到达")
	results[1].Status = model.Str("Scheduled arrival")
	fillArrivalKind(results)

	if got := deref(results[0].ArrivalKind); got != "预计" {
		t.Errorf("中文预计状态 = %q", got)
	}
	if got := deref(results[1].ArrivalKind); got != "计划" {
		t.Errorf("英文计划状态 = %q", got)
	}
	if got := deref(results[2].ArrivalKind); got != "实际" {
		t.Errorf("已有口径不应被覆盖 = %q", got)
	}
	if got := deref(results[3].ArrivalKind); got != "" {
		t.Errorf("没有落地时间不应补口径 = %q", got)
	}

	// 「已落地」这类状态不能被推断成实际，避免误判已落地触发自动停止。
	landed := []model.Result{{ArrivalTime: model.Str("2026-12-04 06:33"), Status: model.Str("已落地")}}
	fillArrivalKind(landed)
	if got := deref(landed[0].ArrivalKind); got != "" {
		t.Errorf("状态「已落地」不应推断口径，实际 %q", got)
	}
}

func TestRecordMilestones(t *testing.T) {
	typed := []map[string]any{{"time": "2026-11-16 04:50", "station": "多伦多", "event": "货物到达"}}
	if got := recordMilestones(map[string]any{"milestones": typed}); len(got) != 1 ||
		got[0]["station"] != "多伦多" {
		t.Fatalf("typed 切片取值失败：%+v", got)
	}

	loose := []any{map[string]any{"time": "2026-11-16 04:50"}, "ignored"}
	if got := recordMilestones(map[string]any{"milestones": loose}); len(got) != 1 {
		t.Fatalf("[]any 切片取值失败：%+v", got)
	}

	if got := recordMilestones(map[string]any{}); got != nil {
		t.Fatalf("没有里程碑时应为 nil：%+v", got)
	}
	if got := recordMilestones(map[string]any{"milestones": []map[string]any{}}); got != nil {
		t.Fatalf("空切片应为 nil：%+v", got)
	}
}
