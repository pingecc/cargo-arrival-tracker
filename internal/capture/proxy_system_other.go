//go:build !windows

package capture

// systemProxyURL 非 Windows 平台没有这份注册表配置；
// 代理一律走 PROXY_URL / HTTPS_PROXY 环境变量（见 config.proxyURL）。
func systemProxyURL() string {
	return ""
}
