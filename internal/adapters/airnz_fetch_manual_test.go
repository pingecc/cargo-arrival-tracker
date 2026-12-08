package adapters

// 手动联调：用真实浏览器跑一遍 086 的完整抓取（接口优先 + DOM 兜底），
// 打印落地时间/口径/状态，确认取到的是第二段（最终目的港）的落地。
//
// 运行：AIRNZ_FETCH_TEST=1 AIRNZ_AWBS=086-60431943,086-60431954 \
//
//	go test ./internal/adapters -run TestManualAirNZFetch -v -count=1
//
// 依赖外网 + Chrome，普通 CI 不跑（文件名带 manual）。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"arrivaltracker/internal/rules"
)

func TestManualAirNZFetch(t *testing.T) {
	if os.Getenv("AIRNZ_FETCH_TEST") == "" {
		t.Skip("设置 AIRNZ_FETCH_TEST=1 才运行真实站点抓取")
	}
	registry, err := rules.Load(filepath.Join("..", "..", "config", "airlines.json"))
	if err != nil {
		t.Fatalf("加载规则失败：%v", err)
	}
	rule := registry.Get("086")
	if rule == nil {
		t.Fatalf("缺少 086 规则")
	}
	raw := strings.TrimSpace(os.Getenv("AIRNZ_AWBS"))
	if raw == "" {
		raw = "086-60431943"
	}
	adapter := NewAirNZAdapter()
	defer adapter.Close()

	for _, awb := range strings.Split(raw, ",") {
		awb = strings.TrimSpace(awb)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		result, fetchErr := adapter.Fetch(ctx, rule, awb)
		cancel()
		if fetchErr != nil {
			t.Errorf("%s 抓取失败：%v", awb, fetchErr)
			continue
		}
		if len(result.Records) == 0 {
			t.Errorf("%s 没有记录", awb)
			continue
		}
		for _, record := range result.Records {
			t.Logf("%s 记录：%v", awb, summaryOf(record))
			pieces := "-"
			if value, ok := record["pieces"].(*int); ok && value != nil {
				pieces = itoaInt(*value)
			}
			t.Logf("%s → 航班 %v %v→%v 起飞 %v 落地 %v（%v）状态 %v 件数 %s",
				awb,
				record["flight_no"], record["origin"], record["destination"],
				record["departure_time"], record["arrival_time"], record["arrival_kind"],
				record["status"], pieces)
			if milestones, ok := record["milestones"].([]map[string]any); ok {
				t.Logf("%s 里程碑 %d 条，最后一条：%v", awb, len(milestones), milestones[len(milestones)-1])
			}
		}
	}
}
