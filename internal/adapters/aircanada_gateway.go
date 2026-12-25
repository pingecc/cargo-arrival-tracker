package adapters

import (
	"sort"
	"strings"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/timestr"
)

// 加航网关（akamai-gw …/cargo/flights/tracking/{awb}?bookinginfo=true&flightinfo=true）
// 200 响应的专用解析（2026-11-26 用 014-24865153 真实报文校准，样例见 testdata）。
//
// 结构（trackingResponse 下四段）：
//   - bookingInfo.segments[]：订舱计划（订的航班可能与实际承运不同！）
//   - flightinfo.segments[]：订舱航班的计划/实际起降（实际没飞的航班也会列出）
//   - shipmentDetails：整票信息（件数、路由、可用时间）
//   - statusHistory[]：逐条事件——**分批信息只在这里**：中转站拆批后，
//     DEP/FAR 事件各带「实际承运航班 + 该航班件数」
//
// 分批判定：取到达目的站（routing.destination）的 FAR 事件，每个航班一行；
// 无 FAR 时退化用 AWA/NFD。首段（起运站→中转）与每批合并为一行。
const (
	acStatusDep = "DEP" // 起飞
	acStatusFar = "FAR" // 到达（货板到达）
	acStatusAwa = "AWA" // 可用
	acStatusNfd = "NFD" // 到货通知
)

// acGatewayFlight 一次实际承运（一段航班）的事件摘要。
type acGatewayFlight struct {
	flight      string // AC114
	depStation  string
	depTime     string // YYYY-MM-DD HH:MM（DEP 事件时间，实际）
	arrStation  string
	arrTime     string // YYYY-MM-DD HH:MM（FAR 事件时间，实际）
	pieces      int
	arrivalKind string // 实际
}

// acEvent statusHistory 里的一条事件（分批判定的原始素材）。
type acEvent struct {
	code    string
	date    string
	timeStr string
	station string
	flight  string
	pieces  int
}

