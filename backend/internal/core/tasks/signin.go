package tasks

import (
	"errors"
	"fmt"
	"time"

	"caiyun/internal/core/api"
	"caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

// SignInTask 签到任务
type SignInTask struct {
	client *http.Client
	logger *logger.Logger
	api    *api.CaiyunAPI
}

// NewSignInTask 创建签到任务
func NewSignInTask(client *http.Client, logger *logger.Logger) *SignInTask {
	return &SignInTask{
		client: client,
		logger: logger,
		api:    api.NewCaiyunAPI(client),
	}
}

// Run 执行签到任务
func (t *SignInTask) Run() error {
	cloudInfoBefore, err := t.api.GetCloudInfo()
	if err != nil {
		t.logger.Warn("获取签到前云朵信息失败:", err)
	} else if signInResponseOK(cloudInfoBefore) {
		t.logger.Info(fmt.Sprintf("当前云朵%d", cloudInfoBefore.Result.Total))
		if cloudInfoBefore.Result.ToReceive > 0 {
			t.logger.Info(fmt.Sprintf("待领取%d", cloudInfoBefore.Result.ToReceive))
		}
		if cloudInfoBefore.Result.TodaySigned() {
			t.logger.Info("网盘今日已签到")
			if cloudInfoBefore.Result.NextMonthGet > 0 {
				t.logger.Info(fmt.Sprintf("下月可领取%d个云朵", cloudInfoBefore.Result.NextMonthGet))
			}
			return nil
		}
	}

	time.Sleep(1 * time.Second)
	signInResp, err := t.api.SignIn()
	if err != nil || !signInResponseOK(signInResp) {
		if err == nil {
			msg := signInResp.MessageText()
			if msg == "" {
				msg = "unknown error"
			}
			err = fmt.Errorf("签到失败: code=%s, msg=%s", signInResp.CodeText(), msg)
		}
		// 包括 614 在内的业务失败也可能与实际签到状态不同步；只查询确认，绝不重放签到。
		latestInfo, latestErr := t.api.GetCloudInfo()
		if latestErr == nil && signInResponseOK(latestInfo) && latestInfo.Result.TodaySigned() {
			t.logger.Success("已复查确认今日已签到")
			return nil
		}
		t.logger.Error("执行签到失败:", err)
		if latestErr != nil {
			return fmt.Errorf("签到失败且状态复查失败: %w", errors.Join(err, latestErr))
		}
		if !signInResponseOK(latestInfo) {
			return fmt.Errorf("签到失败且状态复查返回异常: %w；复查 code=%s, msg=%s", err, latestInfo.CodeText(), latestInfo.MessageText())
		}
		return fmt.Errorf("签到尚未确认完成: %w", err)
	}

	if signInResp.Result.TodaySigned() && signInResp.Result.SignInPoints > 0 {
		t.logger.Success(fmt.Sprintf("网盘签到成功，获得%d云朵", signInResp.Result.SignInPoints))
	} else if signInResp.Result.TodaySigned() {
		t.logger.Success("网盘签到成功")
	} else {
		latestInfo, latestErr := t.api.GetCloudInfo()
		if latestErr != nil {
			return fmt.Errorf("签到后复查状态失败，不能确认完成: %w", latestErr)
		} else if signInResponseOK(latestInfo) && latestInfo.Result.TodaySigned() {
			t.logger.Success("网盘签到成功")
		} else {
			msg := signInResp.MessageText()
			if msg == "" {
				msg = "unknown error"
			}
			t.logger.Fail(fmt.Sprintf("签到失败: code=%s, msg=%s", signInResp.CodeText(), msg))
			return fmt.Errorf("签到失败: code=%s, msg=%s", signInResp.CodeText(), msg)
		}
	}

	cloudInfoAfter, err := t.api.GetCloudInfo()
	if err != nil {
		t.logger.Warn("获取签到后云朵信息失败:", err)
		return nil
	}
	if !signInResponseOK(cloudInfoAfter) {
		msg := cloudInfoAfter.MessageText()
		if msg == "" {
			msg = "unknown error"
		}
		t.logger.Warn(fmt.Sprintf("获取签到后云朵信息失败: code=%s, msg=%s", cloudInfoAfter.CodeText(), msg))
		return nil
	}

	t.logger.Info(fmt.Sprintf("当前云朵%d", cloudInfoAfter.Result.Total))
	if cloudInfoAfter.Result.ToReceive > 0 {
		t.logger.Info(fmt.Sprintf("待领取%d", cloudInfoAfter.Result.ToReceive))
	}
	if cloudInfoAfter.Result.NextMonthGet > 0 {
		t.logger.Info(fmt.Sprintf("下月可领取%d个云朵", cloudInfoAfter.Result.NextMonthGet))
	}

	return nil
}

func signInResponseOK(resp *api.SignInResponse) bool {
	return resp != nil && resp.Code != nil && *resp.Code == 0
}
