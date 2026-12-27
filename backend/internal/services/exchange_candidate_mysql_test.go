package services

import (
	"io"
	"log"
	"slices"
	"strings"
	"testing"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
	"gorm.io/gorm/clause"
)

func TestExchangeMonthlyGuardMySQLCandidateOverflow(t *testing.T) {
	db := newExchangeMySQLPerfDatabase(t)
	const accounts = 101
	seedExchangeMySQLPerfParents(t, db, accounts)
	base := seedExchangeMySQLPerfHistory(t, db, accounts, 0)
	extra := []models.Product{
		{ID: 3, PrizeID: "fixture-coffee", PrizeName: "fixture coffee", Category: "咖啡饮品权益"},
		{ID: 4, PrizeID: "fixture-custom", PrizeName: "fixture custom", Category: "定制权益"},
	}
	if err := db.Omit(clause.Associations).Create(&extra).Error; err != nil {
		t.Fatal(err)
	}
	products := []models.Product{base[0].Product, base[1].Product, extra[0], extra[1]}
	var tasks []*models.ExchangeTask
	for i := range accounts {
		for _, product := range products {
			copy := *base[2*i]
			copy.ID = uint(len(tasks) + 1)
			copy.Product, copy.ProductID, copy.PrizeName = product, product.ID, product.Category
			tasks = append(tasks, &copy)
		}
	}
	first, last := tasks[2], tasks[len(tasks)-1]
	withDuplicates := slices.Clone(tasks)
	for i, task := range []*models.ExchangeTask{first, last} {
		copy := *task
		copy.ID = uint(10000 + i)
		withDuplicates = append(withDuplicates, &copy)
	}
	writer := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(writer) })
	repo := repository.NewExchangeRecordRepository(db)
	scheduler := &ExchangeScheduler{exchangeRecordRepo: repo}
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", withDuplicates); !slices.Equal(got, tasks) {
		t.Fatal("real SQL overflow mixed paired scopes, lost a third/fourth series, or retained duplicates")
	}
	start, end := exchangeMonthlyWindow(time.Now())
	records := []models.ExchangeRecord{
		{UserID: first.UserID, ExchangeAccountID: first.ExchangeAccountID, ProductID: first.ProductID,
			PrizeID: "fixture-coffee", PrizeName: first.PrizeName, Status: "failed", Outcome: "unknown", Message: "最新结果待核对", CreatedAt: start.Add(3 * time.Second)},
		{UserID: first.UserID, ExchangeAccountID: first.ExchangeAccountID, ProductID: first.ProductID,
			PrizeID: "fixture-coffee", PrizeName: first.PrizeName, Status: "success", Outcome: "accepted", Message: "旧成功记录", CreatedAt: start.Add(2 * time.Second)},
		{UserID: last.UserID, ExchangeAccountID: last.ExchangeAccountID, ProductID: last.ProductID,
			PrizeID: "fixture-custom", PrizeName: last.PrizeName, Status: "success", Outcome: "accepted", CreatedAt: start.Add(4 * time.Second)},
	}
	if err := db.Omit(clause.Associations).Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(slices.Clone(tasks), func(task *models.ExchangeTask) bool { return task == first || task == last })
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", withDuplicates); !slices.Equal(got, want) {
		t.Fatal("mixed-history fallback reused empty history or changed series/owner isolation")
	}
	rows := assertExchangeMySQLGuardReadersMatch(t, repo, []repository.ExchangeRecordScope{
		{UserID: first.UserID, RuleID: first.ExchangeAccountID}, {UserID: last.UserID, RuleID: last.ExchangeAccountID},
	}, start, end)
	if len(rows) != 3 {
		t.Fatalf("new overflow fixture lost historical rows: %d", len(rows))
	}
	if skip, reason, err := shouldSkipExchangeMonthlySeries(repo, nil, first, time.Now()); err != nil || !skip || !strings.Contains(reason, "最新结果待核对") {
		t.Fatalf("execution recheck lost newest unknown receipt: skip=%t reason=%s err=%v", skip, reason, err)
	}
}
