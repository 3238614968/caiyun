package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

const activity26CreationFixturePrompt = "参照国家图书馆的布局，创建原创个人图书馆页面。"

type activity26CreationRoundTrip func(*http.Request) (*http.Response, error)

func (f activity26CreationRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func activity26CreationResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Set-Cookie": {"native=fixture-poison; Path=/"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}
}

func activity26CreationFixture(t *testing.T, handler activity26CreationRoundTrip) *CaiyunAPI {
	t.Helper()
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("android:fixture-account:fixture-token"))
	client := corehttp.NewClient(corehttp.WithTransport(activity26CreationRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "ai.yun.139.com" && request.URL.Host != "ad.mcloud.139.com" {
			t.Fatal("creation followed a redirect or used an unconfirmed provider")
		}
		if request.Header.Get("Authorization") != auth || request.Header.Get("x-yun-client-info") != "6|127.0.0.1|1|13.4.3|fixture-brand|fixture-model|fixture-device|fixture-mac|android 15|fixture-screen" || request.Header.Get("x-yun-uni") != "fixture-user" {
			t.Error("creation lost its current account's scoped Basic/device context")
		}
		for _, name := range []string{"Cookie", "jwtToken", "ssoToken", "activityId"} {
			if request.Header.Get(name) != "" {
				t.Errorf("creation leaked unrelated authentication header %s", name)
			}
		}
		if request.URL.Host == "ai.yun.139.com" && (request.Header.Get("x-yun-api-version") != "v1" || request.Header.Get("x-yun-app-channel") != "101") {
			t.Error("AI creation lost its version/channel contract")
		}
		return handler(request)
	})))
	client.SetAuth(auth)
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-user"}}`))
	client.SetJWTToken("header." + claims + ".signature")
	client.SetSSOToken("fixture-consumed-sso")
	client.SetClientInfo("6|127.0.0.1|1|13.4.3|fixture-brand|fixture-model|fixture-device|fixture-mac|android 15|fixture-screen")
	client.SetUserAgent("fixture-native-agent")
	client.SetCookie("jwtToken", "fixture-private-cookie", "ai.yun.139.com")
	client.SetCookie("cookieTokenKey", "fixture-private-cookie", "ad.mcloud.139.com")
	return NewCaiyunAPI(client)
}

func activity26CreationPayload(t *testing.T, request *http.Request) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(request.Body)
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		t.Fatal("creation did not send a JSON object")
	}
	return payload
}

func activity26CreationAdvertResponse(request *http.Request) *http.Response {
	encoded, _ := json.Marshal(map[string]string{"sendMsg": activity26CreationFixturePrompt})
	body, _ := json.Marshal(map[string]any{"returnCode": "0", "body": map[string]any{"49589": []any{map[string]string{"metadata": string(encoded)}}}})
	return activity26CreationResponse(request, 200, string(body))
}

func TestActivity26CreationVideoUsesOneOriginalSilentConfiguration(t *testing.T) {
	var paths []string
	var estimated map[string]any
	api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.Path)
		payload := activity26CreationPayload(t, request)
		if request.Method != "POST" || request.Header.Get("Accept") != "application/json" || payload["userId"] != "fixture-user" || payload["channelId"] != "100101" {
			t.Error("video request contract changed")
		}
		switch request.URL.Path {
		case "/api/videosec/videocreation/config/get":
			if len(payload) != 2 {
				t.Error("video configuration contains unsourced fields")
			}
			return activity26CreationResponse(request, 200, `{"code":0,"data":{"models":[{"modelCode":"wan3.0-video"}]}}`), nil
		case "/api/videosec/videocreation/task/estimate":
			estimated = payload
			if len(payload) != 9 || payload["generateMode"] != json.Number("2") || payload["modelCode"] != "wan3.0-video" || payload["duration"] != json.Number("5") || payload["quality"] != "720P" || payload["ratio"] != "16:9" || payload["imageFileList"] != nil {
				t.Error("video replaced the source-confirmed low-cost payload")
			}
			prompt, _ := payload["prompt"].(string)
			for _, term := range []string{"原创", "无音轨", "无配乐"} {
				if !strings.Contains(prompt, term) {
					t.Error("video prompt does not require original silent content")
				}
			}
			return activity26CreationResponse(request, 200, `{"code":"0000","data":{"estimatedTokens":"137"}}`), nil
		case "/api/videosec/videocreation/task/create":
			if !reflect.DeepEqual(payload, estimated) {
				t.Error("video created a different model/configuration than estimated")
			}
			return activity26CreationResponse(request, 200, `{"code":0,"data":{"taskId":9007199254740993,"sufficient":true,"userBalance":1234}}`), nil
		default:
			t.Fatal("unexpected video request or second generation")
			return nil, nil
		}
	})
	jwt := api.client.GetJWTToken()
	result, err := api.Activity26CreateVideoContext(nil)
	if err != nil || result == nil || !result.Performed || !strings.Contains(result.Message, "等待活动任务表确认") || len(paths) != 3 || api.client.GetJWTToken() != jwt {
		t.Fatalf("video acceptance/header isolation failed: %v", err)
	}
}

