// Package query 单票查询编排：匹配航司 → 抓取页面 → 解析字段。
//
// 一个提单号可能返回多条结果：分批运单分多趟航班时，每趟航班一条记录。
// 对应 Python 版 app/scraper.py。
package query

import (
	"context"
	"errors"
	"log"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/adapters"
	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/parser"
	"arrivaltracker/internal/rules"
	"arrivaltracker/internal/tracktrace"
)

// Resolver 运单归属航司识别器（未配置前缀时的兜底，可替换便于测试）。
type Resolver interface {
	Resolve(ctx context.Context, awbNumber string) *tracktrace.Hint
}

// Queryer 查询编排器。
type Queryer struct {
	registryMu sync.RWMutex
	registry   *rules.Registry

	Adapters *adapters.Registry
	Resolver Resolver
	Settings *config.Settings
}

// New 构造编排器。
func New(reg *rules.Registry, adapterRegistry *adapters.Registry, settings *config.Settings) *Queryer {
	if settings == nil {
		settings = config.Get()
	}
	if adapterRegistry == nil {
		adapterRegistry = adapters.Default()
	}
	return &Queryer{
		registry: reg,
		Adapters: adapterRegistry,
		Resolver: tracktrace.Default(),
		Settings: settings,
	}
}

// SetRegistry 热更新航司规则（/api/airlines/reload 使用）。
func (q *Queryer) SetRegistry(reg *rules.Registry) {
	q.registryMu.Lock()
	q.registry = reg
	q.registryMu.Unlock()
}

// Registry 返回当前规则集。
func (q *Queryer) Registry() *rules.Registry {
	q.registryMu.RLock()
	defer q.registryMu.RUnlock()
	return q.registry
}

// proxyForRule 取兜底查询用的代理：规则里配了就用规则的，否则用全局设置。
func (q *Queryer) proxyForRule(rule *rules.Rule) string {
	if rule != nil {
		if proxy := strings.TrimSpace(anyval.AsString(rule.Request["proxy"])); proxy != "" {
			return proxy
		}
	}
	if q.Settings != nil {
		return q.Settings.ProxyURL
	}
	return ""
}

// enrichFlightStatsArrival 用 FlightStats 反查补齐落地时间（目前仅 014 加航）。
//
// 背景：加航航班级网关故障期间（2026-12 连续多日 502，正常浏览器也查不到），
// 主链路降级成站点级数据（无航班/时间）、AWBHub 兜底只有起飞时间。
// 此时用已知航班号（flight_no 形如 AC008/AC034，取末段）按出发日期去
// FlightStats 反查末段航班的到达时间补上。
//
// 口径：航班到达 ≠ 货站里程碑（FAR/RCF），所以统一标「预计」（到达航班已过点
// 也不标「实际」），避免误触发工作台的落地判定与自动停止；站方恢复后主链路
// 会给出真正的里程碑，下次查询自然覆盖。
func (q *Queryer) enrichFlightStatsArrival(ctx context.Context, results []model.Result, prefix, proxyURL string) {
	if prefix != "014" {
		return
	}
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()

	cache := map[string]string{}
	for index := range results {
		result := &results[index]
		if !result.OK || result.FlightNo == nil || (result.ArrivalTime != nil && strings.TrimSpace(*result.ArrivalTime) != "") {
			continue
		}
		flightNo := strings.TrimSpace(*result.FlightNo)
		if flightNo == "" || result.DepartureTime == nil || len(*result.DepartureTime) < 10 {
			continue
		}
		// 取末段航班（多段时分批行记录的是「首段/末段」）
		segments := strings.Split(flightNo, "/")
		last := strings.TrimSpace(segments[len(segments)-1])
		departureDate := (*result.DepartureTime)[:10]
		cacheKey := last + "@" + departureDate
		arrival, cached := cache[cacheKey]
		if !cached {
			flight := strings.ToUpper(strings.TrimSpace(last))
			arrivalInfo, err := adapters.FlightStatsArrival(fetchCtx, flight, departureDate, proxyURL)
			if err != nil {
				log.Printf("[flightstats] %s 反查 %s 到达时间失败：%v", result.AWB, flight, err)
				cache[cacheKey] = ""
				continue
			}
			arrival = arrivalInfo.Time
			cache[cacheKey] = arrival
			// 口径统一「预计」；状态里说明数据来源与限制
			result.ArrivalKind = model.Str("预计")
			if result.Status == nil || strings.TrimSpace(*result.Status) == "" ||
				strings.Contains(*result.Status, "运输中") || strings.Contains(*result.Status, "暂无") {
				result.Status = model.Str("航班 " + arrivalInfo.Flight + " " + arrivalPhrase(arrivalInfo) +
					"（FlightStats 航班口径，货站里程碑暂缺）")
			}
			if result.SourceURL == nil || strings.TrimSpace(*result.SourceURL) == "" {
				result.SourceURL = model.Str("https://www.flightstats.com/v2/flight-tracker/" + flight)
			}
		} else if arrival != "" {
			result.ArrivalTime = model.Str(arrival)
			result.ArrivalKind = model.Str("预计")
		}
		if arrival != "" {
			result.ArrivalTime = model.Str(arrival)
			if result.ArrivalKind == nil || strings.TrimSpace(*result.ArrivalKind) == "" {
				result.ArrivalKind = model.Str("预计")
			}
		}
	}
}

