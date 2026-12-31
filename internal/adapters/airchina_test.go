package adapters

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 夹具说明：
//
//   - airChinaFixtureQuery 是 999-96191351 的真实响应（2026-11-20 采集，
//     CAN→PEK→YVR，CA1328/CA991，48 件 983kg）；
//   - airChinaFixtureNotFound 是 999-99999992（模 7 合法但不存在的单号）的真实响应，
//     variableVal 里仍有一条，但 baseInfo 没有起降站、也没有 cargoDetails。
//
// 两者都直接抓自页面会话，原样内联，避免单测依赖外网。
const airChinaFixtureQuery = `{"status":1,"message":"成功","data":{"task_qwjh5d7rt5":[],"task_8xqp9mb5ke4":[],"task_8i3l1cv68nl":[{"variableType":"input","variableName":"运单数据","children":[],"joinResultSet":1,"childShow":false,"variableId":"result","variableVal":[{"baseInfo":{"startAddress":"CAN","destination":"YVR","number":"48","weight":"983","weightUnit":"K","awbNumber":"999-96191351"},"cargoDetails":[{"status":"MAN(Manifested)","site":"CAN","number":"48","weight":"983","flight":"CA1328/14Nov","time":"2026-11-14 16:38","sortTime":"2026-11-14 16:38:00","weightUnit":"K"},{"status":"DEP(Departed)","site":"CAN","number":"48","weight":"983","flight":"CA1328/14Nov","time":"2026-11-14 18:56","sortTime":"2026-11-14 18:56:00","weightUnit":"K"},{"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-14 19:54","sortTime":"2026-11-14 19:54:00","weightUnit":"K"},{"status":"RCF(Received)","site":"PEK","number":"48","weight":"983","flight":"CA1328","time":"2026-11-14 21:29","sortTime":"2026-11-14 21:29:00","weightUnit":"K"},{"status":"RCF(Received)","site":"PEK","number":"48","weight":"983","flight":"CA1328","time":"2026-11-14 22:23","sortTime":"2026-11-14 22:23:00","weightUnit":"K"},{"status":"RCF(Received)","site":"YVR","number":"48","weight":"983","flight":"CA991","time":"2026-11-15 09:57","sortTime":"2026-11-15 09:57:00","weightUnit":"K"},{"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 10:42","sortTime":"2026-11-15 10:42:00","weightUnit":"K"},{"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 12:35","sortTime":"2026-11-15 12:35:00","weightUnit":"K"},{"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 12:49","sortTime":"2026-11-15 12:49:00","weightUnit":"K"},{"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 13:14","sortTime":"2026-11-15 13:14:00","weightUnit":"K"},{"status":"DEP(Departed)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 14:59","sortTime":"2026-11-15 14:59:00","weightUnit":"K"},{"status":"RCF(Received)","site":"YVR","number":"48","weight":"983","flight":"CA991","time":"2026-11-15 19:21","sortTime":"2026-11-15 19:21:00","weightUnit":"K"},{"status":"NFD(Notified)","site":"YVR","number":"48","weight":"983","time":"2026-11-16 12:15","sortTime":"2026-11-16 12:15:00","weightUnit":"K"},{"status":"DLV(Delivered)","site":"YVR","number":"48","weight":"983","time":"2026-11-16 14:03","sortTime":"2026-11-16 14:03:00","weightUnit":"K"}],"linkedList":[{"name":"RCS","children":[{"label":"RCS","labelName":"Received","isAlone":false,"active":false}]},{"name":"DEP","children":[{"label":"DEP","labelName":"Departed","isAlone":false,"airportName":"CAN","airpotName":"CA1328/14Nov","time":"2026-11-14","flightDate":"2026-11-14","count":"48","weight":"983","active":true,"flightNumber":"1328"}]},{"name":"RCF","children":[{"label":"RCF","labelName":"Received","isAlone":false,"airportName":"PEK","time":"2026-11-14","count":"96","weight":"1966.0","active":true,"flightNumber":"1328"}]},{"name":"DEP","children":[{"label":"DEP","labelName":"Departed","isAlone":false,"airportName":"PEK","airpotName":"CA991/15Nov","time":"2026-11-15","flightDate":"2026-11-15","count":"48","weight":"983","active":true,"flightNumber":"991"}]},{"name":"RCF","children":[{"label":"RCF","labelName":"Received","isAlone":false,"airportName":"YVR","time":"2026-11-15","count":"96","weight":"1966.0","active":true,"flightNumber":"991"}]},{"name":"NFD","children":[{"label":"NFD","labelName":"Notified","isAlone":false,"airportName":"YVR","time":"2026-11-16","count":"48","weight":"983","active":true}]},{"name":"DLV","children":[{"label":"DLV","labelName":"Delivered","isAlone":false,"airportName":"YVR","time":"2026-11-16","count":"48","weight":"983","active":true}]}]}]}]}}`

