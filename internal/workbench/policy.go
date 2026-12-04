package workbench

// 轮询/通知的运行时策略：全部可在设置页修改，保存后立即生效，落库到 SQLite。
//
// 环境变量只是「首次启动的默认值」：库里一旦有了记录，就以页面设置为准；
// 页面上的「恢复默认」会把 env 里的默认值重新写回去。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"

	"arrivaltracker/internal/config"
)

// RuntimePolicy 轮询与通知的运行参数。
type RuntimePolicy struct {
	// Enabled 是否启用定时轮询（关闭后仍可手动刷新/插件回传）。
	Enabled bool `json:"enabled"`
	// ScanSeconds 调度器扫描到期提单的节拍（秒）。
	ScanSeconds int `json:"scan_seconds"`
	// IntervalMinutes 默认轮询间隔（分钟），新增提单未指定时使用。
	IntervalMinutes int `json:"interval_minutes"`
	// BatchLimit 每轮最多领取的到期提单数。
	BatchLimit int `json:"batch_limit"`
	// BackoffFactor 失败退避倍数（1 表示不退避）。
	BackoffFactor float64 `json:"backoff_factor"`
	// BackoffMaxMinutes 退避封顶（分钟）。
	BackoffMaxMinutes int `json:"backoff_max_minutes"`
	// BackoffMaxFailures 参与退避放大的最大失败次数。
	BackoffMaxFailures int `json:"backoff_max_failures"`
	// NotifyMaxAttempts 通知最多发送次数（含首次）。
	NotifyMaxAttempts int `json:"notify_max_attempts"`
	// NotifyRetryMinutes 通知重试基础间隔（分钟），第 N 次重试等 N×该值。
	NotifyRetryMinutes int `json:"notify_retry_minutes"`
	// NotifyIntervalSeconds 通知派发节拍（秒）。
	NotifyIntervalSeconds int `json:"notify_interval_seconds"`
	// NotifyBatchLimit 每轮最多派发的通知条数。
	NotifyBatchLimit int `json:"notify_batch_limit"`
}

// PolicyRanges 各项的合法区间，接口与设置页共用。
type PolicyRanges struct {
	ScanSeconds           [2]int     `json:"scan_seconds"`
	IntervalMinutes       [2]int     `json:"interval_minutes"`
	BatchLimit            [2]int     `json:"batch_limit"`
	BackoffFactor         [2]float64 `json:"backoff_factor"`
	BackoffMaxMinutes     [2]int     `json:"backoff_max_minutes"`
	BackoffMaxFailures    [2]int     `json:"backoff_max_failures"`
	NotifyMaxAttempts     [2]int     `json:"notify_max_attempts"`
	NotifyRetryMinutes    [2]int     `json:"notify_retry_minutes"`
	NotifyIntervalSeconds [2]int     `json:"notify_interval_seconds"`
	NotifyBatchLimit      [2]int     `json:"notify_batch_limit"`
}

// PolicyRangesValue 返回各项的默认合法区间。
func PolicyRangesValue() PolicyRanges {
	return PolicyRanges{
		ScanSeconds:           [2]int{5, 600},
		IntervalMinutes:       [2]int{5, 1440},
		BatchLimit:            [2]int{1, 500},
		BackoffFactor:         [2]float64{1, 10},
		BackoffMaxMinutes:     [2]int{5, 1440},
		BackoffMaxFailures:    [2]int{0, 10},
		NotifyMaxAttempts:     [2]int{1, 10},
		NotifyRetryMinutes:    [2]int{1, 120},
		NotifyIntervalSeconds: [2]int{1, 300},
		NotifyBatchLimit:      [2]int{1, 200},
	}
}

// DefaultPolicy 用环境变量里的值构造一份默认策略。
func DefaultPolicy(settings *config.Settings) RuntimePolicy {
	if settings == nil {
		settings = config.Get()
	}
	policy := RuntimePolicy{
		Enabled:               settings.TrackingEnabled,
		ScanSeconds:           settings.TrackingScanSeconds,
		IntervalMinutes:       settings.TrackingInterval,
		BatchLimit:            settings.TrackingBatchLimit,
		BackoffFactor:         settings.TrackingBackoffFactor,
		BackoffMaxMinutes:     settings.TrackingBackoffMaxMinutes,
		BackoffMaxFailures:    settings.TrackingBackoffMaxFailures,
		NotifyMaxAttempts:     settings.TrackingNotifyMaxAttempts,
		NotifyRetryMinutes:    settings.TrackingNotifyRetryMinutes,
		NotifyIntervalSeconds: settings.TrackingNotifyIntervalSeconds,
		NotifyBatchLimit:      settings.TrackingNotifyBatchLimit,
	}
	return policy.Sanitized()
}

