package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"arrivaltracker/internal/model"
)

// 升级前的旧表结构（没有 batch_label / pieces / arrival_kind）。
const oldSchema = `
CREATE TABLE results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id TEXT,
    seq INTEGER,
    raw_input TEXT,
    awb TEXT NOT NULL,
    airline_code TEXT,
    airline_name TEXT,
    flight_no TEXT,
    origin TEXT,
    destination TEXT,
    departure_time TEXT,
    arrival_time TEXT,
    status TEXT,
    source_url TEXT,
    fetched_at TEXT NOT NULL,
    ok INTEGER NOT NULL DEFAULT 0,
    error TEXT,
    duration_ms INTEGER,
    raw_excerpt TEXT
);
`

func columnsOf(t *testing.T, path string) map[string]bool {
	t.Helper()
	database, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("打开数据库失败：%v", err)
	}
	defer func() { _ = database.Close() }()

	rows, err := database.Query("PRAGMA table_info(results)")
	if err != nil {
		t.Fatalf("读取表结构失败：%v", err)
	}
	defer func() { _ = rows.Close() }()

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
			t.Fatalf("读取表结构失败：%v", err)
		}
		names[name] = true
	}
	return names
}

func TestInitMigratesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")

	database, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("创建旧库失败：%v", err)
	}
	if _, err := database.Exec(oldSchema); err != nil {
		t.Fatalf("建旧表失败：%v", err)
	}
	if _, err := database.Exec(
		"INSERT INTO results (awb, fetched_at, ok) VALUES ('180-1', '2026-11-01 10:00:00', 1)",
	); err != nil {
		t.Fatalf("写入旧数据失败：%v", err)
	}
	_ = database.Close()

	history, err := Open(path)
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	defer func() { _ = history.Close() }()

	columns := columnsOf(t, path)
	for _, column := range []string{"batch_label", "pieces", "arrival_kind"} {
		if !columns[column] {
			t.Fatalf("迁移后缺少列 %s", column)
		}
	}

	items, err := history.List(10, "")
	if err != nil {
		t.Fatalf("读取历史失败：%v", err)
	}
	if len(items) != 1 {
		t.Fatalf("历史条数 = %d", len(items))
	}
	if items[0]["awb"] != "180-1" {
		t.Fatalf("awb = %v", items[0]["awb"])
	}
	if items[0]["arrival_kind"] != nil {
		t.Fatalf("旧数据 arrival_kind 应为 null，实际 %v", items[0]["arrival_kind"])
	}
}

func TestInitIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	first, err := Open(path)
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	_ = first.Close()

	second, err := Open(path)
	if err != nil {
		t.Fatalf("二次初始化失败：%v", err)
	}
	defer func() { _ = second.Close() }()

	columns := columnsOf(t, path)
	for _, column := range []string{"batch_label", "pieces", "arrival_kind"} {
		if !columns[column] {
			t.Fatalf("缺少列 %s", column)
		}
	}
}

func TestSaveAndListRoundtrip(t *testing.T) {
	history, err := Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	defer func() { _ = history.Close() }()

	batchID := "job-1"
	result := model.Result{
		AWB:           "180-65685314",
		BatchLabel:    model.Str("1/2"),
		AirlineCode:   "180",
		AirlineName:   "大韩航空货运",
		FlightNo:      model.Str("KE8314/KE0077"),
		Origin:        model.Str("HKG"),
		Destination:   model.Str("YYZ"),
		Pieces:        model.Int(41),
		DepartureTime: model.Str("2026-11-11 17:24"),
		ArrivalTime:   model.Str("2026-11-12 09:19"),
		ArrivalKind:   model.Str("实际"),
		Status:        model.Str("已通知收货人"),
		FetchedAt:     "2026-11-13 16:00:00",
		OK:            true,
	}
	if err := history.Save([]model.Result{result}, &batchID); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	items, err := history.List(1, "")
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if len(items) != 1 {
		t.Fatalf("记录数 = %d", len(items))
	}
	item := items[0]
	if item["batch_label"] != "1/2" {
		t.Errorf("batch_label = %v", item["batch_label"])
	}
	if item["pieces"] != int64(41) {
		t.Errorf("pieces = %v", item["pieces"])
	}
	if item["arrival_kind"] != "实际" {
		t.Errorf("arrival_kind = %v", item["arrival_kind"])
	}
	if item["ok"] != true {
		t.Errorf("ok = %v", item["ok"])
	}
	if item["batch_id"] != "job-1" {
		t.Errorf("batch_id = %v", item["batch_id"])
	}
}

func TestListFilterByAWB(t *testing.T) {
	history, err := Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	defer func() { _ = history.Close() }()

	base := model.Result{FetchedAt: "2026-11-13 16:00:00", OK: true}
	first := base
	first.AWB = "180-11111111"
	second := base
	second.AWB = "180-22222222"
	if err := history.Save([]model.Result{first, second}, nil); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	items, err := history.List(10, "180-11111111")
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if len(items) != 1 || items[0]["awb"] != "180-11111111" {
		t.Fatalf("过滤结果不对：%v", items)
	}
}

func TestListOrdersByIDDesc(t *testing.T) {
	history, err := Open(filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	defer func() { _ = history.Close() }()

	for _, awbNumber := range []string{"180-00000001", "180-00000002"} {
		result := model.Result{AWB: awbNumber, FetchedAt: "2026-11-13 16:00:00", OK: true}
		if err := history.Save([]model.Result{result}, nil); err != nil {
			t.Fatalf("写入失败：%v", err)
		}
	}
	items, _ := history.List(10, "")
	if items[0]["awb"] != "180-00000002" {
		t.Fatalf("应按 id 倒序，实际首条 %v", items[0]["awb"])
	}
}

func TestClear(t *testing.T) {
	history, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	defer func() { _ = history.Close() }()

	if err := history.Save([]model.Result{{AWB: "180-1", FetchedAt: "2026-11-13 16:00:00"}}, nil); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	if err := history.Clear(); err != nil {
		t.Fatalf("清空失败：%v", err)
	}
	items, _ := history.List(10, "")
	if len(items) != 0 {
		t.Fatalf("清空后仍有 %d 条", len(items))
	}
}