// acRecordsFromGateway 把网关 JSON 转成「每批一条」的记录；解析不出返回 nil。
func acRecordsFromGateway(payload map[string]any) []map[string]any {
	response := anyval.AsMap(payload["trackingResponse"])
	if len(response) == 0 {
		return nil
	}
	details := anyval.AsMap(response["shipmentDetails"])
	routing := anyval.AsMap(details["routing"])
	destination := strings.ToUpper(timestr.Clean(anyval.AsString(anyval.AsMap(routing["destination"])["station"])))
	if destination == "" {
		return nil
	}
	origin := strings.ToUpper(timestr.Clean(anyval.AsString(anyval.AsMap(routing["origin"])["station"])))
	// 整票件数（订舱总量）：分批时各批件数之和可能只是已到部分。
	packageDetails := anyval.AsMap(anyval.AsMap(details["awbInfo"])["packageDetails"])
	totalPieces, _ := anyval.Int(packageDetails["pieces"])

	history := anyval.RawList(response["statusHistory"])

	events := make([]acEvent, 0, len(history))
	milestones := make([]map[string]any, 0, len(history))
	for _, raw := range history {
		item := anyval.AsMap(raw)
		detail := anyval.AsMap(item["statusDetail"])
		code := strings.ToUpper(timestr.Clean(anyval.AsString(detail["current"])))
		if code == "" {
			continue
		}
		date := timestr.Clean(anyval.AsString(detail["date"]))
		timeText := timestr.Clean(anyval.AsString(detail["time"]))
		station := strings.ToUpper(timestr.Clean(anyval.AsString(detail["stationCode"])))
		flight := acNormalizeFlight(anyval.AsString(detail["flight"]))
		pieces, _ := anyval.Int(detail["pieces"])
		events = append(events, acEvent{
			code:    code,
			date:    date,
			timeStr: timeText,
			station: station,
			flight:  flight,
			pieces:  pieces,
		})
		milestones = append(milestones, map[string]any{
			"time":    strings.TrimSpace(date + " " + timeText),
			"station": station,
			"flight":  flight,
			"event":   code,
			"desc":    strings.TrimSpace(anyval.AsString(detail["location"])),
		})
	}

	// 首段起飞：起运站的最早 DEP
	firstDeparture := ""
	for _, item := range events {
		if item.code == acStatusDep && origin != "" && item.station == origin && item.flight != "" {
			firstDeparture = strings.TrimSpace(item.date + " " + item.timeStr)
			break
		}
	}

	// 到达目的站的事件 = 批次。同一航班会有多条 FAR/AWA/NFD（AWA 常带整票件数），
	// 按航班分组，事件优先级 FAR > AWA > NFD，取该组第一条最高优先级事件。
	pickTime := func(e acEvent) string { return strings.TrimSpace(e.date + " " + e.timeStr) }
	precedence := func(code string) int {
		switch code {
		case acStatusFar:
			return 3
		case acStatusAwa:
			return 2
		case acStatusNfd:
			return 1
		}
		return 0
	}
	best := map[string]acEvent{}
	for _, item := range events {
		if item.station != destination || item.flight == "" || item.pieces <= 0 {
			continue
		}
		if precedence(item.code) == 0 {
			continue
		}
		current, exists := best[item.flight]
		if !exists || precedence(item.code) > precedence(current.code) {
			best[item.flight] = item
		}
	}
	if len(best) == 0 {
		// 落地但分批解析不出（目的站事件缺航班号或件数）：只要目的站有
		// FAR/AWA/NFD 事件就按已到港处理，用最新一条的实际时间作为落地时间，
		// 避免「货已落地、轨迹里也看得到，但落地时间是空的」。
		if arrival := acLandedArrivalTime(events, destination); arrival != "" {
			return acWithTotalPieces(acLandedRecords(origin, destination, arrival, milestones, details, events), totalPieces)
		}
		// 在途票：statusHistory 里还没有「到达目的站」的事件，但 flightinfo / bookingInfo
		// 已经给出预计（onTime）或计划（schedule）到达时间。用它们兜底，
		// 否则整票会被当成「解析不到航班段」直接失败，用户只看到落地时间为空。
		return acWithTotalPieces(acUpcomingRecords(response, origin, destination, milestones, events), totalPieces)
	}
	flights := make([]string, 0, len(best))
	for flight := range best {
		flights = append(flights, flight)
	}
	sort.Strings(flights)
	batches := make([]acGatewayFlight, 0, len(flights))
	for _, flight := range flights {
		item := best[flight]
		batches = append(batches, acGatewayFlight{
			flight:      flight,
			depStation:  origin,
			arrStation:  destination,
			arrTime:     pickTime(item),
			pieces:      item.pieces,
			arrivalKind: "实际",
		})
	}
	if len(batches) == 0 {
		return nil
	}
	sort.SliceStable(batches, func(left, right int) bool {
		return batches[left].arrTime < batches[right].arrTime
	})

	arrived := map[string]bool{}
	for _, batch := range batches {
		arrived[batch.flight] = true
	}
	sum := 0
	for _, batch := range batches {
		sum += batch.pieces
	}
	// 改配去重（2026-12-22 用户反馈 014-24971074：41 件整票先配 AC114 后改配
	// AC7310，YYZ 两条 FAR 各带 41 件，被误判成 2 批共 82 件）。已到件数之和
	// 超过整票件数说明是同一票货的多个历史航班，只保留最终实际承运（到达最晚）
	// 的那个航班，按整票一条记录输出。
	if totalPieces > 0 {
		if sum > totalPieces {
			last := batches[len(batches)-1]
			last.pieces = totalPieces
			batches = []acGatewayFlight{last}
		}
	}
	// 部分到达 + 剩余在途（2026-12-25 用户反馈 014-24865842：整票 20 件，
	// 12 件已到 YYZ，剩余 8 件改配 AC7310 预计 12-28 到）。已到各批合计小于
	// 整票时，从 flightinfo / bookingInfo 找剩余件数的航班补一条在途批次，
	// 否则整票会被当成「12 件已全部到齐」提前落地、停止跟踪。
	if totalPieces > 0 && len(batches) > 0 && sum < totalPieces {
		if flight, arrival, kind := acUpcomingRemaining(response, destination, arrived); arrival != "" {
			batches = append(batches, acGatewayFlight{
				flight:      flight,
				arrStation:  destination,
				arrTime:     arrival,
				pieces:      totalPieces - sum,
				arrivalKind: kind,
			})
			sort.SliceStable(batches, func(left, right int) bool {
				return batches[left].arrTime < batches[right].arrTime
			})
		}
	}

	status := acLatestStatusText(events)

	records := make([]map[string]any, 0, len(batches))
	for index, batch := range batches {
		flight := batch.flight
		if firstDeparture != "" {
			// 首段航班号：起运站 DEP 的航班（如 AC008）
			for _, item := range events {
				if item.code == acStatusDep && origin != "" && item.station == origin && item.flight != "" {
					if batch.flight != "" {
						flight = item.flight + "/" + batch.flight
					} else {
						flight = item.flight
					}
					break
				}
			}
		}
		pieces := batch.pieces
		if pieces <= 0 && totalPieces > 0 {
			pieces = totalPieces
		}
		label := ""
		if len(batches) > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(len(batches))
		}
		records = append(records, map[string]any{
			"flight_no":      flight,
			"origin":         origin,
			"destination":    destination,
			"departure_time": firstDeparture,
			"arrival_time":   batch.arrTime,
			"arrival_kind":   batch.arrivalKind,
			"status":         status,
			"pieces":         anyval.IntPtr(pieces),
			"batch_label":    label,
			"milestones":     milestones,
			"document_no":    acFormatAWB(anyval.AsString(details["awb"])),
		})
	}
	return acWithTotalPieces(records, totalPieces)
}