func TestActivity26CreationVideoStopsForUnknownFieldsAndNativeInsufficiency(t *testing.T) {
	for _, test := range []struct {
		name     string
		config   string
		estimate string
		created  string
		calls    int
		unknown  bool
	}{
		{"model-missing", `{"modelCodes":["wan3.0-video"]}`, `{"estimatedTokens":137}`, `{}`, 1, false},
		{"other-model", `{"models":[{"modelCode":"another-model"}]}`, `{"estimatedTokens":137}`, `{}`, 1, false},
		{"duplicate-config-key", `{"modelCode":"wan3.0-video","modelCode":"wan3.0-video"}`, `{"estimatedTokens":137}`, `{}`, 1, false},
		{"price-missing", `{"modelCode":"wan3.0-video"}`, `{}`, `{}`, 2, false},
		{"price-zero", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":0}`, `{}`, 2, false},
		{"price-fractional", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":1.5}`, `{}`, 2, false},
		{"native-insufficient-flag", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":137}`, `{"sufficient":false,"userBalance":0}`, 3, false},
		{"native-insufficient-code", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":137}`, `business-insufficient`, 3, false},
		{"missing-sufficient", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":137}`, `{"taskId":"fixture-task"}`, 3, true},
		{"missing-task", `{"modelCode":"wan3.0-video"}`, `{"estimatedTokens":137}`, `{"sufficient":true}`, 3, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
				calls++
				data := test.created
				switch request.URL.Path {
				case "/api/videosec/videocreation/config/get":
					data = test.config
				case "/api/videosec/videocreation/task/estimate":
					data = test.estimate
				case "/api/videosec/videocreation/task/create":
					if data == "business-insufficient" {
						return activity26CreationResponse(request, 200, `{"code":10000007,"message":"fixture-private-token-response"}`), nil
					}
				default:
					t.Fatal("video used a fallback, quota purchase or unexpected endpoint")
				}
				return activity26CreationResponse(request, 200, `{"code":0,"data":`+data+`}`), nil
			})
			result, err := api.Activity26CreateVideoContext(context.Background())
			if errors.Is(err, ErrActivity26OutcomeUnknown) != test.unknown || calls != test.calls || (result != nil && result.Performed) || (!test.unknown && (err != nil || result == nil)) {
				t.Fatalf("unsafe video continuation: calls=%d err=%v", calls, err)
			}
			if result != nil && strings.Contains(result.Message, "fixture-private") {
				t.Fatal("video leaked upstream response data")
			}
		})
	}
}

func TestActivity26CreationVideoUnknownWriteIsNotRetriedRedirectedOrLeaked(t *testing.T) {
	for _, mode := range []string{"network", "redirect", "http-error", "invalid-json", "missing-code", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			creates := 0
			api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
				switch request.URL.Path {
				case "/api/videosec/videocreation/config/get":
					return activity26CreationResponse(request, 200, `{"code":0,"data":{"modelCode":"wan3.0-video"}}`), nil
				case "/api/videosec/videocreation/task/estimate":
					return activity26CreationResponse(request, 200, `{"code":0,"data":{"estimatedTokens":137}}`), nil
				case "/api/videosec/videocreation/task/create":
					creates++
					switch mode {
					case "network":
						return nil, errors.New("fixture-private-token https://private.invalid/account")
					case "canceled":
						cancel()
						return nil, ctx.Err()
					case "invalid-json":
						return activity26CreationResponse(request, 200, `{fixture-private-token`), nil
					case "missing-code":
						return activity26CreationResponse(request, 200, `{"success":true,"message":"fixture-private-token"}`), nil
					case "http-error":
						return activity26CreationResponse(request, 503, `fixture-private-token`), nil
					default:
						response := activity26CreationResponse(request, 307, `fixture-private-token`)
						response.Header.Set("Location", "https://ai.yun.139.com/never-follow")
						return response, nil
					}
				default:
					t.Fatal("video write was redirected or followed by another operation")
					return nil, nil
				}
			})
			_, err := api.Activity26CreateVideoContext(ctx)
			if !errors.Is(err, ErrActivity26OutcomeUnknown) || creates != 1 || strings.Contains(err.Error(), "fixture-private") || strings.Contains(err.Error(), "https://") {
				t.Fatalf("unknown write was replayed or leaked: creates=%d err=%v", creates, err)
			}
			if mode == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatal("write cancellation was lost")
			}
		})
	}
}

