package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"arrivaltracker/internal/model"
)

const schema = `
CREATE TABLE IF NOT EXISTS workbench_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workbench_shipments (
    awb TEXT PRIMARY KEY,
    note TEXT,
    source TEXT NOT NULL DEFAULT 'manual',
    enabled INTEGER NOT NULL DEFAULT 1,
    poll_interval_minutes INTEGER NOT NULL DEFAULT 30,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    last_checked_at TEXT,
    last_success_at TEXT,
    next_check_at TEXT,
    last_error TEXT,
    last_error_kind TEXT,
    failure_count INTEGER NOT NULL DEFAULT 0,
    airline_code TEXT,
    airline_name TEXT,
    status TEXT,
    arrival_time TEXT,
    arrival_kind TEXT,
    pieces INTEGER,
    batch_count INTEGER NOT NULL DEFAULT 0,
    is_split INTEGER NOT NULL DEFAULT 0,
    landed INTEGER NOT NULL DEFAULT 0,
    source_url TEXT,
    last_fingerprint TEXT,
    last_notified_at TEXT,
    stopped_at TEXT,
    stop_reason TEXT,
    auto_stop_off INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_workbench_shipments_due ON workbench_shipments(enabled, next_check_at);
CREATE INDEX IF NOT EXISTS idx_workbench_shipments_updated ON workbench_shipments(updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_workbench_shipments_arrival ON workbench_shipments(arrival_time);

CREATE TABLE IF NOT EXISTS workbench_batches (
    awb TEXT NOT NULL,
    position INTEGER NOT NULL,
    batch_label TEXT,
    flight_no TEXT,
    origin TEXT,
    destination TEXT,
    pieces INTEGER,
    departure_time TEXT,
    arrival_time TEXT,
    arrival_kind TEXT,
    status TEXT,
    source_url TEXT,
    fetched_at TEXT NOT NULL,
    ok INTEGER NOT NULL DEFAULT 0,
    error TEXT,
    raw_excerpt TEXT,
    milestones_json TEXT,
    PRIMARY KEY (awb, position),
    FOREIGN KEY (awb) REFERENCES workbench_shipments(awb) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_workbench_batches_awb ON workbench_batches(awb, position);

CREATE TABLE IF NOT EXISTS workbench_webhooks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    url TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    events TEXT NOT NULL DEFAULT 'split',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    last_sent_at TEXT,
    last_error TEXT
);

CREATE TABLE IF NOT EXISTS workbench_notifications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    awb TEXT NOT NULL,
    event TEXT NOT NULL,
    webhook_id TEXT,
    webhook_name TEXT,
    fingerprint TEXT,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT,
    message TEXT,
    screenshot_id TEXT,
    screenshot_error TEXT,
    error TEXT,
    created_at TEXT NOT NULL,
    sent_at TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_workbench_notifications
    ON workbench_notifications(awb, event, webhook_id, fingerprint);
CREATE INDEX IF NOT EXISTS idx_workbench_notifications_pending
    ON workbench_notifications(status, next_attempt_at);
CREATE INDEX IF NOT EXISTS idx_workbench_notifications_awb
    ON workbench_notifications(awb, id DESC);

CREATE TABLE IF NOT EXISTS workbench_screenshots (
    id TEXT PRIMARY KEY,
    awb TEXT NOT NULL,
    path TEXT NOT NULL,
    content_type TEXT NOT NULL,
    width INTEGER NOT NULL DEFAULT 0,
    height INTEGER NOT NULL DEFAULT 0,
    bytes INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    error TEXT
);
CREATE INDEX IF NOT EXISTS idx_workbench_screenshots_awb
    ON workbench_screenshots(awb, created_at DESC);

CREATE TABLE IF NOT EXISTS workbench_plugin_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workbench_tracking_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    payload TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
`

const shipmentColumns = `awb, note, source, enabled, poll_interval_minutes, created_at, updated_at,
    last_checked_at, last_success_at, next_check_at, last_error, last_error_kind, failure_count,
    airline_code, airline_name, status, arrival_time, arrival_kind, pieces,
    batch_count, is_split, landed, source_url, last_notified_at, stopped_at, stop_reason, auto_stop_off`

// Store 工作台 SQLite 存储（与 history 共用同一个数据库文件，独立连接）。
type Store struct {
	path string
	db   *sql.DB

	policyMu        sync.RWMutex
	policy          RuntimePolicy
	policyUpdatedAt string
}

// Open 打开工作台依赖的表。
func Open(path string) (*Store, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, fmt.Errorf("工作台数据库路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
		return nil, fmt.Errorf("创建工作台数据目录失败：%w", err)
	}
	dsn := "file:" + filepath.ToSlash(cleaned) +
		"?_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开工作台数据库失败：%w", err)
	}
	database.SetMaxOpenConns(4)
	database.SetMaxIdleConns(4)
	database.SetConnMaxLifetime(time.Hour)

	store := &Store{path: cleaned, db: database}
	// 先放一份「环境变量默认值」，New 里再用库里的策略覆盖（单独用 Store 的测试也有合理默认）。
	store.policy = DefaultPolicy(nil)
	if err := store.init(); err != nil {
		_ = database.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) init() error {
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("初始化工作台表失败：%w", err)
	}
	if err := s.migrate(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO workbench_meta(key, value) VALUES('schema_version', '1')
        ON CONFLICT(key) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("写入工作台 schema 版本失败：%w", err)
	}
	return nil
}

// shipmentMigrations 旧库需要补的列（列名 -> 类型）。
var shipmentMigrations = []struct {
	name       string
	columnType string
}{
	{"stopped_at", "TEXT"},
	{"stop_reason", "TEXT"},
	{"auto_stop_off", "INTEGER NOT NULL DEFAULT 0"},
	// last_error_kind 区分「航司暂无数据」(no_data) 与真正的查询失败 (error/NULL)。
	{"last_error_kind", "TEXT"},
}

