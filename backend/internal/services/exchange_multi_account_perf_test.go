package services

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
	"gorm.io/gorm"
)

var exchangeBenchmarkAccountCounts = []int{1, 10, 50, 100, 500, 1000}

type multiAccountGuardFixture struct {
	scheduler *ExchangeScheduler
	tasks     []*models.ExchangeTask
	records   map[repository.ExchangeRecordScope][]*models.ExchangeRecord
	queries   int
	rows      int
}

// Histories are already materialized: this measures SQL construction and guard
// processing, not database scans, row decoding, network latency, or redemption.
func newMultiAccountGuardFixture(t testing.TB, accounts, historyPerAccount int) *multiAccountGuardFixture {
	t.Helper()
	fixture := &multiAccountGuardFixture{
		tasks:   guardFixtureTasks(accounts),
		records: make(map[repository.ExchangeRecordScope][]*models.ExchangeRecord, accounts),
	}
	start, _ := exchangeMonthlyWindow(time.Now())
	for i := range accounts {
		task := fixture.tasks[2*i]
		scope := repository.ExchangeRecordScope{UserID: task.UserID, RuleID: task.ExchangeAccountID}
		records := make([]*models.ExchangeRecord, historyPerAccount)
		for j := range records {
			productTask := fixture.tasks[2*i+j%2]
			records[j] = &models.ExchangeRecord{
				ID: uint(i*historyPerAccount + historyPerAccount - j), UserID: scope.UserID, ExchangeAccountID: scope.RuleID,
				PrizeName: productTask.PrizeName, Product: &productTask.Product,
				Status: "failed", Outcome: "rejected", Message: "奖品单日已耗尽",
				CreatedAt: start.Add(time.Duration(historyPerAccount-j) * time.Second),
			}
		}
		fixture.records[scope] = records
	}
	fixture.scheduler, _ = newSlotGuardFixture(t, func(tx *gorm.DB) {
		vars := tx.Statement.Vars
		if len(vars) < 4 || (len(vars)-2)%2 != 0 {
			t.Fatalf("unexpected monthly guard bind variables: %d", len(vars))
		}
		pairs := (len(vars) - 2) / 2
		if pairs > monthlyGuardScopeBatchSize {
			t.Fatalf("unbounded query: %d owner/rule pairs", pairs)
		}
		rows := make([]*models.ExchangeRecord, 0, pairs*historyPerAccount)
		for i := 0; i < len(vars)-2; i += 2 {
			user, userOK := vars[i].(uint)
			rule, ruleOK := vars[i+1].(uint)
			if !userOK || !ruleOK {
				t.Fatal("monthly guard lost owner/rule binding")
			}
			// Return only this SQL chunk's paired scopes, not all accounts' rows
			// on every query. Per-scope history retains newest-first ordering.
			rows = append(rows, fixture.records[repository.ExchangeRecordScope{UserID: user, RuleID: rule}]...)
		}
		*tx.Statement.Dest.(*[]*models.ExchangeRecord) = rows
		fixture.queries++
		fixture.rows += len(rows)
	})
	return fixture
}

func BenchmarkExchangeMultiAccountSlotGuard(b *testing.B) {
	for _, accounts := range exchangeBenchmarkAccountCounts {
		for _, history := range []int{0, 20, 200} {
			b.Run(fmt.Sprintf("accounts=%d/history=%d", accounts, history), func(b *testing.B) {
				fixture := newMultiAccountGuardFixture(b, accounts, history)
				b.ReportAllocs()
				for b.Loop() {
					if got := fixture.scheduler.filterTasksByMonthlySeriesGuard("16:00", fixture.tasks); len(got) != len(fixture.tasks) {
						b.Fatal("ordinary failures blocked an eligible task")
					}
				}
				wantQueries := (accounts + monthlyGuardScopeBatchSize - 1) / monthlyGuardScopeBatchSize
				if fixture.queries != b.N*wantQueries || fixture.rows != b.N*accounts*history {
					b.Fatalf("scoped query/row counts changed: %d queries, %d rows", fixture.queries, fixture.rows)
				}
				b.ReportMetric(float64(fixture.queries)/float64(b.N), "queries/op")
				b.ReportMetric(float64(fixture.rows)/float64(b.N), "records/op")
				b.ReportMetric(float64(len(fixture.tasks)), "tasks/op")
			})
		}
	}
}

func BenchmarkExchangeMultiAccountWarmupGrouping(b *testing.B) {
	for _, accounts := range exchangeBenchmarkAccountCounts {
		b.Run(fmt.Sprintf("accounts=%d", accounts), func(b *testing.B) {
			tasks := guardFixtureTasks(accounts)
			for _, task := range tasks {
				task.ExchangeAccount.AccountID = task.ExchangeAccountID
				task.ExchangeAccount.Account = models.Account{ID: task.ExchangeAccountID, IsActive: true, Auth: "fixture-auth"}
			}
			b.ReportAllocs()
			for b.Loop() {
				if got := groupExchangeWarmupTasks("16:00", tasks); len(got) != accounts {
					b.Fatal("warm-up grouping mixed accounts or lost tasks")
				}
			}
			b.ReportMetric(float64(len(tasks)), "tasks/op")
		})
	}
}

// The URL is used only as a cookie-jar key. No HTTP requests are made.
func multiAccountWarmSessionFixtures(t testing.TB, accounts int) ([]*exchangePreparedSession, *url.URL) {
	t.Helper()
	endpoint, err := url.Parse("https://m.mcloud.139.com")
	if err != nil {
		t.Fatal(err)
	}
	sessions := make([]*exchangePreparedSession, accounts)
	for i := range accounts {
		auth := fmt.Sprintf("fixture-auth-%d", i+1)
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		jar.SetCookies(endpoint, []*http.Cookie{{Name: "session", Value: auth}})
		sessions[i] = &exchangePreparedSession{
			auth: &exchangeAuthContext{jwtToken: auth, ssoToken: auth, authorization: auth}, sourceAuth: auth,
			http: &exchangeHTTPSession{client: &http.Client{Jar: jar}, deviceID: auth, captchaTID: "must-not-be-copied"},
		}
	}
	return sessions, endpoint
}

func BenchmarkExchangeMultiAccountWarmCache(b *testing.B) {
	for _, accounts := range exchangeBenchmarkAccountCounts {
		b.Run(fmt.Sprintf("accounts=%d", accounts), func(b *testing.B) {
			bases, _ := multiAccountWarmSessionFixtures(b, accounts)
			b.ReportAllocs()
			for b.Loop() {
				scheduler := &ExchangeScheduler{}
				for i, base := range bases {
					for j := range 2 {
						scheduler.storeWarmSession(uint(2*i+j+1), uint(i+1), cloneExchangeWarmSession(base))
					}
				}
				scheduler.pruneWarmSessions(time.Now())
				for i, base := range bases {
					for j := range 2 {
						got := scheduler.takeWarmSession(uint(2*i+j+1), uint(i+1), base.sourceAuth)
						if got.auth == nil || got.auth.jwtToken != base.auth.jwtToken || got.http == nil || got.http.captchaTID != "" {
							b.Fatal("cache mixed accounts or discarded a live prepared session")
						}
					}
				}
				if len(scheduler.warmSessions) != 0 {
					b.Fatal("consumed sessions remained cached")
				}
			}
			b.ReportMetric(float64(2*accounts), "sessions/op")
		})
	}
}
