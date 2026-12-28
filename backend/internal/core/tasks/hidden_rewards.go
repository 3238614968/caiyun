package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"caiyun/internal/core/api"
	"caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

var hiddenPrizeMarkets = []string{
	"National_NewLoginGif", "NationalMailAppFreeSpace", "NationalMailH5FreeSpace",
	"National_MailGiftNewUser", "National_MCloudDay", "National_OpenLuckybag",
	"National_newLoginStorageGif",
}

// HiddenRewardsTask scans task and prize entries absent from the regular V3 table.
type HiddenRewardsTask struct {
	api         *api.CaiyunAPI
	logger      *logger.Logger
	lastMessage string
	pending     bool
}

func NewHiddenRewardsTask(client *http.Client, log *logger.Logger) *HiddenRewardsTask {
	return &HiddenRewardsTask{api: api.NewCaiyunAPI(client), logger: log}
}

func (t *HiddenRewardsTask) Message() string { return t.lastMessage }
func (t *HiddenRewardsTask) Pending() bool   { return t.pending }

func (t *HiddenRewardsTask) Run() error {
	t.pending = false
	var issues []error
	var parts []string
	seen := map[string]bool{}
	for attempt := 0; attempt < 8; attempt++ {
		resp, err := t.api.HiddenSignTasks()
		if err != nil {
			issues = append(issues, fmt.Errorf("隐藏任务盘点: %w", err))
			break
		}
		if !responseCodeIs(resp, 0) {
			issues = append(issues, rewardResponseError("隐藏任务盘点", resp))
			break
		}
		for _, item := range responseArray(resp.Result) {
			if task, ok := item.(map[string]interface{}); ok {
				seen[fmt.Sprint(task["id"])] = true
			}
		}
		if len(seen) >= 7 {
			break
		}
	}
	if len(seen) > 0 {
		parts = append(parts, fmt.Sprintf("App任务视图%d项（隐藏548=%v、550=%v）", len(seen), seen["548"], seen["550"]))
	}

	if info, err := t.api.OpenEmailSMSTaskInfo(); err != nil {
		issues = append(issues, fmt.Errorf("短信通知状态: %w", err))
	} else if !responseCodeIs(info, 0) {
		if infoErr := rewardResponseError("短信通知状态", info, 604, 602); infoErr != nil {
			issues = append(issues, infoErr)
		} else {
			parts = append(parts, "邮箱短信通知奖励不符合号码资格或已结束")
		}
	} else if reward, err := t.api.ClaimOpenEmailSMSReward(); err != nil {
		issues = append(issues, fmt.Errorf("短信通知领奖: %w", err))
	} else if responseCodeIs(reward, 0) {
		parts = append(parts, "邮箱短信通知奖励已领取")
	} else if responseCodeIs(reward, 411, 604) {
		parts = append(parts, "邮箱短信通知奖励已领或不符合号码资格")
	} else {
		issues = append(issues, rewardResponseError("邮箱短信通知领奖", reward, 602))
	}

	monthlyMessage, monthlyErr := t.runSpringGift()
	parts = append(parts, monthlyMessage)
	if monthlyErr != nil {
		issues = append(issues, monthlyErr)
	}

	if resp, err := t.api.CloudPendingInfo(); err != nil {
		issues = append(issues, fmt.Errorf("云朵中心待领盘点: %w", err))
	} else if responseCodeIs(resp, 0) {
		if result, ok := resp.Result.(map[string]interface{}); ok {
			free, later := 0, 0
			for _, item := range responseArray(result["receiveList"]) {
				entry, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				if responseNumber(entry["cloudType"]) == 0 {
					free += responseNumber(entry["cloudNum"])
				} else {
					later += responseNumber(entry["cloudNum"])
				}
			}
			parts = append(parts, fmt.Sprintf("待领云朵%d（本月%d、下月%d，需App验证）", responseNumber(result["toReceive"]), free, later))
		} else {
			issues = append(issues, fmt.Errorf("云朵中心待领盘点缺少有效 result"))
		}
	} else {
		issues = append(issues, rewardResponseError("云朵中心待领盘点", resp))
	}

	if resp, err := t.api.UpgradeGiftPrizeRecord(); err != nil {
		issues = append(issues, fmt.Errorf("焕新权益记录: %w", err))
	} else if !responseCodeIs(resp, 0) {
		issues = append(issues, rewardResponseError("焕新权益记录", resp, 404, 602))
	} else if len(responseArray(resp.Result)) > 0 {
		activation, activateErr := t.api.ActivateUpgradeGift()
		if activateErr != nil {
			issues = append(issues, fmt.Errorf("焕新权益激活: %w", activateErr))
		} else if responseCodeIs(activation, 0) {
			parts = append(parts, "焕新权益已激活")
		} else {
			issues = append(issues, rewardResponseError("焕新权益激活", activation))
		}
	}

	claimed := 0
	var endedMarkets []string
	for _, market := range hiddenPrizeMarkets {
		query, err := t.api.QueryUnclaimedPrize(market)
		if err != nil {
			issues = append(issues, fmt.Errorf("%s查询: %w", market, err))
			continue
		}
		if !responseCodeIs(query, 0) {
			issues = append(issues, rewardResponseError(market+"查询", query, 410, 602, 505))
			continue
		}
		accept, err := t.api.AcceptUnclaimedPrize(market)
		if err != nil {
			issues = append(issues, fmt.Errorf("%s领奖: %w", market, err))
		} else if responseCodeIs(accept, 0) {
			claimed++
		} else if responseCodeIs(accept, 602) {
			endedMarkets = append(endedMarkets, market)
		} else {
			issues = append(issues, rewardResponseError(market+"领奖", accept, 410))
		}
	}
	parts = append(parts, fmt.Sprintf("未领奖扫描%d项、新领%d项", len(hiddenPrizeMarkets), claimed))
	if len(endedMarkets) > 0 {
		parts = append(parts, "已结束活动跳过："+strings.Join(endedMarkets, "、"))
	}
	t.lastMessage = strings.Join(parts, "；")
	if t.logger != nil {
		t.logger.Info(t.lastMessage)
	}
	return errors.Join(issues...)
}

