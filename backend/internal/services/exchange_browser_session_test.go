package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"caiyun/internal/core/exchangebrowser"
	"caiyun/internal/models"
)

func exchangeFixtureJWT(domain string, expires int64) string {
	payload, _ := json.Marshal(map[string]any{"sub": map[string]string{"userDomainId": domain}, "exp": expires})
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".fixture-signature"
}

func stubExchangeBrowser(t *testing.T, mint func(context.Context, *models.ExchangeAccount, *exchangeAuthContext) (exchangebrowser.Session, error)) {
	t.Helper()
	previous := initializeExchangeUpstreamSession
	initializeExchangeUpstreamSession = mint
	t.Cleanup(func() { initializeExchangeUpstreamSession = previous })
}

func TestBrowserExchangeRequiresCompleteAccountBoundTuple(t *testing.T) {
	jwt := exchangeFixtureJWT("owner-one", time.Now().Add(time.Hour).Unix())
	for _, field := range []string{"complete", "missing-jwt", "missing-device", "missing-ua", "other-owner", "expired"} {
		t.Run(field, func(t *testing.T) {
			stubExchangeBrowser(t, func(context.Context, *models.ExchangeAccount, *exchangeAuthContext) (exchangebrowser.Session, error) {
				result := exchangebrowser.Session{JWTToken: jwt, DeviceID: "SDK-value-without-rewriting", UserAgent: exchangebrowser.DefaultUserAgent}
				switch field {
				case "missing-jwt":
					result.JWTToken = ""
				case "missing-device":
					result.DeviceID = ""
				case "missing-ua":
					result.UserAgent = ""
				case "other-owner":
					result.JWTToken = exchangeFixtureJWT("owner-two", time.Now().Add(time.Hour).Unix())
				case "expired":
					result.JWTToken = exchangeFixtureJWT("owner-one", time.Now().Add(-time.Hour).Unix())
				}
				return result, nil
			})
			auth := &exchangeAuthContext{jwtToken: jwt, ssoToken: "already-consumed-ticket"}
			session := newExchangeHTTPSessionContext(context.Background(), nil, auth)
			if field == "complete" {
				if !session.loggedIn || session.bootstrapErr != nil || session.deviceID != "SDK-value-without-rewriting" || auth.ssoToken != "" || session.client.Jar != nil || !session.cookieFree {
					t.Fatal("browser tuple was altered, incomplete, or attached to a cookie jar")
				}
			} else if session.bootstrapErr == nil || session.loggedIn || session.deviceID != "" || auth.jwtToken != jwt {
				t.Fatal("invalid browser tuple replaced current account authentication")
			}
		})
	}
}

