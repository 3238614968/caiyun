package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

// Annual26Task runs the implemented real actions of the new root-level services.
// Administrator task settings apply to every account. Accepted AI/backup requests
// and prize receipts never substitute for a freshly confirmed task finish flag.
type Annual26Task struct {
	accountTaskSettings
	api     *api.CaiyunAPI
	pending bool
	message string
}

func NewAnnual26Task(client *corehttp.Client) *Annual26Task {
	return &Annual26Task{api: api.NewCaiyunAPI(client)}
}
func (t *Annual26Task) Pending() bool   { return t.pending }
func (t *Annual26Task) Message() string { return t.message }
func (t *Annual26Task) Run() error      { return t.RunContext(context.Background()) }

func (t *Annual26Task) RunContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	t.pending, t.message = false, ""
	// The administrator's task setting controls execution for every account.
	// This is only a per-run request bound, never an account-level opt-in.
	budget := 3
	feedback, feedbackErr := t.feedback()
	var messages []string
	acted := map[string]bool{}
	events := map[string]bool{}
	uncertain := false
	type marketTasks struct {
		activity string
		listed   []api.Activity26Task
	}
	var markets []marketTasks
	for _, activity := range []string{api.Annual26MarketName, api.PlayAISpecialMarketName} {
		if err := ctx.Err(); err != nil {
			return err
		}
		listed, err := t.api.Activity26TaskListContext(ctx, activity)
		if err != nil {
			if activityBusinessCode(err) == "602" {
				messages = append(messages, activity+" 已结束")
				continue
			}
			t.pending = true
			messages = append(messages, activity+" 任务表未能核对")
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if len(listed) == 0 {
			t.pending = true
			messages = append(messages, activity+" 暂无可核对任务")
		}
		markets = append(markets, marketTasks{activity: activity, listed: listed})
	}
	// Register every eligible runtime task before a shared real action runs.
	// Registering the second market after the event can miss its attribution.
	eventRegistrations := map[string]error{}
registerEvents:
	for _, market := range markets {
		for _, task := range market.listed {
			if err := ctx.Err(); err != nil {
				return err
			}
			if bool(task.Finished) || annual26SafeManual(task) || !bool(task.CallRegister) {
				continue
			}
			kind, action := t.eventAction(task)
			if action == nil {
				continue
			}
			if _, attempted := eventRegistrations[task.ID.String()]; attempted {
				continue
			}
			err := t.api.Activity26RegisterTaskContext(ctx, task.ID)
			eventRegistrations[task.ID.String()] = err
			if err != nil {
				t.pending = true
				message := market.activity + " " + kind + "任务登记未确认"
				if code := activityBusinessCode(err); code != "" {
					message += "（业务码 " + code + "）"
				}
				messages = append(messages, message)
				if errors.Is(err, api.ErrActivity26OutcomeUnknown) {
					uncertain = true
					break registerEvents
				}
			}
		}
	}
	for _, market := range markets {
		activity, listed := market.activity, market.listed
		blocked := false
		for _, task := range listed {
			if err := ctx.Err(); err != nil {
				return err
			}
			if bool(task.Finished) || acted[task.ID.String()] || uncertain {
				continue
			}
			if !annual26SafeManual(task) {
				kind, action := t.eventAction(task)
				if action == nil || events[kind] {
					continue
				}
				if task.CallRegister {
					if registrationErr, attempted := eventRegistrations[task.ID.String()]; !attempted || registrationErr != nil {
						continue
					}
				}
				acted[task.ID.String()], events[kind] = true, true
				result, eventErr := action(ctx)
				if result != nil && result.Message != "" {
					messages = append(messages, result.Message)
				}
				if eventErr != nil {
					t.pending = true
					message := activity + " " + kind + "动作未确认"
					if code := activityBusinessCode(eventErr); code != "" {
						message += "（业务码 " + code + "）"
					}
					messages = append(messages, message)
					if errors.Is(eventErr, api.ErrActivity26OutcomeUnknown) {
						uncertain, blocked = true, true
						break
					}
				}
				continue
			}
			var actionErr error
			if strings.EqualFold(strings.TrimSpace(task.FrontConfigs.TaskType), "question") {
				if feedback == nil {
					t.pending = true
					if feedbackErr != nil {
						messages = append(messages, "年度问卷答案无效，仅跳过问卷："+feedbackErr.Error())
					} else {
						messages = append(messages, "年度问卷待配置真实答案")
					}
					continue
				}
				acted[task.ID.String()] = true
				actionErr = t.api.Activity26QuestionnaireContext(ctx, feedback)
			}
			if actionErr == nil && task.CallRegister {
				acted[task.ID.String()] = true
				actionErr = t.api.Activity26RegisterTaskContext(ctx, task.ID)
			}
			if actionErr == nil && task.CallComplete {
				acted[task.ID.String()] = true
				actionErr = t.api.Activity26CompleteTaskContext(ctx, task.ID)
			}
			if actionErr != nil {
				t.pending = true
				uncertain = uncertain || errors.Is(actionErr, api.ErrActivity26OutcomeUnknown)
				message := activity + " 手动任务未确认，停止该活动写入"
				if code := activityBusinessCode(actionErr); code != "" {
					message += "（业务码 " + code + "）"
				}
				messages = append(messages, message)
				blocked = true
				break
			}
		}
		// Only the fresh server list establishes completion; a successful POST
		// without changed finish flags is not reported as a completed task.
		latest, readErr := t.api.Activity26TaskListContext(ctx, activity)
		if readErr == nil {
			present := make(map[string]bool, len(latest))
			for _, task := range latest {
				present[task.ID.String()] = true
			}
			if len(latest) == 0 {
				readErr = errors.New("活动任务表为空，完成状态未确认")
			}
			for _, task := range listed {
				if !bool(task.Finished) && !present[task.ID.String()] {
					readErr = errors.New("活动任务从复查列表消失，完成状态未确认")
					break
				}
			}
		}
		if readErr != nil {
			t.pending = true
			messages = append(messages, activity+" 完成状态复查失败")
		} else {
			left := 0
			for _, task := range latest {
				if !task.Finished {
					left++
				}
			}
			if left > 0 {
				t.pending = true
			}
			messages = append(messages, fmt.Sprintf("%s 待完成%d项", activity, left))
		}
		points, pointErr := t.api.Activity26DrawPointsContext(ctx, activity)
		if pointErr != nil {
			t.pending = true
			messages = append(messages, activity+" 抽奖次数未确认")
			continue
		}
		if points == 0 {
			continue
		}
		if budget == 0 || blocked || uncertain || readErr != nil {
			t.pending = true
			messages = append(messages, fmt.Sprintf("%s 剩余%d次抽奖机会，本轮未继续提交", activity, points))
			continue
		}
		draws := 0
		for points > 0 && budget > 0 {
			budget-- // an uncertain request consumes this execution's local budget
			_, drawErr := t.api.Activity26DrawContext(ctx, activity)
			if drawErr != nil {
				t.pending = true
				uncertain = uncertain || errors.Is(drawErr, api.ErrActivity26OutcomeUnknown)
				messages = append(messages, activity+" 抽奖未确认，未自动重提")
				break
			}
			draws++
			remaining, verifyErr := t.api.Activity26DrawPointsContext(ctx, activity)
			if verifyErr != nil || remaining >= points {
				t.pending = true
				uncertain = true
				messages = append(messages, activity+" 抽奖次数变化未确认，停止后续抽奖")
				break
			}
			points = remaining
		}
		if points > 0 {
			t.pending = true
		}
		messages = append(messages, fmt.Sprintf("%s 收到%d次有效抽奖回包", activity, draws))
		if draws > 0 {
			if _, err := t.api.Activity26PrizeRecordsContext(ctx, activity, 1, 20); err != nil {
				t.pending = true
				messages = append(messages, activity+" 抽奖记录待核对")
			} else {
				messages = append(messages, activity+" 抽奖记录已查询（第1页）")
			}
		}
	}
	metadata, metadataPending := t.readAccountActivityInfo(ctx)
	messages = append(messages, metadata...)
	t.pending = t.pending || metadataPending
	if err := ctx.Err(); err != nil {
		return err
	}
	if uncertain {
		messages = append(messages, "存在待确认操作，本次未重提")
	}
	if t.pending {
		messages = append(messages, "未完成项以服务端完成位为准；实时转写等仍需真实事件，分享由同用户账号互助处理")
	}
	t.message = strings.Join(messages, "；")
	return nil
}

