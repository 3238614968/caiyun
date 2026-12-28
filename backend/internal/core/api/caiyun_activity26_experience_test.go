package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	corehttp "caiyun/internal/core/http"
)

func activity26ExperienceClient(transport http.RoundTripper) *corehttp.Client {
	client := corehttp.NewClient(corehttp.WithTransport(transport))
	client.SetAuth("Basic fixture-native-auth")
	client.SetUserAgent("fixture-device-user-agent")
	client.SetClientInfo("1||1|13.4.3|fixture-brand|fixture-model|fixture-device-id||android 15|1080X1920|zh||||032|0|")
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-current-user"}}`))
	client.SetJWTToken("fixture." + claims + ".signature")
	client.SetCookie("sensitive-fixture-cookie", "must-not-leak", "ai.yun.139.com")
	client.SetCookie("sensitive-fixture-cookie", "must-not-leak", "ad.mcloud.139.com")
	return client
}

func activity26AssertExperienceHeaders(t *testing.T, r *http.Request, channel, version string) {
	t.Helper()
	if r.Header.Get("Authorization") != "Basic fixture-native-auth" || r.Header.Get("x-yun-uni") != "fixture-current-user" || r.Header.Get("x-yun-app-channel") != channel || r.Header.Get("x-yun-api-version") != version {
		t.Error("native authorization, runtime user or protocol channel/version changed")
	}
	if r.Header.Get("x-yun-client-info") != "1||1|13.4.3|fixture-brand|fixture-model|fixture-device-id||android 15|1080X1920|zh||||032|0|" || r.Header.Get("x-DeviceInfo") != r.Header.Get("x-yun-client-info") {
		t.Error("runtime native device metadata was replaced")
	}
	for _, name := range []string{"Cookie", "jwtToken", "deviceId", "isDeviceId"} {
		if r.Header.Get(name) != "" {
			t.Errorf("native request inherited %s", name)
		}
	}
}

func activity26ExperiencePayload(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var payload map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestActivity26ExperienceAdSignatureMatchesSuppliedFormat(t *testing.T) {
	randValue, tid := "1234561790000000000", "1790000000000fixture-tid"
	encoded, err := activity26AdSignature(randValue, tid)
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data)%aes.BlockSize != 0 {
		t.Fatal("invalid signature encoding")
	}
	block, _ := aes.NewCipher([]byte(activity26AdSigningKey))
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, []byte(randValue[len(randValue)-16:])).CryptBlocks(plain, data)
	padding := int(plain[len(plain)-1])
	want := strings.ToUpper("x-yun-app-key=" + activity26AdAppKey + "&x-yun-rand=" + randValue + "&x-yun-tid=" + tid)
	if padding < 1 || padding > 16 || string(plain[:len(plain)-padding]) != want || !bytes.Equal(plain[len(plain)-padding:], bytes.Repeat([]byte{byte(padding)}, padding)) {
		t.Fatal("signature no longer follows supplied uppercase/AES-CBC/PKCS7 format")
	}
	if _, err := activity26AdSignature("short", tid); err == nil {
		t.Fatal("short request identifier accepted")
	}
}

func TestActivity26ExperienceAdTemplatesAreRuntimeBoundedAndScoped(t *testing.T) {
	calls := 0
	api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
		calls++
		activity26AssertExperienceHeaders(t, r, "101", "v1")
		payload := activity26ExperiencePayload(t, r)
		position := payload["adposIdList"].([]any)[0].(string)
		if r.URL.String() != activity26AdURL || payload["channel"] != "10000023" || payload["userId"] != "fixture-current-user" || payload["version"] != "13.4.3" {
			t.Error("ad request contract changed")
		}
		want, err := activity26AdSignature(r.Header.Get("x-yun-rand"), r.Header.Get("x-yun-tid"))
		if err != nil || want != r.Header.Get("x-yun-neauth") || r.Header.Get("x-yun-app-key") != activity26AdAppKey {
			t.Error("ad request signature does not cover current request identifiers")
		}
		return activity26Response(r, 200, `{"returnCode":"0","body":{"`+position+`":[{"sendMsg":"fixture-runtime-prompt","hitPic":"https://img.mcloud.139.com/current.png"}]}}`), nil
	})))
	for _, position := range []string{"66679", "49589"} {
		data, err := api.activity26AdTemplatesContext(context.Background(), position)
		if err != nil || !strings.HasPrefix(string(data), "[") || !strings.Contains(string(data), "fixture-runtime-prompt") {
			t.Fatalf("runtime ad array unavailable: %v", err)
		}
	}
	if _, err := api.activity26AdTemplatesContext(context.Background(), "other"); err == nil || calls != 2 {
		t.Fatal("unknown ad position reached the transport")
	}
}

