package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"caiyun/internal/core/api"
	"caiyun/internal/core/http"
	"caiyun/internal/core/logger"
	"caiyun/internal/core/utils"
)

const (
	taskListDefaultBackupRetryCount = 1
	taskListDefaultBackupWaitSecond = 20
)

var taskListRandomCloudTaskIDs = map[int]bool{
	478: true,
}

// 通知连续奖励由独立模块处理，不能以通用点击代替每日设备状态。
var taskListBuiltinSkipTaskIDs = map[int]string{
	1021: "邮件通知奖励建议走消息推送奖励任务",
}

// TaskListTask 任务列表任务（含翻倍奖励和常规任务自动执行）
type TaskListTask struct {
	client           *http.Client
	logger           *logger.Logger
	api              *api.CaiyunAPI
	fileAPI          *api.FileAPI
	storage          Storage
	phone            string
	authToken        string
	claimedCloud     int
	expansionPending bool
	pending          bool
	message          string
	wait             func(time.Duration)
	gp               bool
	gpCloudMessage   string
	gpCloudProbed    bool
}

func NewGPTaskListTask(client *http.Client, log *logger.Logger) *TaskListTask {
	t := NewTaskListTask(client, log)
	t.api = api.NewGPSignInAPI(client)
	t.gp = true
	return t
}

func (t *TaskListTask) ClaimedCloud() int { return t.claimedCloud }
func (t *TaskListTask) Pending() bool     { return t.pending }
func (t *TaskListTask) Message() string   { return t.message }

type taskListItem struct {
	MarketName string
	GroupKey   string
	Task       api.Task
}

var taskListV2Groups = []string{"beiyong1", "cloudEmail", "time", "day", "month"}

// NewTaskListTask 创建任务列表任务
func NewTaskListTask(client *http.Client, logger *logger.Logger) *TaskListTask {
	return &TaskListTask{
		client:  client,
		logger:  logger,
		api:     api.NewCaiyunAPI(client),
		fileAPI: api.NewFileAPI(client),
		storage: NewMemoryStore(),
	}
}

// SetStorage 设置任务存储（记录临时资源，供收尾清理）
func (t *TaskListTask) SetStorage(store Storage) *TaskListTask {
	if store != nil {
		t.storage = store
	}
	return t
}

// SetAccountContext 设置账号上下文（手机号和原始 token）
func (t *TaskListTask) SetAccountContext(phone, authToken string) *TaskListTask {
	t.phone = strings.TrimSpace(phone)
	t.authToken = strings.TrimSpace(authToken)
	return t
}

// Run 执行任务列表任务
func (t *TaskListTask) Run() error {
	t.logger.Start("------【任务列表】------")
	t.claimedCloud = 0
	t.pending = false
	t.message = ""
	t.gpCloudMessage = ""
	t.gpCloudProbed = false
	if t.gp {
		resp, err := t.api.SignIn()
		if err != nil {
			return err
		}
		if resp == nil || resp.Code == nil || *resp.Code != 0 {
			if resp == nil {
				return fmt.Errorf("GP 渠道签到返回空响应")
			}
			return fmt.Errorf("GP 渠道签到失败: code=%s %s", resp.CodeText(), resp.MessageText())
		}
		runErr := t.runAutomaticTasks()
		checkErr := t.checkIncompleteTasks()
		t.message = "GP 独立任务渠道：" + t.message
		if t.pending {
			t.message += "；部分行为可能延迟结算，下次运行复查"
		}
		if t.cleanupTemporaryShareLinks() {
			t.cleanupTemporaryFiles()
		}
		return errors.Join(runErr, checkErr)
	}

	// 1. 先尝试领取已完成未领取的任务奖励
	_ = t.receiveCompletedTaskRewards()

	// 2. 注册新版任务中心所需 deviceId，避免部分 taskListV2 任务点击失败。
	t.registerTaskDevice()

	// 3. 自动执行可安全点击的常规任务
	runErr := t.runAutomaticTasks()

	// 4. 再次领取任务奖励（覆盖刚执行完成的任务）
	rewardErr := t.receiveCompletedTaskRewards()

	// 完成状态必须在回收上传/分享素材之前确认。
	checkErr := t.checkIncompleteTasks()
	if t.gpCloudMessage != "" {
		t.message += "；" + t.gpCloudMessage
	}

	// 5. 先撤销分享链接，再删除临时文件，避免在任务上报前破坏分享行为。
	if t.cleanupTemporaryShareLinks() {
		t.cleanupTemporaryFiles()
	}

	return errors.Join(runErr, rewardErr, checkErr)
}

func (t *TaskListTask) registerTaskDevice() {
	resp, err := t.api.DoTaskPost()
	if err != nil {
		t.logger.Debug("新版任务中心 deviceId 注册失败", err)
		return
	}
	if resp != nil && !resp.IsSuccess() {
		t.logger.Debug(fmt.Sprintf("新版任务中心 deviceId 注册返回异常: code=%v msg=%s", resp.Code, resp.MessageText()))
	}
}

