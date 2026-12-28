package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

type annual26FixtureTransport func(*http.Request) (*http.Response, error)

func (f annual26FixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func annual26FixtureClient(t *testing.T, handle func(*http.Request) (string, error)) *corehttp.Client {
	t.Helper()
	client := corehttp.NewClient(corehttp.WithTransport(annual26FixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "m.mcloud.139.com" {
			t.Fatalf("unexpected activity host %q", r.URL.Host)
		}
		body := ""
		switch r.URL.Path {
		case "/ycloud/mcmm/aidou/query":
			body = `{"code":0,"result":{"aiDouNum":0}}`
		case "/ycloud/mcmm/aidou/signStatus":
			body = `{"code":0,"result":{"monthSignedDays":0,"days":[]}}`
		case "/activity-task-server/api/user/mine/task/list":
			body = `{"code":0,"data":{"taskList":[]}}`
		case "/ycloud/signin/page/getUserClearCloudVo":
			body = `{"code":0,"result":{"cloudNum":0,"clearTime":0,"currTime":0}}`
		case "/activity-prizepool-server/api/user/prize/pool/record/page":
			body = `{"code":0,"data":{"list":[]}}`
		default:
			var err error
			body, err = handle(r)
			if err != nil {
				return nil, err
			}
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})))
	client.SetJWTToken("fixture-jwt")
	client.SetAuth("fixture-basic")
	return client
}

func annual26FixtureTask(id int64, name, kind string, manual, register, finished bool) map[string]any {
	return map[string]any{"taskId": id, "taskName": name, "manualComplete": manual, "callRegister": register, "callComplete": manual, "finish": finished, "frontConfigs": map[string]string{"taskType": kind}}
}
func annual26FixtureList(tasks ...map[string]any) string {
	if tasks == nil {
		tasks = []map[string]any{}
	}
	raw, _ := json.Marshal(map[string]any{"code": 0, "data": tasks})
	return string(raw)
}
func annual26FixtureDone() string {
	return annual26FixtureList(annual26FixtureTask(800000, "已完成的活动任务", "", false, false, true))
}

