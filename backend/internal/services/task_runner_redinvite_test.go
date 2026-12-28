package services

import (
	"net/http"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
	"caiyun/internal/models"
)

func TestRunRedInviteTaskPropagatesPendingWhenRiskBlocked(t *testing.T) {
	t.Setenv("CAIYUN_REDINVITE_CODE_13800000001", "invite-fixture")
	client := corehttp.NewClient(corehttp.WithTransport(funaiAssistTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/ycloud/redInvite/page/statMonthInfo":
			return funaiAssistReply(req, `{"code":0,"result":{"newUserCloudNum":500,"oldUserCloudNum":20,"newUserRedNum":"0.99","oldUserRedNum":"0.2"}}`), nil
		case "/ycloud/redInvite/page/risk":
			return funaiAssistReply(req, `{"returnCode":"0","success":false,"body":999}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.Path)
			return nil, nil
		}
	})))

	runner := &TaskRunner{
		httpClient: client,
		logger:     logger.NewLogger(logger.LevelError),
		account:    &models.Account{Phone: "13800000001"},
	}
	res := runner.runRedInviteTask()
	if res.Status != "pending" {
		t.Fatalf("status=%q message=%q, want pending", res.Status, res.Message)
	}
}
