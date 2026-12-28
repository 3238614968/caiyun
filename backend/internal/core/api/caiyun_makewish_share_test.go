package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	corehttp "caiyun/internal/core/http"
)

func makewishShareOperation(api *CaiyunAPI, operation, code string) error {
	switch operation {
	case "generate":
		_, err := api.MakeWishGenerateShareCode()
		return err
	case "eligibility":
		_, err := api.MakeWishCanAssist(code)
		return err
	default:
		return api.MakeWishAssist(code)
	}
}

func TestMakeWishShareProtocolUsesIsolatedCredentialsAndReturnedCode(t *testing.T) {
	const shareCode = "fixture-private-share+&="
	calls := 0
	client := corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("jwtToken") != "fixture-share-jwt" || req.Header.Get("activityId") != MakeWishMarketName || req.Header.Get("appVersion") != "13.4.3.0" {
			t.Fatal("share protocol did not retain the account and current task version")
		}
		switch req.URL.Path {
		case "/ycloud/makewish/share/generate":
			if req.Method != "POST" {
				t.Fatal("share generation was not a POST")
			}
			return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"shareCode":"`+shareCode+`"}}`), nil
		case "/ycloud/makewish/share/page":
			if req.Method != "GET" || req.URL.Query().Get("shareCode") != shareCode {
				t.Fatal("share eligibility did not escape the returned code")
			}
			return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"canAssist":true}}`), nil
		case "/ycloud/makewish/share/access":
			var payload map[string]string
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || req.Method != "POST" || len(payload) != 1 || payload["shareCode"] != shareCode {
				t.Fatal("share assist did not submit the returned code")
			}
			return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"assistStatus":"SUCCESS"}}`), nil
		default:
			t.Fatalf("unexpected share endpoint: %s", req.URL.Path)
			return nil, nil
		}
	})))
	client.SetJWTToken("fixture-share-jwt")
	api := NewCaiyunAPI(client)
	code, err := api.MakeWishGenerateShareCode()
	if err != nil || code != shareCode {
		t.Fatal("did not return the generated share code safely")
	}
	eligible, err := api.MakeWishCanAssist(code)
	if err != nil || !eligible {
		t.Fatalf("eligible=%v err=%v", eligible, err)
	}
	if err := api.MakeWishAssist(code); err != nil || calls != 3 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestMakeWishShareErrorsNeverExposePrivateCodesOrResponseData(t *testing.T) {
	for _, operation := range []string{"generate", "eligibility", "assist"} {
		for _, tc := range []struct{ name, body string }{
			{"business", `{"code":123,"msg":"fixture-private-share","result":{}}`},
			{"malformed", `fixture-private-share not json`},
			{"invalid-result", `{"code":0,"result":"fixture-private-share"}`},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				calls := 0
				api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					return makewishNonexchangeReply(req, 200, tc.body), nil
				}))))
				err := makewishShareOperation(api, operation, "fixture-private-share")
				if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private-share") || strings.Contains(err.Error(), "shareCode=") {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			})
		}
	}
	api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
		return makewishNonexchangeReply(req, 200, `{"code":0,"result":{"assistStatus":"fixture-private-share"}}`), nil
	}))))
	if err := api.MakeWishAssist("fixture-private-share"); err == nil || strings.Contains(err.Error(), "fixture-private-share") {
		t.Fatalf("unsafe assist status: %v", err)
	}
}

func TestMakeWishShareEligibilityDoesNotExposeInviteURLOrFollowRedirects(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		calls := 0
		api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if canceled {
				response := makewishNonexchangeReply(req, 200, "")
				response.Body = io.NopCloser(iotest.ErrReader(context.Canceled))
				return response, nil
			}
			response := makewishNonexchangeReply(req, 307, `{"code":0}`)
			response.Header.Set("Location", "https://share.fixture.invalid/?shareCode=fixture-private-share")
			return response, nil
		}))))
		_, err := api.MakeWishCanAssist("fixture-private-share")
		if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private-share") || strings.Contains(err.Error(), "shareCode=") {
			t.Fatalf("canceled=%v calls=%d err=%v", canceled, calls, err)
		}
		if canceled && !errors.Is(err, context.Canceled) {
			t.Fatalf("share eligibility cancellation was lost: %v", err)
		}
	}
}

func TestMakeWishShareMutationsDoNotReplayUnknownOutcomesOrRedirects(t *testing.T) {
	for _, operation := range []string{"generate", "assist"} {
		for _, outcome := range []string{"transport", "http-failure", "redirect", "canceled"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				calls := 0
				api := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					switch outcome {
					case "transport":
						return nil, errors.New("fixture-private-share connection lost")
					case "canceled":
						return nil, context.Canceled
					case "redirect":
						response := makewishNonexchangeReply(req, 307, `{"code":0}`)
						response.Header.Set("Location", "https://share.fixture.invalid/?shareCode=fixture-private-share")
						return response, nil
					default:
						return makewishNonexchangeReply(req, 503, "fixture-private-share"), nil
					}
				}))))
				err := makewishShareOperation(api, operation, "fixture-private-share")
				if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private-share") || strings.Contains(err.Error(), "shareCode=") {
					t.Fatalf("unknown share write was replayed or leaked: calls=%d err=%v", calls, err)
				}
				if outcome == "canceled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("share cancellation was lost: %v", err)
				}
			})
		}
	}
}
