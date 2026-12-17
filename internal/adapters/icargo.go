package adapters

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// iCargo Neo 门户通用适配器（中华航空 297 / 全日空 205 / 印度航空 098 等）。
//
// 多家航司的货运门户都基于同一套 iCargo Neo 框架（single-spa 微前端 + GraphQL），
// 只是网关域名与鉴权方式略有差异，因此做成一个适配器，由规则里的
// request.gateway / request.portal 指定。
//
// 流程（均为纯 HTTP，无需浏览器）：
//  1. loginAsAnonymousUser mutation —— 换取匿名会话（Cookie + id_token）；
//  2. GetShipmentsByAwbs query —— 按运单号取追踪摘要；
//  3. GetShipmentSplitsByAwb query —— 分批运单的拆分明细。
const (
	ICargoGateway = "https://icargowebportal.china-airlines.com/portalgateway/graphql"
	ICargoPortal  = "https://icargowebportal.china-airlines.com/icargoneoportal/app/"
)

const icargoLoginMutation = `mutation loginAsAnonymousUser {
  loginAsAnonymousUser {
    security { id_token exp __typename }
    loginProfile { company_code language user_id __typename }
    __typename
  }
}`

const icargoShipmentFragment = `fragment ShipmentFragment on TrackingItem {
  awb_number
  pieces
  stated_weight
  stated_volume
  special_handling_code
  product_name
  shipment_description
  origin_airport_code
  destination_airport_code
  milestones {
    milestone
    status
    __typename
  }
  departure_time
  departure_time_postfix
  arrival_time
  arrival_time_postfix
  transit_stations {
    number_of_flights
    stops
    __typename
  }
  units_of_measure {
    weight
    volume
    __typename
  }
  __typename
}`

const icargoShipmentsQuery = icargoShipmentFragment + `

query GetShipmentsByAwbs($shipmentNumbers: [String]!) {
  GetShipmentsByAwbs(shipmentNumbers: $shipmentNumbers) {
    ...ShipmentFragment
    __typename
  }
}
`

const icargoSplitsQuery = `fragment ShipmentSplitsFragment on TrackingItemSplit {
  split_number
  pieces
  milestone_status
  transit_stations {
    number_of_flights
    stops
    __typename
  }
  split_details {
    item_id
    next_item_id
    origin_airport_code
    milestone_status
    milestone_time
    milestone_time_postfix
    pieces
    carrier_code
    flight_number
    actual_flight_data {
      carrier_code
      flight_number
      milestone_time
      __typename
    }
    sub_splits {
      item_id
      next_item_id
      origin_airport_code
      milestone_status
      milestone_time
      milestone_time_postfix
      pieces
      carrier_code
      flight_number
      actual_flight_data {
        carrier_code
        flight_number
        milestone_time
        __typename
      }
      sub_splits {
        item_id
        next_item_id
        origin_airport_code
        milestone_status
        milestone_time
        milestone_time_postfix
        pieces
        carrier_code
        flight_number
        actual_flight_data {
          carrier_code
          flight_number
          milestone_time
          __typename
        }
        __typename
      }
      __typename
    }
    __typename
  }
  __typename
}

query GetShipmentSplitsByAwb($shipmentNumber: String!) {
  GetShipmentSplitsByAwb(shipmentNumber: $shipmentNumber) {
    ...ShipmentSplitsFragment
    __typename
  }
}
`

// 时间后缀 -> 时间类型
var icargoPostfixKind = map[string]string{"A": "实际", "E": "预计", "S": "计划"}

// 里程碑 -> 中文货态
var icargoMilestoneLabels = map[string]string{
	"ACCEPTED":  "已收货",
	"DEPARTED":  "运输中",
	"ARRIVED":   "已落地",
	"DELIVERED": "已交付",
}

var icargoMilestoneOrder = []string{"DELIVERED", "ARRIVED", "DEPARTED", "ACCEPTED"}

// ICargoAdapter iCargo Neo 门户通用适配器（纯 HTTP + GraphQL）。
type ICargoAdapter struct {
	gateway    string
	portal     string
	label      string
	sendBearer bool

	mu     sync.Mutex
	tokens map[string]tokenEntry

	clientOnce sync.Once
	http       *httpClient
}

type tokenEntry struct {
	token     string
	fetchedAt time.Time
}

