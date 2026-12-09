package adapters

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/timestr"
)

// 维珍大西洋货运（Virgin Atlantic Cargo，运单号前缀 932）适配器。
//
// 追踪页 https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values=93278904291
// 是 Angular SPA（Accelya「Offer And Order」），渲染时背后调的是 Oracle 网关上的
// 三个公开接口，全部只靠访客令牌＋两个租户头即可调用，**不需要浏览器**：
//
//  1. POST /api/uaa/guest/oauth/token?productName=offerandorder&_time=<毫秒>
//     form: tenant=VS&client_id=mercator&client_secret=
//     → {"access_token": "...", "expires_in": 1799}（访客令牌，可缓存复用）
//  2. POST /api/order/services/cargo/v1/orders/actions/search?view=summary
//     {"orderFilter":{"airCapacity":{"documentNumbers":["93278904291"],"includeItinerary":true}},
//     "pageRequest":{"page":1,"pageSize":10}}
//     → 订单号 / 订舱号(JRN) / 最新里程碑 / 航段（includeItinerary=true 时带上）
//     无记录时返回 HTTP 404 + error_code=BOOKING_NOT_FOUND
//  3. GET /api/order/services/cargo/v1/orders/b<bookingReferenceNumber>
//     → 完整订单详情：offerItinerary（航段＋实际/预计/计划起降时间）、
//     fulfillmentInfo.serviceInfo.milestone（逐条事件：时间/状态/站点/航班）
//
// 三个接口都必须带 app-id: OO002、x-tenant: VS，缺了会返回 HTTP 500 {"errors":[{}]}。
// 订单详情只认 "b"+订舱号（b7591120）；直接用订单号会 400 INVALID_INPUT。
//
// 因此本适配器走纯 HTTP（比驱动 SPA 快一个数量级，也无渲染抖动）。
const (
	// VirginBaseURL 维珍货运 myVS 站点根地址。
	VirginBaseURL = "https://myvs.virginatlanticcargo.com"
	// VirginPageURL 追踪页（hash 路由，values 只放 3 位前缀+8 位序号、不带横线）。
	VirginPageURL = VirginBaseURL + "/app/offerandorder/#/shipments/list?type=D&values={code}{serial}"

	virginTenant     = "VS"
	virginAppID      = "OO002"
	virginReferer    = VirginBaseURL + "/app/offerandorder/"
	virginTokenPath  = "/api/uaa/guest/oauth/token"
	virginSearchPath = "/api/order/services/cargo/v1/orders/actions/search"
	virginOrderPath  = "/api/order/services/cargo/v1/orders/"

	// virginTokenSafety 令牌到期前提前多少时间刷新。
	virginTokenSafety = 60 * time.Second
	// virginDefaultTokenTTL 接口没给 expires_in 时的兜底有效期。
	virginDefaultTokenTTL = 25 * time.Minute

	// 页面/接口上的写法："Doc. No.: 932-78904291"，接口里是 documentPrefix + documentNumber。
	virginNoRecordMessage = "未查询到该运单的轨迹（维珍返回无记录）"
)

// VirginAdapter 维珍大西洋货运适配器（纯 HTTP：访客令牌 + 订单检索 + 订单详情）。
type VirginAdapter struct {
	mu          sync.Mutex
	token       string
	tokenExpiry time.Time

	clientOnce sync.Once
	http       *httpClient
}

// NewVirginAdapter 构造适配器。
func NewVirginAdapter() *VirginAdapter { return &VirginAdapter{} }

// Close 释放持有的连接与令牌（应用退出时调用）。
func (a *VirginAdapter) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.token = ""
	a.tokenExpiry = time.Time{}
	if a.http != nil {
		a.http.client.CloseIdleConnections()
	}
}

// ... 编译期断言：本适配器实现 Adapter 接口。
var _ Adapter = (*VirginAdapter)(nil)

// client 返回带默认请求头的长连接客户端（懒创建）。
//
// 这里也拿一下锁：Close() 会读 a.http，避免关停时与首次建客户端撞车。
func (a *VirginAdapter) client() *httpClient {
	a.mu.Lock()
	defer a.mu.Unlock()
	timeout := time.Duration(config.Get().FetchTimeout * float64(time.Second))
	return lazyClient(&a.clientOnce, &a.http, timeout, virginHeaders(), false)
}

// virginHeaders 维珍网关要求的公共请求头。
//
// app-id / x-tenant 是硬性要求：缺任何一个都会 500（{"errors":[{}]}），
// 只有 UA、Referer 之类的缺失不影响。
func virginHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "en-US,en;q=0.9",
		"app-id":          virginAppID,
		"x-tenant":        virginTenant,
		"Referer":         virginReferer,
	}
}

// --------------------------------------------------------------------------
// 接口返回结构（字段名与维珍 JSON 一一对应，只声明用到的部分）
// --------------------------------------------------------------------------

// virginAPIError 网关错误（HTTP 4xx/5xx 时的 errors 数组元素）。
type virginAPIError struct {
	Code    string `json:"error_code"`
	Message string `json:"error_message"`
	Display string `json:"display_message"`
}

// virginPlace 站点/城市（接口里 code/name、description 都有可能出现）。
type virginPlace struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// virginDocumentInfo 运单号三段。
type virginDocumentInfo struct {
	DocumentPrefix string `json:"documentPrefix"`
	DocumentNumber string `json:"documentNumber"`
	DocumentType   string `json:"documentType"`
}

