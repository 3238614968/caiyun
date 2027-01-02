package services

import (
	"fmt"
	"testing"
)

func TestExchangeScheduledSeriesTableMatchesMap(t *testing.T) {
	for _, inline := range []bool{false, true} {
		t.Run(fmt.Sprintf("inline=%t", inline), func(t *testing.T) {
			const scopes = 101
			table := exchangeScheduledSeriesTable{overflow: make(map[monthlySeriesGuardKey]string)}
			if inline {
				table.scopes = make([]exchangeScheduledSeriesScope, scopes)
			}
			want := make(map[monthlySeriesGuardKey]string)
			// Every scope crosses the two inline slots; repeated keys must retain
			// their first prize even when the later candidate has a different name.
			for pass := range 3 {
				for scope := range scopes {
					for series := range 17 {
						key := monthlySeriesGuardKey{scope: scope, series: fmt.Sprintf("系列-%d", series)}
						expected, expectedExists := want[key]
						got, exists := table.lookup(key)
						if got != expected || exists != expectedExists {
							t.Fatalf("scope=%d series=%d: got %q/%t, want %q/%t", scope, series, got, exists, expected, expectedExists)
						}
						if !exists {
							prize := fmt.Sprintf("奖品-%d-%d-%d", scope, series, pass)
							if series == 0 {
								prize = "" // empty prize still represents an existing entry
							}
							table.remember(key, prize)
							want[key] = prize
						}
					}
				}
			}
			for key, expected := range want {
				if got, exists := table.lookup(key); !exists || got != expected {
					t.Fatal("table lost a scheduled prize")
				}
			}
		})
	}
}

func TestExchangeScheduledSeriesSmallSetupHasNoHeapAllocations(t *testing.T) {
	if allocations := testing.AllocsPerRun(1000, func() {
		var local [exchangeScheduledSeriesLocalScopes]exchangeScheduledSeriesScope
		table := exchangeScheduledSeriesTable{scopes: local[:], overflow: make(map[monthlySeriesGuardKey]string)}
		key := monthlySeriesGuardKey{scope: 0, series: "音乐"}
		table.remember(key, "first prize")
		if prize, exists := table.lookup(key); !exists || prize != "first prize" {
			t.Fatal("small table lost its first prize")
		}
	}); allocations != 0 {
		t.Fatalf("small table setup allocated: %g", allocations)
	}
}

func TestExchangeScheduledSeriesInlineNeedsNoOverflow(t *testing.T) {
	var local [exchangeScheduledSeriesLocalScopes]exchangeScheduledSeriesScope
	table := exchangeScheduledSeriesTable{scopes: local[:], overflow: make(map[monthlySeriesGuardKey]string)}
	for scope := range local {
		for _, series := range []string{"音乐", "视频"} {
			key := monthlySeriesGuardKey{scope: scope, series: series}
			if _, exists := table.lookup(key); exists {
				t.Fatal("empty table reported an existing series")
			}
			table.remember(key, series)
		}
	}
	if len(table.overflow) != 0 {
		t.Fatal("two series per scope unexpectedly populated the overflow map")
	}
	if allocations := testing.AllocsPerRun(1000, func() {
		if prize, exists := table.lookup(monthlySeriesGuardKey{scope: 0, series: "音乐"}); !exists || prize != "音乐" {
			t.Fatal("inline lookup changed")
		}
	}); allocations != 0 {
		t.Fatalf("inline lookup allocated: %g", allocations)
	}
	for scope := range local {
		table.remember(monthlySeriesGuardKey{scope: scope, series: "咖啡"}, fmt.Sprintf("coffee-%d", scope))
	}
	if len(table.overflow) != len(local) {
		t.Fatal("overflow did not preserve paired-scope isolation")
	}
}