// arrivalPhrase 到达时间的描述措辞（过去=已抵达，未来=预计抵达）。
// 展示时间是目的地当地时区：优先按 FlightStats 给的时区换算成 UTC 判断，
// 缩写不认识时退回本机时区的粗略比较。
func arrivalPhrase(info *adapters.FlightArrival) string {
	if instant, ok := info.InstantUTC(); ok {
		if time.Now().UTC().After(instant.Add(30 * time.Minute)) {
			return "已于 " + info.Time + " 抵达"
		}
		return "预计 " + info.Time + " 抵达"
	}
	parsed, err := time.ParseInLocation("2006-01-02 15:04", info.Time, time.Local)
	if err != nil {
		return "预计 " + info.Time + " 抵达"
	}
	if time.Now().After(parsed.Add(30 * time.Minute)) {
		return "已于 " + info.Time + " 抵达"
	}
	return "预计 " + info.Time + " 抵达"
}

// Query 先按航司自己的规则查；结果不可用（没有航班号/落地时间）或失败时，
// 先试规则指定的兜底适配器（如 014 经 trackandtrace 跳转），再用 AWBHub。
func (q *Queryer) Query(ctx context.Context, raw string) []model.Result {
	results := q.queryPrimary(ctx, raw)
	if hasUsableResults(results) {
		parsed := awb.Parse(raw)
		q.enrichFlightStatsArrival(ctx, results, parsed.Prefix, q.proxyForRule(nil))
		return results
	}
	parsed := awb.Parse(raw)
	rule := q.Registry().Match(parsed.Canonical)

	if rule != nil {
		if name := strings.TrimSpace(anyval.AsString(rule.Request["fallback_adapter"])); name != "" {
			if adapter, err := q.Adapters.Get(name); err == nil {
				if fallback := q.queryFallbackAdapter(ctx, adapter, rule, parsed.Canonical, parsed.Prefix, raw); len(fallback) > 0 {
					return fallback
				}
			} else {
				log.Printf("规则 %s 的兜底适配器 %q 不可用：%v", rule.Code, name, err)
			}
		}
	}

	if q.Settings != nil && !q.Settings.AWBHubFallback {
		return results
	}
	fallback, noDataFallback, reason := q.queryAWBHub(ctx, raw)
	if len(fallback) > 0 {
		q.enrichFlightStatsArrival(ctx, fallback, parsed.Prefix, q.proxyForRule(rule))
		return fallback
	}
	// 兜底也没拿到：在主错误后面补一句，避免用户以为没走 AWBHub
	hint := "（AWBHub 也没有该运单的数据）"
	if !noDataFallback {
		hint = ""
		if reason != "" {
			hint = "（AWBHub 兜底失败：" + reason + "）"
		}
	}
	for index := range results {
		if results[index].OK || results[index].Error == nil {
			continue
		}
		message := strings.TrimSpace(*results[index].Error)
		if message == "" {
			continue
		}
		results[index].Error = model.Str(message + hint)
	}
	return results
}

// queryFallbackAdapter 跑规则里的兜底适配器（结果不可用时才会调用）。
func (q *Queryer) queryFallbackAdapter(
	ctx context.Context,
	adapter adapters.Adapter,
	rule *rules.Rule,
	canonical, prefix, raw string,
) []model.Result {
	// 同样用独立超时：前面的主适配器可能已经把父 context 拖到期
	base := context.WithoutCancel(ctx)
	fallbackCtx, cancel := context.WithTimeout(base, 150*time.Second)
	defer cancel()

	started := time.Now()
	result, err := safeFetch(fallbackCtx, adapter, rule, canonical)
	if err != nil || result == nil || len(result.Records) == 0 {
		if err != nil {
			log.Printf("兜底适配器 %s 查询 %s 失败：%v", rule.Adapter, canonical, err)
		}
		return nil
	}
	results := recordsToResults(result.Records, result.URL, rule.Name, prefix, raw, started)
	if !hasUsableResults(results) {
		return nil
	}
	return results
}

