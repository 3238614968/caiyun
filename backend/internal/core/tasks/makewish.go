package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"caiyun/internal/core/api"
	"caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

// MakeWishTask 全网许愿赢好礼（National_MakeWish）。
type MakeWishTask struct {
	*activityActions
	lastMessage string
	pending     bool
}

func NewMakeWishTask(client *http.Client, log *logger.Logger) *MakeWishTask {
	return &MakeWishTask{activityActions: newActivityActions(client, log)}
}

func (t *MakeWishTask) SetStorage(store Storage) *MakeWishTask {
	t.setStorage(store)
	return t
}

func (t *MakeWishTask) SetAccountContext(phone, authToken string) *MakeWishTask {
	t.setAccountContext(phone, authToken)
	return t
}

// makewishManualTasks 需要真实好友或人工体验入口的进阶任务。
var makewishManualTasks = map[string]string{
	"CLOUD_EXCHANGE": "AI豆兑换抽奖码（由独立兑换任务处理）",
	"SHARE_ACTIVITY": "好友助力（由 mutual_assist 处理）",
}

const (
	// 可软处理的登记业务码；不代表新获奖励，最终仍须复查任务完成位。
	makewishStepCompleted        = "96541032"
	makewishStepUnsupported      = "96541037"
	makewishMaxTaskRegistrations = 64
)

// makewishStepRegistrationOutcome 判定步骤登记业务码：ignore 表示可忽略，
// completed 表示服务端已判定任务完成。
func makewishStepRegistrationOutcome(err error) (ignore, completed bool) {
	switch activityBusinessCode(err) {
	case makewishStepCompleted:
		return true, true
	case makewishStepUnsupported:
		return true, false
	default:
		return false, false
	}
}