type springGiftHomeState struct {
	registered, completed, taskComplete, bagUsed bool
	taskID                                       string
	remainCount                                  int
}

// Missing action fields are unknown, not false/zero: never mutate from a partial home.
func parseSpringGiftHome(resp *api.CaiyunResponse) (*springGiftHomeState, error) {
	result, _ := resp.Result.(map[string]interface{})
	checkin, _ := result["checkin"].(map[string]interface{})
	task, _ := result["task"].(map[string]interface{})
	lottery, _ := result["lottery"].(map[string]interface{})
	bag, _ := result["bag"].(map[string]interface{})
	registered, registeredOK := checkin["todayRegistered"].(bool)
	completed, completedOK := checkin["todayCompleted"].(bool)
	taskComplete, taskCompleteOK := task["complete"].(bool)
	bagUsed, bagUsedOK := bag["used"].(bool)
	taskID, _ := task["id"].(string)
	remainCount, countErr := strconv.Atoi(fmt.Sprint(lottery["remainCount"]))
	if !registeredOK || !completedOK || !taskCompleteOK || !bagUsedOK || strings.TrimSpace(taskID) == "" || countErr != nil || remainCount < 0 {
		return nil, fmt.Errorf("月度福袋 home 缺少有效的 checkin/task/lottery/bag 状态，未执行后续操作")
	}
	return &springGiftHomeState{registered: registered, completed: completed, taskComplete: taskComplete, bagUsed: bagUsed, taskID: taskID, remainCount: remainCount}, nil
}

