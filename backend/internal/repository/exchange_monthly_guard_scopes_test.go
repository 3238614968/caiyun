package repository

import (
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	"caiyun/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Independent snapshot of the previous query builder. Equality against another
// reader sharing the new builder alone would not catch a changed scope tuple.
func legacyMonthlyGuardQuery(db *gorm.DB, scopes []ExchangeRecordScope, start, end time.Time) *gorm.DB {
	pairs := make([][]any, len(scopes))
	for i, scope := range scopes {
		pairs[i] = []any{scope.UserID, scope.RuleID}
	}
	return db.Model(&models.ExchangeRecord{}).
		Select("exchange_records.user_id", "exchange_records.exchange_rule_id", "exchange_records.prize_name",
			"exchange_records.status", "exchange_records.outcome", "exchange_records.message").
		Joins("Product", db.Select("id", "category")).
		Where("(exchange_records.user_id, exchange_records.exchange_rule_id) IN ?", pairs).
		Where("exchange_records.created_at >= ? AND exchange_records.created_at < ?", start, end).
		Order("exchange_records.created_at DESC, exchange_records.id DESC")
}

func TestMonthlyGuardScopePairsMatchLegacySQLAndBindings(t *testing.T) {
	fixture, _, _ := newExchangeClaimSQLRepository(t, "pending")
	db := fixture.db.Session(&gorm.Session{DryRun: true})
	repo := NewExchangeRecordRepository(db)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	end := start.AddDate(0, 1, 0)
	for _, count := range []int{0, 1, 2, 100, 101, 201, 1000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			scopes := make([]ExchangeRecordScope, count)
			for i := range scopes {
				scopes[i] = ExchangeRecordScope{UserID: uint(i%3 + 1), RuleID: uint(i + 257)}
			}
			if count > 0 {
				scopes[count-1] = ExchangeRecordScope{UserID: ^uint(0), RuleID: 0}
			}
			if count > 2 {
				scopes[1] = scopes[0] // The repository preserves caller-supplied duplicates.
			}
			var oldRows, newRows []*models.ExchangeRecord
			old := legacyMonthlyGuardQuery(db, scopes, start, end).Find(&oldRows)
			current := repo.monthlyGuardQuery(scopes, start, end).Find(&newRows)
			if old.Error != nil || current.Error != nil {
				t.Fatalf("build SQL: old=%v current=%v", old.Error, current.Error)
			}
			if current.Statement.SQL.String() != old.Statement.SQL.String() || !reflect.DeepEqual(current.Statement.Vars, old.Statement.Vars) {
				t.Fatalf("scope snapshot changed SQL or binding types/order: current=%s / %#v old=%s / %#v",
					current.Statement.SQL.String(), current.Statement.Vars, old.Statement.SQL.String(), old.Statement.Vars)
			}
		})
	}
}

func TestMonthlyGuardScopePairsOwnInputAndPreserveIndependentValues(t *testing.T) {
	fixture, _, _ := newExchangeClaimSQLRepository(t, "pending")
	db := fixture.db.Session(&gorm.Session{DryRun: true})
	repo := NewExchangeRecordRepository(db)
	start, end := time.Now(), time.Now().Add(time.Hour)
	scopes := []ExchangeRecordScope{{7, 11}, {8, 12}, {9, ^uint(0)}}
	query := repo.monthlyGuardQuery(scopes, start, end)
	clear(scopes) // Binding must use the snapshot taken before query callbacks run.
	var rows []*models.ExchangeRecord
	result := query.Find(&rows)
	want := []any{uint(7), uint(11), uint(8), uint(12), uint(9), ^uint(0), start, end}
	if result.Error != nil || !reflect.DeepEqual(result.Statement.Vars, want) {
		t.Fatalf("query borrowed caller input or retained a reused binding pair: err=%v vars=%#v", result.Error, result.Statement.Vars)
	}
}

type monthlyGuardNumberedDialector struct{ gorm.Dialector }

func (monthlyGuardNumberedDialector) BindVarTo(writer clause.Writer, statement *gorm.Statement, _ any) {
	_, _ = writer.WriteString("$" + strconv.Itoa(len(statement.Vars)))
}

