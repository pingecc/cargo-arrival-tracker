package capture

import (
	"testing"

	"arrivaltracker/internal/config"
	"arrivaltracker/internal/rules"
)

func TestNormalizeWindowsProxyServer(t *testing.T) {
	cases := []struct {
		raw    string
		expect string
	}{
		{"127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"127.0.0.1:7890;localhost;*.local", "http://127.0.0.1:7890"},
		{"http=127.0.0.1:8080;https=127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"http=127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"localhost", ""},
		{"", ""},
	}
	for _, item := range cases {
		if got := normalizeWindowsProxyServer(item.raw); got != item.expect {
			t.Errorf("normalizeWindowsProxyServer(%q) = %q，期望 %q", item.raw, got, item.expect)
		}
	}
}

func TestProxyForFallsBackToSystemProxy(t *testing.T) {
	// 环境变量与规则都没配代理时，应回退到系统代理（本机注册表）；
	// 系统代理开关关着时结果为空串，同样是「不 panic、可解释」的返回。
	rule := &rules.Rule{}
	got := proxyFor(rule, &config.Settings{ProxyURL: ""})
	if got != systemProxyURL() {
		t.Fatalf("proxyFor 兜底应等于 systemProxyURL()=%q，实际 %q", systemProxyURL(), got)
	}
	if proxyFor(rule, &config.Settings{ProxyURL: "http://192.168.5.8:7890"}) != "http://192.168.5.8:7890" {
		t.Fatal("配置了代理时应优先用配置值")
	}
}
