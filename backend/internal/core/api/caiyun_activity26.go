package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	corehttp "caiyun/internal/core/http"

	"github.com/google/uuid"
)

const (
	Annual26MarketName      = "National_26AnnualReview"
	PlayAISpecialMarketName = "National_PlayAISpecial"
	activity26Origin        = "https://m.mcloud.139.com"
	activity26Version       = "13.4.3"
)

// A write with an unconfirmed response must not be replayed in this execution.
var ErrActivity26OutcomeUnknown = errors.New("活动操作结果待确认，未自动重提")

type activity26Flag bool

func (f *activity26Flag) UnmarshalJSON(raw []byte) error {
	value := strings.TrimSpace(string(raw))
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte{'"'}) {
		if err := json.Unmarshal(raw, &value); err != nil {
			return errors.New("活动状态格式无效")
		}
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true":
		*f = true
	case "0", "false":
		*f = false
	case "null":
		// Optional flags may be JSON null, but a quoted null-like string is
		// not a known false value. The task-list guard rejects null finish.
		if strings.TrimSpace(string(raw)) != "null" {
			return errors.New("活动状态格式无效")
		}
		*f = false
	default:
		return errors.New("活动状态格式无效")
	}
	return nil
}

type Activity26Task struct {
	ID             json.Number    `json:"taskId"`
	Name           string         `json:"taskName"`
	Type           json.Number    `json:"taskType"`
	ManualComplete activity26Flag `json:"manualComplete"`
	CallRegister   activity26Flag `json:"callRegister"`
	CallComplete   activity26Flag `json:"callComplete"`
	Finished       activity26Flag `json:"finish"`
	CompletedCount json.Number    `json:"completedCount"`
	FrontConfigs   struct {
		TaskType string `json:"taskType"`
		TaskURL  string `json:"taskUrl"`
	} `json:"frontConfigs"`
}

type Activity26DrawResult struct {
	PrizeName  string `json:"prizeName"`
	StatusText string `json:"statusText"`
}

func validActivity26ID(id string) bool {
	return id == Annual26MarketName || id == PlayAISpecialMarketName
}

func validateActivity26TaskID(id json.Number) error {
	value, err := id.Int64()
	if err != nil || value <= 0 {
		return errors.New("活动任务标识无效")
	}
	return nil
}

