package services

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
	"gorm.io/gorm"
)

func TestMonthlySlotGuardBatchesUniqueOwnerRulePairs(t *testing.T) {
	for _, accounts := range []int{0, 1, 100, 101, 201} {
		t.Run(strconv.Itoa(accounts), func(t *testing.T) {
			queries, pairs := 0, 0
			scheduler, _ := newSlotGuardFixture(t, func(tx *gorm.DB) {
				queries++
				vars := tx.Statement.Vars
				count := (len(vars) - 2) / 2
				if count <= 0 || count > monthlyGuardScopeBatchSize {
					t.Fatalf("unbounded monthly query: %d scopes", count)
				}
				pairs += count
				start, end := vars[len(vars)-2].(time.Time), vars[len(vars)-1].(time.Time)
				if start.Day() != 1 || start.Hour() != 0 || !end.Equal(start.AddDate(0, 1, 0)) {
					t.Fatalf("monthly window changed: %s - %s", start, end)
				}
			})
			tasks := guardFixtureTasks(accounts)
			want := (accounts + monthlyGuardScopeBatchSize - 1) / monthlyGuardScopeBatchSize
			if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); !reflect.DeepEqual(got, tasks) {
				t.Fatal("batching changed task order or removed an eligible task")
			}
			if queries != want || pairs != accounts {
				t.Fatalf("%d accounts: got %d queries / %d pairs, want %d / %d", accounts, queries, pairs, want, accounts)
			}
		})
	}
}

func TestMonthlySlotGuardKeepsSeriesOwnersAndReasonsIsolated(t *testing.T) {
	task := func(id, user, rule uint, category string) *models.ExchangeTask {
		return &models.ExchangeTask{ID: id, UserID: user, ExchangeAccountID: rule, PrizeName: category, Status: "pending", Product: models.Product{ID: 1, Category: category}}
	}
	music, video, coffee := "音乐类会员", "视频类会员", "咖啡饮品权益"
	tasks := []*models.ExchangeTask{
		task(1, 7, 11, music), task(2, 7, 11, video), task(3, 7, 12, music), task(4, 8, 11, music),
		task(5, 8, 12, music), task(6, 9, 11, music), task(7, 9, 11, music), task(8, 7, 13, coffee),
		task(9, 7, 13, music), task(10, 7, 14, music), nil, {ID: 11},
	}
	record := func(user, rule uint, category, status, outcome, message string) *models.ExchangeRecord {
		return &models.ExchangeRecord{UserID: user, ExchangeAccountID: rule, PrizeName: "QQ音乐月卡", Status: status, Outcome: outcome, Message: message,
			Product: &models.Product{ID: 1, Category: category}}
	}
	records := []*models.ExchangeRecord{
		record(7, 11, music, "failed", "unknown", "本次结果待核对"), // newest receipt for this scope/series
		record(7, 11, music, "success", "accepted", "兑换成功"),
		record(7, 11, video, "failed", "rejected", "奖品单日已耗尽"),
		record(8, 12, music, "failed", "rejected", "每月只能兑换一次"),
		record(9, 11, music, "failed", "not_submitted", "本月音乐类会员已有任务正在抢兑或已锁定，跳过本次执行"),
		record(7, 13, coffee, "success", "accepted", "兑换成功"), // category wins over the name
		record(7, 13, music, "failed", "rejected", "云朵不足"),
		record(7, 12, video, "success", "accepted", "兑换成功"),
		{UserID: 7, ExchangeAccountID: 14, PrizeName: "QQ音乐月卡", Status: "success"}, // removed product: use name
		nil,
	}
	_, end := exchangeMonthlyWindow(time.Now())
	// A repeated warm-up pass should not rewrite an unchanged explanation.
	tasks[7].LastResult = monthlySeriesBlockReason(tasks[7], exchangeCategoryMonthlySeries(coffee), records[5], end)
	queries := 0
	scheduler, db := newSlotGuardFixture(t, func(tx *gorm.DB) {
		queries++
		*tx.Statement.Dest.(*[]*repository.ExchangeMonthlyGuardRow) = guardFixtureRows(records)
	})
	var messages []string
	if err := db.Callback().Update().After("gorm:update").Register("test:guard-annotations", func(tx *gorm.DB) {
		messages = append(messages, tx.Statement.Dest.(map[string]any)["last_result"].(string))
	}); err != nil {
		t.Fatal(err)
	}
	got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks)
	ids := make([]uint, 0, len(got))
	for _, item := range got {
		ids = append(ids, item.ID)
	}
	if !reflect.DeepEqual(ids, []uint{2, 3, 4, 6, 9, 11}) || queries != 1 {
		t.Fatalf("cross-owner/series filtering or priority changed: ids=%v queries=%d", ids, queries)
	}
	if len(messages) != 4 || !strings.Contains(messages[0], "本次结果待核对") || !strings.Contains(messages[1], "每月只能兑换一次") ||
		!strings.Contains(messages[2], "已安排任务") || !strings.Contains(messages[3], "已成功兑换") {
		t.Fatalf("guard explanations changed, or unchanged explanations were rewritten: %v", messages)
	}
}

