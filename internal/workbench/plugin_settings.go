package workbench

// 插件配置：浏览器插件里「可共享」的运行参数存在后端，跟着团队/部署走；
// 只有「连哪个后端、用什么令牌」必须留在浏览器本地（否则连不上就取不到配置）。
//
// 由插件查询的航司不在插件里单独配置，直接由后端 TRACKING_SKIP_PREFIXES 决定，
// 保证「后端不轮询」和「插件接管」永远是同一份名单。

import (
	"fmt"
	"strconv"
	"strings"
)

// PluginSettingKeys 允许读写的配置项（未知键一律忽略，避免脏数据）。
// 插件改成「按行按钮触发」后，不再有定时复查与并发配置。
var PluginSettingKeys = []string{
	"localScreenshot",     // 查询时是否截图回传
	"panelRefreshSeconds", // 面板自动刷新秒数 5–300
}

// PluginSettings 后端保存的插件配置（字符串键值，便于加新项不迁移）。
type PluginSettings struct {
	Settings     map[string]string `json:"settings"`
	SkipPrefixes []string          `json:"skip_prefixes"`
}

// PluginSettings 读取插件配置与「由插件接管的前缀」。
func (s *Service) PluginSettings() (PluginSettings, error) {
	values, err := s.store.PluginSettings()
	if err != nil {
		return PluginSettings{}, err
	}
	return PluginSettings{
		Settings:     values,
		SkipPrefixes: append([]string(nil), s.settings.TrackingSkipPrefixes...),
	}, nil
}

// SavePluginSettings 合并保存插件配置（只接受白名单键与合法取值）。
func (s *Service) SavePluginSettings(patch map[string]any) (PluginSettings, error) {
	updates := map[string]string{}
	for _, key := range PluginSettingKeys {
		raw, exists := patch[key]
		if !exists {
			continue
		}
		value, err := normalizePluginSetting(key, raw)
		if err != nil {
			return PluginSettings{}, err
		}
		updates[key] = value
	}
	if len(updates) == 0 {
		return PluginSettings{}, Invalid("没有可保存的插件配置")
	}
	if err := s.store.SavePluginSettings(updates, NowText()); err != nil {
		return PluginSettings{}, err
	}
	return s.PluginSettings()
}

func normalizePluginSetting(key string, raw any) (string, error) {
	switch key {
	case "panelRefreshSeconds":
		value, ok := toInt(raw)
		if !ok || value < 5 || value > 300 {
			return "", Invalid("panelRefreshSeconds 只能是 5–300")
		}
		return strconv.Itoa(value), nil
	case "localScreenshot":
		switch typed := raw.(type) {
		case bool:
			return strconv.FormatBool(typed), nil
		case string:
			text := strings.ToLower(strings.TrimSpace(typed))
			if text == "true" || text == "false" {
				return text, nil
			}
		}
		return "", Invalid("localScreenshot 只能是 true/false")
	default:
		return "", Invalid("未知配置项：%s", key)
	}
}

func toInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		return parsed, err == nil
	}
	return 0, false
}

// PluginSettings 读取全部插件配置。
func (s *Store) PluginSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM workbench_plugin_settings`)
	if err != nil {
		return nil, fmt.Errorf("读取插件配置失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	values := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// SavePluginSettings 批量 upsert 插件配置。
func (s *Store) SavePluginSettings(values map[string]string, now string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for key, value := range values {
		if _, err := tx.Exec(`INSERT INTO workbench_plugin_settings(key, value, updated_at)
            VALUES(?,?,?)
            ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key, value, now); err != nil {
			return fmt.Errorf("保存插件配置失败（%s）：%w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交插件配置失败：%w", err)
	}
	return nil
}