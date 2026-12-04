package adapters

import (
	"strconv"
	"strings"
	"time"

	"arrivaltracker/internal/timestr"
)

// 批次分组（南航 784 / 国航 999 共用口径）。
//
// 这两家的结果表都是「一行一个事件」，且同一批货的每条事件都带着同样的件数
// （南航的 Goods Status 表有 Piece 列，国航 cargoDetails 每行有 number）。
// 一票货分几趟飞时不同批次的件数不同，因此可以用件数把事件行归到各自的批次。

// batchKey 批次键：件数。
//
// 只认件数、不把重量并进键里：同一批货可能在中转站复磅（重量轻微不同），
// 按重量分组会把一批拆成两批；不同批次件数相同的概率远低于此，那种情况本来也分不出来。
type batchKey int

// batchGroup 一批货：批次件数 + 属于这批的行下标（按原顺序）。
type batchGroup struct {
	Pieces int
	Weight string
	Rows   []int
}

// groupRowsByBatch 按件数把行分成批次，按首次出现的顺序返回。
//
// 规则：
//   - 只有一种件数时返回一批（未分批）；
//   - 没有件数的行（如「Flight has taken off.」）先按航班号归到对应批次，
//     对不上时跟随前一个已归好的行；
//   - 件数恰好等于其它批次之和（且重量也对得上）的行是「整票合计行」，
//     并入第一批（只保留为里程碑，不参与该批件数）。
//
// flights 可为 nil；给了就用于给「没有件数的行」找归属。
func groupRowsByBatch(pieces []int, weights []string, flights []string) []batchGroup {
	order := make([]batchKey, 0, 4)
	position := map[batchKey]int{}
	for index := 0; index < len(pieces); index++ {
		if pieces[index] <= 0 {
			continue
		}
		key := batchKey(pieces[index])
		if _, exists := position[key]; exists {
			continue
		}
		position[key] = len(order)
		order = append(order, key)
	}
	if len(order) == 0 {
		return []batchGroup{{Rows: allRows(len(pieces))}}
	}
	if len(order) == 1 {
		row := firstRowWithPieces(pieces)
		return []batchGroup{{
			Pieces: pieces[row],
			Weight: weightAt(weights, row),
			Rows:   allRows(len(pieces)),
		}}
	}

	// 合计行：件数等于其它键之和，且（重量都能解析时）重量也对得上
	isTotal := make([]bool, len(order))
	for index, key := range order {
		sumPieces := 0
		sumWeight := 0.0
		usable := true
		for other, candidate := range order {
			if other == index {
				continue
			}
			sumPieces += int(candidate)
			row := keyRow(pieces, weights, candidate)
			value, err := strconv.ParseFloat(strings.TrimSpace(weightAt(weights, row)), 64)
			if err != nil {
				usable = false
				break
			}
			sumWeight += value
		}
		if int(key) != sumPieces {
			continue
		}
		if usable {
			row := keyRow(pieces, weights, key)
			value, err := strconv.ParseFloat(strings.TrimSpace(weightAt(weights, row)), 64)
			if err == nil {
				if diff := value - sumWeight; diff >= 0.5 || diff <= -0.5 {
					continue
				}
			}
		}
		isTotal[index] = true
	}

	groups := make([]batchGroup, 0, len(order))
	batchOfKey := make([]int, len(order))
	for index, key := range order {
		if isTotal[index] {
			batchOfKey[index] = -1
			continue
		}
		batchOfKey[index] = len(groups)
		row := keyRow(pieces, weights, key)
		groups = append(groups, batchGroup{Pieces: int(key), Weight: weightAt(weights, row)})
	}
	if len(groups) < 2 {
		row := firstRowWithPieces(pieces)
		return []batchGroup{{
			Pieces: pieces[row],
			Weight: weightAt(weights, row),
			Rows:   allRows(len(pieces)),
		}}
	}

	assign := make([]int, len(pieces))
	for index := range assign {
		assign[index] = -1
	}
	for index := 0; index < len(pieces); index++ {
		if pieces[index] <= 0 {
			continue
		}
		batch := batchOfKey[position[batchKey(pieces[index])]]
		if batch < 0 {
			batch = 0 // 整票合计行并到第一批，只作为里程碑保留
		}
		assign[index] = batch
	}

	// 没有件数的行：先按航班号找同批次里的同一航班，找不到就跟随前一个已归好的行
	for index := 0; index < len(pieces); index++ {
		if assign[index] >= 0 {
			continue
		}
		flight := flightAt(flights, index)
		if flight == "" {
			continue
		}
		match := -1
		for batchIndex := range groups {
			for row := range assign {
				if assign[row] != batchIndex || flightAt(flights, row) != flight {
					continue
				}
				if match >= 0 && match != batchIndex {
					match = -2 // 同一航班号出现在多批里，无法据此判断
				} else {
					match = batchIndex
				}
			}
			if match == -2 {
				break
			}
		}
		if match >= 0 {
			assign[index] = match
		}
	}
	previous := -1
	for index := range assign {
		if assign[index] >= 0 {
			previous = assign[index]
			continue
		}
		if previous >= 0 {
			assign[index] = previous
		}
	}
	next := -1
	for index := len(assign) - 1; index >= 0; index-- {
		if assign[index] >= 0 {
			next = assign[index]
			continue
		}
		if next >= 0 {
			assign[index] = next
		}
	}
	for index, batch := range assign {
		if batch < 0 || batch >= len(groups) {
			continue
		}
		groups[batch].Rows = append(groups[batch].Rows, index)
	}
	return groups
}

