package services

import (
	"fmt"
	"io"
	"log"
	"testing"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
)

func exchangeCandidateTasksPerScope(accounts, seriesPerAccount int) []*models.ExchangeTask {
	tasks := make([]*models.ExchangeTask, 0, accounts*seriesPerAccount)
	for account := range accounts {
		for series := range seriesPerAccount {
			category := fmt.Sprintf("自定义分类-%02d", series)
			tasks = append(tasks, &models.ExchangeTask{ID: uint(len(tasks) + 1), UserID: uint(account%3 + 1),
				ExchangeAccountID: uint(account + 1), PrizeName: category,
				Product: models.Product{ID: uint(series + 1), Category: category}})
		}
	}
	return tasks
}

// SQL construction and filtering only, with materialized or empty histories.
// Include memo misses and duplicate-heavy batches, not only the common two
// shared sources. Stable explanations suppress unchanged warm-up writes in
// both implementations; explanation formatting and logging calls still run.
func BenchmarkExchangeCandidateShapes(b *testing.B) {
	writer := log.Writer()
	log.SetOutput(io.Discard)
	b.Cleanup(func() { log.SetOutput(writer) })
	for _, accounts := range []int{1, 10, 1000} {
		for _, shape := range []string{"shared", "single", "distinct", "duplicates", "many-per-scope", "sparse-overflow", "blocked", "mostly-blocked", "no-series"} {
			for _, implementation := range []string{"legacy", "compact"} {
				b.Run(fmt.Sprintf("accounts=%d/%s/%s", accounts, shape, implementation), func(b *testing.B) {
					history := 0
					if shape == "blocked" || shape == "mostly-blocked" {
						history = 2
					}
					fixture := newMultiAccountGuardFixture(b, accounts, history)
					wantTasks, wantQueries := len(fixture.tasks), (accounts+monthlyGuardScopeBatchSize-1)/monthlyGuardScopeBatchSize
					switch shape {
					case "distinct":
						for i, task := range fixture.tasks {
							task.Product.Category = fmt.Sprintf("独特分类-%d", i)
						}
					case "duplicates":
						original := fixture.tasks
						for range 3 {
							for _, task := range original {
								duplicate := *task
								duplicate.ID = uint(len(fixture.tasks) + 1)
								duplicate.LastResult = fmt.Sprintf("16:00 同一账号同系列已安排任务「%s」，跳过「%s」，避免同月重复兑换", task.PrizeName, task.PrizeName)
								fixture.tasks = append(fixture.tasks, &duplicate)
							}
						}
					case "single", "sparse-overflow":
						var singles []*models.ExchangeTask
						for i := 0; i < len(fixture.tasks); i += 2 {
							singles = append(singles, fixture.tasks[i])
						}
						fixture.tasks = singles
						if shape == "sparse-overflow" {
							for _, category := range []string{"视频类会员", "咖啡饮品权益"} {
								extra := *singles[0]
								extra.ID, extra.PrizeName, extra.Product.Category = uint(2*accounts+len(fixture.tasks)+1), category, category
								fixture.tasks = append(fixture.tasks, &extra)
							}
						}
						wantTasks = len(fixture.tasks)
					case "many-per-scope":
						fixture.tasks = exchangeCandidateTasksPerScope(accounts, 16)
						wantTasks = len(fixture.tasks)
					case "blocked", "mostly-blocked":
						_, end := exchangeMonthlyWindow(time.Now())
						for _, task := range fixture.tasks {
							scope := repository.ExchangeRecordScope{UserID: task.UserID, RuleID: task.ExchangeAccountID}
							for _, row := range fixture.records[scope] {
								row.Status, row.Outcome = "success", "accepted"
								if row.ProductCategory == task.Product.Category {
									task.LastResult = monthlyGuardRowBlockReason(task, exchangeMonthlySeriesForProduct(&task.Product, task.PrizeName), row, end)
								}
							}
						}
						wantTasks = 0
						if shape == "mostly-blocked" {
							first := fixture.tasks[0]
							row := fixture.records[repository.ExchangeRecordScope{UserID: first.UserID, RuleID: first.ExchangeAccountID}][0]
							row.Status, row.Outcome = "failed", "rejected"
							wantTasks = 1
						}
					case "no-series":
						for _, task := range fixture.tasks {
							task.Product, task.PrizeName = models.Product{}, ""
						}
						wantQueries = 0
					}
					b.ReportAllocs()
					for b.Loop() {
						var got []*models.ExchangeTask
						if implementation == "legacy" {
							got = fixture.scheduler.filterMonthlyCandidatesLegacy("16:00", fixture.tasks)
						} else {
							got = fixture.scheduler.filterTasksByMonthlySeriesGuard("16:00", fixture.tasks)
						}
						if len(got) != wantTasks {
							b.Fatalf("filter retained %d tasks, want %d", len(got), wantTasks)
						}
					}
					if fixture.queries != b.N*wantQueries || fixture.rows != b.N*accounts*history {
						b.Fatalf("query/history work changed: %d queries, %d rows", fixture.queries, fixture.rows)
					}
					b.ReportMetric(float64(fixture.queries)/float64(b.N), "queries/op")
					b.ReportMetric(float64(fixture.rows)/float64(b.N), "records/op")
					b.ReportMetric(float64(len(fixture.tasks)), "tasks/op")
				})
			}
		}
	}
}
