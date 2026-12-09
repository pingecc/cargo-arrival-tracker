package workbench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"arrivaltracker/internal/anyval"
	"arrivaltracker/internal/awb"
	"arrivaltracker/internal/capture"
	"arrivaltracker/internal/config"
	"arrivaltracker/internal/model"
	"arrivaltracker/internal/rules"
)

// Queryer 工作台需要的查询能力（query.Queryer 满足）。
type Queryer interface {
	Query(ctx context.Context, raw string) []model.Result
	QueryManual(ctx context.Context, raw string, windowSeconds int) []model.Result
	Registry() *rules.Registry
}

// Capturer 工作台需要的截图能力（capture.Capturer 满足）。
type Capturer interface {
	Capture(ctx context.Context, request capture.Request) (*capture.Result, error)
	RenderEvidence(ctx context.Context, evidence *capture.Evidence) (*capture.Result, error)
	Available() (bool, error)
	Close()
}

// Service 工作台编排：存储、轮询、通知和截图。
type Service struct {
	settings *config.Settings
	store    *Store
	queryer  Queryer
	capturer Capturer
	notifier *Notifier

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	queue    chan string
	inflight sync.Map
	checking atomic.Int64
	closed   atomic.Bool

	// policyChanged 设置页改了轮询参数时唤醒调度循环，让新节拍/开关立即生效。
	policyChanged chan struct{}

	stateMu  sync.Mutex
	lastTick *string
}

// New 初始化工作台；此时尚未启动轮询。
func New(settings *config.Settings, queryer Queryer, capturer Capturer) (*Service, error) {
	if settings == nil {
		settings = config.Get()
	}
	if strings.TrimSpace(settings.DBPath) == "" {
		settings.DBPath = config.Get().DBPath
	}
	if settings.TrackingInterval < 1 {
		settings.TrackingInterval = 30
	}
	if settings.TrackingConcurrency < 1 {
		settings.TrackingConcurrency = 2
	}
	if settings.TrackingBatchLimit < 1 {
		settings.TrackingBatchLimit = 20
	}
	if settings.CaptureTimeout <= 0 {
		settings.CaptureTimeout = 45
	}
	store, err := Open(settings.DBPath)
	if err != nil {
		return nil, err
	}
	// 环境变量只提供「首次默认值」：库里已有策略时以页面设置为准。
	if _, err := store.EnsurePolicy(DefaultPolicy(settings), NowText()); err != nil {
		log.Printf("[跟踪] 初始化轮询设置失败，先用环境变量默认值：%v", err)
	}
	return &Service{
		settings:      settings,
		store:         store,
		queryer:       queryer,
		capturer:      capturer,
		notifier:      NewNotifier(settings),
		queue:         make(chan string, 256),
		policyChanged: make(chan struct{}, 1),
	}, nil
}

// Start 启动 worker、通知分发与（可选）轮询。
func (s *Service) Start() {
	if s == nil || s.ctx != nil {
		return
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	workers := s.settings.TrackingConcurrency
	if workers < 1 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}
	for index := 0; index < workers; index++ {
		s.wg.Add(1)
		go s.worker()
	}
	s.wg.Add(1)
	go s.dispatchLoop()
	s.cleanupOnce()
	// 启动先扫一遍：历史里已经「分批落地 + 通知成功」的提单不必再轮询
	s.autoStopCompleted(NowText())
	s.wg.Add(1)
	go s.pollLoop()
	if policy := s.Policy(); policy.Enabled {
		log.Printf("[跟踪] 定时轮询已启动，扫描节拍 %d 秒，间隔 %d 分钟，并发 %d（均可在设置页调整）",
			policy.ScanSeconds, policy.IntervalMinutes, workers)
	} else {
		log.Printf("[跟踪] 定时轮询暂未启用（设置页可随时开启），仍可手动刷新")
	}
}