func annual26SafeManual(task api.Activity26Task) bool {
	if !task.ManualComplete {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(task.FrontConfigs.TaskType))
	if kind == "question" {
		return true
	}
	if strings.Contains(kind, "share") || strings.Contains(kind, "invite") {
		return false
	}
	// Runtime IDs are sent only for known, server-authorized manual view tasks.
	// Unknown/new manual tasks are not guessed from their numeric identifiers.
	switch strings.TrimSpace(task.Name) {
	case "浏览年度报告", "查看回忆故事相册":
		return true
	default:
		return false
	}
}

func (t *Annual26Task) feedback() (map[string]string, error) {
	raw := t.setting("CAIYUN_ANNUAL26_FEEDBACK_JSON")
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 4096 {
		return nil, errors.New("年度问卷配置超过大小限制")
	}
	var feedback map[string]string
	if json.Unmarshal([]byte(raw), &feedback) != nil || feedback == nil {
		return nil, errors.New("年度问卷配置必须为字符串字段 JSON 对象")
	}
	for key := range feedback {
		switch key {
		case "reasonChoice", "reasonDesc", "suggestChoice", "suggestDesc":
		default:
			return nil, errors.New("年度问卷配置包含不支持的字段")
		}
	}
	if strings.TrimSpace(feedback["reasonChoice"]) == "" || strings.TrimSpace(feedback["suggestChoice"]) == "" {
		return nil, errors.New("年度问卷配置缺少完整答案")
	}
	return feedback, nil
}
