package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

type makewishNonexchangeRoundTrip func(*http.Request) (*http.Response, error)

func (f makewishNonexchangeRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makewishNonexchangeReply(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestMakeWishNonexchangeProtocolUsesRuntimeIDsAndTaskVersion(t *testing.T) {
	calls := 0
	client := corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("jwtToken") != "fixture-jwt" || req.Header.Get("activityId") != MakeWishMarketName || req.Header.Get("appVersion") != "13.4.3.0" {
			t.Fatal("missing account-scoped MakeWish authentication")
		}
		if req.URL.Path == "/ycloud/makewish/task/list" {
			if req.Method != "GET" || req.URL.Query().Get("appVersion") != "13.4.3" || req.URL.Query().Get("platform") != "android" || req.URL.Query().Get("channel") != "app" {
				t.Fatalf("unexpected task query: %s %s", req.Method, req.URL.RawQuery)
			}
			return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"needAutoAdvance":true,"tasks":[{"taskId":53041,"taskCode":"PC_UPLOAD","taskState":"WAIT","clickAdvance":true,"autoAdvanceable":false,"viewAvailability":"AVAILABLE"},{"taskId":53042,"taskCode":"DAILY_CHECKIN","taskState":"WAIT","autoAdvanceable":true}]}}`), nil
		}
		if req.Method != "POST" {
			t.Fatalf("mutation method = %s", req.Method)
		}
		var payload map[string]interface{}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["platform"] != "android" || payload["channel"] != "app" || payload["appVersion"] != "13.4.3" {
			t.Fatalf("registration payload = %#v", payload)
		}
		switch req.URL.Path {
		case "/ycloud/makewish/task/page/click":
			if len(payload) != 4 || payload["taskId"] != float64(53041) {
				t.Fatalf("click payload = %#v", payload)
			}
		case "/ycloud/makewish/task/auto-advance":
			if _, exists := payload["taskId"]; exists {
				t.Fatal("auto-advance must not contain taskId")
			}
			if calls == 3 {
				if !reflect.DeepEqual(payload["advancedTasks"], []interface{}{float64(53042), float64(53041)}) {
					t.Fatalf("runtime IDs not preserved/deduplicated: %#v", payload)
				}
			} else if len(payload) != 3 {
				t.Fatalf("basic check must omit advancedTasks: %#v", payload)
			}
		default:
			t.Fatalf("unexpected endpoint: %s", req.URL.Path)
		}
		return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"advancedTasks":[]}}`), nil
	})))
	client.SetJWTToken("fixture-jwt")
	api := NewCaiyunAPI(client)
	tasks, needAuto, err := api.MakeWishTaskList()
	if err != nil || !needAuto || len(tasks) != 2 || !tasks[0].ClickAdvance || tasks[0].AutoAdvance || tasks[0].ViewAvailability != "AVAILABLE" || !tasks[1].AutoAdvance {
		t.Fatalf("tasks=%+v needAuto=%v err=%v", tasks, needAuto, err)
	}
	if err := api.MakeWishPageClick(tasks[0].TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := api.MakeWishAutoAdvance([]int{tasks[1].TaskID, tasks[0].TaskID, tasks[1].TaskID}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.MakeWishAutoAdvance(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("request count = %d", calls)
	}
}

func TestMakeWishNonexchangeRejectsInvalidIDsBeforeMutation(t *testing.T) {
	api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("invalid IDs must not cause a request: %s", req.URL.Path)
		return nil, nil
	}))))
	for _, id := range []int{0, -1} {
		if err := api.MakeWishPageClick(id); err == nil {
			t.Fatalf("click accepted %d", id)
		}
		if _, err := api.MakeWishAutoAdvance([]int{53041, id}); err == nil {
			t.Fatalf("auto-advance accepted %d", id)
		}
	}
}

func TestMakeWishNonexchangeErrorsAreSanitizedAndMutationsNotReplayed(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		status           int
		transportErr     error
	}{
		{name: "unsupported", status: 200, body: `{"code":96541037,"msg":"fixture-private-token"}`, code: "96541037"},
		{name: "already-completed", status: 200, body: `{"code":96541032,"msg":"fixture-private-token"}`, code: "96541032"},
		{name: "malformed", status: 200, body: `fixture-private-token not json`},
		{name: "http-failure", status: 503, body: `fixture-private-token`},
		{name: "transport-failure", transportErr: errors.New("fixture-private-token https://fixture.invalid/?jwtToken=fixture-private-token")},
		{name: "canceled", transportErr: context.Canceled},
		{name: "deadline", transportErr: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, auto := range []bool{false, true} {
				calls := 0
				api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					if tc.transportErr != nil {
						return nil, tc.transportErr
					}
					return makewishNonexchangeReply(req, tc.status, tc.body), nil
				}))))
				var err error
				if auto {
					_, err = api.MakeWishAutoAdvance([]int{53041})
				} else {
					err = api.MakeWishPageClick(53041)
				}
				if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private-token") || strings.Contains(err.Error(), "fixture.invalid") {
					t.Fatalf("auto=%v calls=%d err=%v", auto, calls, err)
				}
				if tc.code != "" {
					var businessErr *ActivityBusinessError
					if !errors.As(err, &businessErr) || businessErr.Code != tc.code || businessErr.Message != "" {
						t.Fatalf("business status not preserved safely: %v", err)
					}
				}
				if tc.transportErr == context.Canceled || tc.transportErr == context.DeadlineExceeded {
					if !errors.Is(err, tc.transportErr) {
						t.Fatalf("cancellation lost: %v", err)
					}
				}
			}
		})
	}
}

func TestMakeWishNonexchangeReadsDoNotExposeMalformedBodies(t *testing.T) {
	api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
		return makewishNonexchangeReply(req, 200, `{"code":0,"result":"fixture-private-token"}`), nil
	}))))
	_, homeErr := api.MakeWishHome()
	_, prizeErr := api.MakeWishPrizeList()
	_, _, taskErr := api.MakeWishTaskList()
	for _, err := range []error{homeErr, prizeErr, taskErr} {
		if err == nil || strings.Contains(err.Error(), "fixture-private-token") {
			t.Fatalf("unsafe response error: %v", err)
		}
	}
}