const airChinaFixtureNotFound = `{"status":1,"message":"成功","data":{"task_qwjh5d7rt5":[],"task_8xqp9mb5ke4":[],"task_8i3l1cv68nl":[{"variableType":"input","variableName":"运单数据","children":[],"joinResultSet":1,"childShow":false,"variableId":"result","variableVal":[{"baseInfo":{"number":"0","weight":"0","weightUnit":"","awbNumber":"999-99999992"},"linkedList":[{"name":"RCS","children":[{"label":"RCS","labelName":"Received","isAlone":false,"active":false}]},{"name":"DEP","children":[{"label":"DEP","labelName":"Departed","isAlone":false,"active":false}]},{"name":"RCF","children":[{"label":"RCF","labelName":"Received","isAlone":false,"active":false}]},{"name":"NFD","children":[{"label":"NFD","labelName":"Notified","isAlone":false,"active":false}]},{"name":"DLV","children":[{"label":"DLV","labelName":"Delivered","isAlone":false,"active":false}]}]}]}]}}`

// airChinaFixtureLinkedOnly 只带里程碑图（linkedList）与订舱信息（bookingInfos）的形状：
// 航班号只能从 linkedList 的 airpotName 或订舱信息里取，时间只有日期。
const airChinaFixtureLinkedOnly = `{"status":1,"message":"成功","data":{"task_8i3l1cv68nl":[{"variableVal":[{
	"baseInfo":{"startAddress":"CAN","destination":"YVR","number":"96","weight":"1966","weightUnit":"K","awbNumber":"999-96191351"},
	"bookingInfos":[
		{"startAddress":"CAN","destination":"PEK","number":"96","weight":"1966.0","flight":"CA1328/14Nov","status":""},
		{"startAddress":"PEK","destination":"YVR","number":"96","weight":"1966.0","flight":"CA991/15Nov","status":"Confirmed"}
	],
	"linkedList":[
		{"name":"RCS","children":[{"label":"RCS","labelName":"Received","isAlone":false,"airportName":"CAN","time":"2026-11-14","count":"96","active":true}]},
		{"name":"DEP","children":[{"label":"DEP","labelName":"Departed","airportName":"CAN","time":"2026-11-14","count":"96","airpotName":"CA1328/14Nov","flightNumber":"1328","active":true}]},
		{"name":"RCF","children":[{"label":"RCF","labelName":"Received","airportName":"PEK","time":"2026-11-14","count":"96","active":true}]},
		{"name":"DEP","children":[{"label":"DEP","labelName":"Departed","airportName":"PEK","time":"2026-11-15","count":"96","airpotName":"CA991/15Nov","flightNumber":"991","active":true}]},
		{"name":"RCF","children":[{"label":"RCF","labelName":"Received","airportName":"YVR","time":"2026-11-15","count":"96","active":true}]},
		{"name":"DLV","children":[{"label":"DLV","labelName":"Delivered","airportName":"YVR","time":"2026-11-16","count":"96","active":true}]}
	]
}]}]}}`