// Close 停止全部后台任务。
func (s *Service) Close() {
	if s == nil || s.closed.Swap(true) {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	if s.capturer != nil {
		s.capturer.Close()
	}
	if s.store != nil {
		_ = s.store.Close()
	}
}

// Add 新增跟踪提单。
func (s *Service) Add(raws []string, note, source string, interval int) (AddResult, error) {
	result := AddResult{Added: []string{}, Existing: []string{}, Invalid: []InvalidAWB{}}
	if len(raws) > 1000 {
		return result, Invalid("单次最多新增 1000 条，请分批处理")
	}
	if interval <= 0 {
		interval = s.Policy().IntervalMinutes
	}
	if interval < 5 {
		interval = 5
	}
	if interval > 1440 {
		interval = 1440
	}
	seen := map[string]bool{}
	var notePointer *string
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		if len([]rune(trimmed)) > 500 {
			return result, Invalid("备注最多 500 字")
		}
		notePointer = &trimmed
	}
	if strings.TrimSpace(source) == "" {
		source = "manual"
	}
	now := NowText()
	for _, raw := range raws {
		canonical := awb.Canonicalize(raw)
		if !awb.IsValid(canonical) {
			result.Invalid = append(result.Invalid, InvalidAWB{Raw: raw, Reason: "不是有效提单号（应为 3 位航司代码 + 8 位数字）"})
			continue
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		added, err := s.store.InsertShipment(canonical, notePointer, source, interval, now)
		if err != nil {
			return result, err
		}
		if !added {
			result.Existing = append(result.Existing, canonical)
			continue
		}
		result.Added = append(result.Added, canonical)
		if !s.usesBrowserAgent(canonical) {
			if s.enqueue(canonical) {
				result.Queued++
			}
		}
	}
	if len(result.Added) > 0 {
		log.Printf("[跟踪] 新增 %d 条，立即排队 %d 条", len(result.Added), result.Queued)
	}
	return result, nil
}

// List 分页读取。
func (s *Service) List(filter ListFilter) (ListResult, error) {
	result, err := s.store.ListShipments(filter)
	if err != nil {
		return result, err
	}
	for index := range result.Items {
		_, checking := s.inflight.Load(result.Items[index].AWB)
		result.Items[index].Checking = checking
	}
	return result, nil
}

// Get 读取详情。
func (s *Service) Get(awbNumber string) (*Shipment, error) {
	shipment, err := s.store.GetShipment(awbNumber)
	if err != nil {
		return nil, err
	}
	if shipment == nil {
		return nil, ErrNotFound
	}
	_, shipment.Checking = s.inflight.Load(awbNumber)
	s.pruneMissingScreenshots(shipment)
	return shipment, nil
}

// pruneMissingScreenshots 截图文件在磁盘上已不存在时（目录被外部清理、
// 数据库来自备份等），把失效记录过滤掉并顺手从库里删除，避免详情页
// 永远加载失败。至少保留一条元数据，便于页面提示「可重新截图」。
func (s *Service) pruneMissingScreenshots(shipment *Shipment) {
	kept := shipment.Screenshots[:0]
	for _, item := range shipment.Screenshots {
		if _, err := os.Stat(item.Path); err == nil {
			kept = append(kept, item)
			continue
		}
		log.Printf("[截图] %s 的截图文件已丢失（%s），清理失效记录", shipment.AWB, item.Path)
		_ = s.store.DeleteScreenshot(item.ID)
	}
	shipment.Screenshots = kept
}

// ExportList 按当前搜索/筛选条件读取全部跟踪（导出用，不分页）。
// limit 为上限，超出时返回参数错误，提示用户先缩小条件。
func (s *Service) ExportList(filter ListFilter, limit int) ([]Shipment, error) {
	if limit < 1 {
		limit = 1
	}
	items, err := s.store.ListAllShipments(filter, limit+1)
	if err != nil {
		return nil, err
	}
	if len(items) > limit {
		return nil, Invalid("导出条数超过 %d 条，请先缩小搜索或筛选条件", limit)
	}
	for index := range items {
		_, items[index].Checking = s.inflight.Load(items[index].AWB)
	}
	return items, nil
}

// DeleteMany 批量清除跟踪（勾选后一次性删除），返回实际删除与已不存在的提单号。
// 与单条删除一致：截图文件、截图记录、通知记录、批次一起删除。
func (s *Service) DeleteMany(raws []string) (DeleteResult, error) {
	result := DeleteResult{Deleted: []string{}, Missing: []string{}}
	if len(raws) > 500 {
		return result, Invalid("单次最多清除 500 条，请分批处理")
	}
	seen := map[string]bool{}
	for _, raw := range raws {
		canonical := awb.Canonicalize(raw)
		if canonical == "" || seen[canonical] {
			continue
		}
		seen[canonical] = true
		paths, err := s.store.DeleteShipment(canonical)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				result.Missing = append(result.Missing, canonical)
				continue
			}
			return result, err
		}
		removeScreenshotFiles(paths)
		result.Deleted = append(result.Deleted, canonical)
	}
	if len(result.Deleted) == 0 && len(result.Missing) == 0 {
		return result, Invalid("请先勾选要清除的提单")
	}
	if len(result.Deleted) > 0 {
		log.Printf("[跟踪] 批量清除 %d 条", len(result.Deleted))
	}
	return result, nil
}

// Update 修改跟踪。
func (s *Service) Update(awbNumber string, patch PatchShipment) (*Shipment, error) {
	updated, err := s.store.UpdateShipment(awbNumber, patch, NowText())
	if err != nil {
		return nil, err
	}
	if patch.Enabled != nil && *patch.Enabled && !s.usesBrowserAgent(awbNumber) {
		s.enqueue(awbNumber)
	}
	return updated, nil
}

// Delete 删除跟踪：截图文件、截图记录、通知记录、批次一起清掉。
func (s *Service) Delete(awbNumber string) error {
	paths, err := s.store.DeleteShipment(awbNumber)
	if err != nil {
		return err
	}
	removeScreenshotFiles(paths)
	log.Printf("[跟踪] 已删除 %s 及其截图 %d 张、通知记录", awbNumber, len(paths))
	return nil
}

