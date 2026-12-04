package workbench

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestMigrateAddsStopColumns 旧库（没有 stopped_at/stop_reason）打开时自动补列。
func TestMigrateAddsStopColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("打开旧库失败：%v", err)
	}
	if _, err := legacy.Exec(`
        CREATE TABLE workbench_shipments (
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
            last_notified_at TEXT
        )`); err != nil {
		t.Fatalf("建旧表失败：%v", err)
	}
	if _, err := legacy.Exec(`INSERT INTO workbench_shipments
        (awb, created_at, updated_at, is_split, landed, batch_count)
        VALUES ('160-19553936', '2026-11-20 10:00:00', '2026-11-20 10:00:00', 1, 1, 2)`); err != nil {
		t.Fatalf("写入旧数据失败：%v", err)
	}
	_ = legacy.Close()

	store, err := Open(path)
	if err != nil {
		t.Fatalf("打开（应自动迁移）失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	shipment, err := store.GetShipment("160-19553936")
	if err != nil || shipment == nil {
		t.Fatalf("迁移后读取失败：%v", err)
	}
	if !shipment.Enabled {
		t.Error("迁移不该改变原有状态")
	}
	if shipment.StopReason != nil || shipment.StoppedAt != nil {
		t.Errorf("旧数据不该有停止原因：%v / %v", shipment.StopReason, shipment.StoppedAt)
	}
	if len(shipment.Batches) != 0 {
		t.Errorf("旧库没有批次表数据，实际 %d 条", len(shipment.Batches))
	}
}
