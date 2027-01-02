package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"caiyun/internal/models"
	"caiyun/internal/repository"
	"gorm.io/gorm"
)

func TestExchangeCandidateSeriesMemoOwnsStableSnapshots(t *testing.T) {
	memo := new(exchangeCandidateSeriesMemo)
	var snapshots []exchangeMonthlySeries
	var expected []exchangeMonthlySeries
	add := func(product *models.Product, name string) exchangeMonthlySeries {
		t.Helper()
		want := exchangeMonthlySeriesForProduct(product, name)
		got := memo.get(product, name)
		if got != want {
			t.Fatalf("classification changed: got %+v, want %+v", got, want)
		}
		snapshots, expected = append(snapshots, got), append(expected, want)
		return got
	}
	product := &models.Product{ID: 1, Category: "音乐类会员"}
	first := add(product, "first prize")
	if allocations := testing.AllocsPerRun(1000, func() {
		if memo.get(product, "first prize") != first {
			t.Fatal("identical classification source changed its snapshot")
		}
	}); allocations != 0 {
		t.Fatalf("memo hit allocated: %g", allocations)
	}
	// Equal normalized keys must not merge distinct display labels.
	alias := add(&models.Product{Category: "音乐-类会员"}, "first prize")
	if alias.Key != first.Key || alias.Label == first.Label {
		t.Fatal("fixture did not exercise an alias with a distinct label")
	}
	product.Category = "视频类会员"
	add(product, "first prize")
	add(nil, "QQ 音乐月卡")
	add(&models.Product{Category: "未知分类: removed"}, "QQ 音乐月卡")
	add(nil, "")
	add(nil, "\xff\xfe A-_Σ\x00")
	// A high-distinctness batch bypasses the full memo without growing it.
	// Previously returned values still retain their exact key and label.
	for i := range 33 * exchangeCandidateSeriesMemoSlots {
		add(&models.Product{Category: fmt.Sprintf("独特分类-%d", i)}, fmt.Sprintf("奖品-%d", i))
	}
	runtime.GC()
	for i, snapshot := range snapshots {
		if snapshot != expected[i] {
			t.Fatalf("snapshot %d overwritten: got %+v, want %+v", i, snapshot, expected[i])
		}
	}
	if memo.used != exchangeCandidateSeriesMemoSlots {
		t.Fatalf("classification lookup grew without a bound: %d", memo.used)
	}
}

type exchangeCandidateQueryObservation struct {
	SQL  string
	Vars []any
}

type exchangeCandidateUpdateObservation struct {
	ID     uint
	Reason string
}

type exchangeCandidateObservation struct {
	Kept      []int
	ReturnNil bool
	Queries   []exchangeCandidateQueryObservation
	Updates   []exchangeCandidateUpdateObservation
	Tasks     []*models.ExchangeTask
}

type exchangeCandidateParityCase struct {
	name           string
	tasks          []*models.ExchangeTask
	records        []*repository.ExchangeMonthlyGuardRow
	failBatch      int
	noRepo         bool
	cancel         bool
	mutate         bool
	mutateOnUpdate bool
}

