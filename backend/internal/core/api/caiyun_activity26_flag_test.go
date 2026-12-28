package api

import (
	"context"
	"net/http"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestActivity26OptionalNullFlagsDoNotReplaceKnownCompletion(t *testing.T) {
	client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
		return activity26Response(r, 200, `{"code":0,"data":[{"taskId":61,"finish":false,"manualComplete":null,"callRegister":null,"callComplete":null}]}`), nil
	})))
	client.SetJWTToken("fixture-jwt")
	tasks, err := NewCaiyunAPI(client).Activity26TaskListContext(context.Background(), Annual26MarketName)
	if err != nil || len(tasks) != 1 || bool(tasks[0].Finished) || bool(tasks[0].ManualComplete) || bool(tasks[0].CallRegister) || bool(tasks[0].CallComplete) {
		t.Fatalf("optional null flags changed a known completion value: err=%v", err)
	}
}