func TestActivity26ExperienceWorkstationUsesHitPicAndOnlyItsOwnFile(t *testing.T) {
	source, err := GenerateSampleJPEG(64, 96)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	var contentHash string
	var uploaded []byte
	transport := activity26Transport(func(r *http.Request) (*http.Response, error) {
		order = append(order, r.URL.Path)
		switch r.URL.Path {
		case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
			activity26AssertExperienceHeaders(t, r, "101", "v1")
			return activity26Response(r, 200, `{"returnCode":0,"body":{"66679":[{"hitPic":"https://unconfirmed.example/no.png"},{"hitPic":"https://img.mcloud.139.com/runtime-picture.png"}]}}`), nil
		case "/hcy/file/create":
			activity26AssertExperienceHeaders(t, r, "10000023", "v1")
			payload := activity26ExperiencePayload(t, r)
			contentHash = payload["contentHash"].(string)
			if payload["parentFileId"] != "/" || payload["contentType"] != "image/png" || !strings.HasPrefix(payload["name"].(string), "activity26_workstation_") || r.Header.Get("x-yun-op-type") != "1" || r.Header.Get("x-yun-sub-op-type") != "100" {
				t.Error("image creation contract changed")
			}
			return activity26Response(r, 200, `{"code":"0000","data":{"fileId":"fixture-owned-image","uploadId":"fixture-upload"}}`), nil
		case "/hcy/file/getUploadUrl":
			activity26AssertExperienceHeaders(t, r, "10000023", "v1")
			payload := activity26ExperiencePayload(t, r)
			if payload["fileId"] != "fixture-owned-image" || payload["uploadId"] != "fixture-upload" {
				t.Error("upload URL request lost runtime IDs")
			}
			return activity26Response(r, 200, `{"code":0,"data":{"partInfos":[{"uploadUrl":"https://dynamic-eos.example/part?uploadToken=fixture-upload-only"}]}}`), nil
		case "/hcy/file/complete":
			activity26AssertExperienceHeaders(t, r, "10000023", "v1")
			payload := activity26ExperiencePayload(t, r)
			if payload["fileId"] != "fixture-owned-image" || payload["contentHash"] != contentHash || contentHash != sha256Hex(uploaded) {
				t.Error("upload completion was not tied to actual uploaded bytes")
			}
			return activity26Response(r, 200, `{"code":"0000","data":{}}`), nil
		case "/api/image/aiRecognize":
			activity26AssertExperienceHeaders(t, r, "101", "v1")
			payload := activity26ExperiencePayload(t, r)
			want := map[string]any{"channelId": "101", "userId": "fixture-current-user", "recognizeType": "4", "fileId": "fixture-owned-image", "sendType": "3", "imageExt": "png", "supplierType": json.Number("7"), "timeout": json.Number("30000"), "keyWords": "工位"}
			if !reflect.DeepEqual(payload, want) {
				t.Error("workstation recognition used a substitute file or incorrect contract")
			}
			return activity26Response(r, 200, `{"code":"0000","data":{}}`), nil
		case "/hcy/recyclebin/batchTrash":
			payload := activity26ExperiencePayload(t, r)
			if !reflect.DeepEqual(payload, map[string]any{"fileIds": []any{"fixture-owned-image"}}) {
				t.Error("cleanup touched something other than the newly created file")
			}
			return activity26Response(r, 200, `{"code":0}`), nil
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			return activity26Response(r, 500, `{}`), nil
		}
	})
	api := NewCaiyunAPI(activity26ExperienceClient(transport))
	result, err := api.activity26WorkstationContext(context.Background(), activity26ExperienceMedia{
		download: func(ctx context.Context, rawURL, ua string) ([]byte, error) {
			if rawURL != "https://img.mcloud.139.com/runtime-picture.png" || ua != "fixture-device-user-agent" || ctx.Err() != nil {
				t.Error("download did not use the current hitPic/context/UA")
			}
			return source, nil
		},
		upload: func(ctx context.Context, rawURL string, content []byte) error {
			order = append(order, "credential-free PUT")
			if rawURL != "https://dynamic-eos.example/part?uploadToken=fixture-upload-only" || ctx.Err() != nil {
				t.Error("upload token URL or cancellation changed")
			}
			uploaded = append([]byte(nil), content...)
			config, format, err := image.DecodeConfig(bytes.NewReader(content))
			if err != nil || format != "png" || config.Width != 96 || config.Height != 64 || bytes.Equal(content, source) {
				t.Error("actual runtime picture was not preserved and uniquely encoded")
			}
			return nil
		},
	})
	wantOrder := []string{"/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos", "/hcy/file/create", "/hcy/file/getUploadUrl", "credential-free PUT", "/hcy/file/complete", "/api/image/aiRecognize", "/hcy/recyclebin/batchTrash"}
	if err != nil || result == nil || !result.Performed || !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("workstation did not execute exactly one real pipeline: result=%v error=%v order=%v", result, err, order)
	}
}