// 各参数的出厂默认值（与环境变量在 config 里的默认值保持一致）。
const (
	DefaultScanSeconds           = 30
	DefaultIntervalMinutes       = 30
	DefaultBatchLimit            = 20
	DefaultBackoffFactor         = 2
	DefaultBackoffMaxMinutes     = 360
	DefaultBackoffMaxFailures    = 4
	DefaultNotifyMaxAttempts     = 3
	DefaultNotifyRetryMinutes    = 1
	DefaultNotifyIntervalSeconds = 3
	DefaultNotifyBatchLimit      = 10
)

// Sanitized 把越界值夹回合法区间（用于环境变量与历史数据，不报错）。
//
// 数值型参数为 0 表示「没配过」，回落到出厂默认值；只有「退避放大次数」
// 允许显式写 0（表示不放大，等价于不退避）。
func (p RuntimePolicy) Sanitized() RuntimePolicy {
	policy := p
	ranges := PolicyRangesValue()
	policy.ScanSeconds = clampIntDefault(policy.ScanSeconds, ranges.ScanSeconds, DefaultScanSeconds)
	policy.IntervalMinutes = clampIntDefault(policy.IntervalMinutes, ranges.IntervalMinutes, DefaultIntervalMinutes)
	policy.BatchLimit = clampIntDefault(policy.BatchLimit, ranges.BatchLimit, DefaultBatchLimit)
	policy.BackoffFactor = clampFloatDefault(policy.BackoffFactor, ranges.BackoffFactor, DefaultBackoffFactor)
	policy.BackoffFactor = math.Round(policy.BackoffFactor*100) / 100
	policy.BackoffMaxMinutes = clampIntDefault(policy.BackoffMaxMinutes, ranges.BackoffMaxMinutes, DefaultBackoffMaxMinutes)
	policy.BackoffMaxFailures = clampInt(policy.BackoffMaxFailures, ranges.BackoffMaxFailures)
	policy.NotifyMaxAttempts = clampIntDefault(policy.NotifyMaxAttempts, ranges.NotifyMaxAttempts, DefaultNotifyMaxAttempts)
	policy.NotifyRetryMinutes = clampIntDefault(policy.NotifyRetryMinutes, ranges.NotifyRetryMinutes, DefaultNotifyRetryMinutes)
	policy.NotifyIntervalSeconds = clampIntDefault(policy.NotifyIntervalSeconds, ranges.NotifyIntervalSeconds, DefaultNotifyIntervalSeconds)
	policy.NotifyBatchLimit = clampIntDefault(policy.NotifyBatchLimit, ranges.NotifyBatchLimit, DefaultNotifyBatchLimit)
	return policy
}

// Validate 严格校验（设置页保存时用，越界直接报错而不是静默夹值）。
func (p RuntimePolicy) Validate() error {
	ranges := PolicyRangesValue()
	if err := checkInt("扫描节拍（秒）", p.ScanSeconds, ranges.ScanSeconds); err != nil {
		return err
	}
	if err := checkInt("默认轮询间隔（分钟）", p.IntervalMinutes, ranges.IntervalMinutes); err != nil {
		return err
	}
	if err := checkInt("每轮最多领取", p.BatchLimit, ranges.BatchLimit); err != nil {
		return err
	}
	if p.BackoffFactor < ranges.BackoffFactor[0] || p.BackoffFactor > ranges.BackoffFactor[1] {
		return Invalid("失败退避倍数只能是 %v–%v", ranges.BackoffFactor[0], ranges.BackoffFactor[1])
	}
	if err := checkInt("退避封顶（分钟）", p.BackoffMaxMinutes, ranges.BackoffMaxMinutes); err != nil {
		return err
	}
	if err := checkInt("退避放大次数", p.BackoffMaxFailures, ranges.BackoffMaxFailures); err != nil {
		return err
	}
	if err := checkInt("通知最多发送次数", p.NotifyMaxAttempts, ranges.NotifyMaxAttempts); err != nil {
		return err
	}
	if err := checkInt("通知重试间隔（分钟）", p.NotifyRetryMinutes, ranges.NotifyRetryMinutes); err != nil {
		return err
	}
	if err := checkInt("通知派发节拍（秒）", p.NotifyIntervalSeconds, ranges.NotifyIntervalSeconds); err != nil {
		return err
	}
	if err := checkInt("每轮派发条数", p.NotifyBatchLimit, ranges.NotifyBatchLimit); err != nil {
		return err
	}
	return nil
}

