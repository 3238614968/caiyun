package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type activity26CleanupContextKey struct{}

func activity26AssertWorkstationCleanupContext(t *testing.T, ctx context.Context) {
	t.Helper()
	deadline, bounded := ctx.Deadline()
	if ctx.Err() != nil || !bounded || time.Until(deadline) <= 0 || time.Until(deadline) > 10*time.Second {
		t.Error("owned-file cleanup did not use an independent context bounded to ten seconds")
	}
	if ctx.Value(activity26CleanupContextKey{}) != "fixture-request-value" {
		t.Error("detached cleanup lost the caller's context values")
	}
}

func TestActivity26WorkstationCleanupDetachesCancellationAndJoinsFailures(t *testing.T) {
	source, err := GenerateSampleJPEG(32, 32)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		recognized     bool
		cleanupFailure string
	}{
		{"recognized-then-canceled", true, ""},
		{"recognition-canceled", false, ""},
		{"canceled-with-cleanup-transport-failure", false, "transport"},
		{"recognized-with-conflicting-cleanup-ack", true, "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithTimeout(context.WithValue(context.Background(), activity26CleanupContextKey{}, "fixture-request-value"), 5*time.Second)
			defer cancel()
			parentDeadline, _ := parent.Deadline()
			var cleanupContext context.Context
			var order []string
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				order = append(order, r.URL.Path)
				switch r.URL.Path {
				case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
					return activity26Response(r, 200, `{"returnCode":0,"body":{"66679":[{"hitPic":"https://img.yun.139.com/fixture.png"}]}}`), nil
				case "/hcy/file/create":
					return activity26Response(r, 200, `{"code":0,"data":{"fileId":"fixture-owned","uploadId":"fixture-upload","partInfos":[{"uploadUrl":"https://eos.fixture.invalid/photo"}]}}`), nil
				case "/hcy/file/complete":
					return activity26Response(r, 200, `{"code":0}`), nil
				case "/api/image/aiRecognize":
					cancel()
					if !tc.recognized {
						return nil, r.Context().Err()
					}
					return activity26Response(r, 200, `{"code":0}`), nil
				case "/hcy/recyclebin/batchTrash":
					cleanupContext = r.Context()
					activity26AssertWorkstationCleanupContext(t, cleanupContext)
					deadline, _ := cleanupContext.Deadline()
					if !deadline.After(parentDeadline) || parent.Err() != context.Canceled {
						t.Error("cleanup inherited the canceled parent's shorter deadline")
					}
					payload := activity26ExperiencePayload(t, r)
					if !reflect.DeepEqual(payload, map[string]any{"fileIds": []any{"fixture-owned"}}) {
						t.Error("cleanup touched a resource other than this invocation's new file")
					}
					if tc.cleanupFailure == "transport" {
						return nil, errors.New("fixture-private-cleanup-error")
					}
					if tc.cleanupFailure == "conflict" {
						return activity26Response(r, 200, `{"success":false,"code":0,"message":"fixture-private-cleanup-error"}`), nil
					}
					return activity26Response(r, 200, `{"code":0}`), nil
				default:
					t.Fatalf("unexpected workstation path %s", r.URL.Path)
					return nil, nil
				}
			})))
			result, err := api.activity26WorkstationContext(parent, activity26ExperienceMedia{
				download: func(context.Context, string, string) ([]byte, error) { return source, nil },
				upload: func(context.Context, string, []byte) error {
					order = append(order, "PUT")
					return nil
				},
			})
			wantOrder := []string{"/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos", "/hcy/file/create", "PUT", "/hcy/file/complete", "/api/image/aiRecognize", "/hcy/recyclebin/batchTrash"}
			if !reflect.DeepEqual(order, wantOrder) || (result != nil && result.Performed) != tc.recognized {
				t.Fatalf("cancellation skipped cleanup or replayed a write: result=%v err=%v order=%v", result, err, order)
			}
			if tc.recognized && tc.cleanupFailure == "" {
				if err != nil {
					t.Fatalf("confirmed recognition/cleanup was reported as failed: %v", err)
				}
			} else if err == nil {
				t.Fatal("recognition or cleanup failure was discarded")
			}
			if !tc.recognized && (!errors.Is(err, context.Canceled) || !errors.Is(err, ErrActivity26OutcomeUnknown)) {
				t.Fatalf("cleanup discarded the original canceled/unknown recognition error: %v", err)
			}
			if tc.cleanupFailure != "" && (!strings.Contains(err.Error(), "回收本次工位图片") || strings.Contains(err.Error(), "fixture-private")) {
				t.Fatalf("cleanup failure was lost or exposed server content: %v", err)
			}
			if cleanupContext == nil || cleanupContext.Err() != context.Canceled {
				t.Fatal("cleanup context was not canceled promptly after the single cleanup attempt")
			}
		})
	}
}