// virginRoute 航线概要（offerItinerary 缺失时的兜底来源）。
type virginRoute struct {
	RoutingNumber int    `json:"routingNumber"`
	Apt1          string `json:"apt1"`
	Carrier1      string `json:"carrier1"`
	Apt2          string `json:"apt2"`
	Carrier2      string `json:"carrier2"`
	Apt20         string `json:"apt20"`
}

// virginQuantity 件数/重量。
type virginQuantity struct {
	Piece  int `json:"piece"`
	Weight struct {
		Value float64 `json:"value"`
		Unit  struct {
			Code string `json:"code"`
		} `json:"unit"`
	} `json:"weight"`
}

// virginTransport 航班的承运人 + 航班号（VS + 0147）。
type virginTransport struct {
	Carrier     string `json:"carrier"`
	Number      string `json:"number"`
	Origin      string `json:"origin"`
	Destination string `json:"destination"`
	Date        string `json:"date"`
}

// virginDateTimes 同一时刻的三种口径（当地时间的排班/预计/实际）。
type virginDateTimes struct {
	Schedule  string `json:"schedule"`
	Estimated string `json:"estimated"`
	Actual    string `json:"actual"`
}

// virginLeg 一个航段（offerItinerary.itinerary 的元素，里程碑的 statusData.itinerary 同结构）。
type virginLeg struct {
	BoardPoint             virginPlace     `json:"boardPoint"`
	OffPoint               virginPlace     `json:"offPoint"`
	TransportInfo          virginTransport `json:"transportInfo"`
	DepartureDateTimeLocal virginDateTimes `json:"departureDateTimeLocal"`
	ArrivalDateTimeLocal   virginDateTimes `json:"arrivalDateTimeLocal"`
	LegNumber              int             `json:"legNumber"`
	Quantity               virginQuantity  `json:"quantity"`
	MovementStatus         struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"movementStatus"`
}

// virginItinerary 全部航段。
type virginItinerary struct {
	JourneyTime string      `json:"journeyTime"`
	Itinerary   []virginLeg `json:"itinerary"`
}

// virginMilestone 一条运输事件。
type virginMilestone struct {
	Code struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"code"`
	Station struct {
		Code string `json:"code"`
	} `json:"station"`
	StatusDate struct {
		Achieved    string `json:"achieved"`
		AchievedUTC int64  `json:"achievedUTC"`
	} `json:"statusDate"`
	LatestMilestone     bool   `json:"latestMilestone"`
	ImportStatusMessage string `json:"importStatusMessage"`
	DelayOntime         *struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"delayOntime"`
	StatusData struct {
		Itinerary *virginLeg       `json:"itinerary"`
		Quantity  *virginQuantity  `json:"quantity"`
		Dimension []map[string]any `json:"dimension"`
	} `json:"statusData"`
	ID int64 `json:"id"`
}

// virginOrderItem 一个订单条目（订单检索与订单详情共用同一结构）。
type virginOrderItem struct {
	OrderSource string `json:"orderSource"`
	ProductInfo struct {
		AirCapacity struct {
			DocumentInfo   virginDocumentInfo `json:"documentInfo"`
			Origin         virginPlace        `json:"origin"`
			Destination    virginPlace        `json:"destination"`
			Routes         []virginRoute      `json:"routes"`
			OfferItinerary virginItinerary    `json:"offerItinerary"`
			CargoInfo      struct {
				CargoType     string           `json:"cargoType"`
				CargoCategory string           `json:"cargoCategory"`
				QuantityInfo  []virginQuantity `json:"quantityInfo"`
			} `json:"cargoInfo"`
		} `json:"airCapacity"`
	} `json:"productInfo"`
	FulfillmentInfo struct {
		ServiceInfo struct {
			Milestone []virginMilestone `json:"milestone"`
		} `json:"serviceInfo"`
	} `json:"fulfillmentInfo"`
	Reference struct {
		OrderNumber             string `json:"orderNumber"`
		BookingReferenceNumber  string `json:"bookingReferenceNumber"`
		ShipmentReferenceNumber string `json:"shipmentReferenceNumber"`
		JobReferenceNumber      string `json:"jobReferenceNumber"`
		AwbReferenceNumber      string `json:"awbReferenceNumber"`
	} `json:"reference"`
	Status struct {
		Cancelled bool `json:"cancelled"`
		Completed bool `json:"completed"`
		Voided    bool `json:"voided"`
	} `json:"status"`
}

// virginOrder 订单（含条目与订单级状态）。
type virginOrder struct {
	OrderNumber string `json:"orderNumber"`
	OrderStatus struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"orderStatus"`
	OrderItems struct {
		OrderItem []virginOrderItem `json:"orderItem"`
	} `json:"orderItems"`
}

// virginSearchResponse 订单检索的返回包装。
type virginSearchResponse struct {
	Data struct {
		Order    []virginOrder `json:"order"`
		PageInfo struct {
			PageNumber   int `json:"pageNumber"`
			PageSize     int `json:"pageSize"`
			TotalCount   int `json:"totalCount"`
			TotalElement int `json:"totalElements"`
		} `json:"pageInfo"`
	} `json:"data"`
	Errors []virginAPIError `json:"errors"`
}

