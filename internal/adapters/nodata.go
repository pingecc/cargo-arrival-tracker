package adapters

import (
	"errors"
	"fmt"
)

// NoDataError 表示「航司系统里确实没有这票的数据」。
//
// 它和 AdapterError（超时、风控、验证码、页面改版…）要分开：前者是正常的业务状态
// （通常还没收运 / 还没录入 / 单号有误 / 已作废），后者才是需要人工处理的故障。
// 工作台据此把结果标成「暂无数据」而不是「异常」，避免单证员把没数据的票当故障排查。
type NoDataError struct {
	Message string
}

func (e *NoDataError) Error() string {
	return e.Message
}

// NoDataf 构造「航司暂无该票数据」错误；文案与实际查询失败的错误保持原样。
func NoDataf(format string, args ...any) error {
	return &NoDataError{Message: fmt.Sprintf(format, args...)}
}

// IsNoData 判断错误是否属于「航司暂无数据」（含被包装过的情况）。
func IsNoData(err error) bool {
	var target *NoDataError
	return errors.As(err, &target)
}