func TestActivity26WorkstationCleanupRetainsOwnedIDAcrossUploadFailures(t *testing.T) {
	source, err := GenerateSampleJPEG(32, 32)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stage string
		cancelError bool
		unknown     bool
		wantStages  []string
	}{
		{"create-missing-upload-info", "create-partial", false, true, []string{"/hcy/file/create"}},
		{"create-invalid-upload-url", "create-url", false, false, []string{"/hcy/file/create"}},
		{"upload-url-read-canceled", "url-cancel", true, false, []string{"/hcy/file/create", "/hcy/file/getUploadUrl"}},
		{"upload-url-read-unacknowledged", "url-ack", false, false, []string{"/hcy/file/create", "/hcy/file/getUploadUrl"}},
		{"put-canceled", "put", true, true, []string{"/hcy/file/create", "/hcy/file/getUploadUrl", "PUT"}},
		{"complete-canceled", "complete-cancel", true, true, []string{"/hcy/file/create", "/hcy/file/getUploadUrl", "PUT", "/hcy/file/complete"}},
		{"complete-unacknowledged", "complete-ack", false, true, []string{"/hcy/file/create", "/hcy/file/getUploadUrl", "PUT", "/hcy/file/complete"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.WithValue(context.Background(), activity26CleanupContextKey{}, "fixture-request-value"))
			defer cancel()
			var order []string
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				order = append(order, r.URL.Path)
				switch r.URL.Path {
				case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
					return activity26Response(r, 200, `{"returnCode":0,"body":{"66679":[{"hitPic":"https://img.yun.139.com/fixture.png"}]}}`), nil
				case "/hcy/file/create":
					if tc.stage == "create-partial" {
						cancel()
						return activity26Response(r, 200, `{"code":0,"data":{"fileId":"fixture-owned"}}`), nil
					}
					if tc.stage == "create-url" {
						return activity26Response(r, 200, `{"code":0,"data":{"fileId":"fixture-owned","uploadId":"fixture-upload","partInfos":[{"uploadUrl":"http://eos.fixture.invalid/photo"}]}}`), nil
					}
					return activity26Response(r, 200, `{"code":0,"data":{"fileId":"fixture-owned","uploadId":"fixture-upload"}}`), nil
				case "/hcy/file/getUploadUrl":
					if tc.stage == "url-cancel" {
						cancel()
						return nil, r.Context().Err()
					}
					if tc.stage == "url-ack" {
						return activity26Response(r, 200, `{"data":{"uploadUrl":"https://eos.fixture.invalid/photo"}}`), nil
					}
					return activity26Response(r, 200, `{"code":0,"data":{"uploadUrl":"https://eos.fixture.invalid/photo"}}`), nil
				case "/hcy/file/complete":
					if tc.stage == "complete-cancel" {
						cancel()
						return nil, r.Context().Err()
					}
					return activity26Response(r, 200, `{}`), nil
				case "/hcy/recyclebin/batchTrash":
					activity26AssertWorkstationCleanupContext(t, r.Context())
					payload := activity26ExperiencePayload(t, r)
					if !reflect.DeepEqual(payload, map[string]any{"fileIds": []any{"fixture-owned"}}) {
						t.Error("partial upload cleanup touched an unowned file")
					}
					return activity26Response(r, 200, `{"code":0}`), nil
				default:
					t.Fatalf("failed upload advanced to an unexpected path %s", r.URL.Path)
					return nil, nil
				}
			})))
			result, err := api.activity26WorkstationContext(parent, activity26ExperienceMedia{
				download: func(context.Context, string, string) ([]byte, error) { return source, nil },
				upload: func(ctx context.Context, _ string, _ []byte) error {
					order = append(order, "PUT")
					if tc.stage == "put" {
						cancel()
						return activity26ExperienceUnknown("fixture upload", ctx.Err())
					}
					return nil
				},
			})
			wantOrder := append([]string{"/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos"}, tc.wantStages...)
			wantOrder = append(wantOrder, "/hcy/recyclebin/batchTrash")
			if result != nil || err == nil || !reflect.DeepEqual(order, wantOrder) || errors.Is(err, context.Canceled) != tc.cancelError || errors.Is(err, ErrActivity26OutcomeUnknown) != tc.unknown {
				t.Fatalf("owned partial upload was not cleaned exactly once without replay: result=%v err=%v order=%v", result, err, order)
			}
		})
	}
}