// removeScreenshotFiles 删除截图磁盘文件（文件已不在时忽略）。
func removeScreenshotFiles(paths []string) {
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("[截图] 删除截图文件失败（%s）：%v", path, err)
		}
	}
}

// usesBrowserAgent 该票是否交给浏览器插件查询（TRACKING_SKIP_PREFIXES）。
//
// 这些航司后端查不到或不稳定（验证码、滑块、无头浏览器被识别），
// 由插件在用户自己的浏览器里查完再回传，后端只负责入库与通知。
func (s *Service) usesBrowserAgent(awbNumber string) bool {
	for _, prefix := range s.settings.TrackingSkipPrefixes {
		if prefix != "" && strings.HasPrefix(awbNumber, prefix) {
			return true
		}
	}
	return false
}

// Refresh 立即刷新指定提单。
func (s *Service) Refresh(awbs []string) (int, []string) {
	queued, skipped, _ := s.RefreshWithReasons(awbs)
	return queued, skipped
}

// RefreshWithReasons 与 Refresh 相同，另外为每个被跳过的提单给出原因。
//
// 界面要能回答「点了刷新为什么没反应」：不在跟踪列表、前缀交给浏览器插件、
// 已经有一次查询在跑，这三种跳过看起来都像「没反应」，原因必须说清楚。
func (s *Service) RefreshWithReasons(awbs []string) (int, []string, map[string]string) {
	queued := 0
	skipped := make([]string, 0)
	reasons := make(map[string]string)
	seen := map[string]bool{}
	for _, raw := range awbs {
		canonical := awb.Canonicalize(raw)
		if !awb.IsValid(canonical) || seen[canonical] {
			continue
		}
		seen[canonical] = true
		shipment, err := s.store.GetShipment(canonical)
		if err != nil {
			skipped = append(skipped, canonical)
			reasons[canonical] = "读取提单失败，请稍后重试"
			continue
		}
		if shipment == nil {
			skipped = append(skipped, canonical)
			reasons[canonical] = "这张单不在跟踪列表里"
			continue
		}
		if s.usesBrowserAgent(canonical) {
			// 交给插件的票，后端不查（否则只会得到一个失败）
			skipped = append(skipped, canonical)
			reasons[canonical] = "该前缀交给浏览器插件查询，后端不查（请在插件里点「插件查询」）"
			continue
		}
		if s.enqueue(canonical) {
			queued++
			continue
		}
		skipped = append(skipped, canonical)
		if _, loaded := s.inflight.Load(canonical); loaded {
			reasons[canonical] = "已经有一次查询在跑，请等这次查完"
		} else {
			reasons[canonical] = "后端跟踪已停止或队列已满，请稍后再试"
		}
	}
	return queued, skipped, reasons
}

// RefreshAll 立即刷新全部启用提单。
func (s *Service) RefreshAll() (int, error) {
	awbs, err := s.store.ListEnabledAWBs()
	if err != nil {
		return 0, err
	}
	queued := 0
	for _, item := range awbs {
		if s.usesBrowserAgent(item) {
			continue
		}
		if s.enqueue(item) {
			queued++
		}
	}
	return queued, nil
}

// Summary 工作台总览。
func (s *Service) Summary() (Summary, error) {
	counts, err := s.store.Counts(NowText())
	if err != nil {
		return Summary{}, err
	}
	webhooks, err := s.store.WebhookStatus()
	if err != nil {
		return Summary{}, err
	}
	policy := s.Policy()
	state := TrackingStatus{
		Enabled:         policy.Enabled,
		IntervalMinutes: policy.IntervalMinutes,
		ScanSeconds:     policy.ScanSeconds,
		BatchLimit:      policy.BatchLimit,
		Running:         s.ctx != nil && !s.closed.Load(),
		Queue:           len(s.queue),
		InFlight:        int(s.checking.Load()),
	}
	s.stateMu.Lock()
	state.LastTickAt = s.lastTick
	s.stateMu.Unlock()

	captureState := CaptureStatus{Enabled: s.settings.CaptureEnabled, Headless: s.settings.CaptureHeadless}
	if s.capturer != nil {
		available, captureErr := s.capturer.Available()
		captureState.BrowserAvailable = available
		if captureErr != nil {
			message := captureErr.Error()
			captureState.Error = &message
		}
	}
	return Summary{Counts: counts, Tracking: state, Capture: captureState, Webhooks: webhooks}, nil
}

// Webhooks 读取 webhook 列表。
func (s *Service) Webhooks() ([]Webhook, error) { return s.store.ListWebhooks() }

// CreateWebhook 新增 webhook。
func (s *Service) CreateWebhook(name, rawURL string, enabled bool, events []string) (*Webhook, error) {
	existing, err := s.store.ListWebhooks()
	if err != nil {
		return nil, err
	}
	if len(existing) >= 20 {
		return nil, Invalid("最多配置 20 个 webhook")
	}
	cleanedName := strings.TrimSpace(name)
	if cleanedName == "" {
		cleanedName = "企微群机器人"
	}
	if len([]rune(cleanedName)) > 100 {
		return nil, Invalid("webhook 名称最多 100 字")
	}
	cleanedURL := strings.TrimSpace(rawURL)
	if err := s.notifier.ValidateURL(cleanedURL); err != nil {
		return nil, err
	}
	normalized := normalizeEvents(events)
	return s.store.CreateWebhook(cleanedName, cleanedURL, enabled, normalized, NowText())
}

