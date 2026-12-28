package services

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	coretasks "caiyun/internal/core/tasks"
	"caiyun/internal/models"
	"caiyun/internal/repository"
	"caiyun/internal/version"
)

func resolveConfiguredTaskCodes(taskConfigRepo *repository.TaskConfigRepository) []string {
	codes, err := loadConfiguredTaskCodes(taskConfigRepo)
	if err != nil {
		log.Printf("读取任务批次配置失败: %v", err)
	}
	return codes
}

func loadConfiguredTaskCodes(taskConfigRepo *repository.TaskConfigRepository) ([]string, error) {
	if taskConfigRepo == nil {
		return defaultTaskCatalog.DefaultBatchCodes(), nil
	}

	configs, err := taskConfigRepo.List()
	if err != nil {
		return []string{}, fmt.Errorf("读取任务配置: %w", err)
	}
	if len(configs) == 0 {
		return defaultTaskCatalog.DefaultBatchCodes(), nil
	}

	if !taskConfigRepo.HasBatchColumn() {
		return resolveLegacyEnabledCodes(configs), nil
	}
	// An explicitly empty batch means that no tasks are enabled for batching.
	return defaultTaskCatalog.ResolveBatchCodes(configs), nil
}

func resolveLegacyEnabledCodes(configs []*models.TaskConfig) []string {
	sorted := make([]*models.TaskConfig, 0, len(configs))
	for _, cfg := range configs {
		if cfg != nil {
			sorted = append(sorted, cfg)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].SortOrder == sorted[j].SortOrder {
			return sorted[i].TaskType < sorted[j].TaskType
		}
		return sorted[i].SortOrder < sorted[j].SortOrder
	})

	result := make([]string, 0, len(sorted))
	seen := make(map[string]bool, len(sorted))
	for _, cfg := range sorted {
		if cfg == nil || !cfg.IsEnabled {
			continue
		}
		code := defaultTaskCatalog.Normalize(cfg.TaskType)
		if code == "" || seen[code] {
			continue
		}
		if def, ok := defaultTaskCatalog.Get(code); !ok || !def.RunInBatch {
			continue
		}
		seen[code] = true
		result = append(result, code)
	}
	return result
}

func buildAccountScopedStorage(base coretasks.Storage, accountID uint) coretasks.Storage {
	if base == nil {
		return coretasks.NewMemoryStore()
	}

	store := coretasks.NewScopedStorage(base, fmt.Sprintf("account:%d", accountID))
	coretasks.ResetKeys(store, coretasks.KeyAISessions, coretasks.KeyAICloudNum, coretasks.KeyUserID)
	return store
}

func (r *TaskRunner) RunSelected(taskCodes []string) []TaskResult {
	return r.RunSelectedContext(context.Background(), taskCodes)
}