func TestAnnual26DefaultOnlyCompletesKnownManualViewsUsingRuntimeIDs(t *testing.T) {
	finished := map[json.Number]bool{}
	var actions []string
	client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/list":
			if r.URL.Query().Get("activityId") != api.Annual26MarketName {
				return annual26FixtureDone(), nil
			}
			return annual26FixtureList(
				annual26FixtureTask(9007199254740993, "浏览年度报告", "page", true, false, finished["9007199254740993"]),
				annual26FixtureTask(9007199254740994, "查看回忆故事相册", "page", true, true, finished["9007199254740994"]),
				annual26FixtureTask(31, "留下体验反馈", "question", true, false, false),
				annual26FixtureTask(32, "未来事件任务A", "future_a", false, true, false),
				annual26FixtureTask(33, "未来事件任务B", "future_b", false, true, false),
				annual26FixtureTask(34, "分享好友", "share", true, true, false),
				annual26FixtureTask(35, "年度报告付费服务", "unknown", true, true, false),
			), nil
		case "/activity-prizepool-server/api/user/prize/pool/draw/point":
			return `{"code":0,"data":0}`, nil
		case "/activity-task-server/api/user/task/register", "/activity-task-server/api/user/task/complete":
			var body struct {
				ID json.Number `json:"taskId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			actions = append(actions, r.URL.Path+":"+body.ID.String())
			if strings.HasSuffix(r.URL.Path, "/complete") {
				finished[body.ID] = true
			}
			return `{"code":0}`, nil
		default:
			t.Fatalf("default task performed an unapproved action %q", r.URL.Path)
			return "", nil
		}
	})
	task := NewAnnual26Task(client)
	task.SetAccountPhone("annual-fixture-default")
	if err := task.Run(); err != nil {
		t.Fatal(err)
	}
	want := []string{"/activity-task-server/api/user/task/complete:9007199254740993", "/activity-task-server/api/user/task/register:9007199254740994", "/activity-task-server/api/user/task/complete:9007199254740994"}
	if !reflect.DeepEqual(actions, want) || !task.Pending() {
		t.Fatalf("manual action order or pending state incorrect: %v", actions)
	}
	if strings.Contains(task.Message(), "9007199254740993") {
		t.Fatal("message exposed runtime task identifiers")
	}
}

func TestAnnual26QuestionnaireRequiresAccountAnswersAndPrecedesRegistration(t *testing.T) {
	t.Setenv("CAIYUN_ANNUAL26_FEEDBACK_JSON_annual-fixture-question", `{"reasonChoice":"fixture-reason","suggestChoice":"fixture-suggestion"}`)
	var actions []string
	finished := false
	client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/list":
			if r.URL.Query().Get("activityId") != api.Annual26MarketName {
				return annual26FixtureDone(), nil
			}
			return annual26FixtureList(annual26FixtureTask(71, "留下体验反馈", " Question ", true, true, finished)), nil
		case "/activity-prizepool-server/api/user/prize/pool/draw/point":
			return `{"code":0,"data":0}`, nil
		case "/ycloud/bill/questionnaire/report", "/activity-task-server/api/user/task/register", "/activity-task-server/api/user/task/complete":
			actions = append(actions, r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/complete") {
				finished = true
			}
			return `{"code":0}`, nil
		default:
			t.Fatalf("unexpected action %q", r.URL.Path)
			return "", nil
		}
	})
	task := NewAnnual26Task(client)
	task.SetAccountPhone("annual-fixture-question")
	if err := task.Run(); err != nil || task.Pending() {
		t.Fatalf("questionnaire did not confirm completion: %v", err)
	}
	want := []string{"/ycloud/bill/questionnaire/report", "/activity-task-server/api/user/task/register", "/activity-task-server/api/user/task/complete"}
	if !reflect.DeepEqual(actions, want) {
		t.Fatalf("questionnaire action order = %v", actions)
	}
}

func TestAnnual26PostSuccessNeedsFreshUnchangedNonemptyTaskList(t *testing.T) {
	for _, scenario := range []string{"unchanged", "empty", "disappeared", "read-failed"} {
		t.Run(scenario, func(t *testing.T) {
			listCalls, writes, draws := 0, 0, 0
			client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					if r.URL.Query().Get("activityId") != api.Annual26MarketName {
						return annual26FixtureDone(), nil
					}
					listCalls++
					if listCalls > 1 {
						switch scenario {
						case "empty":
							return annual26FixtureList(), nil
						case "disappeared":
							return annual26FixtureDone(), nil
						case "read-failed":
							return `{"code":0,"data":null}`, nil
						}
					}
					return annual26FixtureList(annual26FixtureTask(91, "浏览年度报告", "page", true, false, false)), nil
				case "/activity-task-server/api/user/task/complete":
					writes++
					return `{"code":0}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw/point":
					if scenario == "unchanged" || r.URL.Query().Get("activityId") != api.Annual26MarketName {
						return `{"code":0,"data":0}`, nil
					}
					return `{"code":0,"data":2}`, nil
				case "/activity-prizepool-server/api/user/prize/pool/draw":
					draws++
					return `{"code":0,"data":{"prizeName":"不中奖"}}`, nil
				default:
					t.Fatalf("unexpected action %q", r.URL.Path)
					return "", nil
				}
			})
			task := NewAnnual26Task(client)
			task.SetAccountPhone("annual-fixture-confirm")
			if err := task.Run(); err != nil || !task.Pending() || writes != 1 || draws != 0 {
				t.Fatalf("unconfirmed completion was accepted: err=%v writes=%d draws=%d", err, writes, draws)
			}
		})
	}
}

func TestAnnual26UncertainWriteStopsLaterMutationsAcrossBothMarkets(t *testing.T) {
	writes := 0
	client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/list":
			id := int64(121)
			if r.URL.Query().Get("activityId") == api.PlayAISpecialMarketName {
				id = 122
			}
			return annual26FixtureList(annual26FixtureTask(id, "查看回忆故事相册", "page", true, true, false)), nil
		case "/activity-task-server/api/user/task/register":
			writes++
			return "", errors.New("fixture connection lost after submission")
		case "/activity-prizepool-server/api/user/prize/pool/draw/point":
			return `{"code":0,"data":5}`, nil
		default:
			t.Fatalf("uncertain mutation was followed by another action: %q", r.URL.Path)
			return "", nil
		}
	})
	task := NewAnnual26Task(client)
	task.SetAccountPhone("annual-fixture-uncertain")
	if err := task.Run(); err != nil || !task.Pending() || writes != 1 {
		t.Fatalf("uncertain mutation not contained: %v, writes=%d", err, writes)
	}
}