// UpdateWebhook 修改 webhook。
func (s *Service) UpdateWebhook(id string, patch PatchWebhook) (*Webhook, error) {
	existing, err := s.store.GetWebhook(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrNotFound
	}
	if patch.Name != nil {
		cleaned := strings.TrimSpace(*patch.Name)
		if cleaned == "" {
			return nil, Invalid("webhook 名称不能为空")
		}
		if len([]rune(cleaned)) > 100 {
			return nil, Invalid("webhook 名称最多 100 字")
		}
		patch.Name = &cleaned
	}
	if patch.URL != nil {
		cleaned := strings.TrimSpace(*patch.URL)
		if err := s.notifier.ValidateURL(cleaned); err != nil {
			return nil, err
		}
		patch.URL = &cleaned
	}
	if patch.Events != nil {
		normalized := normalizeEvents(*patch.Events)
		patch.Events = &normalized
	}
	return s.store.UpdateWebhook(id, patch, NowText())
}

// DeleteWebhook 删除 webhook。
func (s *Service) DeleteWebhook(id string) error { return s.store.DeleteWebhook(id) }

// TestWebhook 发送测试消息。
func (s *Service) TestWebhook(ctx context.Context, id string) error {
	webhook, err := s.store.GetWebhook(id)
	if err != nil {
		return err
	}
	if webhook == nil {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.notifier.SendTest(ctx, webhook); err != nil {
		s.store.MarkWebhookError(id, err.Error())
		return err
	}
	s.store.MarkWebhookSent(id, NowText())
	return nil
}

// Notifications 读取通知记录。
func (s *Service) Notifications(limit int, awbNumber, status string) ([]Notification, error) {
	return s.store.ListNotifications(limit, awbNumber, status)
}

// Screenshot 手动截取某票的航司页面。
func (s *Service) Screenshot(ctx context.Context, awbNumber string) (*Screenshot, error) {
	shipment, err := s.Get(awbNumber)
	if err != nil {
		return nil, err
	}
	if shipment == nil {
		return nil, ErrNotFound
	}
	if s.capturer == nil {
		return nil, Invalid("截图未启用")
	}
	rule := s.ruleFor(awbNumber)
	if rule == nil {
		return nil, Invalid("该提单没有匹配的航司规则，无法截图")
	}
	// 这些航司后端浏览器过不了验证码/风控，截出来是表单或拦截页；
	// 直接让面板改用插件截图（插件查完会带上真实结果页截图）。
	if s.usesBrowserAgent(awbNumber) {
		return nil, Invalid("该航司需要插件截图：请用「插件查询」，结果页截图会一起回传")
	}
	ctx, cancel := context.WithTimeout(ctx, captureBudget(rule))
	defer cancel()
	captured, err := s.capturer.Capture(ctx, capture.Request{AWB: awbNumber, Rule: rule, Event: "manual"})
	fallback := ""
	if err != nil {
		if s.settings == nil || !s.settings.CaptureEvidenceFallback {
			// 默认不自己生成图：直接把失败原因抛给页面，避免把合成的图当成航司截图。
			log.Printf("[截图] %s 截图失败：%v（未生成快照）", awbNumber, err)
			return nil, err
		}
		// 显式开启时才降级用已取回的分批数据渲染一张来源快照。
		log.Printf("[截图] %s 实时页面失败：%v，按配置改用来源数据快照", awbNumber, err)
		fallback = "实时页面截图失败，附来源数据快照"
		if rendered, renderErr := s.capturer.RenderEvidence(ctx, evidenceFromShipment(shipment, err)); renderErr != nil {
			log.Printf("[截图] %s 来源数据快照失败：%v", awbNumber, renderErr)
			return nil, err
		} else {
			captured = rendered
		}
	}
	item := Screenshot{
		ID:          newID(),
		AWB:         awbNumber,
		Path:        captured.Path,
		ContentType: captured.ContentType,
		Width:       captured.Width,
		Height:      captured.Height,
		Bytes:       captured.Bytes,
		CreatedAt:   NowText(),
	}
	// 兜底站点截的图也标一下来源，页面上能看出这不是航司自己的页面。
	if note := captureSourceNote(captured.Source); note != "" {
		log.Printf("[截图] %s %s", awbNumber, note)
		if fallback == "" {
			fallback = note
		}
	}
	if fallback != "" {
		note := fallback
		item.Error = &note
	}
	if err := s.store.InsertScreenshot(item); err != nil {
		_ = os.Remove(captured.Path)
		return nil, err
	}
	s.trimScreenshots(awbNumber)
	return &item, nil
}

// captureBudget 单次截图的时间预算：取规则里的 capture.timeout（默认 45 秒）再留 30 秒余量。
func captureBudget(rule *rules.Rule) time.Duration {
	seconds := 45.0
	if rule != nil && rule.Capture != nil {
		if parsed, ok := anyval.Float(rule.Capture["timeout"]); ok && parsed > 0 {
			seconds = parsed
		}
	}
	// 预留兜底站点的预算：主站截不到结果时会再试 portal / AWBHub。
	return time.Duration(seconds+55) * time.Second
}

// captureSourceNote 兜底站点截图的来源说明（主站截图返回空串）。
func captureSourceNote(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", "primary":
		return ""
	case "awbhub":
		return "航司页面没有返回结果，截图来自 AWBHub 兜底站"
	case "generic":
		return "航司页面没有返回结果，截图来自兜底聚合站（trackandtrace）"
	default:
		return "航司页面没有返回结果，截图来自兜底站点"
	}
}