// hasUsableResults 至少有一条成功、且带航班号或落地时间，才算「查到了」。
// 加航这类只会返回「已到目的站 74 件」但没有航班/时间的降级结果，应该继续兜底。
func hasUsableResults(results []model.Result) bool {
	for _, item := range results {
		if !item.OK {
			continue
		}
		if strings.TrimSpace(deref(item.ArrivalTime)) != "" || strings.TrimSpace(deref(item.FlightNo)) != "" {
			return true
		}
	}
	return false
}

// queryPrimary 原有流程：匹配规则 → 适配器抓取 → 解析。
func (q *Queryer) queryPrimary(ctx context.Context, raw string) []model.Result {
	started := time.Now()
	fetchedAt := started.Format("2006-01-02 15:04:05")
	parsed := awb.Parse(raw)

	failure := func(message, pageHTML string) []model.Result {
		result := model.Result{
			RawInput:    model.StrAlways(raw),
			AWB:         parsed.Canonical,
			AirlineCode: parsed.Prefix,
			FetchedAt:   fetchedAt,
			OK:          false,
			Error:       model.Str(message),
			DurationMs:  model.Int(elapsedMs(started)),
		}
		if result.AWB == "" {
			result.AWB = strings.TrimSpace(raw)
		}
		if pageHTML != "" {
			result.RawExcerpt = model.Str(parser.PageText(pageHTML, 500))
		}
		return []model.Result{result}
	}

	if parsed.Canonical == "" {
		return failure("提单号为空", "")
	}

	// noDataFailure: 「航司系统里没有这票的数据」不是抓取失败，单独标记，
	// 工作台据此显示「暂无数据」而不是「异常」。
	noDataFailure := func(err error, pageHTML string) []model.Result {
		results := failure(err.Error(), pageHTML)
		if adapters.IsNoData(err) {
			results[0].NoData = true
		}
		return results
	}

	rule := q.Registry().Match(parsed.Canonical)
	if rule == nil {
		if parsed.Prefix != "" {
			// 未配置的前缀：用 track-trace 识别归属航司，给出可操作提示
			if hint := q.Resolver.Resolve(ctx, parsed.Canonical); hint != nil {
				return failure(hint.Describe(), "")
			}
			return failure("未配置航司代码 "+parsed.Prefix+" 的抓取规则（请在 config/airlines.json 中添加）", "")
		}
		return failure("无法识别航司代码，标准运单号应为 3 位航司代码 + 8 位数字，如 999-12345678", "")
	}

	adapter, err := q.Adapters.Get(rule.Adapter)
	if err != nil {
		return failure(err.Error(), "")
	}

	// 单次请求的超时由适配器自己的超时控制；这里只是整体兜底，
	// 需要「取页面建会话 + 调接口」的适配器会连续发多次请求，所以要留出余量。
	budget := q.Settings.FetchTimeout
	if budget <= 0 {
		budget = 25
	}
	overall := time.Duration(budget * 3 * float64(time.Second))
	// 规则可以用 request.budget 覆盖整体预算（南航滑块扫射单票可能到 90 秒）
	if custom, ok := anyval.Float(rule.Request["budget"]); ok && custom > 0 {
		overall = time.Duration(custom * float64(time.Second))
	}
	fetchCtx, cancel := context.WithTimeout(ctx, overall)
	defer cancel()

	pageHTML := ""
	result, err := safeFetch(fetchCtx, adapter, rule, parsed.Canonical)
	if err != nil {
		if errors.Is(fetchCtx.Err(), context.DeadlineExceeded) {
			return failure("查询超时（"+formatSeconds(overall.Seconds())+" 秒），请稍后重试", pageHTML)
		}
		return noDataFailure(err, pageHTML)
	}
	pageHTML = result.HTML

	sourceURL := result.URL
	if strings.TrimSpace(rule.SourceURL) != "" {
		sourceURL = adapters.Render(rule.SourceURL, rule, parsed.Canonical)
	}

	records := result.Records
	if len(records) == 0 {
		extracted, parseErr := parser.ExtractFields(result.HTML, rule.Extract, time.Time{})
		if parseErr != nil {
			return failure(parseErr.Error(), result.HTML)
		}
		records = []map[string]any{{
			"flight_no":      extracted["flight_no"],
			"origin":         extracted["origin"],
			"destination":    extracted["destination"],
			"departure_time": extracted["departure_time"],
			"arrival_time":   extracted["arrival_time"],
			"arrival_kind":   "",
			"status":         extracted["status"],
		}}
	}

	duration := elapsedMs(started)
	results := make([]model.Result, 0, len(records))
	for _, record := range records {
		results = append(results, model.Result{
			RawInput:      model.StrAlways(raw),
			AWB:           parsed.Canonical,
			AirlineCode:   firstNonEmpty(parsed.Prefix, rule.Code),
			AirlineName:   rule.Name,
			FlightNo:      model.Str(recordText(record, "flight_no")),
			Origin:        model.Str(recordText(record, "origin")),
			Destination:   model.Str(recordText(record, "destination")),
			DepartureTime: model.Str(recordText(record, "departure_time")),
			ArrivalTime:   model.Str(recordText(record, "arrival_time")),
			ArrivalKind:   model.Str(recordText(record, "arrival_kind")),
			Status:        model.Str(recordText(record, "status")),
			Pieces:        recordPieces(record),
			TotalPieces:   recordPiecesKey(record, "total_pieces"),
			BatchLabel:    model.Str(recordText(record, "batch_label")),
			SourceURL:     model.Str(sourceURL),
			FetchedAt:     fetchedAt,
			OK:            true,
			DurationMs:    model.Int(duration),
			Milestones:    recordMilestones(record),
		})
	}
	if len(results) == 0 {
		return failure("未解析到任何航班数据", result.HTML)
	}
	fillArrivalKind(results)
	return results
}