// migrate 给旧版本数据库补新增列，避免升级后读工作台报错。
func (s *Store) migrate() error {
	rows, err := s.db.Query(`PRAGMA table_info(workbench_shipments)`)
	if err != nil {
		return fmt.Errorf("读取工作台表结构失败：%w", err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal sql.NullString
			primary    int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultVal, &primary); err != nil {
			_ = rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, migration := range shipmentMigrations {
		if existing[migration.name] {
			continue
		}
		statement := fmt.Sprintf("ALTER TABLE workbench_shipments ADD COLUMN %s %s",
			migration.name, migration.columnType)
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("迁移工作台表失败（%s）：%w", migration.name, err)
		}
	}
	return nil
}

// Close 关闭数据库。
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path 数据库路径。
func (s *Store) Path() string { return s.path }

// NowText 返回统一时间文本。
func NowText() string { return time.Now().Format("2006-01-02 15:04:05") }

// InsertShipment 新增一条跟踪；已存在返回 false。
func (s *Store) InsertShipment(awb string, note *string, source string, interval int, now string) (bool, error) {
	if interval < 5 {
		interval = 5
	}
	if interval > 1440 {
		interval = 1440
	}
	if strings.TrimSpace(source) == "" {
		source = "manual"
	}
	result, err := s.db.Exec(`INSERT INTO workbench_shipments
        (awb, note, source, enabled, poll_interval_minutes, created_at, updated_at, next_check_at)
        VALUES (?, ?, ?, 1, ?, ?, ?, ?)
        ON CONFLICT(awb) DO NOTHING`,
		awb, nullStringPtr(note), source, interval, now, now, now)
	if err != nil {
		return false, fmt.Errorf("新增跟踪失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

// ListEnabledAWBs 返回所有启用中的提单号。
func (s *Store) ListEnabledAWBs() ([]string, error) {
	rows, err := s.db.Query(`SELECT awb FROM workbench_shipments WHERE enabled = 1 ORDER BY awb`)
	if err != nil {
		return nil, fmt.Errorf("读取启用跟踪失败：%w", err)
	}
	defer rows.Close()
	var awbs []string
	for rows.Next() {
		var awb string
		if err := rows.Scan(&awb); err != nil {
			return nil, err
		}
		awbs = append(awbs, awb)
	}
	return awbs, rows.Err()
}

// GetShipment 读取一条跟踪及其批次、最近截图和通知。
func (s *Store) GetShipment(awb string) (*Shipment, error) {
	row := s.db.QueryRow(`SELECT `+shipmentColumns+` FROM workbench_shipments WHERE awb = ?`, awb)
	shipment, err := scanShipment(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取跟踪失败：%w", err)
	}
	batches, err := s.loadBatches([]string{awb})
	if err != nil {
		return nil, err
	}
	shipment.Batches = batches[awb]
	if shipment.Batches == nil {
		shipment.Batches = []Batch{}
	}
	screenshots, err := s.ListScreenshots(awb, 3)
	if err != nil {
		return nil, err
	}
	shipment.Screenshots = screenshots
	notifications, err := s.ListNotifications(20, awb, "")
	if err != nil {
		return nil, err
	}
	shipment.Notifications = notifications
	return shipment, nil
}

// ListShipments 按条件分页读取跟踪列表。
func (s *Store) ListShipments(filter ListFilter) (ListResult, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}

	where, args := buildWhere(filter)
	countStatement := `SELECT COUNT(*) FROM workbench_shipments` + where
	var total int
	if err := s.db.QueryRow(countStatement, args...).Scan(&total); err != nil {
		return ListResult{}, fmt.Errorf("统计跟踪列表失败：%w", err)
	}

	statement := `SELECT ` + shipmentColumns + ` FROM workbench_shipments` + where +
		` ORDER BY ` + orderBy(filter.Sort) + ` LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.db.Query(statement, queryArgs...)
	if err != nil {
		return ListResult{}, fmt.Errorf("读取跟踪列表失败：%w", err)
	}
	var items []Shipment
	for rows.Next() {
		shipment, scanErr := scanShipment(rows)
		if scanErr != nil {
			_ = rows.Close()
			return ListResult{}, fmt.Errorf("读取跟踪列表失败：%w", scanErr)
		}
		items = append(items, *shipment)
	}
	if err := rows.Close(); err != nil {
		return ListResult{}, err
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, err
	}

	awbs := make([]string, 0, len(items))
	for _, item := range items {
		awbs = append(awbs, item.AWB)
	}
	batches, err := s.loadBatches(awbs)
	if err != nil {
		return ListResult{}, err
	}
	for index := range items {
		items[index].Batches = batches[items[index].AWB]
		if items[index].Batches == nil {
			items[index].Batches = []Batch{}
		}
	}
	counts, err := s.Counts(NowText())
	if err != nil {
		return ListResult{}, err
	}
	if items == nil {
		items = []Shipment{}
	}
	return ListResult{Items: items, Total: total, Page: page, PageSize: pageSize, Counts: counts}, nil
}

// ListAllShipments 按同样的搜索/筛选条件读取全部跟踪（不分页，用于导出）。
// limit 为安全上限；调用方传 limit+1 即可判断是否超出。
func (s *Store) ListAllShipments(filter ListFilter, limit int) ([]Shipment, error) {
	if limit < 1 {
		limit = 1
	}
	where, args := buildWhere(filter)
	statement := `SELECT ` + shipmentColumns + ` FROM workbench_shipments` + where +
		` ORDER BY ` + orderBy(filter.Sort) + ` LIMIT ?`
	queryArgs := append(append([]any{}, args...), limit)
	rows, err := s.db.Query(statement, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("读取导出列表失败：%w", err)
	}
	items := make([]Shipment, 0, 32)
	for rows.Next() {
		shipment, scanErr := scanShipment(rows)
		if scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("读取导出列表失败：%w", scanErr)
		}
		items = append(items, *shipment)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 分批的航班信息用于导出补充列；按块查询，避免 IN 参数过多。
	const chunk = 400
	for start := 0; start < len(items); start += chunk {
		end := start + chunk
		if end > len(items) {
			end = len(items)
		}
		awbs := make([]string, 0, end-start)
		for _, item := range items[start:end] {
			awbs = append(awbs, item.AWB)
		}
		batches, err := s.loadBatches(awbs)
		if err != nil {
			return nil, err
		}
		for index := start; index < end; index++ {
			items[index].Batches = batches[items[index].AWB]
			if items[index].Batches == nil {
				items[index].Batches = []Batch{}
			}
		}
	}
	return items, nil
}

// UpdateShipment 修改备注/启停/轮询间隔。
func (s *Store) UpdateShipment(awb string, patch PatchShipment, now string) (*Shipment, error) {
	sets := make([]string, 0, 4)
	args := make([]any, 0, 5)
	if patch.Enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*patch.Enabled))
		if *patch.Enabled {
			// 手动恢复跟踪：清掉上一次自动停止的痕迹，并把下次检查时间置空立即重查；
			// 同时关掉「自动停止」，避免用户刚恢复就又被扫停。
			sets = append(sets, "stopped_at = NULL", "stop_reason = NULL",
				"auto_stop_off = 1", "next_check_at = ?")
			args = append(args, now)
		}
	}
	if patch.Note != nil {
		sets = append(sets, "note = ?")
		args = append(args, nullStringPtr(patch.Note))
	}
	if patch.PollIntervalMinutes != nil {
		interval := *patch.PollIntervalMinutes
		if interval < 5 {
			interval = 5
		}
		if interval > 1440 {
			interval = 1440
		}
		sets = append(sets, "poll_interval_minutes = ?")
		args = append(args, interval)
	}
	if len(sets) == 0 {
		return s.GetShipment(awb)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now, awb)
	result, err := s.db.Exec(`UPDATE workbench_shipments SET `+strings.Join(sets, ", ")+` WHERE awb = ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("修改跟踪失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetShipment(awb)
}

// DeleteShipment 删除跟踪及其全部痕迹：批次、截图（连同元数据）、通知记录。
//
// 返回截图文件路径，由调用方负责删除磁盘文件（DB 事务提交成功后再删，避免删了文件但记录还在）。
func (s *Store) DeleteShipment(awb string) ([]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("开启删除事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	paths, err := screenshotPathsInTx(tx, awb)
	if err != nil {
		return nil, err
	}
	for _, statement := range []string{
		`DELETE FROM workbench_screenshots WHERE awb = ?`,
		`DELETE FROM workbench_notifications WHERE awb = ?`,
		`DELETE FROM workbench_batches WHERE awb = ?`,
	} {
		if _, err := tx.Exec(statement, awb); err != nil {
			return nil, fmt.Errorf("清理提单关联数据失败：%w", err)
		}
	}

	result, err := tx.Exec(`DELETE FROM workbench_shipments WHERE awb = ?`, awb)
	if err != nil {
		return nil, fmt.Errorf("删除跟踪失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交删除事务失败：%w", err)
	}
	return paths, nil
}

// screenshotPathsInTx 取该提单截图文件路径。
func screenshotPathsInTx(tx *sql.Tx, awb string) ([]string, error) {
	rows, err := tx.Query(`SELECT path FROM workbench_screenshots WHERE awb = ?`, awb)
	if err != nil {
		return nil, fmt.Errorf("读取提单截图失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		if strings.TrimSpace(path) != "" {
			paths = append(paths, path)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return paths, nil
}

// DueShipments 返回本轮到期的启用提单。
func (s *Store) DueShipments(now string, limit int) ([]string, error) {
	if limit < 1 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT awb FROM workbench_shipments
        WHERE enabled = 1 AND (next_check_at IS NULL OR next_check_at = '' OR next_check_at <= ?)
        ORDER BY COALESCE(next_check_at, ''), awb LIMIT ?`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("读取到期跟踪失败：%w", err)
	}
	defer rows.Close()
	var awbs []string
	for rows.Next() {
		var awb string
		if err := rows.Scan(&awb); err != nil {
			return nil, err
		}
		awbs = append(awbs, awb)
	}
	return awbs, rows.Err()
}

// LeaseShipment 把下次检查时间推后，避免同一票被重复领取。
func (s *Store) LeaseShipment(awb, next, now string) error {
	_, err := s.db.Exec(`UPDATE workbench_shipments SET next_check_at = ?, updated_at = ? WHERE awb = ?`,
		next, now, awb)
	return err
}

// ApplySuccess 保存一次成功检查，并写入待发送通知。
func (s *Store) ApplySuccess(awb string, results []model.Result, now string) (Outcome, error) {
	outcome := Outcome{Found: true}
	if len(results) == 0 {
		return outcome, fmt.Errorf("查询结果为空")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return outcome, fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		enabled         int
		interval        int
		oldSplit        int
		oldLanded       int
		oldFingerprint  sql.NullString
		existingBatches int
		stoppedAt       sql.NullString
		autoStopOff     int
	)
	err = tx.QueryRow(`SELECT enabled, poll_interval_minutes, is_split, landed, last_fingerprint, batch_count,
        stopped_at, auto_stop_off
        FROM workbench_shipments WHERE awb = ?`, awb).
		Scan(&enabled, &interval, &oldSplit, &oldLanded, &oldFingerprint, &existingBatches,
			&stoppedAt, &autoStopOff)
	if err == sql.ErrNoRows {
		outcome.Found = false
		return outcome, nil
	}
	if err != nil {
		return outcome, fmt.Errorf("读取跟踪失败：%w", err)
	}

	summary := summarizeResults(results)
	fingerprint := resultFingerprint(results)
	outcome.Enabled = enabled != 0
	outcome.OKCount = summary.okCount
	outcome.FailCount = summary.failCount
	outcome.IsSplit = summary.isSplit
	outcome.Landed = summary.landed
	outcome.Fingerprint = fingerprint

	if outcome.IsSplit && (oldSplit == 0 || !oldFingerprint.Valid || oldFingerprint.String != fingerprint) {
		outcome.Event = "split"
	} else if summary.landed && oldLanded == 0 {
		outcome.Event = "landed"
	}

	if _, err := tx.Exec(`DELETE FROM workbench_batches WHERE awb = ?`, awb); err != nil {
		return outcome, fmt.Errorf("清理旧批次失败：%w", err)
	}
	for position, result := range results {
		milestones := ""
		if len(result.Milestones) > 0 {
			if encoded, marshalErr := json.Marshal(result.Milestones); marshalErr == nil {
				milestones = string(encoded)
			}
		}
		_, err := tx.Exec(`INSERT INTO workbench_batches
            (awb, position, batch_label, flight_no, origin, destination, pieces,
             departure_time, arrival_time, arrival_kind, status, source_url, fetched_at,
             ok, error, raw_excerpt, milestones_json)
            VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			awb, position, nullStringPtr(result.BatchLabel), nullStringPtr(result.FlightNo),
			nullStringPtr(result.Origin), nullStringPtr(result.Destination), nullIntPtr(result.Pieces),
			nullStringPtr(result.DepartureTime), nullStringPtr(result.ArrivalTime),
			nullStringPtr(result.ArrivalKind), nullStringPtr(result.Status), nullStringPtr(result.SourceURL),
			result.FetchedAt, boolToInt(result.OK), nullStringPtr(result.Error),
			nullStringPtr(result.RawExcerpt), nullText(milestones))
		if err != nil {
			return outcome, fmt.Errorf("写入批次失败：%w", err)
		}
	}

	lastError := any(nil)
	lastErrorKind := any(nil)
	if summary.failCount > 0 {
		lastError = fmt.Sprintf("%d/%d 批失败：%s", summary.failCount, len(results), summary.firstError)
		lastErrorKind = FailureKindError
		// 只有「一条都没查到、且失败全是航司说没有这票」才算暂无数据；
		// 查到过任一批次、或任一失败是超时/风控这类，都按查询失败处理。
		if summary.okCount == 0 && summary.failError == 0 && summary.failNoData > 0 {
			lastErrorKind = FailureKindNoData
		}
	}
	next := s.NextCheck(now, interval, 0)
	_, err = tx.Exec(`UPDATE workbench_shipments SET
        airline_code = ?, airline_name = ?, status = ?, arrival_time = ?, arrival_kind = ?,
        pieces = ?, batch_count = ?, is_split = ?, landed = ?, source_url = ?,
        last_checked_at = ?, last_success_at = ?, last_error = ?, last_error_kind = ?,
        failure_count = 0, next_check_at = ?, last_fingerprint = ?, updated_at = ?
        WHERE awb = ?`,
		nullText(summary.airlineCode), nullText(summary.airlineName), nullText(summary.status),
		nullText(summary.arrivalTime), nullText(summary.arrivalKind), nullIntPtr(summary.pieces),
		summary.okCount, boolToInt(summary.isSplit), boolToInt(summary.landed), nullText(summary.sourceURL),
		now, now, lastError, lastErrorKind, next, fingerprint, now, awb)
	if err != nil {
		return outcome, fmt.Errorf("更新跟踪失败：%w", err)
	}

	if outcome.Enabled && outcome.Event != "" {
		queued, queueErr := enqueueNotifications(tx, awb, outcome.Event, fingerprint, now)
		if queueErr != nil {
			return outcome, queueErr
		}
		outcome.Queued = queued
	} else if !outcome.Enabled && outcome.Event == "split" &&
		autoStoppedRecently(stoppedAt, autoStopOff, now) && summary.okCount > existingBatches {
		// 时序兜底：整票先落地被自动停止，之后才查出新增批次（如厦航后到的大件批次）。
		// 自动停止后 24 小时内发现分批增加的，仍补一次分批通知（发送时会自动补截图）。
		// 手动停用（无 stopped_at / auto_stop_off=1）的不补，尊重人工决定。
		queued, queueErr := enqueueNotifications(tx, awb, "split", fingerprint, now)
		if queueErr != nil {
			return outcome, queueErr
		}
		outcome.Queued = queued
		logStoppedSplit(awb, summary.okCount-existingBatches)
	}
	if err := tx.Commit(); err != nil {
		return outcome, fmt.Errorf("提交事务失败：%w", err)
	}
	return outcome, nil
}

// RecordFailure 记录一次失败检查，保留上一次成功批次。
//
// kind 区分「航司暂无数据」(FailureKindNoData) 与真正的查询失败 (FailureKindError)：
// 前者是正常业务状态（未收运/单号有误），列表里显示「暂无数据」，不当作故障。
func (s *Store) RecordFailure(awb, message, kind, now string) error {
	kind = NormalizeFailureKind(kind)
	var failures, interval int
	err := s.db.QueryRow(`SELECT failure_count, poll_interval_minutes FROM workbench_shipments WHERE awb = ?`, awb).
		Scan(&failures, &interval)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取跟踪失败：%w", err)
	}
	failures++
	next := s.NextCheck(now, interval, failures)
	_, err = s.db.Exec(`UPDATE workbench_shipments SET
        last_checked_at = ?, last_error = ?, last_error_kind = ?, failure_count = ?,
        next_check_at = ?, updated_at = ?
        WHERE awb = ?`, now, message, kind, failures, next, now, awb)
	if err != nil {
		return fmt.Errorf("记录检查失败：%w", err)
	}
	return nil
}

// ApplyDefaultInterval 改默认轮询间隔时，把「还在用旧默认值」的提单一起改用新间隔。
//
// 单独设过间隔的提单（poll_interval_minutes != oldDefault）保持不动，
// 停用的提单也不动（它们本来就不参与轮询）。
func (s *Store) ApplyDefaultInterval(oldDefault, newDefault int, now string) (int, error) {
	if newDefault < 5 {
		newDefault = 5
	}
	if oldDefault < 5 {
		oldDefault = 5
	}
	if oldDefault == newDefault {
		return 0, nil
	}
	return s.rescheduleEnabled(newDefault, now, "AND poll_interval_minutes = ?", oldDefault)
}

// SetIntervalForAll 按给定间隔重排全部启用中的提单（用户手动点「重排全部提单」时用）。
func (s *Store) SetIntervalForAll(interval int, now string) (int, error) {
	if interval < 5 {
		interval = 5
	}
	return s.rescheduleEnabled(interval, now, "", nil)
}

// rescheduleEnabled 重排启用中提单的下一次查询时间；extra 是附加过滤条件。
func (s *Store) rescheduleEnabled(interval int, now, extra string, extraArg any) (int, error) {
	query := `SELECT awb, failure_count, COALESCE(last_checked_at, created_at)
        FROM workbench_shipments WHERE enabled = 1 ` + extra
	args := []any{}
	if extraArg != nil {
		args = append(args, extraArg)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return 0, fmt.Errorf("读取待同步排期的提单失败：%w", err)
	}
	type item struct {
		awb      string
		failures int
		base     string
	}
	var pending []item
	for rows.Next() {
		var current item
		if err := rows.Scan(&current.awb, &current.failures, &current.base); err != nil {
			_ = rows.Close()
			return 0, err
		}
		pending = append(pending, current)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	changed := 0
	for _, current := range pending {
		next := s.NextCheck(current.base, interval, current.failures)
		if _, err := s.db.Exec(`UPDATE workbench_shipments
            SET poll_interval_minutes = ?, next_check_at = ?, updated_at = ? WHERE awb = ?`,
			interval, next, now, current.awb); err != nil {
			return changed, fmt.Errorf("同步 %s 的轮询排期失败：%w", current.awb, err)
		}
		changed++
	}
	return changed, nil
}

// Counts 统计工作台数量。
func (s *Store) Counts(now string) (Counts, error) {
	today := ""
	if parsed, err := time.Parse("2006-01-02 15:04:05", now); err == nil {
		today = parsed.Format("2006-01-02")
	}
	var counts Counts
	err := s.db.QueryRow(`SELECT
        COUNT(*),
        COALESCE(SUM(CASE WHEN enabled = 1 AND landed = 0 THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN landed = 1 THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN is_split = 1 THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN last_error IS NOT NULL AND last_error <> ''
            AND COALESCE(last_error_kind, 'error') = 'error' THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN last_error IS NOT NULL AND last_error <> ''
            AND last_error_kind = 'no_data' THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN enabled = 0 THEN 1 ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN landed = 1 AND substr(COALESCE(arrival_time, ''), 1, 10) = ? THEN 1 ELSE 0 END), 0)
        FROM workbench_shipments`, today).
		Scan(&counts.Total, &counts.Active, &counts.Landed, &counts.Split, &counts.Error, &counts.NoData,
			&counts.Paused, &counts.TodayLanded)
	if err != nil {
		return counts, fmt.Errorf("统计工作台失败：%w", err)
	}
	return counts, nil
}

// ListWebhooks 返回全部 webhook。
func (s *Store) ListWebhooks() ([]Webhook, error) {
	rows, err := s.db.Query(`SELECT id, name, url, enabled, events, created_at, updated_at, last_sent_at, last_error
        FROM workbench_webhooks ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("读取 webhook 失败：%w", err)
	}
	defer rows.Close()
	var items []Webhook
	for rows.Next() {
		item, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	if items == nil {
		items = []Webhook{}
	}
	return items, rows.Err()
}

// GetWebhook 读取一个 webhook。
func (s *Store) GetWebhook(id string) (*Webhook, error) {
	row := s.db.QueryRow(`SELECT id, name, url, enabled, events, created_at, updated_at, last_sent_at, last_error
        FROM workbench_webhooks WHERE id = ?`, id)
	item, err := scanWebhook(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 webhook 失败：%w", err)
	}
	return item, nil
}

// CreateWebhook 新增 webhook。
func (s *Store) CreateWebhook(name, url string, enabled bool, events []string, now string) (*Webhook, error) {
	id := newID()
	if len(events) == 0 {
		events = []string{"split"}
	}
	_, err := s.db.Exec(`INSERT INTO workbench_webhooks
        (id, name, url, enabled, events, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		id, name, url, boolToInt(enabled), strings.Join(events, ","), now, now)
	if err != nil {
		return nil, fmt.Errorf("新增 webhook 失败：%w", err)
	}
	return s.GetWebhook(id)
}

// PatchWebhook webhook 的部分修改。
type PatchWebhook struct {
	Name    *string
	URL     *string
	Enabled *bool
	Events  *[]string
}

// UpdateWebhook 修改 webhook。
func (s *Store) UpdateWebhook(id string, patch PatchWebhook, now string) (*Webhook, error) {
	sets := make([]string, 0, 4)
	args := make([]any, 0, 5)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *patch.Name)
	}
	if patch.URL != nil {
		sets = append(sets, "url = ?")
		args = append(args, *patch.URL)
	}
	if patch.Enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*patch.Enabled))
	}
	if patch.Events != nil {
		sets = append(sets, "events = ?")
		args = append(args, strings.Join(*patch.Events, ","))
	}
	if len(sets) == 0 {
		return s.GetWebhook(id)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now, id)
	result, err := s.db.Exec(`UPDATE workbench_webhooks SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("修改 webhook 失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetWebhook(id)
}

// DeleteWebhook 删除 webhook。
func (s *Store) DeleteWebhook(id string) error {
	result, err := s.db.Exec(`DELETE FROM workbench_webhooks WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("删除 webhook 失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkWebhookSent 记录 webhook 最近发送成功。
func (s *Store) MarkWebhookSent(id, now string) {
	_, _ = s.db.Exec(`UPDATE workbench_webhooks SET last_sent_at = ?, last_error = NULL WHERE id = ?`, now, id)
}

// MarkWebhookError 记录 webhook 最近发送失败。
func (s *Store) MarkWebhookError(id, message string) {
	_, _ = s.db.Exec(`UPDATE workbench_webhooks SET last_error = ? WHERE id = ?`, message, id)
}

// WebhookStatus 统计 webhook。
func (s *Store) WebhookStatus() (WebhookStatus, error) {
	var status WebhookStatus
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN enabled = 1 THEN 1 ELSE 0 END), 0)
        FROM workbench_webhooks`).Scan(&status.Total, &status.Enabled)
	if err != nil {
		return status, fmt.Errorf("统计 webhook 失败：%w", err)
	}
	return status, nil
}

// PendingNotifications 读取待发送通知。
func (s *Store) PendingNotifications(now string, limit int) ([]Notification, error) {
	if limit < 1 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id, awb, event, webhook_id, webhook_name, fingerprint, status, attempts,
        next_attempt_at, message, screenshot_id, screenshot_error, error, created_at, sent_at
        FROM workbench_notifications
        WHERE status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at = '' OR next_attempt_at <= ?)
        ORDER BY id LIMIT ?`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("读取待发送通知失败：%w", err)
	}
	defer rows.Close()
	var items []Notification
	for rows.Next() {
		item, err := scanNotification(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, rows.Err()
}

// ListNotifications 读取通知记录。
func (s *Store) ListNotifications(limit int, awbNumber, status string) ([]Notification, error) {
	if limit < 1 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	statement := `SELECT id, awb, event, webhook_id, webhook_name, fingerprint, status, attempts,
        next_attempt_at, message, screenshot_id, screenshot_error, error, created_at, sent_at
        FROM workbench_notifications`
	conditions := make([]string, 0, 2)
	args := make([]any, 0, 3)
	if strings.TrimSpace(awbNumber) != "" {
		conditions = append(conditions, "awb = ?")
		args = append(args, awbNumber)
	}
	if strings.TrimSpace(status) != "" {
		conditions = append(conditions, "status = ?")
		args = append(args, status)
	}
	if len(conditions) > 0 {
		statement += " WHERE " + strings.Join(conditions, " AND ")
	}
	statement += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.Query(statement, args...)
	if err != nil {
		return nil, fmt.Errorf("读取通知记录失败：%w", err)
	}
	defer rows.Close()
	var items []Notification
	for rows.Next() {
		item, err := scanNotification(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	if items == nil {
		items = []Notification{}
	}
	return items, rows.Err()
}

// GetNotification 读取一条通知。
func (s *Store) GetNotification(id int64) (*Notification, error) {
	row := s.db.QueryRow(`SELECT id, awb, event, webhook_id, webhook_name, fingerprint, status, attempts,
        next_attempt_at, message, screenshot_id, screenshot_error, error, created_at, sent_at
        FROM workbench_notifications WHERE id = ?`, id)
	item, err := scanNotification(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return item, nil
}

// UpdateNotificationMessage 保存发送时构建的消息文本。
func (s *Store) UpdateNotificationMessage(id int64, message string) error {
	_, err := s.db.Exec(`UPDATE workbench_notifications SET message = ? WHERE id = ?`, message, id)
	return err
}

// SetNotificationScreenshot 绑定截图。
func (s *Store) SetNotificationScreenshot(id int64, screenshotID string) error {
	_, err := s.db.Exec(`UPDATE workbench_notifications SET screenshot_id = ?, screenshot_error = NULL WHERE id = ?`,
		screenshotID, id)
	return err
}

// SetNotificationScreenshotError 记录截图失败。
func (s *Store) SetNotificationScreenshotError(id int64, message string) error {
	_, err := s.db.Exec(`UPDATE workbench_notifications SET screenshot_error = ? WHERE id = ?`, message, id)
	return err
}

// AttachScreenshotToPending 把截图绑到该票还没发出去的通知上。
//
// 浏览器插件查完会带上自己的截图；先用它，服务器就不必再抓一次
// （插件接管的恰恰是服务器抓不到的那些站点）。
func (s *Store) AttachScreenshotToPending(awbNumber, screenshotID string) error {
	if strings.TrimSpace(screenshotID) == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE workbench_notifications SET screenshot_id = ?, screenshot_error = NULL
        WHERE awb = ? AND status = 'pending' AND (screenshot_id IS NULL OR screenshot_id = '')`,
		screenshotID, awbNumber)
	return err
}

// MarkNotificationSent 标记通知已发送。
func (s *Store) MarkNotificationSent(id int64, screenshotID *string, now string) error {
	_, err := s.db.Exec(`UPDATE workbench_notifications SET status = 'sent', sent_at = ?, error = NULL,
        screenshot_id = COALESCE(?, screenshot_id) WHERE id = ?`, now, nullStringPtr(screenshotID), id)
	return err
}

// MarkNotificationFailed 标记一次发送失败；达到 maxAttempts 后变为 failed。
func (s *Store) MarkNotificationFailed(id int64, message, nextAttempt string, attempts, maxAttempts int) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	status := "pending"
	if attempts >= maxAttempts {
		status = "failed"
	}
	_, err := s.db.Exec(`UPDATE workbench_notifications SET status = ?, attempts = ?, error = ?,
        next_attempt_at = ? WHERE id = ?`, status, attempts, message, nextAttempt, id)
	return err
}

// MarkNotificationSkipped 标记通知跳过。
func (s *Store) MarkNotificationSkipped(id int64, message string) error {
	_, err := s.db.Exec(`UPDATE workbench_notifications SET status = 'skipped', error = ? WHERE id = ?`, message, id)
	return err
}

// MarkShipmentNotified 记录提单最近一次通知时间。
func (s *Store) MarkShipmentNotified(awb, now string) {
	_, _ = s.db.Exec(`UPDATE workbench_shipments SET last_notified_at = ? WHERE awb = ?`, now, awb)
}

// StopAutoReason 分批提单自动停止跟踪的原因文案。
const StopAutoReason = "分批全部落地并已通知，自动停止跟踪"

// StopSingleReason 非分批提单自动停止跟踪的原因文案。
const StopSingleReason = "航司信息已获取并实际落地，自动停止跟踪"

// autoStopBatchActual 每个批次都成功、都有落地时间、且落地类型都是「实际」。
// 工作台的 landed 标记只看成功行，这里再按批次复核一遍，避免历史脏数据漏判。
const autoStopBatchActual = `NOT EXISTS (SELECT 1 FROM workbench_batches b
                      WHERE b.awb = workbench_shipments.awb
                        AND (b.ok = 0
                             OR b.arrival_time IS NULL OR b.arrival_time = ''
                             OR b.arrival_kind IS NULL OR b.arrival_kind <> '实际'))`

// autoStopSplitWhere 分批票的停止条件：每批都实际落地，且已经成功通知过。
const autoStopSplitWhere = `enabled = 1
      AND auto_stop_off = 0
      AND is_split = 1
      AND landed = 1
      AND batch_count >= 2
      AND EXISTS (SELECT 1 FROM workbench_notifications n
                  WHERE n.awb = workbench_shipments.awb AND n.status = 'sent')
      AND ` + autoStopBatchActual

// autoStopSingleWhere 非分批票的停止条件：航司信息已经拿到、且实际落地即可。
// 非分批票本来就不发通知，所以这里不要求通知记录。
const autoStopSingleWhere = `enabled = 1
      AND auto_stop_off = 0
      AND is_split = 0
      AND landed = 1
      AND batch_count >= 1
      AND ` + autoStopBatchActual

// autoStopWhere 自动停止的条件：分批票与整票各一套，命中任一套即停。
const autoStopWhere = `(` + autoStopSplitWhere + `)
      OR (` + autoStopSingleWhere + `)`

// AutoStopIfComplete 一票拿到完整结果、且满足停止条件时，停止后续跟踪。
//
// 分批票：所有批次都成功、都有落地时间、落地类型都是「实际」，且已经成功通知过；
// 非分批票：成功拿到结果、且实际落地即可，不要求通知。
// 返回是否真的停了（false 表示还没到停的条件）。
func (s *Store) AutoStopIfComplete(awb, now string) (bool, error) {
	result, err := s.db.Exec(`UPDATE workbench_shipments
        SET enabled = 0, next_check_at = NULL, stopped_at = ?,
            stop_reason = CASE WHEN is_split = 1 THEN ? ELSE ? END, updated_at = ?
        WHERE awb = ? AND (`+autoStopWhere+`)`,
		now, StopAutoReason, StopSingleReason, now, awb)
	if err != nil {
		return false, fmt.Errorf("停止跟踪失败：%w", err)
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

// AutoStopCompleted 把所有已经满足停止条件的提单一次性停掉，返回被停的提单号。
//
// 服务启动时跑一次、每轮轮询前再跑一次：这样「已经落地（分批还要已通知）、数据也
// 不会再变」的历史提单不必等下一次通知或下一轮查询就能停。
func (s *Store) AutoStopCompleted(now string) ([]string, error) {
	rows, err := s.db.Query(`SELECT awb FROM workbench_shipments WHERE ` + autoStopWhere)
	if err != nil {
		return nil, fmt.Errorf("读取可停止的跟踪失败：%w", err)
	}
	candidates := make([]string, 0, 4)
	for rows.Next() {
		var awb string
		if err := rows.Scan(&awb); err != nil {
			_ = rows.Close()
			return nil, err
		}
		candidates = append(candidates, awb)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	stopped := make([]string, 0, len(candidates))
	for _, awb := range candidates {
		ok, err := s.AutoStopIfComplete(awb, now)
		if err != nil {
			return stopped, err
		}
		if ok {
			stopped = append(stopped, awb)
		}
	}
	return stopped, nil
}

// CountPending 待发送通知数量。
func (s *Store) CountPending() (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM workbench_notifications WHERE status = 'pending'`).Scan(&count)
	return count, err
}

// InsertScreenshot 保存截图元数据。
func (s *Store) InsertScreenshot(item Screenshot) error {
	_, err := s.db.Exec(`INSERT INTO workbench_screenshots
        (id, awb, path, content_type, width, height, bytes, created_at, error)
        VALUES (?,?,?,?,?,?,?,?,?)`,
		item.ID, item.AWB, item.Path, item.ContentType, item.Width, item.Height, item.Bytes,
		item.CreatedAt, nullStringPtr(item.Error))
	return err
}

// GetScreenshot 读取截图元数据。
func (s *Store) GetScreenshot(id string) (*Screenshot, error) {
	row := s.db.QueryRow(`SELECT id, awb, path, content_type, width, height, bytes, created_at, error
        FROM workbench_screenshots WHERE id = ?`, id)
	item, err := scanScreenshot(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取截图失败：%w", err)
	}
	return item, nil
}

// ListScreenshots 读取某提单最近截图。
func (s *Store) ListScreenshots(awb string, limit int) ([]Screenshot, error) {
	if limit < 1 {
		limit = 3
	}
	rows, err := s.db.Query(`SELECT id, awb, path, content_type, width, height, bytes, created_at, error
        FROM workbench_screenshots WHERE awb = ? ORDER BY created_at DESC LIMIT ?`, awb, limit)
	if err != nil {
		return nil, fmt.Errorf("读取截图失败：%w", err)
	}
	defer rows.Close()
	var items []Screenshot
	for rows.Next() {
		item, err := scanScreenshot(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	if items == nil {
		items = []Screenshot{}
	}
	return items, rows.Err()
}

// ScreenshotsToCleanup 返回超过保留数量的截图（按时间倒序保留最新 keep 条）。
func (s *Store) ScreenshotsToCleanup(awb string, keep int) ([]Screenshot, error) {
	if keep < 1 {
		keep = 3
	}
	rows, err := s.db.Query(`SELECT id, awb, path, content_type, width, height, bytes, created_at, error
        FROM workbench_screenshots WHERE awb = ? ORDER BY created_at DESC LIMIT -1 OFFSET ?`, awb, keep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Screenshot
	for rows.Next() {
		item, err := scanScreenshot(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, rows.Err()
}

// OldScreenshots 返回超过保留天数的截图。
func (s *Store) OldScreenshots(before string) ([]Screenshot, error) {
	rows, err := s.db.Query(`SELECT id, awb, path, content_type, width, height, bytes, created_at, error
        FROM workbench_screenshots WHERE created_at < ?`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Screenshot
	for rows.Next() {
		item, err := scanScreenshot(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, rows.Err()
}

// DeleteScreenshot 删除截图记录（文件由调用方删除）。
func (s *Store) DeleteScreenshot(id string) error {
	_, err := s.db.Exec(`DELETE FROM workbench_screenshots WHERE id = ?`, id)
	return err
}

// CleanupNotifications 删除过期/超量通知记录。
func (s *Store) CleanupNotifications(before string, keep int) error {
	if keep < 100 {
		keep = 100
	}
	if _, err := s.db.Exec(`DELETE FROM workbench_notifications WHERE created_at < ?`, before); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM workbench_notifications WHERE id NOT IN (
        SELECT id FROM workbench_notifications ORDER BY id DESC LIMIT ?)`, keep)
	return err
}

// ---------------- 内部辅助 ----------------

func scanShipment(scanner interface{ Scan(dest ...any) error }) (*Shipment, error) {
	var (
		item         Shipment
		note         sql.NullString
		enabled      int
		lastChecked  sql.NullString
		lastSuccess  sql.NullString
		nextCheck    sql.NullString
		lastError    sql.NullString
		lastErrKind  sql.NullString
		airlineCode  sql.NullString
		airlineName  sql.NullString
		status       sql.NullString
		arrivalTime  sql.NullString
		arrivalKind  sql.NullString
		pieces       sql.NullInt64
		isSplit      int
		landed       int
		sourceURL    sql.NullString
		lastNotified sql.NullString
		stoppedAt    sql.NullString
		stopReason   sql.NullString
		autoStopOff  int
	)
	err := scanner.Scan(
		&item.AWB, &note, &item.Source, &enabled, &item.PollIntervalMinutes, &item.CreatedAt, &item.UpdatedAt,
		&lastChecked, &lastSuccess, &nextCheck, &lastError, &lastErrKind, &item.FailureCount,
		&airlineCode, &airlineName, &status, &arrivalTime, &arrivalKind, &pieces,
		&item.BatchCount, &isSplit, &landed, &sourceURL, &lastNotified, &stoppedAt, &stopReason, &autoStopOff,
	)
	if err != nil {
		return nil, err
	}
	item.Note = nullableString(note)
	item.Enabled = enabled != 0
	item.LastCheckedAt = nullableString(lastChecked)
	item.LastSuccessAt = nullableString(lastSuccess)
	item.NextCheckAt = nullableString(nextCheck)
	item.LastError = nullableString(lastError)
	item.LastErrorKind = nullableString(lastErrKind)
	item.AirlineCode = nullableString(airlineCode)
	item.AirlineName = nullableString(airlineName)
	item.Status = nullableString(status)
	item.ArrivalTime = nullableString(arrivalTime)
	item.ArrivalKind = nullableString(arrivalKind)
	item.Pieces = nullableInt(pieces)
	item.IsSplit = isSplit != 0
	item.Landed = landed != 0
	item.SourceURL = nullableString(sourceURL)
	item.LastNotifiedAt = nullableString(lastNotified)
	item.StoppedAt = nullableString(stoppedAt)
	item.StopReason = nullableString(stopReason)
	item.Batches = []Batch{}
	return &item, nil
}

func (s *Store) loadBatches(awbs []string) (map[string][]Batch, error) {
	result := map[string][]Batch{}
	if len(awbs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(awbs))
	args := make([]any, len(awbs))
	for index, awb := range awbs {
		placeholders[index] = "?"
		args[index] = awb
	}
	rows, err := s.db.Query(`SELECT awb, position, batch_label, flight_no, origin, destination, pieces,
        departure_time, arrival_time, arrival_kind, status, source_url, fetched_at, ok, error, raw_excerpt, milestones_json
        FROM workbench_batches WHERE awb IN (`+strings.Join(placeholders, ",")+`) ORDER BY awb, position`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取批次失败：%w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			awb         string
			item        Batch
			batchLabel  sql.NullString
			flightNo    sql.NullString
			origin      sql.NullString
			destination sql.NullString
			pieces      sql.NullInt64
			departure   sql.NullString
			arrival     sql.NullString
			arrivalKind sql.NullString
			status      sql.NullString
			sourceURL   sql.NullString
			ok          int
			errorText   sql.NullString
			rawExcerpt  sql.NullString
			milestones  sql.NullString
		)
		if err := rows.Scan(&awb, &item.Position, &batchLabel, &flightNo, &origin, &destination, &pieces,
			&departure, &arrival, &arrivalKind, &status, &sourceURL, &item.FetchedAt, &ok, &errorText,
			&rawExcerpt, &milestones); err != nil {
			return nil, fmt.Errorf("读取批次失败：%w", err)
		}
		item.BatchLabel = nullableString(batchLabel)
		item.FlightNo = nullableString(flightNo)
		item.Origin = nullableString(origin)
		item.Destination = nullableString(destination)
		item.Pieces = nullableInt(pieces)
		item.DepartureTime = nullableString(departure)
		item.ArrivalTime = nullableString(arrival)
		item.ArrivalKind = nullableString(arrivalKind)
		item.Status = nullableString(status)
		item.SourceURL = nullableString(sourceURL)
		item.OK = ok != 0
		item.Error = nullableString(errorText)
		item.RawExcerpt = nullableString(rawExcerpt)
		if milestones.Valid && milestones.String != "" {
			_ = json.Unmarshal([]byte(milestones.String), &item.Milestones)
		}
		result[awb] = append(result[awb], item)
	}
	return result, rows.Err()
}

func scanWebhook(scanner interface{ Scan(dest ...any) error }) (*Webhook, error) {
	var (
		item      Webhook
		enabled   int
		events    string
		lastSent  sql.NullString
		lastError sql.NullString
	)
	err := scanner.Scan(&item.ID, &item.Name, &item.URL, &enabled, &events, &item.CreatedAt, &item.UpdatedAt,
		&lastSent, &lastError)
	if err != nil {
		return nil, err
	}
	item.Enabled = enabled != 0
	item.Events = splitEvents(events)
	item.LastSentAt = nullableString(lastSent)
	item.LastError = nullableString(lastError)
	return &item, nil
}

func scanNotification(scanner interface{ Scan(dest ...any) error }) (*Notification, error) {
	var (
		item            Notification
		webhookID       sql.NullString
		webhookName     sql.NullString
		fingerprint     sql.NullString
		nextAttempt     sql.NullString
		message         sql.NullString
		screenshotID    sql.NullString
		screenshotError sql.NullString
		errorText       sql.NullString
		sentAt          sql.NullString
	)
	err := scanner.Scan(&item.ID, &item.AWB, &item.Event, &webhookID, &webhookName, &fingerprint,
		&item.Status, &item.Attempts, &nextAttempt, &message, &screenshotID, &screenshotError,
		&errorText, &item.CreatedAt, &sentAt)
	if err != nil {
		return nil, err
	}
	item.WebhookID = nullableString(webhookID)
	item.WebhookName = nullableString(webhookName)
	item.Fingerprint = nullableString(fingerprint)
	item.Message = nullableString(message)
	item.ScreenshotID = nullableString(screenshotID)
	item.ScreenshotError = nullableString(screenshotError)
	item.Error = nullableString(errorText)
	item.SentAt = nullableString(sentAt)
	return &item, nil
}

func scanScreenshot(scanner interface{ Scan(dest ...any) error }) (*Screenshot, error) {
	var (
		item     Screenshot
		path     string
		errorMsg sql.NullString
	)
	err := scanner.Scan(&item.ID, &item.AWB, &path, &item.ContentType, &item.Width, &item.Height,
		&item.Bytes, &item.CreatedAt, &errorMsg)
	if err != nil {
		return nil, err
	}
	item.Path = path
	item.Error = nullableString(errorMsg)
	return &item, nil
}

func buildWhere(filter ListFilter) (string, []any) {
	conditions := make([]string, 0, 2)
	args := make([]any, 0, 5)
	if query := strings.TrimSpace(filter.Query); query != "" {
		pattern := "%" + escapeLike(query) + "%"
		conditions = append(conditions, `(awb LIKE ? ESCAPE '\' OR IFNULL(note,'') LIKE ? ESCAPE '\'
            OR IFNULL(airline_name,'') LIKE ? ESCAPE '\'
            OR EXISTS (SELECT 1 FROM workbench_batches b WHERE b.awb = workbench_shipments.awb
                       AND IFNULL(b.flight_no,'') LIKE ? ESCAPE '\'))`)
		args = append(args, pattern, pattern, pattern, pattern)
	}
	switch strings.ToLower(strings.TrimSpace(filter.Status)) {
	case "active":
		conditions = append(conditions, "enabled = 1 AND landed = 0")
	case "landed":
		conditions = append(conditions, "landed = 1")
	case "split":
		conditions = append(conditions, "is_split = 1")
	case "error":
		conditions = append(conditions, "last_error IS NOT NULL AND last_error <> '' AND COALESCE(last_error_kind, 'error') = 'error'")
	case "no_data":
		conditions = append(conditions, "last_error IS NOT NULL AND last_error <> '' AND last_error_kind = 'no_data'")
	case "paused":
		conditions = append(conditions, "enabled = 0")
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

func orderBy(sortKey string) string {
	switch strings.ToLower(strings.TrimSpace(sortKey)) {
	case "arrival":
		return "CASE WHEN arrival_time IS NULL OR arrival_time = '' THEN 1 ELSE 0 END, arrival_time ASC, awb ASC"
	case "awb":
		return "awb ASC"
	default:
		return "updated_at DESC, awb ASC"
	}
}

// EnqueueManualNotification 手动补发某事件的通知（允许重复发送），有最新截图就带上。
func (s *Store) EnqueueManualNotification(awb, event, screenshotID, now string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	fingerprint := "manual-" + now + "-" + event + "-" + newID()
	queued, err := enqueueNotifications(tx, awb, event, fingerprint, now)
	if err != nil {
		return 0, err
	}
	if queued > 0 && strings.TrimSpace(screenshotID) != "" {
		if _, err := tx.Exec(`UPDATE workbench_notifications SET screenshot_id = ?
            WHERE awb = ? AND event = ? AND fingerprint = ? AND status = 'pending'`,
			screenshotID, awb, event, fingerprint); err != nil {
			return 0, fmt.Errorf("关联截图失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("提交通知失败：%w", err)
	}
	return queued, nil
}

func enqueueNotifications(tx *sql.Tx, awb, event, fingerprint, now string) (int, error) {
	rows, err := tx.Query(`SELECT id, name, events FROM workbench_webhooks WHERE enabled = 1 ORDER BY created_at`)
	if err != nil {
		return 0, fmt.Errorf("读取 webhook 失败：%w", err)
	}
	type candidate struct {
		id     string
		name   string
		events []string
	}
	var candidates []candidate
	for rows.Next() {
		var id, name, events string
		if err := rows.Scan(&id, &name, &events); err != nil {
			_ = rows.Close()
			return 0, err
		}
		candidates = append(candidates, candidate{id: id, name: name, events: splitEvents(events)})
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	queued := 0
	for _, item := range candidates {
		matched := false
		for _, subscribed := range item.events {
			if subscribed == event {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO workbench_notifications
            (awb, event, webhook_id, webhook_name, fingerprint, status, attempts, next_attempt_at, created_at)
            VALUES (?,?,?,?,?,'pending',0,?,?)`, awb, event, item.id, item.name, fingerprint, now, now)
		if err != nil {
			return queued, fmt.Errorf("写入通知队列失败：%w", err)
		}
		if affected, _ := result.RowsAffected(); affected > 0 {
			queued++
		}
	}
	return queued, nil
}

type resultSummary struct {
	okCount     int
	failCount   int
	// failNoData / failError 把失败再分一层：只有全部失败都是「航司暂无数据」时，
	// 这票才算「暂无数据」，否则按查询失败处理。
	failNoData  int
	failError   int
	airlineCode string
	airlineName string
	status      string
	arrivalTime string
	arrivalKind string
	pieces      *int
	isSplit     bool
	landed      bool
	sourceURL   string
	firstError  string
}

func summarizeResults(results []model.Result) resultSummary {
	var summary resultSummary
	hasBatchLabel := false
	allActual := true
	piecesTotal := 0
	hasPieces := false
	// 落地时间的展示口径：整票都没实际落地时，显示最新的预计（其次计划），
	// 而不是把时间留空；有实际落地时仍以实际为准。
	var latestAny, latestActual arrivalPoint
	for _, result := range results {
		if !result.OK {
			summary.failCount++
			if result.NoData {
				summary.failNoData++
			} else {
				summary.failError++
			}
			if summary.firstError == "" {
				summary.firstError = textOf(result.Error)
			}
			continue
		}
		summary.okCount++
		if summary.airlineCode == "" {
			summary.airlineCode = result.AirlineCode
		}
		if summary.airlineName == "" {
			summary.airlineName = result.AirlineName
		}
		if status := textOf(result.Status); status != "" {
			summary.status = status
		}
		kind := textOf(result.ArrivalKind)
		if arrival := textOf(result.ArrivalTime); arrival != "" {
			// 同一票取最晚的那个时间；时间和类型必须来自同一行，避免「实际」配预计时间。
			if arrival > latestAny.time {
				latestAny = arrivalPoint{time: arrival, kind: kind}
			}
			if kind == "实际" && arrival > latestActual.time {
				latestActual = arrivalPoint{time: arrival, kind: kind}
			}
		}
		if result.BatchLabel != nil && strings.TrimSpace(*result.BatchLabel) != "" {
			hasBatchLabel = true
		}
		if result.Pieces != nil {
			piecesTotal += *result.Pieces
			hasPieces = true
		}
		if kind != "实际" {
			allActual = false
		}
		if summary.sourceURL == "" {
			summary.sourceURL = textOf(result.SourceURL)
		}
	}
	if hasPieces {
		summary.pieces = &piecesTotal
	}
	summary.isSplit = summary.okCount >= 2 && hasBatchLabel
	summary.landed = summary.okCount > 0 && allActual
	if summary.landed && latestActual.time != "" {
		summary.arrivalTime = latestActual.time
		summary.arrivalKind = "实际"
	} else {
		// 没有全部实际落地：取最晚的已知落地时间（通常是剩余批次/整票的预计落地时间）。
		summary.arrivalTime = latestAny.time
		summary.arrivalKind = latestAny.kind
	}
	if summary.firstError == "" {
		summary.firstError = "查询失败"
	}
	return summary
}

// arrivalPoint 一条结果里的落地时间与口径（必须成对使用）。
type arrivalPoint struct {
	time string
	kind string
}

func resultFingerprint(results []model.Result) string {
	parts := make([]string, 0, len(results)+1)
	for _, result := range results {
		if !result.OK {
			continue
		}
		parts = append(parts, strings.Join([]string{
			textOf(result.BatchLabel),
			textOfInt(result.Pieces),
			textOf(result.FlightNo),
			textOf(result.ArrivalTime),
			textOf(result.ArrivalKind),
			textOf(result.Status),
		}, "|"))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, ";")))
	return hex.EncodeToString(sum[:])
}

// autoStoppedRecently 是否为「自动停止且停了不久」：自动停止会写 stopped_at
// 且 auto_stop_off 保持 0；手动停用不会满足这两条。窗口 24 小时。
func autoStoppedRecently(stoppedAt sql.NullString, autoStopOff int, now string) bool {
	if autoStopOff != 0 || !stoppedAt.Valid || strings.TrimSpace(stoppedAt.String) == "" {
		return false
	}
	stopped, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(stoppedAt.String), time.Local)
	if err != nil {
		return false
	}
	current, err := time.ParseInLocation("2006-01-02 15:04:05", now, time.Local)
	if err != nil {
		current = time.Now()
	}
	return current.Sub(stopped) >= 0 && current.Sub(stopped) <= 24*time.Hour
}

// logStoppedSplit 记一条兜底通知的日志，便于排查「停了之后才冒出来的批次」。
func logStoppedSplit(awb string, added int) {
	log.Printf("[通知] %s 自动停止后发现新增 %d 批，已补发分批通知", awb, added)
}

func nextCheckWithPolicy(now string, interval, failures int, policy RuntimePolicy) string {
	if interval < 5 {
		interval = 5
	}
	if failures > 0 && policy.BackoffMaxFailures > 0 && policy.BackoffFactor > 1 {
		power := failures
		if power > policy.BackoffMaxFailures {
			power = policy.BackoffMaxFailures
		}
		delay := float64(interval) * math.Pow(policy.BackoffFactor, float64(power))
		if limit := float64(policy.BackoffMaxMinutes); delay > limit {
			delay = limit
		}
		interval = int(math.Round(delay))
	}
	parsed, err := time.Parse("2006-01-02 15:04:05", now)
	if err != nil {
		parsed = time.Now()
	}
	return parsed.Add(time.Duration(interval) * time.Minute).Format("2006-01-02 15:04:05")
}

// NextCheck 按当前生效策略计算下次检查时间（失败时按退避倍数放大并封顶）。
func (s *Store) NextCheck(now string, interval, failures int) string {
	return nextCheckWithPolicy(now, interval, failures, s.CurrentPolicy())
}

func splitEvents(raw string) []string {
	parts := strings.Split(raw, ",")
	events := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			events = append(events, trimmed)
		}
	}
	if len(events) == 0 {
		events = []string{"split"}
	}
	return events
}

func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}

func textOf(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func textOfInt(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

func nullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func nullableInt(value sql.NullInt64) *int {
	if !value.Valid {
		return nil
	}
	converted := int(value.Int64)
	return &converted
}

func nullStringPtr(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullIntPtr(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func newID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return time.Now().Format("150405.000000")
	}
	return hex.EncodeToString(buffer)
}
