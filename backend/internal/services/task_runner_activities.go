package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"caiyun/internal/core/api"
	coretasks "caiyun/internal/core/tasks"
)

func (r *TaskRunner) runMakeWishExchangeTask() *TaskResult {
	startTime := time.Now()
	r.api.PrepareActivitySession(api.MakeWishMarketName)
	canExchange, err := r.api.MakeWishCloudExchangeEligibility()
	if err != nil {
		return activityTaskResult("makewish_exchange", startTime, err, "", "")
	}
	if !canExchange {
		return activityTaskResult("makewish_exchange", startTime, nil, "当前账号不可兑换，未消耗 AI 豆", "")
	}
	err = r.api.ExchangeMakeWishCloud()
	return activityTaskResult("makewish_exchange", startTime, err, "已兑换一次 300 AI 豆抽奖码；任务1008需累计兑满服务端规定次数后完成", "")
}

// activityTaskResult 统一构造活动任务的执行结果：优先使用任务自述消息，
// 失败时回退到错误信息。
func activityTaskResult(taskType string, startTime time.Time, err error, message, successFallback string) *TaskResult {
	result := &TaskResult{
		TaskType:      taskType,
		ExecutionTime: int(time.Since(startTime).Milliseconds()),
	}
	if err != nil {
		result.Status = "failed"
		result.Message = err.Error()
		return result
	}
	result.Status = "success"
	result.Message = strings.TrimSpace(message)
	if result.Message == "" {
		result.Message = successFallback
	}
	return result
}

func (r *TaskRunner) activityAccountContext() (string, string, error) {
	if r.account == nil {
		return "", "", fmt.Errorf("账号上下文为空")
	}
	return r.account.Phone, r.getRawAccountToken(), nil
}

// runTokenPKTask 执行算力大作战任务。
func (r *TaskRunner) runTokenPKTask() *TaskResult {
	startTime := time.Now()
	phone, authToken, err := r.activityAccountContext()
	if err != nil {
		return activityTaskResult("token_pk", startTime, err, "", "")
	}
	task := coretasks.NewTokenPKTask(r.httpClient, r.logger)
	task.SetStorage(r.storage)
	task.SetAccountContext(phone, authToken)
	err = task.Run()
	result := activityTaskResult("token_pk", startTime, err, task.Message(), "算力大作战执行成功")
	if err == nil && task.Pending() {
		result.Status = "pending"
	}
	return result
}

// runMakeWishTask 执行全网许愿赢好礼任务。
func (r *TaskRunner) runMakeWishTask() *TaskResult {
	startTime := time.Now()
	phone, authToken, err := r.activityAccountContext()
	if err != nil {
		return activityTaskResult("make_wish", startTime, err, "", "")
	}
	task := coretasks.NewMakeWishTask(r.httpClient, r.logger)
	task.SetStorage(r.storage)
	task.SetAccountContext(phone, authToken)
	err = task.Run()
	result := activityTaskResult("make_wish", startTime, err, task.Message(), "许愿赢好礼执行成功")
	if err == nil && task.Pending() {
		result.Status = "pending"
	}
	return result
}

// runFunAITask 执行趣玩AI抽奖任务。
func (r *TaskRunner) runFunAITask() *TaskResult {
	startTime := time.Now()
	phone, authToken, err := r.activityAccountContext()
	if err != nil {
		return activityTaskResult("fun_ai", startTime, err, "", "")
	}
	task := coretasks.NewFunAITask(r.httpClient, r.logger)
	task.SetStorage(r.storage)
	task.SetAccountContext(phone, authToken)
	err = task.Run()
	result := activityTaskResult("fun_ai", startTime, err, task.Message(), "趣玩AI抽奖执行成功")
	if err == nil && task.Pending() {
		result.Status = "pending"
	}
	return result
}

// runAnnual26Task uses the new root-level services, not the expired poster flow.
func (r *TaskRunner) runAnnual26Task() *TaskResult {
	return r.runAnnual26TaskContext(context.Background())
}

func (r *TaskRunner) runAnnual26TaskContext(ctx context.Context) *TaskResult {
	startTime := time.Now()
	phone, _, err := r.activityAccountContext()
	if err != nil {
		return activityTaskResult("annual26", startTime, err, "", "")
	}
	task := coretasks.NewAnnual26Task(r.httpClient)
	task.SetAccountPhone(phone)
	err = task.RunContext(ctx)
	result := activityTaskResult("annual26", startTime, err, task.Message(), "年度/限时活动状态已核对")
	if err == nil && task.Pending() {
		result.Status = "pending"
	}
	return result
}

// runPosterTask 执行校园海报·AI体验活动任务。
func (r *TaskRunner) runPosterTask() *TaskResult {
	startTime := time.Now()
	phone, authToken, err := r.activityAccountContext()
	if err != nil {
		return activityTaskResult("poster_activity", startTime, err, "", "")
	}
	task := coretasks.NewPosterTask(r.httpClient, r.logger)
	task.SetStorage(r.storage)
	task.SetAccountContext(phone, authToken)
	err = task.Run()
	result := activityTaskResult("poster_activity", startTime, err, task.Message(), "校园海报活动执行成功")
	if err == nil && task.Pending() {
		result.Status = "pending"
	}
	return result
}
