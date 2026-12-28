package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestActivity26AssistantCardAndClearCloudUseTheirOwnAccountHeaders(t *testing.T) {
	for _, owner := range []string{"fixture-a", "fixture-b"} {
		t.Run(owner, func(t *testing.T) {
			calls := 0
			info := "6|127.0.0.1|1|13.4.3|fixture-brand|" + owner + "|fixture-device|fixture-mac|android 15|fixture-screen"
			jwt := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"`+owner+`"}}`)) + ".signature"
			client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.Host != "m.mcloud.139.com" || r.Header.Get("Cookie") != "" || strings.Contains(r.Referer(), "fixture-sso") {
					t.Fatal("readonly request leaked session state or used the wrong method")
				}
				if strings.HasSuffix(r.URL.Path, "getUserClearCloudVo") {
					if r.Header.Get("jwtToken") != jwt || r.Header.Get("Authorization") != "" {
						t.Fatal("clear-cloud request lost JWT isolation")
					}
					return activity26Response(r, 200, `{"code":0,"result":{"cloudNum":7,"clearTime":1700000000000,"currTime":1600000000000}}`), nil
				}
				if r.Header.Get("Authorization") != "Basic "+owner || r.Header.Get("x-DeviceInfo") != info || r.Header.Get("x-yun-client-info") != info || !strings.Contains(r.Header.Get("x-yun-user-agent"), owner) || r.Header.Get("jwtToken") != "" {
					t.Fatal("assistant-card request reused account credentials or omitted its native triplet")
				}
				switch r.URL.Path {
				case "/ycloud/mcmm/aidou/query":
					return activity26Response(r, 200, `{"code":0,"result":{"aiDouNum":7}}`), nil
				case "/ycloud/mcmm/aidou/signStatus":
					return activity26Response(r, 200, `{"code":0,"result":{"monthSignedDays":1,"days":[{"today":true,"signed":true}]}}`), nil
				case "/activity-task-server/api/user/mine/task/list":
					return activity26Response(r, 200, `{"code":0,"data":{"taskList":[{"taskId":9007199254740993,"taskName":"fixture task","taskStatus":0}]}}`), nil
				default:
					t.Fatalf("unknown readonly path %s", r.URL.Path)
					return nil, nil
				}
			})))
			client.SetAuth(owner)
			client.SetJWTToken(jwt)
			client.SetClientInfo(info)
			client.SetSSOToken("fixture-sso")
			api := NewCaiyunAPI(client)
			card, err := api.Activity26AssistantCardContext(context.Background())
			if err != nil || card.Balance != 7 || card.MonthSignedDays != 1 || !card.TodayKnown || !card.TodaySigned || len(card.Tasks) != 1 || card.Tasks[0].ID.String() != "9007199254740993" {
				t.Fatalf("assistant-card data not verified: %v", err)
			}
			clear, err := api.Activity26ClearCloudContext(context.Background())
			if err != nil || clear.CloudNum != 7 || clear.ClearTime != 1700000000000 || calls != 4 {
				t.Fatalf("clear-cloud data not verified: %v", err)
			}
		})
	}
}

func TestActivity26AIDataDoesNotAcceptMissingOrNoncanonicalSuccess(t *testing.T) {
	for _, body := range []string{`{}`, `{"code":true}`, `{"code":"00"}`, `{"code":"+0"}`, `{"code":-0}`, `{"code":0.5}`} {
		if _, err := activity26AIData("fixture", body); err == nil {
			t.Fatal("unconfirmed success code accepted")
		}
	}
	for _, body := range []string{`{"code":0}`, `{"code":"0"}`, `{"code":"0000"}`} {
		if _, err := activity26AIData("fixture", body); err != nil {
			t.Fatal("documented success code rejected")
		}
	}
}

func TestActivity26InvitesAndRecordsUseRuntimeIDsAndBoundedBodies(t *testing.T) {
	calls := 0
	client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.Header.Get("jwtToken") != "fixture-owner" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("invitation request lost JWT isolation")
		}
		var body map[string]any
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/activity-task-server/api/user/task/register":
			if body["taskId"] != json.Number("9007199254740993") {
				t.Fatal("invitation ID was rounded")
			}
			return activity26Response(r, 200, `{"code":0,"data":{"inviteCode":"fixture-private-code"}}`), nil
		case "/activity-task-server/api/user/invite/accept":
			if body["inviteCode"] != "fixture-private-code" {
				t.Fatal("wrong invitation")
			}
		case "/activity-task-server/api/user/invite/record/page":
			if body["pageNum"] != json.Number("2") || body["pageSize"] != json.Number("5") {
				t.Fatal("wrong invitation pagination")
			}
		case "/activity-prizepool-server/api/user/prize/pool/record/page":
			if body["pageNo"] != json.Number("3") || body["activityId"] != Annual26MarketName {
				t.Fatal("wrong prize pagination")
			}
		default:
			t.Fatalf("unexpected invitation path %s", r.URL.Path)
		}
		return activity26Response(r, 200, `{"code":0,"data":{"list":[]}}`), nil
	})))
	client.SetJWTToken("fixture-owner")
	client.SetAuth("fixture-native")
	api := NewCaiyunAPI(client)
	code, err := api.Activity26GenerateInviteContext(context.Background(), json.Number("9007199254740993"))
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Activity26AcceptInviteContext(context.Background(), code); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Activity26InviteRecordsContext(context.Background(), 2, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Activity26PrizeRecordsContext(context.Background(), Annual26MarketName, 3, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Activity26InviteRecordsContext(context.Background(), 1, 101); err == nil || calls != 4 {
		t.Fatal("invalid pagination reached network")
	}
}
