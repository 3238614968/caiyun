package tasks

import (
	"encoding/json"
	"net/http"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestHiddenRewardsIncludesIndependentNewLoginStorageGift(t *testing.T) {
	queries, claims := 0, 0
	const market = "National_newLoginStorageGif"
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(r *http.Request) (*http.Response, error) {
		body := `{"code":0,"result":[]}`
		switch r.URL.Path {
		case "/market/signin/page/signTask":
			body = `{"code":0,"result":[{"id":1},{"id":2},{"id":3},{"id":4},{"id":5},{"id":6},{"id":7}]}`
		case "/ycloud/openemailsms-service/openEmailsms/getTaskInfo":
			body = `{"code":604}`
		case "/ycloud/simple/springgift/home":
			body = springGiftHomeFixture(true, true, true, 0)
		case "/ycloud/simple/springgift/prize/list", "/ycloud/simple/springgift/lottery/records", "/ycloud/fivenewcomer/upgradeGifts/getPrizeRecord":
		case "/ycloud/signin/page/infoV3":
			body = `{"code":0,"result":{"toReceive":0,"receiveList":[]}}`
		case "/ycloud/api/prize/query":
			body = `{"code":410}`
			if r.URL.Query().Get("marketName") == market {
				queries++
				body = `{"code":0}`
			}
		case "/ycloud/api/prize/accept":
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["marketName"] != market {
				t.Fatal("an unrelated market was accepted")
			}
			claims++
		default:
			t.Fatalf("unexpected hidden-reward action %s", r.URL.Path)
		}
		return hiddenRewardReply(r, body), nil
	})))
	client.SetJWTToken("fixture-hidden-jwt")
	task := NewHiddenRewardsTask(client, nil)
	if err := task.Run(); err != nil || queries != 1 || claims != 1 {
		t.Fatalf("new login storage gift was not scanned independently: %v queries=%d claims=%d", err, queries, claims)
	}
}