// receiveTaskExpansion 领取翻倍奖励（参考原版 taskExpansionTask，支持一次自动备份重试）
func (t *TaskListTask) receiveTaskExpansion() error {
	t.expansionPending = false
	retryCount := t.getEnvInt("CAIYUN_TASK_BACKUP_RETRY_COUNT", taskListDefaultBackupRetryCount)
	if retryCount < 0 {
		retryCount = 0
	}
	waitSecond := t.getEnvInt("CAIYUN_TASK_BACKUP_WAIT_SECONDS", taskListDefaultBackupWaitSecond)
	if waitSecond <= 0 {
		waitSecond = taskListDefaultBackupWaitSecond
	}

	for attempt := 0; attempt <= retryCount; attempt++ {
		resp, err := t.api.GetTaskExpansion()
		if err != nil {
			t.logger.Error("获取备份额外奖励失败", err)
			return fmt.Errorf("获取翻倍奖励状态失败: %w", err)
		}
		if resp == nil || parseCaiyunCode(resp.Code) != 0 {
			var code interface{}
			if resp != nil {
				code = resp.Code
			}
			return fmt.Errorf("获取翻倍奖励状态失败: code=%v", code)
		}
		if resp.Result == nil {
			return fmt.Errorf("获取翻倍奖励状态失败: result 为空")
		}

		resultMap, ok := resp.Result.(map[string]interface{})
		if !ok {
			return fmt.Errorf("获取翻倍奖励状态失败: result 类型不正确")
		}

		curMonthBackup := toBool(resultMap["curMonthBackup"])
		if !curMonthBackup {
			if attempt < retryCount {
				t.logger.Warn("本月未开启备份，尝试自动备份后重试翻倍奖励检查")
				if err := t.tryBackupForTaskExpansion(); err != nil {
					t.logger.Error("备份翻倍前的相册备份失败", err)
					t.expansionPending = true
					return fmt.Errorf("翻倍奖励前置备份失败: %w", err)
				}
				t.logger.Debug(fmt.Sprintf("等待 %d 秒后重试翻倍奖励检查", waitSecond))
				time.Sleep(time.Duration(waitSecond) * time.Second)
				continue
			}

			t.logger.Warn("本月未开启备份，将无法获取翻倍奖励，需要手动开启")
			t.expansionPending = true
			return nil
		}

		curMonthTaskRecordCount := toInt(resultMap["curMonthTaskRecordCount"])
		acceptDate := toString(resultMap["acceptDate"])
		if curMonthTaskRecordCount > 0 && acceptDate != "" {
			receiveResp, err := t.api.ReceiveTaskExpansion(acceptDate)
			if err != nil {
				t.logger.Error("领取翻倍奖励失败", err)
				return fmt.Errorf("领取翻倍奖励失败: %w", err)
			}
			if receiveResp == nil {
				return fmt.Errorf("领取翻倍奖励失败: 响应为空")
			}
			if !receiveResp.IsSuccess() {
				return fmt.Errorf("领取翻倍奖励失败: %s", receiveResp.MessageText())
			}

			if receiveResp.Result != nil {
				if receiveResultMap, ok := receiveResp.Result.(map[string]interface{}); ok {
					if cloudCount, ok := receiveResultMap["cloudCount"]; ok {
						t.logger.Success(fmt.Sprintf("领取到%v个云朵", cloudCount))
					}
				}
			}
		}

		nextMonthTaskRecordCount := toInt(resultMap["nextMonthTaskRecordCount"])
		if nextMonthTaskRecordCount > 0 {
			t.logger.Debug(fmt.Sprintf("下月可领取%d个云朵", nextMonthTaskRecordCount))
		}
		return nil
	}
	return nil
}

// tryBackupForTaskExpansion 尝试触发一次备份（用于满足翻倍奖励条件）
func (t *TaskListTask) tryBackupForTaskExpansion() error {
	actions := newActivityActions(t.client, t.logger)
	actions.setStorage(t.storage)
	actions.setAccountContext(t.phone, t.authToken)
	// A PC text upload is not an Android album backup. Reuse the real photo
	// upload + createSnapshot/completeSnapshot flow used by activity tasks.
	return actions.performAlbumBackup()
}

