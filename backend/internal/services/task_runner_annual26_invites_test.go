package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

func TestActivity26InvitationUsesSeparateOwnerAndHelperAndRefetchesFinish(t *testing.T) {
	for _, scenario := range []string{"finished", "progress", "unchanged", "already-accepted", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			lists, registrations, accepts, records := 0, 0, 0, 0
			reply := func(r *http.Request, body string) *http.Response {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
			}
			owner := corehttp.NewClient(corehttp.WithTransport(annual26RunnerTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("jwtToken") != "fixture-owner-jwt" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Fatal("owner invitation used another identity")
				}
				switch r.URL.Path {
				case "/activity-task-server/api/user/task/list":
					lists++
					finished := lists > 1 && scenario == "finished"
					count := 1
					if lists > 1 && (scenario == "finished" || scenario == "progress") {
						count = 2
					}
					body, _ := json.Marshal(map[string]any{"code": 0, "data": []any{map[string]any{"taskId": json.Number("9007199254740993"), "taskType": 4, "finish": finished, "completedCount": count, "frontConfigs": map[string]string{"taskType": "share"}}}})
					return reply(r, string(body)), nil
				case "/activity-task-server/api/user/task/register":
					registrations++
					var payload struct {
						ID json.Number `json:"taskId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.ID.String() != "9007199254740993" {
						t.Fatal("runtime invitation ID lost precision")
					}
					return reply(r, `{"code":0,"data":{"inviteCode":"fixture-private-invite"}}`), nil
				case "/activity-task-server/api/user/invite/record/page":
					records++
					return reply(r, `{"code":0,"data":{"list":[]}}`), nil
				default:
					t.Fatalf("unexpected owner action %s", r.URL.Path)
					return nil, nil
				}
			})))
			helper := corehttp.NewClient(corehttp.WithTransport(annual26RunnerTransport(func(r *http.Request) (*http.Response, error) {
				accepts++
				if r.URL.Path != "/activity-task-server/api/user/invite/accept" || r.Header.Get("jwtToken") != "fixture-helper-jwt" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Fatal("helper invitation used the owner session")
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["inviteCode"] != "fixture-private-invite" {
					t.Fatal("helper received the wrong invitation")
				}
				if scenario == "unknown" {
					return nil, errors.New("fixture-private-invite transport failure")
				}
				if scenario == "already-accepted" {
					return reply(r, `{"code":4016,"msg":"fixture-private-invite"}`), nil
				}
				return reply(r, `{"code":0}`), nil
			})))
			owner.SetJWTToken("fixture-owner-jwt")
			owner.SetAuth("fixture-owner-native")
			helper.SetJWTToken("fixture-helper-jwt")
			helper.SetAuth("fixture-helper-native")
			runner := &TaskRunner{api: api.NewCaiyunAPI(owner)}
			message, confirmed, err := runner.assistActivity26(context.Background(), api.NewCaiyunAPI(helper), api.Annual26MarketName)
			if strings.Contains(message, "fixture-private-invite") || (err != nil && strings.Contains(err.Error(), "fixture-private-invite")) {
				t.Fatal("invitation leaked its private code")
			}
			if scenario == "unknown" {
				if !errors.Is(err, api.ErrActivity26OutcomeUnknown) || lists != 1 || accepts != 1 || registrations != 1 || records != 0 {
					t.Fatal("uncertain invite was replayed or falsely confirmed")
				}
			} else if err != nil || confirmed != (scenario == "finished") || lists != 2 || accepts != 1 || registrations != 1 || records != 1 {
				t.Fatalf("invitation confirmation was inaccurate: %v confirmed=%v", err, confirmed)
			}
		})
	}
}

func TestAnnual26ContextExecutorDoesNotStartCanceledOperations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := NewTaskCatalog().ExecuteContext(ctx, nil, "annual26"); !errors.Is(err, context.Canceled) || result != nil {
		t.Fatal("catalog lost the task cancellation boundary")
	}
}
