package tasks

import (
	"context"
	"fmt"
	"strings"
	"time"

	"caiyun/internal/core/api"
)

// The task service supplies runtime IDs. Recognized actions never call manual
// completion to impersonate a video, scan, backup or invitation event.
func (t *Annual26Task) eventAction(task api.Activity26Task) (string, func(context.Context) (*api.Activity26ActionResult, error)) {
	name := strings.ToLower(task.Name)
	kind := strings.ToLower(task.FrontConfigs.TaskType)
	switch {
	case strings.Contains(name, "ai视频创作") || strings.Contains(kind, "videocreation"):
		return "视频创作", t.api.Activity26CreateVideoContext
	case strings.Contains(name, "mclaw") || strings.Contains(name, "openclaw") || strings.Contains(kind, "openclaw"):
		return "MClaw", t.api.Activity26MClawContext
	case strings.Contains(name, "工位"):
		return "工位识别", t.api.Activity26WorkstationContext
	case strings.Contains(name, "文档扫描") || kind == "scan":
		return "文档扫描", t.api.Activity26ScanContext
	case strings.Contains(name, "相册备份"):
		return "真实备份", t.api.Activity26BackupContext
	default:
		return "", nil
	}
}

func (t *Annual26Task) readAccountActivityInfo(ctx context.Context) ([]string, bool) {
	var messages []string
	pending := false
	if card, err := t.api.Activity26AssistantCardContext(ctx); err != nil {
		pending = true
		messages = append(messages, "AI豆助手卡未能核对")
	} else {
		messages = append(messages, card.Summary())
	}
	if info, err := t.api.Activity26ClearCloudContext(ctx); err != nil {
		pending = true
		messages = append(messages, "年度清零提示未能核对")
	} else if info.ClearTime > 0 {
		zone := time.FixedZone("CST", 8*60*60)
		when := time.UnixMilli(info.ClearTime).In(zone).Format("2006-01-02 15:04")
		messages = append(messages, fmt.Sprintf("年度清零时间%s，涉及云朵%d", when, info.CloudNum))
	} else {
		messages = append(messages, "年度清零时间尚未下发")
	}
	return messages, pending
}