// The expression also supports generic clause.Builder implementations. Capacity
// hints must not be required for binding semantics or dialect placeholders.
type monthlyGuardBuilderAdapter struct{ *gorm.Statement }

func TestMonthlyGuardScopePairsPreserveSurroundingBindingsAndDialects(t *testing.T) {
	fixture, _, _ := newExchangeClaimSQLRepository(t, "pending")
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	for _, numbered := range []bool{false, true} {
		config := *fixture.db.Config
		if numbered {
			config.Dialector = monthlyGuardNumberedDialector{config.Dialector}
		}
		db := &gorm.DB{Config: &config}
		for _, spare := range []bool{false, true} {
			for _, adapted := range []bool{false, true} {
				for _, count := range []int{0, 1, 100, 1000} {
					t.Run(fmt.Sprintf("numbered=%t/spare=%t/adapted=%t/count=%d", numbered, spare, adapted, count), func(t *testing.T) {
						scopes := make([]ExchangeRecordScope, count)
						tuples := make([][]any, count)
						for i := range scopes {
							scopes[i] = ExchangeRecordScope{UserID: uint(i%3 + 1), RuleID: ^uint(0) - uint(i)}
							tuples[i] = []any{scopes[i].UserID, scopes[i].RuleID}
						}
						create := func() *gorm.Statement {
							statement := &gorm.Statement{DB: db}
							if spare {
								statement.Vars = make([]any, 0, 2*count+16)
								statement.SQL.Grow(20*count + 256)
							}
							_, _ = statement.WriteString("SELECT ")
							statement.AddVar(statement, "fixture-prefix")
							_, _ = statement.WriteString(" WHERE (u,r) IN ")
							return statement
						}
						finish := func(statement *gorm.Statement) {
							_, _ = statement.WriteString(" AND created_at >= ")
							statement.AddVar(statement, start)
							_, _ = statement.WriteString(" AND created_at < ")
							statement.AddVar(statement, end)
						}
						current, reference := create(), create()
						var builder clause.Builder = current
						if adapted {
							builder = monthlyGuardBuilderAdapter{current}
						}
						newMonthlyGuardScopePairs(scopes).Build(builder)
						reference.AddVar(reference, tuples)
						finish(current)
						finish(reference)
						if current.SQL.String() != reference.SQL.String() || !reflect.DeepEqual(current.Vars, reference.Vars) {
							t.Fatalf("capacity hint changed SQL/bindings: got %s / %#v want %s / %#v", current.SQL.String(), current.Vars, reference.SQL.String(), reference.Vars)
						}
						if len(current.Vars) != 2*count+3 || current.Vars[0] != "fixture-prefix" || current.Vars[len(current.Vars)-2] != start || current.Vars[len(current.Vars)-1] != end {
							t.Fatal("existing or trailing bindings were overwritten")
						}
					})
				}
			}
		}
	}
}

func BenchmarkMonthlyGuardParameterConstruction(b *testing.B) {
	fixture, _, _ := newExchangeClaimSQLRepository(b, "pending")
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	for _, count := range []int{1, 10, 100, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			scopes := make([]ExchangeRecordScope, count)
			for i := range scopes {
				scopes[i] = ExchangeRecordScope{UserID: uint(i%3 + 1), RuleID: uint(i + 257)}
			}
			b.ReportAllocs()
			for b.Loop() {
				statement := &gorm.Statement{DB: fixture.db}
				_, _ = statement.WriteString("SELECT fields WHERE (u,r) IN ")
				newMonthlyGuardScopePairs(scopes).Build(statement)
				_, _ = statement.WriteString(" AND created_at >= ")
				statement.AddVar(statement, start)
				_, _ = statement.WriteString(" AND created_at < ")
				statement.AddVar(statement, end)
				if len(statement.Vars) != 2*count+2 || statement.Vars[2*count] != start || statement.Vars[2*count+1] != end {
					b.Fatal("parameter construction lost scope or month bindings")
				}
			}
			b.ReportMetric(float64(2*count+2), "bindings/op")
		})
	}
}
