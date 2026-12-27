package services

import (
	"testing"
	"time"
)

func TestScheduledSlots(t *testing.T) {
	executeAt := time.Date(2026, 6, 6, 10, 0, 0, 0, time.Local)
	hour, minute, ok := scheduledExecuteSlot(executeAt)
	if !ok || hour != 10 || minute != 0 {
		t.Fatalf("scheduledExecuteSlot() = %d:%d %t, want 10:0 true", hour, minute, ok)
	}

	notExactSecond := time.Date(2026, 6, 6, 10, 0, 1, 0, time.Local)
	if _, _, ok := scheduledExecuteSlot(notExactSecond); ok {
		t.Fatal("scheduledExecuteSlot should only trigger at second 0")
	}
}
