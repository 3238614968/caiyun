package services

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
	"caiyun/internal/core/tasks"
	"caiyun/internal/models"
)

func TestTaskListRunnerReportsPartialQueryFailureWithoutLosingKnownResults(t *testing.T) {
	client := corehttp.NewClient(corehttp.WithTransport(seasonalRunnerTransport(func(req *http.Request) (*http.Response, error) {
		body := `{"code":0}`
		switch req.URL.Path {
		case "/ycloud/signin/task/taskListV3":
			body = `{"code":0,"result":[{"id":9001,"state":"FINISH"}]}`
		case "/ycloud/signin/task/taskListV2":
			body = `{"code":500,"msg":"临时活动不可用"}`
		case "/ycloud/signin/page/infoV3":
			body = `{"code":0,"result":{"total":100,"toReceive":0,"receiveList":[]}}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})))
	client.SetDeviceID("Bfixture-device")
	client.SetJWTToken("fixture-jwt")
	runner := &TaskRunner{httpClient: client, logger: logger.NewLogger(logger.LevelFatal), storage: tasks.NewMemoryStore(), account: &models.Account{Phone: "13800000001"}}
	result := runner.runTaskListTask()
	if result.Status != "failed" || result.CloudGained != 0 || !strings.Contains(result.Message, "不能确认完成") || !strings.Contains(result.Message, "beiyong1") || !strings.Contains(result.Message, "已完成2项") {
		t.Fatalf("result=%+v", result)
	}
}

func TestTaskListRunnerPersistsUnfinishedTasksAsPending(t *testing.T) {
	for _, state := range []string{"WAIT", "FINISH"} {
		t.Run(state, func(t *testing.T) {
			client := corehttp.NewClient(corehttp.WithTransport(seasonalRunnerTransport(func(req *http.Request) (*http.Response, error) {
				body := `{"code":0}`
				switch req.URL.Path {
				case "/ycloud/signin/task/taskListV2":
					var payload struct{ Group, Marketname string }
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || payload.Group != "beiyong1" || payload.Marketname != "sign_in_3" {
						t.Fatalf("unexpected temporary group query: %+v err=%v", payload, err)
					}
					body = `{"code":0,"result":{"beiyong1":[]}}`
				case "/ycloud/signin/task/taskListV3":
					body = `{"code":0,"result":[{"id":9999,"name":"等待外部回调","state":"` + state + `","currstep":1,"stepTypeSet":["interfacecallback"]}]}`
				case "/ycloud/signin/page/infoV3":
					body = `{"code":0,"result":{"total":100,"toReceive":0,"receiveList":[]}}`
				case "/portal/mobilecloud/index.html", "/ycloud/visitlog/journaling", "/ycloud/signin/page/doTaskPost":
				default:
					if strings.Contains(req.URL.Path, "/deviceprofile/") {
						body = `{"code":1}`
					} else {
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})))
			client.SetDeviceID("Bfixture-device")
			client.SetJWTToken("fixture-jwt")
			runner := &TaskRunner{httpClient: client, logger: logger.NewLogger(logger.LevelError), storage: tasks.NewMemoryStore(), account: &models.Account{Phone: "13800000001"}}
			result := runner.runTaskListTask()
			want := "success"
			if state == "WAIT" {
				want = "pending"
			}
			if result.Status != want {
				t.Fatalf("result=%+v", result)
			}
			if state == "WAIT" && (!strings.Contains(result.Message, "等待外部回调") || !strings.Contains(result.Message, "步骤1")) {
				t.Fatal(result.Message)
			}
		})
	}
}