// runAutomaticTasks 自动执行通用 clickTask 任务
func (t *TaskListTask) runAutomaticTasks() error {
	items, err := t.fetchAllTaskItems()
	var actionErrors []error
	if err != nil {
		t.logger.Error("部分任务列表查询失败，继续处理已确认的任务", err)
		actionErrors = append(actionErrors, err)
	}

	skipIDs := t.loadSkipTaskIDs()
	sharedUploadProcessed := false
	for _, item := range items {
		task := item.Task

		if task.ID <= 0 {
			continue
		}
		if isTaskCompleted(task) || taskCompletedToday(task) {
			continue
		}
		if skipIDs[task.ID] {
			t.logger.Debug(fmt.Sprintf("按配置跳过任务：%s(%d)", task.Name, task.ID))
			continue
		}
		if isTaskDisabledByServer(task) {
			continue
		}
		if task.ID == 522 && sharedUploadProcessed {
			continue
		}
		if handled, actionErr := t.handleSpecialTask(item); handled {
			if actionErr != nil {
				actionErrors = append(actionErrors, fmt.Errorf("%s/%d: %w", item.MarketName, task.ID, actionErr))
			}
			if task.ID == 522 && actionErr == nil {
				sharedUploadProcessed = true
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if reason, ok := taskListBuiltinSkipTaskIDs[task.ID]; ok {
			t.logger.Debug(fmt.Sprintf("保留手动/独立处理：%s(%d)，原因：%s", task.Name, task.ID, reason))
			continue
		}

		clickKeys := t.getTaskClickKeys(task)
		if len(clickKeys) == 0 {
			continue
		}

		// Even a click-only task may have several server-side steps.
		runErr := t.executeTaskSteps(item, nil)
		if runErr != nil {
			t.logger.Debug(fmt.Sprintf("自动执行任务失败（保留手动处理）：%s(%d)：%v", task.Name, task.ID, runErr))
			actionErrors = append(actionErrors, fmt.Errorf("%s/%d: %w", item.MarketName, task.ID, runErr))
			continue
		}

		t.logger.Debug(fmt.Sprintf("已尝试自动执行任务：%s(%d)", task.Name, task.ID))
		time.Sleep(500 * time.Millisecond)
	}
	return errors.Join(actionErrors...)
}

// receiveCompletedTaskRewards 领取已完成未领取的任务奖励（status=1）
func (t *TaskListTask) receiveCompletedTaskRewards() error {
	items, err := t.fetchAllTaskItems()
	var claimErrors []error
	if err != nil {
		t.logger.Debug("部分任务列表查询失败，继续领取已确认的奖励", err)
		if len(items) == 0 {
			return err
		}
		claimErrors = append(claimErrors, err)
	}
	for _, item := range items {
		task := item.Task
		// ★ 第 77 轮：V3 的 1003/1021 领奖位走 receiveTask（bundle 原文：
		// canReceive==1 时 GET /signin/page/receiveTask?taskId=），不走 receiveList。
		if (task.ID == 1003 || task.ID == 1021) && taskHasClaimableReward(task) {
			if err := t.api.ReceiveTaskRewardForMarket(item.MarketName, strconv.Itoa(task.ID)); err != nil {
				t.logger.Debug(fmt.Sprintf("任务领奖位领取失败：%s(%d)：%v", task.Name, task.ID, err))
				claimErrors = append(claimErrors, fmt.Errorf("%s/%d: %w", item.MarketName, task.ID, err))
			} else {
				t.logger.Success(fmt.Sprintf("任务领奖位领取成功：%s(%d)", task.Name, task.ID))
			}
			continue
		}
		// V3 task IDs are not cloud reward IDs. Completed V3 tasks use the
		// receiveList bubbles below, including those without canReceive flags.
		// Temporary activity IDs also require modern completion records; a
		// legacy status=1 cannot authorize receiveTask or confirm completion.
		if item.MarketName == "sign_in_3" && (task.ID == 587 || task.ID == 588) {
			continue
		}
		if task.State != "" || task.Status != 1 {
			continue
		}

		if err := t.api.ReceiveTaskRewardForMarket(item.MarketName, strconv.Itoa(task.ID)); err != nil {
			t.logger.Debug(fmt.Sprintf("自动领取任务奖励失败：%s(%d)：%v", task.Name, task.ID, err))
			claimErrors = append(claimErrors, fmt.Errorf("%s/%d: %w", item.MarketName, task.ID, err))
			continue
		}

		t.logger.Success(fmt.Sprintf("领取任务奖励成功：%s(%d)", task.Name, task.ID))
		time.Sleep(300 * time.Millisecond)
	}
	response, claimErr := t.api.ReceivePendingCloudRewards()
	if response != nil {
		if payload, ok := response.Result.(map[string]interface{}); ok {
			t.claimedCloud += responseNumber(payload["receivedCloud"])
		}
		t.logger.Info(response.MessageText())
	}
	if claimErr != nil {
		claimErrors = append(claimErrors, claimErr)
	}
	t.receiveGPCloudRewards()
	return errors.Join(claimErrors...)
}

// receiveGPCloudRewards 镜像 gp 域待领云朵探测（实测 receiveV3 回 615，需 App
// 领取视为正常）。gp 票缺失时降级跳过，不阻塞 m 域主流程；每次 Run 只探测一次，
// 结果并入 Message。gp 云朵与 m 域余额分域统计，不计入 claimedCloud。
func (t *TaskListTask) receiveGPCloudRewards() {
	if t.gpCloudProbed || strings.TrimSpace(t.client.GetJWTTokenGP()) == "" {
		return
	}
	t.gpCloudProbed = true
	response, err := t.api.ReceivePendingCloudRewardsGP()
	if err != nil {
		t.gpCloudMessage = fmt.Sprintf("gp待领云朵探测失败：%v", err)
		t.logger.Debug(t.gpCloudMessage)
		return
	}
	t.gpCloudMessage = response.MessageText()
	t.logger.Info(t.gpCloudMessage)
}

func taskHasClaimableReward(task api.Task) bool {
	if !strings.EqualFold(task.State, "FINISH") {
		return false
	}
	for _, button := range task.Button {
		if toBool(button["canReceive"]) {
			return true
		}
	}
	return false
}

// checkIncompleteTasks 检查未完成任务
func (t *TaskListTask) checkIncompleteTasks() error {
	items, err := t.fetchAllTaskItems()
	if err != nil {
		t.logger.Error("部分任务状态查询失败:", err)
	}

	skipIDs := t.loadSkipTaskIDs()
	var unfinished, today, unclaimed []string
	finished, skipped := 0, 0
	for _, item := range items {
		task := item.Task
		if task.ID <= 0 {
			continue
		}
		if skipIDs[task.ID] || isTaskDisabledByServer(task) {
			skipped++
			continue
		}
		if (task.ID == 1003 || task.ID == 1021) && taskHasClaimableReward(task) {
			unclaimed = append(unclaimed, taskListLabel(item))
		}
		if isTaskCompleted(task) {
			finished++
			continue
		}
		if taskCompletedToday(task) {
			today = append(today, taskListLabel(item))
			continue
		}

		groupName := getGroupName(item.GroupKey)
		taskName := getTaskName(task.ID)
		if taskName == "" {
			taskName = task.Name
		}

		t.logger.Warn(fmt.Sprintf("服务端仍显示待完成：%s：%s(%d)，可能需要继续等待、账号资格或 App 内操作", groupName, taskName, task.ID))
		unfinished = append(unfinished, fmt.Sprintf("%s（步骤%d，进度%d）", taskListLabel(item), task.CurrStep, task.Process))
	}
	t.pending = err != nil || len(unfinished) > 0 || len(unclaimed) > 0
	t.message = fmt.Sprintf("服务端已完成%d项", finished)
	if len(today) > 0 {
		t.message += "；今日已完成，继续按日累计：" + strings.Join(today, "、")
	}
	if len(unfinished) > 0 {
		t.message += fmt.Sprintf("；待完成%d项：%s", len(unfinished), strings.Join(unfinished, "、"))
	}
	if len(unclaimed) > 0 {
		t.message += fmt.Sprintf("；待领奖%d项：%s", len(unclaimed), strings.Join(unclaimed, "、"))
	}
	if skipped > 0 {
		t.message += fmt.Sprintf("；按配置或服务端禁用跳过%d项", skipped)
	}
	if err != nil {
		t.message += "；部分任务状态查询失败，不能确认完成：" + err.Error()
	}
	return err
}

// handleSpecialTask executes tasks that require a real cloud, AI or sharing action.
func (t *TaskListTask) handleSpecialTask(item taskListItem) (bool, error) {
	task := item.Task
	var action func() error
	switch task.ID {
	case 1057, 1028:
		action = t.api.CompleteAIWorkbenchTask
	case 106:
		action = func() error { return t.handleUploadTask(1, "", "") }
	case 107:
		action = t.handleNoteTask
	case 110:
		action = func() error { return t.handleUploadTask(1, "10000023", "") }
	case 113:
		action = func() error { return t.handleUploadTask(1, "10200153", "") }
	case 614, 615, 1080, 1081:
		action = t.handlePhotoUploadTask
	case 585, 616, 618, 1082, 1084:
		action = t.api.CompleteAICameraTask
	case 587, 588:
		if t.gp || item.MarketName != "sign_in_3" {
			return false, nil
		}
		if task.ID == 587 {
			action = func() error { return t.handleMemoryPhotoTask(item) }
		} else {
			action = t.api.GenerateTravelGuide
		}
	case 589:
		if t.gp || item.MarketName != "sign_in_3" {
			return false, nil
		}
		action = func() error { _, err := t.api.CompleteNineGridTask(); return err }
	case 617, 1083:
		action = func() error { return t.api.CompleteFunAIImageTask("006") }
	case 609, 1075:
		action = t.api.CompleteLingxiChat
	case 547:
		action = t.api.CreateTaskKnowledgeBase
	case 319, 409, 431, 604, 1003, 1005, 1017, 1055:
		// These sign-in center tasks are driven by a real cloud file action.
		action = func() error { return t.handleUploadTask(1, "10000023", "") }
	case 434:
		action = t.handleShareFileTask
	case 522:
		action = func() error { return t.handleMonthlyUploadTask(item) }
	default:
		if hasTaskStep(task, "email") {
			return false, nil
		}
		switch {
		case item.MarketName == "newsign_139mail" && strings.Contains(task.Name, "AI工作台"):
			action = t.api.CompleteAIWorkbenchTask
		case strings.Contains(task.Name, "智能消除"):
			action = func() error { return t.api.CompleteFunAIImageTask("006") }
		case strings.Contains(task.Name, "AI相机"), strings.Contains(task.Name, "拍照问AI"):
			action = t.api.CompleteAICameraTask
		case strings.Contains(task.Name, "AI助手对话"), strings.Contains(task.Name, "灵犀对话"):
			action = t.api.CompleteLingxiChat
		case strings.Contains(task.Name, "欢乐瞬间"), strings.Contains(task.Name, "团圆照"):
			action = t.handlePhotoUploadTask
		default:
			return false, nil
		}
	}
	return true, t.executeTaskSteps(item, action)
}

func (t *TaskListTask) reportTaskAction(item taskListItem) error {
	response, err := t.api.DoTaskPostForTask(item.MarketName, item.Task.ID)
	if err != nil {
		return err
	}
	if response == nil || !response.IsSuccess() {
		if response == nil {
			return fmt.Errorf("doTaskPost 返回空响应")
		}
		return fmt.Errorf("doTaskPost code=%v msg=%s", response.Code, response.MessageText())
	}
	for _, key := range taskActionRegistrationKeys(item.Task) {
		if err := t.api.DoTaskWithMarket(item.MarketName, key, strconv.Itoa(item.Task.ID)); err != nil {
			return err
		}
	}
	return nil
}

func taskActionRegistrationKeys(task api.Task) []string {
	switch task.ID {
	case 587, 588:
		return []string{"task"}
	case 1003:
		return []string{"openAppPush"}
	case 1005:
		return []string{"task2"}
	case 409:
		if task.CurrStep > 0 {
			return []string{"task2"}
		}
		return []string{"task", "task2"}
	default:
		// 上传类任务的步骤名（如 106 的 [sendcloud, nda, click]）也要逐个登记，
		// 只发 key=task 时 nda/click 步不认（参考实现对全表发 9 个 key，
		// 发错的服务端只是忽略）。
		return []string{"task", "sendcloud", "nda", "click"}
	}
}

func hasTaskStep(task api.Task, step string) bool {
	for _, item := range task.StepTypeSet {
		if strings.EqualFold(item, step) {
			return true
		}
	}
	return false
}

// handleUploadTask 执行上传类任务（110/522）
func (t *TaskListTask) handleUploadTask(times int, channelSrc, opType string) error {
	if times <= 0 {
		return nil
	}
	if t.fileAPI == nil {
		return fmt.Errorf("文件 API 未初始化")
	}

	for i := 0; i < times; i++ {
		name := fmt.Sprintf("auto_upload_%d_%d.txt", time.Now().UnixNano(), i)
		resp, err := t.fileAPI.UploadRandomFile(&api.UploadRandomFileRequest{
			ParentFileID: "/",
			Name:         name,
			ChannelSrc:   channelSrc,
			OpType:       opType,
			Ext:          ".txt",
		})
		if resp != nil && resp.FileID != "" {
			if registerErr := AppendStringList(t.storage, KeyTempFiles, resp.FileID); registerErr != nil {
				return errors.Join(err, fmt.Errorf("登记上传回收失败: %w", registerErr))
			}
		}
		if err != nil {
			return err
		}
		if resp == nil || resp.FileID == "" {
			return fmt.Errorf("上传任务文件未返回 fileId")
		}
		_ = AppendStringList(t.storage, KeyTempFiles, resp.FileID)
		t.logger.Debug(fmt.Sprintf("上传临时文件成功：%s", resp.FileID))
		if i < times-1 {
			time.Sleep(500 * time.Millisecond)
		}
	}
	return nil
}

func (t *TaskListTask) handlePhotoUploadTask() error {
	if t.fileAPI == nil {
		return fmt.Errorf("文件 API 未初始化")
	}
	content, err := api.GenerateUniqueSampleJPEG(600, 800)
	if err != nil {
		return err
	}
	resp, err := t.fileAPI.UploadRandomFile(&api.UploadRandomFileRequest{
		ParentFileID: "/",
		Name:         fmt.Sprintf("auto_photo_%d.jpg", time.Now().UnixNano()),
		Content:      content,
		ContentType:  "image/jpeg",
		ChannelSrc:   "10000023",
		Ext:          ".jpg",
	})
	if resp != nil && resp.FileID != "" {
		if registerErr := AppendStringList(t.storage, KeyTempFiles, resp.FileID); registerErr != nil {
			return errors.Join(err, fmt.Errorf("登记照片回收失败: %w", registerErr))
		}
	}
	if err != nil {
		return err
	}
	if resp == nil || resp.FileID == "" {
		return fmt.Errorf("照片上传未返回 fileId")
	}
	return AppendStringList(t.storage, KeyTempFiles, resp.FileID)
}

// handleShareFileTask 执行分享文件任务（434）
func (t *TaskListTask) handleShareFileTask() error {
	if t.phone == "" {
		return fmt.Errorf("缺少手机号，无法创建分享链接")
	}

	fileName := fmt.Sprintf("auto_share_%d.txt", time.Now().UnixNano())
	uploadResp, err := t.fileAPI.UploadRandomFile(&api.UploadRandomFileRequest{
		ParentFileID: "/",
		Name:         fileName,
		ChannelSrc:   "10000023",
		Ext:          ".txt",
	})
	if uploadResp != nil && uploadResp.FileID != "" {
		if registerErr := AppendStringList(t.storage, KeyTempFiles, uploadResp.FileID); registerErr != nil {
			return errors.Join(err, fmt.Errorf("登记分享文件回收失败: %w", registerErr))
		}
	}
	if err != nil {
		return err
	}
	if uploadResp == nil || uploadResp.FileID == "" {
		return fmt.Errorf("分享文件任务创建临时文件失败")
	}
	fileID := uploadResp.FileID
	_ = AppendStringList(t.storage, KeyTempFiles, fileID)

	resp, err := t.api.GetOutLink(t.phone, []string{fileID}, fileName)
	if err != nil {
		return err
	}
	if resp == nil {
		return fmt.Errorf("分享接口返回为空")
	}

	codeStr := strings.TrimSpace(fmt.Sprint(resp.Code))
	if !resp.Success && codeStr != "" && codeStr != "0" {
		return fmt.Errorf("创建分享链接失败: code=%v, msg=%s", resp.Code, resp.Message)
	}

	var linkIDs []string
	for _, item := range resp.Data.GetOutLinkRes.GetOutLinkResSet {
		if item.LinkID != "" {
			linkIDs = append(linkIDs, item.LinkID)
		}
	}
	if len(linkIDs) == 0 {
		return fmt.Errorf("创建分享链接成功但未拿到 linkID")
	}

	t.logger.Success(fmt.Sprintf("分享文件成功：%s(%s)", fileName, fileID))
	return AppendStringList(t.storage, KeyTempLinks, linkIDs...)
}

func (t *TaskListTask) handleMonthlyUploadTask(item taskListItem) error {
	// Counts in the batch snapshot predate the other upload/photo/share tasks.
	current, err := t.queryTaskByMarket(item.MarketName, item.GroupKey, item.Task.ID)
	if err != nil {
		return err
	}
	if current == nil {
		return fmt.Errorf("读取月上传任务进度失败")
	}
	task := *current
	currentProcess := task.Process
	target := 100
	if currentProcess >= target || strings.EqualFold(task.State, "FINISH") {
		return nil
	}

	for attempt := 0; attempt < 5; attempt++ {
		remaining := target - currentProcess
		if remaining <= 0 {
			return nil
		}
		// Reconcile in small batches; never upload another 100 files just because
		// the callback has not caught up with the previous batch.
		if remaining > 20 {
			remaining = 20
		}
		if err := t.handleUploadTask(remaining, "10000023", ""); err != nil {
			return err
		}

		var refreshedTask *api.Task
		for poll := 0; poll < 3; poll++ {
			t.waitForTask(4 * time.Second)
			refreshedTask, err = t.queryTaskByMarket(item.MarketName, "time", task.ID)
			if err != nil {
				return err
			}
			if refreshedTask == nil {
				return fmt.Errorf("刷新月上传任务进度失败")
			}
			if isTaskCompleted(*refreshedTask) || refreshedTask.Process >= currentProcess+remaining {
				break
			}
		}
		if strings.EqualFold(refreshedTask.State, "FINISH") || refreshedTask.Process >= target {
			t.logger.Success("月上传补传任务执行成功")
			return nil
		}
		if refreshedTask.Process < currentProcess+remaining {
			t.pending = true
			t.logger.Warn(fmt.Sprintf("月上传回调尚未确认本批次，当前 %d/%d，下次复查后继续", refreshedTask.Process, target))
			return nil
		}
		currentProcess = refreshedTask.Process
	}

	t.pending = true
	return nil
}

func (t *TaskListTask) queryTaskByMarket(marketName, group string, taskID int) (*api.Task, error) {
	// Temporary activities can be absent from a successful V3 response. Read
	// their authoritative V2 group for both execution and final confirmation.
	if !t.gp && marketName == "sign_in_3" && group == "beiyong1" {
		return t.queryTaskV2ByGroup(group, taskID)
	}
	current, err := t.api.GetTaskListV3(marketName)
	if err == nil {
		for _, task := range current {
			if task.ID == taskID {
				return &task, nil
			}
		}
		if !t.gp && marketName == "sign_in_3" && group != "" {
			return t.queryTaskV2ByGroup(group, taskID)
		}
		return nil, nil
	}
	if !t.gp && marketName == "sign_in_3" {
		return t.queryTaskV2ByGroup(group, taskID)
	}
	return nil, err
}

// handleNoteTask 执行云笔记任务（107）
func (t *TaskListTask) handleNoteTask() error {
	if t.authToken == "" || t.phone == "" {
		return fmt.Errorf("缺少账号 token 或手机号")
	}

	noteAuth, err := t.api.GetNoteAuthToken(t.authToken, t.phone)
	if err != nil {
		return err
	}
	if noteAuth == nil || noteAuth.Headers["app_auth"] == "" {
		return fmt.Errorf("未获取到云笔记 app_auth")
	}

	noteID := utils.RandomString(32)
	title := utils.RandomString(3)
	if err := t.api.CreateNote(noteID, title, t.phone, noteAuth.Headers, nil); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	if err := t.api.DeleteNote(noteID, noteAuth.Headers); err != nil {
		return err
	}

	t.logger.Success("云笔记任务执行成功")
	return nil
}

// selectShareTargetFile 选择一个可分享的文件（优先临时上传文件）
func (t *TaskListTask) selectShareTargetFile() (string, string, error) {
	if ids, err := LoadStringList(t.storage, KeyTempFiles); err == nil {
		for _, id := range ids {
			if id != "" {
				return id, "temp", nil
			}
		}
	}

	if t.fileAPI == nil {
		return "", "", fmt.Errorf("文件 API 未初始化")
	}

	listResp, err := t.fileAPI.GetFileList("/")
	if err != nil {
		return "", "", err
	}
	if listResp == nil || len(listResp.Files) == 0 {
		return "", "", nil
	}

	for _, file := range listResp.Files {
		if file.FileID != "" {
			return file.FileID, file.Name, nil
		}
	}
	return "", "", nil
}

// fetchAllTaskItems 获取主任务列表和邮箱任务列表（参考原版 Qm）
func (t *TaskListTask) fetchAllTaskItems() ([]taskListItem, error) {
	marketNames := []string{"sign_in_3", "newsign_139mail"}
	items := make([]taskListItem, 0, 64)
	var queryErrors []error
	seen := make(map[string]int)
	addTask := func(marketName, group string, task api.Task) {
		if group == "" {
			group = task.GroupID
			if group == "" {
				group = task.Group
			}
		}
		if task.GroupID == "" {
			task.GroupID = group
		}
		task.MarketName = marketName
		item := taskListItem{MarketName: marketName, GroupKey: group, Task: task}
		key := fmt.Sprintf("%s/%d", marketName, task.ID)
		if index, exists := seen[key]; exists {
			// Use the temporary group's state consistently in subsequent reads.
			if group == "beiyong1" {
				items[index] = item
			}
			return
		}
		seen[key] = len(items)
		items = append(items, item)
	}

	for _, marketName := range marketNames {
		if currentTasks, err := t.api.GetTaskListV3(marketName); err == nil {
			for _, task := range currentTasks {
				addTask(marketName, "", task)
			}
			if !t.gp && marketName == "sign_in_3" {
				temporary, err := t.api.GetTaskListV2("beiyong1")
				if err != nil {
					queryErrors = append(queryErrors, fmt.Errorf("获取临时任务列表失败(beiyong1): %w", err))
				} else if temporary == nil {
					queryErrors = append(queryErrors, fmt.Errorf("获取临时任务列表返回空响应(beiyong1)"))
				} else if temporary.Code != 0 {
					queryErrors = append(queryErrors, fmt.Errorf("获取临时任务列表失败(beiyong1): code=%d, msg=%s", temporary.Code, temporary.MessageText()))
				} else {
					for _, task := range temporary.Result["beiyong1"] {
						addTask(marketName, "beiyong1", task)
					}
				}
			}
			continue
		} else {
			if t.gp {
				return nil, fmt.Errorf("GP 任务列表查询失败(%s): %w", marketName, err)
			}
			t.logger.Debug(fmt.Sprintf("V3 任务列表不可用，回退旧版(%s): %v", marketName, err))
		}
		if marketName == "sign_in_3" {
			for _, group := range taskListV2Groups {
				taskList, err := t.api.GetTaskListV2(group)
				if err != nil {
					queryErrors = append(queryErrors, fmt.Errorf("获取新版任务列表失败(%s): %w", group, err))
					continue
				}
				if taskList == nil {
					queryErrors = append(queryErrors, fmt.Errorf("获取新版任务列表返回空响应(%s)", group))
					continue
				}
				if taskList.Code != 0 {
					queryErrors = append(queryErrors, fmt.Errorf("获取新版任务列表失败(%s): code=%d, msg=%s", group, taskList.Code, taskList.MessageText()))
					continue
				}

				for _, task := range taskList.Result[group] {
					addTask(marketName, group, task)
				}
			}
			continue
		}

		taskList, err := t.api.GetTaskList(marketName)
		if err != nil {
			if marketName == "newsign_139mail" {
				t.logger.Debug("获取邮箱任务列表失败，已跳过", err)
				continue
			}
			return nil, fmt.Errorf("获取任务列表失败(%s): %w", marketName, err)
		}

		if taskList == nil {
			continue
		}
		if taskList.Code != 0 {
			if marketName == "newsign_139mail" {
				t.logger.Debug(fmt.Sprintf("邮箱任务列表返回失败，已跳过：%s", taskList.Message))
				continue
			}
			return nil, fmt.Errorf("获取任务列表失败(%s): %s", marketName, taskList.MessageText())
		}

		for group, tasks := range taskList.Result {
			for _, task := range tasks {
				if task.GroupID == "" {
					task.GroupID = group
				}
				if task.MarketName == "" {
					task.MarketName = marketName
				}

				items = append(items, taskListItem{
					MarketName: marketName,
					GroupKey:   group,
					Task:       task,
				})
			}
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Task.ID == items[j].Task.ID {
			return items[i].MarketName < items[j].MarketName
		}
		return items[i].Task.ID < items[j].Task.ID
	})

	// Partial results are usable, but callers must retain the coverage error.
	return items, errors.Join(queryErrors...)
}

// loadSkipTaskIDs 从环境变量读取跳过任务列表（格式：1,2,3）
func (t *TaskListTask) loadSkipTaskIDs() map[int]bool {
	result := make(map[int]bool)
	raw := strings.TrimSpace(os.Getenv("CAIYUN_TASKLIST_SKIP_IDS"))
	if raw == "" {
		return result
	}

	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.Atoi(part)
		if err != nil {
			continue
		}
		result[id] = true
	}
	return result
}

// getEnvInt 读取环境变量整数，读取失败时返回默认值
func (t *TaskListTask) getEnvInt(key string, defaultVal int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return defaultVal
	}
	val, err := strconv.Atoi(raw)
	if err != nil {
		return defaultVal
	}
	return val
}

