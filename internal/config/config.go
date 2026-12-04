// Package config 读取运行配置（可用环境变量覆盖），对应 Python 版 app/settings.py。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Settings 运行配置。
type Settings struct {
	Host              string
	Port              int
	AirlinesFile      string
	DBPath            string
	MaxConcurrency    int
	FetchTimeout      float64
	PlaywrightTimeout float64
	HistoryLimit      int
	BrowserHeadless   bool
	BrowserPath       string
	ProxyURL          string
	CathayProfileDir  string
	BaseDir           string
	// CorsOrigins 允许跨域访问接口的来源；["*"] 表示任意来源，空列表表示关闭 CORS。
	CorsOrigins []string

	// WorkbenchToken 工作台接口的共享令牌；为空表示不鉴权（内网模式）。
	WorkbenchToken string
	// TrackingEnabled 是否启动跟踪提单的定时轮询。
	TrackingEnabled bool
	// TrackingInterval 默认轮询间隔（分钟）。
	TrackingInterval int
	// TrackingConcurrency 同时查询的提单数。
	TrackingConcurrency int
	// TrackingBatchLimit 每轮最多领取的到期提单数。
	TrackingBatchLimit int
	// TrackingAutoStop 分批提单拿到完整结果并成功通知后，自动停止后续跟踪。
	TrackingAutoStop bool
	// TrackingScanSeconds 调度器扫描「到期提单」的节拍（秒）。
	TrackingScanSeconds int
	// TrackingBackoffFactor 失败退避倍数；0 或 1 表示不退避。
	TrackingBackoffFactor float64
	// TrackingBackoffMaxMinutes 退避封顶（分钟）。
	TrackingBackoffMaxMinutes int
	// TrackingBackoffMaxFailures 参与退避放大的最大失败次数（再往上按此封顶）。
	TrackingBackoffMaxFailures int
	// TrackingNotifyMaxAttempts 通知最多发送次数（含首次）。
	TrackingNotifyMaxAttempts int
	// TrackingNotifyRetryMinutes 通知重试的基础间隔（分钟），第 N 次重试等 N×该值。
	TrackingNotifyRetryMinutes int
	// TrackingNotifyIntervalSeconds 通知派发节拍（秒）。
	TrackingNotifyIntervalSeconds int
	// TrackingNotifyBatchLimit 每轮最多派发的通知条数。
	TrackingNotifyBatchLimit int
	// TrackingSkipPrefixes 交给浏览器插件查询的运单前缀（后端不轮询）。
	TrackingSkipPrefixes []string
	// AWBHubFallback 航司自己的适配器查不到时，是否再用 AWBHub 聚合站兜底。
	AWBHubFallback bool

	// CaptureEnabled 是否启用航司页面截图。
	CaptureEnabled bool
	// CaptureHeadless 截图浏览器默认是否无头。
	CaptureHeadless bool
	// CaptureTimeout 单次截图超时（秒）。
	CaptureTimeout float64
	// CaptureDir 截图文件目录。
	CaptureDir string
	// CaptureMaxHeight 截图默认只保留顶部多少像素（0=不裁剪）。
	// 航司结果页的详细信息都在上半屏，下方是冗长的轨迹，截进来只会让图片又长又糊。
	CaptureMaxHeight int
	// CaptureEvidenceFallback 实时页面截图失败时，是否用已取回的数据渲染一张快照。
	// 默认关闭：宁可没有图（通知里给来源链接），也不要一张看着像截图、其实自己画的图。
	CaptureEvidenceFallback bool
	// CapturePortalFallback 主站和 AWBHub 都截不到时，是否经 trackandtrace 门户跳到航司页面再截。
	CapturePortalFallback bool
	// CaptureQueueWaitSeconds 截图排队等待上限（秒）：截图串行执行，前面的票没截完就排队。
	CaptureQueueWaitSeconds int
	// WeComAllowedHosts 允许的企微 webhook 主机（防 SSRF）。
	WeComAllowedHosts []string
}

