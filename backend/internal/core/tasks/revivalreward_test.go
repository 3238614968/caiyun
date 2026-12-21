package tasks

import (
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

func TestRevivalRewardClaimRequiresExplicitSuccess(t *testing.T) {
	for _, tc := range []struct {
		body    string
		wantErr bool
	}{
		{`{"code":0,"msg":"领取成功"}`, false},
		{`{"code":"0","msg":"领取成功"}`, false},
		{`{"code":500,"msg":"本月已领取复活卡奖励"}`, false},
		{`{"code":500,"success":true,"msg":"活动异常"}`, true},
		{`{"code":500,"message":"success"}`, true},
		{`{"success":true}`, true},
		{`{"code":500,"msg":"2025年无复活卡奖励记录"}`, true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			claims := 0
			client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
				body := `{"code":0}`
				switch req.URL.Path {
				case "/ycloud/signin/page/infoV3":
					body = `{"code":0,"result":{"cardInfo":1}}`
				case "/ycloud/signin/page/receiveRevivalReward":
					claims++
					body = tc.body
				}
				return hiddenRewardReply(req, body), nil
			})))
			client.SetDeviceID("Bfixture-device")
			task := NewRevivalRewardTask(client, logger.NewLogger(logger.LevelFatal))
			err := task.Run()
			if (err != nil) != tc.wantErr || claims != 1 {
				t.Fatalf("claims=%d message=%s err=%v", claims, task.Message(), err)
			}
			if tc.wantErr && strings.Contains(tc.body, "2025年") && !strings.Contains(err.Error(), "2025年无复活卡奖励记录") {
				t.Fatalf("original rejection lost: %v", err)
			}
		})
	}
}

func TestIsRevivalRewardAlreadyClaimed(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    bool
	}{
		{name: "claimed this month", message: "本月已领取复活卡奖励", want: true},
		{name: "claimed generic", message: "您已领取复活卡，请下月再试", want: true},
		{name: "unrelated", message: "活动异常，请稍后重试", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isRevivalRewardAlreadyClaimed(tt.message); got != tt.want {
				t.Fatalf("isRevivalRewardAlreadyClaimed(%q) = %v, want %v", tt.message, got, tt.want)
			}
		})
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", " ", "ok", "later"); got != "ok" {
		t.Fatalf("firstNonEmpty returned %q, want ok", got)
	}
}