// virginDetailResponse 订单详情的返回包装。
type virginDetailResponse struct {
	Data struct {
		OrderNumber string `json:"orderNumber"`
		OrderStatus struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"orderStatus"`
		OrderItems struct {
			OrderItem []virginOrderItem `json:"orderItem"`
		} `json:"orderItems"`
	} `json:"data"`
	Errors []virginAPIError `json:"errors"`
}

// --------------------------------------------------------------------------
// 抓取
// --------------------------------------------------------------------------

// Fetch 查询一个维珍运单。
func (a *VirginAdapter) Fetch(ctx context.Context, rule *rules.Rule, awb string) (*FetchResult, error) {
	prefix, serial := splitAWB(awb)
	if !isAllDigitsASCII(serial) || len(serial) != 8 {
		return nil, Errorf("维珍运单号格式不合法：%s（应为 932-XXXXXXXX）", awb)
	}

	request := anyval.AsMap(RenderValue(rule.Request, rule, awb))
	baseURL := strings.TrimRight(firstNonEmpty(anyval.AsString(request["base_url"]), VirginBaseURL), "/")
	timeout := TimeoutFrom(request, config.Get().FetchTimeout)
	client := a.client()

	// 站方检索用的是「932」+8 位（不带横线）
	documentNumber := prefix + serial
	token, err := a.ensureToken(ctx, client, baseURL, timeout)
	if err != nil {
		return nil, err
	}

	order, err := a.searchOrder(ctx, client, baseURL, token, documentNumber, timeout)
	if err != nil {
		return nil, err
	}
	item := virginPickItem(order.OrderItems.OrderItem)

	// 详情接口才有逐条事件；只认 "b"+订舱号
	detail := item
	if bookingRef := strings.TrimSpace(item.Reference.BookingReferenceNumber); bookingRef != "" {
		if fetched, detailErr := a.fetchOrderDetail(ctx, client, baseURL, token, bookingRef, timeout); detailErr == nil {
			detail = fetched
		}
	}

	now := time.Now()
	records := virginRecords(detail, order.OrderNumber, order.OrderStatus.Description, now)
	if len(records) == 0 {
		return nil, Errorf("未从维珍返回中解析到航班段（该运单可能暂无轨迹）")
	}

	sourceURL := firstNonEmpty(
		Render(anyval.AsString(request["page_url"]), rule, awb),
		Render(VirginPageURL, rule, awb),
	)
	return &FetchResult{
		HTML:       virginDebugHTML(detail, order.OrderNumber, records),
		URL:        sourceURL,
		StatusCode: 200,
		Records:    records,
	}, nil
}

// ensureToken 取访客令牌（缓存到过期前 60 秒）。
func (a *VirginAdapter) ensureToken(
	ctx context.Context,
	client *httpClient,
	baseURL string,
	timeout time.Duration,
) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Now().Before(a.tokenExpiry) {
		return a.token, nil
	}

	// 站方时间戳只用于绕开 CDN 缓存，取毫秒即可
	version := strconv.FormatInt(time.Now().UnixMilli(), 10)
	target := baseURL + virginTokenPath + "?productName=offerandorder&_time=" + version
	body := []byte("tenant=" + virginTenant + "&client_id=mercator&client_secret=")
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}

	// 本机/机房到维珍的 DNS 偶尔抖一下（getaddrinfow），网络层失败重试一次
	var response *response
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		response, err = client.postRaw(ctx, target, body, headers, timeout)
		if err == nil {
			break
		}
		if !sleepWithContext(ctx, 800*time.Millisecond) {
			break
		}
	}
	if err != nil {
		return "", Errorf("获取维珍访客令牌失败：%v", shortenError(err))
	}
	if response.status >= 400 {
		return "", Errorf("获取维珍访客令牌返回 HTTP %d", response.status)
	}
	var payload struct {
		AccessToken string           `json:"access_token"`
		ExpiresIn   int              `json:"expires_in"`
		Errors      []virginAPIError `json:"errors"`
	}
	if err := json.Unmarshal([]byte(response.text), &payload); err != nil {
		return "", Errorf("维珍访客令牌返回无法解析：%v", err)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return "", Errorf("维珍访客令牌为空：%s", truncate(strings.TrimSpace(response.text), 200))
	}

	ttl := virginDefaultTokenTTL
	if payload.ExpiresIn > 0 {
		ttl = time.Duration(payload.ExpiresIn) * time.Second
	}
	a.token = payload.AccessToken
	a.tokenExpiry = time.Now().Add(ttl - virginTokenSafety)
	return a.token, nil
}

// searchOrder 按运单号检索订单；无记录时返回「未查询到」错误。
func (a *VirginAdapter) searchOrder(
	ctx context.Context,
	client *httpClient,
	baseURL, token, documentNumber string,
	timeout time.Duration,
) (*virginOrder, error) {
	payload := map[string]any{
		"orderFilter": map[string]any{
			"airCapacity": map[string]any{
				"documentNumbers":  []string{documentNumber},
				"includeItinerary": true,
			},
		},
		"pageRequest": map[string]any{"page": 1, "pageSize": 10},
	}
	// 网络层失败（DNS/连接重置）重试一次；HTTP 4xx/5xx 是语义结果，不重试
	var response *response
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		response, err = client.postJSON(ctx, baseURL+virginSearchPath, payload,
			map[string]string{"Authorization": "Bearer " + token}, timeout)
		if err == nil {
			break
		}
		if !sleepWithContext(ctx, 800*time.Millisecond) {
			break
		}
	}
	if err != nil {
		return nil, Errorf("维珍运单检索失败：%v", shortenError(err))
	}

	// 错误体（404 BOOKING_NOT_FOUND / 5xx）也要能读出 errors，先尝试解析一次
	var parsed virginSearchResponse
	parseErr := json.Unmarshal([]byte(response.text), &parsed)

	if response.status == 404 || virginNoRecordError(parsed.Errors) {
		return nil, NoDataf("%s", virginNoRecordMessage)
	}
	if response.status >= 400 {
		return nil, Errorf("维珍运单检索返回 HTTP %d：%s", response.status,
			virginErrorMessage(parsed.Errors, response.text))
	}
	if parseErr != nil {
		return nil, Errorf("维珍运单检索返回无法解析：%v", parseErr)
	}
	// 同一运单可能同时挂着「确认单」和「取消/作废单」，优先取有有效条目的那个
	order := virginPickOrder(parsed.Data.Order)
	if order == nil {
		return nil, NoDataf("%s", virginNoRecordMessage)
	}
	return order, nil
}

// fetchOrderDetail 取订单详情（含逐条里程碑）。
func (a *VirginAdapter) fetchOrderDetail(
	ctx context.Context,
	client *httpClient,
	baseURL, token, bookingReference string,
	timeout time.Duration,
) (virginOrderItem, error) {
	target := baseURL + virginOrderPath + "b" + bookingReference
	response, err := client.get(ctx, target, nil,
		map[string]string{"Authorization": "Bearer " + token}, timeout)
	if err != nil {
		return virginOrderItem{}, Errorf("维珍订单详情请求失败：%v", shortenError(err))
	}
	if response.status >= 400 {
		return virginOrderItem{}, Errorf("维珍订单详情返回 HTTP %d", response.status)
	}
	var parsed virginDetailResponse
	if err := json.Unmarshal([]byte(response.text), &parsed); err != nil {
		return virginOrderItem{}, Errorf("维珍订单详情无法解析：%v", err)
	}
	if len(parsed.Data.OrderItems.OrderItem) == 0 {
		return virginOrderItem{}, Errorf("维珍订单详情为空")
	}
	return virginPickItem(parsed.Data.OrderItems.OrderItem), nil
}

// virginPickOrder 优先取「有未取消条目」的订单，其次取第一个有订单条目的订单。
func virginPickOrder(orders []virginOrder) *virginOrder {
	for index := range orders {
		for _, item := range orders[index].OrderItems.OrderItem {
			if !item.Status.Cancelled && !item.Status.Voided {
				return &orders[index]
			}
		}
	}
	for index := range orders {
		if len(orders[index].OrderItems.OrderItem) > 0 {
			return &orders[index]
		}
	}
	return nil
}

// virginPickItem 优先取未取消/未作废的订单条目（同一运单可能挂着作废单）。
func virginPickItem(items []virginOrderItem) virginOrderItem {
	for _, item := range items {
		if !item.Status.Cancelled && !item.Status.Voided {
			return item
		}
	}
	return items[0]
}

// virginNoRecordError 判断是不是「查无此单」。
func virginNoRecordError(items []virginAPIError) bool {
	for _, item := range items {
		code := strings.ToUpper(strings.TrimSpace(item.Code))
		if strings.Contains(code, "BOOKING_NOT_FOUND") || strings.Contains(code, "NOT_FOUND") {
			return true
		}
		text := strings.ToLower(firstNonEmpty(item.Display, item.Message))
		if strings.Contains(text, "no matching result") {
			return true
		}
	}
	return false
}

// virginErrorMessage 拼出可读的错误文案。
func virginErrorMessage(items []virginAPIError, raw string) string {
	for _, item := range items {
		if message := firstNonEmpty(item.Display, item.Message, item.Code); message != "" {
			return message
		}
	}
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return truncate(trimmed, 200)
	}
	return "未知错误"
}

// --------------------------------------------------------------------------
// 解析
// --------------------------------------------------------------------------

// virginRecords 把订单详情转成记录。
//
// 一票货可能分多程飞（如 ICN→LHR→YYZ）：多程但只有一段到目的站时仍聚合成一行，
// 起点取第一程的起点、终点取**最深一段**的终点，起飞取第一程、
// 落地取最后一程目的站的实际到达（实际 > 预计 > 计划）。
//
// 同一票分几趟飞时（多段都到达最终目的站），每趟一行并标批次：前面的中转段跟着
// 批次合进同一行，落地与件数取该批到达目的站的那一段。
func virginRecords(
	item virginOrderItem,
	orderNumber, orderStatus string,
	now time.Time,
) []map[string]any {
	events := virginMilestones(item, now)
	status := virginShipmentStatus(item, orderStatus)
	pieces := virginPieces(item)
	legs := virginOrderLegs(virginLegs(item, events))

	jobNo := strings.TrimSpace(item.Reference.JobReferenceNumber)
	bookingNo := strings.TrimSpace(item.Reference.BookingReferenceNumber)
	orderNo := firstNonEmpty(item.Reference.OrderNumber, orderNumber)
	documentNo := virginDocumentNumber(item.ProductInfo.AirCapacity.DocumentInfo)
	cargoType := virginCargoType(
		item.ProductInfo.AirCapacity.CargoInfo.CargoCategory,
		item.ProductInfo.AirCapacity.CargoInfo.CargoType,
	)

	if len(legs) == 0 {
		// 没有航段时退回「单条记录 + 全部事件」，起降时间从事件里推
		if len(events) == 0 {
			return nil
		}
		return []map[string]any{
			virginEventOnlyRecord(item, events, status, pieces, documentNo, cargoType),
		}
	}

	first := legs[0]
	deepest := legs[len(legs)-1]

	origin := virginPlaceCode(first.BoardPoint.Code)
	if origin == "" {
		origin = virginPlaceCode(first.TransportInfo.Origin)
	}
	if origin == "" {
		origin = virginPlaceCode(item.ProductInfo.AirCapacity.Origin.Code)
	}
	destination := virginPlaceCode(deepest.OffPoint.Code)
	if destination == "" {
		destination = virginPlaceCode(deepest.TransportInfo.Destination)
	}
	if destination == "" {
		destination = virginPlaceCode(item.ProductInfo.AirCapacity.Destination.Code)
	}

	// 同一票有多段都到达最终目的站 = 分批：每段一趟，各自一行
	arrivals := make([]int, 0, len(legs))
	for index, leg := range legs {
		if destination != "" && virginLegOffPoint(leg) == destination {
			arrivals = append(arrivals, index)
		}
	}
	if len(arrivals) > 1 {
		records := make([]map[string]any, 0, len(arrivals))
		for position, index := range arrivals {
			batch := make([]virginLeg, 0, len(legs))
			for _, leg := range legs[:index] {
				// 前面到达目的站的段属于别的批次，不能并进这一批
				if virginLegOffPoint(leg) == destination {
					continue
				}
				batch = append(batch, leg)
			}
			batch = append(batch, legs[index])
			records = append(records, virginBatchRecord(item, batch, events, status,
				position, len(arrivals), orderNo, documentNo, cargoType, now))
		}
		return records
	}

	departure, _ := virginPickTime(first.DepartureDateTimeLocal, now)
	if departure == "" {
		// 第一程没排时刻时，退到最早一个有时刻的航段
		for _, leg := range legs {
			if value, _ := virginPickTime(leg.DepartureDateTimeLocal, now); value != "" {
				departure = value
				break
			}
		}
	}

	// 落地只取「终点就是本票目的地」的航段，避免把中转站的到达当成最终落地；
	// 最深一段没排时刻时，往前找同目的地的航段。
	arrival, arrivalKind := "", ""
	for index := len(legs) - 1; index >= 0; index-- {
		if virginLegOffPoint(legs[index]) != destination {
			continue
		}
		if value, kind := virginPickTime(legs[index].ArrivalDateTimeLocal, now); value != "" {
			arrival, arrivalKind = value, kind
			break
		}
	}

	flights := make([]string, 0, len(legs))
	for _, leg := range legs {
		flights = append(flights, virginFlightNo(leg.TransportInfo.Carrier, leg.TransportInfo.Number))
	}

	recordPieces := pieces
	if deepest.Quantity.Piece > 0 {
		value := deepest.Quantity.Piece
		recordPieces = &value
	}

	return []map[string]any{{
		"flight_no":      strings.Join(dedupeStrings(flights), "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         recordPieces,
		"batch_label":    "",
		"milestones":     milestoneMaps(events),
		"document_no":    documentNo,
		"job_no":         jobNo,
		"booking_no":     bookingNo,
		"order_no":       orderNo,
		"cargo_type":     cargoType,
	}}
}

// virginBatchRecord 一批一行：中转段跟批次合并（航班号/起飞取整段行程），
// 落地与件数取该批到达目的站的那一段。
func virginBatchRecord(
	item virginOrderItem,
	batch []virginLeg,
	events []milestone,
	status string,
	position, total int,
	orderNo, documentNo, cargoType string,
	now time.Time,
) map[string]any {
	first, last := batch[0], batch[len(batch)-1]

	origin := virginPlaceCode(first.BoardPoint.Code)
	if origin == "" {
		origin = virginPlaceCode(first.TransportInfo.Origin)
	}
	if origin == "" {
		origin = virginPlaceCode(item.ProductInfo.AirCapacity.Origin.Code)
	}
	destination := virginLegOffPoint(last)
	if destination == "" {
		destination = virginPlaceCode(item.ProductInfo.AirCapacity.Destination.Code)
	}

	departure, _ := virginPickTime(first.DepartureDateTimeLocal, now)
	if departure == "" {
		for _, leg := range batch {
			if value, _ := virginPickTime(leg.DepartureDateTimeLocal, now); value != "" {
				departure = value
				break
			}
		}
	}
	arrival, arrivalKind := virginPickTime(last.ArrivalDateTimeLocal, now)

	flights := make([]string, 0, len(batch))
	for _, leg := range batch {
		flights = append(flights, virginFlightNo(leg.TransportInfo.Carrier, leg.TransportInfo.Number))
	}

	recordPieces := virginPieces(item)
	if last.Quantity.Piece > 0 {
		value := last.Quantity.Piece
		recordPieces = &value
	}

	return map[string]any{
		"flight_no":      strings.Join(dedupeStrings(flights), "/"),
		"origin":         origin,
		"destination":    destination,
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         recordPieces,
		"batch_label":    itoaInt(position+1) + "/" + itoaInt(total),
		"milestones":     milestoneMaps(events),
		"document_no":    documentNo,
		"job_no":         strings.TrimSpace(item.Reference.JobReferenceNumber),
		"booking_no":     strings.TrimSpace(item.Reference.BookingReferenceNumber),
		"order_no":       orderNo,
		"cargo_type":     cargoType,
	}
}

// virginLegOffPoint 航段的到达站：优先 offPoint，其次 transportInfo.destination。
func virginLegOffPoint(leg virginLeg) string {
	if code := virginPlaceCode(leg.OffPoint.Code); code != "" {
		return code
	}
	return virginPlaceCode(leg.TransportInfo.Destination)
}

// virginEventOnlyRecord 没有航段信息时，用事件拼一条记录。
func virginEventOnlyRecord(
	item virginOrderItem,
	events []milestone,
	status string,
	pieces *int,
	documentNo, cargoType string,
) map[string]any {
	origin := strings.ToUpper(strings.TrimSpace(item.ProductInfo.AirCapacity.Origin.Code))
	destination := strings.ToUpper(strings.TrimSpace(item.ProductInfo.AirCapacity.Destination.Code))
	if first := firstMilestone(events, func(m milestone) bool { return true }); first != nil {
		origin = firstNonEmpty(origin, strings.ToUpper(first.Station))
	}

	var departure string
	if dep := virginDepartureEvent(events); dep != nil {
		departure = dep.Time
	}
	arrival, arrivalKind := "", ""
	if arrivalEvent := virginArrivalEvent(events); arrivalEvent != nil {
		arrival = arrivalEvent.Time
		destination = firstNonEmpty(strings.ToUpper(arrivalEvent.Station), destination)
		// 事件时间是「已发生」的，按实际到达处理
		arrivalKind = "实际"
	}

	return map[string]any{
		"flight_no":      uniqueFlights(events),
		"origin":         origin,
		"destination":    destination,
		"departure_time": departure,
		"arrival_time":   arrival,
		"arrival_kind":   arrivalKind,
		"status":         status,
		"pieces":         pieces,
		"batch_label":    "",
		"milestones":     milestoneMaps(events),
		"document_no":    documentNo,
		"job_no":         strings.TrimSpace(item.Reference.JobReferenceNumber),
		"booking_no":     strings.TrimSpace(item.Reference.BookingReferenceNumber),
		"order_no":       strings.TrimSpace(item.Reference.OrderNumber),
		"cargo_type":     cargoType,
	}
}

// virginLegs 取航段：优先 offerItinerary，其次按里程碑里的航班归并，最后退回 routes。
func virginLegs(item virginOrderItem, events []milestone) []virginLeg {
	legs := item.ProductInfo.AirCapacity.OfferItinerary.Itinerary
	if len(legs) == 0 {
		legs = virginLegsFromMilestones(item.FulfillmentInfo.ServiceInfo.Milestone)
	}
	if len(legs) == 0 {
		legs = virginLegsFromRoutes(item.ProductInfo.AirCapacity.Routes)
	}
	return legs
}

// virginPlaceCode 机场三字码统一大写去空白。
func virginPlaceCode(value string) string {
	return strings.ToUpper(strings.TrimSpace(value))
}

// virginOrderLegs 把航段排成「第一程 → 最深一段」的顺序。
//
// 三种依据，从强到弱：
//  1. legNumber（接口自己给的段号）；
//  2. 航段链：起点是「不作为任何航段终点的机场」，然后沿 offPoint→boardPoint 往下走；
//  3. 起飞时间。
//
// 排完序后最后一段就是目的地最深的那一段，一票一行的 destination/arrival_time 取自它。
func virginOrderLegs(legs []virginLeg) []virginLeg {
	if len(legs) <= 1 {
		return legs
	}
	ordered := make([]virginLeg, 0, len(legs))
	remaining := make([]virginLeg, len(legs))
	copy(remaining, legs)

	numbered := true
	for _, leg := range legs {
		if leg.LegNumber <= 0 {
			numbered = false
			break
		}
	}
	if numbered {
		sort.SliceStable(remaining, func(left, right int) bool {
			return remaining[left].LegNumber < remaining[right].LegNumber
		})
		return remaining
	}

	code := func(place virginPlace) string {
		return strings.ToUpper(strings.TrimSpace(place.Code))
	}
	start := -1
	for index, leg := range remaining {
		board := code(leg.BoardPoint)
		terminal := false
		for other, candidate := range remaining {
			if other == index || board == "" {
				continue
			}
			if code(candidate.OffPoint) == board {
				terminal = true
				break
			}
		}
		if !terminal {
			start = index
			break
		}
	}
	if start >= 0 {
		used := make([]bool, len(remaining))
		current := start
		for current >= 0 {
			used[current] = true
			ordered = append(ordered, remaining[current])
			off := code(remaining[current].OffPoint)
			next := -1
			for index, candidate := range remaining {
				if used[index] || off == "" {
					continue
				}
				if code(candidate.BoardPoint) == off {
					next = index
					break
				}
			}
			current = next
		}
		for index, leg := range remaining {
			if !used[index] {
				ordered = append(ordered, leg)
			}
		}
		return ordered
	}

	sort.SliceStable(remaining, func(left, right int) bool {
		return remaining[left].DepartureDateTimeLocal.string() < remaining[right].DepartureDateTimeLocal.string()
	})
	return remaining
}

// virginLegsFromMilestones 里程碑里带了航段（起降时间＋航班号，字段未必齐全），
// 按航班号合并（缺的字段互相补全）后按起飞时间排序。
func virginLegsFromMilestones(items []virginMilestone) []virginLeg {
	order := make([]string, 0, 4)
	seen := map[string]*virginLeg{}

	for _, item := range items {
		if item.StatusData.Itinerary == nil {
			continue
		}
		leg := *item.StatusData.Itinerary
		flight := virginFlightNo(leg.TransportInfo.Carrier, leg.TransportInfo.Number)
		if flight == "" {
			continue
		}
		existing, ok := seen[flight]
		if !ok {
			fresh := leg
			// LegNumber 留给 virginLegs 之前的时序排序，这里不写死
			fresh.LegNumber = 0
			seen[flight] = &fresh
			order = append(order, flight)
			continue
		}
		// 同一航班的其它事件只是重复描述，缺什么补什么
		if strings.TrimSpace(existing.BoardPoint.Code) == "" {
			existing.BoardPoint = leg.BoardPoint
		}
		if strings.TrimSpace(existing.OffPoint.Code) == "" {
			existing.OffPoint = leg.OffPoint
		}
		existing.DepartureDateTimeLocal = virginMergeTimes(existing.DepartureDateTimeLocal, leg.DepartureDateTimeLocal)
		existing.ArrivalDateTimeLocal = virginMergeTimes(existing.ArrivalDateTimeLocal, leg.ArrivalDateTimeLocal)
	}

	legs := make([]virginLeg, 0, len(order))
	for _, flight := range order {
		legs = append(legs, *seen[flight])
	}
	sort.SliceStable(legs, func(left, right int) bool {
		return legs[left].DepartureDateTimeLocal.string() < legs[right].DepartureDateTimeLocal.string()
	})
	return legs
}

// virginMergeTimes 合并同一航班的多份时间（字段级：谁有值用谁的，都有取更早的）。
func virginMergeTimes(current, incoming virginDateTimes) virginDateTimes {
	pick := func(left, right string) string {
		switch {
		case left == "":
			return right
		case right == "":
			return left
		case right < left:
			return right
		}
		return left
	}
	return virginDateTimes{
		Schedule:  pick(current.Schedule, incoming.Schedule),
		Estimated: pick(current.Estimated, incoming.Estimated),
		Actual:    pick(current.Actual, incoming.Actual),
	}
}

// virginLegsFromRoutes routes[] 只有航点与承运人，没有时间。
func virginLegsFromRoutes(routes []virginRoute) []virginLeg {
	legs := make([]virginLeg, 0, len(routes)*2)
	for _, route := range routes {
		if strings.TrimSpace(route.Apt1) != "" && strings.TrimSpace(route.Apt2) != "" {
			legs = append(legs, virginLeg{
				BoardPoint:    virginPlace{Code: route.Apt1},
				OffPoint:      virginPlace{Code: route.Apt2},
				TransportInfo: virginTransport{Carrier: route.Carrier1},
			})
		}
		if strings.TrimSpace(route.Apt2) != "" && strings.TrimSpace(route.Apt20) != "" {
			legs = append(legs, virginLeg{
				BoardPoint:    virginPlace{Code: route.Apt2},
				OffPoint:      virginPlace{Code: route.Apt20},
				TransportInfo: virginTransport{Carrier: route.Carrier2},
			})
		}
	}
	return legs
}

// virginMilestones 把接口的里程碑转成统一的 milestone（按时间升序）。
func virginMilestones(item virginOrderItem, now time.Time) []milestone {
	raw := item.FulfillmentInfo.ServiceInfo.Milestone
	items := make([]milestone, 0, len(raw))
	for _, entry := range raw {
		event := timestr.Clean(entry.Code.Description)
		if event == "" {
			event = timestr.Clean(entry.Code.Code)
		}
		if event == "" {
			continue
		}
		flight := ""
		if entry.StatusData.Itinerary != nil {
			flight = virginFlightNo(entry.StatusData.Itinerary.TransportInfo.Carrier,
				entry.StatusData.Itinerary.TransportInfo.Number)
		}
		desc := ""
		if entry.DelayOntime != nil {
			desc = timestr.Clean(entry.DelayOntime.Description)
		}
		achieved, ok := virginNormalizeTime(entry.StatusDate.Achieved, now)
		if !ok {
			achieved = ""
		}
		items = append(items, milestone{
			Time:    achieved,
			Station: strings.ToUpper(timestr.Clean(entry.Station.Code)),
			Flight:  flight,
			Event:   event,
			Desc:    desc,
		})
	}
	return virginSortMilestones(items)
}

// virginSortMilestones 按时间升序（空时间排最后，原始顺序保持稳定）。
func virginSortMilestones(items []milestone) []milestone {
	sorted := make([]milestone, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(left, right int) bool {
		leftTime, rightTime := sorted[left].Time, sorted[right].Time
		switch {
		case leftTime == "" && rightTime == "":
			return false
		case leftTime == "":
			return false
		case rightTime == "":
			return true
		}
		return leftTime < rightTime
	})
	return sorted
}

// virginDepartureEvent / virginArrivalEvent 在没有航段信息时挑出首飞与落地事件。
//
// milestone.go 里的 isDepartureEvent 把 "received" 也算出发、isArrivalEvent 把 "RCF"
// 也算到达（对国内站点的中文文案合适），但维珍的 RCF 文案是 "Received at ..."，
// 时间比真正的 ARR 更晚，直接用会把落地时间取错，所以这里先按 "depart"/"arriv" 精确匹配。
func virginDepartureEvent(events []milestone) *milestone {
	if hit := firstMilestone(events, func(m milestone) bool {
		return strings.Contains(strings.ToLower(m.Event), "departed")
	}); hit != nil {
		return hit
	}
	return firstMilestone(events, func(m milestone) bool { return isDepartureEvent(m.Event) })
}

func virginArrivalEvent(events []milestone) *milestone {
	// 只认 "arrived"：维珍的 NFD 文案是 "Agent has been Notified of arrival ..."，
	// 用 "arriv" 会把它当成落地（时间比真正的 ARR 更晚）。
	if hit := lastMilestone(events, func(m milestone) bool {
		return strings.Contains(strings.ToLower(m.Event), "arrived")
	}); hit != nil {
		return hit
	}
	return lastMilestone(events, func(m milestone) bool { return isArrivalEvent(m.Event) })
}

// virginShipmentStatus 页面状态：优先 latestMilestone，其次最新事件，最后订单状态。
func virginShipmentStatus(item virginOrderItem, orderStatus string) string {
	raw := item.FulfillmentInfo.ServiceInfo.Milestone
	for _, entry := range raw {
		if !entry.LatestMilestone {
			continue
		}
		if text := timestr.Clean(entry.Code.Description); text != "" {
			return text
		}
	}
	// 接口按「最新在前」返回
	for _, entry := range raw {
		if text := timestr.Clean(entry.Code.Description); text != "" {
			return text
		}
	}
	return timestr.Clean(orderStatus)
}

// virginPieces 件数。
func virginPieces(item virginOrderItem) *int {
	quantities := item.ProductInfo.AirCapacity.CargoInfo.QuantityInfo
	for _, quantity := range quantities {
		if quantity.Piece > 0 {
			value := quantity.Piece
			return &value
		}
	}
	for _, entry := range item.FulfillmentInfo.ServiceInfo.Milestone {
		if entry.StatusData.Quantity != nil && entry.StatusData.Quantity.Piece > 0 {
			value := entry.StatusData.Quantity.Piece
			return &value
		}
	}
	return nil
}

// virginPickTime 按「实际 > 预计 > 计划」取时间，并给出对应的口径。
func virginPickTime(times virginDateTimes, now time.Time) (string, string) {
	candidates := []struct{ value, kind string }{
		{times.Actual, "实际"},
		{times.Estimated, "预计"},
		{times.Schedule, "计划"},
	}
	for _, candidate := range candidates {
		if display, ok := virginNormalizeTime(candidate.value, now); ok {
			return display, candidate.kind
		}
	}
	return "", ""
}

// virginNormalizeTime 规范成 "YYYY-MM-DD HH:MM"；空值与占位值（0000-00-00）视为没有。
func virginNormalizeTime(value string, now time.Time) (string, bool) {
	text := strings.TrimSpace(value)
	if text == "" || strings.HasPrefix(text, "0000") {
		return "", false
	}
	display, parsed := timestr.Normalize(text, nil, now)
	if parsed == nil {
		return "", false
	}
	return display, true
}

// virginFlightNo 拼航班号（VS + 0147 → VS0147）。
func virginFlightNo(carrier, number string) string {
	code := strings.ToUpper(strings.TrimSpace(carrier))
	digits := strings.TrimSpace(number)
	switch {
	case code == "":
		return digits
	case digits == "":
		return code
	}
	return code + digits
}

// virginCargoType 货物类别：页面把 cargoCategory=F 显示成 "Hard Freight"。
func virginCargoType(category, cargoType string) string {
	code := strings.ToUpper(strings.TrimSpace(category))
	if code == "F" {
		return "Hard Freight"
	}
	if code != "" {
		return code
	}
	return strings.TrimSpace(cargoType)
}

// virginDocumentNumber 拼运单号（932 + 78904291 → 932-78904291）。
func virginDocumentNumber(info virginDocumentInfo) string {
	prefix := strings.TrimSpace(info.DocumentPrefix)
	number := strings.TrimSpace(info.DocumentNumber)
	switch {
	case prefix == "" || number == "":
		return firstNonEmpty(prefix, number)
	}
	return prefix + "-" + number
}

// virginDebugHTML 把关键信息塞进一个 <pre>，便于排查（与国泰的做法一致）。
func virginDebugHTML(item virginOrderItem, orderNumber string, records []map[string]any) string {
	summary := map[string]any{
		"document_no": virginDocumentNumber(item.ProductInfo.AirCapacity.DocumentInfo),
		"job_no":      strings.TrimSpace(item.Reference.JobReferenceNumber),
		"booking_no":  strings.TrimSpace(item.Reference.BookingReferenceNumber),
		"order_no":    firstNonEmpty(item.Reference.OrderNumber, orderNumber),
		"origin":      strings.ToUpper(strings.TrimSpace(item.ProductInfo.AirCapacity.Origin.Code)),
		"destination": strings.ToUpper(strings.TrimSpace(item.ProductInfo.AirCapacity.Destination.Code)),
		"milestones":  len(item.FulfillmentInfo.ServiceInfo.Milestone),
		"records":     len(records),
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		return ""
	}
	text := string(encoded)
	text = strings.ReplaceAll(text, "<", "&lt;")
	return "<pre id='vs-result'>" + truncate(text, 8000) + "</pre>"
}

// string 便于排序时把 nil 安全地转成文本。
func (d virginDateTimes) string() string {
	return firstNonEmpty(d.Actual, d.Estimated, d.Schedule)
}
