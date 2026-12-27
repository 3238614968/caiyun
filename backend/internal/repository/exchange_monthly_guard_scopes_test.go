package repository

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"caiyun/internal/models"
	"gorm.io/gorm"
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
