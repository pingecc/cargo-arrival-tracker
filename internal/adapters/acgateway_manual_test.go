package adapters

import (
	"encoding/json"
	"os"
	"testing"
)

// TestACGatewayParseManual 用人工辅助取数拿到的真实网关 JSON 校准解析。
// 设置环境变量 AC_GATEWAY_JSON=<文件路径> 后运行：
//
//	AC_GATEWAY_JSON=.tmp_probe/acman/gw_success_01424865153.json go test ./internal/adapters -run TestACGatewayParseManual -v
//
// 未设置环境变量时跳过。
func TestACGatewayParseManual(t *testing.T) {
	path := os.Getenv("AC_GATEWAY_JSON")
	if path == "" {
		t.Skip("未设置 AC_GATEWAY_JSON，跳过（等人工辅助取数的样本）")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("样本不是合法 JSON：%v", err)
	}
	records := acRecordsFromGateway(payload)
	if len(records) == 0 {
		t.Fatalf("专用解析未解析出批次；样本顶层键：%v", topKeys(payload))
	}
	for index, record := range records {
		t.Logf("记录 %d：%v", index, summaryOf(record))
	}
	// 打印顶层结构键名，便于把通用扫描固化成专用解析
	t.Logf("顶层键：%v", topKeys(payload))
}

func topKeys(payload map[string]any) []string {
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	return keys
}

func summaryOf(record map[string]any) string {
	return record["flight_no"].(string) + " " +
		record["origin"].(string) + "->" +
		record["destination"].(string) + " " +
		record["departure_time"].(string) + "/" +
		record["arrival_time"].(string) + " pieces=" +
		toStringForTest(record["pieces"]) + " batch=" +
		record["batch_label"].(string)
}

func toStringForTest(value any) string {
	if value == nil {
		return "-"
	}
	if typed, ok := value.(*int); ok {
		if typed == nil {
			return "-"
		}
		return itoaInt(*typed)
	}
	return "-"
}
