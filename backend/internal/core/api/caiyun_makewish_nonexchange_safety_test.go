package api

import (
	"net/http"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestMakeWishTaskMutationsNeverFollowRedirects(t *testing.T) {
	for _, auto := range []bool{false, true} {
		calls := 0
		client := corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			response := makewishNonexchangeReply(r, 307, `{"code":0}`)
			response.Header.Set("Location", "https://m.mcloud.139.com/must-not-replay")
			return response, nil
		})))
		client.SetJWTToken("fixture-makewish-jwt")
		api := NewCaiyunAPI(client)
		var err error
		if auto {
			_, err = api.MakeWishAutoAdvance([]int{83001})
		} else {
			err = api.MakeWishPageClick(83001)
		}
		if err == nil || calls != 1 {
			t.Fatalf("auto=%v redirect submitted %d requests: %v", auto, calls, err)
		}
	}
}
