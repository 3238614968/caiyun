//go:build cgo

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"caiyun/internal/models"
	"gorm.io/gorm"
)

func TestMonthlyGuardJoinedRecordsPreserveScopeMonthAndRemovedProducts(t *testing.T) {
	db := newRepositoryTestDB(t, &models.Product{}, &models.ExchangeRecord{})
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	products := []*models.Product{
		{ID: 1, PrizeID: "joined-1", PrizeName: "name does not define category", Category: "咖啡饮品权益"},
		{ID: 2, PrizeID: "joined-2", PrizeName: "视频会员", Category: "视频类会员"},
	}
	if err := db.Create(products).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(products[1]).Error; err != nil {
		t.Fatal(err)
	}
	records := []models.ExchangeRecord{
		{ID: 1, UserID: 7, ExchangeAccountID: 11, ProductID: 1, PrizeID: "joined-1", PrizeName: "QQ音乐月卡", Status: "success", Message: "live-product", CreatedAt: start},
		{ID: 2, UserID: 8, ExchangeAccountID: 12, ProductID: 2, PrizeID: "joined-2", PrizeName: "视频会员", Status: "failed", Outcome: "unknown", Message: "soft-deleted-product", CreatedAt: start},
		{ID: 3, UserID: 7, ExchangeAccountID: 11, ProductID: 999, PrizeID: "removed", PrizeName: "QQ音乐月卡", Status: "failed", Message: "missing-product", CreatedAt: end.Add(-time.Second)},
		{ID: 4, UserID: 7, ExchangeAccountID: 12, ProductID: 1, PrizeID: "cross-owner", Status: "success", CreatedAt: start},
		{ID: 5, UserID: 8, ExchangeAccountID: 11, ProductID: 1, PrizeID: "cross-rule", Status: "success", CreatedAt: start},
		{ID: 6, UserID: 7, ExchangeAccountID: 11, ProductID: 1, PrizeID: "old", Status: "success", CreatedAt: start.Add(-time.Second)},
		{ID: 7, UserID: 7, ExchangeAccountID: 11, ProductID: 1, PrizeID: "next-month", Status: "success", CreatedAt: end},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	queries := 0
	if err := db.Callback().Query().Before("gorm:query").Register("test:joined-record-count", func(*gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Row().Before("gorm:row").Register("test:joined-cursor-count", func(*gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	repo := NewExchangeRecordRepository(db)
	got, err := repo.FindMonthlyGuardRecords([]ExchangeRecordScope{{UserID: 7, RuleID: 11}, {UserID: 8, RuleID: 12}}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || queries != 1 || got[0].Message != "missing-product" || got[1].Message != "soft-deleted-product" || got[2].Message != "live-product" {
		t.Fatalf("paired scopes, month boundaries, ordering or query count changed: records=%+v queries=%d", got, queries)
	}
	if got[0].Product != nil || got[1].Product != nil || got[2].Product == nil || got[2].Product.ID != 1 || got[2].Product.Category != "咖啡饮品权益" {
		t.Fatalf("LEFT JOIN lost history or changed the product snapshot: %+v", got)
	}
	if got[0].UserID != 7 || got[0].ExchangeAccountID != 11 || got[1].UserID != 8 || got[1].ExchangeAccountID != 12 || got[1].Outcome != "unknown" {
		t.Fatal("record identity or unknown-submission protection lost")
	}
	rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{UserID: 7, RuleID: 11}, {UserID: 8, RuleID: 12}}, start, end)
	if err != nil || len(rows) != len(got) || queries != 2 {
		t.Fatalf("flat projection lost records: rows=%+v queries=%d err=%v", rows, queries, err)
	}
	for i, row := range rows {
		record := got[i]
		if row.UserID != record.UserID || row.ExchangeAccountID != record.ExchangeAccountID || row.PrizeName != record.PrizeName ||
			row.Status != record.Status || row.Outcome != record.Outcome || row.Message != record.Message {
			t.Fatalf("flat row %d differs from the model-shaped reader: %+v / %+v", i, row, record)
		}
		if record.Product == nil {
			if row.ProductID != 0 || row.ProductCategory != "" {
				t.Fatalf("missing product inherited a previous row's category: %+v", row)
			}
		} else if row.ProductID != record.Product.ID || row.ProductCategory != record.Product.Category {
			t.Fatalf("joined product aliases decoded incorrectly: %+v", row)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := repo.WithContext(ctx).FindMonthlyGuardRecords([]ExchangeRecordScope{{UserID: 7, RuleID: 11}}, start, end); !errors.Is(err, context.Canceled) {
		t.Fatalf("query ignored cancellation: %v", err)
	}
	if _, err := repo.WithContext(ctx).FindMonthlyGuardRows([]ExchangeRecordScope{{UserID: 7, RuleID: 11}}, start, end); !errors.Is(err, context.Canceled) {
		t.Fatalf("flat query ignored cancellation: %v", err)
	}
}