func (t *MakeWishTask) Run() (runErr error) {
	t.pending = false
	t.lastMessage = ""
	defer func() {
		if makewishCanceled(runErr) {
			t.pending = true
			t.lastMessage = "许愿任务已取消，服务端完成状态待确认"
		}
	}()
	var issues []error
	attempted := make(map[int]bool)
	autoChecked := make(map[int]bool)
	t.logger.Start("------【许愿赢好礼】------")
	t.api.PrepareActivitySession(api.MakeWishMarketName)

	home, err := t.api.MakeWishHome()
	if err != nil {
		return makewishSafeError("获取许愿首页", err)
	}
	if !home.Config.CanEarnCodes {
		t.lastMessage = fmt.Sprintf("本期攒码时间已结束或未开放，已有抽奖码%d张", home.RaffleCodes.TotalCount)
		return nil
	}
	if home.Wish == nil {
		if err := t.performWish(); err != nil {
			issues = append(issues, makewishSafeError("许愿", err))
			if makewishCanceled(err) {
				return errors.Join(issues...)
			}
		}
		home, err = t.api.MakeWishHome()
		if err != nil {
			return errors.Join(append(issues, makewishSafeError("复查许愿首页", err))...)
		}
	}

	tasks, needAutoAdvance, err := t.api.MakeWishTaskList()
	if err != nil {
		return errors.Join(append(issues, makewishSafeError("获取许愿任务列表", err))...)
	}
	// Only the server may unlock disabled tasks. Refresh once after its requested
	// basic check; never replay the same check just because it stayed pending.
	if needAutoAdvance {
		for _, task := range tasks {
			if task.TaskID > 0 && task.AutoAdvance && !strings.EqualFold(task.TaskState, "FINISH") {
				autoChecked[task.TaskID] = true
				attempted[task.TaskID] = true
			}
		}
		if _, err := t.api.MakeWishAutoAdvance(nil); err != nil {
			if ignore, _ := makewishStepRegistrationOutcome(err); !ignore {
				issues = append(issues, makewishSafeError("推进许愿基础任务", err))
			}
			if makewishCanceled(err) || activityBusinessCode(err) == "" {
				t.pending = true
				t.lastMessage = "基础任务检查结果未确认，本次停止推进，未自动重提"
				return errors.Join(issues...)
			}
		}
		tasks, _, err = t.api.MakeWishTaskList()
		if err != nil {
			t.pending = true
			return errors.Join(append(issues, makewishSafeError("复查许愿解锁状态", err))...)
		}
	}

	var advanceIDs []int
	manualReasons := make(map[int]string)
	seen := make(map[int]bool)
	// Action results belong to this account/run, including failures. A repeated
	// row or a second registration route must not replay an ambiguous mutation.
	actionResults := make(map[string]error)
	registrations := 0
	for _, task := range tasks {
		if task.TaskID <= 0 || seen[task.TaskID] {
			continue
		}
		seen[task.TaskID] = true
		if strings.EqualFold(task.TaskState, "FINISH") {
			delete(attempted, task.TaskID)
			continue
		}
		// The separately configured exchange stays outside this task's result.
		// Other unconfirmed rows, including manual and unknown tasks, stay pending.
		if task.TaskCode != "CLOUD_EXCHANGE" {
			attempted[task.TaskID] = true
		}
		if reason, manual := makewishManualTasks[task.TaskCode]; manual {
			manualReasons[task.TaskID] = reason
			continue
		}
		actionKey, action := t.makewishAction(task)
		click, auto := task.ClickAdvance, task.AutoAdvance
		switch task.TaskCode {
		case "DAILY_CHECKIN", "ENABLE_NOTIFICATION", "ENABLE_NOTIFICATION_V2":
			// Read server-side evidence only; never report a fabricated device state.
			click = false
		case "CLOUD_SIGN_IN":
			// This is a click-advance task, not a new cloud-centre sign-in action.
			auto = false
		default:
			if action == nil {
				manualReasons[task.TaskID] = task.TaskName + "(" + task.TaskCode + ")"
				continue
			}
		}
		attempted[task.TaskID] = true
		t.pending = true
		// Registration flags select reporting routes, not permission to perform a
		// known real action. Event-counted tasks may expose neither route.
		if !strings.EqualFold(task.TaskState, "WAIT") ||
			(task.ViewAvailability != "" && !strings.EqualFold(task.ViewAvailability, "AVAILABLE")) ||
			(action == nil && !click && !auto) {
			manualReasons[task.TaskID] = task.TaskCode + "（等待服务端开放）"
			continue
		}
		if registrations >= makewishMaxTaskRegistrations {
			manualReasons[task.TaskID] = task.TaskCode + "（本轮登记上限）"
			continue
		}
		registrations++
		if action != nil {
			actionErr, tried := actionResults[actionKey]
			if !tried {
				actionErr = action()
				actionResults[actionKey] = actionErr
			}
			if actionErr != nil {
				issues = append(issues, makewishSafeError("许愿真实动作/"+task.TaskCode, actionErr))
				if makewishCanceled(actionErr) {
					return errors.Join(issues...)
				}
				continue
			}
		}
		if click {
			if err := t.api.MakeWishPageClick(task.TaskID); err != nil {
				ignore, completed := makewishStepRegistrationOutcome(err)
				if !ignore {
					issues = append(issues, makewishSafeError("登记许愿步骤", err))
					if makewishCanceled(err) {
						return errors.Join(issues...)
					}
					continue
				}
				// Neither unsupported nor already-completed means newly earned.
				// Keep both in confirmation tracking until the list says FINISH.
				if completed {
					continue
				}
			}
		}
		if auto && (!autoChecked[task.TaskID] || action != nil) {
			advanceIDs = append(advanceIDs, task.TaskID)
		}
	}
	if len(advanceIDs) > 0 {
		if _, err := t.api.MakeWishAutoAdvance(advanceIDs); err != nil {
			if ignore, _ := makewishStepRegistrationOutcome(err); !ignore {
				issues = append(issues, makewishSafeError("推进许愿任务", err))
			}
			if makewishCanceled(err) {
				return errors.Join(issues...)
			}
		}
	}

	// Only refetched state confirms completion and the current code total. The
	// registration response (including advancedTasks) is not a reward receipt.
	latest, err := t.api.MakeWishHome()
	if err != nil {
		issues = append(issues, makewishSafeError("复查许愿首页", err))
		if makewishCanceled(err) {
			return errors.Join(issues...)
		}
	} else {
		home = latest
	}
	if len(attempted) > 0 {
		latestTasks, _, checkErr := t.api.MakeWishTaskList()
		if checkErr != nil {
			issues = append(issues, makewishSafeError("复查许愿任务完成位", checkErr))
			if makewishCanceled(checkErr) {
				return errors.Join(issues...)
			}
		} else {
			for _, task := range latestTasks {
				if strings.EqualFold(task.TaskState, "FINISH") {
					delete(attempted, task.TaskID)
					delete(manualReasons, task.TaskID)
				}
			}
		}
	}
	t.pending = len(tasks) == 0 || len(attempted) > 0
	parts := make([]string, 0, 4)
	if home.Wish != nil {
		parts = append(parts, "当前愿望: "+home.Wish.PrizeName)
	} else {
		parts = append(parts, "本期未许愿")
	}
	parts = append(parts, fmt.Sprintf("抽奖码%d张", home.RaffleCodes.TotalCount))
	var manualNames []string
	for _, task := range tasks {
		if reason := manualReasons[task.TaskID]; reason != "" {
			manualNames = append(manualNames, reason)
			delete(manualReasons, task.TaskID)
		}
	}
	if len(manualNames) > 0 {
		parts = append(parts, "需手动: "+strings.Join(manualNames, "、"))
	}
	if len(tasks) == 0 {
		parts = append(parts, "任务表为空，完成状态待确认")
	} else if t.pending {
		parts = append(parts, fmt.Sprintf("%d项任务服务端尚未确认完成", len(attempted)))
	}
	t.lastMessage = strings.Join(parts, "; ")
	if err := errors.Join(issues...); err != nil {
		return err
	}
	if t.pending {
		t.logger.Info("许愿赢好礼: " + t.lastMessage)
	} else {
		t.logger.Success("许愿赢好礼: " + t.lastMessage)
	}
	return nil
}

func makewishCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func makewishSafeError(operation string, err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", operation, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", operation, context.DeadlineExceeded)
	}
	if code := activityBusinessCode(err); code != "" {
		if _, parseErr := strconv.ParseUint(code, 10, 64); parseErr == nil {
			return &api.ActivityBusinessError{Operation: operation, Code: code}
		}
	}
	return fmt.Errorf("%s失败（请求或响应未确认）", operation)
}

func (t *MakeWishTask) makewishAction(task api.MakeWishTask) (string, func() error) {
	switch task.TaskCode {
	case "MOMENTS_9PIC":
		return task.TaskCode, func() error { _, err := t.api.CompleteNineGridTask(); return err }
	case "AI_CAMERA":
		return task.TaskCode, t.api.CompleteAICameraTask
	case "AI_LINGXI":
		return task.TaskCode, t.api.CompleteLingxiChat
	case "BACKUP_FILE", "BACKUP_FILE_V2":
		return "BACKUP_FILE", t.performAlbumBackup
	case "UPLOAD_20":
		return task.TaskCode, func() error { return t.ensureMonthlyUploads(task.TaskDescription) }
	case "PC_UPLOAD":
		return task.TaskCode, func() error {
			_, _, err := t.uploadTextFileWithChannel("makewish_pc_upload", "10200153")
			return err
		}
	case "CREATE_NOTE":
		return task.TaskCode, t.createTempNote
	case "AI_ERASE", "AI_AVATAR", "AI_SNAPSHOT":
		imageID := map[string]string{"AI_ERASE": "006", "AI_AVATAR": "007", "AI_SNAPSHOT": "034"}[task.TaskCode]
		return task.TaskCode, func() error { return t.api.CompleteFunAIImageTask(imageID) }
	}
	return "", nil
}

func (t *MakeWishTask) performWish() error {
	prizes, err := t.api.MakeWishPrizeList()
	if err != nil {
		return err
	}
	selected := api.SelectMakeWishPrize(prizes, os.Getenv("CAIYUN_MAKEWISH_PRIZE"))
	if selected == nil {
		return fmt.Errorf("许愿奖品列表为空")
	}
	if err := t.api.MakeWish(selected.MakeWishPrizeID); err != nil {
		return err
	}
	t.logger.Success(fmt.Sprintf("许愿成功: %s", selected.PrizeName))
	return nil
}

func (t *MakeWishTask) Message() string {
	return strings.TrimSpace(t.lastMessage)
}

func (t *MakeWishTask) Pending() bool { return t.pending }

// makewishMonthlyUploadTarget 与 ensureMonthlyUploads 共同实现“本月累计上传
// 文件满 N 个”任务的差额补齐，只上传缺口数量，避免堆积。
const makewishMonthlyUploadTarget = 20

func (t *MakeWishTask) ensureMonthlyUploads(description string) error {
	uploaded := parseWishUploadCount(description)
	missing := makewishMonthlyUploadTarget - uploaded
	if missing < 1 {
		return nil
	}
	if missing > makewishMonthlyUploadTarget {
		missing = makewishMonthlyUploadTarget
	}
	for i := 0; i < missing; i++ {
		if _, _, err := t.uploadTextFile("makewish_upload"); err != nil {
			return err
		}
	}
	t.logger.Success(fmt.Sprintf("补齐本月上传文件 %d 个（原 %d/%d）", missing, uploaded, makewishMonthlyUploadTarget))
	return nil
}

var wishUploadCountPattern = regexp.MustCompile(`(\d+)\s*$`)

// parseWishUploadCount 从“本月累计上传文件X个”中提取 X。
func parseWishUploadCount(description string) int {
	text := strings.TrimSpace(description)
	if text == "" {
		return 0
	}
	// 去掉结尾的“个”等非数字单位后取尾部连续数字。
	text = strings.TrimRight(text, "个 ")
	match := wishUploadCountPattern.FindStringSubmatch(text)
	if len(match) != 2 {
		return 0
	}
	value, err := strconv.Atoi(match[1])
	if err != nil || value < 0 {
		return 0
	}
	return value
}
