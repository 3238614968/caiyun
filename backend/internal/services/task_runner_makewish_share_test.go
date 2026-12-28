package services

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

type makewishShareTransport func(*http.Request) (*http.Response, error)

func (f makewishShareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makewishShareResponse(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestMakeWishShareAssistUsesTaskCodeAndConfirmsSameRuntimeID(t *testing.T) {
	share := api.MakeWishTask{TaskID: 95123, TaskCode: "SHARE_ACTIVITY", TaskState: "WAIT", ViewAvailability: "AVAILABLE"}
	finished := share
	finished.TaskState = "FINISH"
	other := api.MakeWishTask{TaskID: 1007, TaskCode: "CLOUD_EXCHANGE", TaskName: "SHARE_ACTIVITY", TaskState: "WAIT"}
	wrongID := finished
	wrongID.TaskID++
	wrongCode := finished
	wrongCode.TaskCode = "CLOUD_EXCHANGE"
	invalid := share
	invalid.TaskID = 0
	unavailable := share
	unavailable.ViewAvailability = "UNAVAILABLE"
	disabled := share
	disabled.TaskState = "DISABLED"
	for _, tc := range []struct {
		name               string
		initial, updated   []api.MakeWishTask
		eligible, accepted bool
		confirmed          bool
		generate           bool
	}{
		{name: "runtime-id-finished", initial: []api.MakeWishTask{other, share}, updated: []api.MakeWishTask{other, finished}, eligible: true, accepted: true, confirmed: true, generate: true},
		{name: "still-waiting", initial: []api.MakeWishTask{share}, updated: []api.MakeWishTask{share}, eligible: true, accepted: true, generate: true},
		{name: "missing-after-accept", initial: []api.MakeWishTask{share}, eligible: true, accepted: true, generate: true},
		{name: "different-runtime-id-finished", initial: []api.MakeWishTask{share}, updated: []api.MakeWishTask{wrongID}, eligible: true, accepted: true, generate: true},
		{name: "same-id-other-task-finished", initial: []api.MakeWishTask{share}, updated: []api.MakeWishTask{wrongCode}, eligible: true, accepted: true, generate: true},
		{name: "legacy-id-is-not-share", initial: []api.MakeWishTask{other}},
		{name: "missing-task"},
		{name: "invalid-runtime-id", initial: []api.MakeWishTask{invalid}},
		{name: "already-finished", initial: []api.MakeWishTask{finished}, confirmed: true},
		{name: "server-unavailable", initial: []api.MakeWishTask{unavailable}},
		{name: "server-disabled", initial: []api.MakeWishTask{disabled}},
		{name: "helper-ineligible", initial: []api.MakeWishTask{share}, generate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CAIYUN_SHUMEI_DEVICE_ID", "fixture-device")
			const code = "fixture-private-share+&="
			lists, generated, eligibilityReads, accepted := 0, 0, 0, 0
			newClient := func(actor string) *corehttp.Client {
				client := corehttp.NewClient(corehttp.WithTransport(makewishShareTransport(func(req *http.Request) (*http.Response, error) {
					if req.Header.Get("jwtToken") != "fixture-"+actor+"-jwt" || req.Header.Get("Authorization") != "Basic fixture-"+actor+"-auth" {
						t.Fatal("share request mixed owner and helper credentials")
					}
					if req.URL.Path != "/portal/hcyview/index.html" {
						cookie, err := req.Cookie("JSESSIONID")
						if err != nil || cookie.Value != "fixture-"+actor+"-session" {
							t.Fatal("share request mixed owner and helper session cookies")
						}
					}
					switch req.URL.Path {
					case "/portal/hcyview/index.html":
						if req.URL.Query().Get("token") != "fixture-"+actor+"-sso" {
							t.Fatal("share session used another account's SSO token")
						}
						response := makewishShareResponse(req, "")
						response.Header.Set("Set-Cookie", "JSESSIONID=fixture-"+actor+"-session; Path=/; Secure; HttpOnly")
						return response, nil
					case "/ycloud/makewish/task/list":
						if actor != "owner" || req.Method != "GET" || req.URL.Query().Get("appVersion") != "13.4.3" {
							t.Fatal("share confirmation did not use the owner's task list")
						}
						rows := tc.initial
						if lists > 0 {
							rows = tc.updated
						}
						lists++
						body, err := json.Marshal(map[string]interface{}{"code": 0, "result": map[string]interface{}{"tasks": rows}})
						if err != nil {
							t.Fatal(err)
						}
						return makewishShareResponse(req, string(body)), nil
					case "/ycloud/makewish/share/generate":
						if actor != "owner" || !tc.generate || req.Method != "POST" {
							t.Fatal("unexpected share-code mutation")
						}
						generated++
						return makewishShareResponse(req, `{"code":0,"result":{"shareCode":"`+code+`"}}`), nil
					case "/ycloud/makewish/share/page":
						if actor != "helper" || !tc.generate || req.Method != "GET" || req.URL.Query().Get("shareCode") != code {
							t.Fatal("eligibility check did not use the isolated helper and returned share code")
						}
						eligibilityReads++
						body := `{"code":0,"result":{"canAssist":false}}`
						if tc.eligible {
							body = `{"code":0,"result":{"canAssist":true}}`
						}
						return makewishShareResponse(req, body), nil
					case "/ycloud/makewish/share/access":
						var payload map[string]string
						if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || actor != "helper" || !tc.accepted || req.Method != "POST" || len(payload) != 1 || payload["shareCode"] != code {
							t.Fatal("assist mutation did not use the isolated helper and returned share code")
						}
						accepted++
						return makewishShareResponse(req, `{"code":0,"result":{"assistStatus":"SUCCESS"}}`), nil
					default:
						t.Fatalf("unexpected outbound share request: %s %s", req.Method, req.URL.Path)
						return nil, nil
					}
				})))
				client.SetJWTToken("fixture-" + actor + "-jwt")
				client.SetAuth("fixture-" + actor + "-auth")
				client.SetSSOToken("fixture-" + actor + "-sso")
				return client
			}
			runner := &TaskRunner{api: api.NewCaiyunAPI(newClient("owner"))}
			message, confirmed, err := runner.assistMakeWish(api.NewCaiyunAPI(newClient("helper")))
			if err != nil || confirmed != tc.confirmed || message == "" || strings.Contains(message, code) {
				t.Fatalf("confirmed=%v message=%s err=%v", confirmed, message, err)
			}
			wantGenerated, wantAccepted, wantLists := 0, 0, 1
			if tc.generate {
				wantGenerated = 1
			}
			if tc.accepted {
				wantAccepted, wantLists = 1, 2
			}
			if generated != wantGenerated || eligibilityReads != wantGenerated || accepted != wantAccepted || lists != wantLists {
				t.Fatalf("generate=%d eligibility=%d accept=%d lists=%d", generated, eligibilityReads, accepted, lists)
			}
		})
	}
}
