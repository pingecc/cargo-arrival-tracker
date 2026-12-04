package adapters

import "testing"

// TestGroupRowsByBatch 批次分组：件数是批次键，整票合计行并入第一批。
func TestGroupRowsByBatch(t *testing.T) {
	// 南航 784-85834906 的真实形状：整票 81 件，分 75 + 6 两批；
	// 「Cargo has been received 81/1524」是整票合计行，不能单独成批。
	pieces := []int{0, 81, 75, 0, 0, 75, 0, 6, 6, 0, 0, 6}
	weights := []string{"", "1524", "1298", "", "", "1298", "", "226", "226", "", "", "226"}
	flights := []string{"", "", "CZ487", "CZ487", "", "", "CZ485", "CZ485", "", "", "", ""}

	groups := groupRowsByBatch(pieces, weights, flights)
	if len(groups) != 2 {
		t.Fatalf("批次数 = %d，期望 2", len(groups))
	}
	if groups[0].Pieces != 75 || groups[1].Pieces != 6 {
		t.Fatalf("批次件数 = %d / %d，期望 75 / 6", groups[0].Pieces, groups[1].Pieces)
	}

	// 第 7 行（CZ485 的 Flight has taken off，没有件数）要按航班号归到第二批
	found := false
	for _, row := range groups[1].Rows {
		if row == 6 {
			found = true
		}
	}
	if !found {
		t.Errorf("没有件数的行应按航班号归到第二批，第二批行 = %v", groups[1].Rows)
	}
	for _, row := range groups[0].Rows {
		if row == 6 {
			t.Errorf("CZ485 的行不应落到第一批")
		}
	}
}

// TestGroupRowsByBatchSingle 只有一种件数时不拆批。
func TestGroupRowsByBatchSingle(t *testing.T) {
	groups := groupRowsByBatch(
		[]int{48, 48, 0, 48},
		[]string{"983", "983", "", "983"},
		[]string{"CA1328", "CA1328", "CA991", "CA991"},
	)
	if len(groups) != 1 {
		t.Fatalf("批次数 = %d，期望 1", len(groups))
	}
	if groups[0].Pieces != 48 || len(groups[0].Rows) != 4 {
		t.Fatalf("单批结果 = %d 件 / %d 行", groups[0].Pieces, len(groups[0].Rows))
	}
}

// TestGroupRowsByBatchEmpty 没有任何件数时不拆批，所有行都归第一批。
func TestGroupRowsByBatchEmpty(t *testing.T) {
	groups := groupRowsByBatch([]int{0, 0}, []string{"", ""}, nil)
	if len(groups) != 1 || len(groups[0].Rows) != 2 {
		t.Fatalf("结果 = %+v", groups)
	}
}

// TestBatchLabelOf 只有一批时不给批次号。
func TestBatchLabelOf(t *testing.T) {
	if got := batchLabelOf(0, 1); got != "" {
		t.Errorf("单批批次号 = %q，期望空", got)
	}
	if got := batchLabelOf(0, 2); got != "1/2" {
		t.Errorf("批次号 = %q", got)
	}
	if got := batchLabelOf(2, 3); got != "3/3" {
		t.Errorf("批次号 = %q", got)
	}
}
