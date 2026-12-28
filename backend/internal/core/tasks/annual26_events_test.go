package tasks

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

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

func TestAnnual26RealVideoDefaultsToEveryAccountAndNeedsFreshFinish(t *testing.T) {
	for _, owner := range []string{"fixture-first", "fixture-second"} {
		for _, outcome := range []string{"finished", "accepted-only", "unknown"} {
			t.Run(owner+"/"+outcome, func(t *testing.T) {
				finished := false
				var writes []string
				client := corehttp.NewClient(corehttp.WithTransport(annual26FixtureTransport(func(r *http.Request) (*http.Response, error) {
					body := ""
					if r.Method == "POST" {
						writes = append(writes, r.URL.Path)
					}
					switch r.URL.Path {
					case "/activity-task-server/api/user/task/list":
						body = annual26FixtureDone()
						if r.URL.Query().Get("activityId") == api.Annual26MarketName {
							body = annual26FixtureList(annual26FixtureTask(9007199254740993, "体验AI视频创作", "video", false, true, finished))
						}
					case "/activity-task-server/api/user/task/register":
						var payload struct {
							ID json.Number `json:"taskId"`
						}
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.ID.String() != "9007199254740993" {
							t.Fatal("event registration lost the runtime task ID")
						}
						body = `{"code":0}`
					case "/api/videosec/videocreation/config/get":
						body = `{"code":0,"data":{"models":[{"modelCode":"wan3.0-video"}]}}`
					case "/api/videosec/videocreation/task/estimate":
						body = `{"code":0,"data":{"estimatedTokens":7}}`
					case "/api/videosec/videocreation/task/create":
						if r.Header.Get("Authorization") != "Basic "+owner || r.Header.Get("jwtToken") != "" || r.Header.Get("x-yun-uni") != owner {
							t.Fatal("video used another account or H5 credentials")
						}
						if outcome == "unknown" {
							return nil, errors.New("fixture-private-video-failure")
						}
						finished = outcome == "finished"
						body = `{"code":0,"data":{"sufficient":true,"taskId":"fixture-video-receipt"}}`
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
						t.Fatalf("real event was faked or replayed via %s", r.URL.Path)
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})))
				claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"` + owner + `"}}`))
				client.SetJWTToken("header." + claims + ".signature")
				client.SetAuth(owner)
				client.SetClientInfo("6||1|13.4.3|fixture|" + owner + "|device-" + owner + "||android 15|1080X1920")
				task := NewAnnual26Task(client)
				task.SetAccountPhone(owner)
				if err := task.Run(); err != nil || task.Pending() != (outcome != "finished") {
					t.Fatalf("event confirmation failed: %v pending=%v", err, task.Pending())
				}
				want := []string{"/activity-task-server/api/user/task/register", "/api/videosec/videocreation/config/get", "/api/videosec/videocreation/task/estimate", "/api/videosec/videocreation/task/create"}
				if !reflect.DeepEqual(writes, want) || strings.Contains(task.Message(), "fixture-private-video-failure") {
					t.Fatalf("wrong event sequence or leaked data: %v", writes)
				}
			})
		}
	}
}

func TestAnnual26RecognizesImplementedActionsWithoutAccountOptions(t *testing.T) {
	task := NewAnnual26Task(nil)
	for _, name := range []string{"体验AI视频创作", "用MCLAW创建个人图书馆页面", "拍工位运势", "文档扫描-支持各种格式", "开启相册备份"} {
		_, action := task.eventAction(api.Activity26Task{Name: name})
		if action == nil {
			t.Fatalf("implemented event %s was not enabled by default", name)
		}
	}
	if _, action := task.eventAction(api.Activity26Task{Name: "录音实时转写"}); action != nil {
		t.Fatal("unverified real-time audio events were fabricated")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := task.RunContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("event runner lost cancellation")
	}
}
