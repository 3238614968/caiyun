package api

import (
	"context"
	"net/http"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestActivity26MissingFinishNeverAuthorizesRealOrPaidActions(t *testing.T) {
	for _, row := range []string{
		`{"taskId":61,"taskName":"体验AI视频创作"}`,
		`{"taskId":61,"finish":null}`,
		`{"taskId":61,"finish":"null"}`,
		`{"taskId":61,"finish":" NULL "}`,
		`{"taskId":61,"finish":""}`,
	} {
		client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" {
				t.Fatal("unknown completion triggered a write")
			}
			return activity26Response(r, 200, `{"code":0,"data":[`+row+`]}`), nil
		})))
		client.SetJWTToken("fixture-jwt")
		if _, err := NewCaiyunAPI(client).Activity26TaskListContext(context.Background(), Annual26MarketName); err == nil {
			t.Fatal("missing completion was treated as explicitly unfinished")
		}
	}
}