// fillArrivalKind 适配器没给落地口径时用状态文案兜底（只推预计/计划）。
//
// DOM 抽取类站点（extract.table）本来就拿不到口径，状态里写「预计到达」时
// 以前会显示「有时间但没类型」，用户看不出这是预计落地。
func fillArrivalKind(results []model.Result) {
	for index := range results {
		if results[index].ArrivalKind != nil && strings.TrimSpace(*results[index].ArrivalKind) != "" {
			continue
		}
		if results[index].ArrivalTime == nil || strings.TrimSpace(*results[index].ArrivalTime) == "" {
			continue
		}
		if kind := adapters.InferArrivalKind(deref(results[index].Status)); kind != "" {
			results[index].ArrivalKind = model.Str(kind)
		}
	}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// ManualFetcher 支持「人工辅助取数」的适配器（目前仅加拿大航空 014）。
type ManualFetcher interface {
	ManualFetch(ctx context.Context, rule *rules.Rule, awbNumber string, windowSeconds int) (*adapters.FetchResult, error)
}

// QueryManual 与 Query 同构，但走「人工辅助取数」：弹出正常浏览器窗口等
// 人工点击查询，程序旁听截获航司网关返回。用于自动化被站点风控拒绝的航司。
func (q *Queryer) QueryManual(ctx context.Context, raw string, windowSeconds int) []model.Result {
	started := time.Now()
	fetchedAt := started.Format("2006-01-02 15:04:05")
	parsed := awb.Parse(raw)

	failure := func(message string) []model.Result {
		result := model.Result{
			RawInput:    model.StrAlways(raw),
			AWB:         parsed.Canonical,
			AirlineCode: parsed.Prefix,
			FetchedAt:   fetchedAt,
			OK:          false,
			Error:       model.Str(message),
			DurationMs:  model.Int(elapsedMs(started)),
		}
		if result.AWB == "" {
			result.AWB = strings.TrimSpace(raw)
		}
		return []model.Result{result}
	}

	if parsed.Canonical == "" {
		return failure("提单号为空")
	}
	rule := q.Registry().Match(parsed.Canonical)
	if rule == nil {
		return failure("未配置航司代码 " + parsed.Prefix + " 的抓取规则")
	}
	adapter, err := q.Adapters.Get(rule.Adapter)
	if err != nil {
		return failure(err.Error())
	}
	manual, ok := adapter.(ManualFetcher)
	if !ok {
		return failure("航司 " + rule.Name + " 不支持人工辅助查询")
	}
	// 人工等待窗口与自动查询的 budget 无关：等的是人，不是接口。
	// 优先级：调用方显式传入 > 规则 manual_window > 默认 300。
	window := windowSeconds
	if window <= 0 {
		window = 300
	}
	if custom, ok := anyval.Float(rule.Request["manual_window"]); ok && custom > 0 && window == 300 {
		window = int(custom)
	}

	result, err := safeManualFetch(ctx, manual, rule, parsed.Canonical, window)
	if err != nil {
		results := failure(err.Error())
		if adapters.IsNoData(err) {
			results[0].NoData = true
		}
		return results
	}

	sourceURL := result.URL
	if strings.TrimSpace(rule.SourceURL) != "" {
		sourceURL = adapters.Render(rule.SourceURL, rule, parsed.Canonical)
	}
	records := result.Records
	if len(records) == 0 {
		return failure("人工辅助取数未解析到航班数据")
	}

	duration := elapsedMs(started)
	results := make([]model.Result, 0, len(records))
	for _, record := range records {
		results = append(results, model.Result{
			RawInput:      model.StrAlways(raw),
			AWB:           parsed.Canonical,
			AirlineCode:   firstNonEmpty(parsed.Prefix, rule.Code),
			AirlineName:   rule.Name,
			FlightNo:      model.Str(recordText(record, "flight_no")),
			Origin:        model.Str(recordText(record, "origin")),
			Destination:   model.Str(recordText(record, "destination")),
			DepartureTime: model.Str(recordText(record, "departure_time")),
			ArrivalTime:   model.Str(recordText(record, "arrival_time")),
			ArrivalKind:   model.Str(recordText(record, "arrival_kind")),
			Status:        model.Str(recordText(record, "status")),
			Pieces:        recordPieces(record),
			TotalPieces:   recordPiecesKey(record, "total_pieces"),
			BatchLabel:    model.Str(recordText(record, "batch_label")),
			SourceURL:     model.Str(sourceURL),
			FetchedAt:     fetchedAt,
			OK:            true,
			DurationMs:    model.Int(duration),
			Milestones:    recordMilestones(record),
		})
	}
	fillArrivalKind(results)
	return results
}

// safeManualFetch 同 safeFetch：panic 转可预期错误。
func safeManualFetch(
	ctx context.Context,
	adapter ManualFetcher,
	rule *rules.Rule,
	awbNumber string,
	windowSeconds int,
) (result *adapters.FetchResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("人工辅助取数 %s 时发生未预期异常：%v", awbNumber, recovered)
			result = nil
			err = errors.New("人工辅助取数出现异常，请查看服务端日志")
		}
	}()
	return adapter.ManualFetch(ctx, rule, awbNumber, windowSeconds)
}

