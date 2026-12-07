package repository

import (
	"caiyun/internal/models"
	"testing"
	"time"
)

func TestDailyExchangeHonorsCalendarPolicy(t *testing.T) {
	holiday := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	workday := &models.ExchangeTask{RestockTimes: "10:00", CalendarPolicy: "workday"}
	if ok, reason := ShouldRunExchangeTaskAtWithCalendar(workday, holiday, func(time.Time) (bool, bool) {
		return true, true
	}); ok || reason == "" {
		t.Fatalf("workday task ran on holiday: %v %q", ok, reason)
	}
	holidayTask := &models.ExchangeTask{RestockTimes: "10:00", CalendarPolicy: "holiday"}
	if ok, reason := ShouldRunExchangeTaskAtWithCalendar(holidayTask, holiday, func(time.Time) (bool, bool) {
		return true, true
	}); !ok || reason != "" {
		t.Fatalf("holiday task did not run: %v %q", ok, reason)
	}
	if ok, reason := ShouldRunExchangeTaskAtWithCalendar(&models.ExchangeTask{RestockTimes: "10:00", CalendarPolicy: "all"}, holiday, func(time.Time) (bool, bool) {
		t.Fatal("all policy queried calendar")
		return true, true
	}); !ok || reason != "" {
		t.Fatalf("all policy was restricted: %v %q", ok, reason)
	}
}

func TestDailyExchangeUsesTaskDateOverrides(t *testing.T) {
	day := time.Date(2026, 10, 4, 10, 0, 0, 0, time.UTC) // Sunday
	task := &models.ExchangeTask{
		RestockTimes: "10:00", CalendarPolicy: "workday",
		WorkdayDates: "2026-10-04",
	}
	if ok, reason := ShouldRunExchangeTaskAtWithCalendar(task, day, nil); !ok || reason != "" {
		t.Fatalf("explicit workday override was skipped: %v %q", ok, reason)
	}
}

func TestDailyNextRunSkipsCalendarBlockedDates(t *testing.T) {
	task := &models.ExchangeTask{RestockTimes: "00:00,10:00", CalendarPolicy: "workday"}
	from := time.Date(2026, 10, 2, 11, 0, 0, 0, time.UTC) // Friday
	next := CalculateExchangeTaskNextRunWithCalendar(task, from, func(day time.Time) (bool, bool) {
		return day.Weekday() == time.Saturday || day.Weekday() == time.Sunday, true
	})
	want := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC) // Monday
	if next == nil || !next.Equal(want) {
		t.Fatalf("next run = %v, want %s", next, want.Format(time.RFC3339))
	}
}

func TestDailyNextRunUsesNextSelectedSlotIncludingMidnight(t *testing.T) {
	task := &models.ExchangeTask{RestockTimes: "16:00,00:00,10:00", CalendarPolicy: "all", CustomCron: "30 9 * * 5", RestockCycle: "monthly"}
	for _, tc := range []struct{ from, want string }{
		{"2026-10-01T09:59:00Z", "2026-10-01T10:00:00Z"},
		{"2026-10-01T10:00:01Z", "2026-10-01T16:00:00Z"},
		{"2026-10-01T16:01:00Z", "2026-10-02T00:00:00Z"},
	} {
		from, _ := time.Parse(time.RFC3339, tc.from)
		want, _ := time.Parse(time.RFC3339, tc.want)
		next := CalculateExchangeTaskNextRun(task, from)
		if next == nil || !next.Equal(want) {
			t.Fatalf("from=%s got=%v want=%s", from, next, want)
		}
	}
}