func TestActivity26ExperienceUploadOwnershipAndBackupHeaders(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		backup         bool
		owned, success bool
	}{
		{"ordinary", `{"code":0,"data":{"fileId":"owned","uploadId":"up","partInfos":[{"uploadUrl":"https://dynamic-eos.example/put?token=fixture"}]}}`, false, true, true},
		{"backup", `{"code":0,"data":{"fileId":"owned","uploadId":"up","partInfos":[{"uploadUrl":"https://dynamic-eos.example/put?token=fixture"}]}}`, true, true, true},
		{"existing", `{"code":0,"data":{"fileId":"existing","exist":true}}`, false, false, false},
		{"rapid", `{"code":0,"data":{"fileId":"existing","rapidUpload":true}}`, false, false, false},
		{"missing-id", `{"code":0,"data":{"uploadId":"up"}}`, false, false, false},
		{"missing-upload", `{"code":0,"data":{"fileId":"owned"}}`, false, true, false},
		{"malformed", `not JSON fixture-native-auth`, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, puts := 0, 0
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				calls++
				op, sub := "1", "100"
				if tc.backup {
					op, sub = "2", "200"
				}
				if r.Header.Get("x-yun-op-type") != op || r.Header.Get("x-yun-sub-op-type") != sub {
					t.Error("backup and ordinary upload headers were mixed")
				}
				if r.URL.Path == "/hcy/file/create" {
					return activity26Response(r, 200, tc.response), nil
				}
				if r.URL.Path != "/hcy/file/complete" || !tc.success {
					t.Error("unexpected write or retry")
				}
				return activity26Response(r, 200, `{"code":0}`), nil
			})))
			id, err := api.activity26UploadImage(context.Background(), []byte("fixture-picture-bytes"), activity26ExperienceMedia{upload: func(context.Context, string, []byte) error { puts++; return nil }}, tc.backup)
			if (id != "") != tc.owned || (err == nil) != tc.success {
				t.Fatalf("ownership/acknowledgement incorrect: owned=%t error=%v", id != "", err)
			}
			if !tc.success && (!errors.Is(err, ErrActivity26OutcomeUnknown) || calls != 1 || puts != 0 || strings.Contains(err.Error(), "fixture-native-auth")) {
				t.Fatal("uncertain create was replayed, exposed data, or returned an existing ID")
			}
		})
	}
}

