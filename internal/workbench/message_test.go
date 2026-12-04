package workbench

import (
	"strings"
	"testing"
)

func stringPointer(value string) *string { return &value }
func intPointer(value int) *int          { return &value }

func TestBuildMessageSplit(t *testing.T) {
	shipment := &Shipment{
		AWB:         "160-19553936",
		AirlineName: stringPointer("国泰货运 Cathay Cargo"),
		SourceURL:   stringPointer("https://www.cathaycargo.com/en-us/track-and-trace.html"),
		Batches: []Batch{
			{BatchLabel: stringPointer("1/2"), Pieces: intPointer(41), ArrivalTime: stringPointer("2026-11-11 21:25"), ArrivalKind: stringPointer("实际"), OK: true},
			{BatchLabel: stringPointer("2/2"), Pieces: intPointer(6), ArrivalTime: stringPointer("2026-11-13 08:10"), ArrivalKind: stringPointer("预计"), OK: true},
		},
	}
	message := BuildMessage(shipment, "split", true)
	for _, expected := range []string{
		"**160-19553936 分批落地**",
		"总箱数：47件",
		"第一批（41件）实际到达时间：2026-11-11 21:25",
		"第二批（6件）预计到达时间：2026-11-13 08:10",
		"航司截图：见下一条图片消息",
	} {
		if !strings.Contains(message, expected) {
			t.Errorf("消息缺少 %q：\n%s", expected, message)
		}
	}
	if strings.Contains(message, "航司：") {
		t.Errorf("不应包含航司信息行：\n%s", message)
	}
}

func TestBuildMessageFallback(t *testing.T) {
	shipment := &Shipment{
		AWB:       "180-65710223",
		SourceURL: stringPointer("https://cargo.koreanair.com/en/tracking"),
		Batches: []Batch{
			{BatchLabel: stringPointer("1/2"), ArrivalTime: stringPointer("2026-11-12 09:19"), ArrivalKind: stringPointer("实际"), OK: true},
		},
	}
	message := BuildMessage(shipment, "split", false)
	if !strings.Contains(message, "查看航司来源") || !strings.Contains(message, "自动截图失败") {
		t.Fatalf("截图失败应回退来源链接：\n%s", message)
	}
}

func TestBuildMessageTruncatesBatches(t *testing.T) {
	shipment := &Shipment{AWB: "888-12345678"}
	for index := 0; index < 12; index++ {
		shipment.Batches = append(shipment.Batches, Batch{
			BatchLabel:  stringPointer("1/12"),
			Pieces:      intPointer(index + 1),
			ArrivalTime: stringPointer("2026-11-13 08:10"),
			ArrivalKind: stringPointer("预计"),
			OK:          true,
		})
	}
	message := BuildMessage(shipment, "split", false)
	if strings.Count(message, "第") > 11 {
		t.Fatalf("应截断到 10 批：\n%s", message)
	}
	if !strings.Contains(message, "等 12 批") {
		t.Fatalf("应提示剩余批次：\n%s", message)
	}
}

func TestBuildMessageLimitsBytes(t *testing.T) {
	shipment := &Shipment{AWB: "888-12345678", AirlineName: stringPointer(strings.Repeat("很长的航司名称", 200))}
	for index := 0; index < 10; index++ {
		shipment.Batches = append(shipment.Batches, Batch{
			Pieces:      intPointer(1),
			ArrivalTime: stringPointer("2026-11-13 08:10"),
			ArrivalKind: stringPointer("预计"),
			OK:          true,
		})
	}
	message := BuildMessage(shipment, "split", false)
	if len(message) > maxMessageBytes+4 {
		t.Fatalf("消息过长：%d", len(message))
	}
}

func TestBatchOrdinal(t *testing.T) {
	cases := []struct {
		index int
		label *string
		want  string
	}{
		{0, nil, "第一批"},
		{1, nil, "第二批"},
		{0, stringPointer("2/5"), "第二批"},
		{11, stringPointer("12/12"), "第12批"},
	}
	for _, item := range cases {
		if got := batchOrdinal(item.index, item.label); got != item.want {
			t.Errorf("batchOrdinal(%d, %v) = %q，want %q", item.index, item.label, got, item.want)
		}
	}
}