// isTaskCompleted 判断任务是否已完成（含已领取）
func isTaskCompleted(task api.Task) bool {
	if task.ID == 587 || task.ID == 588 {
		// Neither an upload counter nor a legacy status/ack proves these
		// multi-step activity tasks are complete.
		return strings.EqualFold(strings.TrimSpace(task.State), "FINISH")
	}
	if strings.TrimSpace(task.State) != "" {
		return strings.EqualFold(task.State, "FINISH")
	}
	if task.Status == 1 || task.Status == 2 {
		return true
	}
	return false
}

// isTaskDisabledByServer 判断任务是否被服务端禁用
func isTaskDisabledByServer(task api.Task) bool {
	// enable 是可选字段；缺省不能按禁用处理。
	return task.Enable != nil && *task.Enable != 1
}

// parseCaiyunCode 兼容解析 code 字段
func parseCaiyunCode(code interface{}) int {
	switch v := code.(type) {
	case int:
		return v
	case float64:
		return int(v)
	case string:
		if v == "0" {
			return 0
		}
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return -1
}

func toBool(v interface{}) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		x = strings.TrimSpace(strings.ToLower(x))
		return x == "true" || x == "1" || x == "yes"
	case float64:
		return x != 0
	case int:
		return x != 0
	case json.Number:
		n, err := x.Int64()
		return err == nil && n != 0
	}
	return false
}