func TestActivity26ExperienceWorkstationCleansOwnedImageAfterUnconfirmedRecognition(t *testing.T) {
	for _, recognition := range []string{`broken-response fixture-secret`, `{"code":"01000001","message":"fixture-secret"}`} {
		source, _ := GenerateSampleJPEG(32, 32)
		cleanup, recognize := 0, 0
		api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
				return activity26Response(r, 200, `{"returnCode":0,"body":{"66679":[{"hitPic":"https://img.yun.139.com/a.png"}]}}`), nil
			case "/hcy/file/create":
				return activity26Response(r, 200, `{"code":0,"data":{"fileId":"owned","uploadId":"up","partInfos":[{"uploadUrl":"https://dynamic-eos.example/part?token=fixture"}]}}`), nil
			case "/hcy/file/complete":
				return activity26Response(r, 200, `{"code":0}`), nil
			case "/api/image/aiRecognize":
				recognize++
				return activity26Response(r, 200, recognition), nil
			case "/hcy/recyclebin/batchTrash":
				cleanup++
				return activity26Response(r, 200, `{"code":0}`), nil
			default:
				t.Error("unexpected extra pipeline stage")
				return activity26Response(r, 500, `{}`), nil
			}
		})))
		_, err := api.activity26WorkstationContext(context.Background(), activity26ExperienceMedia{
			download: func(context.Context, string, string) ([]byte, error) { return source, nil },
			upload:   func(context.Context, string, []byte) error { return nil },
		})
		var business *ActivityBusinessError
		if err == nil || cleanup != 1 || recognize != 1 || strings.Contains(err.Error(), "fixture-secret") || (!errors.Is(err, ErrActivity26OutcomeUnknown) && !errors.As(err, &business)) {
			t.Fatalf("unconfirmed recognition/cleanup behavior incorrect: %v", err)
		}
	}
}

func TestActivity26ExperienceScanUses204ContractAndEncryptedSave(t *testing.T) {
	var paths []string
	api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		version := "v1"
		if r.URL.Path == "/adaptor/ai-camera/scans/pic/save" {
			version = "3"
		}
		activity26AssertExperienceHeaders(t, r, "10000023", version)
		if r.Header.Get("x-huawei-channelSrc") != "10000023" {
			t.Error("scan native channel metadata lost")
		}
		switch r.URL.Path {
		case "/api/image/aiCamera/algorithmLayout":
			payload := activity26ExperiencePayload(t, r)
			if payload["channelId"] != "100101" || payload["userId"] != "fixture-current-user" || payload["uploadToCloud"] != true || len(payload["base64"].(string)) < 1000 || !reflect.DeepEqual(payload["algorithmNames"], []any{"PhotoEnhance"}) {
				t.Error("204 camera algorithm contract changed")
			}
			return activity26Response(r, 200, `{"code":"0000","data":{"taskId":9007199254740993}}`), nil
		case "/api/outer/async/task/resultList":
			payload := activity26ExperiencePayload(t, r)
			if !reflect.DeepEqual(payload["taskIds"], []any{"9007199254740993"}) {
				t.Error("runtime numeric task ID lost precision")
			}
			return activity26Response(r, 200, `{"code":0,"data":[{"resultList":[{"fileUrlList":["https://dynamic-eos.example/result.png?token=fixture"]}]}]}`), nil
		case "/adaptor/ai-camera/scans/pic/save":
			if r.Header.Get("hcy-cool-flag") != "1" {
				t.Error("scan encrypted-transport flag missing")
			}
			raw, _ := io.ReadAll(r.Body)
			plain, err := decryptScanTransport(string(raw))
			var payload map[string]any
			if err != nil || json.Unmarshal(plain, &payload) != nil || !strings.Contains(string(plain), "dynamic-eos.example/result.png?token=fixture") || payload["scanType"] != float64(1) {
				t.Error("scan save did not encrypt the current algorithm result")
			}
			encrypted, err := encryptScanTransport([]byte(`{"code":"0000","data":{"scanRecordId":"fixture-current-record"}}`))
			if err != nil {
				t.Fatal(err)
			}
			return activity26Response(r, 200, encrypted), nil
		default:
			t.Error("unexpected endpoint or manual completion")
			return activity26Response(r, 500, `{}`), nil
		}
	})))
	result, err := api.Activity26ScanContext(context.Background())
	if err != nil || result == nil || !result.Performed || len(paths) != 3 {
		t.Fatalf("scan protocol failed: result=%v error=%v paths=%v", result, err, paths)
	}
}

