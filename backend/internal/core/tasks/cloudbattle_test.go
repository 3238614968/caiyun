package tasks

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

func cloudBattleTestTask(reply func(*http.Request) string) *CloudBattleTask {
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		return hiddenRewardReply(req, reply(req)), nil
	})))
	return NewCloudBattleTask(client, logger.NewLogger(logger.LevelFatal))
}

func TestCloudBattleLoginAcceptsNumericAndStringCodes(t *testing.T) {
	for _, code := range []string{`0`, `"0"`} {
		t.Run(code, func(t *testing.T) {
			task := cloudBattleTestTask(func(*http.Request) string {
				return fmt.Sprintf(`{"code":%s,"result":{"token":"fixture-token"}}`, code)
			})
			token, err := task.tyrzLogin("fixture-sso")
			if err != nil || token != "fixture-token" {
				t.Fatalf("token=%q err=%v", token, err)
			}
		})
	}
}

func TestCloudBattleLoginRejectsIncompleteAndFailedResponses(t *testing.T) {
	for _, body := range []string{
		`{"code":"500","msg":"活动不可用","result":{"token":"fixture"}}`,
		`{"code":0,"result":{"token":" "}}`,
		`{"code":0,"result":null}`,
		`{"result":{"token":"fixture"}}`,
		`{"code":0.5,"result":{"token":"fixture"}}`,
	} {
		t.Run(body, func(t *testing.T) {
			task := cloudBattleTestTask(func(*http.Request) string { return body })
			if token, err := task.tyrzLogin("fixture-sso"); err == nil || token != "" {
				t.Fatalf("token=%q err=%v", token, err)
			}
		})
	}
}

func TestCloudBattleInfoAcceptsStringCountersButRequiresRemainingCount(t *testing.T) {
	for _, tc := range []struct {
		body    string
		wantErr bool
	}{
		{`{"code":"0","result":{"info":{"curr":"0","invite":"2","exchange":"1","succ":"3","lastSucc":"123"},"history":[{"count":"3","rank":"8"}]}}`, false},
		{`{"code":0,"result":{"info":{"curr":0}}}`, false},
		{`{"code":0,"result":{}}`, true},
		{`{"code":0,"result":{"info":{}}}`, true},
		{`{"code":0,"result":{"info":{"curr":null}}}`, true},
		{`{"code":0,"result":{"info":{"curr":-1}}}`, true},
		{`{"code":0,"result":{"info":{"curr":0.5}}}`, true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			task := cloudBattleTestTask(func(*http.Request) string { return tc.body })
			_, err := task.getHecheng1T()
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestCloudBattleActionsRequireExplicitSuccess(t *testing.T) {
	for _, action := range []string{"start", "finish"} {
		for _, tc := range []struct {
			body    string
			wantErr bool
		}{
			{`{"code":"0"}`, false},
			{`{"code":0}`, false},
			{`{"code":"614","message":"活动太火爆啦"}`, true},
			{`{"success":true}`, true},
		} {
			t.Run(action+tc.body, func(t *testing.T) {
				task := cloudBattleTestTask(func(*http.Request) string { return tc.body })
				var err error
				if action == "start" {
					err = task.beinviteHecheng1T(1)
				} else {
					err = task.finishHecheng1T(1)
				}
				if (err != nil) != tc.wantErr {
					t.Fatalf("err=%v", err)
				}
				if strings.Contains(tc.body, "614") && (err == nil || !strings.Contains(err.Error(), "活动太火爆啦")) {
					t.Fatalf("business error message lost: %v", err)
				}
			})
		}
	}
}

func TestCloudBattleStopsAndReturnsFailedRound(t *testing.T) {
	starts, finishes := 0, 0
	task := cloudBattleTestTask(func(req *http.Request) string {
		switch req.URL.Path {
		case "/user/querySpecToken":
			return `{"code":0,"data":{"token":"fixture-sso"}}`
		case "/portal/auth/v2/tyrzLogin.action":
			return `{"code":0,"result":{"token":"fixture-token"}}`
		case "/market/signin/hecheng1T/info":
			return `{"code":0,"result":{"info":{"curr":2}}}`
		case "/market/signin/hecheng1T/beinvite":
			starts++
			return `{"code":614,"msg":"活动太火爆啦"}`
		case "/market/signin/hecheng1T/finish":
			finishes++
		}
		return `{"code":0,"result":123}`
	})
	err := task.RunWithGameTime(1)
	if err == nil || !strings.Contains(err.Error(), "614") || starts != 1 || finishes != 0 {
		t.Fatalf("starts=%d finishes=%d err=%v", starts, finishes, err)
	}
}