// acUpcomingRemaining 剩余在途件数的航班与到达时间：先 flightinfo（可带预计
// onTime），再退到 bookingInfo（只有计划）；排除已经实际到达的航班。
func acUpcomingRemaining(response map[string]any, destination string, exclude map[string]bool) (string, string, string) {
	var bestFlight, bestArrival, bestKind string
	for _, raw := range anyval.RawList(anyval.AsMap(response["flightinfo"])["segments"]) {
		segment := anyval.AsMap(raw)
		flight := acNormalizeFlight(anyval.AsString(segment["flight"]))
		if flight != "" && exclude[flight] {
			continue
		}
		for _, rawLeg := range anyval.RawList(segment["legs"]) {
			leg := anyval.AsMap(rawLeg)
			destinationLeg := anyval.AsMap(leg["destination"])
			station := strings.ToUpper(timestr.Clean(anyval.AsString(destinationLeg["station"])))
			if station == "" || station != destination {
				continue
			}
			arrival, kind := acPointValue(
				acTimePointOf(destinationLeg["onTime"], "预计"),
				acTimePointOf(destinationLeg["schedule"], "计划"),
			)
			if arrival == "" || arrival <= bestArrival {
				continue
			}
			bestFlight, bestArrival, bestKind = flight, arrival, kind
		}
	}
	if bestArrival != "" {
		return bestFlight, bestArrival, bestKind
	}
	for _, raw := range anyval.RawList(anyval.AsMap(response["bookingInfo"])["segments"]) {
		segment := anyval.AsMap(raw)
		station := strings.ToUpper(timestr.Clean(anyval.AsString(anyval.AsMap(segment["destination"])["station"])))
		if station == "" || station != destination {
			continue
		}
		info := anyval.AsMap(segment["flightInfo"])
		flight := acNormalizeFlight(anyval.AsString(info["flight"]))
		if flight != "" && exclude[flight] {
			continue
		}
		arrival := acBookingArrival(info)
		if arrival == "" || arrival <= bestArrival {
			continue
		}
		bestFlight, bestArrival, bestKind = flight, arrival, "计划"
	}
	return bestFlight, bestArrival, bestKind
}

// acBookingArrival 订舱段的到达时间：flightInfo.date 是起飞日期，到达跨天时
// （到达时刻早于起飞时刻，如 12-27 21:30 起飞、12-28 04:10 到达）自动加一天。
func acBookingArrival(info map[string]any) string {
	date := timestr.Clean(anyval.AsString(info["date"]))
	arrive := timestr.Clean(anyval.AsString(anyval.AsMap(info["arrival"])["time"]))
	if date == "" || arrive == "" {
		return ""
	}
	arrival := date + " " + arrive
	depart := timestr.Clean(anyval.AsString(anyval.AsMap(info["departure"])["time"]))
	if depart != "" && len(date) == 10 && arrive < depart {
		if parsed, err := time.Parse("2006-01-02", date); err == nil {
			arrival = parsed.AddDate(0, 0, 1).Format("2006-01-02") + " " + arrive
		}
	}
	return arrival
}

// acWithTotalPieces 给记录补提单整票件数：分批运单各批 pieces 是各批件数，
// 已到批次的合计不等于整票，工作台汇总「总箱数」要用整票值。
func acWithTotalPieces(records []map[string]any, total int) []map[string]any {
	if total <= 0 {
		return records
	}
	for _, record := range records {
		record["total_pieces"] = anyval.IntPtr(total)
	}
	return records
}

// acLandedArrivalTime 目的站最新一条到达事件（FAR > AWA > NFD）的实际时间。
func acLandedArrivalTime(events []acEvent, destination string) string {
	pickTime := func(e acEvent) string { return strings.TrimSpace(e.date + " " + e.timeStr) }
	precedence := func(code string) int {
		switch code {
		case acStatusFar:
			return 3
		case acStatusAwa:
			return 2
		case acStatusNfd:
			return 1
		}
		return 0
	}
	best := ""
	for _, item := range events {
		if item.station != destination || precedence(item.code) == 0 {
			continue
		}
		if when := pickTime(item); when > best {
			best = when
		}
	}
	return best
}

