package tasks

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

func TestAnnual26ManualHonorsCompletionFlagWithoutBlockingEarnedDraws(t *testing.T) {
	for _, tc := range []struct {
		name               string
		register, complete bool
	}{
		{"register-only", true, false},
		{"complete-only", false, true},
		{"both", true, true},
		{"neither", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finished, draws := false, 0
			var writes []string
			client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					if r.URL.Query().Get("activityId") != api.Annual26MarketName {
						return annual26FixtureDone(), nil
					}
					row := annual26FixtureTask(701, "浏览年度报告", "page", true, tc.register, finished)
					row["callComplete"] = tc.complete
					return annual26FixtureList(row), nil
				case "/activity-task-server/api/user/task/register":
					if !tc.register {
						t.Fatal("manual task registered without permission")
					}
					writes = append(writes, "register")
					finished = !tc.complete
					return `{"code":0}`, nil
				case "/activity-task-server/api/user/task/complete":
					if !tc.complete {
						t.Fatal("register-only task received an extra completion mutation")
					}
					writes = append(writes, "complete")
					finished = true
					return `{"code":0}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw/point":
					if r.URL.Query().Get("activityId") != api.Annual26MarketName || draws > 0 {
						return `{"code":0,"data":0}`, nil
					}
					return `{"code":0,"data":1}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw":
					draws++
					writes = append(writes, "draw")
					return `{"code":0,"data":{"statusText":"本次未中奖"}}`, nil
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
					return "", nil
				}
			})
			task := NewAnnual26Task(client)
			if err := task.Run(); err != nil {
				t.Fatal(err)
			}
			var want []string
			if tc.register {
				want = append(want, "register")
			}
			if tc.complete {
				want = append(want, "complete")
			}
			want = append(want, "draw")
			if !reflect.DeepEqual(writes, want) || draws != 1 || task.Pending() != (!tc.register && !tc.complete) {
				t.Fatalf("manual flags or draws incorrect: writes=%v pending=%v", writes, task.Pending())
			}
		})
	}
}

