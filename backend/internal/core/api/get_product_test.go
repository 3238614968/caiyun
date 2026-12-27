package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

type productContractTransport func(*http.Request) (*http.Response, error)

func (f productContractTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestGetProductListUsesCurrentGatewayAndPreservesIntegerIDs(t *testing.T) {
	requests := 0
	client := corehttp.NewClient(corehttp.WithTransport(productContractTransport(func(request *http.Request) (*http.Response, error) {
		requests++
		if request.Method != "GET" || request.URL.Host != "m.mcloud.139.com" || request.URL.Path != "/ycloud/signin/page/exchangeList" || request.URL.Query().Get("client") != "app" || request.URL.Query().Get("clientVersion") != "13.4.3" {
			t.Errorf("obsolete product-list contract: %s", request.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"code":0,"result":{"0":[{"prizeId":9007199254740993,"prizeName":"fixture prize"}]}}`))}, nil
	})))
	response, err := NewCaiyunAPI(client).GetProductListContext(context.Background())
	if err != nil || requests != 1 {
		t.Fatalf("requests=%d err=%v", requests, err)
	}
	if code, ok := response.Code.(json.Number); !ok || code.String() != "0" {
		t.Fatal("product-list code lost its integer representation")
	}
	prize := response.Result.(map[string]any)["0"].([]any)[0].(map[string]any)["prizeId"]
	if id, ok := prize.(json.Number); !ok || id.String() != "9007199254740993" {
		t.Fatalf("large prize identifier lost precision: %v", prize)
	}
}

func TestGetProductListContextStopsBeforeNetworkWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := corehttp.NewClient()
	_, err := NewCaiyunAPI(client).GetProductListContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetProductListContext() error = %v, want context.Canceled", err)
	}
}
