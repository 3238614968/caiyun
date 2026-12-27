package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const exchangeIssuedFixture = `{"success":true,"code":"0000","data":{"token":"fixture-fresh-sso"}}`

func TestExchangeLoginUsesCookieFree001005Contract(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	origin, _ := url.Parse("https://m.mcloud.139.com")
	jar.SetCookies(origin, []*http.Cookie{{Name: "jwtToken", Value: "fixture-stale-jwt"}})
	var steps, requestIDs, nonces []string
	client := &http.Client{Jar: jar, Transport: protocolTransport(func(r *http.Request) (*http.Response, error) {
		steps = append(steps, r.URL.Path)
		if r.Method != http.MethodPost || r.Header.Get("Cookie") != "" || r.Header.Get("appversion") != "" || r.Header.Get("x-requested-with") != "" || r.Header.Get("jwtToken") != "" {
			t.Error("exchange login inherited native headers or cookies")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Host == "orches.yun.139.com" {
			if r.URL.String() != authQuerySpecTokenURL || r.UserAgent() != "okhttp/4.12.0" || r.Header.Get("Authorization") != "Basic fixture-authorization" || !reflect.DeepEqual(body, map[string]any{"account": "fixture-account", "toSourceId": "001005"}) {
				t.Error("SSO issuance changed its source, payload, or scoped authorization")
			}
			return protocolResponse(r, 200, exchangeIssuedFixture), nil
		}
		if r.URL.Host != "m.mcloud.139.com" || r.URL.Path != "/ycloud/auth-service/auth/tyrzLogin" || r.Header.Get("Authorization") != "" || r.UserAgent() != "fixture-desktop-UA" || r.Referer() != "https://m.mcloud.139.com/portal/newsignin/index.html" || r.Header.Get("Origin") != "https://m.mcloud.139.com" || r.Header.Get("Content-Type") != "application/json;charset=UTF-8" {
			t.Error("H5 login used the wrong endpoint, authorization, or desktop context")
		}
		want := map[string]any{"token": "fixture-fresh-sso", "openAccount": float64(0), "marketName": "sign_in_3", "sourceId": "001005"}
		if !reflect.DeepEqual(body, want) {
			t.Error("H5 login did not consume the new 001005 ticket")
		}
		id, ts, nonce := r.Header.Get("x-request-id"), r.Header.Get("x-timestamp"), r.Header.Get("x-nonce")
		stamp, err := strconv.ParseInt(ts, 10, 64)
		if id == "" || nonce == "" || err != nil || time.Since(time.UnixMilli(stamp)).Abs() > time.Minute || r.Header.Get("x-signature") != h5AuthSignature(id, ts, nonce) {
			t.Error("H5 signature is not bound to fresh request fields")
		}
		requestIDs, nonces = append(requestIDs, id), append(nonces, nonce)
		response := protocolResponse(r, 200, `{"code":0,"result":{"token":"fixture-fresh-jwt"}}`)
		response.Header.Set("Set-Cookie", "JSESSIONID=must-not-persist; Path=/; Secure")
		return response, nil
	})}
	for range 2 {
		jwt, err := LoginExchange(context.Background(), client, "basic fixture-authorization", "fixture-account", "fixture-desktop-UA")
		if err != nil || jwt != "fixture-fresh-jwt" {
			t.Fatalf("exchange login failed: %v", err)
		}
	}
	wantSteps := []string{"/orchestration/auth-rebuild/token/v1.0/querySpecToken", "/ycloud/auth-service/auth/tyrzLogin", "/orchestration/auth-rebuild/token/v1.0/querySpecToken", "/ycloud/auth-service/auth/tyrzLogin"}
	if !reflect.DeepEqual(steps, wantSteps) || requestIDs[0] == requestIDs[1] || nonces[0] == nonces[1] {
		t.Fatal("login reused a signed request or performed an extra request")
	}
	if cookies := jar.Cookies(origin); client.Jar != jar || len(cookies) != 1 || cookies[0].Value != "fixture-stale-jwt" {
		t.Fatal("exchange login read or updated the caller's cookie jar")
	}
}

func TestExchangeLoginFailuresNeverReplayTicketOrLeakResponse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		network bool
	}{
		{"missing-code", 200, `{"result":{"token":"fixture-private-jwt"}}`, false},
		{"business-failure", 200, `{"code":9,"msg":"fixture-private-response","result":{"token":"fixture-private-jwt"}}`, false},
		{"missing-token", 200, `{"code":0,"result":{}}`, false},
		{"invalid-json", 200, "fixture-private-response", false},
		{"redirect", 307, `{"code":0,"result":{"token":"fixture-private-jwt"}}`, false},
		{"http-failure", 503, `{"code":0,"result":{"token":"fixture-private-jwt"}}`, false},
		{"oversized", 200, strings.Repeat(" ", (1<<20)+1), false},
		{"network", 0, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: protocolTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return protocolResponse(r, 200, exchangeIssuedFixture), nil
				}
				if tc.network {
					return nil, errors.New("fixture-private-transport?token=fixture-secret")
				}
				response := protocolResponse(r, tc.status, tc.body)
				response.Header.Set("Location", "https://m.mcloud.139.com/forbidden-replay")
				return response, nil
			})}
			jwt, err := LoginExchange(context.Background(), client, "fixture-authorization", "fixture-account", "fixture-UA")
			if err == nil || jwt != "" || calls != 2 || strings.Contains(err.Error(), "fixture-private") || strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("failed login replayed its ticket, accepted a JWT, or leaked private text")
			}
		})
	}
}

