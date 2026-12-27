package services

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"caiyun/internal/dbmigrate"
	"caiyun/internal/models"
	"caiyun/internal/repository"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Opt-in only. Never load application configuration or reuse a business schema.
// Even with explicit credentials, require a numeric loopback address and create
// a uniquely named database that this fixture alone owns and later drops.
func newExchangeMySQLPerfDatabase(t testing.TB) *gorm.DB {
	t.Helper()
	if os.Getenv("CAIYUN_EXCHANGE_MYSQL_PERF") != "1" {
		t.Skip("set CAIYUN_EXCHANGE_MYSQL_PERF=1 with isolated loopback MySQL credentials")
	}
	host, _, err := net.SplitHostPort(os.Getenv("CAIYUN_TEST_MYSQL_ADDR"))
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("MySQL performance fixture requires an explicit numeric loopback host:port")
	}
	cfg := mysqldriver.NewConfig()
	cfg.Net, cfg.Addr = "tcp", os.Getenv("CAIYUN_TEST_MYSQL_ADDR")
	cfg.User, cfg.Passwd = os.Getenv("CAIYUN_TEST_MYSQL_USER"), os.Getenv("CAIYUN_TEST_MYSQL_PASSWORD")
	if cfg.User == "" || cfg.Passwd == "" {
		t.Fatal("isolated MySQL fixture credentials must be explicit and nonempty")
	}
	cfg.ParseTime, cfg.MultiStatements, cfg.Loc = true, true, time.UTC
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, 30*time.Second, 30*time.Second
	cfg.Params = map[string]string{"charset": "utf8mb4", "time_zone": "'+00:00'"}
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal("open isolated MySQL admin connection:", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	admin.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := admin.PingContext(ctx); err != nil {
		t.Fatal("ping isolated loopback MySQL:", err)
	}
	name := "caiyun_exchange_perf_" + uuid.NewString()[:8]
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal("create owned fixture database:", err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE `"+name+"`"); err != nil {
			t.Errorf("drop owned fixture database: %v", err)
		}
	})
	cfg.DBName = name
	prepared := os.Getenv("CAIYUN_EXCHANGE_MYSQL_PREPARED")
	if prepared != "" && prepared != "0" && prepared != "1" {
		t.Fatal("CAIYUN_EXCHANGE_MYSQL_PREPARED must be 0 or 1")
	}
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), PrepareStmt: prepared == "1"})
	if err != nil {
		t.Fatal("open owned fixture database:", err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(4)
	t.Cleanup(func() { _ = pool.Close() })
	migration, cancelMigration := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelMigration()
	if err := dbmigrate.RunEmbedded(migration, db, log.New(io.Discard, "", 0)); err != nil {
		t.Fatal("apply complete embedded migration chain:", err)
	}
	var version string
	if err := db.Raw("SELECT VERSION()").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("real MySQL-compatible server %s; complete embedded migrations; pool=4; PrepareStmt=%t; serial loopback warm-cache reads", version, prepared == "1")
	return db
}

func seedExchangeMySQLPerfParents(t testing.TB, db *gorm.DB, accounts int) {
	t.Helper()
	users := make([]map[string]any, 3)
	for i := range users {
		users[i] = map[string]any{"id": i + 1, "username": fmt.Sprintf("fixture-user-%d", i+1), "password": "fixture-not-a-login-hash"}
	}
	if err := db.Table("users").Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	cloudAccounts := make([]map[string]any, accounts)
	rules := make([]map[string]any, accounts)
	for i := range accounts {
		cloudAccounts[i] = map[string]any{"id": i + 1, "user_id": i%3 + 1, "phone": fmt.Sprintf("fixture-%06d", i+1), "auth": "fixture-not-a-token"}
		rules[i] = map[string]any{"id": i + 1, "user_id": i%3 + 1, "account_id": i + 1, "phone": fmt.Sprintf("fixture-%06d", i+1), "auth": "fixture-not-a-token"}
	}
	if err := db.Table("accounts").CreateInBatches(cloudAccounts, 500).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("exchange_rules").CreateInBatches(rules, 500).Error; err != nil {
		t.Fatal(err)
	}
	products := []models.Product{{ID: 1, PrizeID: "fixture-music", PrizeName: "QQ音乐月卡", Category: "音乐类会员"},
		{ID: 2, PrizeID: "fixture-video", PrizeName: "视频会员月卡", Category: "视频类会员"}}
	if err := db.Omit(clause.Associations).Create(&products).Error; err != nil {
		t.Fatal(err)
	}
}

func seedExchangeMySQLPerfHistory(t testing.TB, db *gorm.DB, accounts, history int) []*models.ExchangeTask {
	t.Helper()
	if err := db.Exec("DELETE FROM exchange_records").Error; err != nil {
		t.Fatal(err)
	}
	tasks := guardFixtureTasks(accounts)
	start, _ := exchangeMonthlyWindow(time.Now())
	records := make([]models.ExchangeRecord, 0, accounts*(history+7))
	for i := range accounts {
		for j := range 2 {
			task := tasks[2*i+j]
			task.Product.ID, task.ProductID = uint(j+1), uint(j+1)
		}
		for j := range history + 7 {
			task := tasks[2*i+j%2]
			record := models.ExchangeRecord{UserID: task.UserID, ExchangeAccountID: task.ExchangeAccountID, ProductID: task.ProductID,
				PrizeID: fmt.Sprintf("fixture-product-%d", task.ProductID), PrizeName: task.PrizeName,
				Status: "failed", Outcome: "rejected", Message: "奖品单日已耗尽", CreatedAt: start.Add(time.Duration(history+7-j) * time.Second)}
			if j >= history && j < history+5 {
				record.CreatedAt = start.Add(-time.Duration(j-history+1) * time.Second)
			} else if j >= history+5 {
				// Same rule, wrong owner: a blocking receipt must not leak into
				// the tuple-scoped query even when every user ID is requested.
				record.UserID, record.Status = task.UserID%3+1, "success"
			}
			records = append(records, record)
		}
	}
	if err := db.Omit(clause.Associations).CreateInBatches(records, 500).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ANALYZE TABLE exchange_records, products").Error; err != nil {
		t.Fatal(err)
	}
	return tasks
}