func allRows(count int) []int {
	rows := make([]int, 0, count)
	for index := 0; index < count; index++ {
		rows = append(rows, index)
	}
	return rows
}

func firstRowWithPieces(pieces []int) int {
	for index, value := range pieces {
		if value > 0 {
			return index
		}
	}
	return 0
}

// keyRow 找某个件数第一次出现的行（用于取重量原文）。
func keyRow(pieces []int, weights []string, key batchKey) int {
	for index := range pieces {
		if pieces[index] == int(key) {
			return index
		}
	}
	return 0
}

func flightAt(flights []string, index int) string {
	if index < 0 || index >= len(flights) {
		return ""
	}
	return strings.TrimSpace(flights[index])
}

func weightAt(weights []string, index int) string {
	if index < 0 || index >= len(weights) {
		return ""
	}
	return weights[index]
}

// batchLabelOf 批次号：只有一批时为空（未分批）。
func batchLabelOf(position, total int) string {
	if total <= 1 {
		return ""
	}
	return itoaInt(position+1) + "/" + itoaInt(total)
}

// milestone 单条运输节点事件（东航 112 / 南航 784 共用）。
type milestone struct {
	Time    string
	Station string
	Flight  string
	Event   string
	Desc    string
	// Pieces/Weight 是该事件对应的件数与重量；南航/国航的分批判定靠它们。
	Pieces int
	Weight string
}

func (m milestone) asMap() map[string]any {
	item := map[string]any{
		"time":    m.Time,
		"station": m.Station,
		"flight":  m.Flight,
		"event":   m.Event,
	}
	if m.Pieces > 0 {
		item["pieces"] = m.Pieces
	}
	if m.Desc != "" {
		item["desc"] = m.Desc
	}
	return item
}

func milestoneMaps(items []milestone) []map[string]any {
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		result = append(result, item.asMap())
	}
	return result
}

// uniqueFlights 按出现顺序去重航班号。
func uniqueFlights(items []milestone) string {
	seen := map[string]bool{}
	flights := make([]string, 0, len(items))
	for _, item := range items {
		flight := strings.TrimSpace(item.Flight)
		if flight == "" || seen[flight] {
			continue
		}
		seen[flight] = true
		flights = append(flights, flight)
	}
	return strings.Join(flights, "/")
}

// lastMilestone 返回最后一个满足条件的节点。
func lastMilestone(items []milestone, predicate func(milestone) bool) *milestone {
	for index := len(items) - 1; index >= 0; index-- {
		if predicate(items[index]) {
			return &items[index]
		}
	}
	return nil
}