func TestAnnual26DrawsDefaultToAllAccountsWithSharedMarketBound(t *testing.T) {
	for _, phone := range []string{"annual-fixture-first", "annual-fixture-second", ""} {
		t.Run(phone, func(t *testing.T) {
			counts := map[string]int{api.Annual26MarketName: 2, api.PlayAISpecialMarketName: 2}
			draws := 0
			client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					return annual26FixtureDone(), nil
				case "/activity-prizepool-server/api/user/prize/pool/draw/point":
					raw, _ := json.Marshal(map[string]any{"code": 0, "data": counts[r.URL.Query().Get("activityId")]})
					return string(raw), nil
				case "/activity-prizepool-server/api/user/prize/pool/draw":
					var body struct {
						Activity string `json:"activityId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					draws++
					counts[body.Activity]--
					return `{"code":0,"data":{"prizeName":"不中奖"}}`, nil
				default:
					t.Fatalf("unexpected action %q", r.URL.Path)
					return "", nil
				}
			})
			task := NewAnnual26Task(client)
			task.SetAccountPhone(phone)
			if err := task.Run(); err != nil || draws != 3 || !task.Pending() || counts[api.Annual26MarketName] != 0 || counts[api.PlayAISpecialMarketName] != 1 {
				t.Fatalf("default/shared draw bound failed: %v draws=%d", err, draws)
			}
		})
	}
}

func TestAnnual26DrawDoesNotContinueWithoutADecreasedCount(t *testing.T) {
	draws := 0
	client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/list":
			return annual26FixtureDone(), nil
		case "/activity-prizepool-server/api/user/prize/pool/draw/point":
			return `{"code":0,"data":3}`, nil
		case "/activity-prizepool-server/api/user/prize/pool/draw":
			draws++
			return `{"code":0,"data":{"prizeName":"不中奖"}}`, nil
		default:
			t.Fatalf("unexpected action %q", r.URL.Path)
			return "", nil
		}
	})
	task := NewAnnual26Task(client)
	task.SetAccountPhone("annual-fixture-count")
	if err := task.Run(); err != nil || !task.Pending() || draws != 1 {
		t.Fatalf("unchanged count allowed further drawing: %v draws=%d", err, draws)
	}
}

func TestAnnual26AccountFeedbackDoesNotFallBackOrLeakInvalidInput(t *testing.T) {
	t.Setenv("CAIYUN_ANNUAL26_FEEDBACK_JSON", `{"reasonChoice":"global-must-not-use","suggestChoice":"global-must-not-use"}`)
	t.Setenv("CAIYUN_ANNUAL26_FEEDBACK_JSON_annual-fixture-owner", `{"reasonChoice":"owner-must-not-use","suggestChoice":"owner-must-not-use"}`)
	task := NewAnnual26Task(nil)
	task.SetAccountPhone("annual-fixture-neighbor")
	if feedback, err := task.feedback(); err != nil || feedback != nil {
		t.Fatal("another account/global answers leaked into the task")
	}
	for _, tc := range []struct{ key, value string }{
		{"FEEDBACK_JSON", `{"reasonChoice":"fixture-private-answer"}`},
		{"FEEDBACK_JSON", `{"reasonChoice":"fixture-private-answer","suggestChoice":"A","unexpected":"value"}`},
		{"FEEDBACK_JSON", `{"reasonChoice":1,"suggestChoice":"A"}`},
	} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			t.Setenv("CAIYUN_ANNUAL26_"+tc.key+"_annual-fixture-invalid", tc.value)
			task := NewAnnual26Task(nil)
			task.SetAccountPhone("annual-fixture-invalid")
			if feedback, err := task.feedback(); err == nil || feedback != nil || strings.Contains(err.Error(), "fixture-private-answer") {
				t.Fatal("bad account answers were accepted or leaked")
			}
		})
	}
}

func TestAnnual26EndedEmptyAndCanceledStatesStayHonest(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		pending    bool
	}{
		{"ended", `{"code":602}`, false}, {"empty", `{"code":0,"data":[]}`, true}, {"invalid", `{"code":0,"data":null}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := annual26FixtureClient(t, func(r *http.Request) (string, error) {
				if strings.HasSuffix(r.URL.Path, "/draw/point") {
					return `{"code":0,"data":0}`, nil
				}
				return tc.body, nil
			})
			task := NewAnnual26Task(client)
			if err := task.Run(); err != nil || task.Pending() != tc.pending {
				t.Fatalf("state %s: err=%v pending=%v", tc.name, err, task.Pending())
			}
		})
	}
	calls := 0
	client := annual26FixtureClient(t, func(*http.Request) (string, error) { calls++; return "", nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := NewAnnual26Task(client).RunContext(ctx); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("canceled task reached the network")
	}
}
