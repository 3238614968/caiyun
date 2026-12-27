package repository

import (
	"strings"
	"testing"
	"time"

	"caiyun/internal/models"

	"gorm.io/gorm"
)

func TestExchangeTaskInsertDistinguishesUnsetTimeFromMidnight(t *testing.T) {
	repo, _, _ := newExchangeClaimSQLRepository(t, "pending")
	for _, task := range []*models.ExchangeTask{
		{}, // use the account rule
		{RestockTimes: "10:00:00,16:00:00"},
		{ScheduledExchangeTime: "00:00:00"},
	} {
		query := repo.db.ToSQL(func(tx *gorm.DB) *gorm.DB { return tx.Create(task) })
		includesTime := strings.Contains(query, "`scheduled_exchange_time`")
		if !strings.HasPrefix(query, "INSERT") || includesTime != (task.ScheduledExchangeTime != "") {
			t.Errorf("unexpected scheduled_exchange_time for %q: %s", task.ScheduledExchangeTime, query)
		}
		if includesTime && !strings.Contains(query, "'00:00:00'") {
			t.Errorf("explicit midnight lost: %s", query)
		}
	}
}

func TestWarmupDecisionUsesRequestedMinuteAndIgnoresUnrelatedTasks(t *testing.T) {
	warmup := time.Date(2026, 9, 30, 17, 50, 30, 0, time.FixedZone("CST", 8*3600))
	slot := time.Date(warmup.Year(), warmup.Month(), warmup.Day(), 17, 51, 0, 0, warmup.Location())
	task := &models.ExchangeTask{RestockTimes: "10:00,17:51", CalendarPolicy: "all"}
	if ok, _ := ShouldRunExchangeTaskAt(task, warmup); ok {
		t.Fatal("fixture must reproduce early-minute mismatch")
	}
	if ok, reason := exchangeTaskSlotDecision(task, slot, nil); !ok {
		t.Fatalf("warmup rejected target slot: %s", reason)
	}
	unrelated := &models.ExchangeTask{RestockTimes: "10:00,17:50"}
	if ok, reason := exchangeTaskSlotDecision(unrelated, slot, nil); ok || reason != "" {
		t.Fatalf("unrelated slot was recorded as a skip: %v %q", ok, reason)
	}
	task.CalendarPolicy = "workday"
	if ok, reason := exchangeTaskSlotDecision(task, slot, func(time.Time) (bool, bool) {
		return true, true
	}); ok || reason == "" {
		t.Fatal("workday policy ran on a holiday")
	}
}

func TestSpecifiedTimeOverridesSingleStaleReservationPreset(t *testing.T) {
	day := time.Date(2026, 9, 30, 17, 51, 0, 0, time.FixedZone("CST", 8*3600))
	task := &models.ExchangeTask{ScheduledExchangeTime: "17:51:00", RestockTimes: "10:30:00"}
	if ok, reason := ShouldRunExchangeTaskAt(task, day); !ok {
		t.Fatalf("old reservation preset overrode visible specified time: %s", reason)
	}
	if ok, _ := ShouldRunExchangeTaskAt(task, day.Add(-7*time.Hour-21*time.Minute)); ok {
		t.Fatal("stale 10:30 preset still executed")
	}
	task.RestockTimes = "10:30:00,16:00:00"
	if ok, _ := ShouldRunExchangeTaskAt(task, day); ok {
		t.Fatal("an explicitly configured multi-slot schedule must still take priority")
	}
}

func TestSlotDecisionUsesTaskTimeBeforeRuleTime(t *testing.T) {
	task := &models.ExchangeTask{ScheduledExchangeTime: "10:30:00", ExchangeAccount: models.ExchangeAccount{ExchangeTime1: "10:00:00", ExchangeTime2: "16:00"}}
	slot := time.Date(2026, 6, 27, 10, 30, 0, 0, time.Local)
	if ok, reason := exchangeTaskSlotDecision(task, slot, nil); !ok || reason != "" {
		t.Fatalf("task time lost its precedence: ok=%t reason=%q", ok, reason)
	}
	if ok, _ := exchangeTaskSlotDecision(task, slot.Add(-30*time.Minute), nil); ok {
		t.Fatal("task used the rule's earlier time")
	}
	task.ScheduledExchangeTime = ""
	if ok, reason := exchangeTaskSlotDecision(task, slot.Add(5*time.Hour+30*time.Minute), nil); !ok || reason != "" {
		t.Fatalf("task without a time did not fall back to rule: ok=%t reason=%q", ok, reason)
	}
}

func TestAllDaysPolicyDoesNotReadHolidayDatabase(t *testing.T) {
	if ok, _ := ShouldRunExchangeTaskAtWithCalendar(&models.ExchangeTask{ScheduledExchangeTime: "17:51"}, time.Date(2026, 9, 30, 17, 51, 0, 0, time.UTC), func(time.Time) (bool, bool) {
		t.Fatal("all-day policy performed an unnecessary holiday query")
		return false, false
	}); !ok {
		t.Fatal("all-day schedule did not match")
	}
}
