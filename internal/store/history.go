// Package store 负责查询历史的 SQLite 持久化，对应 Python 版 app/db.py。
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 的 SQLite 驱动，免 CGO

	"arrivaltracker/internal/model"
)

const schema = `
CREATE TABLE IF NOT EXISTS results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id TEXT,
    seq INTEGER,
    raw_input TEXT,
    awb TEXT NOT NULL,
    batch_label TEXT,
    airline_code TEXT,
    airline_name TEXT,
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
    no_data INTEGER NOT NULL DEFAULT 0,
    error TEXT,
    duration_ms INTEGER,
    raw_excerpt TEXT
);
CREATE INDEX IF NOT EXISTS idx_results_awb ON results(awb);
CREATE INDEX IF NOT EXISTS idx_results_fetched_at ON results(fetched_at DESC);
`

// migrations 旧库需要补的列（列名 -> 类型）。
var migrations = []struct {
	name       string
	columnType string
}{
	{"batch_label", "TEXT"},
	{"pieces", "INTEGER"},
	{"arrival_kind", "TEXT"},
	// no_data 区分「航司暂无数据」与真正的查询失败。
	{"no_data", "INTEGER NOT NULL DEFAULT 0"},
}

// History 查询历史。
type History struct {
	path string
	db   *sql.DB
}

// Open 打开（或创建）历史库并完成建表与迁移。
func Open(path string) (*History, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, fmt.Errorf("历史库路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}

	dsn := "file:" + filepath.ToSlash(cleaned) +
		"?_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开历史库失败：%w", err)
	}
	database.SetMaxOpenConns(4)
	database.SetMaxIdleConns(4)
	database.SetConnMaxLifetime(time.Hour)

	history := &History{path: cleaned, db: database}
	if err := history.init(); err != nil {
		_ = database.Close()
		return nil, err
	}
	return history, nil
}

func (h *History) init() error {
	if _, err := h.db.Exec(schema); err != nil {
		return fmt.Errorf("初始化历史库失败：%w", err)
	}
	return h.migrate()
}

// migrate 给旧版本数据库补新增列，避免升级后读历史报错。
func (h *History) migrate() error {
	existing, err := h.columns()
	if err != nil {
		return err
	}
	for _, migration := range migrations {
		if existing[migration.name] {
			continue
		}
		statement := fmt.Sprintf("ALTER TABLE results ADD COLUMN %s %s", migration.name, migration.columnType)
		if _, err := h.db.Exec(statement); err != nil {
			return fmt.Errorf("迁移历史库失败（%s）：%w", migration.name, err)
		}
	}
	return nil
}

func (h *History) columns() (map[string]bool, error) {
	rows, err := h.db.Query("PRAGMA table_info(results)")
	if err != nil {
		return nil, fmt.Errorf("读取历史库结构失败：%w", err)
	}
	defer rows.Close()

	names := map[string]bool{}
	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultVal, &primaryKey); err != nil {
			return nil, fmt.Errorf("读取历史库结构失败：%w", err)
		}
		names[name] = true
	}
	return names, rows.Err()
}

// Close 关闭数据库。
func (h *History) Close() error {
	if h.db == nil {
		return nil
	}
	return h.db.Close()
}

// Path 历史库文件路径。
func (h *History) Path() string { return h.path }