func TestActivity26CreationMClawReusesRuntimeAgentAndAdvertPrompt(t *testing.T) {
	var paths []string
	api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.Path)
		payload := activity26CreationPayload(t, request)
		switch request.URL.Path {
		case "/api/openclaw/list":
			if !reflect.DeepEqual(payload, map[string]any{"userId": "fixture-user", "sourceChannel": "101"}) {
				t.Error("MClaw entitlement query lost the documented fields")
			}
			return activity26CreationResponse(request, 200, `{"code":0,"data":{"rightStatus":1,"openclawId":9007199254740997}}`), nil
		case "/api/adapter/assistant/agent/list":
			if len(payload) != 0 {
				t.Error("MClaw agent list inherited guessed fields")
			}
			return activity26CreationResponse(request, 200, `{"code":0,"data":[{"agentType":"mclaw","openclawId":"9007199254740997","status":1},{"agentType":"other","openclawId":"unrelated"}]}`), nil
		case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
			if !reflect.DeepEqual(payload["adposIdList"], []any{"49589"}) {
				t.Error("MClaw did not request its source-confirmed advert position")
			}
			return activity26CreationAdvertResponse(request), nil
		case "/api/outer/assistant/chat/v2/add":
			if len(payload) != 7 || payload["openclawId"] != json.Number("9007199254740997") || payload["sourceChannel"] != "101" || payload["userId"] != "fixture-user" || request.Header.Get("Accept") != "text/event-stream, application/json" {
				t.Error("MClaw replaced or rounded the runtime agent ID/chat contract")
			}
			input, _ := payload["dialogueInput"].(map[string]any)
			if input["dialogue"] != activity26CreationFixturePrompt || !strings.Contains(input["prompt"].(string), "不添加或嵌入音乐") {
				t.Error("MClaw did not use the authenticated library prompt with silent content requirements")
			}
			return activity26CreationResponse(request, 200, "data: {\"code\":\"0000\",\"data\":{}}\n\ndata: [DONE]\n\n"), nil
		default:
			t.Fatal("MClaw created a duplicate agent or used another provider")
			return nil, nil
		}
	})
	result, err := api.Activity26MClawContext(context.Background())
	if err != nil || result == nil || !result.Performed || len(paths) != 4 || !strings.Contains(result.Message, "等待活动任务表确认") || strings.Contains(result.Message, "9007199254740997") {
		t.Fatalf("MClaw reuse failed: %v", err)
	}
}

