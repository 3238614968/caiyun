package services

import (
	"testing"
	"time"

	"caiyun/internal/models"
)

func TestExchangeRuntimePreviewUsesWorkerClockAndOnlyRunnableTasks(t *testing.T) {
	now := time.Date(2026, 12, 27, 7, 58, 0, 0, time.UTC) // 15:58 in Beijing
	base := models.ExchangeTask{
		Status: "pending", TaskType: "fixed", RestockTimes: "10:00:00,16:00:00",
		ExchangeAccount: models.ExchangeAccount{IsActive: true, Account: models.Account{IsActive: true}},
		Product:         models.Product{RestockTime: "17:00"},
	}
	service := &ExchangeService{}
	service.fillExchangeTaskRuntimePreview([]*models.ExchangeTask{&base}, now)
	if base.NextRunAt == nil || !base.NextRunAt.Equal(now.Add(2*time.Minute)) || base.NextRunAt.Hour() != 16 {
		t.Fatalf("next run = %v, want selected 16:00 Beijing slot", base.NextRunAt)
	}
	for _, status := range []string{"failed", "completed", "canceled", "running"} {
		task := base
		task.Status = status
		service.fillExchangeTaskRuntimePreview([]*models.ExchangeTask{&task}, now)
		if task.NextRunAt != nil {
			t.Errorf("%s task shows a future slot", status)
		}
	}
	unknown, inactiveRule, inactiveAccount := base, base, base
	unknown.Outcome = string(models.ExchangeOutcomeUnknown)
	inactiveRule.ExchangeAccount.IsActive = false
	inactiveAccount.ExchangeAccount.Account.IsActive = false
	service.fillExchangeTaskRuntimePreview([]*models.ExchangeTask{&unknown, &inactiveRule, &inactiveAccount}, now)
	if unknown.NextRunAt != nil || inactiveRule.NextRunAt != nil || inactiveAccount.NextRunAt != nil || inactiveRule.SkipReason == "" || inactiveAccount.SkipReason == "" {
		t.Fatal("blocked tasks should have no next run and inactive rules/accounts should explain why")
	}
}

func TestTaskCreationKeepsDailySlotsWhenLegacyCronIsPresent(t *testing.T) {
	day := 99
	options := ExchangeTaskCreateOptions{
		TaskType: "long_term", RestockTimes: "10:00:00,16:00:00",
		CustomCron: "30 9 * * 5", RestockCycle: "weekly", RestockWeekday: &day,
		RestockDayOfMonth: &day, CalendarPolicy: "holiday", HolidayDates: "invalid", WorkdayDates: "invalid",
	}.withDefaults()
	if options.RestockTimes != "10:00:00,16:00:00" || options.CustomCron != "" || options.RestockCycle != "daily" || options.CalendarPolicy != "holiday" || options.RestockWeekday != nil || options.RestockDayOfMonth != nil || options.HolidayDates != "" || options.WorkdayDates != "" {
		t.Fatalf("selected slots or calendar defaults not applied: %+v", options)
	}
}

func TestLongTermExchangeContinuesAfterSoldOutAndExhaustedSlotRetries(t *testing.T) {
	task := &models.ExchangeTask{TaskType: "long_term", MaxAttempts: 1, AttemptedCount: 20, MaxRetries: 3}
	for _, reason := range []string{"奖品单日已耗尽", "奖品已兑完", "库存不足", "活动异常，请稍后重试！Error Code：GK", "云朵不足"} {
		task.RetryCount = 3
		if got := exchangeTaskFinalStatus(task, rejectedExchangeResult(reason, 0, false)); got != models.ExchangeTaskPending {
			t.Fatalf("long-term task stopped after %q: %s", reason, got)
		}
	}
	if got := exchangeTaskFinalStatus(task, acceptedExchangeResult("兑换成功", 0)); got != models.ExchangeTaskPending {
		t.Fatal("long-term task stopped after success")
	}
	if got := exchangeTaskFinalStatus(task, unknownExchangeResult("兑换结果待确认", 0)); got != models.ExchangeTaskFailed {
		t.Fatal("uncertain acceptance was scheduled again")
	}
	task.TaskType = "fixed"
	if got := exchangeTaskFinalStatus(task, rejectedExchangeResult("云朵不足", 0, true)); got != models.ExchangeTaskFailed {
		t.Fatal("single-run task repeated after a failed attempt")
	}
	if got := exchangeTaskFinalStatus(task, acceptedExchangeResult("兑换成功", 0)); got != models.ExchangeTaskCompleted {
		t.Fatal("single-run task repeated after success")
	}
}
