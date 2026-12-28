package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"

	"github.com/google/uuid"
)

type activity26Transport func(*http.Request) (*http.Response, error)

func (f activity26Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func activity26Response(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Set-Cookie": []string{"jwtToken=must-not-use; Path=/"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestActivity26UsesRootPathsScopedJWTAndExactRuntimeIDs(t *testing.T) {
	var steps []string
	client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
		steps = append(steps, r.Method+" "+r.URL.Path)
		if r.URL.Host != "m.mcloud.139.com" || r.Header.Get("jwtToken") != "fixture-jwt" || r.Header.Get("activityId") != "sign_in_3" || r.Header.Get("appVersion") != "13.4.3.0" || strings.Contains(r.Referer(), "consumed-sso") {
			t.Error("new activity request lost its scoped JWT/header context")
		}
		for _, name := range []string{"Authorization", "Cookie", "x-yun-client-info", "deviceId", "isDeviceId"} {
			if r.Header.Get(name) != "" {
				t.Errorf("new service inherited native header %s", name)
			}
		}
		var body map[string]any
		if r.Method == "POST" {
			decoder := json.NewDecoder(r.Body)
			decoder.UseNumber()
			if err := decoder.Decode(&body); err != nil {
				t.Error(err)
			}
		}
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/list":
			if r.URL.Query().Get("activityId") != Annual26MarketName {
				t.Error("activity ID is missing from the query")
			}
			return activity26Response(r, 200, `{"code":0,"data":[{"taskId":9007199254740993,"taskName":"浏览年度报告","manualComplete":1,"callRegister":"1","finish":false,"frontConfigs":{"taskType":"page"}}]}`), nil
		case "/activity-task-server/api/user/task/register", "/activity-task-server/api/user/task/complete":
			if !reflect.DeepEqual(body, map[string]any{"taskId": json.Number("9007199254740993")}) {
				t.Error("runtime task ID was rounded or replaced")
			}
			return activity26Response(r, 200, `{"code":0,"data":{}}`), nil
		case "/ycloud/bill/questionnaire/report":
			if len(body) != 4 || body["reasonChoice"] != "fixture-reason" || body["suggestChoice"] != "fixture-suggestion" {
				t.Error("questionnaire fields changed")
			}
			return activity26Response(r, 200, `{"code":0}`), nil
		case "/activity-prizepool-server/api/user/prize/pool/draw/point":
			return activity26Response(r, 200, `{"code":"0","data":2}`), nil
		case "/activity-prizepool-server/api/user/prize/pool/draw":
			id, _ := body["bizId"].(string)
			if _, err := uuid.Parse(id); err != nil || len(body) != 2 || body["activityId"] != Annual26MarketName {
				t.Error("draw has no fresh runtime business ID")
			}
			return activity26Response(r, 200, `{"code":0,"data":{"prizeName":"不中奖","statusText":"已开奖"}}`), nil
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			return activity26Response(r, 500, `{}`), nil
		}
	})))
	client.SetAuth("Basic " + base64.StdEncoding.EncodeToString([]byte("android:fixture-account:fixture-token")))
	client.SetJWTToken("fixture-jwt")
	client.SetSSOToken("consumed-sso")
	api := NewCaiyunAPI(client)
	tasks, err := api.Activity26TaskListContext(context.Background(), Annual26MarketName)
	if err != nil || len(tasks) != 1 || tasks[0].ID.String() != "9007199254740993" || !tasks[0].ManualComplete || !tasks[0].CallRegister || tasks[0].Finished {
		t.Fatalf("list contract failed: %v", err)
	}
	if err := api.Activity26RegisterTaskContext(context.Background(), tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := api.Activity26CompleteTaskContext(context.Background(), tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := api.Activity26QuestionnaireContext(context.Background(), map[string]string{"reasonChoice": "fixture-reason", "suggestChoice": "fixture-suggestion"}); err != nil {
		t.Fatal(err)
	}
	if points, err := api.Activity26DrawPointsContext(context.Background(), Annual26MarketName); err != nil || points != 2 {
		t.Fatal("draw count contract failed")
	}
	if result, err := api.Activity26DrawContext(context.Background(), Annual26MarketName); err != nil || result.PrizeName != "不中奖" {
		t.Fatalf("normal no-win response rejected: %v", err)
	}
	if len(steps) != 6 || client.GetJWTToken() != "fixture-jwt" {
		t.Fatal("unexpected extra requests or changed account authentication")
	}
}

func TestActivity26RejectsIncompleteCredentialsInputsAndCanceledContextBeforeNetwork(t *testing.T) {
	calls := 0
	client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("unexpected network") })))
	api := NewCaiyunAPI(client)
	if _, err := api.Activity26TaskListContext(context.Background(), Annual26MarketName); err == nil {
		t.Fatal("missing JWT accepted")
	}
	client.SetJWTToken("fixture-jwt")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := api.Activity26CompleteTaskContext(ctx, json.Number("17")); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation lost")
	}
	for _, id := range []json.Number{"", "0", "-1", "1.2"} {
		if err := api.Activity26RegisterTaskContext(context.Background(), id); err == nil {
			t.Fatal("invalid runtime task ID accepted")
		}
	}
	if _, err := api.Activity26TaskListContext(context.Background(), "untrusted-activity"); err == nil {
		t.Fatal("unknown activity accepted")
	}
	if err := api.Activity26QuestionnaireContext(context.Background(), nil); err == nil {
		t.Fatal("missing questionnaire answers accepted")
	}
	if calls != 0 {
		t.Fatal("invalid/canceled requests reached the transport")
	}
}

func TestActivity26WritesAreNotRetriedRedirectedOrLeaked(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		network  bool
		business bool
	}{
		{"network", 0, "", true, false}, {"redirect", 307, `{}`, false, false}, {"http-error", 503, `{}`, false, false},
		{"missing-code", 200, `{"msg":"fixture-private-response"}`, false, false},
		{"boolean-code", 200, `{"code":false}`, false, false}, {"fractional-code", 200, `{"code":0.5}`, false, false},
		{"business-rejection", 200, `{"code":4025,"msg":"fixture-private-response"}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.network {
					return nil, errors.New("fixture-private-transport?token=secret")
				}
				response := activity26Response(r, tc.status, tc.body)
				response.Header.Set("Location", "https://m.mcloud.139.com/must-not-follow")
				return response, nil
			})))
			client.SetJWTToken("fixture-jwt")
			err := NewCaiyunAPI(client).Activity26CompleteTaskContext(context.Background(), json.Number("23"))
			if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private") {
				t.Fatal("write was replayed, accepted, or leaked response data")
			}
			if errors.Is(err, ErrActivity26OutcomeUnknown) == tc.business {
				t.Fatal("business rejection and uncertain writes were not distinguished")
			}
		})
	}
}

func TestActivity26ValidatesDataBeforeCallingTaskActions(t *testing.T) {
	for _, data := range []string{`null`, `{}`, `[{"taskId":1},{"taskId":1}]`, `[{"taskId":-1}]`, `[{"taskId":7,"manualComplete":2}]`} {
		client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
			return activity26Response(r, 200, `{"code":0,"data":`+data+`}`), nil
		})))
		client.SetJWTToken("fixture-jwt")
		if _, err := NewCaiyunAPI(client).Activity26TaskListContext(context.Background(), Annual26MarketName); err == nil {
			t.Fatalf("bad task data accepted: %s", data)
		}
	}
}