func toInt(v interface{}) int {
	switch x := v.(type) {
	case int:
		return x
	case int32:
		return int(x)
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return 0
}

func toString(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	default:
		return ""
	}
}

// getGroupName 获取任务组名称
func getGroupName(group string) string {
	names := map[string]string{
		"day":        "每日任务",
		"month":      "每月任务",
		"new":        "新用户任务",
		"time":       "热门任务",
		"hidden":     "隐藏任务",
		"hiddenabc":  "隐藏任务",
		"beiyong1":   "临时任务",
		"cloudEmail": "邮箱任务",
	}

	if name, ok := names[group]; ok {
		return name
	}
	return "未知任务"
}

// getTaskName 获取任务名称
func getTaskName(taskID int) string {
	names := map[int]string{
		472:  "去体验139邮箱",
		447:  "去中国移动APP领好礼",
		409:  "从固定入口访问云朵中心",
		434:  "分享文件",
		522:  "当月上传文件满100个",
		585:  "AI相机",
		1004: "给好友发邮件",
		1014: "体验“PDF转换”功能",
		1015: "体验“文件收集”功能",
		1020: "完成一次邮件转存",
		1028: "体验AI工作台",
		1057: "体验AI工作台",
		1029: "查看“我的账单”",
	}

	if name, ok := names[taskID]; ok {
		return name
	}
	return ""
}

