package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"caiyun/internal/core/api"
)

// helper is constructed only after runMutualAssistTask validates same-user,
// active-account ownership. Invitation codes and record data are never logged.
func (r *TaskRunner) assistActivity26(ctx context.Context, helper *api.CaiyunAPI, market string) (string, bool, error) {
	if r.api == nil || helper == nil {
		return "", false, errors.New("活动互助客户端未初始化")
	}
	tasks, err := r.api.Activity26TaskListContext(ctx, market)
	if err != nil {
		var business *api.ActivityBusinessError
		if errors.As(err, &business) && business.Code == "602" {
			return market + " 已结束", true, nil
		}
		return "", false, err
	}
	var selected *api.Activity26Task
	for i := range tasks {
		task := &tasks[i]
		if !bool(task.Finished) && task.Type == json.Number("4") && strings.EqualFold(strings.TrimSpace(task.FrontConfigs.TaskType), "share") {
			selected = task
			break
		}
	}
	if selected == nil {
		return market + " 邀请任务已完成或未下发", true, nil
	}
	code, err := r.api.Activity26GenerateInviteContext(ctx, selected.ID)
	if err != nil {
		return "", false, err
	}
	accepted := true
	if err := helper.Activity26AcceptInviteContext(ctx, code); err != nil {
		var business *api.ActivityBusinessError
		if !errors.As(err, &business) || business.Code != "4016" {
			return "", false, err
		}
		accepted = false
	}
	latest, err := r.api.Activity26TaskListContext(ctx, market)
	if err != nil {
		return market + " 邀请请求已处理，完成位待核对", false, nil
	}
	finished, advanced := false, false
	before, beforeErr := selected.CompletedCount.Int64()
	for _, task := range latest {
		if task.ID != selected.ID {
			continue
		}
		finished = bool(task.Finished)
		after, afterErr := task.CompletedCount.Int64()
		advanced = beforeErr == nil && afterErr == nil && after > before
	}
	if _, err := r.api.Activity26InviteRecordsContext(ctx, 1, 20); err != nil {
		return market + " 邀请完成位已复查，邀请记录待核对", false, nil
	}
	if finished {
		return market + " 邀请任务已完成（服务端复查）", true, nil
	}
	if advanced {
		return market + " 邀请进度已增加，累计任务仍待完成", false, nil
	}
	if !accepted {
		return market + " 助力方本周期已接受邀请，当前任务仍待确认", false, nil
	}
	return fmt.Sprintf("%s 邀请已受理，完成状态待确认", market), false, nil
}