// acLandedRecords 落地但分批信息不全时的整票记录：有落地时间，分批留给人工核对。
func acLandedRecords(
	origin, destination, arrival string,
	milestones []map[string]any,
	details map[string]any,
	events []acEvent,
) []map[string]any {
	// 航班号：首段起运站 DEP 的航班 + 目的站最后一条带航班号的到达事件
	flight := ""
	for _, item := range events {
		if item.code == acStatusDep && origin != "" && item.station == origin && item.flight != "" {
			flight = item.flight
			break
		}
	}
	for _, item := range events {
		if item.station == destination && item.flight != "" {
			if flight != "" && item.flight != flight {
				flight = flight + "/" + item.flight
			} else if flight == "" {
				flight = item.flight
			}
		}
	}
	packageDetails := anyval.AsMap(anyval.AsMap(details["awbInfo"])["packageDetails"])
	pieces, _ := anyval.Int(packageDetails["pieces"])
	record := map[string]any{
		"flight_no":      flight,
		"origin":         origin,
		"destination":    destination,
		"departure_time": acFirstDepartureTime(events, origin),
		"arrival_time":   arrival,
		"arrival_kind":   "实际",
		"status":         acLatestStatusText(events),
		"pieces":         anyval.IntPtr(pieces),
		"batch_label":    "",
	}
	if len(milestones) > 0 {
		record["milestones"] = milestones
	}
	if awb := acFormatAWB(anyval.AsString(details["awb"])); awb != "" {
		record["document_no"] = awb
	}
	return []map[string]any{record}
}

// acFirstDepartureTime 起运站最早一条 DEP 的实际时间。
func acFirstDepartureTime(events []acEvent, origin string) string {
	for _, item := range events {
		if item.code == acStatusDep && origin != "" && item.station == origin {
			return strings.TrimSpace(item.date + " " + item.timeStr)
		}
	}
	return ""
}

// acUpcomingRecords 在途票的兜底：从 flightinfo / bookingInfo 取预计或计划到达。
//
// flightinfo.segments[].legs[] 每段带 destination.inTime（实际）/ onTime（预计）/
// schedule（计划）与 origin.offTime / outTime / schedule；bookingInfo.segments[]
// 只有订舱计划（flightInfo.date + arrival.time）。两者都按「实际 > 预计 > 计划」取值。
func acUpcomingRecords(
	response map[string]any,
	origin, destination string,
	milestones []map[string]any,
	events []acEvent,
) []map[string]any {
	flight, arrival, arrivalKind, departure, departureKind := acUpcomingFromFlightInfo(response, origin, destination)
	if arrival == "" {
		flight, arrival, arrivalKind, departure, departureKind = acUpcomingFromBooking(response, destination)
	}
	if arrival == "" {
		return nil
	}
	status := acLatestStatusText(events)
	if status == "" {
		// 还没有任何事件：用时间轴倒推一个能看懂的阶段
		switch {
		case departure != "" && departureKind == "实际":
			status = "运输中（预计到达 " + destination + "）"
		case departure != "":
			status = "已订舱（待起飞）"
		default:
			status = "已订舱"
		}
	}
	record := map[string]any{
		"flight_no":      flight,
		"origin":         origin,
		"destination":    destination,
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         nil,
		"batch_label":    "",
	}
	if departureKind != "" {
		record["departure_kind"] = departureKind
	}
	if len(milestones) > 0 {
		record["milestones"] = milestones
	}
	return []map[string]any{record}
}

// acTimePoint 是网关里 {date,time} 形式的时间点。
type acTimePoint struct {
	date string
	time string
	kind string
}

// acPointValue 取第一个有时间的时间点（调用方按优先级传入）。
func acPointValue(points ...acTimePoint) (string, string) {
	for _, point := range points {
		value := strings.TrimSpace(point.date + " " + point.time)
		if strings.TrimSpace(value) != "" {
			return value, point.kind
		}
	}
	return "", ""
}

func acTimePointOf(raw any, kind string) acTimePoint {
	object := anyval.AsMap(raw)
	return acTimePoint{
		date: timestr.Clean(anyval.AsString(object["date"])),
		time: timestr.Clean(anyval.AsString(object["time"])),
		kind: kind,
	}
}