// TestAirChinaRealResponseParsing 真实响应 999-96191351 的解析口径。
func TestAirChinaRealResponseParsing(t *testing.T) {
	payload := mustJSON(t, airChinaFixtureQuery)
	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.Local)

	records := buildAirChinaRecords(payload, now)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]

	cases := []struct{ key, want string }{
		{"flight_no", "CA1328/CA991"},          // 两程航班按时间顺序用 / 连接
		{"origin", "CAN"},                      // 起运港
		{"destination", "YVR"},                 // 目的港
		{"departure_time", "2026-11-14 18:56"}, // 首个 DEP（CAN 起飞）
		{"arrival_time", "2026-11-15 19:21"},   // 最后一个 RCF 且在 YVR
		{"arrival_kind", "实际"},
		{"status", "已交付"}, // 最后一条是 DLV(Delivered)
	}
	for _, item := range cases {
		if got := recordString(record, item.key); got != item.want {
			t.Errorf("%s = %q，期望 %q", item.key, got, item.want)
		}
	}
	if got := recordInt(record, "pieces"); got != 48 {
		t.Errorf("pieces = %d，期望 48", got)
	}

	milestones, ok := record["milestones"].([]map[string]any)
	if !ok {
		t.Fatalf("milestones 类型 = %T", record["milestones"])
	}
	if len(milestones) != 14 {
		t.Fatalf("milestones 条数 = %d，期望 14", len(milestones))
	}
	first, last := milestones[0], milestones[len(milestones)-1]
	if got := recordString(first, "event"); got != "MAN(Manifested)" {
		t.Errorf("首个节点 = %q", got)
	}
	if got := recordString(first, "time"); got != "2026-11-14 16:38" {
		t.Errorf("首个节点时间 = %q", got)
	}
	if got := recordString(last, "event"); got != "DLV(Delivered)" {
		t.Errorf("末个节点 = %q", got)
	}
	if got := recordString(last, "station"); got != "YVR" {
		t.Errorf("末个节点站点 = %q", got)
	}
}

// TestAirChinaNotFoundResponse 不存在的单号（真实响应）不能产出记录。
// 国航真实响应节选（999-97147886）：整票 41 件，29 件走 CA1392/CA991、
// 12 件走 CA1322/CA991，两批各自到 YVR。cargoDetails 每行的 number/weight 就是该批的件数/重量。
const airChinaSplitFixture = `{"status":1,"message":"成功","data":{"task_8i3l1cv68nl":[{"variableVal":[{
	"baseInfo":{"startAddress":"CAN","destination":"YVR","number":"41","weight":"709","weightUnit":"K","awbNumber":"999-97147886"},
	"cargoDetails":[
		{"status":"MAN(Manifested)","site":"CAN","number":"29","weight":"482","flight":"CA1392/14Nov","time":"2026-11-14 15:56","sortTime":"2026-11-14 15:56:00"},
		{"status":"DEP(Departed)","site":"CAN","number":"29","weight":"482","flight":"CA1392/14Nov","time":"2026-11-14 18:13","sortTime":"2026-11-14 18:13:00"},
		{"status":"RCF(Received)","site":"YVR","number":"29","weight":"482","flight":"CA991","time":"2026-11-15 09:57","sortTime":"2026-11-15 09:57:00"},
		{"status":"DEP(Departed)","site":"PEK","number":"29","weight":"482","flight":"CA991/15Nov","time":"2026-11-15 14:59","sortTime":"2026-11-15 14:59:00"},
		{"status":"RCF(Received)","site":"YVR","number":"29","weight":"482","flight":"CA991","time":"2026-11-15 15:16","sortTime":"2026-11-15 15:16:00"},
		{"status":"DLV(Delivered)","site":"YVR","number":"29","weight":"482","time":"2026-11-17 17:27","sortTime":"2026-11-17 17:27:00"},
		{"status":"MAN(Manifested)","site":"CAN","number":"12","weight":"227","flight":"CA1322/15Nov","time":"2026-11-15 11:41","sortTime":"2026-11-15 11:41:00"},
		{"status":"DEP(Departed)","site":"CAN","number":"12","weight":"227","flight":"CA1322/15Nov","time":"2026-11-15 14:08","sortTime":"2026-11-15 14:08:00"},
		{"status":"DEP(Departed)","site":"PEK","number":"12","weight":"227","flight":"CA991/16Nov","time":"2026-11-16 14:11","sortTime":"2026-11-16 14:11:00"},
		{"status":"RCF(Received)","site":"YVR","number":"12","weight":"227","flight":"CA991","time":"2026-11-16 18:25","sortTime":"2026-11-16 18:25:00"},
		{"status":"DLV(Delivered)","site":"YVR","number":"12","weight":"227","time":"2026-11-17 17:27","sortTime":"2026-11-17 17:27:00"}
	]
}]}]}}`

