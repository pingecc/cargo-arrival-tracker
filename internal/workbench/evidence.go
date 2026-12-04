package workbench

import (
	"fmt"
	"sort"
	"strings"

	"arrivaltracker/internal/capture"
)

// evidenceFromShipment 把已取回的分批数据转成兜底证据图的数据。
//
// 调用时机：航司实时页面截图失败。此时分批数据本身是成功的
// （分批事件就是用它判出来的），渲染成图仍能给企微通知提供依据。
// captureErr 只用于图上标注原因，不参与数据组装。
func evidenceFromShipment(shipment *Shipment, captureErr error) *capture.Evidence {
	if shipment == nil {
		return nil
	}
	evidence := &capture.Evidence{
		AWB:         shipment.AWB,
		Airline:     textOf(shipment.AirlineName),
		Status:      textOf(shipment.Status),
		GeneratedAt: NowText(),
	}
	if captureErr != nil {
		evidence.Reason = firstLine(captureErr.Error())
	}

	// 与消息口径一致：优先有效批次，全失败时退回全部批次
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

	seen := map[string]bool{}
	milestones := make([]capture.EvidenceMilestone, 0, 16)
	for index, batch := range batches {
		kind := textOf(batch.ArrivalKind)
		evidence.Batches = append(evidence.Batches, capture.EvidenceBatch{
			Label:     batchOrdinal(index, batch.BatchLabel),
			Flight:    textOf(batch.FlightNo),
			Route:     batchRoute(batch),
			Pieces:    textOfInt(batch.Pieces),
			Departure: textOf(batch.DepartureTime),
			Arrival:   textOf(batch.ArrivalTime),
			Kind:      kind,
			Status:    textOf(batch.Status),
			FetchedAt: batch.FetchedAt,
		})
		if evidence.SourceURL == "" {
			evidence.SourceURL = textOf(batch.SourceURL)
		}
		for _, raw := range batch.Milestones {
			item := capture.EvidenceMilestone{
				Time:    textOfAny(raw["time"]),
				Station: textOfAny(raw["station"]),
				Flight:  textOfAny(raw["flight"]),
				Event:   textOfAny(raw["event"]),
			}
			if item.Event == "" {
				continue
			}
			key := item.Time + "|" + item.Station + "|" + item.Flight + "|" + item.Event
			if seen[key] {
				continue
			}
			seen[key] = true
			milestones = append(milestones, item)
		}
	}
	if evidence.SourceURL == "" {
		evidence.SourceURL = textOf(shipment.SourceURL)
	}

	sort.SliceStable(milestones, func(left, right int) bool {
		if milestones[left].Time == milestones[right].Time {
			return false
		}
		if milestones[left].Time == "" {
			return false
		}
		if milestones[right].Time == "" {
			return true
		}
		return milestones[left].Time < milestones[right].Time
	})
	if len(milestones) > 40 {
		milestones = milestones[len(milestones)-40:]
	}
	evidence.Milestones = milestones
	return evidence
}

// batchRoute 拼批次航线（ICN → YYZ）。
func batchRoute(batch Batch) string {
	origin := strings.TrimSpace(textOf(batch.Origin))
	destination := strings.TrimSpace(textOf(batch.Destination))
	switch {
	case origin != "" && destination != "":
		return origin + " → " + destination
	case origin != "":
		return origin
	case destination != "":
		return destination
	}
	return ""
}

// firstLine 取错误信息第一行（截图失败原因可能多行）。
func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	if len(text) > 160 {
		text = text[:160]
	}
	return text
}

// textOfAny 取里程碑 map 里的字符串字段（存库 JSON 回读后是 any，
// 文本字段是 string，数字字段（如 pieces）转可读文本）。
func textOfAny(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed))
	}
}