func assertExchangeMySQLGuardReadersMatch(t *testing.T, repo *repository.ExchangeRecordRepository, scopes []repository.ExchangeRecordScope, start, end time.Time) []*repository.ExchangeMonthlyGuardRow {
	t.Helper()
	records, err := repo.FindMonthlyGuardRecords(scopes, start, end)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := repo.FindMonthlyGuardRows(scopes, start, end)
	if err != nil {
		t.Fatal(err)
	}
	want := guardFixtureRows(records)
	if len(rows) != len(want) {
		t.Fatalf("flat projection lost records: %d rows, want %d", len(rows), len(want))
	}
	for i := range rows {
		if *rows[i] != *want[i] {
			t.Fatalf("flat row %d differs from legacy decoding: %+v / %+v", i, rows[i], want[i])
		}
	}
	return rows
}

func TestExchangeMonthlyGuardMySQLIntegration(t *testing.T) {
	db := newExchangeMySQLPerfDatabase(t)
	const accounts, history = 101, 4
	seedExchangeMySQLPerfParents(t, db, accounts)
	tasks := seedExchangeMySQLPerfHistory(t, db, accounts, history)
	repo := repository.NewExchangeRecordRepository(db)
	scheduler := &ExchangeScheduler{exchangeRecordRepo: repo}
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); !slices.Equal(got, tasks) {
		t.Fatal("real SQL leaked another owner/month's receipt into the slot")
	}
	first, last := tasks[0], tasks[len(tasks)-1]
	start, end := exchangeMonthlyWindow(time.Now())
	scopes := []repository.ExchangeRecordScope{
		{UserID: first.UserID, RuleID: first.ExchangeAccountID},
		{UserID: last.UserID, RuleID: last.ExchangeAccountID},
		{UserID: tasks[2].UserID, RuleID: tasks[2].ExchangeAccountID},
	}
	if rows := assertExchangeMySQLGuardReadersMatch(t, repo, scopes, start, end); len(rows) != 3*history {
		t.Fatalf("real row projection mixed scopes or months: %d rows", len(rows))
	}
	if err := db.Model(&models.ExchangeRecord{}).Where("user_id = ? AND exchange_rule_id = ? AND product_id = 1", first.UserID, first.ExchangeAccountID).
		Updates(map[string]any{"product_id": 999999, "prize_name": "QQ音乐月卡", "outcome": "unknown"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.ExchangeRecord{}).Where("user_id = ? AND exchange_rule_id = ? AND product_id = 2", last.UserID, last.ExchangeAccountID).
		Updates(map[string]any{"status": "success", "outcome": "accepted"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.Product{}).Where("id = 2").Update("deleted_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(slices.Clone(tasks), func(task *models.ExchangeTask) bool { return task == first || task == last })
	if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); !slices.Equal(got, want) {
		t.Fatal("real LEFT JOIN lost removed/soft-deleted products or changed multi-batch protection")
	}
	if skip, _, err := shouldSkipExchangeMonthlySeries(repo, nil, first, time.Now()); err != nil || !skip {
		t.Fatalf("fresh real-SQL execution recheck missed the unknown receipt: skip=%v err=%v", skip, err)
	}
	if err := db.Model(&models.Product{}).Where("id = 1").Update("category", nil).Error; err != nil {
		t.Fatal(err)
	}
	boundary := []models.ExchangeRecord{
		{UserID: first.UserID, ExchangeAccountID: first.ExchangeAccountID, ProductID: 1, PrizeID: "fixture-start", PrizeName: "QQ音乐月卡", Status: "failed", Message: "at-month-start", CreatedAt: start},
		{UserID: first.UserID, ExchangeAccountID: first.ExchangeAccountID, ProductID: 2, PrizeID: "fixture-end", PrizeName: "视频会员", Status: "success", Message: "at-next-month", CreatedAt: end},
	}
	if err := db.Omit(clause.Associations).Create(&boundary).Error; err != nil {
		t.Fatal(err)
	}
	rows := assertExchangeMySQLGuardReadersMatch(t, repo, scopes, start, end)
	if len(rows) != 3*history+1 {
		t.Fatalf("half-open month window changed: %d rows", len(rows))
	}
	foundStart, foundNullCategory := false, false
	for _, row := range rows {
		foundStart = foundStart || row.Message == "at-month-start"
		foundNullCategory = foundNullCategory || row.ProductID == 1 && row.ProductCategory == ""
		if row.Message == "at-next-month" {
			t.Fatal("next-month receipt leaked into the current month")
		}
	}
	if !foundStart || !foundNullCategory {
		t.Fatal("flat decoding lost inclusive start or SQL NULL category semantics")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := repo.WithContext(ctx).FindMonthlyGuardRecords([]repository.ExchangeRecordScope{{UserID: first.UserID, RuleID: first.ExchangeAccountID}}, start, end); !errors.Is(err, context.Canceled) {
		t.Fatalf("real MySQL query ignored cancellation: %v", err)
	}
	if _, err := repo.WithContext(ctx).FindMonthlyGuardRows([]repository.ExchangeRecordScope{{UserID: first.UserID, RuleID: first.ExchangeAccountID}}, start, end); !errors.Is(err, context.Canceled) {
		t.Fatalf("flat MySQL query ignored cancellation: %v", err)
	}
}

func TestExchangeMonthlyGuardMySQLDriverValues(t *testing.T) {
	db := newExchangeMySQLPerfDatabase(t)
	seedExchangeMySQLPerfParents(t, db, 1)
	maximum := ^uint(0)
	// Exercise the driver's decimal-byte fallback above MaxInt64 on 64-bit
	// builds, and the exact uint boundary on 32-bit builds. All parents belong
	// to this fixture; no existing schema or real accounts are accessed.
	if err := db.Table("exchange_rules").Where("id = 1").Update("id", maximum).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("products").Where("id = 1").Update("id", maximum).Error; err != nil {
		t.Fatal(err)
	}
	start, end := exchangeMonthlyWindow(time.Now())
	records := []models.ExchangeRecord{
		{UserID: 1, ExchangeAccountID: maximum, ProductID: maximum, PrizeName: "QQ音乐月卡", Status: "failed", Outcome: "unknown", Message: "本次结果待核对", CreatedAt: start.Add(time.Second)},
		{UserID: 1, ExchangeAccountID: maximum, ProductID: 0, PrizeName: "视频会员", Status: "success", Outcome: "accepted", Message: "", CreatedAt: start.Add(2 * time.Second)},
		{UserID: 1, ExchangeAccountID: maximum, ProductID: maximum, PrizeName: "自定义奖品🧾", Status: "failed", Outcome: "NEW-OUTCOME", Message: "精确保留大小写与 Unicode", CreatedAt: start.Add(3 * time.Second)},
		{UserID: 1, ExchangeAccountID: maximum, ProductID: 0, PrizeName: "", Status: "failed", Outcome: "", Message: "", CreatedAt: start.Add(4 * time.Second)},
	}
	if err := db.Omit(clause.Associations).Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	repo := repository.NewExchangeRecordRepository(db)
	scopes := []repository.ExchangeRecordScope{{UserID: 1, RuleID: maximum}}
	rows := assertExchangeMySQLGuardReadersMatch(t, repo, scopes, start, end)
	if len(rows) != len(records) {
		t.Fatalf("driver lost rows: got %d, want %d", len(rows), len(records))
	}
	for i, row := range rows {
		record := records[len(records)-1-i]
		category := ""
		if record.ProductID != 0 {
			category = "音乐类会员"
		}
		want := repository.ExchangeMonthlyGuardRow{UserID: 1, ExchangeAccountID: maximum, PrizeName: record.PrizeName,
			Status: record.Status, Outcome: record.Outcome, Message: record.Message, ProductID: record.ProductID, ProductCategory: category}
		if *row != want {
			t.Fatalf("driver value conversion changed at row %d: %+v, want %+v", i, row, want)
		}
	}
}

func BenchmarkExchangeMySQLSlotGuard(b *testing.B) {
	db := newExchangeMySQLPerfDatabase(b)
	seedExchangeMySQLPerfParents(b, db, 1000)
	for _, accounts := range []int{10, 100, 1000} {
		for _, history := range []int{0, 20, 200} {
			b.Run(fmt.Sprintf("accounts=%d/history=%d", accounts, history), func(b *testing.B) {
				tasks := seedExchangeMySQLPerfHistory(b, db, accounts, history)
				scheduler := &ExchangeScheduler{exchangeRecordRepo: repository.NewExchangeRecordRepository(db)}
				// Warm the same real DB path once; seed/migrations and this
				// first read are outside the b.Loop timing/allocation window.
				if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); len(got) != len(tasks) {
					b.Fatal("warm read unexpectedly filtered tasks")
				}
				queries, rows := 0, int64(0)
				var statement string
				var variables []any
				var pending []*gorm.DB
				observe := func(tx *gorm.DB) {
					if tx.Statement.Table != "exchange_records" {
						return
					}
					if tx.Error != nil {
						b.Fatalf("real guard query failed: %v", tx.Error)
					}
					queries++
					if _, cursor := tx.Statement.Dest.(*sql.Rows); cursor {
						// Cursor metadata is finalized after iteration, not when
						// Rows() first returns. Check it after the guarded call.
						pending = append(pending, tx)
					} else {
						rows += tx.RowsAffected
					}
					if statement == "" {
						statement, variables = tx.Statement.SQL.String(), slices.Clone(tx.Statement.Vars)
					}
				}
				if err := db.Callback().Query().After("gorm:query").Register("test:real-exchange-perf", observe); err != nil {
					b.Fatal(err)
				}
				if err := db.Callback().Row().After("gorm:row").Register("test:real-exchange-cursor-perf", observe); err != nil {
					b.Fatal(err)
				}
				b.Cleanup(func() {
					_ = db.Callback().Query().Remove("test:real-exchange-perf")
					_ = db.Callback().Row().Remove("test:real-exchange-cursor-perf")
				})
				b.ReportAllocs()
				for b.Loop() {
					if got := scheduler.filterTasksByMonthlySeriesGuard("16:00", tasks); !slices.Equal(got, tasks) {
						b.Fatal("real DB filtering changed task order or isolation")
					}
					for _, result := range pending {
						if result.Error != nil {
							b.Fatalf("cursor scan failed: %v", result.Error)
						}
						rows += result.RowsAffected
					}
					clear(pending)
					pending = pending[:0]
				}
				wantQueries := (accounts + monthlyGuardScopeBatchSize - 1) / monthlyGuardScopeBatchSize
				if queries != b.N*wantQueries || rows != int64(b.N)*int64(accounts*history) {
					b.Fatalf("unexpected real DB work: queries=%d rows=%d", queries, rows)
				}
				b.ReportMetric(float64(queries)/float64(b.N), "queries/op")
				b.ReportMetric(float64(rows)/float64(b.N), "records/op")
				if accounts == 1000 && history == 200 {
					var plan string
					if err := db.Raw("EXPLAIN FORMAT=JSON "+statement, variables...).Scan(&plan).Error; err != nil {
						b.Fatal(err)
					}
					var compact bytes.Buffer
					if err := json.Compact(&compact, []byte(plan)); err != nil {
						b.Fatal(err)
					}
					b.Logf("first 100-scope query EXPLAIN: %s", compact.String())
				}
			})
		}
	}
}
