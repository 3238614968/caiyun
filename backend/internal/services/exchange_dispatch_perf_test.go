package services

import (
	"database/sql"
	"testing"

	"caiyun/internal/models"
	"caiyun/internal/repository"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Exercise the real MySQL statement builder without an external server. This
// measures pre-dispatch work only, not DB latency or a redemption request.
func newSlotGuardFixture(t testing.TB, onQuery func(*gorm.DB)) (*ExchangeScheduler, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: &sql.DB{}, SkipInitializeWithVersion: true}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().After("gorm:query").Register("test:slot-records", onQuery); err != nil {
		t.Fatal(err)
	}
	return &ExchangeScheduler{exchangeRecordRepo: repository.NewExchangeRecordRepository(db), exchangeTaskRepo: repository.NewExchangeTaskRepository(db)}, db
}

func guardFixtureRows(records []*models.ExchangeRecord) []*repository.ExchangeMonthlyGuardRow {
	rows := make([]*repository.ExchangeMonthlyGuardRow, len(records))
	for i, record := range records {
		if record == nil {
			continue
		}
		row := &repository.ExchangeMonthlyGuardRow{UserID: record.UserID, ExchangeAccountID: record.ExchangeAccountID,
			PrizeName: record.PrizeName, Status: record.Status, Outcome: record.Outcome, Message: record.Message}
		if record.Product != nil {
			row.ProductID, row.ProductCategory = record.Product.ID, record.Product.Category
		}
		rows[i] = row
	}
	return rows
}

func guardFixtureTasks(accounts int) []*models.ExchangeTask {
	tasks := make([]*models.ExchangeTask, 0, 2*accounts)
	for i := range accounts {
		for _, category := range []string{"音乐类会员", "视频类会员"} {
			tasks = append(tasks, &models.ExchangeTask{
				ID: uint(len(tasks) + 1), UserID: uint(i%3 + 1), ExchangeAccountID: uint(i + 1),
				PrizeName: category, Product: models.Product{ID: 1, Category: category},
			})
		}
	}
	return tasks
}

func BenchmarkExchangeSlotGuard(b *testing.B) {
	queries := 0
	scheduler, _ := newSlotGuardFixture(b, func(*gorm.DB) { queries++ })
	tasks := guardFixtureTasks(100)
	b.ReportAllocs()
	for b.Loop() {
		if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); len(got) != len(tasks) {
			b.Fatal("unexpected filtering")
		}
	}
	b.ReportMetric(float64(queries)/float64(b.N), "queries/op")
}

func BenchmarkExchangeWarmupGrouping(b *testing.B) {
	tasks := guardFixtureTasks(100)
	for _, task := range tasks {
		task.ExchangeAccount.AccountID = task.ExchangeAccountID
	}
	b.ReportAllocs()
	for b.Loop() {
		if len(groupExchangeWarmupTasks("16:00", tasks)) != 100 {
			b.Fatal("account grouping changed")
		}
	}
}

func BenchmarkExchangeWarmSessionStore(b *testing.B) {
	prepared := &exchangePreparedSession{}
	b.ReportAllocs()
	for b.Loop() {
		scheduler := &ExchangeScheduler{}
		for id := uint(1); id <= 200; id++ {
			scheduler.storeWarmSession(id, id, prepared)
		}
	}
}

func BenchmarkExchangeHistoryMessage(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if isExchangeMonthlySeriesLockMessage("奖品单日已耗尽") {
			b.Fatal("daily stock should not block the month")
		}
	}
}
