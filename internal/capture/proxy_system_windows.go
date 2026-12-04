//go:build windows

package capture

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// systemProxyURL 读 Windows 当前用户的系统代理（Internet 选项里的代理）。
//
// 开发机上数据抓取走 http.ProxyFromEnvironment：Windows 上 Go 在没有
// PROXY_URL/HTTPS_PROXY 环境变量时会回退读这份注册表配置（Clash 的
// 「系统代理」开关写的就是它）。截图浏览器此前只认环境变量，结果
// 「数据取到了、页面打不开」（如维珍 932：SPA 壳能载入但接口不通，
// 永远渲染不出结果，截图必然超时）。这里把同一份配置读出来给 Chrome，
// 保证截图与数据抓取走同一个出口。
//
// 返回空串表示没有可用的系统代理（开关关着或没配服务器）。
func systemProxyURL() string {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return ""
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil {
		return ""
	}
	return normalizeWindowsProxyServer(server)
}

// normalizeWindowsProxyServer 把注册表里的 ProxyServer 值转成
// Chrome --proxy-server 能吃的 URL。
//
// 该值有三种写法：
//   - "127.0.0.1:7890"（HTTP/HTTPS 同一代理）
//   - "127.0.0.1:7890;localhost;*.local"（分号后跟排除项）
//   - "http=127.0.0.1:8080;https=127.0.0.1:7890"（按协议区分，优先取 https）
func normalizeWindowsProxyServer(raw string) string {
	server := ""
	fallback := ""
	overrides := strings.Split(raw, ";")
	for _, item := range overrides {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		lowered := strings.ToLower(item)
		if strings.Contains(lowered, "=") {
			if name, value, found := strings.Cut(lowered, "="); found {
				switch name {
				case "https":
					server = value
				case "http", "socks":
					if fallback == "" {
						fallback = value
					}
				}
			}
			continue
		}
		// 无等号的是「代理地址」或「排除项」：含冒号的当代理地址
		if strings.Contains(item, ":") {
			server = item
		}
	}
	if server == "" {
		server = fallback
	}
	if server == "" {
		return ""
	}
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}
	return server
}
