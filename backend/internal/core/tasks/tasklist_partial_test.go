package tasks

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestTaskListFailedGroupPreservesOtherGroupsAndCoverageError(t *testing.T) {
	groups := map[string]int{}
	job := taskStepTestJob(t, func(req *http.Request) string {
		switch {
		case strings.HasSuffix(req.URL.Path, "taskListV3"):
			var body struct {
				Market string `json:"marketname"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			if body.Market == "sign_in_3" {
				return `{"code":500,"msg":"V3 unavailable"}`
			}
			return `{"code":0,"result":[]}`
		case strings.HasSuffix(req.URL.Path, "taskListV2"):
			var body struct {
				Group string `json:"group"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			groups[body.Group]++
			if body.Group == "cloudEmail" {
				return `{"code":500,"msg":"邮箱任务暂不可用"}`
			}
			id := map[string]int{"beiyong1": 9001, "time": 9002, "day": 9003, "month": 9004}[body.Group]
			return fmt.Sprintf(`{"code":0,"result":{%q:[{"id":%d,"state":"FINISH"}]}}`, body.Group, id)
		}
		return `{"code":0}`
	})
	items, err := job.fetchAllTaskItems()
	if len(items) != 4 || len(groups) != 5 || err == nil || !strings.Contains(err.Error(), "cloudEmail") || !strings.Contains(err.Error(), "邮箱任务暂不可用") {
		t.Fatalf("items=%+v groups=%v err=%v", items, groups, err)
	}
	if err := job.checkIncompleteTasks(); err == nil || !job.Pending() || !strings.Contains(job.Message(), "已完成4项") || !strings.Contains(job.Message(), "不能确认完成") || !strings.Contains(job.Message(), "cloudEmail") {
		t.Fatalf("pending=%v message=%s err=%v", job.Pending(), job.Message(), err)
	}
}

func TestTaskListFailedGroupDoesNotBlockConfirmedActions(t *testing.T) {
	clicks := 0
	job := taskStepTestJob(t, func(req *http.Request) string {
		switch {
		case strings.HasSuffix(req.URL.Path, "taskListV3"):
			return `{"code":500,"msg":"V3 unavailable"}`
		case strings.HasSuffix(req.URL.Path, "taskListV2"):
			var body struct {
				Group string `json:"group"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			if body.Group == "cloudEmail" {
				return `{"code":500,"msg":"邮箱任务暂不可用"}`
			}
			if body.Group == "day" {
				state := "WAIT"
				if clicks > 0 {
					state = "FINISH"
				}
				return fmt.Sprintf(`{"code":0,"result":{"day":[{"id":9009,"name":"日常任务","state":%q,"stepTypeSet":["click"]}]}}`, state)
			}
			return fmt.Sprintf(`{"code":0,"result":{%q:[]}}`, body.Group)
		case strings.HasSuffix(req.URL.Path, "taskList"):
			return `{"code":0,"result":{}}`
		case strings.HasSuffix(req.URL.Path, "click"):
			clicks++
			if req.URL.Query().Get("id") != "9009" {
				t.Fatalf("unexpected action: %s", req.URL)
			}
		}
		return `{"code":0}`
	})
	if err := job.runAutomaticTasks(); err == nil || clicks != 1 || !strings.Contains(err.Error(), "cloudEmail") {
		t.Fatalf("clicks=%d err=%v", clicks, err)
	}
}

func TestTaskListFailedTemporaryGroupDoesNotDiscardV3Rewards(t *testing.T) {
	claims := 0
	job := taskStepTestJob(t, func(req *http.Request) string {
		switch {
		case strings.HasSuffix(req.URL.Path, "taskListV3"):
			var body struct {
				Market string `json:"marketname"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			if body.Market == "sign_in_3" {
				return `{"code":0,"result":[{"id":1003,"state":"FINISH","button":{"reward":{"canReceive":1}}}]}`
			}
			return `{"code":0,"result":[]}`
		case strings.HasSuffix(req.URL.Path, "taskListV2"):
			return `{"code":615,"msg":"临时活动不可用"}`
		case strings.HasSuffix(req.URL.Path, "receiveTask"):
			claims++
			if req.URL.Query().Get("taskId") != "1003" {
				t.Fatalf("unexpected claim: %s", req.URL)
			}
		case strings.HasSuffix(req.URL.Path, "infoV3"):
			return `{"code":0,"result":{"total":100,"toReceive":0,"receiveList":[]}}`
		}
		return `{"code":0}`
	})
	err := job.receiveCompletedTaskRewards()
	if err == nil || claims != 1 || !strings.Contains(err.Error(), "临时") || !strings.Contains(err.Error(), "临时活动不可用") {
		t.Fatalf("claims=%d err=%v", claims, err)
	}
}
