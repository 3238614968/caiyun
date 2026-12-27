package services

import (
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
)

func TestMonthlySlotGuardMultiAccountHistoryAcrossBatches(t *testing.T) {
	for _, accounts := range []int{1, 101, 1000} {
		t.Run(fmt.Sprintf("accounts=%d", accounts), func(t *testing.T) {
			const history = 20
			fixture := newMultiAccountGuardFixture(t, accounts, history)
			var want []*models.ExchangeTask
			for i := range accounts {
				music, video := fixture.tasks[2*i], fixture.tasks[2*i+1]
				scope := repository.ExchangeRecordScope{UserID: music.UserID, RuleID: music.ExchangeAccountID}
				records := fixture.records[scope]
				switch i % 4 {
				case 0:
					records[0].Outcome, records[0].Message = "unknown", "本次结果待核对"
					want = append(want, video)
				case 1:
					records[1].Status, records[1].Outcome = "success", "accepted"
					want = append(want, music)
				case 2:
					records[0].ProductID, records[0].ProductCategory, records[0].PrizeName = 0, "", "QQ音乐月卡"
					records[0].Message = "每月只能兑换一次"
					want = append(want, video)
				case 3:
					records[0].Message = "本月音乐类会员已有任务正在抢兑或已锁定，跳过本次执行"
					want = append(want, music, video)
				}
			}
			if got := fixture.scheduler.filterTasksByMonthlySeriesGuard("16:00", fixture.tasks); !slices.Equal(got, want) {
				t.Fatal("multi-batch history changed task priority or leaked a monthly lock across owners/series")
			}
			queries := (accounts + monthlyGuardScopeBatchSize - 1) / monthlyGuardScopeBatchSize
			if fixture.queries != queries || fixture.rows != accounts*history {
				t.Fatalf("history was missed or replayed across SQL chunks: %d queries / %d rows", fixture.queries, fixture.rows)
			}

			// A new receipt in the final account must affect both the fresh
			// execution recheck and the next slot pass, even beyond batch #1.
			target := fixture.tasks[len(fixture.tasks)-1]
			scope := repository.ExchangeRecordScope{UserID: target.UserID, RuleID: target.ExchangeAccountID}
			fixture.records[scope][1].Outcome = "unknown"
			if skip, _, err := shouldSkipExchangeMonthlySeries(fixture.scheduler.exchangeRecordRepo, nil, target, time.Now()); err != nil || !skip {
				t.Fatalf("execution recheck missed a new final-account receipt: skip=%v err=%v", skip, err)
			}
			want = slices.DeleteFunc(want, func(task *models.ExchangeTask) bool { return task == target })
			if got := fixture.scheduler.filterTasksByMonthlySeriesGuard("16:00", fixture.tasks); !slices.Equal(got, want) {
				t.Fatal("slot guard reused stale history across multi-account passes")
			}
			if fixture.queries != 2*queries+1 || fixture.rows != (2*accounts+1)*history {
				t.Fatalf("execution recheck or scoped row count changed: %d queries / %d rows", fixture.queries, fixture.rows)
			}
		})
	}
}

func TestWarmSessionsMultiAccountIsolationDuringMaintenance(t *testing.T) {
	for _, accounts := range []int{1, 10, 100, 1000} {
		t.Run(fmt.Sprintf("accounts=%d", accounts), func(t *testing.T) {
			bases, endpoint := multiAccountWarmSessionFixtures(t, accounts)
			scheduler := &ExchangeScheduler{}
			for i, base := range bases {
				for j := range 2 {
					scheduler.storeWarmSession(uint(2*i+j+1), uint(i+1), cloneExchangeWarmSession(base))
				}
			}
			scheduler.warmSessions[uint(2*accounts+1)] = exchangeWarmSession{accountID: 1, prepared: bases[0], expiresAt: time.Now().Add(-time.Second)}
			stop, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					scheduler.pruneWarmSessions(time.Now())
					select {
					case <-stop:
						return
					case <-ticker.C:
					}
				}
			}()
			var wg sync.WaitGroup
			start := make(chan struct{})
			workers := min(32, 2*accounts)
			for worker := range workers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for index := worker; index < 2*accounts; index += workers {
						taskID, accountID := uint(index+1), uint(index/2+1)
						base := bases[index/2]
						got := scheduler.takeWarmSession(taskID, accountID, base.sourceAuth)
						if got.auth == nil || got.http == nil || got.auth.jwtToken != base.sourceAuth || got.http.deviceID != base.sourceAuth || got.http.captchaTID != "" {
							t.Errorf("task %d lost its live session or received another account's state", taskID)
							continue
						}
						cookies := got.http.client.Jar.Cookies(endpoint)
						if len(cookies) != 1 || cookies[0].Value != base.sourceAuth {
							t.Errorf("task %d received another task's cookies", taskID)
						}
						got.auth.jwtToken = fmt.Sprintf("task-%d", taskID)
						got.http.client.Jar.SetCookies(endpoint, []*http.Cookie{{Name: "session", Value: "task-local"}})
						if base.auth.jwtToken != base.sourceAuth || base.http.client.Jar.Cookies(endpoint)[0].Value != base.sourceAuth {
							t.Errorf("task %d mutated its account's base session", taskID)
						}
						if again := scheduler.takeWarmSession(taskID, accountID, base.sourceAuth); again.auth != nil || again.http != nil {
							t.Errorf("task %d consumed a prepared session twice", taskID)
						}
						// Publish fresh entries while other tasks are taking and
						// maintenance is pruning the same populated cache.
						refreshed := cloneExchangeWarmSession(base)
						scheduler.storeWarmSession(taskID, accountID, refreshed)
						if scheduler.takeWarmSession(taskID, accountID, base.sourceAuth) != refreshed {
							t.Errorf("task %d lost its concurrent refresh", taskID)
						}
					}
				}()
			}
			close(start)
			wg.Wait()
			close(stop)
			<-stopped
			if len(scheduler.warmSessions) != 0 {
				t.Fatalf("cache retained %d expired/consumed sessions", len(scheduler.warmSessions))
			}
		})
	}
}

func TestWarmSessionsMultiAccountConcurrentConsumersOnlyOneWins(t *testing.T) {
	const accounts = 1000
	bases, _ := multiAccountWarmSessionFixtures(t, accounts)
	scheduler := &ExchangeScheduler{}
	prepared := make([]*exchangePreparedSession, 2*accounts)
	for index := range prepared {
		prepared[index] = cloneExchangeWarmSession(bases[index/2])
		scheduler.storeWarmSession(uint(index+1), uint(index/2+1), prepared[index])
	}
	wins := make([]atomic.Int32, len(prepared))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for offset := range prepared {
				index := (offset + worker) % len(prepared)
				got := scheduler.takeWarmSession(uint(index+1), uint(index/2+1), bases[index/2].sourceAuth)
				if got.auth != nil || got.http != nil {
					if got != prepared[index] {
						t.Errorf("task %d received another task's session", index+1)
					}
					wins[index].Add(1)
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	for index := range wins {
		if got := wins[index].Load(); got != 1 {
			t.Fatalf("task %d had %d successful consumers, want exactly one", index+1, got)
		}
	}
	if len(scheduler.warmSessions) != 0 {
		t.Fatal("cache retained consumed sessions")
	}
}
