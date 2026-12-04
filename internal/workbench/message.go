package workbench

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxMessageBytes = 4000

// BuildMessage 构建企微 markdown 消息；hasScreenshot 决定截图行文案。
func BuildMessage(shipment *Shipment, event string, hasScreenshot bool) string {
	return BuildMessageFlagged(shipment, event, hasScreenshot, "")
}

// BuildMessageFlagged 构建企微 markdown 消息。
// screenshotNote 非空时（实时页面截图失败、改用兜底数据快照）说明在截图行里。
func BuildMessageFlagged(shipment *Shipment, event string, hasScreenshot bool, screenshotNote string) string {
	if shipment == nil {
		return ""
	}
	header := "**" + shipment.AWB + " 分批落地**"
	if event == "landed" {
		header = "**" + shipment.AWB + " 已全部落地**"
	}
	lines := []string{header}

	// 提单总箱数：优先用工作台汇总值（各批合计），缺失时按成功批次现算。
	if total := totalPieces(shipment); total > 0 {
		lines = append(lines, fmt.Sprintf("总箱数：%d件", total))
	}

	batches := make([]Batch, 0, len(shipment.Batches))
	for _, batch := range shipment.Batches {
		if batch.OK {
			batches = append(batches, batch)
		}
	}
	if len(batches) == 0 {
		batches = shipment.Batches
	}
	if len(batches) > 10 {
		batches = batches[:10]
	}
	for index, batch := range batches {
		lines = append(lines, batchLine(index, batch))
	}
	if len(shipment.Batches) > 10 {
		lines = append(lines, fmt.Sprintf("…等 %d 批", len(shipment.Batches)))
	}
	lines = append(lines, screenshotLine(shipment, hasScreenshot, screenshotNote))
	return truncateUTF8(strings.Join(lines, "\n"), maxMessageBytes)
}

// totalPieces 提单总件数：优先用汇总值；没有时按成功批次合计，再不行返回 0。
func totalPieces(shipment *Shipment) int {
	if shipment.Pieces != nil && *shipment.Pieces > 0 {
		return *shipment.Pieces
	}
	total := 0
	for _, batch := range shipment.Batches {
		if batch.OK && batch.Pieces != nil {
			total += *batch.Pieces
		}
	}
	return total
}

func batchLine(index int, batch Batch) string {
	ordinal := batchOrdinal(index, batch.BatchLabel)
	pieces := "件数待确认"
	if batch.Pieces != nil {
		pieces = strconv.Itoa(*batch.Pieces) + "件"
	}
	timeText := "时间待更新"
	if value := textOf(batch.ArrivalTime); value != "" {
		timeText = value
	}
	kind := "到达时间"
	switch textOf(batch.ArrivalKind) {
	case "实际":
		kind = "实际到达时间"
	case "预计":
		kind = "预计到达时间"
	case "计划":
		kind = "计划到达时间"
	}
	return fmt.Sprintf("%s（%s）%s：%s", ordinal, pieces, kind, timeText)
}

func batchOrdinal(index int, label *string) string {
	number := index + 1
	raw := textOf(label)
	if raw != "" {
		if slash := strings.IndexByte(raw, '/'); slash > 0 {
			if parsed, err := strconv.Atoi(strings.TrimSpace(raw[:slash])); err == nil && parsed > 0 {
				number = parsed
			}
		} else if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && parsed > 0 {
			number = parsed
		}
	}
	chinese := []string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}
	if number >= 1 && number <= len(chinese) {
		return "第" + chinese[number-1] + "批"
	}
	return fmt.Sprintf("第%d批", number)
}

func screenshotLine(shipment *Shipment, hasScreenshot bool, screenshotNote string) string {
	if hasScreenshot {
		note := strings.TrimSpace(screenshotNote)
		if note != "" {
			return "航司截图：见下一条图片消息（" + note + "）"
		}
		return "航司截图：见下一条图片消息"
	}
	if source := textOf(shipment.SourceURL); source != "" {
		return "航司截图：[查看航司来源](" + source + ")（自动截图失败）"
	}
	return "航司截图：暂无"
}

// BuildTestMessage 构建 webhook 测试消息。
func BuildTestMessage(now string) string {
	return truncateUTF8("**清关落地工作台连接测试**\n时间："+now+
		"\n如果你收到这条消息，说明企微群机器人 webhook 配置成功。", maxMessageBytes)
}

func truncateUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	truncated := text[:limit]
	for !utf8.ValidString(truncated) && len(truncated) > 0 {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + "…"
}
