package services

import (
	"encoding/json"
	"testing"
	"time"

	"caiyun/internal/dto"
)

func TestParseCloudProductsRestockTime(t *testing.T) {
	now := time.Date(2026, 12, 27, 13, 0, 0, 0, cstZone)
	products, err := parseCloudProducts(json.RawMessage(`{"10":[
		{"prizeId":1,"prizeName":"饮品券","dailyRemainderCount":0,"hour":16,"minute":"00"},
		{"prizeId":2,"dailyRemainderCount":1,"hour":"09","minute":5},
		{"prizeId":3,"hour":0,"minute":0},
		{"prizeId":4,"hour":"23","minute":"59"},
		{"prizeId":5},
		{"prizeId":6,"hour":0},
		{"prizeId":7,"hour":null,"minute":0},
		{"prizeId":8,"hour":24,"minute":0},
		{"prizeId":9,"hour":16,"minute":"60"},
		{"prizeId":10,"hour":-1,"minute":5},
		{"prizeId":11,"hour":16,"minute":2.5},
		{"prizeId":12,"hour":"noon","minute":0},
		{"prizeId":13,"hour":false,"minute":0}
	]}`), now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"16:00", "09:05", "00:00", "23:59", "", "", "", "", "", "", "", "", ""}
	if len(products) != len(want) {
		t.Fatalf("got %d products, want %d", len(products), len(want))
	}
	for i, item := range dto.ToProductResponses(products) {
		if item.RestockTime != want[i] || item.LastStockCheck == nil || !item.LastStockCheck.Equal(now) {
			t.Errorf("prize %s: got %q at %v, want %q at %v", item.PrizeID, item.RestockTime, item.LastStockCheck, want[i], now)
		}
	}
	if products[0].StockStatus != "sold_out" || products[1].StockStatus != "available" {
		t.Fatal("reference times should not determine stock status")
	}
}