func (t *HiddenRewardsTask) runSpringGift() (string, error) {
	restricted := errors.New("springgift activity restricted")
	ended := errors.New("springgift activity ended")
	var home *springGiftHomeState
	var parts []string
	registered, alreadyRegistered, drew := 0, 0, 0
	finish := func(issues ...error) (string, error) {
		var failures []error
		for _, err := range issues {
			switch err {
			case nil:
			case restricted:
				t.pending = true
				parts = append(parts, "活动资格受限（code=10010020），本次已停止月度福袋，待App确认")
			case ended:
				parts = append(parts, "月度福袋活动已结束")
			default:
				t.pending = true
				failures = append(failures, err)
			}
		}
		if home != nil {
			if home.completed && home.taskComplete {
				parts = append(parts, "今日任务已完成（home确认）")
			} else {
				t.pending = true
				if home.taskID == "asset_check" {
					parts = append(parts, "asset_check未确认完成，需本人照片实际上传（未自动上传；登记不等于完成）")
				} else {
					parts = append(parts, "今日任务需App确认，未执行未知任务协议")
				}
			}
			if home.remainCount > 0 {
				t.pending = true
			}
			parts = append(parts, fmt.Sprintf("剩余抽奖%d次（单次最多20次）", home.remainCount))
			if !home.bagUsed {
				parts = append(parts, "福袋未使用（仅盘点，不自动开袋）")
			}
		}
		summary := fmt.Sprintf("月度福袋新登记%d项、此前已登记%d项、抽奖%d次（登记不等于任务完成）", registered, alreadyRegistered, drew)
		return strings.Join(append([]string{summary}, parts...), "；"), errors.Join(failures...)
	}
	validate := func(operation string, resp *api.CaiyunResponse, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", operation, err)
		}
		if responseCodeIs(resp, 10010020) {
			return restricted
		}
		return rewardResponseError(operation, resp)
	}
	readHome := func() error {
		home = nil // Do not report stale completion after a failed confirmation read.
		resp, err := t.api.SpringGiftHome()
		if err == nil && responseCodeIs(resp, 602) {
			return ended
		}
		if err := validate("月度福袋首页", resp, err); err != nil {
			return err
		}
		home, err = parseSpringGiftHome(resp)
		return err
	}
	if err := readHome(); err != nil {
		return finish(err)
	}
	if home.registered {
		alreadyRegistered = 1
	} else if !home.completed && home.taskID == "asset_check" {
		resp, err := t.api.RegisterSpringGiftTask()
		if err == nil && responseCodeIs(resp, 10010020) {
			return finish(restricted)
		}
		duplicate := err == nil && responseCodeIs(resp, 5006) && strings.Contains(resp.MessageText(), "已存在该任务记录")
		registerErr := validate("月度福袋登记", resp, err)
		if duplicate {
			registerErr = nil
		}
		confirmErr := readHome() // Even an uncertain write is checked once, never replayed.
		if registerErr != nil || confirmErr != nil {
			t.pending = true
			parts = append(parts, "登记结果未确认，已停止且不重试")
			return finish(registerErr, confirmErr)
		}
		if !home.registered {
			t.pending = true
			parts = append(parts, "登记结果未确认，已停止且不重试")
			return finish()
		}
		if duplicate {
			alreadyRegistered = 1
		} else {
			registered = 1
		}
	}

	// Retain the existing earned-chance budget and pacing. Do not upload, buy
	// chances or open bags, and never enlarge the budget using later home reads.
	for i, limit := 0, min(home.remainCount, 20); i < limit && home.remainCount > 0; i++ {
		before := home.remainCount
		resp, err := t.api.DrawSpringGift()
		if err == nil && responseCodeIs(resp, 10010020) {
			return finish(restricted)
		}
		drawErr := validate("月度福袋抽奖", resp, err)
		confirmErr := readHome()
		if drawErr != nil {
			if isNoLotteryChanceError(drawErr) {
				parts = append(parts, "抽奖机会不足，已停止")
				return finish(confirmErr)
			}
			t.pending = true
			parts = append(parts, "抽奖结果未确认，已停止且不重试")
			return finish(drawErr, confirmErr)
		}
		if confirmErr != nil {
			t.pending = true
			parts = append(parts, "抽奖结果未确认，已停止且不重试")
			return finish(confirmErr)
		}
		if home.remainCount != before-1 {
			t.pending = true
			parts = append(parts, "抽奖次数变化未确认，已停止且不重试")
			return finish()
		}
		drew++
		time.Sleep(400 * time.Millisecond)
	}
	resp, err := t.api.SpringGiftPrizeList()
	if err := validate("月度福袋奖品盘点", resp, err); err != nil {
		return finish(err)
	}
	// The source does not specify record item fields or bag eligibility. Query a
	// single bounded page without inferring prizes, claiming, or opening a bag.
	resp, err = t.api.SpringGiftLotteryRecords(1, 20)
	if err := validate("月度福袋抽奖记录", resp, err); err != nil {
		return finish(err)
	}
	parts = append(parts, "奖品及抽奖记录已查询（记录第1页）")
	return finish()
}

// Only explicit, endpoint-specific terminal codes can be treated as a skip.
func rewardResponseError(operation string, resp *api.CaiyunResponse, allowed ...int) error {
	if responseCodeIs(resp, 0) || (len(allowed) > 0 && responseCodeIs(resp, allowed...)) {
		return nil
	}
	if resp == nil {
		return fmt.Errorf("%s返回空响应", operation)
	}
	return fmt.Errorf("%s失败: code=%v %s", operation, resp.Code, resp.MessageText())
}

func responseCodeIs(resp *api.CaiyunResponse, codes ...int) bool {
	if resp == nil {
		return false
	}
	code, err := strconv.Atoi(fmt.Sprint(resp.Code))
	if err != nil {
		return false
	}
	for _, candidate := range codes {
		if code == candidate {
			return true
		}
	}
	return false
}

func responseArray(value interface{}) []interface{} {
	items, _ := value.([]interface{})
	return items
}

func responseNumber(value interface{}) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := strconv.Atoi(v.String())
		return n
	case string:
		n, _ := strconv.Atoi(v)
		return n
	default:
		return 0
	}
}
