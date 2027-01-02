package services

import (
	"fmt"
	"log"
	"slices"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
)

// Independent copy of the merged 89a1131 filter, including its original
// candidate/key layout. Keep it unchanged for behavioral and allocation
// comparisons; do not implement the oracle using the new candidate helpers.
func (s *ExchangeScheduler) filterMonthlyCandidatesLegacy(slot string, tasks []*models.ExchangeTask) []*models.ExchangeTask {
	if len(tasks) == 0 {
		return tasks
	}

	type guardKey struct {
		scope  repository.ExchangeRecordScope
		series string
	}
	type candidate struct {
		task        *models.ExchangeTask
		key         guardKey
		seriesLabel string
	}
	candidates := make([]candidate, 0, len(tasks))
	scopes := make([]repository.ExchangeRecordScope, 0, len(tasks))
	seenScopes := make(map[repository.ExchangeRecordScope]bool)
	for _, task := range tasks {
		if task == nil {
			continue
		}
		series := exchangeMonthlySeriesForProduct(exchangeTaskProductSnapshot(s.productRepo, task), task.PrizeName)
		scope := repository.ExchangeRecordScope{UserID: task.UserID, RuleID: task.ExchangeAccountID}
		candidates = append(candidates, candidate{task: task, key: guardKey{scope: scope, series: series.Key}, seriesLabel: series.Label})
		if series.Key != "" && !seenScopes[scope] {
			seenScopes[scope] = true
			scopes = append(scopes, scope)
		}
	}

	start, end := exchangeMonthlyWindow(time.Now())
	locked := make(map[guardKey]*repository.ExchangeMonthlyGuardRow)
	if s.exchangeRecordRepo != nil {
		for batch := range slices.Chunk(scopes, monthlyGuardScopeBatchSize) {
			records, err := s.exchangeRecordRepo.WithContext(s.executionContext()).FindMonthlyGuardRows(batch, start, end)
			if err != nil {
				log.Printf("【抢兑月度保护】%s 批量查询本月记录失败，保留执行前复核: %v", slot, err)
				continue
			}
			for _, record := range records {
				if record == nil || !exchangeReceiptLocksMonthlySeries(record.Status, record.Outcome, record.Message) {
					continue
				}
				series := exchangeMonthlySeriesForGuardRow(record)
				key := guardKey{
					scope: repository.ExchangeRecordScope{UserID: record.UserID, RuleID: record.ExchangeAccountID}, series: series.Key,
				}
				if locked[key] == nil {
					locked[key] = record
				}
			}
		}
	}

	filtered := make([]*models.ExchangeTask, 0, len(candidates))
	scheduledCapacity := 0
	if len(locked) == 0 {
		scheduledCapacity = len(scopes)
	}
	scheduledSeries := make(map[guardKey]string, scheduledCapacity)
	for _, item := range candidates {
		task := item.task
		if item.key.series == "" {
			filtered = append(filtered, task)
			continue
		}
		if scheduledPrize, exists := scheduledSeries[item.key]; exists {
			reason := fmt.Sprintf("%s 同一账号同系列已安排任务「%s」，跳过「%s」，避免同月重复兑换",
				slot, scheduledPrize, task.PrizeName)
			s.annotateMonthlySeriesSkip(task, reason)
			continue
		}
		if record := locked[item.key]; record != nil {
			series := exchangeMonthlySeries{Key: item.key.series, Label: item.seriesLabel}
			s.annotateMonthlySeriesSkip(task, monthlyGuardRowBlockReason(task, series, record, end))
			continue
		}
		scheduledSeries[item.key] = task.PrizeName
		filtered = append(filtered, task)
	}
	return filtered
}