// iCargo 的两个 GraphQL 查询是并发发出的，完成顺序不确定。
// 结果必须按 operation 认领，不能按到达顺序硬套，否则会把 splits 的响应
// 当成 shipments（`GetShipmentsByAwbs` 取不到值 → 误判「未查询到运单」）。
const (
	icargoShipmentsOperation = "shipments"
	icargoSplitsOperation    = "splits"
)

type icargoQueryResult struct {
	operation string
	data      map[string]any
	err       error
}

// pairICargoResults 把并发返回的两个结果归位：shipments 在前、splits 在后。
func pairICargoResults(first, second icargoQueryResult) (icargoQueryResult, icargoQueryResult) {
	if first.operation != icargoShipmentsOperation {
		return second, first
	}
	return first, second
}

// NewICargoAdapter 构造默认（华航网关）的 iCargo 适配器。
func NewICargoAdapter() *ICargoAdapter {
	return &ICargoAdapter{gateway: ICargoGateway, portal: ICargoPortal, label: "iCargo"}
}

// NewChinaAirlinesAdapter 华航：固定网关与显示名，匿名 Cookie 即可。
func NewChinaAirlinesAdapter() *ICargoAdapter {
	return &ICargoAdapter{gateway: ICargoGateway, portal: ICargoPortal, label: "华航"}
}

func (a *ICargoAdapter) client() *httpClient {
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	// 必须带 Cookie 罐：匿名登录会下发会话 Cookie，丢掉它后续查询会报 notloggedIn
	return lazyClient(&a.clientOnce, &a.http, timeout, icargoBaseHeaders(), true)
}

func icargoBaseHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "application/json",
		"Accept-Language": "en-US,en;q=0.9",
		"Content-Type":    "application/json",
	}
}

func (a *ICargoAdapter) requestHeaders(portal string) map[string]string {
	headers := icargoBaseHeaders()
	if scheme, host, ok := splitOrigin(portal); ok {
		headers["Origin"] = scheme + "://" + host
	}
	headers["Referer"] = portal
	return headers
}

