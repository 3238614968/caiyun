package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	corehttp "caiyun/internal/core/http"
)

type Activity26AssistantTask struct {
	ID           json.Number    `json:"taskId"`
	Name         string         `json:"taskName"`
	Status       json.Number    `json:"taskStatus"`
	CallRegister activity26Flag `json:"callRegister"`
	CallComplete activity26Flag `json:"callComplete"`
}

type Activity26AssistantCard struct {
	Balance         int64
	MonthSignedDays int
	TodayKnown      bool
	TodaySigned     bool
	Tasks           []Activity26AssistantTask
}

type Activity26ClearCloud struct {
	CloudNum    int64
	ClearTime   int64
	CurrentTime int64
}

func (api *CaiyunAPI) activity26MarketReadContext(ctx context.Context, path string, native bool) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch path {
	case "/ycloud/mcmm/aidou/query", "/ycloud/mcmm/aidou/signStatus", "/activity-task-server/api/user/mine/task/list", "/ycloud/signin/page/getUserClearCloudVo":
	default:
		return nil, errors.New("活动只读路径无效")
	}
	var headers map[string]string
	var err error
	if native {
		headers, err = api.activity26DeviceHeaders()
		if err == nil {
			headers["Origin"] = activity26Origin
			headers["Referer"] = activity26Origin + "/portal/mobilecloud/index.html?path=newsignin"
			headers["appVersion"] = activity26Version + ".0"
		}
	} else {
		if api == nil || api.client == nil || api.client.GetJWTToken() == "" {
			return nil, errors.New("清零提示缺少当前账号JWT")
		}
		headers = api.buildActivityHeaders("sign_in_3", activity26Origin+"/portal/mobilecloud/index.html?path=newsignin", map[string]string{"appVersion": activity26Version + ".0"})
	}
	if err != nil {
		return nil, err
	}
	resp, err := api.client.RequestWithContextOptions(ctx, "GET", activity26Origin+path, headers, nil,
		corehttp.WithoutDefaultHeaders(), corehttp.WithoutCookieJar(), corehttp.WithoutRetries(), corehttp.WithoutRedirects())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("活动只读请求未完成")
	}
	body, err := api.client.ReadResponseBody(resp)
	if err != nil || resp.StatusCode != 200 {
		return nil, errors.New("活动只读响应未确认")
	}
	return activity26AIData("活动只读查询", body)
}

func nonnegativeActivity26Number(number json.Number) (int64, error) {
	value, err := number.Int64()
	if err != nil || value < 0 {
		return 0, errors.New("活动计数格式无效")
	}
	return value, nil
}

func (api *CaiyunAPI) Activity26AssistantCardContext(ctx context.Context) (*Activity26AssistantCard, error) {
	data, err := api.activity26MarketReadContext(ctx, "/ycloud/mcmm/aidou/query", true)
	if err != nil {
		return nil, err
	}
	var balance struct {
		Value json.Number `json:"aiDouNum"`
	}
	if json.Unmarshal(data, &balance) != nil {
		return nil, errors.New("AI豆余额格式无效")
	}
	value, err := nonnegativeActivity26Number(balance.Value)
	if err != nil {
		return nil, err
	}
	data, err = api.activity26MarketReadContext(ctx, "/ycloud/mcmm/aidou/signStatus", true)
	if err != nil {
		return nil, err
	}
	var calendar struct {
		MonthSignedDays json.Number `json:"monthSignedDays"`
		Days            []struct {
			Today  activity26Flag `json:"today"`
			Signed activity26Flag `json:"signed"`
		} `json:"days"`
	}
	if json.Unmarshal(data, &calendar) != nil || calendar.Days == nil {
		return nil, errors.New("AI豆签到日历格式无效")
	}
	days, err := nonnegativeActivity26Number(calendar.MonthSignedDays)
	if err != nil || days > 31 {
		return nil, errors.New("AI豆签到天数无效")
	}
	result := &Activity26AssistantCard{Balance: value, MonthSignedDays: int(days)}
	for _, day := range calendar.Days {
		if day.Today {
			if result.TodayKnown {
				return nil, errors.New("AI豆签到日历今日项重复")
			}
			result.TodayKnown = true
			result.TodaySigned = bool(day.Signed)
		}
	}
	data, err = api.activity26MarketReadContext(ctx, "/activity-task-server/api/user/mine/task/list", true)
	if err != nil {
		return nil, err
	}
	var tasks struct {
		List []Activity26AssistantTask `json:"taskList"`
	}
	if json.Unmarshal(data, &tasks) != nil || tasks.List == nil || len(tasks.List) > 128 {
		return nil, errors.New("AI豆助手任务列表格式无效")
	}
	seen := map[string]bool{}
	for _, task := range tasks.List {
		if validateActivity26TaskID(task.ID) != nil || seen[task.ID.String()] {
			return nil, errors.New("AI豆助手任务标识无效")
		}
		if _, err := nonnegativeActivity26Number(task.Status); err != nil {
			return nil, err
		}
		seen[task.ID.String()] = true
	}
	result.Tasks = tasks.List
	return result, nil
}