func TestExchangeLoginStopsBeforeConsumingInvalidSSO(t *testing.T) {
	for _, body := range []string{
		`{"success":false,"code":"9999","message":"fixture-private-response","data":{"token":"must-not-consume"}}`,
		`{"success":true,"code":"0000","data":{}}`,
		`{"data":{"token":"unconfirmed"}}`,
	} {
		calls := 0
		client := &http.Client{Transport: protocolTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return protocolResponse(r, 200, body), nil
		})}
		jwt, err := LoginExchange(context.Background(), client, "fixture-authorization", "fixture-account", "fixture-UA")
		if jwt != "" || err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("invalid SSO response was consumed or leaked")
		}
	}
}

func TestExchangeLoginPreservesTypedCredentialExpiryWithoutPrivateMessage(t *testing.T) {
	for _, code := range []string{"05050006", "1010010015"} {
		calls := 0
		client := &http.Client{Transport: protocolTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return protocolResponse(r, 200, `{"success":false,"code":"`+code+`","message":"fixture-private-response"}`), nil
		})}
		jwt, err := LoginExchange(context.Background(), client, "fixture-authorization", "fixture-account", "fixture-UA")
		if !errors.Is(err, ErrCredentialExpired) || jwt != "" || calls != 1 || strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("expired credentials were consumed, hidden, or disclosed")
		}
	}
}

func TestExchangeLoginCancellationAndMissingInputsDoNoWork(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: protocolTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected network")
	})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := LoginExchange(ctx, client, "fixture-authorization", "fixture-account", "fixture-UA"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled login lost its cancellation cause")
	}
	for _, values := range [][3]string{{"", "fixture-account", "fixture-UA"}, {"fixture-authorization", "", "fixture-UA"}, {"fixture-authorization", "fixture-account", ""}} {
		if _, err := LoginExchange(context.Background(), client, values[0], values[1], values[2]); err == nil {
			t.Fatal("missing login inputs were accepted")
		}
	}
	if calls != 0 {
		t.Fatal("canceled or incomplete login sent a request")
	}
	ctx, cancel = context.WithCancel(context.Background())
	client.Transport = protocolTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(exchangeIssuedFixture)), Request: r}, nil
	})
	if _, err := LoginExchange(ctx, client, "fixture-authorization", "fixture-account", "fixture-UA"); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("cancellation after issuance still consumed the ticket")
	}
}
