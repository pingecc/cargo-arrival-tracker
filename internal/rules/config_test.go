package rules

import (
	"path/filepath"
	"testing"
)

// 真实配置文件里规则必须完整（source_url 供调用方点击跳转）。
func loadProjectConfig(t *testing.T) *Registry {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "config", "airlines.json"))
	if err != nil {
		t.Fatalf("解析配置文件路径失败：%v", err)
	}
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载生产规则失败：%v", err)
	}
	return registry
}

func TestProjectRulesHaveSourceURL(t *testing.T) {
	registry := loadProjectConfig(t)
	if len(registry.Rules) == 0 {
		t.Fatal("生产规则为空")
	}
	for _, rule := range registry.Rules {
		payload := rule.Public()
		sourceURL, _ := payload["source_url"].(string)
		if sourceURL == "" {
			t.Errorf("航司 %s 的 source_url 为空", rule.Code)
			continue
		}
		if len(sourceURL) < 4 || sourceURL[:4] != "http" {
			t.Errorf("航司 %s 的 source_url 不合法：%s", rule.Code, sourceURL)
		}
		aliases, ok := payload["aliases"].([]string)
		if !ok {
			t.Errorf("航司 %s 的 aliases 不是数组：%T", rule.Code, payload["aliases"])
		}
		_ = aliases
	}
}

func TestProjectRulesCaptureModes(t *testing.T) {
	registry := loadProjectConfig(t)
	for _, code := range []string{"160", "180", "695", "014", "731"} {
		rule := registry.Get(code)
		if rule == nil {
			t.Errorf("缺少截图精配规则：%s", code)
			continue
		}
		if rule.CaptureMode() != "steps" {
			t.Errorf("%s capture_mode = %q，want steps", code, rule.CaptureMode())
		}
		if len(rule.Capture) == 0 || rule.Capture["steps"] == nil {
			t.Errorf("%s 缺少 capture.steps", code)
		}
	}
	for _, code := range []string{"205", "297", "838"} {
		rule := registry.Get(code)
		if rule == nil {
			t.Errorf("缺少 auto 截图规则：%s", code)
			continue
		}
		if rule.CaptureMode() != "auto" {
			t.Errorf("%s capture_mode = %q，want auto", code, rule.CaptureMode())
		}
	}
}

func TestProjectRulesCoverage(t *testing.T) {
	registry := loadProjectConfig(t)
	expected := []string{
		"160", "180", "297", "695", "205", "369", "489", "731", "125", "098", "838",
		"112", "784", "014", "079", "999", "932", "235",
	}
	for _, code := range expected {
		if registry.Get(code) == nil {
			t.Errorf("缺少航司规则：%s", code)
		}
	}
}

func TestCEAIRAndCSAIRRules(t *testing.T) {
	registry := loadProjectConfig(t)

	ceair := registry.Get("112")
	if ceair == nil {
		t.Fatal("缺少 112 东航规则")
	}
	if ceair.Adapter != "ceair" {
		t.Fatalf("112 adapter = %q", ceair.Adapter)
	}
	if pageURL, _ := ceair.Request["page_url"].(string); pageURL == "" {
		t.Fatal("112 缺少 page_url")
	}

	csair := registry.Get("784")
	if csair == nil {
		t.Fatal("缺少 784 南航规则")
	}
	if csair.Adapter != "csair" {
		t.Fatalf("784 adapter = %q", csair.Adapter)
	}
	// 南航滑块扫射单票可能到 90 秒，规则里必须给出更大的整体预算
	budget, _ := csair.Request["budget"].(float64)
	if budget < 90 {
		t.Fatalf("784 budget = %v，应 >= 90 秒", csair.Request["budget"])
	}
}

func TestICargoCodesPresent(t *testing.T) {
	registry := loadProjectConfig(t)
	for _, code := range []string{"297", "205", "098"} {
		rule := registry.Get(code)
		if rule == nil {
			t.Fatalf("缺少规则：%s", code)
		}
		if code == "297" {
			if rule.Adapter != "chinaairlines" && rule.Adapter != "icargo" {
				t.Errorf("297 的 adapter = %q", rule.Adapter)
			}
			continue
		}
		if rule.Adapter != "icargo" {
			t.Errorf("%s 未使用 icargo 适配器（%s）", code, rule.Adapter)
		}
	}
}