// firstMilestone 返回第一个满足条件的节点。
func firstMilestone(items []milestone, predicate func(milestone) bool) *milestone {
	for index := range items {
		if predicate(items[index]) {
			return &items[index]
		}
	}
	return nil
}

// checkAWBCheckDigit 航空运单号模 7 校验：序号前 7 位 mod 7 == 第 8 位。
func checkAWBCheckDigit(serial string) bool {
	if len(serial) != 8 {
		return false
	}
	head, err := strconv.Atoi(serial[:7])
	if err != nil {
		return false
	}
	tail, err := strconv.Atoi(serial[7:])
	if err != nil {
		return false
	}
	return head%7 == tail
}

// milestoneRecord 把里程碑汇总成一行结果（两个站点共用口径）。
//
// 起飞取**首程**离港节点（第一个出发/起飞/departed，即货物离开始发地的时间；
// 用户确认口径 2026-11-20），没有离港节点时才回退用收运/收货时间近似；
// 出发地即该首程离港站；落地优先取「货物到达」，没有才取最后一个到达节点；
// 航班号按出现顺序用 / 连接；状态按「已交付 > 已落地 > 最后一个节点」推导。
func milestoneRecord(
	items []milestone,
	statusOf func([]milestone) string,
) map[string]any {
	var departureTime, origin string
	isDeparture := func(m milestone) bool { return isActualDepartureEvent(m.Event) }
	if first := firstMilestone(items, func(m milestone) bool { return true }); first != nil {
		origin = first.Station
	}
	// 收货永远早于起飞，混合取最早会把收货时间当成起飞时间（112-95642120 实测踩坑）。
	if firstDep := firstMilestone(items, isDeparture); firstDep != nil {
		departureTime = firstDep.Time
		origin = firstNonEmpty(firstDep.Station, origin)
	} else if receipt := firstMilestone(items, func(m milestone) bool {
		return isCargoReceiptEvent(m.Event)
	}); receipt != nil {
		departureTime = receipt.Time
		origin = firstNonEmpty(receipt.Station, origin)
	}
	if departureTime == "" && len(items) > 0 {
		departureTime = items[0].Time
	}

	// 落地优先取「货物到达」（货物抵达目的机场等待清关）；
	// 112-95099605 实测：次日的「到达」节点时间更晚，按最后一条会取错。
	arrivalTime, destination := "", ""
	isCargoArrival := func(m milestone) bool { return isCargoArrivalEvent(m.Event) }
	isArrival := func(m milestone) bool { return isArrivalEvent(m.Event) }
	if arrival := lastMilestone(items, isCargoArrival); arrival != nil {
		arrivalTime = arrival.Time
		destination = arrival.Station
	} else if arrival := lastMilestone(items, isArrival); arrival != nil {
		arrivalTime = arrival.Time
		destination = arrival.Station
	}

	arrivalKind := ""
	if arrivalTime != "" {
		arrivalKind = arrivalKindFromEvent(arrivalEventText(items, arrivalTime))
	}

	return map[string]any{
		"flight_no":      uniqueFlights(items),
		"origin":         strings.TrimSpace(origin),
		"destination":    strings.TrimSpace(destination),
		"departure_time": normalizeMilestoneTime(departureTime),
		"arrival_time":   normalizeMilestoneTime(arrivalTime),
		"arrival_kind":   arrivalKind,
		"status":         statusOf(items),
		"pieces":         nil,
		"batch_label":    "",
		"milestones":     milestoneMaps(items),
	}
}