func TestActivity26CreationMClawCreatesOnlyForExplicitEmptyList(t *testing.T) {
	for _, mode := range []string{"created", "no-apikey", "unknown-order", "missing-id", "unknown-chat"} {
		t.Run(mode, func(t *testing.T) {
			creates, chats := 0, 0
			api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
				switch request.URL.Path {
				case "/api/openclaw/list":
					return activity26CreationResponse(request, 200, `{"code":0,"data":{"rightStatus":"1"}}`), nil
				case "/api/adapter/assistant/agent/list":
					return activity26CreationResponse(request, 200, `{"code":0,"data":[]}`), nil
				case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
					return activity26CreationAdvertResponse(request), nil
				case "/api/adapter/agent/order/create":
					creates++
					payload := activity26CreationPayload(t, request)
					if len(payload) != 8 || payload["userId"] != "fixture-user" || payload["sourceChannel"] != "101" || payload["agentType"] != "mclaw" || payload["avatarType"] != "preset" || payload["avatarId"] != "ref_1_openclaw" || payload["modelType"] != "recommended" || payload["modelId"] != "blian_qwen38_max" {
						t.Error("MClaw creation contains unsourced parameters")
					}
					if mode == "unknown-order" {
						return nil, errors.New("fixture-private-token-order")
					}
					if mode == "no-apikey" {
						return activity26CreationResponse(request, 200, `{"code":0,"data":{"status":3,"message":"用户没有虚拟APIKEY","private":"fixture-private-token-order"}}`), nil
					}
					if mode == "missing-id" {
						return activity26CreationResponse(request, 200, `{"code":0,"data":{"status":1}}`), nil
					}
					return activity26CreationResponse(request, 200, `{"code":0,"data":{"status":1,"openclawId":"runtime-created-agent"}}`), nil
				case "/api/outer/assistant/chat/v2/add":
					chats++
					if activity26CreationPayload(t, request)["openclawId"] != "runtime-created-agent" {
						t.Error("MClaw did not use the runtime creation result")
					}
					if mode == "unknown-chat" {
						return activity26CreationResponse(request, 200, "data: {\"success\":true,\"private\":\"fixture-private-token-chat\"}\n\n"), nil
					}
					return activity26CreationResponse(request, 200, `{"code":"0000","data":{}}`), nil
				default:
					t.Fatal("MClaw retried, bought rights or used an alternate provider")
					return nil, nil
				}
			})
			result, err := api.Activity26MClawContext(context.Background())
			unknown := mode == "unknown-order" || mode == "missing-id" || mode == "unknown-chat"
			if creates != 1 || errors.Is(err, ErrActivity26OutcomeUnknown) != unknown || (!unknown && err != nil) || (mode == "created" && (result == nil || !result.Performed || chats != 1)) || (mode != "created" && result != nil && result.Performed) {
				t.Fatalf("MClaw unsafe creation: creates=%d chats=%d err=%v", creates, chats, err)
			}
			if (mode == "unknown-order" || mode == "no-apikey" || mode == "missing-id") && chats != 0 {
				t.Fatal("MClaw continued after unavailable/unknown creation")
			}
			if mode == "no-apikey" && (result == nil || !strings.Contains(result.Message, "虚拟APIKEY") || strings.Contains(result.Message, "fixture-private")) {
				t.Fatal("MClaw lost its static APIKEY reason or echoed the raw response")
			}
		})
	}
}