// safeFetch 调用适配器，并把 panic 转成可预期错误（单票异常不能拖垮批次）。
func safeFetch(
	ctx context.Context,
	adapter adapters.Adapter,
	rule *rules.Rule,
	awbNumber string,
) (result *adapters.FetchResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("查询 %s 时发生未预期异常：%v\n%s", awbNumber, recovered, debug.Stack())
			result = nil
			err = errors.New("查询出现异常，请查看服务端日志")
		}
	}()
	return adapter.Fetch(ctx, rule, awbNumber)
}

func recordText(record map[string]any, key string) string {
	return strings.TrimSpace(anyval.AsString(record[key]))
}

func recordPieces(record map[string]any) *int {
	return recordPiecesKey(record, "pieces")
}

// recordPiecesKey 取适配器记录里的整数件数（可能是 *int、数字或字符串）。
func recordPiecesKey(record map[string]any, key string) *int {
	value, exists := record[key]
	if !exists || value == nil {
		return nil
	}
	if pointer, ok := value.(*int); ok {
		return pointer
	}
	return anyval.IntPtr(value)
}

// recordMilestones 取出适配器给出的里程碑明细（东航/南航提供，其他航司没有）。
func recordMilestones(record map[string]any) []map[string]any {
	value, exists := record["milestones"]
	if !exists || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []map[string]any:
		if len(typed) == 0 {
			return nil
		}
		return typed
	case []any:
		result := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if object, ok := item.(map[string]any); ok {
				result = append(result, object)
			}
		}
		if len(result) == 0 {
			return nil
		}
		return result
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func elapsedMs(started time.Time) int {
	return int(time.Since(started) / time.Millisecond)
}

// hasOK 判断结果里是否至少有一条成功。
func hasOK(results []model.Result) bool {
	for _, item := range results {
		if item.OK {
			return true
		}
	}
	return false
}