// ScreenshotBytes 读取截图文件。
func (s *Service) ScreenshotBytes(id string) ([]byte, string, error) {
	item, err := s.store.GetScreenshot(id)
	if err != nil {
		return nil, "", err
	}
	if item == nil {
		return nil, "", ErrNotFound
	}
	data, err := os.ReadFile(item.Path)
	if err != nil {
		if os.IsNotExist(err) {
			// 文件丢了（目录被外部清理等）：清掉失效记录，给前端一个准确的说法。
			_ = s.store.DeleteScreenshot(id)
			return nil, "", Invalid("截图文件已丢失，请点「截图」重新生成")
		}
		return nil, "", fmt.Errorf("读取截图文件失败：%w", err)
	}
	return data, item.ContentType, nil
}

// Preview 生成当前数据的企微消息预览。
// NotifyResult 手动补发通知的结果。
type NotifyResult struct {
	Queued       int    `json:"queued"`
	Event        string `json:"event"`
	ScreenshotID string `json:"screenshot_id,omitempty"`
}

// NotifyNow 手动（重新）发送企微通知；有最新截图就一起带上。
func (s *Service) NotifyNow(awbNumber, event string) (NotifyResult, error) {
	shipment, err := s.Get(awbNumber)
	if err != nil {
		return NotifyResult{}, err
	}
	if shipment == nil {
		return NotifyResult{}, ErrNotFound
	}
	events := normalizeEvents([]string{event})
	target := events[0]

	screenshotID := ""
	if len(shipment.Screenshots) > 0 {
		// Get 已经按时间倒序，取最新一张
		screenshotID = shipment.Screenshots[0].ID
	}
	queued, err := s.store.EnqueueManualNotification(shipment.AWB, target, screenshotID, NowText())
	if err != nil {
		return NotifyResult{}, err
	}
	return NotifyResult{Queued: queued, Event: target, ScreenshotID: screenshotID}, nil
}

func (s *Service) Preview(awbNumber, event string) (string, error) {
	shipment, err := s.Get(awbNumber)
	if err != nil {
		return "", err
	}
	if event == "" {
		event = "split"
	}
	hasScreenshot := len(shipment.Screenshots) > 0
	if !hasScreenshot && s.capturer != nil {
		hasScreenshot, _ = s.capturer.Available()
	}
	return BuildMessage(shipment, event, hasScreenshot), nil
}

func (s *Service) enqueue(awbNumber string) bool {
	if s == nil || s.closed.Load() || s.ctx == nil {
		return false
	}
	if _, loaded := s.inflight.LoadOrStore(awbNumber, struct{}{}); loaded {
		return false
	}
	select {
	case s.queue <- awbNumber:
		return true
	default:
		s.inflight.Delete(awbNumber)
		return false
	}
}

func (s *Service) worker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case awbNumber := <-s.queue:
			s.check(awbNumber)
			s.inflight.Delete(awbNumber)
		}
	}
}