// Save 批量写入查询结果。
func (h *History) Save(results []model.Result, batchID *string) error {
	if len(results) == 0 {
		return nil
	}
	statement, err := h.db.Prepare(`INSERT INTO results (
		batch_id, seq, raw_input, awb, batch_label, airline_code, airline_name, flight_no,
		origin, destination, pieces, departure_time, arrival_time, arrival_kind, status,
		source_url, fetched_at, ok, no_data, error, duration_ms, raw_excerpt
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("准备写入历史失败：%w", err)
	}
	defer statement.Close()

	for _, result := range results {
		if _, err := statement.Exec(
			nullStringPtr(batchID),
			nullIntPtr(result.Seq),
			nullStringPtr(result.RawInput),
			result.AWB,
			nullStringPtr(result.BatchLabel),
			result.AirlineCode,
			result.AirlineName,
			nullStringPtr(result.FlightNo),
			nullStringPtr(result.Origin),
			nullStringPtr(result.Destination),
			nullIntPtr(result.Pieces),
			nullStringPtr(result.DepartureTime),
			nullStringPtr(result.ArrivalTime),
			nullStringPtr(result.ArrivalKind),
			nullStringPtr(result.Status),
			nullStringPtr(result.SourceURL),
			result.FetchedAt,
			boolToInt(result.OK),
			boolToInt(result.NoData),
			nullStringPtr(result.Error),
			nullIntPtr(result.DurationMs),
			nullStringPtr(result.RawExcerpt),
		); err != nil {
			return fmt.Errorf("写入历史失败：%w", err)
		}
	}
	return nil
}

// List 读取最近的历史记录，可按运单号过滤。
func (h *History) List(limit int, awbNumber string) ([]map[string]any, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}

	statement := `SELECT id, batch_id, seq, raw_input, awb, batch_label, airline_code,
		airline_name, flight_no, origin, destination, pieces, departure_time, arrival_time,
		arrival_kind, status, source_url, fetched_at, ok, no_data, error, duration_ms, raw_excerpt
		FROM results`
	args := make([]any, 0, 2)
	if strings.TrimSpace(awbNumber) != "" {
		statement += " WHERE awb = ?"
		args = append(args, awbNumber)
	}
	statement += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := h.db.Query(statement, args...)
	if err != nil {
		return nil, fmt.Errorf("读取历史失败：%w", err)
	}
	defer rows.Close()

	items := make([]map[string]any, 0, limit)
	for rows.Next() {
		var (
			id            int64
			batchID       sql.NullString
			seq           sql.NullInt64
			rawInput      sql.NullString
			awbValue      string
			batchLabel    sql.NullString
			airlineCode   sql.NullString
			airlineName   sql.NullString
			flightNo      sql.NullString
			origin        sql.NullString
			destination   sql.NullString
			pieces        sql.NullInt64
			departureTime sql.NullString
			arrivalTime   sql.NullString
			arrivalKind   sql.NullString
			status        sql.NullString
			sourceURL     sql.NullString
			fetchedAt     string
			ok            int64
			noData        int64
			errorText     sql.NullString
			durationMs    sql.NullInt64
			rawExcerpt    sql.NullString
		)
		if err := rows.Scan(
			&id, &batchID, &seq, &rawInput, &awbValue, &batchLabel, &airlineCode,
			&airlineName, &flightNo, &origin, &destination, &pieces, &departureTime,
			&arrivalTime, &arrivalKind, &status, &sourceURL, &fetchedAt, &ok, &noData,
			&errorText, &durationMs, &rawExcerpt,
		); err != nil {
			return nil, fmt.Errorf("读取历史失败：%w", err)
		}
		items = append(items, map[string]any{
			"id":             id,
			"batch_id":       nilableString(batchID),
			"seq":            nilableInt(seq),
			"raw_input":      nilableString(rawInput),
			"awb":            awbValue,
			"batch_label":    nilableString(batchLabel),
			"airline_code":   nilableString(airlineCode),
			"airline_name":   nilableString(airlineName),
			"flight_no":      nilableString(flightNo),
			"origin":         nilableString(origin),
			"destination":    nilableString(destination),
			"pieces":         nilableInt(pieces),
			"departure_time": nilableString(departureTime),
			"arrival_time":   nilableString(arrivalTime),
			"arrival_kind":   nilableString(arrivalKind),
			"status":         nilableString(status),
			"source_url":     nilableString(sourceURL),
			"fetched_at":     fetchedAt,
			"ok":             ok != 0,
			"no_data":        noData != 0,
			"error":          nilableString(errorText),
			"duration_ms":    nilableInt(durationMs),
			"raw_excerpt":    nilableString(rawExcerpt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取历史失败：%w", err)
	}
	return items, nil
}

// Clear 清空历史。
func (h *History) Clear() error {
	if _, err := h.db.Exec("DELETE FROM results"); err != nil {
		return fmt.Errorf("清空历史失败：%w", err)
	}
	return nil
}

// NowText 当前时间文本，格式与 Python 版一致。
func NowText() string {
	return time.Now().Format("2006-01-02 15:04:05")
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

func nilableString(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

func nilableInt(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return value.Int64
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