func observeExchangeCandidates(t testing.TB, fixture exchangeCandidateParityCase, legacy bool) exchangeCandidateObservation {
	t.Helper()
	result := exchangeCandidateObservation{Tasks: make([]*models.ExchangeTask, len(fixture.tasks))}
	if fixture.tasks == nil {
		result.Tasks = nil
	}
	positions := make(map[*models.ExchangeTask]int)
	for i, task := range fixture.tasks {
		if task != nil {
			copy := *task
			result.Tasks[i] = &copy
			positions[&copy] = i
		}
	}
	scheduler, db := newSlotGuardFixture(t, func(tx *gorm.DB) {
		vars := slices.Clone(tx.Statement.Vars)
		batch := len(result.Queries)
		result.Queries = append(result.Queries, exchangeCandidateQueryObservation{SQL: tx.Statement.SQL.String(), Vars: vars})
		if len(vars) < 4 || (len(vars)-2)%2 != 0 || (len(vars)-2)/2 > monthlyGuardScopeBatchSize {
			t.Fatalf("invalid paired/bounded query: %d bindings", len(vars))
		}
		scopes := make(map[repository.ExchangeRecordScope]bool)
		for i := 0; i < len(vars)-2; i += 2 {
			user, userOK := vars[i].(uint)
			rule, ruleOK := vars[i+1].(uint)
			if !userOK || !ruleOK {
				t.Fatal("scope binding types changed")
			}
			scopes[repository.ExchangeRecordScope{UserID: user, RuleID: rule}] = true
		}
		var records []*repository.ExchangeMonthlyGuardRow
		for _, row := range fixture.records {
			if row == nil || scopes[repository.ExchangeRecordScope{UserID: row.UserID, RuleID: row.ExchangeAccountID}] {
				records = append(records, row)
			}
		}
		*tx.Statement.Dest.(*[]*repository.ExchangeMonthlyGuardRow) = records
		if fixture.mutate && batch == 0 {
			for _, task := range result.Tasks {
				if task != nil {
					task.UserID, task.ExchangeAccountID = 99999, 99999
					task.Product.Category = "查询后改变的分类"
					task.PrizeName = fmt.Sprintf("查询后的奖品-%d", task.ID)
				}
			}
		}
		if batch == fixture.failBatch {
			tx.AddError(errors.New("candidate fixture read failed"))
		}
		if fixture.cancel {
			if !errors.Is(tx.Statement.Context.Err(), context.Canceled) {
				t.Fatal("query lost canceled execution context")
			}
			tx.AddError(tx.Statement.Context.Err())
		}
	})
	if fixture.noRepo {
		scheduler.exchangeRecordRepo = nil
	}
	if fixture.cancel {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		scheduler.executionCtx = ctx
	}
	if err := db.Callback().Update().After("gorm:update").Register("test:candidate-annotations", func(tx *gorm.DB) {
		vars := tx.Statement.Vars
		if len(vars) < 2 || vars[len(vars)-1] != "pending" {
			t.Fatal("annotation lost its pending-only update predicate")
		}
		result.Updates = append(result.Updates, exchangeCandidateUpdateObservation{
			ID: vars[len(vars)-2].(uint), Reason: tx.Statement.Dest.(map[string]any)["last_result"].(string),
		})
		if fixture.mutateOnUpdate {
			for _, task := range result.Tasks {
				if task != nil {
					task.PrizeName = fmt.Sprintf("说明更新后的奖品-%d", task.ID)
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	var kept []*models.ExchangeTask
	if legacy {
		kept = scheduler.filterMonthlyCandidatesLegacy("16:00", result.Tasks)
	} else {
		kept = scheduler.filterTasksByMonthlySeriesGuard("16:00", result.Tasks)
	}
	result.ReturnNil = kept == nil
	for _, task := range kept {
		position, exists := positions[task]
		if !exists {
			t.Fatal("filter returned a task outside the input")
		}
		result.Kept = append(result.Kept, position)
	}
	return result
}

func exchangeCandidateParityInput(accounts int, distinct bool) ([]*models.ExchangeTask, []*repository.ExchangeMonthlyGuardRow) {
	tasks := guardFixtureTasks(accounts)
	var records []*repository.ExchangeMonthlyGuardRow
	for i, task := range tasks {
		if distinct {
			task.Product.Category = fmt.Sprintf("独特分类-%d", i)
		}
		task.Status = "pending"
		row := &repository.ExchangeMonthlyGuardRow{UserID: task.UserID, ExchangeAccountID: task.ExchangeAccountID,
			ProductID: task.Product.ID, ProductCategory: task.Product.Category, PrizeName: task.PrizeName,
			Status: "failed", Outcome: "rejected", Message: "奖品单日已耗尽"}
		switch i % 5 {
		case 0:
			row.Outcome, row.Message = "unknown", "最新结果待核对"
		case 1:
			row.Status, row.Outcome = "success", "accepted"
		case 2:
			row.Message = "每月只能兑换一次"
		case 3:
			row.Message = "同一账号同系列已安排任务，避免同月重复兑换"
		}
		records = append(records, row)
		older := *row
		older.Status, older.Outcome, older.Message = "success", "accepted", "旧成功记录"
		if i%5 <= 2 {
			records = append(records, &older)
		}
	}
	// More than eight input sources, including duplicate
	// aliases, nil/no-series inputs, zero and maximum-width paired scopes.
	for i, category := range []string{"音乐-类会员", "音乐_类会员", "", "未知分类", "\xff A_Σ", "定制-类", "定制_类"} {
		tasks = append(tasks, &models.ExchangeTask{ID: uint(100000 + i), UserID: ^uint(0), ExchangeAccountID: ^uint(0),
			PrizeName: "QQ 音乐月卡", Product: models.Product{ID: 1, Category: category}, Status: "pending"})
	}
	tasks = append(tasks, nil, &models.ExchangeTask{ID: 200001}, &models.ExchangeTask{ID: 200002, PrizeName: "自定义奖品"},
		&models.ExchangeTask{ID: 200003, PrizeName: "自定义-奖品"})
	if len(tasks) > 1 && tasks[0] != nil {
		duplicate := *tasks[0]
		duplicate.ID = 300001
		tasks = append(tasks, &duplicate)
	}
	records = append(records,
		&repository.ExchangeMonthlyGuardRow{UserID: ^uint(0), ExchangeAccountID: ^uint(0), ProductCategory: "音乐类会员", Status: "success", PrizeName: "别名历史"},
		&repository.ExchangeMonthlyGuardRow{UserID: ^uint(0), ExchangeAccountID: ^uint(0), ProductCategory: "定制类", Outcome: "unknown", PrizeName: "定制历史"},
		&repository.ExchangeMonthlyGuardRow{PrizeName: "自定义奖品", Status: "success"},
	)
	return tasks, append(records, nil)
}

func TestMonthlySlotCandidatesStillRefreshEveryProduct(t *testing.T) {
	writer := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(writer) })
	for _, legacy := range []bool{true, false} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			productReads, historyReads, round := 0, 0, 0
			scheduler, db := newSlotGuardFixture(t, func(tx *gorm.DB) {
				if tx.Statement.Table == "products" {
					category := "音乐类会员"
					if round == 1 {
						category = "咖啡饮品权益"
					} else if productReads%2 == 1 {
						category = "视频类会员"
					}
					*tx.Statement.Dest.(*models.Product) = models.Product{ID: 1, Category: category}
					tx.RowsAffected = 1
					productReads++
					return
				}
				if tx.Statement.Table != "exchange_records" {
					t.Fatal("unexpected query table")
				}
				historyReads++
			})
			scheduler.productRepo = repository.NewProductRepository(db)
			for ; round < 2; round++ {
				var tasks []*models.ExchangeTask
				for i := range 2 * exchangeCandidateSeriesMemoSlots {
					tasks = append(tasks, &models.ExchangeTask{ID: uint(i + 1), UserID: 1, ExchangeAccountID: 1,
						ProductID: 1, PrizeName: "同一奖品"})
				}
				var kept []*models.ExchangeTask
				if legacy {
					kept = scheduler.filterMonthlyCandidatesLegacy("16:00", tasks)
				} else {
					kept = scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks)
				}
				want := 2 - round
				if len(kept) != want || productReads != (round+1)*len(tasks) || historyReads != round+1 {
					t.Fatalf("fresh product/history reads changed: kept=%d want=%d products=%d history=%d", len(kept), want, productReads, historyReads)
				}
			}
		})
	}
}