// arrivalKindFromEvent 按节点文案判断落地口径：
// 含「预计/estimate/eta」→ 预计，含「计划/schedule/plan」→ 计划，其余视为已发生的实际。
//
// 为什么不一律写「实际」：112/784 的节点表目前只有已发生事件，但一旦站点开始下发
// 「预计到达」节点，硬编码「实际」会把在途票标成已落地（还会触发自动停止跟踪）。
func arrivalKindFromEvent(text string) string {
	lowered := strings.ToLower(strings.TrimSpace(text))
	switch {
	case strings.Contains(lowered, "预计") ||
		strings.Contains(lowered, "estimate") ||
		strings.Contains(lowered, "expected") ||
		strings.Contains(lowered, "eta"):
		return "预计"
	case strings.Contains(lowered, "计划") ||
		strings.Contains(lowered, "schedule") ||
		strings.Contains(lowered, "planned"):
		return "计划"
	}
	return "实际"
}

// arrivalEventText 拼出产生该落地时间的节点文案（事件名 + 描述），用于判类。
func arrivalEventText(items []milestone, arrivalTime string) string {
	for index := len(items) - 1; index >= 0; index-- {
		item := items[index]
		if strings.TrimSpace(item.Time) != strings.TrimSpace(arrivalTime) {
			continue
		}
		if !isArrivalEvent(item.Event) && !isCargoArrivalEvent(item.Event) {
			continue
		}
		return strings.TrimSpace(item.Event + " " + item.Desc)
	}
	return ""
}

// normalizeMilestoneTime 统一成 "YYYY-MM-DD HH:MM"；无法识别时原样返回。
func normalizeMilestoneTime(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	display, parsed := timestr.Normalize(text, nil, time.Now())
	if parsed == nil {
		return text
	}
	return display
}

// isActualDepartureEvent / isCargoReceiptEvent 拆分出发类节点：
// 前者是真正的航班离港（出发/起飞/departed），后者是货进仓（收货/收运/received）。
// milestoneRecord 按「先离港、后收运兜底」的优先级取起飞时间。
func isActualDepartureEvent(event string) bool {
	lowered := strings.ToLower(strings.TrimSpace(event))
	return strings.Contains(lowered, "depart") ||
		strings.Contains(lowered, "出发") ||
		strings.Contains(lowered, "起飞")
}

func isCargoReceiptEvent(event string) bool {
	lowered := strings.ToLower(strings.TrimSpace(event))
	return strings.Contains(lowered, "received") ||
		strings.Contains(lowered, "收货") ||
		strings.Contains(lowered, "收运")
}

// isDepartureEvent / isArrivalEvent / isDeliveredEvent 用中英文关键词判断节点类型，
// 东航（中文）与南航（英文）共用。isDepartureEvent = 离港 ∪ 收运（宽口径，
// 供尚未起飞时的兜底判断使用，如 virgin 的事件挑选）。
func isDepartureEvent(event string) bool {
	return isActualDepartureEvent(event) || isCargoReceiptEvent(event)
}

// isCargoArrivalEvent 货物到达（货物抵达目的机场、待清关交付），比泛指的「到达」更准确。
func isCargoArrivalEvent(event string) bool {
	return strings.Contains(strings.TrimSpace(event), "货物到达")
}

func isArrivalEvent(event string) bool {
	lowered := strings.ToLower(strings.TrimSpace(event))
	switch {
	case strings.Contains(lowered, "arriv"),
		strings.Contains(lowered, "到达"),
		strings.Contains(lowered, "rcf"):
		return true
	}
	return false
}

func isDeliveredEvent(event string) bool {
	lowered := strings.ToLower(strings.TrimSpace(event))
	switch {
	case strings.Contains(lowered, "picked up"),
		strings.Contains(lowered, "delivered"),
		strings.Contains(lowered, "提取"),
		strings.Contains(lowered, "交付"):
		return true
	}
	return false
}

// commonStatusOf 通用状态推导：已交付 > 已落地 > 最后一个节点文案。
func commonStatusOf(items []milestone) string {
	if lastMilestone(items, func(m milestone) bool { return isDeliveredEvent(m.Event) }) != nil {
		return "已交付"
	}
	if lastMilestone(items, func(m milestone) bool { return isArrivalEvent(m.Event) }) != nil {
		return "已落地"
	}
	if len(items) > 0 {
		return firstNonEmpty(items[len(items)-1].Event, "运输中")
	}
	return ""
}