func (s *Service) check(awbNumber string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("[跟踪] 查询 %s 出现异常：%v", awbNumber, recovered)
			now := NowText()
			_ = s.store.RecordFailure(awbNumber, "查询出现异常，请查看服务端日志", FailureKindError, now)
		}
	}()
	if s.closed.Load() {
		return
	}
	now := NowText()
	lease := s.store.NextCheck(now, 10, 0)
	_ = s.store.LeaseShipment(awbNumber, lease, now)
	s.checking.Add(1)
	defer s.checking.Add(-1)

	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
	defer cancel()
	results := s.queryer.Query(ctx, awbNumber)
	if s.closed.Load() || ctx.Err() != nil {
		return
	}
	ok := false
	message := ""
	noDataOnly := len(results) > 0
	for _, result := range results {
		if result.OK {
			ok = true
			break
		}
		if message == "" {
			message = textOf(result.Error)
		}
		if !result.NoData {
			noDataOnly = false
		}
	}
	if !ok {
		if message == "" {
			message = "查询失败"
		}
		// 全部失败都是「航司暂无数据」时按正常业务状态记录，页面显示「暂无数据」。
		kind := FailureKindError
		if noDataOnly {
			kind = FailureKindNoData
		}
		if err := s.store.RecordFailure(awbNumber, message, kind, now); err != nil {
			log.Printf("[跟踪] 记录 %s 失败状态失败：%v", awbNumber, err)
		}
		log.Printf("[跟踪] %s 查询失败：%s", awbNumber, message)
		return
	}
	outcome, err := s.store.ApplySuccess(awbNumber, results, now)
	if err != nil {
		log.Printf("[跟踪] 保存 %s 结果失败：%v", awbNumber, err)
		return
	}
	if !outcome.Found {
		return
	}
	log.Printf("[跟踪] %s 更新成功：%d 行，分批=%v，落地=%v", awbNumber, outcome.OKCount, outcome.IsSplit, outcome.Landed)
	if outcome.Queued > 0 {
		log.Printf("[通知] %s 事件 %s 已入队 %d 条", awbNumber, outcome.Event, outcome.Queued)
	}
	if outcome.Landed {
		// 整票拿到结果且实际落地就到此为止；分批票还要等通知发出去，Store 里会再校验一次。
		s.autoStopIfComplete(awbNumber, now)
	}
}

// ManualCheck 人工辅助查询：弹出正常浏览器窗口等人工点击，截获航司网关返回
// 后走与自动查询相同的入库/通知链路。windowSeconds 为等人工操作的最长秒数。
func (s *Service) ManualCheck(awbNumber string, windowSeconds int) error {
	if s.closed.Load() {
		return errors.New("服务已停止")
	}
	now := NowText()
	ctx, cancel := context.WithTimeout(s.ctx, time.Duration(windowSeconds+120)*time.Second)
	defer cancel()
	results := s.queryer.QueryManual(ctx, awbNumber, windowSeconds)
	ok := false
	message := ""
	for _, result := range results {
		if result.OK {
			ok = true
			break
		}
		if message == "" {
			message = textOf(result.Error)
		}
	}
	if !ok {
		if message == "" {
			message = "人工辅助取数失败"
		}
		log.Printf("[跟踪] %s 人工辅助查询失败：%s", awbNumber, message)
		return errors.New(message)
	}
	outcome, err := s.store.ApplySuccess(awbNumber, results, now)
	if err != nil {
		log.Printf("[跟踪] 保存 %s 人工辅助结果失败：%v", awbNumber, err)
		return err
	}
	log.Printf("[跟踪] %s 人工辅助取数更新成功：%d 行，分批=%v，落地=%v",
		awbNumber, outcome.OKCount, outcome.IsSplit, outcome.Landed)
	if outcome.Queued > 0 {
		log.Printf("[通知] %s 事件 %s 已入队 %d 条", awbNumber, outcome.Event, outcome.Queued)
	}
	if outcome.Landed {
		s.autoStopIfComplete(awbNumber, now)
	}
	return nil
}

// pollLoop 调度循环：节拍与开关都取自运行时策略，改设置后立即按新值工作。
//
// 循环结构是「先干一轮，再等下一拍」；等待期间收到 policyChanged 会立刻重读策略，
// 所以把扫描节拍从 30 秒改成 5 秒、或直接关掉轮询，都不需要重启进程。
func (s *Service) pollLoop() {
	defer s.wg.Done()
	for {
		if s.ctx.Err() != nil {
			return
		}
		policy := s.Policy()
		if !policy.Enabled {
			// 关闭状态：只等策略变更，不消耗 CPU
			select {
			case <-s.ctx.Done():
				return
			case <-s.policyChanged:
			}
			continue
		}
		s.pollOnce()
		if !s.waitNextTick(policy.ScanSeconds) {
			return
		}
	}
}

// waitNextTick 等到下一拍；返回 false 表示服务已停止。策略变更会提前结束等待。
func (s *Service) waitNextTick(seconds int) bool {
	if seconds < 1 {
		seconds = 30
	}
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-s.ctx.Done():
		return false
	case <-s.policyChanged:
		return true
	case <-timer.C:
		return true
	}
}

func (s *Service) pollOnce() {
	if s.closed.Load() {
		return
	}
	now := NowText()
	s.autoStopCompleted(now)
	policy := s.Policy()
	due, err := s.store.DueShipments(now, policy.BatchLimit)
	if err != nil {
		log.Printf("[跟踪] 读取到期提单失败：%v", err)
		return
	}
	queued := 0
	for _, item := range due {
		if s.usesBrowserAgent(item) {
			continue
		}
		if s.enqueue(item) {
			queued++
		}
	}
	s.stateMu.Lock()
	s.lastTick = &now
	s.stateMu.Unlock()
	if len(due) > 0 {
		log.Printf("[跟踪] 本轮到期 %d 条，排队 %d 条", len(due), queued)
	}
}

func (s *Service) dispatchLoop() {
	defer s.wg.Done()
	for {
		policy := s.Policy()
		if !s.waitNextTick(policy.NotifyIntervalSeconds) {
			return
		}
		s.dispatchOnce()
	}
}

