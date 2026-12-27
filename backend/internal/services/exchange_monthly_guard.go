package services

import (
	"caiyun/internal/models"
	"caiyun/internal/repository"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

type exchangeMonthlySeries struct {
	Key   string
	Label string
}

type monthlySeriesGuardKey struct {
	scope  int // invocation-local index of the paired owner/rule scope
	series string
}

const monthlyGuardScopeBatchSize = 100

var exchangeSeriesTextReplacer = strings.NewReplacer(
	" ", "", "\t", "", "\r", "", "\n", "", "　", "", "-", "", "_", "",
)

func exchangeMonthlyWindow(now time.Time) (time.Time, time.Time) {
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	return start, start.AddDate(0, 1, 0)
}

func exchangeMonthlySeriesLockTTL(now time.Time) time.Duration {
	_, end := exchangeMonthlyWindow(now)
	ttl := end.Sub(now) + time.Hour
	if ttl <= 0 {
		return time.Hour
	}
	return ttl
}

func exchangeMonthlySeriesForProduct(product *models.Product, prizeName string) exchangeMonthlySeries {
	if product != nil {
		category := strings.TrimSpace(product.Category)
		if category != "" && !strings.HasPrefix(category, "未知分类") {
			return exchangeCategoryMonthlySeries(category)
		}
	}

	name := normalizeExchangeSeriesText(prizeName)
	switch {
	case strings.Contains(name, "音乐") ||
		strings.Contains(name, "绿钻") ||
		strings.Contains(name, "qq音乐") ||
		strings.Contains(name, "酷狗") ||
		strings.Contains(name, "酷我") ||
		strings.Contains(name, "网易云"):
		return exchangeCategoryMonthlySeries("音乐类会员")
	case strings.Contains(name, "视频") ||
		strings.Contains(name, "腾讯视频") ||
		strings.Contains(name, "爱奇艺") ||
		strings.Contains(name, "优酷") ||
		strings.Contains(name, "芒果"):
		return exchangeCategoryMonthlySeries("视频类会员")
	case strings.Contains(name, "流量"):
		return exchangeCategoryMonthlySeries("全国通用流量权益")
	case strings.Contains(name, "外卖") || strings.Contains(name, "美食"):
		return exchangeCategoryMonthlySeries("外卖美食权益")
	case strings.Contains(name, "奶茶") || strings.Contains(name, "饮品"):
		return exchangeCategoryMonthlySeries("奶茶饮品权益")
	case strings.Contains(name, "咖啡"):
		return exchangeCategoryMonthlySeries("咖啡饮品权益")
	}

	if name == "" {
		return exchangeMonthlySeries{}
	}
	return exchangeMonthlySeries{
		Key:   "product:" + name,
		Label: strings.TrimSpace(prizeName),
	}
}

func exchangeCategoryMonthlySeries(category string) exchangeMonthlySeries {
	category = strings.TrimSpace(category)
	return exchangeMonthlySeries{
		Key:   "category:" + normalizeExchangeSeriesText(category),
		Label: category,
	}
}

func normalizeExchangeSeriesText(text string) string {
	// Keep lowercase/UTF-8 decoding and trim in their original order. The
	// generic replacer allocates even for canonical categories with no match.
	text = strings.TrimSpace(strings.ToLower(text))
	if !strings.ContainsAny(text, " \t\r\n-_") && !strings.Contains(text, "　") {
		return text
	}
	return exchangeSeriesTextReplacer.Replace(text)
}

func isExchangeMonthlySeriesLockMessage(message string) bool {
	// All receipt/coordination markers below are uncased Chinese. Canonical
	// messages need no lowercase, trim or replacement allocations. If removing
	// separators could join a marker, preserve the original normalization order
	// (including decoding malformed UTF-8 before removing separators).
	msg := message
	if strings.ContainsAny(msg, " \t\r\n-_") || strings.Contains(msg, "　") {
		msg = normalizeExchangeSeriesText(msg)
	}
	// Every positive marker contains either 月 or 重复. This common failure
	// path can return before scanning all receipt and coordination markers.
	if !strings.Contains(msg, "月") && !strings.Contains(msg, "重复") {
		return false
	}
	// Scheduler coordination is not an upstream receipt. Old failure rows may
	// contain these messages; they must not suppress a whole month's attempts.
	for _, marker := range []string{"已安排任务", "正在抢兑", "避免同月重复兑换", "获取本月同系列抢兑锁失败", "跳过本次执行"} {
		if strings.Contains(msg, marker) {
			return false
		}
	}

	patterns := []string{
		"本月已兑换",
		"本月已兑",
		"本月限兑",
		"本月限购",
		"每月限兑",
		"每月限购",
		"每月只能",
		"该类商品本月",
		"该类型商品本月",
		"重复兑换",
		"重复兑奖",
	}
	for _, pattern := range patterns {
		// These fixed markers are already normalized.
		if strings.Contains(msg, pattern) {
			return true
		}
	}
	return false
}

func exchangeRecordLocksMonthlySeries(record *models.ExchangeRecord) bool {
	return record != nil && exchangeReceiptLocksMonthlySeries(record.Status, record.Outcome, record.Message)
}

func exchangeReceiptLocksMonthlySeries(status, outcome, message string) bool {
	if outcome == string(models.ExchangeOutcomeUnknown) {
		return true
	}
	if status == string(models.ExchangeRecordSuccess) {
		return true
	}
	return isExchangeMonthlySeriesLockMessage(message)
}

func exchangeMonthlySeriesForGuardRow(row *repository.ExchangeMonthlyGuardRow) exchangeMonthlySeries {
	return exchangeMonthlySeriesForProduct(&models.Product{Category: row.ProductCategory}, row.PrizeName)
}

func monthlyGuardRowBlockReason(task *models.ExchangeTask, series exchangeMonthlySeries, row *repository.ExchangeMonthlyGuardRow, end time.Time) string {
	// A stack-only snapshot lets both representations use the same explanation.
	// This runs for blocked tasks, never for every ordinary failed history row.
	record := models.ExchangeRecord{PrizeName: row.PrizeName, Status: row.Status, Message: row.Message}
	return monthlySeriesBlockReason(task, series, &record, end)
}

func exchangeRecordLockReason(record *models.ExchangeRecord) string {
	if record == nil {
		return "已锁定"
	}
	if record.Status == string(models.ExchangeRecordSuccess) {
		return "已成功兑换"
	}
	if strings.TrimSpace(record.Message) != "" {
		return record.Message
	}
	return "已锁定"
}

func shouldSkipExchangeMonthlySeries(
	recordRepo *repository.ExchangeRecordRepository,
	productRepo *repository.ProductRepository,
	task *models.ExchangeTask,
	now time.Time,
) (bool, string, error) {
	if recordRepo == nil || task == nil {
		return false, "", nil
	}

	taskProduct := exchangeTaskProductSnapshot(productRepo, task)
	taskSeries := exchangeMonthlySeriesForProduct(taskProduct, task.PrizeName)
	if taskSeries.Key == "" {
		return false, "", nil
	}

	start, end := exchangeMonthlyWindow(now)
	records, err := recordRepo.FindMonthlyGuardRows([]repository.ExchangeRecordScope{
		{UserID: task.UserID, RuleID: task.ExchangeAccountID},
	}, start, end)
	if err != nil {
		return false, "", err
	}

	for _, record := range records {
		if record == nil || !exchangeReceiptLocksMonthlySeries(record.Status, record.Outcome, record.Message) {
			continue
		}

		if exchangeMonthlySeriesForGuardRow(record).Key == taskSeries.Key {
			return true, monthlyGuardRowBlockReason(task, taskSeries, record, end), nil
		}
	}

	return false, "", nil
}

func exchangeMonthlySeriesLockKey(userID, exchangeAccountID uint, series exchangeMonthlySeries, now time.Time) string {
	yearMonth := now.Format("2006-01")
	return fmt.Sprintf("exchange:series:%d:%d:%s:%s", userID, exchangeAccountID, yearMonth, series.Key)
}

// acquireMonthlySeriesLock owns the shared monthly-series lease behavior for
// both direct ExchangeService execution and ExchangeScheduler execution.
func acquireMonthlySeriesLock(lockStore schedulerLeaseStore, productRepo *repository.ProductRepository, task *models.ExchangeTask, now time.Time) (bool, func(), string) {
	if task == nil {
		return true, func() {}, ""
	}
	if lockStore == nil {
		log.Printf("【抢兑月度保护】任务 %d 未配置分布式锁，仅使用记录查询保护", task.ID)
		return true, func() {}, ""
	}

	taskProduct := exchangeTaskProductSnapshot(productRepo, task)
	series := exchangeMonthlySeriesForProduct(taskProduct, task.PrizeName)
	if series.Key == "" {
		return true, func() {}, ""
	}

	key := exchangeMonthlySeriesLockKey(task.UserID, task.ExchangeAccountID, series, now)
	owner := randomLockValue(0)
	locked, err := lockStore.SetNX(key, owner, exchangeMonthlySeriesLockTTL(now))
	if err != nil {
		reason := fmt.Sprintf("获取本月同系列抢兑锁失败: %v", err)
		log.Printf("【抢兑月度保护】任务 %d %s", task.ID, reason)
		return false, func() {}, reason
	}
	if !locked {
		label := series.Label
		if label == "" {
			label = task.PrizeName
		}
		reason := fmt.Sprintf("本月%s已有任务正在抢兑或已锁定，跳过本次执行", label)
		log.Printf("【抢兑月度保护】任务 %d %s", task.ID, reason)
		return false, func() {}, reason
	}

	release := func() {
		if _, err := lockStore.DelIfValue(key, owner); err != nil {
			log.Printf("【抢兑月度保护】任务 %d 释放同系列锁失败: %v", task.ID, err)
		}
	}
	return true, release, ""
}

func exchangeTaskProductSnapshot(productRepo *repository.ProductRepository, task *models.ExchangeTask) *models.Product {
	if task == nil {
		return nil
	}
	if task.Product.ID > 0 {
		return &task.Product
	}
	if productRepo == nil || task.ProductID == 0 {
		return nil
	}
	product, err := productRepo.GetByID(task.ProductID)
	if err != nil {
		return nil
	}
	task.Product = *product
	return product
}

func monthlySeriesBlockReason(task *models.ExchangeTask, series exchangeMonthlySeries, record *models.ExchangeRecord, end time.Time) string {
	label := series.Label
	if label == "" {
		label = task.PrizeName
	}
	sourceName := strings.TrimSpace(record.PrizeName)
	if sourceName == "" {
		sourceName = task.PrizeName
	}
	return fmt.Sprintf("本月%s已锁定（%s：%s），跳过至 %s 后再尝试",
		label, sourceName, exchangeRecordLockReason(record), end.Format("2006-01-02"))
}

func (s *ExchangeService) monthlySeriesSkipReason(task *models.ExchangeTask) (bool, string) {
	skip, reason, err := shouldSkipExchangeMonthlySeries(s.exchangeRecordRepo, s.productRepo, task, time.Now())
	if err != nil {
		log.Printf("【抢兑月度保护】任务 %d 查询本月同系列记录失败，继续执行: %v", task.ID, err)
		return false, ""
	}
	return skip, reason
}

func (s *ExchangeScheduler) monthlySeriesSkipReason(task *models.ExchangeTask) (bool, string) {
	skip, reason, err := shouldSkipExchangeMonthlySeries(s.exchangeRecordRepo, s.productRepo, task, time.Now())
	if err != nil {
		log.Printf("【抢兑月度保护】任务 %d 查询本月同系列记录失败，继续执行: %v", task.ID, err)
		return false, ""
	}
	return skip, reason
}

func (s *ExchangeScheduler) filterTasksByMonthlySeriesGuard(slot string, tasks []*models.ExchangeTask) []*models.ExchangeTask {
	if len(tasks) == 0 {
		return tasks
	}

	type candidate struct {
		task        *models.ExchangeTask
		key         monthlySeriesGuardKey
		seriesLabel string
	}
	candidates := make([]candidate, 0, len(tasks))
	scopes := make([]repository.ExchangeRecordScope, 0, len(tasks))
	scopeIndexes := make(map[repository.ExchangeRecordScope]int)
	var memo exchangeCandidateSeriesMemo
	for _, task := range tasks {
		if task == nil {
			continue
		}
		// Still refresh each product independently. Only pure classification
		// may reuse a raw category/name pair within this invocation.
		series := memo.get(exchangeTaskProductSnapshot(s.productRepo, task), task.PrizeName)
		scopeIndex := 0
		if series.Key != "" {
			scope := repository.ExchangeRecordScope{UserID: task.UserID, RuleID: task.ExchangeAccountID}
			var exists bool
			scopeIndex, exists = scopeIndexes[scope]
			if !exists {
				scopeIndex = len(scopes)
				scopeIndexes[scope] = scopeIndex
				scopes = append(scopes, scope)
			}
		}
		// Preserve pre-query scope/series/label snapshots, not mutable task fields.
		candidates = append(candidates, candidate{task: task, key: monthlySeriesGuardKey{scope: scopeIndex, series: series.Key}, seriesLabel: series.Label})
	}

	// This index lives only for this batch. Every task still rechecks records
	// and acquires its distributed monthly lock immediately before execution.
	start, end := exchangeMonthlyWindow(time.Now())
	locked := make(map[monthlySeriesGuardKey]*repository.ExchangeMonthlyGuardRow)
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
				scopeIndex, exists := scopeIndexes[repository.ExchangeRecordScope{UserID: record.UserID, RuleID: record.ExchangeAccountID}]
				if !exists {
					continue
				}
				series := exchangeMonthlySeriesForGuardRow(record)
				key := monthlySeriesGuardKey{scope: scopeIndex, series: series.Key}
				if locked[key] == nil {
					locked[key] = record // newest matching receipt, as in the per-task guard
				}
			}
		}
	}

	filtered := make([]*models.ExchangeTask, 0, len(candidates))
	var localScheduled [exchangeScheduledSeriesLocalScopes]exchangeScheduledSeriesScope
	scheduledSeries := exchangeScheduledSeriesTable{overflow: make(map[monthlySeriesGuardKey]string)}
	// Without blocking receipts every queried scope schedules at least one
	// series. Reserve two inline entries per scope, not per duplicate task.
	// Mixed/blocked history retains lazy map growth instead of a scope array.
	if len(locked) == 0 {
		if len(scopes) <= len(localScheduled) {
			scheduledSeries.scopes = localScheduled[:len(scopes)]
		} else {
			scheduledSeries.scopes = make([]exchangeScheduledSeriesScope, len(scopes))
		}
	}
	for _, item := range candidates {
		task := item.task
		if item.key.series == "" {
			filtered = append(filtered, task)
			continue
		}
		if scheduledPrize, exists := scheduledSeries.lookup(item.key); exists {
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
		scheduledSeries.remember(item.key, task.PrizeName)
		filtered = append(filtered, task)
	}
	return filtered
}

func (s *ExchangeScheduler) annotateMonthlySeriesSkip(task *models.ExchangeTask, reason string) {
	// Repeated warm-up checks need not rewrite an unchanged explanation.
	if s.exchangeTaskRepo != nil && task.LastResult != reason {
		_, _ = s.exchangeTaskRepo.WithContext(s.executionContext()).UpdatePendingLastResult(task.ID, reason)
	}
	log.Printf("【抢兑月度保护】任务 %d 跳过: %s", task.ID, reason)
}
