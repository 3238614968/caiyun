package services

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/models"
)

func TestAdminTaskSwitchControlsExecutionForEveryAccount(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			catalog := NewTaskCatalog()
			codes := catalog.ResolveBatchCodes([]*models.TaskConfig{{TaskType: "annual26", IsEnabled: enabled, RunInBatch: true}})
			for _, phone := range []string{"fixture-admin-first", "fixture-admin-second"} {
				t.Run(phone, func(t *testing.T) {
					requests, draws := 0, 0
					points := map[string]bool{}
					client := corehttp.NewClient(corehttp.WithTransport(annual26RunnerTransport(func(r *http.Request) (*http.Response, error) {
						requests++
						if fixture, ok := annual26MetadataFixture(r.URL.Path); ok {
							return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(fixture)), Request: r}, nil
						}
						if r.Header.Get("jwtToken") != "fixture-jwt-"+phone {
							t.Fatal("account session was reused")
						}
						body := `{"code":0,"data":[{"taskId":84001,"finish":true}]}`
						switch {
						case strings.HasSuffix(r.URL.Path, "/draw/point"):
							body = `{"code":0,"data":1}`
							if points[r.URL.Query().Get("activityId")] {
								body = `{"code":0,"data":0}`
							}
						case strings.HasSuffix(r.URL.Path, "/draw"):
							draws++
							if draws == 1 {
								points["National_26AnnualReview"] = true
							} else {
								points["National_PlayAISpecial"] = true
							}
							body = `{"code":0,"data":{"prizeName":"不中奖"}}`
						case strings.HasSuffix(r.URL.Path, "/task/list"):
						default:
							t.Fatalf("unexpected activity request %s", r.URL.Path)
						}
						return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
					})))
					client.SetJWTToken("fixture-jwt-" + phone)
					client.SetAuth("fixture-basic-" + phone)
					runner := &TaskRunner{httpClient: client, account: &models.Account{Phone: phone}}
					if !enabled {
						if results := runner.RunSelectedContext(context.Background(), codes); len(results) != 0 {
							t.Fatal("administrator-disabled batch ran a task")
						}
					} else {
						for _, code := range codes {
							result, err := catalog.Execute(runner, code)
							if err != nil || result.Status != "success" || result.CloudGained != 0 {
								t.Fatalf("enabled account did not complete: %v result=%+v", err, result)
							}
						}
					}
					if enabled && (draws != 2 || requests == 0) {
						t.Fatalf("default execution was suppressed for an account: draws=%d requests=%d", draws, requests)
					}
					if !enabled && requests != 0 {
						t.Fatal("administrator-disabled task made a request")
					}
				})
			}
		})
	}
}

func TestActivityTaskDefaultsUseExistingAdministratorSettings(t *testing.T) {
	catalog := NewTaskCatalog()
	for _, code := range []string{"annual26", "make_wish"} {
		definition, ok := catalog.Get(code)
		if !ok || !definition.DefaultEnabled || !definition.RunInBatch {
			t.Fatalf("task %s is not enabled by default", code)
		}
		if selected := catalog.ResolveBatchCodes([]*models.TaskConfig{{TaskType: code, IsEnabled: false, RunInBatch: true}}); len(selected) != 0 {
			t.Fatalf("task %s bypassed the administrator setting", code)
		}
	}
}