func (s *Service) dispatchOnce() {
	if s.closed.Load() {
		return
	}
	now := NowText()
	policy := s.Policy()
	pending, err := s.store.PendingNotifications(now, policy.NotifyBatchLimit)
	if err != nil {
		log.Printf("[通知] 读取待发送队列失败：%v", err)
		return
	}
	for _, item := range pending {
		if s.closed.Load() {
			return
		}
		s.dispatchNotification(item)
	}
}

func (s *Service) dispatchNotification(item Notification) {
	// 通知里要带航司页面截图：单页 SPA（如维珍）在本机要一两分钟才渲染完，
	// 所以这里的整体预算要留够，不能用 2 分钟卡死截图。
	ctx, cancel := context.WithTimeout(s.ctx, 6*time.Minute)
	defer cancel()

	webhook, err := s.store.GetWebhook(deref(item.WebhookID))
	if err != nil || webhook == nil || !webhook.Enabled {
		_ = s.store.MarkNotificationSkipped(item.ID, "webhook 不存在或已停用")
		return
	}
	shipment, err := s.store.GetShipment(item.AWB)
	if err != nil || shipment == nil {
		_ = s.store.MarkNotificationSkipped(item.ID, "提单已删除")
		return
	}

	screenshotID := deref(item.ScreenshotID)
	var imageData []byte
	if screenshotID != "" {
		imageData, _, err = s.loadScreenshot(screenshotID)
		if err != nil {
			_ = s.store.SetNotificationScreenshotError(item.ID, err.Error())
			screenshotID = ""
			imageData = nil
		}
	}
	fallbackNote := ""
	if screenshotID == "" && item.Event == "split" && s.capturer != nil {
		available, _ := s.capturer.Available()
		if rule := s.ruleFor(item.AWB); available && rule != nil && !strings.EqualFold(rule.CaptureMode(), "off") {
			var (
				captured   *capture.Result
				captureErr error
			)
			if s.usesBrowserAgent(item.AWB) {
				// 交给插件的航司：后端无头浏览器只能截到拦截页/表单页，
				// 直接走数据快照，真实结果页截图由插件查询时回传。
				captureErr = errors.New("该航司由插件截图，后端无法获取结果页")
			} else {
				captured, captureErr = s.capturer.Capture(ctx, capture.Request{AWB: item.AWB, Rule: rule, Event: item.Event})
			}
			if captureErr != nil {
				_ = s.store.SetNotificationScreenshotError(item.ID, captureErr.Error())
				if s.settings != nil && s.settings.CaptureEvidenceFallback {
					// 兜底站点也没截到、且显式开启了「数据快照」时才自己画图。
					log.Printf("[截图] %s 失败：%v，按配置改用来源数据快照", item.AWB, captureErr)
					fallbackNote = "实时页面截图失败，附来源数据快照"
					if rendered, renderErr := s.capturer.RenderEvidence(ctx, evidenceFromShipment(shipment, captureErr)); renderErr != nil {
						log.Printf("[截图] %s 兜底证据图失败：%v", item.AWB, renderErr)
					} else {
						captured = rendered
						log.Printf("[截图] %s 已生成来源数据快照：%s", item.AWB, rendered.Path)
					}
				} else {
					// 默认不自己生成图：宁可没有截图，通知里给航司来源链接。
					log.Printf("[截图] %s 截图失败：%v（未生成快照，通知改用航司来源链接）", item.AWB, captureErr)
				}
			}
			if captured != nil {
				// 兜底站点截的图在消息里标一下来源，免得同事以为是航司页面。
				if note := captureSourceNote(captured.Source); note != "" {
					fallbackNote = note
					log.Printf("[截图] %s %s", item.AWB, note)
				}
				screenshot := Screenshot{
					ID:          newID(),
					AWB:         item.AWB,
					Path:        captured.Path,
					ContentType: captured.ContentType,
					Width:       captured.Width,
					Height:      captured.Height,
					Bytes:       captured.Bytes,
					CreatedAt:   NowText(),
				}
				if err := s.store.InsertScreenshot(screenshot); err != nil {
					log.Printf("[截图] 保存 %s 元数据失败：%v", item.AWB, err)
				} else {
					screenshotID = screenshot.ID
					imageData, _, err = s.loadScreenshot(screenshotID)
					if err != nil {
						screenshotID = ""
						imageData = nil
					}
					_ = s.store.SetNotificationScreenshot(item.ID, screenshot.ID)
					s.trimScreenshots(item.AWB)
				}
			}
		}
	}

	message := BuildMessageFlagged(shipment, item.Event, len(imageData) > 0, fallbackNote)
	_ = s.store.UpdateNotificationMessage(item.ID, message)
	if err := s.notifier.SendMarkdown(ctx, webhook, message); err != nil {
		attempts := item.Attempts + 1
		policy := s.Policy()
		next := retryAt(NowText(), attempts, policy.NotifyRetryMinutes)
		_ = s.store.MarkNotificationFailed(item.ID, err.Error(), next, attempts, policy.NotifyMaxAttempts)
		s.store.MarkWebhookError(webhook.ID, err.Error())
		log.Printf("[通知] %s -> %s 失败（第 %d 次）：%v", item.AWB, webhook.Name, attempts, err)
		return
	}

	if len(imageData) > 0 {
		if err := s.notifier.SendImage(ctx, webhook, imageData); err != nil {
			_ = s.store.SetNotificationScreenshotError(item.ID, err.Error())
			log.Printf("[通知] %s 图片发送失败：%v", item.AWB, err)
		}
	}
	now := NowText()
	var screenshotPointer *string
	if screenshotID != "" {
		screenshotPointer = &screenshotID
	}
	_ = s.store.MarkNotificationSent(item.ID, screenshotPointer, now)
	s.store.MarkWebhookSent(webhook.ID, now)
	s.store.MarkShipmentNotified(item.AWB, now)
	log.Printf("[通知] %s -> %s 发送成功（%s）", item.AWB, webhook.Name, item.Event)
	s.autoStopIfComplete(item.AWB, now)
}