func TestActivity26CreationMClawDoesNotGuessEntitlementsAgentsOrPrompts(t *testing.T) {
	for _, test := range []struct {
		name        string
		entitlement string
		agents      string
		advert      string
		calls       int
	}{
		{"no-right", `{"rightStatus":0}`, `[]`, ``, 1},
		{"unknown-right", `{"rightStatus":true}`, `[]`, ``, 1},
		{"conflicting-right", `{"rightStatus":1,"nested":{"rightStatus":0}}`, `[]`, ``, 1},
		{"unknown-list", `{"rightStatus":1}`, `{}`, ``, 2},
		{"unknown-empty-list-shape", `{"rightStatus":1}`, `{"list":[]}`, ``, 2},
		{"missing-runtime-id", `{"rightStatus":1}`, `[{"agentType":"mclaw","agentId":"not-openclaw"}]`, ``, 2},
		{"conflicting-runtime-id", `{"rightStatus":1,"openclawId":"runtime-one"}`, `[{"agentType":"mclaw","openclawId":"runtime-two"}]`, ``, 2},
		{"invalid-runtime-id", `{"rightStatus":1}`, `[{"openclawId":{}}]`, ``, 2},
		{"duplicate-runtime-id-key", `{"rightStatus":1}`, `[{"openclawId":"runtime-one","openclawId":"runtime-one"}]`, ``, 2},
		{"unavailable-agent", `{"rightStatus":1}`, `[{"agentType":"mclaw","openclawId":"runtime-one","status":3}]`, ``, 2},
		{"missing-prompt", `{"rightStatus":1}`, `[]`, `[{}]`, 3},
		{"conflicting-prompt", `{"rightStatus":1}`, `[]`, `[{"sendMsg":"创建图书馆页面A"},{"sendMsg":"创建图书馆页面B"}]`, 3},
		{"unrelated-prompt", `{"rightStatus":1}`, `[]`, `[{"sendMsg":"创建别的内容"}]`, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := activity26CreationFixture(t, func(request *http.Request) (*http.Response, error) {
				calls++
				switch request.URL.Path {
				case "/api/openclaw/list":
					return activity26CreationResponse(request, 200, `{"code":0,"data":`+test.entitlement+`}`), nil
				case "/api/adapter/assistant/agent/list":
					return activity26CreationResponse(request, 200, `{"code":0,"data":`+test.agents+`}`), nil
				case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
					return activity26CreationResponse(request, 200, `{"returnCode":"0","body":{"49589":`+test.advert+`}}`), nil
				default:
					t.Fatal("MClaw made a speculative write")
					return nil, nil
				}
			})
			result, err := api.Activity26MClawContext(context.Background())
			if err != nil || result == nil || result.Performed || calls != test.calls || result.Message == "" {
				t.Fatalf("MClaw did not retain a bounded pending reason: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestActivity26CreationCancellationAndMissingIdentityStopBeforeNetwork(t *testing.T) {
	calls := 0
	api := activity26CreationFixture(t, func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("unexpected network") })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, action := range []func(context.Context) (*Activity26ActionResult, error){api.Activity26CreateVideoContext, api.Activity26MClawContext} {
		if _, err := action(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal("creation lost preflight cancellation")
		}
	}
	empty := NewCaiyunAPI(corehttp.NewClient(corehttp.WithTransport(activity26CreationRoundTrip(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("unexpected network") }))))
	for _, candidate := range []*CaiyunAPI{nil, empty} {
		if _, err := candidate.Activity26CreateVideoContext(nil); err == nil {
			t.Fatal("video accepted missing client identity")
		}
		if _, err := candidate.Activity26MClawContext(nil); err == nil {
			t.Fatal("MClaw accepted missing client identity")
		}
	}
	if calls != 0 {
		t.Fatal("canceled or invalid creation reached the transport")
	}
}

func TestActivity26CreationMClawChatStrictCodesAndBoundedResponses(t *testing.T) {
	for _, body := range []string{`{"code":0}`, `{"code":"0000"}`, "data: {\"code\":\"0000\"}\n\ndata: [DONE]\n\n"} {
		if err := activity26MClawChatAccepted(body); err != nil {
			t.Fatalf("documented successful acknowledgement rejected: %v", err)
		}
	}
	for _, body := range []string{
		`{"success":true}`, `{"code":"00"}`, `{"code":false}`, `{"code":0,"code":0}`, "data: [DONE]\n\n", "data: {broken}\n\n",
		"data: {\"code\":\"0000\"}\n\ndata: {\"code\":\"4001\",\"message\":\"fixture-private\"}\n\n",
		strings.Repeat("x", activity26CreationDataLimit+1),
	} {
		if err := activity26MClawChatAccepted(body); !errors.Is(err, ErrActivity26OutcomeUnknown) || strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("MClaw accepted uncertain/malformed chat or leaked its response")
		}
	}
	for _, raw := range []string{strings.Repeat("[", 14) + "0" + strings.Repeat("]", 14), `{"openclawId":"a","openclawId":"b"}`, strings.Repeat("x", activity26CreationDataLimit+1)} {
		if _, valid := activity26CreationJSON([]byte(raw)); valid {
			t.Fatal("creation accepted an oversized, ambiguous or deeply nested structure")
		}
	}
}