func checkInt(label string, value int, bound [2]int) error {
	if value < bound[0] || value > bound[1] {
		return Invalid("%s只能是 %d–%d", label, bound[0], bound[1])
	}
	return nil
}

func clampInt(value int, bound [2]int) int {
	if value < bound[0] {
		return bound[0]
	}
	if value > bound[1] {
		return bound[1]
	}
	return value
}

// clampIntDefault 先处理「0 = 未配置」，再夹回区间。
func clampIntDefault(value int, bound [2]int, fallback int) int {
	if value == 0 {
		value = fallback
	}
	return clampInt(value, bound)
}

func clampFloatDefault(value float64, bound [2]float64, fallback float64) float64 {
	if value == 0 {
		value = fallback
	}
	if value < bound[0] {
		return bound[0]
	}
	if value > bound[1] {
		return bound[1]
	}
	return value
}

// CurrentPolicy 读取当前生效的策略（内存缓存，改设置后立即更新）。
func (s *Store) CurrentPolicy() RuntimePolicy {
	s.policyMu.RLock()
	defer s.policyMu.RUnlock()
	return s.policy
}

// PolicyUpdatedAt 返回策略最后一次保存时间。
func (s *Store) PolicyUpdatedAt() string {
	s.policyMu.RLock()
	defer s.policyMu.RUnlock()
	return s.policyUpdatedAt
}

// EnsurePolicy 库里没有策略时用默认值播种，然后加载生效值。
func (s *Store) EnsurePolicy(defaults RuntimePolicy, now string) (RuntimePolicy, error) {
	defaults = defaults.Sanitized()
	encoded, err := json.Marshal(defaults)
	if err != nil {
		return defaults, fmt.Errorf("编码默认轮询设置失败：%w", err)
	}
	if _, err := s.db.Exec(`INSERT INTO workbench_tracking_settings(id, payload, updated_at)
        VALUES(1, ?, ?) ON CONFLICT(id) DO NOTHING`, string(encoded), now); err != nil {
		return defaults, fmt.Errorf("写入默认轮询设置失败：%w", err)
	}
	return s.loadPolicy(defaults)
}