// acUpcomingFromFlightInfo 从 flightinfo 取最终到达目的站的一段（取最晚到达的那段）。
func acUpcomingFromFlightInfo(response map[string]any, origin, destination string) (string, string, string, string, string) {
	flightInfo := anyval.AsMap(response["flightinfo"])
	segments := anyval.RawList(flightInfo["segments"])

	var (
		bestFlight    string
		bestArrival   string
		bestArrKind   string
		bestDeparture string
		bestDepKind   string
	)
	var bestSchedule string
	for _, raw := range segments {
		segment := anyval.AsMap(raw)
		flight := acNormalizeFlight(anyval.AsString(segment["flight"]))
		for _, rawLeg := range anyval.RawList(segment["legs"]) {
			leg := anyval.AsMap(rawLeg)
			destinationLeg := anyval.AsMap(leg["destination"])
			station := strings.ToUpper(timestr.Clean(anyval.AsString(destinationLeg["station"])))
			if station == "" || station != destination {
				continue
			}
			arrival, arrivalKind := acPointValue(
				acTimePointOf(destinationLeg["inTime"], "实际"),
				acTimePointOf(destinationLeg["onTime"], "预计"),
				acTimePointOf(destinationLeg["schedule"], "计划"),
			)
			if arrival == "" {
				continue
			}
			schedule := acTimePointOf(destinationLeg["schedule"], "计划")
			scheduleText := strings.TrimSpace(schedule.date + " " + schedule.time)
			if bestArrival != "" && scheduleText != "" && scheduleText < bestSchedule {
				continue
			}
			originLeg := anyval.AsMap(leg["origin"])
			departure, departureKind := acPointValue(
				acTimePointOf(originLeg["offTime"], "实际"),
				acTimePointOf(originLeg["outTime"], "预计"),
				acTimePointOf(originLeg["schedule"], "计划"),
			)
			bestFlight, bestArrival, bestArrKind = flight, arrival, arrivalKind
			bestDeparture, bestDepKind, bestSchedule = departure, departureKind, scheduleText
		}
	}
	return bestFlight, bestArrival, bestArrKind, bestDeparture, bestDepKind
}

// acUpcomingFromBooking 退到订舱计划（bookingInfo.segments[].flightInfo）。
func acUpcomingFromBooking(response map[string]any, destination string) (string, string, string, string, string) {
	booking := anyval.AsMap(response["bookingInfo"])
	var (
		bestFlight  string
		bestArrival string
		bestDepart  string
	)
	for _, raw := range anyval.RawList(booking["segments"]) {
		segment := anyval.AsMap(raw)
		arriveStation := strings.ToUpper(timestr.Clean(anyval.AsString(anyval.AsMap(segment["destination"])["station"])))
		if arriveStation == "" || arriveStation != destination {
			continue
		}
		info := anyval.AsMap(segment["flightInfo"])
		date := timestr.Clean(anyval.AsString(info["date"]))
		arrive := timestr.Clean(anyval.AsString(anyval.AsMap(info["arrival"])["time"]))
		if arrive == "" {
			continue
		}
		arrival := strings.TrimSpace(date + " " + arrive)
		if bestArrival != "" && arrival <= bestArrival {
			continue
		}
		bestArrival = arrival
		bestFlight = acNormalizeFlight(anyval.AsString(info["flight"]))
		bestDepart = strings.TrimSpace(date + " " + timestr.Clean(anyval.AsString(anyval.AsMap(info["departure"])["time"])))
	}
	return bestFlight, bestArrival, "计划", bestDepart, "计划"
}

// acNormalizeFlight "AC114/20NOV26" → "AC114"；空值原样。
func acNormalizeFlight(raw string) string {
	flight := strings.ToUpper(timestr.Clean(raw))
	if index := strings.IndexByte(flight, '/'); index > 0 {
		flight = flight[:index]
	}
	return flight
}

// acFormatAWB "01424865153" → "014-24865153"。
func acFormatAWB(raw string) string {
	compact := timestr.Clean(raw)
	if len(compact) == 11 {
		return compact[:3] + "-" + compact[3:]
	}
	return compact
}

// acLatestStatusText 用最新一条事件拼整票状态。
func acLatestStatusText(events []acEvent) string {
	if len(events) == 0 {
		return ""
	}
	last := events[len(events)-1]
	text := last.code
	if last.station != "" {
		text += " @" + last.station
	}
	if last.date != "" || last.timeStr != "" {
		text += " " + strings.TrimSpace(last.date+" "+last.timeStr)
	}
	return text
}