// Fetch 查询一个运单并转成「每批一条」的记录。
func (a *ICargoAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	gateway := firstNonEmpty(anyval.AsString(request["gateway"]), a.gateway)
	portal := firstNonEmpty(anyval.AsString(request["portal"]), a.portal)
	prefix, serial := splitAWB(awb)
	number := prefix + serial
	sendBearer := strings.EqualFold(anyval.AsString(request["auth"]), "bearer") || a.sendBearer
	label := firstNonEmpty(anyval.AsString(request["label"]), rule.Name, a.label)

	shipments, splits, fetchErr := a.queryShipment(ctx, gateway, portal, number, sendBearer, label)
	if fetchErr != nil {
		return nil, fetchErr
	}
	if len(shipments) == 0 {
		// 刚建立的匿名会话偶发返回空列表：清掉会话重试一次（站点限流时也可靠）
		a.forgetToken(gateway)
		sleepWithContext(ctx, time.Second)
		shipments, splits, fetchErr = a.queryShipment(ctx, gateway, portal, number, sendBearer, label)
		if fetchErr != nil {
			return nil, fetchErr
		}
	}
	if len(shipments) == 0 {
		return nil, NoDataf("%s未查询到运单 %s 的追踪信息", label, number)
	}
	shipment, ok := shipments[0].(map[string]any)
	if !ok {
		return nil, Errorf("%s返回结构异常（运单数据不是对象）", label)
	}

	records := buildICargoRecords(shipment, splits, time.Now())
	if len(records) == 0 {
		return nil, Errorf("%s运单 %s 无航班段数据", label, number)
	}

	source := anyval.StringValue(request["source_url"], portal)
	debug, _ := json.Marshal(map[string]any{"shipment": shipment, "splits": splits})
	debugText := string(debug)
	if len(debugText) > 2000 {
		debugText = debugText[:2000]
	}
	return &FetchResult{
		HTML:       "<pre id='ci-result'>" + strings.ReplaceAll(debugText, "<", "&lt;") + "</pre>",
		URL:        source,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// queryShipment 并发查询追踪摘要与分批明细。
func (a *ICargoAdapter) queryShipment(
	ctx context.Context,
	gateway, portal, number string,
	sendBearer bool,
	label string,
) ([]any, []any, error) {
	results := make(chan icargoQueryResult, 2)
	go func() {
		data, err := a.graphql(ctx, gateway, portal, "GetShipmentsByAwbs",
			map[string]any{"shipmentNumbers": []any{number}}, icargoShipmentsQuery, sendBearer, label)
		results <- icargoQueryResult{operation: icargoShipmentsOperation, data: data, err: err}
	}()
	go func() {
		data, err := a.graphql(ctx, gateway, portal, "GetShipmentSplitsByAwb",
			map[string]any{"shipmentNumber": number}, icargoSplitsQuery, sendBearer, label)
		results <- icargoQueryResult{operation: icargoSplitsOperation, data: data, err: err}
	}()

	shipmentsResult, splitsResult := pairICargoResults(<-results, <-results)
	if shipmentsResult.err != nil {
		return nil, nil, shipmentsResult.err
	}
	if splitsResult.err != nil {
		return nil, nil, splitsResult.err
	}
	return anyval.RawList(shipmentsResult.data["GetShipmentsByAwbs"]),
		anyval.RawList(splitsResult.data["GetShipmentSplitsByAwb"]), nil
}

// ensureLogin 匿名登录，返回 id_token（10 分钟内复用）。
func (a *ICargoAdapter) ensureLogin(ctx context.Context, gateway, portal, label string) (string, error) {
	a.mu.Lock()
	if cached, exists := a.tokens[gateway]; exists && time.Since(cached.fetchedAt) < 10*time.Minute {
		a.mu.Unlock()
		return cached.token, nil
	}
	a.mu.Unlock()

	a.mu.Lock()
	defer a.mu.Unlock()
	if cached, exists := a.tokens[gateway]; exists && time.Since(cached.fetchedAt) < 10*time.Minute {
		return cached.token, nil
	}
	if a.tokens == nil {
		a.tokens = map[string]tokenEntry{}
	}

	client := a.client()
	body := map[string]any{
		"operationName": "loginAsAnonymousUser",
		"variables":     map[string]any{},
		"query":         icargoLoginMutation,
	}
	headers := a.requestHeaders(portal)

	var lastError error
	for attempt := 0; attempt < 3; attempt++ {
		response, err := client.postJSON(ctx, gateway, body, headers, 0)
		if err != nil {
			lastError = err
			if attempt < 2 {
				sleepWithContext(ctx, time.Duration(attempt+1)*time.Second)
			}
			continue
		}
		if response.status >= 400 {
			return "", Errorf("%s匿名登录失败（HTTP %d）：%s", a.label, response.status, truncate(response.text, 200))
		}
		token := ""
		var payload map[string]any
		if err := json.Unmarshal([]byte(response.text), &payload); err == nil {
			login := anyval.AsMap(payload["data"])
			anonymous := anyval.AsMap(login["loginAsAnonymousUser"])
			security := anyval.AsMap(anonymous["security"])
			token = anyval.AsString(security["id_token"])
		}
		a.tokens[gateway] = tokenEntry{token: token, fetchedAt: time.Now()}
		return token, nil
	}
	return "", Errorf("%s匿名登录失败（网络异常，重试 3 次）：%v", a.label, lastError)
}

// graphql 调用 GraphQL 接口，会话过期时重登一次。
func (a *ICargoAdapter) graphql(
	ctx context.Context,
	gateway, portal, operation string,
	variables map[string]any,
	query string,
	sendBearer bool,
	label string,
) (map[string]any, error) {
	client := a.client()
	body := map[string]any{"operationName": operation, "variables": variables, "query": query}

	for attempt := 0; attempt < 2; attempt++ {
		token, err := a.ensureLogin(ctx, gateway, portal, label)
		if err != nil {
			return nil, err
		}
		headers := a.requestHeaders(portal)
		if token != "" && sendBearer {
			headers["Authorization"] = "Bearer " + token
		}

		response, err := client.postJSON(ctx, gateway, body, headers, 0)
		if err != nil {
			if attempt == 0 {
				sleepWithContext(ctx, time.Second)
				continue
			}
			return nil, Errorf("请求%s接口失败：%v", label, err)
		}
		if response.status == 401 && attempt == 0 {
			a.forgetToken(gateway)
			continue
		}
		if response.status >= 400 {
			return nil, Errorf("%s接口返回 HTTP %d：%s", label, response.status, truncate(response.text, 300))
		}

		var payload map[string]any
		if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
			return nil, Errorf("%s接口返回了非 JSON 内容", label)
		}
		if errorsRaw, exists := payload["errors"]; exists {
			message := graphqlErrorMessage(errorsRaw)
			lowered := strings.ToLower(message)
			if attempt == 0 && (strings.Contains(lowered, "notloggedin") ||
				strings.Contains(lowered, "not logged")) {
				a.forgetToken(gateway)
				continue
			}
			return nil, Errorf("%s接口错误：%s", label, message)
		}
		return anyval.AsMap(payload["data"]), nil
	}
	return nil, Errorf("%s查询失败", label)
}

func (a *ICargoAdapter) forgetToken(gateway string) {
	a.mu.Lock()
	delete(a.tokens, gateway)
	a.mu.Unlock()
}

func graphqlErrorMessage(raw any) string {
	items := anyval.RawList(raw)
	if len(items) == 0 {
		return anyval.AsString(raw)
	}
	if object, ok := items[0].(map[string]any); ok {
		return anyval.StringValue(object["message"], "未知错误")
	}
	return anyval.AsString(items[0])
}

// buildICargoRecords 把一个运单的追踪数据转成「每批一条」的记录。
//
// 有拆分明细（分批）时按拆分行输出；否则整票一行。
// 但 iCargo 对「取消+重新订舱（改签）」也会返回多条 split：旧航程与新航程
// 各带全量件数，合计超过整票总量——这不是分批，只保留有效航程一条
// （与国泰适配器的 cathayCollapseRebooked 同一口径）。
// 起飞取该行最早的计划/实际起飞，落地取最终目的站到达时间。
func buildICargoRecords(shipment map[string]any, splits []any, now time.Time) []map[string]any {
	origin := strings.ToUpper(strings.TrimSpace(anyval.AsString(shipment["origin_airport_code"])))
	destination := strings.ToUpper(strings.TrimSpace(anyval.AsString(shipment["destination_airport_code"])))
	pieces := anyval.IntPtr(shipment["pieces"])
	status := icargoShipmentStatus(shipment["milestones"])

	departure := icargoFormat(shipment["departure_time"], now)
	arrival := icargoFormat(shipment["arrival_time"], now)
	// 没有时间就不要标类型，避免出现「落地时间空着却写计划」的误导
	arrivalKind := ""
	if arrival != "" {
		arrivalKind = icargoPostfixKind[strings.ToUpper(strings.TrimSpace(
			anyval.AsString(shipment["arrival_time_postfix"])))]
	}

	if len(splits) == 0 {
		return []map[string]any{{
			"flight_no":      "",
			"origin":         origin,
			"destination":    destination,
			"departure_time": departure,
			"arrival_time":   arrival,
			"arrival_kind":   arrivalKind,
			"status":         status,
			"pieces":         pieces,
			"batch_label":    "",
		}}
	}

	typed := make([]map[string]any, 0, len(splits))
	for _, item := range splits {
		split, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typed = append(typed, split)
	}
	typed = icargoCollapseRebooked(typed, pieces)

	// 一个 split 内部也可能再分叉（297-67856165：52 件经 TPE 后拆成
	// 28 件与 24 件两批各飞一班 CI-0032）。先把每个 split 展开成批次。
	type icargoBatch struct {
		legs   []map[string]any
		pieces *int
	}
	batches := make([]icargoBatch, 0, len(typed))
	for _, split := range typed {
		for _, group := range icargoBranchBatches(split) {
			batches = append(batches, icargoBatch{legs: group.legs, pieces: group.pieces})
		}
	}

	records := make([]map[string]any, 0, len(batches))
	total := len(batches)
	for index, batch := range batches {
		legs := batch.legs
		flightNo := strings.Join(dedupeStrings(mapStrings(legs, icargoFlightOf)), "/")

		departureValue, _ := pickLegTime(legs, "dep")
		arrivalValue, arrivalLegKind := pickLegTime(legs, "arr")
		legOrigin := origin
		if len(legs) > 0 {
			if value := strings.TrimSpace(anyval.AsString(legs[0]["origin_airport_code"])); value != "" {
				legOrigin = value
			}
		}
		departureText := icargoFormat(departureValue, now)
		if departureText == "" {
			departureText = departure
		}
		arrivalText := icargoFormat(arrivalValue, now)
		if arrivalText == "" {
			arrivalText = arrival
		}
		kind := arrivalLegKind
		if kind == "" {
			kind = arrivalKind
		}
		splitPieces := batch.pieces
		if splitPieces == nil {
			splitPieces = pieces
		}
		label := ""
		if total > 1 {
			label = itoaInt(index+1) + "/" + itoaInt(total)
		}
		records = append(records, map[string]any{
			"flight_no":      flightNo,
			"origin":         legOrigin,
			"destination":    destination,
			"departure_time": departureText,
			"arrival_time":   arrivalText,
			"arrival_kind":   kind,
			"status":         status,
			"pieces":         splitPieces,
			"batch_label":    label,
		})
	}
	return records
}

// icargoBatchGroup 一个批次的航段与件数。
type icargoBatchGroup struct {
	legs   []map[string]any
	pieces *int
}

// icargoBranchBatches 把一个 split 的航段树拆成一个或多个批次。
//
// 树通常是单链（每层只有一个 sub_split），整树就是一批；但中转站拆批时
// 会出现分叉节点（sub_splits 有两支以上，如 297-67856165 的 TPE 节点拆成
// 28 件与 24 件）：此时每个分支各成一批，分支件数取分支自己的 pieces，
// 分叉点之前的公共前段与分叉点之后件数相同的共享后段并入各批。
func icargoBranchBatches(split map[string]any) []icargoBatchGroup {
	splitPieces := anyval.IntPtr(split["pieces"])
	top := rawSplitNodes(split["split_details"])

	branchIndex := -1
	for index, node := range top {
		if len(rawSplitNodes(node["sub_splits"])) >= 2 {
			branchIndex = index
			break
		}
	}
	if branchIndex < 0 {
		// 单链：整树一批，件数用 split 的。
		return []icargoBatchGroup{{legs: flattenSplitDetails(split["split_details"]), pieces: splitPieces}}
	}

	branch := top[branchIndex]
	prefix := flattenSplitDetails(rawListForFlatten(top[:branchIndex]))
	suffix := top[branchIndex+1:]

	batches := make([]icargoBatchGroup, 0, 2)
	for _, sub := range rawSplitNodes(branch["sub_splits"]) {
		subPieces := anyval.IntPtr(sub["pieces"])
		legs := append([]map[string]any{}, prefix...)
		legs = append(legs, flattenSplitDetails(rawListForFlatten([]map[string]any{sub}))...)
		// 分叉点之后的站点节点（如目的站的 Partially Arrived）按件数归入对应批次。
		for _, node := range suffix {
			nodePieces := anyval.IntPtr(node["pieces"])
			if nodePieces != nil && subPieces != nil && *nodePieces == *subPieces {
				legs = append(legs, flattenSplitDetails(rawListForFlatten([]map[string]any{node}))...)
			}
		}
		batches = append(batches, icargoBatchGroup{legs: legs, pieces: subPieces})
	}
	return batches
}

// rawSplitNodes 把节点列表转成对象切片（非对象条目丢弃）。
func rawSplitNodes(raw any) []map[string]any {
	items := anyval.RawList(raw)
	nodes := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			nodes = append(nodes, object)
		}
	}
	return nodes
}