var current *Settings

// Get 返回进程级配置（首次调用时从环境变量加载）。
func Get() *Settings {
	if current == nil {
		loaded := Load()
		current = &loaded
	}
	return current
}

// Set 覆盖当前配置（测试用）。
func Set(settings *Settings) {
	current = settings
}

// Load 从环境变量构造配置。
func Load() Settings {
	base := BaseDir()
	settings := Settings{
		Host:              envString("APP_HOST", "0.0.0.0"),
		Port:              envInt("APP_PORT", 8771),
		AirlinesFile:      envPath(base, "AIRLINES_FILE", filepath.Join("config", "airlines.json")),
		DBPath:            envPath(base, "DB_PATH", filepath.Join("data", "history.db")),
		MaxConcurrency:    envInt("MAX_CONCURRENCY", 4),
		FetchTimeout:      envFloat("FETCH_TIMEOUT", 25.0),
		PlaywrightTimeout: envFloat("PLAYWRIGHT_TIMEOUT", 30.0),
		HistoryLimit:      envInt("HISTORY_LIMIT", 200),
		BrowserHeadless:   envBool("BROWSER_HEADLESS", false),
		BrowserPath:       envString("BROWSER_PATH", ""),
		ProxyURL:          proxyURL(),
		BaseDir:           base,
		CorsOrigins:       splitList(envString("CORS_ORIGINS", "*")),

		WorkbenchToken:                envString("WORKBENCH_TOKEN", ""),
		TrackingEnabled:               envBool("TRACKING_ENABLED", true),
		TrackingInterval:              envInt("TRACKING_INTERVAL", 30),
		TrackingConcurrency:           envInt("TRACKING_CONCURRENCY", 2),
		TrackingBatchLimit:            envInt("TRACKING_BATCH_LIMIT", 20),
		TrackingAutoStop:              envBool("TRACKING_AUTO_STOP", true),
		TrackingScanSeconds:           envInt("TRACKING_SCAN_SECONDS", 30),
		TrackingBackoffFactor:         envFloat("TRACKING_BACKOFF_FACTOR", 2),
		TrackingBackoffMaxMinutes:     envInt("TRACKING_BACKOFF_MAX_MINUTES", 360),
		TrackingBackoffMaxFailures:    envInt("TRACKING_BACKOFF_MAX_FAILURES", 4),
		TrackingNotifyMaxAttempts:     envInt("TRACKING_NOTIFY_MAX_ATTEMPTS", 3),
		TrackingNotifyRetryMinutes:    envInt("TRACKING_NOTIFY_RETRY_MINUTES", 1),
		TrackingNotifyIntervalSeconds: envInt("TRACKING_NOTIFY_INTERVAL_SECONDS", 3),
		TrackingNotifyBatchLimit:      envInt("TRACKING_NOTIFY_BATCH_LIMIT", 10),
		TrackingSkipPrefixes:          normalizePrefixes(envString("TRACKING_SKIP_PREFIXES", "")),
		AWBHubFallback:                envBool("AWBHUB_FALLBACK", true),

		CaptureEnabled:          envBool("CAPTURE_ENABLED", true),
		CaptureHeadless:         envBool("CAPTURE_HEADLESS", true),
		CaptureTimeout:          envFloat("CAPTURE_TIMEOUT", 45),
		CaptureDir:              envPath(base, "CAPTURE_DIR", filepath.Join("data", "screenshots")),
		CaptureMaxHeight:        envInt("CAPTURE_MAX_HEIGHT", 1200),
		CaptureEvidenceFallback: envBool("CAPTURE_EVIDENCE_FALLBACK", false),
		CapturePortalFallback:   envBool("CAPTURE_PORTAL_FALLBACK", true),
		CaptureQueueWaitSeconds: envInt("CAPTURE_QUEUE_WAIT_SECONDS", 90),
		WeComAllowedHosts:       splitList(envString("WECOM_ALLOWED_HOSTS", "qyapi.weixin.qq.com")),
	}
	if settings.MaxConcurrency < 1 {
		settings.MaxConcurrency = 1
	}
	if settings.TrackingInterval < 1 {
		settings.TrackingInterval = 30
	}
	if settings.TrackingConcurrency < 1 {
		settings.TrackingConcurrency = 2
	}
	if settings.TrackingConcurrency > 8 {
		settings.TrackingConcurrency = 8
	}
	if settings.TrackingBatchLimit < 1 {
		settings.TrackingBatchLimit = 20
	}
	if settings.TrackingBatchLimit > 200 {
		settings.TrackingBatchLimit = 200
	}
	if settings.CaptureTimeout <= 0 {
		settings.CaptureTimeout = 45
	}
	if len(settings.WeComAllowedHosts) == 0 {
		settings.WeComAllowedHosts = []string{"qyapi.weixin.qq.com"}
	}
	settings.CathayProfileDir = envPath(
		base, "CATHAY_PROFILE_DIR", filepath.Join("data", "browser", "cathay"),
	)
	return settings
}

