package shumei

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// Entirely synthetic, already prepared field data. Never load a private device
// template, a capture, or an account file from tests.
const syntheticDeviceTemplate = `{"smid":"fixture-old-local-id","tn":"fixture-checksum-kept-verbatim","opaque":"fixture-sdk-field","number":9007199254740993,"nested":{"flags":[true,false]},"empty":"","unicode":"合成<&>"}`

func TestTemplateProfilePreservesPreparedFieldsWithoutSecondObfuscation(t *testing.T) {
	const uid, smid = "fixture-session-uid", "fixture-fresh-local-id"
	template := []byte(syntheticDeviceTemplate)
	original := append([]byte(nil), template...)
	payload, err := templateDeviceProfile(template, uid, smid)
	if err != nil {
		t.Fatal(err)
	}
	var request deviceProfileRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		t.Fatal(err)
	}
	if request.AppID != appID || request.Organization != organization || request.OS != "web" || request.Encode != 5 || request.Compress != 2 {
		t.Fatal("template request changed the supplied protocol envelope")
	}
	ep, err := base64.StdEncoding.DecodeString(request.EP)
	if err != nil || len(ep) != 128 {
		t.Fatal("template request is missing its standard public-key envelope")
	}
	got := decodeSDKData(t, request.Data, uid)
	var want map[string]any
	_ = json.Unmarshal(original, &want)
	want["smid"] = smid
	if !reflect.DeepEqual(got, want) || string(template) != string(original) {
		t.Fatal("template fields were transformed again or input was mutated")
	}
	// The round-trip helper uses float64; additionally inspect the raw JSON
	// before packing so large supplied SDK numbers cannot be rounded there.
	fields, err := decodeDeviceTemplate(template)
	if err != nil || string(fields["number"]) != "9007199254740993" {
		t.Fatal("template parsing rounded a supplied number")
	}
}

func TestDeviceTemplateValidationRejectsMalformedOrCredentialFiles(t *testing.T) {
	for name, data := range map[string]string{
		"empty": "", "null": "null", "array": "[]", "empty-object": "{}",
		"missing-smid": `{"other":1}`, "null-smid": `{"smid":null}`,
		"numeric-smid": `{"smid":123}`, "truncated": `{"smid":"fixture"`,
		"second-object": syntheticDeviceTemplate + " {}", "oversized": strings.Repeat(" ", MaxDeviceTemplateBytes+1),
		"authorization": `{"smid":"fixture","Authorization":"fixture-secret"}`,
		"account-file":  `{"smid":"fixture","phone":"fixture-phone"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateDeviceTemplate([]byte(data)); !errors.Is(err, ErrDeviceTemplate) || strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("malformed template was accepted or leaked its contents")
			}
		})
	}
	if err := ValidateDeviceTemplate([]byte(syntheticDeviceTemplate)); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateDeviceFetchUsesFreshEnvelopeAndNoCookieJar(t *testing.T) {
	var requests []deviceProfileRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Origin") != "https://m.mcloud.139.com" || r.Referer() != "https://m.mcloud.139.com/" {
			t.Error("profile request used credentials or changed its contract")
		}
		var body deviceProfileRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests = append(requests, body)
		http.SetCookie(w, &http.Cookie{Name: "device-cookie", Value: "must-not-persist", Path: "/"})
		_, _ = io.WriteString(w, `{"code":1100,"detail":{"deviceId":"fixture-issued-id"}}`)
	}))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	origin, _ := url.Parse(server.URL)
	jar.SetCookies(origin, []*http.Cookie{{Name: "fixture-existing-cookie", Value: "keep"}})
	client := &http.Client{Jar: jar}
	for range 2 {
		device, err := FetchDeviceIDWithTemplate(context.Background(), client, server.URL, []byte(syntheticDeviceTemplate))
		if err != nil || device != "Bfixture-issued-id" {
			t.Fatalf("template device failed: %v", err)
		}
	}
	if len(requests) != 2 || requests[0].Data == requests[1].Data || requests[0].EP == requests[1].EP {
		t.Fatal("device initialization reused a previous request envelope")
	}
	cookies := jar.Cookies(origin)
	if client.Jar != jar || len(cookies) != 1 || cookies[0].Name != "fixture-existing-cookie" {
		t.Fatal("template initialization mutated the caller's cookie jar")
	}
}

func TestTemplateDeviceFetchFailureIsBoundedSanitizedAndNotRetried(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"business-failure", 200, `{"code":1900,"msg":"fixture-private-response"}`},
		{"missing-id", 200, `{"code":1100,"detail":{}}`},
		{"invalid-json", 200, "fixture-private-response"},
		{"redirect", 307, `{"code":1100,"detail":{"deviceId":"must-not-accept"}}`},
		{"non-200", 503, `{"code":1100,"detail":{"deviceId":"must-not-accept"}}`},
		{"oversized", 200, strings.Repeat(" ", (1<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			id, err := FetchDeviceIDWithTemplate(context.Background(), server.Client(), server.URL, []byte(syntheticDeviceTemplate))
			if err == nil || id != "" || calls != 1 || strings.Contains(err.Error(), "fixture-private") {
				t.Fatal("failed device request retried, leaked data, or returned an ID")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchDeviceIDWithTemplate(ctx, nil, "", []byte(syntheticDeviceTemplate)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled device initialization lost its cancellation cause")
	}
}