// rawListForFlatten 把对象切片包回 flattenSplitDetails 需要的 []any。
func rawListForFlatten(nodes []map[string]any) []any {
	items := make([]any, 0, len(nodes))
	for _, node := range nodes {
		items = append(items, node)
	}
	return items
}

// icargoCollapseRebooked 判断多条 split 是否为「取消+重新订舱」而非分批：
// 各条件数都已知且合计超过整票总量时，说明它们是互相替代的航程（每条都是
// 全量），只保留一条——优先保留有实际动态（实际时间）的、航程信息更多的
// 最后一条；其余情况（件数不全或合计不超过总量）维持原样。
func icargoCollapseRebooked(splits []map[string]any, total *int) []map[string]any {
	if len(splits) < 2 || total == nil || *total <= 0 {
		return splits
	}
	sum := 0
	for _, split := range splits {
		pieces := anyval.IntPtr(split["pieces"])
		if pieces == nil {
			return splits // 件数不全，无法判断，维持原样
		}
		sum += *pieces
	}
	if sum <= *total {
		return splits // 各条合计不超过总量：真正的分批
	}
	// 改签：保留有效航程——有实际动态的优先，其次航段更多的（真实路由），
	// 再其次是靠后的（新订舱）。
	kept := splits[len(splits)-1]
	keptScore := icargoSplitScore(kept)
	for _, split := range splits {
		if score := icargoSplitScore(split); score >= keptScore {
			kept, keptScore = split, score
		}
	}
	return []map[string]any{kept}
}