func TestActivity26ExperienceScanPollingIsBoundedAndCancelable(t *testing.T) {
	for _, cancelDuringPoll := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		creates, polls, saves := 0, 0, 0
		api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/image/aiCamera/algorithmLayout":
				creates++
				return activity26Response(r, 200, `{"code":0,"data":{"taskId":"fixture-task"}}`), nil
			case "/api/outer/async/task/resultList":
				polls++
				if cancelDuringPoll {
					cancel()
				}
				return activity26Response(r, 200, `{"code":0,"data":[]}`), nil
			default:
				saves++
				return activity26Response(r, 500, `{}`), nil
			}
		})))
		interval := time.Duration(0)
		if cancelDuringPoll {
			interval = time.Hour
		}
		_, err := api.activity26ScanContext(ctx, interval)
		cancel()
		wantPolls := activity26ScanPolls
		if cancelDuringPoll {
			wantPolls = 1
		}
		if !errors.Is(err, ErrActivity26OutcomeUnknown) || creates != 1 || polls != wantPolls || saves != 0 || (cancelDuringPoll && !errors.Is(err, context.Canceled)) {
			t.Fatalf("scan polling replayed a write or lost its bound/cancellation: error=%v creates=%d polls=%d saves=%d", err, creates, polls, saves)
		}
	}
}

func TestActivity26ExperienceScanUnconfirmedWritesAreNeverRetried(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		business   bool
	}{
		{"server-error", `fixture-secret`, 503, false},
		{"redirect", ``, 302, false},
		{"bad-encryption", `invalid-ciphertext fixture-secret`, 200, false},
		{"no-record-id", `{"code":0,"data":{}}`, 200, false},
		{"no-code", `{"data":{"scanRecordId":"not-enough"}}`, 200, false},
		{"business", `{"code":"01000001","message":"fixture-secret"}`, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, saves := 0, 0
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				calls++
				switch r.URL.Path {
				case "/api/image/aiCamera/algorithmLayout":
					return activity26Response(r, 200, `{"code":0,"data":{"taskId":"fixture-task"}}`), nil
				case "/api/outer/async/task/resultList":
					return activity26Response(r, 200, `{"code":0,"data":[{"resultList":[{"fileUrlList":["https://dynamic-eos.example/result.png"]}]}]}`), nil
				default:
					saves++
					response := activity26Response(r, tc.status, tc.body)
					response.Header.Set("Location", "https://redirect.example/must-not-follow")
					return response, nil
				}
			})))
			_, err := api.activity26ScanContext(context.Background(), 0)
			var business *ActivityBusinessError
			if err == nil || calls != 3 || saves != 1 || strings.Contains(err.Error(), "fixture-secret") || errors.As(err, &business) != tc.business || errors.Is(err, ErrActivity26OutcomeUnknown) == tc.business {
				t.Fatalf("scan write acknowledgement mishandled: error=%v calls=%d saves=%d", err, calls, saves)
			}
		})
	}
}