func TestActivity26WorkstationCleanupNeverTouchesUnconfirmedOwnership(t *testing.T) {
	source, err := GenerateSampleJPEG(32, 32)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"existing", `{"code":0,"data":{"fileId":"fixture-other-file","exist":true}}`, 200},
		{"rapid-upload", `{"code":0,"data":{"fileId":"fixture-other-file","rapidUpload":true}}`, 200},
		{"success-only-existing", `{"success":true,"data":{"fileId":"fixture-other-file","exist":true}}`, 200},
		{"success-only-rapid-upload", `{"success":true,"data":{"fileId":"fixture-other-file","rapidUpload":true}}`, 200},
		{"missing-id", `{"code":0,"data":{"uploadId":"fixture-upload"}}`, 200},
		{"unacknowledged-id", `{"data":{"fileId":"fixture-other-file"}}`, 200},
		{"conflicting-ack", `{"success":false,"code":0,"data":{"fileId":"fixture-other-file"}}`, 200},
		{"malformed-ownership", `{"code":0,"data":{"fileId":"fixture-other-file","exist":"false"}}`, 200},
		{"malformed-response", `fixture-private-create-response`, 200},
		{"failed-http-with-id", `{"code":0,"data":{"fileId":"fixture-other-file"}}`, 503},
		{"lost-create-response", ``, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			var order []string
			puts := 0
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				order = append(order, r.URL.Path)
				switch r.URL.Path {
				case "/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos":
					return activity26Response(r, 200, `{"returnCode":0,"body":{"66679":[{"hitPic":"https://img.yun.139.com/fixture.png"}]}}`), nil
				case "/hcy/file/create":
					cancel()
					if tc.status == 0 {
						return nil, errors.New("fixture-private-create-response")
					}
					return activity26Response(r, tc.status, tc.body), nil
				default:
					t.Fatalf("unconfirmed create reached cleanup or another write: %s", r.URL.Path)
					return nil, nil
				}
			})))
			result, err := api.activity26WorkstationContext(parent, activity26ExperienceMedia{
				download: func(context.Context, string, string) ([]byte, error) { return source, nil },
				upload:   func(context.Context, string, []byte) error { puts++; return nil },
			})
			wantOrder := []string{"/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos", "/hcy/file/create"}
			if result != nil || !errors.Is(err, ErrActivity26OutcomeUnknown) || puts != 0 || !reflect.DeepEqual(order, wantOrder) || strings.Contains(err.Error(), "fixture-private") {
				t.Fatalf("unowned or uncertain create was adopted, retried, cleaned, or exposed: result=%v err=%v order=%v", result, err, order)
			}
		})
	}
}
