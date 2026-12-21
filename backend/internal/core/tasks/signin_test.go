package tasks

import (
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

func TestSignInReconcilesBusinessFailureWithoutReplaying(t *testing.T) {
	for _, tc := range []struct {
		name, latest string
		wantSuccess  bool
	}{
		{"confirmed", `{"code":0,"result":{"todaySignIn":true}}`, true},
		{"calendar confirmed", `{"code":0,"result":{"cal":[{"t":true,"s":1}]}}`, true},
		{"still unsigned", `{"code":0,"result":{"todaySignIn":false}}`, false},
		{"failed recheck", `{"code":500,"msg":"查询失败","success":true,"result":{"todaySignIn":true}}`, false},
		{"malformed recheck", `not json`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			submissions, checks := 0, 0
			client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
				body := `{"code":0}`
				switch req.URL.Path {
				case "/ycloud/signin/page/infoV3":
					checks++
					body = `{"code":0,"result":{"todaySignIn":false}}`
					if checks > 1 {
						body = tc.latest
					}
				case "/ycloud/signin/page/startSignIn":
					submissions++
					body = `{"code":614,"msg":"活动太火爆啦"}`
				}
				return hiddenRewardReply(req, body), nil
			})))
			client.SetJWTToken("fixture-jwt")
			client.SetDeviceID("Bfixture-device")
			err := NewSignInTask(client, logger.NewLogger(logger.LevelFatal)).Run()
			if (err == nil) != tc.wantSuccess || submissions != 1 || checks != 2 {
				t.Fatalf("submissions=%d checks=%d err=%v", submissions, checks, err)
			}
			if err != nil && (!strings.Contains(err.Error(), "614") || !strings.Contains(err.Error(), "活动太火爆啦")) {
				t.Fatalf("original rejection lost: %v", err)
			}
		})
	}
}

func TestSignInAcknowledgementDoesNotHideFailedConfirmation(t *testing.T) {
	checks, submissions := 0, 0
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		body := `{"code":0}`
		switch req.URL.Path {
		case "/ycloud/signin/page/infoV3":
			checks++
			body = `{"code":0,"result":{"todaySignIn":false}}`
			if checks > 1 {
				body = `not json`
			}
		case "/ycloud/signin/page/startSignIn":
			submissions++
		}
		return hiddenRewardReply(req, body), nil
	})))
	client.SetJWTToken("fixture-jwt")
	client.SetDeviceID("Bfixture-device")
	if err := NewSignInTask(client, logger.NewLogger(logger.LevelFatal)).Run(); err == nil || checks != 2 || submissions != 1 {
		t.Fatalf("checks=%d submissions=%d err=%v", checks, submissions, err)
	}
}

func TestSignInRejectsContradictorySuccessFlag(t *testing.T) {
	checks, submissions := 0, 0
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		body := `{"code":0}`
		switch req.URL.Path {
		case "/ycloud/signin/page/infoV3":
			checks++
			body = `{"code":500,"success":true,"result":{"todaySignIn":true}}`
		case "/ycloud/signin/page/startSignIn":
			submissions++
			body = `{"code":614,"success":true,"result":{"todaySignIn":true},"msg":"活动太火爆啦"}`
		}
		return hiddenRewardReply(req, body), nil
	})))
	client.SetJWTToken("fixture-jwt")
	client.SetDeviceID("Bfixture-device")
	if err := NewSignInTask(client, logger.NewLogger(logger.LevelFatal)).Run(); err == nil || checks != 2 || submissions != 1 {
		t.Fatalf("checks=%d submissions=%d err=%v", checks, submissions, err)
	}
}