// autoStopIfComplete 一票拿到完整结果后判断是否还需要继续跟踪。
//
// 分批票：每批都实际落地、且已有成功通知才停；整票：实际落地即停（不发通知也不影响）。
// 还在途、信息没拿全（有批次失败 / 还是「预计」）的票都不动。
func (s *Service) autoStopIfComplete(awbNumber, now string) {
	if s.settings == nil || !s.settings.TrackingAutoStop {
		return
	}
	stopped, err := s.store.AutoStopIfComplete(awbNumber, now)
	if err != nil {
		log.Printf("[跟踪] %s 自动停止失败：%v", awbNumber, err)
		return
	}
	if stopped {
		log.Printf("[跟踪] %s 已实际落地，停止后续跟踪", awbNumber)
	}
}

// autoStopCompleted 兜底：把历史上已经满足条件的提单一起停掉
// （老数据不会再有新通知，不主动扫的话会一直轮询下去）。
func (s *Service) autoStopCompleted(now string) {
	if s.settings == nil || !s.settings.TrackingAutoStop {
		return
	}
	stopped, err := s.store.AutoStopCompleted(now)
	if err != nil {
		log.Printf("[跟踪] 批量自动停止失败：%v", err)
		return
	}
	for _, awbNumber := range stopped {
		log.Printf("[跟踪] %s 已实际落地，停止后续跟踪", awbNumber)
	}
}

func (s *Service) loadScreenshot(id string) ([]byte, string, error) {
	item, err := s.store.GetScreenshot(id)
	if err != nil {
		return nil, "", err
	}
	if item == nil {
		return nil, "", ErrNotFound
	}
	data, err := os.ReadFile(item.Path)
	if err != nil {
		return nil, "", fmt.Errorf("读取截图失败：%w", err)
	}
	return data, item.ContentType, nil
}

func (s *Service) trimScreenshots(awbNumber string) {
	items, err := s.store.ScreenshotsToCleanup(awbNumber, 3)
	if err != nil {
		return
	}
	for _, item := range items {
		_ = os.Remove(item.Path)
		_ = s.store.DeleteScreenshot(item.ID)
	}
}

func (s *Service) cleanupOnce() {
	now := time.Now()
	_ = s.store.CleanupNotifications(now.Add(-90*24*time.Hour).Format("2006-01-02 15:04:05"), 2000)
	old, err := s.store.OldScreenshots(now.Add(-30 * 24 * time.Hour).Format("2006-01-02 15:04:05"))
	if err == nil {
		for _, item := range old {
			_ = os.Remove(item.Path)
			_ = s.store.DeleteScreenshot(item.ID)
		}
	}
}

func (s *Service) ruleFor(awbNumber string) *rules.Rule {
	if s.queryer == nil {
		return nil
	}
	registry := s.queryer.Registry()
	if registry == nil {
		return nil
	}
	return registry.Match(awbNumber)
}

func normalizeEvents(events []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, 2)
	for _, event := range events {
		cleaned := strings.ToLower(strings.TrimSpace(event))
		if cleaned != "split" && cleaned != "landed" {
			continue
		}
		if seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		result = append(result, cleaned)
	}
	if len(result) == 0 {
		result = []string{"split"}
	}
	return result
}

func retryAt(now string, attempts, baseMinutes int) string {
	if attempts < 1 {
		attempts = 1
	}
	if baseMinutes < 1 {
		baseMinutes = 1
	}
	parsed, err := time.Parse("2006-01-02 15:04:05", now)
	if err != nil {
		parsed = time.Now()
	}
	delay := time.Duration(attempts*baseMinutes) * time.Minute
	return parsed.Add(delay).Format("2006-01-02 15:04:05")
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// ScreenshotPathInDir 仅用于诊断：确认截图文件位于配置目录内。
func (s *Service) ScreenshotPathInDir(path string) bool {
	base, err := filepath.Abs(s.settings.CaptureDir)
	if err != nil {
		return false
	}
	target, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(base, target)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
