package services

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"caiyun/internal/models"
)

type stubExchangeTokenProvider struct {
	info *exchangeAuthContext
	err  error
}

func (s stubExchangeTokenProvider) PrepareExchangeAuthorization(context.Context, *models.ExchangeAccount) (*exchangeAuthContext, error) {
	return s.info, s.err
}

func TestExchangeAuthDoesNotFallbackAfterManagedAuthorizationFailure(t *testing.T) {
	account := &models.ExchangeAccount{AccountID: 7, JWTToken: "stale-jwt", Auth: "Basic stale-auth"}
	if _, err := prepareExchangeAuthWithProvider(account, stubExchangeTokenProvider{err: errors.New("refresh failed")}); err == nil {
		t.Fatal("managed authorization failure must stop instead of using stale rule credentials")
	}
	managed := &exchangeAuthContext{authorization: "Basic fresh-auth", ssoToken: "already-consumed"}
	credentials, err := prepareExchangeAuthWithProvider(account, stubExchangeTokenProvider{info: managed})
	if err != nil || credentials.authorization != "Basic fresh-auth" || credentials.jwtToken != "" || credentials.ssoToken != "" || managed.ssoToken != "already-consumed" || credentials == managed {
		t.Fatal("preparation required a legacy JWT/SSO or mutated shared managed credentials")
	}
	for _, info := range []*exchangeAuthContext{nil, {}, {jwtToken: "old-jwt"}} {
		if _, err := prepareExchangeAuthWithProvider(account, stubExchangeTokenProvider{info: info}); err == nil {
			t.Fatal("missing managed authorization fell back to stale rule credentials")
		}
	}
}

func TestUnmanagedExchangeRequiresAuthorizationNotLegacyJWTOrSSO(t *testing.T) {
	for _, account := range []*models.ExchangeAccount{nil, {}, {JWTToken: "old-jwt"}, {AccountID: 7, Auth: "Basic fixture-auth"}} {
		if _, err := prepareExchangeAuthWithProvider(account, nil); err == nil {
			t.Fatal("incomplete account or missing manager was accepted")
		}
	}
	credentials, err := prepareExchangeAuthWithProvider(&models.ExchangeAccount{Auth: "Basic fixture-auth"}, nil)
	if err != nil || credentials.authorization != "Basic fixture-auth" || credentials.jwtToken != "" || credentials.ssoToken != "" {
		t.Fatal("unmanaged preparation required an obsolete login pair")
	}
}

func TestBuildExchangeFailureMessageIncludesCoreFields(t *testing.T) {
	response := map[string]interface{}{
		"msg":        "奖品已兑完",
		"code":       float64(412),
		"resultCode": "SOLD_OUT",
		"traceId":    "trace-123",
	}

	message := buildExchangeFailureMessage(200, response, `{"msg":"奖品已兑完","code":412}`)

	expected := []string{"奖品已兑完", "http_status=200", "code=412", "result_code=SOLD_OUT", "trace_id=trace-123"}
	for _, fragment := range expected {
		if !strings.Contains(message, fragment) {
			t.Fatalf("expected %q in message %q", fragment, message)
		}
	}
}

func TestSummarizeExchangeBodyCompactsWhitespaceAndTruncates(t *testing.T) {
	body := strings.Repeat("a ", 120)
	summary := summarizeExchangeBody("\n  " + body + "  \n")

	if strings.Contains(summary, "\n") {
		t.Fatalf("expected compact summary, got %q", summary)
	}
	if len(summary) > 183 {
		t.Fatalf("expected truncated summary, got len=%d", len(summary))
	}
	if !strings.HasSuffix(summary, "...") {
		t.Fatalf("expected truncated summary to end with ellipsis, got %q", summary)
	}
}

func TestBuildExchangeV3RequestMatchesCapturedContract(t *testing.T) {
	req, err := buildExchangeV3Request(context.Background(), "12345", 327, "fixture-device")
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "POST" || req.URL.Host != "m.mcloud.139.com" || req.URL.Path != "/ycloud/signin/page/exchangeV3" || req.URL.RawQuery != "" {
		t.Fatalf("unexpected exchange request: %s %s", req.Method, req.URL)
	}
	var body map[string]interface{}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["prizeId"] != float64(12345) || body["client"] != "app" || body["puzzleOffset"] != float64(327) || body["clientVersion"] != "13.4.3" || body["smsCode"] != "" || body["deviceId"] != "fixture-device" {
		t.Fatalf("unexpected exchange body: %+v", body)
	}
}

func TestExchangeUserDomainIDParsesJWTSubString(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"{\"userDomainId\":\"domain-123\"}"}`))
	token := "e30." + payload + ".sig"

	if got := exchangeUserDomainID(token); got != "domain-123" {
		t.Fatalf("exchangeUserDomainID() = %q, want domain-123", got)
	}
}

func TestDecodeExchangeSlideResponseAcceptsStringDimensions(t *testing.T) {
	payload, err := decodeExchangeSlideResponse([]byte(`{
		"code": 0,
		"msg": "success",
		"result": {
			"puzzle": "puzzle-base64",
			"picture": "picture-base64",
			"picWidth": "680",
			"picHeight": "400",
			"puzzleWidth": "96"
		}
	}`))
	if err != nil {
		t.Fatalf("decodeExchangeSlideResponse returned error: %v", err)
	}
	if payload.picWidth != 680 || payload.picHeight != 400 || payload.puzzleWidth != 96 {
		t.Fatalf("unexpected dimensions: picWidth=%d picHeight=%d puzzleWidth=%d", payload.picWidth, payload.picHeight, payload.puzzleWidth)
	}
}