// The new services live at the m gateway root, NOT below /ycloud. Keep the
// reference's sign_in_3 JWT header context but never inherit native Basic auth,
// a consumed SSO referer, cookies, or automatic retry/redirect behavior.
func (api *CaiyunAPI) activity26Request(ctx context.Context, method, path string, payload any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if api == nil || api.client == nil || strings.TrimSpace(api.client.GetJWTToken()) == "" {
		return nil, errors.New("活动接口缺少 JWT，未发送请求")
	}
	headers := api.buildActivityHeaders("sign_in_3", activity26Origin+"/portal/mobilecloud/index.html?path=newsignin", map[string]string{
		"Content-Type": "application/json;charset=UTF-8", "appVersion": activity26Version + ".0",
		"User-Agent": strings.ReplaceAll(MarketUserAgent, MarketClientVersion, activity26Version),
	})
	resp, err := api.client.RequestWithContextOptions(ctx, method, activity26Origin+path, headers, payload,
		corehttp.WithoutDefaultHeaders(), corehttp.WithoutCookieJar(), corehttp.WithoutRetries(), corehttp.WithoutRedirects())
	write := method != "GET"
	unconfirmed := func(message string) (json.RawMessage, error) {
		if write {
			return nil, fmt.Errorf("%s: %w", message, ErrActivity26OutcomeUnknown)
		}
		return nil, errors.New(message)
	}
	if err != nil {
		if ctx.Err() != nil {
			if write {
				return nil, errors.Join(ErrActivity26OutcomeUnknown, ctx.Err())
			}
			return nil, ctx.Err()
		}
		return unconfirmed("活动接口请求未完成")
	}
	body, err := api.client.ReadResponseBody(resp)
	if err != nil {
		return unconfirmed("活动接口响应读取失败")
	}
	if resp.StatusCode != 200 {
		return unconfirmed("活动接口 HTTP 状态异常")
	}
	var envelope struct {
		Code json.Number     `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.Code == "" {
		return unconfirmed("活动接口响应格式无效")
	}
	code, err := envelope.Code.Int64()
	if err != nil {
		return unconfirmed("活动接口业务码无效")
	}
	if code != 0 {
		return nil, &ActivityBusinessError{Operation: "年度/限时活动", Code: envelope.Code.String(), Message: "服务端未受理；未自动重试"}
	}
	return envelope.Data, nil
}

func (api *CaiyunAPI) Activity26TaskListContext(ctx context.Context, activity string) ([]Activity26Task, error) {
	if !validActivity26ID(activity) {
		return nil, errors.New("不支持的年度/限时活动")
	}
	data, err := api.activity26Request(ctx, "GET", "/activity-task-server/api/user/task/list?"+url.Values{"activityId": {activity}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var tasks []Activity26Task
	if len(data) == 0 || string(data) == "null" || json.Unmarshal(data, &tasks) != nil || tasks == nil || len(tasks) > 128 {
		return nil, errors.New("活动任务列表格式无效或超过上限")
	}
	// Missing/null completion is unknown, not permission to create a paid AI
	// resource. Preserve the distinction before dispatching any real action.
	var states []map[string]json.RawMessage
	if json.Unmarshal(data, &states) != nil {
		return nil, errors.New("活动任务状态格式无效")
	}
	seen := make(map[string]bool, len(tasks))
	for index, task := range tasks {
		finish := strings.TrimSpace(string(states[index]["finish"]))
		if finish == "" || finish == "null" {
			return nil, errors.New("活动任务完成状态缺失，未执行动作")
		}
		if validateActivity26TaskID(task.ID) != nil || seen[task.ID.String()] {
			return nil, errors.New("活动任务标识无效或重复")
		}
		seen[task.ID.String()] = true
	}
	return tasks, nil
}

func (api *CaiyunAPI) Activity26RegisterTaskContext(ctx context.Context, id json.Number) error {
	if err := validateActivity26TaskID(id); err != nil {
		return err
	}
	_, err := api.activity26Request(ctx, "POST", "/activity-task-server/api/user/task/register", map[string]any{"taskId": id})
	return err
}

func (api *CaiyunAPI) Activity26CompleteTaskContext(ctx context.Context, id json.Number) error {
	if err := validateActivity26TaskID(id); err != nil {
		return err
	}
	_, err := api.activity26Request(ctx, "POST", "/activity-task-server/api/user/task/complete", map[string]any{"taskId": id})
	return err
}

func (api *CaiyunAPI) Activity26QuestionnaireContext(ctx context.Context, feedback map[string]string) error {
	if strings.TrimSpace(feedback["reasonChoice"]) == "" || strings.TrimSpace(feedback["suggestChoice"]) == "" {
		return errors.New("年度报告未配置完整问卷答案")
	}
	payload := make(map[string]string, 4)
	for _, key := range []string{"reasonChoice", "reasonDesc", "suggestChoice", "suggestDesc"} {
		payload[key] = feedback[key]
	}
	_, err := api.activity26Request(ctx, "POST", "/ycloud/bill/questionnaire/report", payload)
	return err
}

func (api *CaiyunAPI) Activity26DrawPointsContext(ctx context.Context, activity string) (int64, error) {
	if !validActivity26ID(activity) {
		return 0, errors.New("不支持的年度/限时活动")
	}
	data, err := api.activity26Request(ctx, "GET", "/activity-prizepool-server/api/user/prize/pool/draw/point?"+url.Values{"activityId": {activity}}.Encode(), nil)
	if err != nil {
		return 0, err
	}
	var count json.Number
	if len(data) == 0 || string(data) == "null" || json.Unmarshal(data, &count) != nil {
		return 0, errors.New("活动抽奖次数格式无效")
	}
	value, err := count.Int64()
	if err != nil || value < 0 {
		return 0, errors.New("活动抽奖次数格式无效")
	}
	return value, nil
}

func (api *CaiyunAPI) Activity26DrawContext(ctx context.Context, activity string) (*Activity26DrawResult, error) {
	if !validActivity26ID(activity) {
		return nil, errors.New("不支持的年度/限时活动")
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return nil, errors.New("活动请求随机源不可用")
	}
	data, err := api.activity26Request(ctx, "POST", "/activity-prizepool-server/api/user/prize/pool/draw", map[string]string{"activityId": activity, "bizId": id.String()})
	if err != nil {
		return nil, err
	}
	var result Activity26DrawResult
	if len(data) == 0 || json.Unmarshal(data, &result) != nil || (strings.TrimSpace(result.PrizeName) == "" && strings.TrimSpace(result.StatusText) == "") {
		return nil, ErrActivity26OutcomeUnknown
	}
	return &result, nil
}
