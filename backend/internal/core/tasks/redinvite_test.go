package tasks

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

func TestRedInviteAccountIsolationAndInviteCodeGeneration(t *testing.T) {
	t.Setenv("CAIYUN_REDINVITE_CODE", "global-code-must-be-ignored")
	acceptCalls := 0
	genCalls := 0

	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/ycloud/redInvite/page/statMonthInfo":
			return hiddenRewardReply(req, `{"code":0,"result":{"newUserCloudNum":500,"oldUserCloudNum":20,"newUserRedNum":"0.99","oldUserRedNum":"0.2","newUserNum":1,"oldUserNum":2}}`), nil
		case "/ycloud/redInvite/page/risk":
			return hiddenRewardReply(req, `{"returnCode":"0","success":false,"body":999}`), nil
		case "/ycloud/redInvite/page/getInviteCode":
			genCalls++
			return hiddenRewardReply(req, `{"code":0,"result":"secret-invite-code-123"}`), nil
		case "/ycloud/redInvite/page/acceptInvite":
			acceptCalls++
			return hiddenRewardReply(req, `{"code":0}`), nil
		default:
			t.Fatalf("unexpected endpoint: %s", req.URL.Path)
			return nil, nil
		}
	})))

	task := NewRedInviteTask(client, logger.NewLogger(logger.LevelError))
	task.SetAccountPhone("13800000001")
	if err := task.Run(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if acceptCalls != 0 || genCalls != 1 {
		t.Fatalf("acceptCalls=%d genCalls=%d, want 0 and 1", acceptCalls, genCalls)
	}
	if task.Pending() {
		t.Fatalf("generating invite code should not be pending, message=%s", task.Message())
	}
	if strings.Contains(task.Message(), "secret-invite-code-123") {
		t.Fatalf("raw invite code leaked into log message: %s", task.Message())
	}
	if !strings.Contains(task.Message(), "已生成本月邀请码") || !strings.Contains(task.Message(), "风控未放行") {
		t.Fatalf("unexpected message: %s", task.Message())
	}
}

func TestRedInviteAcceptRiskAndOutcomeStates(t *testing.T) {
	cases := []struct {
		name           string
		riskResp       string
		riskErr        error
		acceptResp     string
		wantAcceptCall bool
		wantErr        bool
		wantPending    bool
		wantMsgSubstr  string
	}{
		{
			name:           "risk blocked skips accept and marks pending",
			riskResp:       `{"returnCode":"0","success":false,"body":999}`,
			wantAcceptCall: false,
			wantErr:        false,
			wantPending:    true,
			wantMsgSubstr:  "风控未放行，未提交接受邀请",
		},
		{
			name:           "risk error skips accept and fails",
			riskErr:        errors.New("network timeout"),
			wantAcceptCall: false,
			wantErr:        true,
			wantPending:    false,
		},
		{
			name:           "risk passed and accept succeeded",
			riskResp:       `{"returnCode":"0","success":true,"body":0}`,
			acceptResp:     `{"code":0}`,
			wantAcceptCall: true,
			wantErr:        false,
			wantPending:    false,
			wantMsgSubstr:  "已接受红包邀请",
		},
		{
			name:           "risk passed and accept rejected by 3009 marks pending",
			riskResp:       `{"returnCode":"0","success":true,"body":0}`,
			acceptResp:     `{"code":3009,"msg":"30天内登录过APP"}`,
			wantAcceptCall: true,
			wantErr:        false,
			wantPending:    true,
			wantMsgSubstr:  "code=3009",
		},
		{
			name:           "risk passed and accept rejected by 3008 without msg marks pending",
			riskResp:       `{"returnCode":"0","success":true,"body":0}`,
			acceptResp:     `{"code":3008}`,
			wantAcceptCall: true,
			wantErr:        false,
			wantPending:    true,
			wantMsgSubstr:  "code=3008",
		},
		{
			name:           "risk passed and unexpected accept error fails",
			riskResp:       `{"returnCode":"0","success":true,"body":0}`,
			acceptResp:     `{"code":500,"msg":"server error"}`,
			wantAcceptCall: true,
			wantErr:        true,
			wantPending:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CAIYUN_REDINVITE_CODE_13800000001", "invite-fixture")
			acceptCalls := 0
			client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/ycloud/redInvite/page/statMonthInfo":
					return hiddenRewardReply(req, `{"code":0,"result":{"newUserCloudNum":500,"oldUserCloudNum":20,"newUserRedNum":"0.99","oldUserRedNum":"0.2"}}`), nil
				case "/ycloud/redInvite/page/risk":
					if tc.riskErr != nil {
						return nil, tc.riskErr
					}
					return hiddenRewardReply(req, tc.riskResp), nil
				case "/market/portal/ajax/tools/opRequest.action":
					return hiddenRewardReply(req, `1700000000000`), nil
				case "/ycloud/redInvite/page/acceptInvite":
					acceptCalls++
					return hiddenRewardReply(req, tc.acceptResp), nil
				default:
					t.Fatalf("unexpected endpoint: %s", req.URL.Path)
					return nil, nil
				}
			})))

			task := NewRedInviteTask(client, logger.NewLogger(logger.LevelError))
			task.SetAccountPhone("13800000001")
			err := task.Run()
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if (acceptCalls > 0) != tc.wantAcceptCall {
				t.Fatalf("acceptCalls=%d wantAcceptCall=%v", acceptCalls, tc.wantAcceptCall)
			}
			if task.Pending() != tc.wantPending {
				t.Fatalf("pending=%v wantPending=%v msg=%s", task.Pending(), tc.wantPending, task.Message())
			}
			if tc.wantMsgSubstr != "" && !strings.Contains(task.Message(), tc.wantMsgSubstr) {
				t.Fatalf("message=%q missing %q", task.Message(), tc.wantMsgSubstr)
			}
		})
	}
}