func TestMonthlySlotCandidateParityWithMergedFilter(t *testing.T) {
	writer := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(writer) })
	cases := []exchangeCandidateParityCase{
		{name: "nil", failBatch: -1},
		{name: "empty", tasks: []*models.ExchangeTask{}, failBatch: -1},
		{name: "all-nil-small", tasks: make([]*models.ExchangeTask, 2), failBatch: -1},
		{name: "all-nil-large", tasks: make([]*models.ExchangeTask, 1000), failBatch: -1},
		{name: "tiny", tasks: guardFixtureTasks(1), failBatch: -1},
		{name: "memo-boundary", tasks: guardFixtureTasks(4), failBatch: -1},
	}
	tiny := guardFixtureTasks(1)
	duplicate := *tiny[1]
	duplicate.ID = 3
	tiny = append(tiny, &duplicate)
	cases = append(cases, exchangeCandidateParityCase{name: "tiny-query-mutation", tasks: tiny, mutate: true, failBatch: -1,
		records: []*repository.ExchangeMonthlyGuardRow{{UserID: tiny[0].UserID, ExchangeAccountID: tiny[0].ExchangeAccountID,
			ProductCategory: tiny[0].Product.Category, Status: "failed", Outcome: "unknown"}},
	})
	for _, distinct := range []bool{false, true} {
		tasks, records := exchangeCandidateParityInput(101, distinct)
		for _, mode := range []string{"empty", "mixed", "query-mutation", "first-error", "last-error", "no-repo", "canceled"} {
			fixture := exchangeCandidateParityCase{name: fmt.Sprintf("distinct=%t/%s", distinct, mode), tasks: tasks, records: records, failBatch: -1}
			switch mode {
			case "empty":
				fixture.records = nil
			case "query-mutation":
				fixture.mutate = true
			case "first-error":
				fixture.failBatch = 0
			case "last-error":
				fixture.failBatch = 1
			case "no-repo":
				fixture.noRepo = true
			case "canceled":
				fixture.cancel = true
			}
			cases = append(cases, fixture)
		}
	}
	for _, seriesCount := range []int{1, 2, 3, 17} {
		tasks := exchangeCandidateTasksPerScope(101, seriesCount)
		original := slices.Clone(tasks)
		for _, task := range original {
			duplicate := *task
			duplicate.ID = uint(len(tasks) + 1)
			tasks = append(tasks, &duplicate)
		}
		cases = append(cases, exchangeCandidateParityCase{name: fmt.Sprintf("overflow-series=%d", seriesCount), tasks: tasks, failBatch: -1})
	}
	for _, seriesCount := range []int{2, 4} {
		tasks := exchangeCandidateTasksPerScope(1, seriesCount)
		for i := seriesCount - 2; i < seriesCount; i++ {
			duplicate := *tasks[i]
			duplicate.ID = uint(100 + i)
			tasks = append(tasks, &duplicate)
		}
		for _, mixed := range []bool{false, true} {
			fixture := exchangeCandidateParityCase{name: fmt.Sprintf("name-after-annotation/series=%d/mixed=%t", seriesCount, mixed),
				tasks: tasks, failBatch: -1, mutateOnUpdate: true}
			if mixed {
				first := tasks[0]
				fixture.records = []*repository.ExchangeMonthlyGuardRow{{UserID: first.UserID, ExchangeAccountID: first.ExchangeAccountID,
					ProductCategory: "历史中的其他系列", Status: "failed", Outcome: "unknown"}}
			}
			cases = append(cases, fixture)
		}
	}
	for _, fixture := range cases {
		t.Run(fixture.name, func(t *testing.T) {
			want := observeExchangeCandidates(t, fixture, true)
			got := observeExchangeCandidates(t, fixture, false)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("candidate behavior changed: kept %v vs %v; queries %d vs %d; updates %v vs %v; task state equal=%t",
					got.Kept, want.Kept, len(got.Queries), len(want.Queries), got.Updates, want.Updates, reflect.DeepEqual(got.Tasks, want.Tasks))
			}
		})
	}
}