func TestMonthlySlotGuardDoesNotReuseOldReadsOrReplaceExecutionRecheck(t *testing.T) {
	task := guardFixtureTasks(1)[0]
	var records []*models.ExchangeRecord
	queries := 0
	scheduler, _ := newSlotGuardFixture(t, func(tx *gorm.DB) {
		queries++
		*tx.Statement.Dest.(*[]*repository.ExchangeMonthlyGuardRow) = guardFixtureRows(records)
	})
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", []*models.ExchangeTask{task}); len(got) != 1 {
		t.Fatal("empty history blocked task")
	}
	records = []*models.ExchangeRecord{{UserID: task.UserID, ExchangeAccountID: task.ExchangeAccountID, PrizeName: task.PrizeName,
		Status: "failed", Outcome: "unknown", Message: "结果待核对", Product: &task.Product}}
	if skip, _ := scheduler.monthlySeriesSkipReason(task); !skip {
		t.Fatal("per-task execution recheck used a cached empty read")
	}
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", []*models.ExchangeTask{task}); len(got) != 0 || queries != 3 {
		t.Fatalf("batch read was cached across calls: remaining=%d queries=%d", len(got), queries)
	}
}

func TestMonthlySlotGuardReadErrorsKeepExecutionRecheckAndBatchDeduplication(t *testing.T) {
	readErr := errors.New("fixture read unavailable")
	queries := 0
	scheduler, _ := newSlotGuardFixture(t, func(tx *gorm.DB) {
		queries++
		tx.AddError(readErr)
	})
	task := guardFixtureTasks(1)[0]
	duplicate := *task
	duplicate.ID = 999
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", []*models.ExchangeTask{task, &duplicate}); len(got) != 1 || got[0] != task {
		t.Fatal("failed preliminary read dropped the task or removed within-batch coordination")
	}
	if _, _, err := shouldSkipExchangeMonthlySeries(scheduler.exchangeRecordRepo, nil, task, time.Now()); !errors.Is(err, readErr) || queries != 2 {
		t.Fatalf("execution recheck swallowed an error or reused the preliminary read: queries=%d err=%v", queries, err)
	}
}

func TestMonthlySlotGuardUsesCancelableExecutionContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	queries := 0
	scheduler, _ := newSlotGuardFixture(t, func(tx *gorm.DB) {
		queries++
		if !errors.Is(tx.Statement.Context.Err(), context.Canceled) {
			t.Fatal("monthly batch read ignored scheduler cancellation")
		}
		tx.AddError(tx.Statement.Context.Err())
	})
	scheduler.executionCtx = ctx
	scheduler.filterTasksByMonthlySeriesGuard("16:00", guardFixtureTasks(1))
	if queries != 1 {
		t.Fatalf("query count = %d, want one cancellable batch", queries)
	}
}