// queryAWBHub 用 AWBHub 聚合站兜底：航司自己的适配器失败（风控、验证码、站点改版）时再试一次。
// 返回 (nil, true, "") 表示兜底也没有这票的数据；返回 (nil, false, 原因) 表示兜底本身失败，
// 调用方保留原来的失败信息。
func (q *Queryer) queryAWBHub(ctx context.Context, raw string) ([]model.Result, bool, string) {
	parsed := awb.Parse(raw)
	if parsed.Canonical == "" {
		return nil, false, "提单号为空"
	}
	adapter, err := q.Adapters.Get("awbhub")
	if err != nil {
		return nil, false, "适配器不可用"
	}

	rule := q.Registry().Match(parsed.Canonical)
	name := "AWBHub"
	if rule != nil && strings.TrimSpace(rule.Name) != "" {
		name = rule.Name
	}
	synthetic := &rules.Rule{Code: parsed.Prefix, Name: name, Adapter: "awbhub"}

	// AWBHub 的查询是后台队列异步做的（2026-12-24 起），提交后要等一会儿才有结果：
	// 实测 014 这类要 30~40 秒，所以这里给足 150 秒，不再沿用主查询的短预算。
	budget := 150.0
	if q.Settings != nil && q.Settings.FetchTimeout > 0 {
		budget = q.Settings.FetchTimeout * 2
		if budget < 150 {
			budget = 150
		}
		if budget > 180 {
			budget = 180
		}
	}
	started := time.Now()
	// 兜底要独立超时：主适配器（土耳其/加航这类浏览器站点）经常把父 context 拖到期，
	// 直接继承的话一进兜底就 "context deadline exceeded"，等于没兜底。
	base := context.WithoutCancel(ctx)
	fallbackCtx, cancel := context.WithTimeout(base, time.Duration(budget*float64(time.Second)))
	defer cancel()

	result, err := safeFetch(fallbackCtx, adapter, synthetic, parsed.Canonical)
	if err != nil {
		message := err.Error()
		// 适配器把「没有这票的数据」也报成 error：这种情况按没数据提示，不按失败提示
		if adapters.IsNoData(err) ||
			strings.Contains(message, "没有") || strings.Contains(strings.ToLower(message), "not found") {
			return nil, true, ""
		}
		reason := "超时"
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			reason = shortenFallbackError(err)
		}
		log.Printf("AWBHub 兜底查询 %s 失败：%v", parsed.Canonical, err)
		return nil, false, reason
	}
	if result == nil || len(result.Records) == 0 {
		return nil, true, ""
	}
	return recordsToResults(result.Records, result.URL, name, parsed.Prefix, raw, started), false, ""
}

func shortenFallbackError(err error) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return "未知错误"
	}
	runes := []rune(message)
	if len(runes) > 40 {
		return string(runes[:40]) + "…"
	}
	return message
}

// recordsToResults 把适配器给出的规范化记录转成对外结果。
func recordsToResults(
	records []map[string]any,
	sourceURL, airlineName, airlineCode, raw string,
	started time.Time,
) []model.Result {
	fetchedAt := time.Now().Format("2006-01-02 15:04:05")
	duration := elapsedMs(started)
	results := make([]model.Result, 0, len(records))
	for _, record := range records {
		results = append(results, model.Result{
			RawInput:      model.StrAlways(raw),
			AWB:           awb.Parse(raw).Canonical,
			AirlineCode:   airlineCode,
			AirlineName:   airlineName,
			FlightNo:      model.Str(recordText(record, "flight_no")),
			Origin:        model.Str(recordText(record, "origin")),
			Destination:   model.Str(recordText(record, "destination")),
			DepartureTime: model.Str(recordText(record, "departure_time")),
			ArrivalTime:   model.Str(recordText(record, "arrival_time")),
			ArrivalKind:   model.Str(recordText(record, "arrival_kind")),
			Status:        model.Str(recordText(record, "status")),
			Pieces:        recordPieces(record),
			TotalPieces:   recordPiecesKey(record, "total_pieces"),
			BatchLabel:    model.Str(recordText(record, "batch_label")),
			SourceURL:     model.Str(sourceURL),
			FetchedAt:     fetchedAt,
			OK:            true,
			DurationMs:    model.Int(duration),
			Milestones:    recordMilestones(record),
		})
	}
	fillArrivalKind(results)
	return results
}

// formatSeconds 按 Python "%g" 的习惯输出秒数（75、12.5）。
func formatSeconds(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}