// SavePolicy 保存策略并立即生效（返回夹取后的值）。
func (s *Store) SavePolicy(policy RuntimePolicy, now string) (RuntimePolicy, error) {
	policy = policy.Sanitized()
	encoded, err := json.Marshal(policy)
	if err != nil {
		return policy, fmt.Errorf("编码轮询设置失败：%w", err)
	}
	if _, err := s.db.Exec(`INSERT INTO workbench_tracking_settings(id, payload, updated_at)
        VALUES(1, ?, ?)
        ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		string(encoded), now); err != nil {
		return policy, fmt.Errorf("保存轮询设置失败：%w", err)
	}
	s.policyMu.Lock()
	s.policy = policy
	s.policyUpdatedAt = now
	s.policyMu.Unlock()
	return policy, nil
}

// loadPolicy 读库里的策略；缺字段时由 defaults 补齐，损坏时回退默认值并记日志。
func (s *Store) loadPolicy(defaults RuntimePolicy) (RuntimePolicy, error) {
	var (
		payload   string
		updatedAt string
	)
	err := s.db.QueryRow(`SELECT payload, updated_at FROM workbench_tracking_settings WHERE id = 1`).
		Scan(&payload, &updatedAt)
	if err == sql.ErrNoRows {
		s.setPolicyCache(defaults, "")
		return defaults, nil
	}
	if err != nil {
		return defaults, fmt.Errorf("读取轮询设置失败：%w", err)
	}
	policy := defaults
	if err := json.Unmarshal([]byte(payload), &policy); err != nil {
		log.Printf("[跟踪] 轮询设置解析失败，回退默认值：%v", err)
		policy = defaults
	}
	policy = policy.Sanitized()
	s.setPolicyCache(policy, updatedAt)
	return policy, nil
}

func (s *Store) setPolicyCache(policy RuntimePolicy, updatedAt string) {
	s.policyMu.Lock()
	s.policy = policy
	s.policyUpdatedAt = updatedAt
	s.policyMu.Unlock()
}

/* ------------------------------------------------------------------ 服务层 */

// PolicyView 设置页需要的策略视图：当前值 + 环境变量默认值 + 合法区间。
type PolicyView struct {
	Policy    RuntimePolicy `json:"policy"`
	Defaults  RuntimePolicy `json:"defaults"`
	Ranges    PolicyRanges  `json:"ranges"`
	UpdatedAt string        `json:"updated_at"`
}

// Policy 当前生效的轮询/通知策略（运行中随时可读）。
func (s *Service) Policy() RuntimePolicy {
	if s == nil || s.store == nil {
		return DefaultPolicy(nil)
	}
	return s.store.CurrentPolicy()
}

// DefaultPolicy 环境变量给出的默认策略（「恢复默认」写回的值）。
func (s *Service) DefaultPolicy() RuntimePolicy {
	if s == nil {
		return DefaultPolicy(nil)
	}
	return DefaultPolicy(s.settings)
}

// PolicyView 读取当前策略与元信息。
func (s *Service) PolicyView() PolicyView {
	return PolicyView{
		Policy:    s.Policy(),
		Defaults:  s.DefaultPolicy(),
		Ranges:    PolicyRangesValue(),
		UpdatedAt: s.store.PolicyUpdatedAt(),
	}
}

// SavePolicy 保存轮询/通知策略；校验通过后立即生效，不需要重启。
func (s *Service) SavePolicy(policy RuntimePolicy) (PolicyView, error) {
	if err := policy.Validate(); err != nil {
		return PolicyView{}, err
	}
	previous := s.Policy()
	saved, err := s.store.SavePolicy(policy, NowText())
	if err != nil {
		return PolicyView{}, err
	}
	s.applyIntervalChange(previous, saved)
	s.signalPolicyChanged()
	log.Printf("[跟踪] 轮询设置已更新：%s（立即生效）", describePolicy(saved))
	return s.PolicyView(), nil
}

// ResetPolicy 恢复为环境变量里的默认值。
func (s *Service) ResetPolicy() (PolicyView, error) {
	previous := s.Policy()
	defaults := s.DefaultPolicy()
	saved, err := s.store.SavePolicy(defaults, NowText())
	if err != nil {
		return PolicyView{}, err
	}
	s.applyIntervalChange(previous, saved)
	s.signalPolicyChanged()
	log.Printf("[跟踪] 轮询设置已恢复默认：%s", describePolicy(saved))
	return s.PolicyView(), nil
}

// applyIntervalChange 默认间隔变了就把「还在用旧默认值」的提单一起重排。
//
// 否则改完设置只对新建的票生效，老票还按上次的间隔跑，看起来就像设置没生效。
func (s *Service) applyIntervalChange(previous, saved RuntimePolicy) {
	if previous.IntervalMinutes == saved.IntervalMinutes {
		return
	}
	changed, err := s.store.ApplyDefaultInterval(previous.IntervalMinutes, saved.IntervalMinutes, NowText())
	if err != nil {
		log.Printf("[跟踪] 同步已有提单的轮询间隔失败：%v", err)
		return
	}
	if changed > 0 {
		log.Printf("[跟踪] 默认轮询间隔 %d→%d 分钟，已重排 %d 票的下一次查询时间",
			previous.IntervalMinutes, saved.IntervalMinutes, changed)
	}
}

// ApplyIntervalToAll 按当前默认间隔重排全部启用中的提单（页面上的「重排全部提单」）。
//
// 改默认间隔时只重排「还在用旧默认值」的票；这个动作会把所有票都改成当前值，供历史数据收口。
func (s *Service) ApplyIntervalToAll() (int, error) {
	policy := s.Policy()
	changed, err := s.store.SetIntervalForAll(policy.IntervalMinutes, NowText())
	if err != nil {
		return 0, err
	}
	s.signalPolicyChanged()
	log.Printf("[跟踪] 已按默认间隔 %d 分钟重排 %d 票", policy.IntervalMinutes, changed)
	return changed, nil
}

// signalPolicyChanged 唤醒调度循环，让新节拍/开关立即生效（重复触发会合并）。
func (s *Service) signalPolicyChanged() {
	if s == nil || s.policyChanged == nil {
		return
	}
	select {
	case s.policyChanged <- struct{}{}:
	default:
	}
}

func describePolicy(policy RuntimePolicy) string {
	state := "关闭"
	if policy.Enabled {
		state = "开启"
	}
	return fmt.Sprintf("轮询=%s 节拍=%ds 间隔=%dmin 每轮=%d 退避=%vx/%dmin/上限%d次 通知=%d次/%dmin/每轮%d条/节拍%ds",
		state, policy.ScanSeconds, policy.IntervalMinutes, policy.BatchLimit,
		policy.BackoffFactor, policy.BackoffMaxMinutes, policy.BackoffMaxFailures,
		policy.NotifyMaxAttempts, policy.NotifyRetryMinutes, policy.NotifyBatchLimit, policy.NotifyIntervalSeconds)
}