// icargoSplitScore 给 split 打分：有实际时间（postfix A）的航段每个 1000 分，
// 其余航段每个 1 分，用于在改签的替代航程里挑出真实有效的一条。
func icargoSplitScore(split map[string]any) int {
	score := 0
	for _, leg := range flattenSplitDetails(split["split_details"]) {
		postfix := strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["milestone_time_postfix"])))
		actual := anyval.AsMap(leg["actual_flight_data"])
		if postfix == "A" || anyval.AsString(actual["milestone_time"]) != "" {
			score += 1000
		} else {
			score++
		}
	}
	return score
}

func icargoFormat(value any, now time.Time) string {
	if value == nil {
		return ""
	}
	text := strings.TrimSpace(anyval.AsString(value))
	if text == "" {
		return ""
	}
	display, parsed := timestr.Normalize(text, nil, now)
	if parsed == nil {
		return text
	}
	return display
}

func icargoShipmentStatus(milestones any) string {
	items := anyval.RawList(milestones)
	if len(items) == 0 {
		return ""
	}
	done := map[string]bool{}
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if icargoIsDone(object["status"]) {
			done[strings.ToUpper(strings.TrimSpace(anyval.AsString(object["milestone"])))] = true
		}
	}
	for _, name := range icargoMilestoneOrder {
		if done[name] {
			return icargoMilestoneLabels[name]
		}
	}
	return "待运输"
}