func TestBrowserExchangeCancellationDoesNotInitializeOrSubmit(t *testing.T) {
	calls := 0
	stubExchangeBrowser(t, func(context.Context, *models.ExchangeAccount, *exchangeAuthContext) (exchangebrowser.Session, error) {
		calls++
		return exchangebrowser.Session{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	session := newExchangeHTTPSessionContext(ctx, nil, &exchangeAuthContext{jwtToken: "fixture-jwt"})
	if calls != 0 || !errors.Is(session.bootstrapErr, context.Canceled) || session.loggedIn {
		t.Fatal("canceled initialization performed work or lost its cancellation cause")
	}
}

func TestBrowserMintedExchangeUsesCookieFreeSplitContract(t *testing.T) {
	for _, response := range []struct {
		name    string
		status  int
		body    string
		outcome models.ExchangeOutcome
	}{
		{"code-without-English-message", 200, `{"code":0,"result":{"oid":"fixture-order","prizeId":12345,"prizeName":"fixture prize"}}`, models.ExchangeOutcomeAccepted},
		{"Chinese-success", 200, `{"code":0,"msg":"兑换成功","result":{"oid":"fixture-order","prizeId":12345}}`, models.ExchangeOutcomeAccepted},
		{"614-does-not-remint-or-repeat", 200, `{"code":614,"msg":"锁定失败"}`, models.ExchangeOutcomeRejected},
		{"ambiguous-server-response", 503, `{"code":0,"result":{"oid":"fixture-order"}}`, models.ExchangeOutcomeUnknown},
		{"redirect-must-not-replay", 307, `{"code":0,"result":{"oid":"fixture-order"}}`, models.ExchangeOutcomeUnknown},
		{"missing-receipt-still-unknown", 200, `{"code":0,"msg":"success","result":{}}`, models.ExchangeOutcomeUnknown},
		{"rejection-text-without-code-still-unknown", 200, `{"msg":"sold out"}`, models.ExchangeOutcomeUnknown},
	} {
		t.Run(response.name, func(t *testing.T) {
			jwt := exchangeFixtureJWT("fixture-owner", time.Now().Add(time.Hour).Unix())
			mints, guards, submissions := 0, 0, 0
			stubExchangeBrowser(t, func(context.Context, *models.ExchangeAccount, *exchangeAuthContext) (exchangebrowser.Session, error) {
				mints++
				return exchangebrowser.Session{JWTToken: jwt, DeviceID: "Bbrowser-device", UserAgent: exchangebrowser.DefaultUserAgent}, nil
			})
			var steps []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/sms/solve" {
					_, _ = io.WriteString(w, `{"code":0,"data":{"offset":18,"confidence":0.99,"method":"fixture"}}`)
					return
				}
				steps = append(steps, r.URL.Path)
				for _, header := range []string{"Cookie", "Authorization", "isDeviceId", "appversion", "x-requested-with", "x-yun-tid"} {
					if r.Header.Get(header) != "" {
						t.Errorf("cookie-free business request leaked header %s", header)
					}
				}
				if r.Method != "POST" || r.Header.Get("jwtToken") != jwt || r.Header.Get("activityId") != "sign_in_3" || r.UserAgent() != exchangebrowser.DefaultUserAgent || r.Referer() != exchangeBusinessReferer || r.Header.Get("Content-Type") != "application/json;charset=UTF-8" {
					t.Error("business request did not match the split client headers")
				}
				switch r.URL.Path {
				case "/ycloud/auth-service/slide/getSlide":
					body, _ := io.ReadAll(r.Body)
					if string(body) != "{}" {
						t.Error("getSlide did not use an empty JSON object")
					}
					http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "must-not-be-used", Path: "/"})
					w.Header().Set("x-yun-tid", "response-trace-only")
					_, _ = io.WriteString(w, `{"code":0,"result":{"picture":"fixture-background","puzzle":"fixture-piece","picWidth":680,"puzzleWidth":96}}`)
				case "/ycloud/signin/page/exchangeV3":
					submissions++
					if guards != 1 {
						t.Error("POST preceded its durable submission boundary")
					}
					var payload map[string]any
					_ = json.NewDecoder(r.Body).Decode(&payload)
					want := map[string]any{"prizeId": float64(12345), "client": "app", "clientVersion": "13.4.3", "puzzleOffset": float64(18), "smsCode": "", "deviceId": "Bbrowser-device"}
					if !reflect.DeepEqual(payload, want) {
						t.Errorf("unexpected exchange payload: %v", payload)
					}
					if response.status == http.StatusTemporaryRedirect {
						w.Header().Set("Location", "/forbidden-replay")
					}
					w.WriteHeader(response.status)
					_, _ = io.WriteString(w, response.body)
				default:
					t.Errorf("split flow called an unexpected endpoint: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			t.Setenv("CAIYUN_EXCHANGE_SLIDE_SOLVER", "remote")
			t.Setenv("CAIYUN_SMS_API_BASE_URL", server.URL)
			auth := &exchangeAuthContext{jwtToken: jwt, ssoToken: "consumed", authorization: "Basic fixture"}
			session := newExchangeHTTPSessionContext(context.Background(), nil, auth)
			target, _ := url.Parse(server.URL)
			session.client.Transport = &exchangeRewriteRoundTripper{base: http.DefaultTransport, targetURL: target}
			// Defend against an accidentally attached old cache jar, too.
			jar, _ := cookiejar.New(nil)
			origin, _ := url.Parse("https://m.mcloud.139.com")
			jar.SetCookies(origin, []*http.Cookie{{Name: "JSESSIONID", Value: "old-session"}})
			session.client.Jar = jar
			prepared := &exchangePreparedSession{auth: auth, http: session}
			result, _, err := runExchangeWithRetries(context.Background(), 3, nil, func() exchangeAttemptResult {
				return performExchangePreparedContext(context.Background(), nil, "12345", nil, prepared, func(context.Context) error { guards++; return nil })
			})
			if err != nil || result.outcome != response.outcome || mints != 1 || guards != 1 || submissions != 1 {
				t.Fatalf("mints=%d guards=%d submissions=%d result=%+v err=%v", mints, guards, submissions, result, err)
			}
			if !reflect.DeepEqual(steps, []string{"/ycloud/auth-service/slide/getSlide", "/ycloud/signin/page/exchangeV3"}) {
				t.Fatalf("split request order changed: %v", steps)
			}
			if strings.Contains(response.body, `"code":614`) && (session.loggedIn || session.bootstrapErr == nil) {
				t.Fatal("614 did not invalidate the current tuple")
			}
		})
	}
}

func TestBrowserSplitBuiltinUsesOriginalPixelsNotLegacyCanvasOrMetadata(t *testing.T) {
	const width, height, offset, content, left = 101, 25, 41, 17, 7
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	puzzle := image.NewNRGBA(image.Rect(0, 0, left+content+4, height))
	rng := rand.New(rand.NewSource(1343))
	for y := range height {
		for x := range width {
			picture.SetNRGBA(x, y, color.NRGBA{R: uint8(rng.Intn(256)), G: uint8(rng.Intn(256)), B: uint8(rng.Intn(256)), A: 255})
		}
		for x := range content {
			puzzle.SetNRGBA(left+x, y, picture.NRGBAAt(offset+x, y))
		}
	}
	encode := func(img image.Image) string {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, img); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(buffer.Bytes())
	}
	pictureData, puzzleData := encode(picture), encode(puzzle)
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/ycloud/auth-service/slide/getSlide":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "result": map[string]any{
				"picture": pictureData, "puzzle": puzzleData, "picWidth": 680, "puzzleWidth": 96,
			}})
		case "/ycloud/signin/page/exchangeV3":
			posts++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["puzzleOffset"] != float64(offset) {
				t.Errorf("coordinate was scaled or shifted by transparent padding: %v", body["puzzleOffset"])
			}
			_, _ = io.WriteString(w, `{"code":0,"result":{"oid":"fixture-original-pixels","prizeId":12345}}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	t.Setenv("CAIYUN_EXCHANGE_SLIDE_SOLVER", "builtin")
	target, _ := url.Parse(server.URL)
	session := &exchangeHTTPSession{client: &http.Client{Transport: &exchangeRewriteRoundTripper{base: http.DefaultTransport, targetURL: target}},
		cookieFree: true, loggedIn: true, deviceID: "fixture-device", userAgent: exchangebrowser.DefaultUserAgent}
	result := executeExchangeOnce("12345", &exchangeAuthContext{jwtToken: "fixture-jwt"}, session)
	if result.outcome != models.ExchangeOutcomeAccepted || posts != 1 || !strings.Contains(result.message, "原图梯度NCC") {
		t.Fatalf("posts=%d result=%+v", posts, result)
	}
}

func TestCookieFreeWarmCloneCannotRestoreBrowserCookies(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	original := &exchangePreparedSession{auth: &exchangeAuthContext{jwtToken: "fixture"}, http: &exchangeHTTPSession{
		client: &http.Client{Jar: jar}, cookieFree: true, loggedIn: true, deviceID: "SDK-original",
	}}
	clone := cloneExchangeWarmSession(original)
	if clone.http.client.Jar != nil || !clone.http.cookieFree || clone.http.deviceID != "SDK-original" || clone.http == original.http || clone.auth == original.auth {
		t.Fatal("warm cloning restored cookies or shared mutable authentication")
	}
}

func TestExchangeWarmupUsesManagedAuthorizationWithoutLegacyJWT(t *testing.T) {
	t.Setenv("CAIYUN_EXCHANGE_SESSION_MODE", "browser")
	jwt := exchangeFixtureJWT("warm-owner", time.Now().Add(time.Hour).Unix())
	const authorization = "Basic warm-fixture"
	mints := 0
	stubExchangeBrowser(t, func(_ context.Context, _ *models.ExchangeAccount, credentials *exchangeAuthContext) (exchangebrowser.Session, error) {
		mints++
		if credentials.authorization != authorization || credentials.jwtToken != "" || credentials.ssoToken != "" {
			t.Error("warmup used stale rule credentials or required a legacy JWT/SSO")
		}
		return exchangebrowser.Session{JWTToken: jwt, DeviceID: "warm-sdk-device", UserAgent: exchangebrowser.DefaultUserAgent}, nil
	})
	manager := newExchangeCredentialManagerFixture(t, func() *models.Account {
		return &models.Account{ID: 1, Auth: authorization, IsActive: true, ExpireAt: time.Now().Add(30 * 24 * time.Hour).UnixMilli()}
	})
	scheduler := &ExchangeScheduler{tokenMgr: manager}
	task := &models.ExchangeTask{ID: 1, ExchangeAccount: models.ExchangeAccount{ID: 1, AccountID: 1, Auth: "Basic stale-rule",
		Account: models.Account{ID: 1, Auth: authorization, IsActive: true}}}
	ready := scheduler.preheatAccountsForTasks("08:00", []*models.ExchangeTask{task})
	prepared := scheduler.takeWarmSession(1, 1, authorization)
	if !ready[1] || mints != 1 || prepared.http == nil || !prepared.http.cookieFree || prepared.http.client.Jar != nil {
		t.Fatal("warmup failed to retain the bound cookie-free browser tuple")
	}
}

func TestExchangeResponseCodeRejectsMissingOrMalformedValues(t *testing.T) {
	for _, value := range []any{nil, false, true, "", "0.1", json.Number("0.1"), map[string]any{}, []any{0}} {
		if code, ok := exchangeResponseCode(value); ok {
			t.Errorf("accepted malformed business code %v as %q", value, code)
		}
	}
	for _, value := range []any{json.Number("0"), "0", json.Number("614"), "614"} {
		if code, ok := exchangeResponseCode(value); !ok || code != fmt.Sprint(value) {
			t.Errorf("lost valid code %v", value)
		}
	}
}