// TestAirChinaSplitShipmentBatches 国航分批：29 件与 12 件各一批，件数与落地时间分别取各自的。
func TestAirChinaSplitShipmentBatches(t *testing.T) {
	payload := mustJSON(t, airChinaSplitFixture)
	records := buildAirChinaRecords(payload, time.Now())
	if len(records) != 2 {
		t.Fatalf("分批运单应拆成 2 批，实际 %d", len(records))
	}

	first, second := records[0], records[1]
	for key, want := range map[string]string{
		"batch_label":    "1/2",
		"flight_no":      "CA1392/CA991",
		"origin":         "CAN",
		"destination":    "YVR",
		"departure_time": "2026-11-14 18:13",
		"arrival_time":   "2026-11-15 15:16",
		"arrival_kind":   "实际",
		"status":         "已交付",
	} {
		if got := recordString(first, key); got != want {
			t.Errorf("第 1 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(first, "pieces"); got != 29 {
		t.Errorf("第 1 批 pieces = %d，期望 29", got)
	}

	for key, want := range map[string]string{
		"batch_label":    "2/2",
		"flight_no":      "CA1322/CA991",
		"departure_time": "2026-11-15 14:08",
		"arrival_time":   "2026-11-16 18:25",
		"arrival_kind":   "实际",
	} {
		if got := recordString(second, key); got != want {
			t.Errorf("第 2 批 %s = %q，期望 %q", key, got, want)
		}
	}
	if got := recordInt(second, "pieces"); got != 12 {
		t.Errorf("第 2 批 pieces = %d，期望 12", got)
	}
	if total := recordInt(first, "pieces") + recordInt(second, "pieces"); total != 41 {
		t.Errorf("两批件数合计 = %d，期望 41", total)
	}
}

func TestAirChinaNotFoundResponse(t *testing.T) {
	payload := mustJSON(t, airChinaFixtureNotFound)
	records := buildAirChinaRecords(payload, time.Now())
	if len(records) != 0 {
		t.Fatalf("记录数 = %d，期望 0：%v", len(records), records)
	}
}

// TestAirChinaLinkedOnlyFallback 只有里程碑图时仍能给出航班与日期级时间。
func TestAirChinaLinkedOnlyFallback(t *testing.T) {
	payload := mustJSON(t, airChinaFixtureLinkedOnly)
	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.Local)

	records := buildAirChinaRecords(payload, now)
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got := recordString(record, "flight_no"); got != "CA1328/CA991" {
		t.Errorf("flight_no = %q（应取自 linkedList 的 airpotName）", got)
	}
	if got := recordString(record, "departure_time"); got != "2026-11-14" {
		t.Errorf("departure_time = %q", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-11-15" {
		t.Errorf("arrival_time = %q", got)
	}
	if got := recordString(record, "status"); got != "已交付" {
		t.Errorf("status = %q", got)
	}
	if got := recordInt(record, "pieces"); got != 96 {
		t.Errorf("pieces = %d", got)
	}
}

// TestAirChinaBookingFlightFallback 连 linkedList 都没有航班号时退到订舱信息。
func TestAirChinaBookingFlightFallback(t *testing.T) {
	payload := map[string]any{
		"status": float64(1),
		"data": map[string]any{
			airChinaQueryKey: []any{
				map[string]any{"variableVal": []any{
					map[string]any{
						"baseInfo": map[string]any{
							"startAddress": "PEK", "destination": "FRA", "number": "12", "awbNumber": "999-12345678",
						},
						"bookingInfos": []any{
							map[string]any{"startAddress": "PEK", "destination": "FRA", "flight": "CA931/20Nov", "status": "Confirmed"},
						},
					},
				}},
			},
		},
	}
	records := buildAirChinaRecords(payload, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got := recordString(record, "flight_no"); got != "CA931" {
		t.Errorf("flight_no = %q", got)
	}
	if got := recordString(record, "origin"); got != "PEK" {
		t.Errorf("origin = %q", got)
	}
	if got := recordString(record, "departure_time"); got != "" {
		t.Errorf("还没起飞时 departure_time 应为空，实际 %q", got)
	}
	if got := recordString(record, "arrival_kind"); got != "" {
		t.Errorf("还没落地时 arrival_kind 应为空，实际 %q", got)
	}
	if got := recordInt(record, "pieces"); got != 12 {
		t.Errorf("pieces = %d", got)
	}
}

// TestAirChinaShipmentsShapeTolerance 节点名变化 / data 为数组时也能兜住。
func TestAirChinaShipmentsShapeTolerance(t *testing.T) {
	renamed := map[string]any{
		"data": map[string]any{
			"task_something_else": []any{
				map[string]any{"variableVal": []any{
					map[string]any{"baseInfo": map[string]any{"startAddress": "CAN", "destination": "LAX"}},
				}},
			},
		},
	}
	shipments := airChinaShipments(renamed)
	if len(shipments) != 1 {
		t.Fatalf("重命名节点时 shipments = %d，期望 1", len(shipments))
	}

	direct := map[string]any{
		"data": []any{
			map[string]any{"variableVal": []any{
				map[string]any{"baseInfo": map[string]any{"startAddress": "CAN", "destination": "LAX"}},
			}},
		},
	}
	if len(airChinaShipments(direct)) != 1 {
		t.Fatalf("data 为数组时未能取到运单")
	}

	empty := map[string]any{"status": float64(1), "data": map[string]any{}}
	if shipments := airChinaShipments(empty); len(shipments) != 0 {
		t.Fatalf("空 data 不应有运单，实际 %d", len(shipments))
	}
	if records := buildAirChinaRecords(nil, time.Now()); len(records) != 0 {
		t.Fatalf("nil payload 不应有记录")
	}
}

// TestAirChinaArrivalSkipsInterimAndStale 落地时间取「目的地机场 + 不早于起飞」的到达节点。
func TestAirChinaArrivalSkipsInterimAndStale(t *testing.T) {
	events := []airChinaEvent{
		{When: "2026-11-14 18:56", Code: "DEP", Site: "CAN", Flight: "CA1328"},
		{When: "2026-11-14 21:29", Code: "RCF", Site: "PEK", Flight: "CA1328"}, // 中转过站，不算落地
		{When: "2026-11-15 09:57", Code: "RCF", Site: "YVR", Flight: "CA991"},  // 早于起飞，脏数据
		{When: "2026-11-15 14:59", Code: "DEP", Site: "PEK", Flight: "CA991"},
		{When: "2026-11-15 19:21", Code: "RCF", Site: "YVR", Flight: "CA991"},
	}
	if got := airChinaArrivalTime(events, "YVR", "2026-11-14 18:56"); got != "2026-11-15 19:21" {
		t.Errorf("落地时间 = %q", got)
	}

	// 目的地还没有到达节点时不能把中转过站当落地
	transit := []airChinaEvent{
		{When: "2026-11-14 18:56", Code: "DEP", Site: "CAN"},
		{When: "2026-11-14 21:29", Code: "RCF", Site: "PEK"},
	}
	if got := airChinaArrivalTime(transit, "YVR", "2026-11-14 18:56"); got != "" {
		t.Errorf("在途运单的落地时间应为空，实际 %q", got)
	}

	// 目的地为空时退到最后一个到达节点
	if got := airChinaArrivalTime(transit, "", ""); got != "2026-11-14 21:29" {
		t.Errorf("无目的港时落地时间 = %q", got)
	}
}

// TestAirChinaReroutedPastBookingDestination 用户反馈 999-98287232：baseInfo 的目的站
// 是 PEK，但货到 PEK 后被改配 CA993 继续飞 YYZ 并已签收（DLV）。
// 目的站与落地都要跟着实际流向走，不能停在第一段 PEK 的 12-26 12:28。
func TestAirChinaReroutedPastBookingDestination(t *testing.T) {
	payload := map[string]any{
		"status": float64(1),
		"data": map[string]any{
			airChinaQueryKey: []any{
				map[string]any{"variableVal": []any{
					map[string]any{
						"baseInfo": map[string]any{
							"startAddress": "CAN", "destination": "PEK", "number": "48",
							"weight": "925", "weightUnit": "K", "awbNumber": "999-98287232",
						},
						"cargoDetails": []any{
							map[string]any{"status": "MAN(Manifested)", "site": "CAN", "number": "48", "weight": "925", "flight": "CA1380/26Dec", "time": "2026-12-26 08:19", "sortTime": "2026-12-26 08:19:00"},
							map[string]any{"status": "DEP(Departed)", "site": "CAN", "number": "48", "weight": "925", "flight": "CA1380/26Dec", "time": "2026-12-26 09:39", "sortTime": "2026-12-26 09:39:00"},
							map[string]any{"status": "RCF(Received)", "site": "PEK", "number": "48", "weight": "925", "flight": "CA1380", "time": "2026-12-26 12:28", "sortTime": "2026-12-26 12:28:00"},
							map[string]any{"status": "RCF(Received)", "site": "PEK", "number": "48", "weight": "925", "flight": "CA1380", "time": "2026-12-26 14:28", "sortTime": "2026-12-26 14:28:00"},
							map[string]any{"status": "MAN(Manifested)", "site": "PEK", "number": "48", "weight": "925", "flight": "CA993/29Dec", "time": "2026-12-28 14:42", "sortTime": "2026-12-28 14:42:00"},
							map[string]any{"status": "MAN(Manifested)", "site": "PEK", "number": "48", "weight": "925", "flight": "CA993/29Dec", "time": "2026-12-29 12:12", "sortTime": "2026-12-29 12:12:00"},
							map[string]any{"status": "RCF(Received)", "site": "YYZ", "number": "48", "weight": "925", "flight": "CA993", "time": "2026-12-29 12:25", "sortTime": "2026-12-29 12:25:00"},
							map[string]any{"status": "DEP(Departed)", "site": "PEK", "number": "48", "weight": "925", "flight": "CA993/29Dec", "time": "2026-12-29 12:43", "sortTime": "2026-12-29 12:43:00"},
							map[string]any{"status": "RCF(Received)", "site": "YYZ", "number": "48", "weight": "925", "flight": "CA993", "time": "2026-12-29 14:05", "sortTime": "2026-12-29 14:05:00"},
							map[string]any{"status": "DLV(Delivered)", "site": "YYZ", "number": "48", "weight": "925", "flight": "", "time": "2026-12-30 15:50", "sortTime": "2026-12-30 15:50:00"},
						},
					},
				}},
			},
		},
	}
	records := buildAirChinaRecords(payload, time.Now())
	if len(records) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(records))
	}
	record := records[0]
	if got := recordString(record, "destination"); got != "YYZ" {
		t.Errorf("destination = %q，期望 YYZ（实际流向的最后一站）", got)
	}
	if got := recordString(record, "arrival_time"); got != "2026-12-29 14:05" {
		t.Errorf("arrival_time = %q，期望 2026-12-29 14:05（YYZ 的实际到达）", got)
	}
	if got := recordString(record, "status"); got == "运输中" {
		t.Errorf("status = %q，已签收不应仍是运输中", got)
	}
}

func TestAirChinaSplitStatus(t *testing.T) {
	cases := []struct{ input, code, label string }{
		{"DEP(Departed)", "DEP", "Departed"},
		{"RCF(Received)", "RCF", "Received"},
		{" RCS ", "RCS", ""},
		{"DLV（Delivered）", "DLV", "Delivered"},
		{"", "", ""},
	}
	for _, item := range cases {
		code, label := airChinaSplitStatus(item.input)
		if code != item.code || label != item.label {
			t.Errorf("airChinaSplitStatus(%q) = (%q,%q)，期望 (%q,%q)",
				item.input, code, label, item.code, item.label)
		}
	}
}

func TestAirChinaFlightNo(t *testing.T) {
	cases := map[string]string{
		"CA1328/14Nov": "CA1328",
		"CA991/15NOV":  "CA991",
		" CA 991 ":     "CA991",
		"":             "",
		"CA1328":       "CA1328",
	}
	for input, want := range cases {
		if got := airChinaFlightNo(input); got != want {
			t.Errorf("airChinaFlightNo(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestAirChinaCaptchaSane(t *testing.T) {
	cases := []struct {
		code   string
		length int
		want   bool
	}{
		{"8E9c", 4, true},
		{"7avtu", 4, false}, // 多认出一位：必然错误，直接换图
		{"7av", 4, false},   // 少一位
		{"8E9c", 0, true},   // 配置成 0 表示不校验长度
		{"8E9c-", 4, false}, // 出现非字母数字
		{"", 4, false},
		{"A1b2", 0, true},
	}
	for _, item := range cases {
		if got := airChinaCaptchaSane(item.code, item.length); got != item.want {
			t.Errorf("airChinaCaptchaSane(%q,%d) = %v，期望 %v", item.code, item.length, got, item.want)
		}
	}
}

func TestAirChinaLooksLikeImage(t *testing.T) {
	if airChinaLooksLikeImage([]byte("<html>412 challenge</html>")) {
		t.Errorf("HTML 不应被判为图片")
	}
	if !airChinaLooksLikeImage([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A}) {
		t.Errorf("PNG 头应判为图片")
	}
	if !airChinaLooksLikeImage([]byte{0xFF, 0xD8, 0xFF, 0xE0}) {
		t.Errorf("JPEG 头应判为图片")
	}
	if airChinaLooksLikeImage(nil) {
		t.Errorf("空内容不应判为图片")
	}
}

func TestAirChinaTrackURL(t *testing.T) {
	got := airChinaTrackURL("https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html", "999", "96191351")
	want := "https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html" +
		"?waybillPrefix=999&waybillContent=96191351"
	if got != want {
		t.Errorf("URL = %q，期望 %q", got, want)
	}

	// 已经带参数时用 & 追加
	got = airChinaTrackURL("https://example.com/track?lang=en", "999", "96191351")
	if !strings.Contains(got, "?lang=en&waybillPrefix=999&waybillContent=96191351") {
		t.Errorf("URL = %q", got)
	}

	// 规则里已经写了 waybillContent 时不再重复追加
	fixed := "https://example.com/track?waybillPrefix=999&waybillContent={serial}"
	if got := airChinaTrackURL(fixed, "999", "96191351"); got != fixed {
		t.Errorf("URL = %q，期望保持 %q", got, fixed)
	}

	// 空 page_url 退回默认页
	if got := airChinaTrackURL("", "999", "96191351"); !strings.HasPrefix(got, AirChinaPageURL+"?") {
		t.Errorf("URL = %q", got)
	}
}

// TestAirChinaFetchRejectsInvalidAWB 单号不合法时不启动浏览器，直接给出可读报错。
func TestAirChinaFetchRejectsInvalidAWB(t *testing.T) {
	adapter := NewAirChinaAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		awb      string
		fragment string
	}{
		{"999-9619135", "格式不合法"},  // 少一位
		{"999-9619135X", "格式不合法"}, // 非数字
		{"999-96191352", "模7校验"},  // 末位校验不过（9619135 mod 7 = 1）
	}
	for _, item := range cases {
		_, err := adapter.Fetch(ctx, rule("999", "中国国际货运航空 Air China Cargo", "airchina", map[string]any{
			"page_url": AirChinaPageURL,
		}), item.awb)
		if err == nil {
			t.Fatalf("%s：期望报错", item.awb)
		}
		if !IsAdapterError(err) {
			t.Errorf("%s：错误应为可预期的 AdapterError，实际 %T", item.awb, err)
		}
		if !strings.Contains(err.Error(), item.fragment) {
			t.Errorf("%s：报错 %q 未包含 %q", item.awb, err.Error(), item.fragment)
		}
	}
}

// TestAirChinaStatusLabels 操作代码到中文状态的映射不能缺项。
func TestAirChinaStatusLabels(t *testing.T) {
	for code, want := range map[string]string{
		"RCS": "已收货",
		"MAN": "已配载",
		"DEP": "已起飞",
		"RCF": "已落地",
		"NFD": "已通知提货",
		"DLV": "已交付",
	} {
		if got := airChinaStatusLabels[code]; got != want {
			t.Errorf("状态 %s = %q，期望 %q", code, got, want)
		}
	}
}
