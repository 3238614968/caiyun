package handlers

import "testing"

func TestExchangeRequestPreservesCalendarOptionsButIgnoresCron(t *testing.T) {
	times, cron, policy, holidays, workdays, err := normalizeExchangeScheduleExtras([]string{"10:00", "16:00", "10:00:00"}, "invalid cron", "workday", []string{"2026-10-01"}, []string{"2026-10-10"})
	if err != nil || times != "10:00:00,16:00:00" || cron != "" || policy != "workday" || holidays != "2026-10-01" || workdays != "2026-10-10" {
		t.Fatalf("calendar options not preserved: %q %q %q %q %q %v", times, cron, policy, holidays, workdays, err)
	}
	if _, _, _, _, _, err := normalizeExchangeScheduleExtras(nil, "", "invalid policy", nil, nil); err == nil {
		t.Fatal("invalid calendar policy accepted")
	}
	if _, _, _, _, _, err := normalizeExchangeScheduleExtras(nil, "", "all", []string{"invalid date"}, nil); err == nil {
		t.Fatal("invalid calendar date accepted")
	}
	invalidDay := 99
	cycle, weekday, day, err := normalizeRestockConfig("invalid cycle", &invalidDay, &invalidDay)
	if err != nil || cycle != "daily" || weekday != nil || day != nil {
		t.Fatal("recurrence options still restrict daily exchange")
	}
	if _, _, _, _, _, err := normalizeExchangeScheduleExtras([]string{"25:00"}, "", "", nil, nil); err == nil {
		t.Fatal("invalid exchange time accepted")
	}
}
