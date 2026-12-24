// Package model 定义对外输出的查询结果结构。
//
// 字段顺序、JSON 名称与 Python 版 app/schemas.py 的 QueryResult 完全一致；
// 可空字段用指针表示，序列化时输出 null（不使用 omitempty）。
package model

// Result 一次查询中的一条记录（分批运单会返回多条）。
type Result struct {
	Seq         *int    `json:"seq"`
	RawInput    *string `json:"raw_input"`
	AWB         string  `json:"awb"`
	BatchLabel  *string `json:"batch_label"`
	AirlineCode string  `json:"airline_code"`
	AirlineName string  `json:"airline_name"`
	FlightNo    *string `json:"flight_no"`
	Origin      *string `json:"origin"`
	Destination *string `json:"destination"`
	Pieces      *int    `json:"pieces"`
	// TotalPieces 提单整票件数（订舱总量）。分批运单里各批 Pieces 是各批件数，
	// 已到批次的合计可能小于整票（例如 106 件只到了 42 件）；
	// 汇总展示「总箱数」时应优先用本字段。
	TotalPieces   *int    `json:"total_pieces"`
	DepartureTime *string `json:"departure_time"`
	ArrivalTime   *string `json:"arrival_time"`
	ArrivalKind   *string `json:"arrival_kind"`
	Status        *string `json:"status"`
	SourceURL     *string `json:"source_url"`
	FetchedAt     string  `json:"fetched_at"`
	OK            bool    `json:"ok"`
	Error         *string `json:"error"`
	// NoData 航司系统里没有这票的数据（未收运/单号有误/已作废），不是查询失败。
	// 工作台据此把结果标成「暂无数据」，与真正的异常区分开。
	NoData     bool    `json:"no_data,omitempty"`
	DurationMs *int    `json:"duration_ms"`
	RawExcerpt *string `json:"raw_excerpt"`
	// Milestones 运输节点明细（仅东航 112 / 南航 784 提供，其他航司为 null）。
	Milestones []map[string]any `json:"milestones,omitempty"`
}

// Str 返回字符串指针；空串按「无值」处理，输出 null。
func Str(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// StrAlways 返回字符串指针，空串也照样输出（用于必须显示空串的场合）。
func StrAlways(value string) *string {
	return &value
}

// Int 返回整数指针。
func Int(value int) *int {
	return &value
}

// IntFromNumber 把 JSON 里可能是 float64/string 的件数转成整数指针。
func IntFromNumber(value any) *int {
	switch typed := value.(type) {
	case nil:
		return nil
	case int:
		return &typed
	case int64:
		converted := int(typed)
		return &converted
	case float64:
		converted := int(typed)
		return &converted
	case float32:
		converted := int(typed)
		return &converted
	case string:
		return nil
	}
	return nil
}
