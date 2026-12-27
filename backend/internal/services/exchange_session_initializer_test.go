package services

import (
	"caiyun/internal/core/exchangebrowser"
	"caiyun/internal/core/shumei"
	"caiyun/internal/models"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const exchangeSyntheticTemplate = `{"smid":"fixture-local-id","tn":"fixture-checksum","opaque":"synthetic-only"}`

type exchangeInitTransport func(*http.Request) (*http.Response, error)

func (f exchangeInitTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func exchangeInitResponse(r *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func configureExchangeTemplate(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic-template.json")
	if err := os.WriteFile(path, []byte(exchangeSyntheticTemplate), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAIYUN_EXCHANGE_SESSION_MODE", "template")
	t.Setenv("CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE", path)
	return path
}

func TestExchangeSessionProviderSelectionIsExplicitAndFailClosed(t *testing.T) {
	path := configureExchangeTemplate(t)
	for _, tc := range []struct {
		mode, path, want string
		invalid          bool
	}{
		{"", "", "browser", false}, {"auto", "", "browser", false},
		{"auto", path, "template", false}, {"", path, "template", false},
		{"template", path, "template", false}, {" TEMPLATE ", path, "template", false},
		{"browser", "unreadable-private-path", "browser", false},
		{"template", "", "", true}, {"auto", "unreadable-private-path", "", true},
		{"unsupported", path, "", true}, {"template", t.TempDir(), "", true},
	} {
		t.Run(tc.mode+"/"+tc.want, func(t *testing.T) {
			t.Setenv("CAIYUN_EXCHANGE_SESSION_MODE", tc.mode)
			t.Setenv("CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE", tc.path)
			config, err := loadExchangeSessionConfig()
			if tc.invalid {
				if !errors.Is(err, errExchangeSessionConfig) || strings.Contains(err.Error(), "unreadable-private-path") {
					t.Fatal("invalid configuration fell back or disclosed the private path")
				}
				return
			}
			if err != nil || config.mode != tc.want || (tc.want == "template" && string(config.template) != exchangeSyntheticTemplate) || (tc.want == "browser" && len(config.template) != 0) {
				t.Fatal("provider selection did not match its configuration")
			}
		})
	}
}

func TestTemplateExchangeInitializesFreshAccountBoundCookieFreeSession(t *testing.T) {
	configureExchangeTemplate(t)
	jwt := exchangeFixtureJWT("fixture-owner", time.Now().Add(time.Hour).Unix())
	jar, _ := cookiejar.New(nil)
	origin, _ := url.Parse("https://m.mcloud.139.com")
	jar.SetCookies(origin, []*http.Cookie{{Name: "jwtToken", Value: "fixture-old-cookie"}})
	var steps, envelopeData, envelopeEP []string
	client := &http.Client{Jar: jar, Transport: exchangeInitTransport(func(r *http.Request) (*http.Response, error) {
		steps = append(steps, r.URL.Host+r.URL.Path)
		if r.Header.Get("Cookie") != "" {
			t.Error("initialization inherited account cookies")
		}
		switch r.URL.Host {
		case "orches.yun.139.com":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.Header.Get("Authorization") != "Basic fixture-authorization" || body["account"] != "fixture-account" || body["toSourceId"] != "001005" {
				t.Error("fresh SSO is not scoped to this account/source")
			}
			return exchangeInitResponse(r, `{"success":true,"code":"0000","data":{"token":"fixture-new-sso"}}`), nil
		case "m.mcloud.139.com":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/ycloud/auth-service/auth/tyrzLogin" || body["token"] != "fixture-new-sso" || body["sourceId"] != "001005" || r.Header.Get("Authorization") != "" {
				t.Error("initialization reused an already consumed ticket or wrong source")
			}
			data, _ := json.Marshal(map[string]any{"code": 0, "result": map[string]string{"token": jwt}})
			response := exchangeInitResponse(r, string(data))
			response.Header.Set("Set-Cookie", "JSESSIONID=must-not-use; Path=/")
			return response, nil
		case "slw.h5cmpassport.com:9090":
			if r.URL.Path != "/deviceprofile/v4" || r.Header.Get("Authorization") != "" || r.Header.Get("jwtToken") != "" {
				t.Error("device registration used business credentials or another endpoint")
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			envelopeData = append(envelopeData, body["data"].(string))
			envelopeEP = append(envelopeEP, body["ep"].(string))
			return exchangeInitResponse(r, `{"code":1100,"detail":{"deviceId":"fixture-server-device"}}`), nil
		default:
			t.Error("pure initializer contacted an unexpected endpoint")
			return nil, errors.New("unexpected endpoint")
		}
	})}
	stubExchangeBrowser(t, func(ctx context.Context, account *models.ExchangeAccount, credentials *exchangeAuthContext) (exchangebrowser.Session, error) {
		return initializeExchangeSessionWithClient(ctx, account, credentials, client)
	})
	account := &models.ExchangeAccount{Phone: "fixture-account"}
	for range 2 {
		credentials := &exchangeAuthContext{jwtToken: jwt, authorization: "Basic fixture-authorization", ssoToken: "already-consumed-sso"}
		session := newExchangeHTTPSessionContext(context.Background(), account, credentials)
		if session.bootstrapErr != nil || !session.loggedIn || !session.cookieFree || session.client.Jar != nil || session.deviceID != "Bfixture-server-device" || credentials.ssoToken != "" || credentials.jwtToken != jwt || session.userAgent != exchangebrowser.DefaultUserAgent {
			t.Fatalf("pure session did not preserve the isolated tuple: %v", session.bootstrapErr)
		}
	}
	oneRound := []string{"orches.yun.139.com/orchestration/auth-rebuild/token/v1.0/querySpecToken", "m.mcloud.139.com/ycloud/auth-service/auth/tyrzLogin", "slw.h5cmpassport.com:9090/deviceprofile/v4"}
	if !reflect.DeepEqual(steps, append(append([]string{}, oneRound...), oneRound...)) || envelopeData[0] == envelopeData[1] || envelopeEP[0] == envelopeEP[1] {
		t.Fatal("pure session ran an old login/extra request or reused an envelope")
	}
	if cookies := jar.Cookies(origin); len(cookies) != 1 || cookies[0].Value != "fixture-old-cookie" {
		t.Fatal("initializer changed the caller's cookie jar")
	}
}

func TestTemplateExchangeRejectsBadConfigurationBeforeAnyLogin(t *testing.T) {
	path := configureExchangeTemplate(t)
	for _, data := range []string{"{}", `{"smid":"fixture","token":"fixture-private-value"}`, strings.Repeat(" ", shumei.MaxDeviceTemplateBytes+1)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		calls := 0
		client := &http.Client{Transport: exchangeInitTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, errors.New("unexpected network")
		})}
		_, err := initializeExchangeSessionWithClient(context.Background(), &models.ExchangeAccount{Phone: "fixture-account"}, &exchangeAuthContext{authorization: "fixture-authorization"}, client)
		if !errors.Is(err, errExchangeSessionConfig) || calls != 0 || strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("bad local template caused login, a provider fallback, or data disclosure")
		}
	}
}

func TestTemplateExchangeOwnerAndCancellationFailuresStopInitialization(t *testing.T) {
	configureExchangeTemplate(t)
	for _, failure := range []string{"authorization-owner", "jwt-owner", "expired-jwt", "device", "cancel-after-login"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			credentials := &exchangeAuthContext{authorization: "fixture-authorization", jwtToken: exchangeFixtureJWT("fixture-owner", time.Now().Add(time.Hour).Unix())}
			if failure == "authorization-owner" {
				credentials.authorization = base64.StdEncoding.EncodeToString([]byte("android:fixture-other-account:fixture-token"))
			}
			calls := 0
			client := &http.Client{Transport: exchangeInitTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return exchangeInitResponse(r, `{"success":true,"code":"0000","data":{"token":"fixture-sso"}}`), nil
				}
				if calls == 2 {
					owner, expires := "fixture-owner", time.Now().Add(time.Hour).Unix()
					if failure == "jwt-owner" {
						owner = "fixture-other-owner"
					}
					if failure == "expired-jwt" {
						expires = time.Now().Add(-time.Hour).Unix()
					}
					if failure == "cancel-after-login" {
						cancel()
					}
					body, _ := json.Marshal(map[string]any{"code": 0, "result": map[string]string{"token": exchangeFixtureJWT(owner, expires)}})
					return exchangeInitResponse(r, string(body)), nil
				}
				return exchangeInitResponse(r, `{"code":1900,"msg":"fixture-private-device-response"}`), nil
			})}
			previousJWT := credentials.jwtToken
			fresh, err := initializeExchangeSessionWithClient(ctx, &models.ExchangeAccount{Phone: "fixture-account"}, credentials, client)
			wantCalls := 2
			if failure == "authorization-owner" {
				wantCalls = 0
			}
			if failure == "device" {
				wantCalls = 3
			}
			if err == nil || fresh.JWTToken != "" || fresh.DeviceID != "" || calls != wantCalls || credentials.jwtToken != previousJWT || strings.Contains(err.Error(), "fixture-private") {
				t.Fatalf("failed session initialized or disclosed data: calls=%d err=%v", calls, err)
			}
			if failure == "cancel-after-login" && !errors.Is(err, context.Canceled) {
				t.Fatal("initializer lost cancellation")
			}
		})
	}
}