// BaseDir 解析项目根目录：
//  1. 显式 BASE_DIR；
//  2. 当前工作目录（存在 config/airlines.json，方便 go run / 源码方式）；
//  3. 可执行文件所在目录（发布单文件时）。
func BaseDir() string {
	if raw := strings.TrimSpace(os.Getenv("BASE_DIR")); raw != "" {
		return absPath(raw)
	}
	if wd, err := os.Getwd(); err == nil {
		if _, statErr := os.Stat(filepath.Join(wd, "config", "airlines.json")); statErr == nil {
			return wd
		}
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	wd, _ := os.Getwd()
	return wd
}

func absPath(raw string) string {
	expanded := raw
	if strings.HasPrefix(expanded, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, strings.TrimPrefix(expanded, "~"))
		}
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded)
	}
	absolute, err := filepath.Abs(expanded)
	if err != nil {
		return expanded
	}
	return absolute
}

func envPath(base, name, defaultRelative string) string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return filepath.Join(base, defaultRelative)
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Join(base, raw)
}

// proxyURL 代理地址：优先 PROXY_URL，兼容标准 HTTPS_PROXY / HTTP_PROXY。
// 空串表示直连。
func proxyURL() string {
	if raw := strings.TrimSpace(os.Getenv("PROXY_URL")); raw != "" {
		return raw
	}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
			return raw
		}
	}
	return ""
}

func envString(name, defaultValue string) string {
	if raw, ok := os.LookupEnv(name); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	return defaultValue
}

// splitList 把「逗号/分号/空白」分隔的配置拆成列表（用于 CORS_ORIGINS）。
func splitList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(char rune) bool {
		return char == ',' || char == ';' || char == ' ' || char == '\t' || char == '\n'
	})
	result := make([]string, 0, len(fields))
	for _, field := range fields {
		if text := strings.TrimSpace(field); text != "" {
			result = append(result, text)
		}
	}
	return result
}

// normalizePrefixes 把「160,112;784」这类配置规范成 3 位大写前缀列表。
func normalizePrefixes(raw string) []string {
	values := splitList(raw)
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		text := strings.ToUpper(strings.TrimSpace(value))
		if len(text) != 3 || seen[text] {
			continue
		}
		seen[text] = true
		result = append(result, text)
	}
	return result
}

func envInt(name string, defaultValue int) int {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return defaultValue
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return defaultValue
	}
	return parsed
}

func envFloat(name string, defaultValue float64) float64 {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return defaultValue
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return defaultValue
	}
	return parsed
}

func envBool(name string, defaultValue bool) bool {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return defaultValue
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return defaultValue
}

// Addr 返回监听地址。
func (s *Settings) Addr() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}