func (t *TaskListTask) getTaskClickKeys(task api.Task) []string {
	// 105「绑定公众号」没有协议侧动作；但用户手动绑定后，下一轮发送
	// wechatbinding 步就能被服务端收掉（参考实现每轮都会发这个 key）。
	if task.ID == 105 {
		return []string{"wechatbinding"}
	}
	if hasTaskStep(task, "wechatbinding") {
		return []string{"task", "wechatbinding"}
	}
	if task.ID == 549 {
		seenAvailability := false
		canReceive := false
		for _, button := range task.Button {
			if value, exists := button["canReceive"]; exists {
				seenAvailability = true
				canReceive = canReceive || toBool(value)
			}
		}
		if seenAvailability && !canReceive {
			return nil
		}
	}
	if task.ID == 409 {
		if task.CurrStep > 0 {
			return []string{"task2"}
		}
		return []string{"task", "task2"}
	}
	if taskListRandomCloudTaskIDs[task.ID] {
		if task.CurrStep == 0 {
			return []string{"randomCloudTask"}
		}
		return []string{"task"}
	}
	clickable := false
	for _, stepType := range task.StepTypeSet {
		switch strings.ToLower(stepType) {
		case "click":
			clickable = true
		case "sendcloud", "finish":
			// These are reward/finalization steps, not external actions. Rejecting
			// them skipped ordinary two-step tasks added by the server.
		default:
			// 多步骤任务必须先完成真实行为；通用点击不能代替上传、邮箱或 AI 回调。
			return nil
		}
	}
	if clickable {
		return []string{"task"}
	}
	return nil
}