func icargoIsDone(status any) bool {
	text := strings.ToLower(strings.TrimSpace(anyval.AsString(status)))
	if text == "" {
		return false
	}
	switch text {
	case "to do", "todo", "pending", "not started", "n/a", "in progress":
		return false
	}
	return true
}

func flattenSplitDetails(raw any) []map[string]any {
	flat := make([]map[string]any, 0, 4)
	var walk func(items []any, depth int)
	walk = func(items []any, depth int) {
		if depth > 4 {
			return
		}
		for _, item := range items {
			object, ok := item.(map[string]any)
			if !ok {
				continue
			}
			flat = append(flat, object)
			walk(anyval.RawList(object["sub_splits"]), depth+1)
		}
	}
	walk(anyval.RawList(raw), 0)
	return flat
}

func icargoFlightOf(leg map[string]any) string {
	actual := anyval.AsMap(leg["actual_flight_data"])
	carrier := strings.TrimSpace(anyval.AsString(actual["carrier_code"]))
	if carrier == "" {
		carrier = strings.TrimSpace(anyval.AsString(leg["carrier_code"]))
	}
	number := strings.TrimSpace(anyval.AsString(actual["flight_number"]))
	if number == "" {
		number = strings.TrimSpace(anyval.AsString(leg["flight_number"]))
	}
	if carrier != "" && number != "" {
		return carrier + number
	}
	if number != "" {
		return number
	}
	return carrier
}

// pickLegTime 取时间值与类型：实际 > 预计 > 计划。kind 为 dep 或 arr。
// 同优先级时，起飞取最早一段、落地取最后一段（最终目的站）。
func pickLegTime(legs []map[string]any, kind string) (any, string) {
	priority := map[string]int{"A": 0, "E": 1, "S": 2}
	bestPriority := 99
	var bestValue any
	bestPostfix := ""

	for _, leg := range legs {
		milestone := strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["milestone_status"])))
		if kind == "arr" {
			switch milestone {
			case "ARR", "ARRIVED", "DLV", "DELIVERED", "RCF", "PARTIALLY ARRIVED":
			default:
				continue
			}
		} else {
			switch milestone {
			case "DEP", "DEPARTED":
			default:
				continue
			}
		}
		actual := anyval.AsMap(leg["actual_flight_data"])
		value := actual["milestone_time"]
		if value == nil || anyval.AsString(value) == "" {
			value = leg["milestone_time"]
		}
		if value == nil || anyval.AsString(value) == "" {
			continue
		}
		postfix := strings.ToUpper(strings.TrimSpace(anyval.AsString(leg["milestone_time_postfix"])))
		rank, known := priority[postfix]
		if !known {
			rank = 9
		}
		if rank < bestPriority || (kind == "arr" && rank == bestPriority) {
			bestPriority = rank
			bestValue = value
			bestPostfix = postfix
		}
	}
	if bestValue == nil {
		return "", ""
	}
	return bestValue, icargoPostfixKind[bestPostfix]
}