func TestAnnual26InvalidQuestionnaireDoesNotStopOtherTasksOrDraws(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"empty-choices", `{"reasonChoice":"","suggestChoice":""}`},
		{"missing-choice", `{"reasonChoice":"private-answer-must-not-leak"}`},
		{"wrong-type", `{"reasonChoice":1,"suggestChoice":"A"}`},
		{"extra-field", `{"reasonChoice":"A","suggestChoice":"B","unexpected":"private-answer-must-not-leak"}`},
		{"oversize", strings.Repeat("x", 4097)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CAIYUN_ANNUAL26_FEEDBACK_JSON_fixture-invalid-feedback", tc.input)
			viewDone, draws, lists := false, 0, 0
			client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					lists++
					if r.URL.Query().Get("activityId") != api.Annual26MarketName {
						return annual26FixtureDone(), nil
					}
					return annual26FixtureList(
						annual26FixtureTask(801, "留下体验反馈", "question", true, true, false),
						annual26FixtureTask(802, "浏览年度报告", "page", true, false, viewDone),
					), nil
				case "/activity-task-server/api/user/task/complete":
					var payload struct {
						ID json.Number `json:"taskId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.ID.String() != "802" {
						t.Fatal("invalid questionnaire was submitted or completed")
					}
					viewDone = true
					return `{"code":0}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw/point":
					if r.URL.Query().Get("activityId") != api.Annual26MarketName || draws > 0 {
						return `{"code":0,"data":0}`, nil
					}
					return `{"code":0,"data":1}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw":
					draws++
					return `{"code":0,"data":{"prizeName":"本次未中奖"}}`, nil
				default:
					t.Fatalf("invalid questionnaire triggered %s", r.URL.Path)
					return "", nil
				}
			})
			task := NewAnnual26Task(client)
			task.SetAccountPhone("fixture-invalid-feedback")
			if err := task.Run(); err != nil || !task.Pending() || !viewDone || draws != 1 || lists != 4 {
				t.Fatalf("questionnaire blocked unrelated work: err=%v done=%v draws=%d lists=%d", err, viewDone, draws, lists)
			}
			if !strings.Contains(task.Message(), "仅跳过问卷") || strings.Contains(task.Message(), "private-answer-must-not-leak") {
				t.Fatal("questionnaire validation was not isolated or exposed input")
			}
		})
	}
}

func TestAnnual26SharedEventRegistersBothMarketsBeforeSingleAction(t *testing.T) {
	for _, unknownRegistration := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "unknown-second-registration"}[unknownRegistration], func(t *testing.T) {
			registered := map[string]bool{}
			created := 0
			finished := false
			client := corehttp.NewClient(corehttp.WithTransport(annual26FixtureTransport(func(r *http.Request) (*http.Response, error) {
				body := ""
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					id := int64(901)
					if r.URL.Query().Get("activityId") == api.PlayAISpecialMarketName {
						id = 902
					}
					body = annual26FixtureList(annual26FixtureTask(id, "体验AI视频创作", "video", false, true, finished))
				case "/activity-task-server/api/user/task/register":
					var payload struct {
						ID json.Number `json:"taskId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					if created != 0 || registered[payload.ID.String()] {
						t.Fatal("registration happened after the event or was replayed")
					}
					registered[payload.ID.String()] = true
					if unknownRegistration && payload.ID.String() == "902" {
						return nil, errors.New("fixture-uncertain-registration")
					}
					body = `{"code":0}`
				case "/api/videosec/videocreation/config/get", "/api/videosec/videocreation/task/estimate", "/api/videosec/videocreation/task/create":
					if unknownRegistration || !registered["901"] || !registered["902"] {
						t.Fatal("real action ran before both registrations were confirmed")
					}
					switch r.URL.Path {
					case "/api/videosec/videocreation/config/get":
						body = `{"code":0,"data":{"models":[{"modelCode":"wan3.0-video"}]}}`
					case "/api/videosec/videocreation/task/estimate":
						body = `{"code":0,"data":{"estimatedTokens":7}}`
					case "/api/videosec/videocreation/task/create":
						created++
						finished = true
						body = `{"code":0,"data":{"sufficient":true,"taskId":"fixture-created-once"}}`
					}
				case "/activity-prizepool-server/api/user/prize/pool/draw/point":
					body = `{"code":0,"data":0}`
				case "/ycloud/mcmm/aidou/query":
					body = `{"code":0,"result":{"aiDouNum":0}}`
				case "/ycloud/mcmm/aidou/signStatus":
					body = `{"code":0,"result":{"monthSignedDays":0,"days":[]}}`
				case "/activity-task-server/api/user/mine/task/list":
					body = `{"code":0,"data":{"taskList":[]}}`
				case "/ycloud/signin/page/getUserClearCloudVo":
					body = `{"code":0,"result":{"cloudNum":0,"clearTime":0,"currTime":0}}`
				default:
					t.Fatalf("unexpected event request %s", r.URL.Path)
				}
				return hiddenRewardReply(r, body), nil
			})))
			claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-shared-event"}}`))
			client.SetJWTToken("header." + claims + ".signature")
			client.SetAuth("fixture-shared-event")
			client.SetClientInfo("6||1|13.4.3|fixture|shared-event|device-shared-event||android 15|1080X1920")
			task := NewAnnual26Task(client)
			if err := task.Run(); err != nil || len(registered) != 2 || task.Pending() != unknownRegistration {
				t.Fatalf("shared event failed: err=%v registrations=%d pending=%v", err, len(registered), task.Pending())
			}
			wantCreated := 1
			if unknownRegistration {
				wantCreated = 0
			}
			if created != wantCreated {
				t.Fatalf("shared real actions=%d want=%d", created, wantCreated)
			}
		})
	}
}