func (t *TaskListTask) queryTaskV2ByGroup(group string, taskID int) (*api.Task, error) {
	taskList, err := t.api.GetTaskListV2(group)
	if err != nil {
		return nil, err
	}
	if taskList == nil || taskList.Code != 0 {
		return nil, fmt.Errorf("获取任务列表失败: %s", group)
	}
	for _, task := range taskList.Result[group] {
		if task.ID == taskID {
			taskCopy := task
			return &taskCopy, nil
		}
	}
	return nil, nil
}

func (t *TaskListTask) cleanupTemporaryFiles() {
	if t.fileAPI == nil {
		return
	}

	fileIDs, err := LoadStringList(t.storage, KeyTempFiles)
	if err != nil {
		t.logger.Error("读取临时文件清理清单失败", err)
		return
	}
	if len(fileIDs) == 0 {
		return
	}

	uniq := make(map[string]bool, len(fileIDs))
	finalIDs := make([]string, 0, len(fileIDs))
	for _, fileID := range fileIDs {
		if strings.TrimSpace(fileID) == "" || uniq[fileID] {
			continue
		}
		uniq[fileID] = true
		finalIDs = append(finalIDs, fileID)
	}
	if len(finalIDs) == 0 {
		return
	}

	delResp, err := t.fileAPI.DeleteFiles(finalIDs)
	if err != nil {
		t.logger.Debug("清理临时上传文件失败", err)
		return
	}
	if delResp != nil && delResp.Success {
		if err := SaveStringList(t.storage, KeyTempFiles, nil); err != nil {
			t.logger.Error("临时文件已删除但清理清单保存失败", err)
			return
		}
		t.logger.Debug(fmt.Sprintf("已清理临时上传/分享文件 %d 个", len(finalIDs)))
	}
}

func (t *TaskListTask) cleanupTemporaryShareLinks() bool {
	linkIDs, err := LoadStringList(t.storage, KeyTempLinks)
	if err != nil {
		t.logger.Debug("读取临时分享链接失败", err)
		return false
	}
	if len(linkIDs) == 0 {
		return true
	}
	if t.phone == "" {
		return false
	}
	resp, err := t.api.DelOutLink(t.phone, linkIDs)
	if err != nil || resp == nil || !resp.IsSuccess() {
		t.logger.Debug("清理临时分享链接失败，保留给收尾任务重试", err)
		return false
	}
	if err := SaveStringList(t.storage, KeyTempLinks, nil); err != nil {
		t.logger.Debug("临时分享链接已删除但清单保存失败，保留给收尾任务重试", err)
		return false
	}
	return true
}
