package repository

import (
	"caiyun/internal/models"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ExchangeTaskScheduleSkip 描述某个任务在当前时间槽被调度层跳过的原因。
type ExchangeTaskScheduleSkip struct {
	TaskID         uint
	RestockCycle   string
	CalendarPolicy string
	Reason         string
}

// CalendarLookup 查询指定日期是否为节假日；found=false 时回退到周末规则。
type CalendarLookup func(time.Time) (isHoliday bool, found bool)

// ShouldRunExchangeTaskAt 判断任务在指定分钟是否应该执行，并返回跳过原因。
func ShouldRunExchangeTaskAt(task *models.ExchangeTask, now time.Time) (bool, string) {
	return ShouldRunExchangeTaskAtWithCalendar(task, now, nil)
}

// ShouldRunExchangeTaskAtWithCalendar 判断时间点和日历策略是否同时满足。
// calendar_policy=all（或空值）不受工作日限制；workday/holiday 分别只在工作日/休息日执行。
func ShouldRunExchangeTaskAtWithCalendar(task *models.ExchangeTask, now time.Time, lookup CalendarLookup) (bool, string) {
	if task == nil {
		return false, "任务为空"
	}
	if matches, reason := matchExchangeTaskTime(task, now); !matches {
		return false, reason
	}
	return calendarAllowsExchangeTask(task, now, lookup)
}

// CalculateExchangeTaskNextRun 计算下一次每日时间点，用于 API 预览。
func CalculateExchangeTaskNextRun(task *models.ExchangeTask, from time.Time) *time.Time {
	return CalculateExchangeTaskNextRunWithCalendar(task, from, nil)
}

// CalculateExchangeTaskNextRunWithCalendar 计算下一次同时满足时间点和日历策略的执行时间。
func CalculateExchangeTaskNextRunWithCalendar(task *models.ExchangeTask, from time.Time, lookup CalendarLookup) *time.Time {
	times := exchangeTaskCandidateTimes(task)
	if len(times) == 0 {
		return nil
	}
	baseDate := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	// 日历表可能连续覆盖多天假期，最多向后查找一年，避免错误地返回假期中的时间点。
	for dayOffset := 0; dayOffset <= 366; dayOffset++ {
		date := baseDate.AddDate(0, 0, dayOffset)
		for _, slot := range times {
			candidate := time.Date(date.Year(), date.Month(), date.Day(), slot.hour, slot.minute, 0, 0, from.Location())
			if candidate.Before(from) {
				continue
			}
			if allowed, _ := calendarAllowsExchangeTask(task, candidate, lookup); allowed {
				return &candidate
			}
		}
	}
	return nil
}

func calendarAllowsExchangeTask(task *models.ExchangeTask, now time.Time, lookup CalendarLookup) (bool, string) {
	policy := strings.ToLower(strings.TrimSpace(task.CalendarPolicy))
	if policy == "" || policy == "all" {
		return true, ""
	}
	holiday, known := taskCalendarStatus(task, now, lookup)
	if !known {
		return false, "无法确定当前日期的日历状态"
	}
	switch policy {
	case "workday", "working_day", "工作日":
		if holiday {
			return false, fmt.Sprintf("%s 为节假日，工作日策略跳过", now.Format("2006-01-02"))
		}
		return true, ""
	case "holiday", "off", "rest", "节假日", "休息日":
		if !holiday {
			return false, fmt.Sprintf("%s 为工作日，节假日策略跳过", now.Format("2006-01-02"))
		}
		return true, ""
	default:
		return false, fmt.Sprintf("不支持的日历策略 %q", task.CalendarPolicy)
	}
}

func taskCalendarStatus(task *models.ExchangeTask, now time.Time, lookup CalendarLookup) (bool, bool) {
	date := now.Format("2006-01-02")
	// 任务级日期是显式例外，优先于全局日历表。
	if dateListContains(task.WorkdayDates, date) {
		return false, true
	}
	if dateListContains(task.HolidayDates, date) {
		return true, true
	}
	if lookup != nil {
		if holiday, found := lookup(now); found {
			return holiday, true
		}
	}
	weekday := now.Weekday()
	return weekday == time.Saturday || weekday == time.Sunday, true
}

func dateListContains(raw, date string) bool {
	for _, value := range splitCSVLike(raw) {
		if value == date {
			return true
		}
	}
	return false
}

func matchExchangeTaskTime(task *models.ExchangeTask, now time.Time) (bool, string) {
	times := exchangeTaskCandidateTimes(task)
	if len(times) == 0 {
		return false, "未配置抢兑时间"
	}
	for _, slot := range times {
		if slot.hour == now.Hour() && slot.minute == now.Minute() {
			return true, ""
		}
	}
	return false, fmt.Sprintf("当前时间 %s 不在任务抢兑时间点内", now.Format("15:04"))
}

type exchangeSlotTime struct{ hour, minute int }

func exchangeTaskCandidateTimes(task *models.ExchangeTask) []exchangeSlotTime {
	if task == nil {
		return nil
	}
	values := splitCSVLike(task.RestockTimes)
	if len(values) <= 1 && strings.TrimSpace(task.ScheduledExchangeTime) != "" {
		values = []string{task.ScheduledExchangeTime}
	}
	if len(values) == 0 {
		if strings.TrimSpace(task.ScheduledExchangeTime) != "" {
			values = append(values, task.ScheduledExchangeTime)
		} else {
			values = append(values, task.ExchangeAccount.ExchangeTime1, task.ExchangeAccount.ExchangeTime2)
		}
	}
	seen := map[string]struct{}{}
	times := make([]exchangeSlotTime, 0, len(values))
	for _, value := range values {
		parsed, ok := parseExchangeHHMM(value)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%02d:%02d", parsed.hour, parsed.minute)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		times = append(times, parsed)
	}
	sort.Slice(times, func(i, j int) bool {
		if times[i].hour == times[j].hour {
			return times[i].minute < times[j].minute
		}
		return times[i].hour < times[j].hour
	})
	return times
}

func parseExchangeHHMM(value string) (exchangeSlotTime, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return exchangeSlotTime{}, false
	}
	for _, layout := range []string{"15:04:05", "15:04"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return exchangeSlotTime{hour: parsed.Hour(), minute: parsed.Minute()}, true
		}
	}
	return exchangeSlotTime{}, false
}

func splitCSVLike(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r' || r == '\t'
	})
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}