func TestActivity26ExperienceRejectsInvalidCredentialsAndCanceledContextBeforeIO(t *testing.T) {
	calls := 0
	client := corehttp.NewClient(corehttp.WithTransport(activity26Transport(func(r *http.Request) (*http.Response, error) {
		calls++
		return activity26Response(r, 500, `{}`), nil
	})))
	api := NewCaiyunAPI(client)
	if _, err := api.Activity26WorkstationContext(context.Background()); err == nil {
		t.Fatal("missing native authentication accepted")
	}
	if _, err := api.Activity26ScanContext(context.Background()); err == nil {
		t.Fatal("missing native authentication accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, action := range []func(context.Context) (*Activity26ActionResult, error){api.Activity26WorkstationContext, api.Activity26ScanContext} {
		if _, err := action(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal("preflight cancellation was lost")
		}
	}
	if calls != 0 {
		t.Fatal("invalid/canceled operation reached the transport")
	}
}

func TestActivity26ExperienceMediaURLAndPublicIPGuards(t *testing.T) {
	for _, raw := range []string{
		"http://img.mcloud.139.com/a", "https://img.mcloud.139.com.evil.example/a", "https://evil.example/a",
		"https://user:password@img.mcloud.139.com/a", "https://127.0.0.1/a", "https://[::1]/a",
		"https://img.mcloud.139.com:444/a", "https://img.mcloud.139.com/a#fragment", "https://img.mcloud.139.com./a",
	} {
		if activity26MediaURL(raw, true) == nil {
			t.Error("unconfirmed or non-public image URL accepted")
		}
	}
	for _, raw := range []string{"https://img.mcloud.139.com/a", "https://yun.139.com/a", "https://img.yun.139.com:443/a?token=fixture"} {
		if err := activity26MediaURL(raw, true); err != nil {
			t.Error("confirmed official image host rejected")
		}
	}
	if activity26MediaURL("https://dynamic-eos.example/part?uploadToken=fixture", false) != nil {
		t.Fatal("authenticated dynamic EOS host was incorrectly hardcoded out")
	}
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "192.0.2.1", "198.18.0.1", "203.0.113.1", "::1", "fc00::1", "fe80::1", "fec0::1", "::127.0.0.1", "::ffff:127.0.0.1", "64:ff9b::a00:1", "2001:db8::1"} {
		if activity26PublicIP(net.ParseIP(raw)) {
			t.Error("non-public DNS result accepted")
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if !activity26PublicIP(net.ParseIP(raw)) {
			t.Error("public address rejected")
		}
	}
}

func TestActivity26ExperienceDNSPinsValidatedAddressesAndRejectsMixedAnswers(t *testing.T) {
	for _, private := range []bool{false, true} {
		lookups, dials := 0, 0
		connA, connB := net.Pipe()
		conn, err := activity26DialPublic(context.Background(), "tcp", "img.mcloud.139.com:443",
			func(context.Context, string) ([]net.IPAddr, error) {
				lookups++
				addresses := []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}
				if private {
					addresses = append(addresses, net.IPAddr{IP: net.ParseIP("127.0.0.1")})
				}
				return addresses, nil
			},
			func(_ context.Context, network, address string) (net.Conn, error) {
				dials++
				if address != "8.8.8.8:443" || network != "tcp" {
					t.Error("dial performed another hostname lookup instead of using checked IP")
				}
				return connA, nil
			})
		if conn != nil {
			conn.Close()
		}
		connA.Close()
		connB.Close()
		if lookups != 1 || (private && (err == nil || dials != 0)) || (!private && (err != nil || dials != 1)) {
			t.Fatal("DNS guard did not validate every address before any connection")
		}
	}
}

func TestActivity26ExperiencePublicMediaNeverUsesCookiesCredentialsOrRedirects(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	asset, _ := url.Parse("https://img.mcloud.139.com/")
	jar.SetCookies(asset, []*http.Cookie{{Name: "sensitive", Value: "fixture-secret"}})
	for _, upload := range []bool{false, true} {
		calls := 0
		client := &http.Client{Jar: jar, Transport: activity26Transport(func(r *http.Request) (*http.Response, error) {
			calls++
			for _, name := range []string{"Authorization", "jwtToken", "Cookie", "x-yun-client-info", "x-yun-uni"} {
				if r.Header.Get(name) != "" {
					t.Errorf("public media leaked %s", name)
				}
			}
			if upload && (r.Method != http.MethodPut || r.URL.Query().Get("uploadToken") != "fixture-upload-only") {
				t.Error("upload token URL was not preserved")
			}
			response := activity26Response(r, 302, "")
			response.Header.Set("Location", "https://redirect.example/must-not-follow")
			return response, nil
		})}
		var err error
		if upload {
			err = activity26PutMediaWithClient(context.Background(), "https://img.mcloud.139.com/part?uploadToken=fixture-upload-only", []byte("fixture-content"), client)
		} else {
			_, err = activity26DownloadMediaWithClient(context.Background(), "https://img.mcloud.139.com/a.png", "fixture-UA", client)
		}
		if err == nil || calls != 1 || (upload && !errors.Is(err, ErrActivity26OutcomeUnknown)) {
			t.Fatal("media request followed a redirect, repeated a PUT, or lost unknown outcome")
		}
	}
}