// RunSelectedContext 在任务边界响应取消，并将 ctx 交给支持上下文的活动执行器。
// 遗留执行器仍由自身 HTTP 超时兜底；ctx 到期后不会继续启动后续任务。
func (r *TaskRunner) RunSelectedContext(ctx context.Context, taskCodes []string) []TaskResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if taskCodes == nil {
		taskCodes = defaultTaskCatalog.DefaultBatchCodes()
	}
	taskCodes = orderTaskCompletionPhases(taskCodes)

	results := make([]TaskResult, 0, len(taskCodes))
	if len(taskCodes) == 0 {
		return results
	}
	r.initialCloudCount, r.initialCloudKnown = r.getCurrentCloudCount()

	for _, code := range taskCodes {
		if err := ctx.Err(); err != nil {
			taskType := defaultTaskCatalog.Normalize(code)
			if taskType == "" {
				taskType = code
			}
			results = append(results, TaskResult{TaskType: taskType, Status: "failed", Message: err.Error()})
			break
		}

		normalizedCode := defaultTaskCatalog.Normalize(code)
		if normalizedCode == "" {
			results = append(results, TaskResult{TaskType: code, Status: "failed", Message: "任务编码为空"})
			continue
		}

		if r.disabledTasks != nil && r.disabledTasks[normalizedCode] {
			results = append(results, TaskResult{TaskType: normalizedCode, Status: "skipped", Message: "任务已下架"})
			continue
		}

		snapshot := r.logger.Snapshot()
		result, err := defaultTaskCatalog.ExecuteContext(ctx, r, normalizedCode)
		if err != nil {
			if result == nil {
				result = &TaskResult{TaskType: normalizedCode, Status: "failed", Message: err.Error()}
			} else {
				result.Status = "failed"
				if strings.TrimSpace(result.Message) == "" {
					result.Message = err.Error()
				}
			}
		} else if result != nil {
			if hasErrors, lastErr := r.logger.ErrorsSince(snapshot); hasErrors && (result.Status == "" || result.Status == "success") {
				result.Status = "failed"
				if lastErr == "" {
					lastErr = "任务执行过程中出现错误"
				}
				if strings.TrimSpace(result.Message) == "" || strings.Contains(result.Message, "执行成功") {
					result.Message = lastErr
				}
			}
		}

		if result == nil {
			result = &TaskResult{TaskType: normalizedCode, Status: "failed", Message: "任务返回为空"}
		}
		result.Message = version.Annotate(result.Message)
		results = append(results, *result)
	}

	r.finalCloudCount, r.finalCloudKnown = r.getCurrentCloudCount()
	return results
}

func (r *TaskRunner) runTaskExpansionRewardTask() *TaskResult {
	startTime := time.Now()
	task := coretasks.NewTaskExpansionRewardTask(r.httpClient, r.logger).SetStorage(r.storage)
	err := task.Run()
	duration := time.Since(startTime).Milliseconds()

	result := &TaskResult{
		TaskType:      "task_expansion_reward",
		ExecutionTime: int(duration),
	}
	if err != nil {
		result.Status = "failed"
		result.Message = err.Error()
	} else {
		result.Status = "success"
		result.Message = "备份翻倍奖励执行成功"
		if task.Pending() {
			result.Status = "pending"
			result.Message = "本月尚未满足真实自动备份条件，待完成后领取翻倍奖励"
		}
	}
	return result
}

func (r *TaskRunner) runCloudMultipleTask() *TaskResult {
	startTime := time.Now()
	task := coretasks.NewCloudMultipleTask(r.httpClient, r.logger)
	err := task.Run()
	duration := time.Since(startTime).Milliseconds()

	result := &TaskResult{
		TaskType:      "cloud_multiple",
		ExecutionTime: int(duration),
	}
	if err != nil {
		result.Status = "failed"
		result.Message = err.Error()
		return result
	}

	result.Status = "success"
	result.Message = task.Message()
	if task.Pending() {
		result.Status = "pending"
	}
	if strings.TrimSpace(result.Message) == "" {
		result.Message = "云朵翻倍执行成功"
	}
	return result
}

func (r *TaskRunner) runAfterTaskTask() *TaskResult {
	startTime := time.Now()
	err := r.runAfterTaskCleanup()
	duration := time.Since(startTime).Milliseconds()

	result := &TaskResult{
		TaskType:      "after_task",
		ExecutionTime: int(duration),
	}
	if err != nil {
		result.Status = "failed"
		result.Message = err.Error()
	} else {
		result.Status = "success"
		result.Message = "收尾清理执行成功"
	}
	return result
}

func (r *TaskRunner) resolveUserID() (string, error) {
	if r.storage != nil {
		if userID, err := r.storage.Get(coretasks.KeyUserID); err == nil && strings.TrimSpace(userID) != "" {
			return strings.TrimSpace(userID), nil
		}
	}
	if r.account == nil {
		return "", fmt.Errorf("账号上下文为空")
	}

	rawToken := r.getRawAccountToken()
	if rawToken == "" {
		return "", fmt.Errorf("缺少账号 token，无法解析 userID")
	}

	userID, err := coretasks.ResolveUserID(r.api, rawToken, r.account.Phone)
	if err != nil {
		return "", err
	}
	if r.storage != nil {
		_ = r.storage.Set(coretasks.KeyUserID, userID)
	}
	return userID, nil
}
