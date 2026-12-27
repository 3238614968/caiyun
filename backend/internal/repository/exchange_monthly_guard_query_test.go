package repository

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestMonthlyGuardQueryJoinsProductWithoutMixingOwners(t *testing.T) {
	fixture, _, _ := newExchangeClaimSQLRepository(t, "pending")
	db := fixture.db.Session(&gorm.Session{DryRun: true})
	queries := 0
	var query string
	var args []any
	if err := db.Callback().Query().After("gorm:query").Register("test:monthly-guard-query", func(tx *gorm.DB) {
		queries++
		query = tx.Statement.SQL.String()
		args = append([]any(nil), tx.Statement.Vars...)
	}); err != nil {
		t.Fatal(err)
	}
	repo := NewExchangeRecordRepository(db)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	end := start.AddDate(0, 1, 0)
	if _, err := repo.FindMonthlyGuardRecords(nil, start, end); err != nil || queries != 0 {
		t.Fatalf("empty scopes queried records: count=%d err=%v", queries, err)
	}
	if _, err := repo.FindMonthlyGuardRecords([]ExchangeRecordScope{{UserID: 7, RuleID: 11}, {UserID: 8, RuleID: 12}}, start, end); err != nil {
		t.Fatal(err)
	}
	if queries != 1 {
		t.Fatalf("monthly guard issued %d queries, want a single joined query", queries)
	}
	for _, fragment := range []string{
		"LEFT JOIN `products` `Product`", "`Product`.`category` AS `Product__category`", "`Product`.`deleted_at` IS NULL",
		"(exchange_records.user_id, exchange_records.exchange_rule_id) IN ((?,?),(?,?))",
		"exchange_records.created_at >= ? AND exchange_records.created_at < ?",
		"ORDER BY exchange_records.created_at DESC, exchange_records.id DESC",
	} {
		if !strings.Contains(query, fragment) {
			t.Errorf("missing %q in %s", fragment, query)
		}
	}
	for _, unwanted := range []string{"SELECT *", "`Product`.`memo`", "`Product`.`image_url`", "auth", "jwt_token"} {
		if strings.Contains(query, unwanted) {
			t.Errorf("unnecessary field %q loaded by %s", unwanted, query)
		}
	}
	if !reflect.DeepEqual(args, []any{uint(7), uint(11), uint(8), uint(12), start, end}) {
		t.Fatalf("paired scopes or half-open month bounds changed: %#v", args)
	}
	modelQuery, modelArgs := query, args
	if _, err := repo.FindMonthlyGuardRows(nil, start, end); err != nil || queries != 1 {
		t.Fatalf("empty row projection queried records: count=%d err=%v", queries, err)
	}
	if _, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{UserID: 7, RuleID: 11}, {UserID: 8, RuleID: 12}}, start, end); err != nil {
		t.Fatal(err)
	}
	if queries != 2 || query != modelQuery || !reflect.DeepEqual(args, modelArgs) {
		t.Fatalf("row decoding changed SQL, scope or projection: queries=%d SQL=%s args=%#v", queries, query, args)
	}
}