func TestActivity26ExperiencePublicDownloadIsBoundedAndCancellationIsPreflight(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: activity26Transport(func(r *http.Request) (*http.Response, error) {
		calls++
		return activity26Response(r, 200, strings.Repeat("x", activity26ImageLimit+1)), nil
	})}
	if content, err := activity26DownloadMediaWithClient(context.Background(), "https://img.mcloud.139.com/a.png", "fixture-UA", client); err == nil || content != nil {
		t.Fatal("oversized image was accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := activity26DownloadMediaWithClient(ctx, "https://img.mcloud.139.com/a.png", "fixture-UA", client); !errors.Is(err, context.Canceled) {
		t.Fatal("download lost preflight cancellation")
	}
	if err := activity26PutMediaWithClient(ctx, "https://dynamic-eos.example/part", []byte("content"), client); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("canceled upload reached transport")
	}
}

func TestActivity26ExperienceAdRejectsMalformedOrUnboundedMaterialWithoutLeaking(t *testing.T) {
	for _, body := range []string{
		`not-json fixture-secret`, `{"body":{"66679":[]}}`,
		`{"returnCode":{"fixture-secret":"must-not-leak"},"body":{}}`,
		`{"returnCode":0,"body":{"66679":null}}`, `{"returnCode":0,"body":{"66679":[1]}}`,
		`{"returnCode":"00000","body":{"66679":[{}]}}`,
		`{"returnCode":0,"body":{"66679":[` + strings.TrimSuffix(strings.Repeat(`{},`, 65), ",") + `]}}`,
	} {
		calls := 0
		api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
			calls++
			return activity26Response(r, 200, body), nil
		})))
		if _, err := api.activity26AdTemplatesContext(context.Background(), "66679"); err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatal("malformed ad material was accepted, retried or exposed response content")
		}
	}
}

func TestActivity26ExperienceScanAlgorithmAcknowledgementNeverRecreatesUnknownTask(t *testing.T) {
	for _, tc := range []struct {
		body     string
		status   int
		business bool
	}{
		{`fixture-secret`, 503, false}, {``, 302, false},
		{`{"code":0,"data":{}}`, 200, false},
		{`{"code":"+0","data":{"taskId":"not-accepted"}}`, 200, false},
		{`{"code":"01000001","message":"fixture-secret"}`, 200, true},
	} {
		calls := 0
		api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != "/api/image/aiCamera/algorithmLayout" {
				t.Error("unconfirmed algorithm creation advanced to another stage")
			}
			response := activity26Response(r, tc.status, tc.body)
			response.Header.Set("Location", "https://redirect.example/must-not-follow")
			return response, nil
		})))
		_, err := api.activity26ScanContext(context.Background(), 0)
		var business *ActivityBusinessError
		if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-secret") || errors.As(err, &business) != tc.business || errors.Is(err, ErrActivity26OutcomeUnknown) == tc.business {
			t.Fatalf("unconfirmed algorithm creation was not kept single-shot: %v", err)
		}
	}
}

func TestActivity26ExperienceUniquePictureRemainsActualImage(t *testing.T) {
	source, _ := GenerateSampleJPEG(48, 64)
	first, err := activity26UniqueWorkstationPNG(source)
	if err != nil {
		t.Fatal(err)
	}
	second, err := activity26UniqueWorkstationPNG(source)
	if err != nil || bytes.Equal(first, second) {
		t.Fatal("same input was not uniquely encoded per execution")
	}
	before, _, _ := image.Decode(bytes.NewReader(source))
	after, _, err := image.Decode(bytes.NewReader(first))
	if err != nil || before.Bounds() != after.Bounds() {
		t.Fatal("unique encoding changed image dimensions or validity")
	}
	for y := before.Bounds().Min.Y; y < before.Bounds().Max.Y; y++ {
		for x := before.Bounds().Min.X; x < before.Bounds().Max.X; x++ {
			if color.NRGBAModel.Convert(before.At(x, y)) != color.NRGBAModel.Convert(after.At(x, y)) {
				t.Fatal("runtime hitPic pixels were replaced")
			}
		}
	}
	if _, err := activity26UniqueWorkstationPNG([]byte("not an image")); err == nil {
		t.Fatal("non-image bytes accepted")
	}
}