func TestChinaAirlinesDefaults(t *testing.T) {
	rule := loadProjectConfig(t).Get("297")
	if rule == nil {
		t.Fatal("缺少 297")
	}
	gateway, _ := rule.Request["gateway"].(string)
	if gateway == "" || !containsText(gateway, "china-airlines.com") {
		t.Fatalf("297 gateway = %q", gateway)
	}
	if _, exists := rule.Request["auth"]; exists {
		t.Fatal("297 只需要匿名 Cookie，不应配置 auth")
	}
}

func TestANABearer(t *testing.T) {
	rule := loadProjectConfig(t).Get("205")
	if rule == nil {
		t.Fatal("缺少 205")
	}
	gateway, _ := rule.Request["gateway"].(string)
	if !containsText(gateway, "intcgo.ana.co.jp") {
		t.Fatalf("205 gateway = %q", gateway)
	}
	if rule.Request["auth"] != "bearer" {
		t.Fatalf("205 auth = %v", rule.Request["auth"])
	}
	if rule.Request["label"] != "全日空" {
		t.Fatalf("205 label = %v", rule.Request["label"])
	}
}

func TestAirIndiaCookieOnly(t *testing.T) {
	rule := loadProjectConfig(t).Get("098")
	if rule == nil {
		t.Fatal("缺少 098")
	}
	if rule.Request["gateway"] != "https://aicargoportal.airindia.com/portalgateway/graphql" {
		t.Fatalf("098 gateway = %v", rule.Request["gateway"])
	}
	if rule.Request["portal"] != "https://aicargoportal.airindia.com/icargoneoportal/app/" {
		t.Fatalf("098 portal = %v", rule.Request["portal"])
	}
	if rule.Request["auth"] == "bearer" {
		t.Fatal("098 实测仅 Cookie 即可查询")
	}
	if rule.Request["label"] != "印度航空" {
		t.Fatalf("098 label = %v", rule.Request["label"])
	}
}

func TestDemoConfigLoads(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "config", "airlines.demo.json"))
	if err != nil {
		t.Fatalf("解析演示配置路径失败：%v", err)
	}
	registry, err := Load(path)
	if err != nil {
		t.Fatalf("加载演示配置失败：%v", err)
	}
	if len(registry.Rules) != 2 {
		t.Fatalf("演示规则数 = %d", len(registry.Rules))
	}
	if registry.Match("888-12345678") == nil {
		t.Fatal("888 应匹配到演示规则")
	}
}

func containsText(text, fragment string) bool {
	if len(fragment) == 0 {
		return true
	}
	for index := 0; index+len(fragment) <= len(text); index++ {
		if text[index:index+len(fragment)] == fragment {
			return true
		}
	}
	return false
}

// 通过 track-trace.com/aircargo 兜底查到的冷门航司（2026-11 新增）。
func TestTrackTraceDiscoveredRules(t *testing.T) {
	registry := loadProjectConfig(t)
	cases := map[string]string{
		"079": "pal",
		"999": "airchina",
		"932": "virgin",
		"235": "turkish",
	}
	for code, adapter := range cases {
		rule := registry.Get(code)
		if rule == nil {
			t.Errorf("缺少航司规则：%s", code)
			continue
		}
		if rule.Adapter != adapter {
			t.Errorf("%s adapter = %q，期望 %q", code, rule.Adapter, adapter)
		}
		if !rule.Enabled {
			t.Errorf("%s 规则未启用", code)
		}
	}
}

// 土耳其 235 依赖有头浏览器（PerimeterX 人机校验），规则里必须显式关掉 headless。
func TestTurkishRuleForcesHeadedBrowser(t *testing.T) {
	rule := loadProjectConfig(t).Get("235")
	if rule == nil {
		t.Fatal("缺少 235 土耳其航空规则")
	}
	if headless, ok := rule.Request["headless"].(bool); !ok || headless {
		t.Fatalf("235 规则必须写 headless=false（实际 %v）", rule.Request["headless"])
	}
}