func (api *CaiyunAPI) Activity26ClearCloudContext(ctx context.Context) (*Activity26ClearCloud, error) {
	data, err := api.activity26MarketReadContext(ctx, "/ycloud/signin/page/getUserClearCloudVo", false)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Cloud   json.Number `json:"cloudNum"`
		Clear   json.Number `json:"clearTime"`
		Current json.Number `json:"currTime"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil, errors.New("年度清零提示格式无效")
	}
	cloud, err := nonnegativeActivity26Number(raw.Cloud)
	if err != nil {
		return nil, err
	}
	clear, err := nonnegativeActivity26Number(raw.Clear)
	if err != nil {
		return nil, err
	}
	current, err := nonnegativeActivity26Number(raw.Current)
	if err != nil {
		return nil, err
	}
	return &Activity26ClearCloud{CloudNum: cloud, ClearTime: clear, CurrentTime: current}, nil
}

func (api *CaiyunAPI) Activity26GenerateInviteContext(ctx context.Context, id json.Number) (string, error) {
	if err := validateActivity26TaskID(id); err != nil {
		return "", err
	}
	data, err := api.activity26Request(ctx, "POST", "/activity-task-server/api/user/task/register", map[string]any{"taskId": id})
	if err != nil {
		return "", err
	}
	var result struct {
		Code string `json:"inviteCode"`
	}
	if json.Unmarshal(data, &result) != nil || strings.TrimSpace(result.Code) == "" || len(result.Code) > 1024 {
		return "", ErrActivity26OutcomeUnknown
	}
	return result.Code, nil
}

func (api *CaiyunAPI) Activity26AcceptInviteContext(ctx context.Context, code string) error {
	if strings.TrimSpace(code) == "" || len(code) > 1024 {
		return errors.New("活动邀请码格式无效")
	}
	_, err := api.activity26Request(ctx, "POST", "/activity-task-server/api/user/invite/accept", map[string]string{"inviteCode": code})
	return err
}

func (api *CaiyunAPI) Activity26InviteRecordsContext(ctx context.Context, page, size int) (json.RawMessage, error) {
	if page < 1 || size < 1 || size > 100 {
		return nil, errors.New("邀请记录分页无效")
	}
	return api.activity26Request(ctx, "POST", "/activity-task-server/api/user/invite/record/page", map[string]int{"pageNum": page, "pageSize": size})
}

func (api *CaiyunAPI) Activity26PrizeRecordsContext(ctx context.Context, activity string, page, size int) (json.RawMessage, error) {
	if !validActivity26ID(activity) || page < 1 || size < 1 || size > 100 {
		return nil, errors.New("奖池记录参数无效")
	}
	return api.activity26Request(ctx, "POST", "/activity-prizepool-server/api/user/prize/pool/record/page", map[string]any{"activityId": activity, "pageNo": page, "pageSize": size})
}

func (c *Activity26AssistantCard) Summary() string {
	today := "未下发"
	if c.TodayKnown {
		today = "未签"
		if c.TodaySigned {
			today = "已签"
		}
	}
	return fmt.Sprintf("AI豆余额%d，本月签到%d天（今日%s），助手任务%d项", c.Balance, c.MonthSignedDays, today, len(c.Tasks))
}
