package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestActivity26NativeFileConflictingWriteAckStaysUnknown(t *testing.T) {
	for _, body := range []string{
		`{"success":true,"code":501}`,
		`{"success":true,"code":"501"}`,
		`{"success":false,"code":0}`,
	} {
		if _, err := activity26NativeFileData("fixture-native-write", body, true); !errors.Is(err, ErrActivity26OutcomeUnknown) {
			t.Fatalf("contradictory write acknowledgement became a definitive rejection: %v", err)
		}
	}
	if _, err := activity26NativeFileData("fixture-native-write", `{"success":false,"code":501}`, true); err == nil || errors.Is(err, ErrActivity26OutcomeUnknown) {
		t.Fatal("an explicit business rejection was not preserved")
	}
}

func activity26NativeFileEnvelope(fields, data string) string {
	if fields != "" {
		fields += ","
	}
	body := "{" + fields + `"message":"fixture-server-secret"`
	if data != "" {
		body += `,"data":` + data
	}
	return body + "}"
}

func TestActivity26NativeFileEnvelopesAtEveryUploadStage(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		accepted     bool
	}{
		{"success-only", `"success":true`, true},
		{"numeric-code", `"code":0`, true},
		{"string-code", `"code":"0"`, true},
		{"padded-code", `"code":"0000"`, true},
		{"matching-fields", `"success":true,"code":0`, true},
		{"null-code-with-success", `"success":true,"code":null`, true},
		{"numeric-zero-format", `"code":0.0`, true},
		{"missing-ack", ``, false},
		{"null-ack", `"success":null,"code":null`, false},
		{"explicit-failure", `"success":false`, false},
		{"false-with-zero", `"success":false,"code":0`, false},
		{"true-with-failed-code", `"success":true,"code":501`, false},
		{"true-with-string-failure", `"success":true,"code":"fixture-server-secret"`, false},
		{"wrong-success-type", `"success":"true","code":0`, false},
		{"wrong-code-type", `"success":true,"code":{"fixture-server-secret":0}`, false},
		{"boolean-code", `"code":true`, false},
		{"unconfirmed-zero-format", `"code":"00000"`, false},
		{"broken-json", `"success":`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep the new decoder aligned with the actual FileAPI contract,
			// rather than copying the AI service's code-only envelope.
			err := validateFileUploadResponse(&http.Response{StatusCode: http.StatusOK}, activity26NativeFileEnvelope(tc.fields, ""))
			if (err == nil) != tc.accepted {
				t.Fatalf("fixture does not match FileAPI semantics: %v", err)
			}
			for _, stage := range []string{"/hcy/file/create", "/hcy/file/getUploadUrl", "/hcy/file/complete", "/hcy/recyclebin/batchTrash"} {
				t.Run(stage, func(t *testing.T) {
					var order []string
					failedCalls := 0
					api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
						order = append(order, r.URL.Path)
						activity26AssertExperienceHeaders(t, r, "10000023", "v1")
						fields, data := `"code":0`, ""
						if r.URL.Path == stage {
							fields = tc.fields
							failedCalls++
						}
						switch r.URL.Path {
						case "/hcy/file/create":
							data = `{"fileId":"fixture-owned","uploadId":"fixture-upload","exist":false,"rapidUpload":false}`
						case "/hcy/file/getUploadUrl":
							data = `{"uploadUrl":"https://eos.fixture.invalid/photo"}`
						case "/hcy/file/complete":
						case "/hcy/recyclebin/batchTrash":
							payload := activity26ExperiencePayload(t, r)
							if !reflect.DeepEqual(payload, map[string]any{"fileIds": []any{"fixture-owned"}}) {
								t.Error("recycle request was not limited to the owned image")
							}
						default:
							t.Fatalf("unexpected native file path %s", r.URL.Path)
						}
						return activity26Response(r, 200, activity26NativeFileEnvelope(fields, data)), nil
					})))
					owned, err := api.activity26UploadImage(context.Background(), []byte("fixture-image-bytes"), activity26ExperienceMedia{
						upload: func(context.Context, string, []byte) error {
							order = append(order, "PUT")
							return nil
						},
					}, false)
					if err == nil {
						err = api.activity26RecycleWorkstation(context.Background(), owned)
					}
					wantOrder := []string{"/hcy/file/create", "/hcy/file/getUploadUrl", "PUT", "/hcy/file/complete", "/hcy/recyclebin/batchTrash"}
					if !tc.accepted {
						for i, path := range wantOrder {
							if path == stage {
								wantOrder = wantOrder[:i+1]
								break
							}
						}
					}
					wantOwned := "fixture-owned"
					if !tc.accepted && stage == "/hcy/file/create" {
						wantOwned = ""
					}
					if (err == nil) != tc.accepted || owned != wantOwned || failedCalls != 1 || !reflect.DeepEqual(order, wantOrder) {
						t.Fatalf("acknowledgement or single-shot boundary changed: owned=%q err=%v order=%v", owned, err, order)
					}
					if err != nil && strings.Contains(err.Error(), "fixture-server-secret") {
						t.Fatal("native file failure exposed response content")
					}
				})
			}
		})
	}
}

func TestActivity26NativeFileSnapshotEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		accepted     bool
		failure      string
	}{
		{"success-only", `"success":true`, true, ""},
		{"missing-ack", ``, false, ""},
		{"explicit-failure-with-zero", `"success":false,"code":0`, false, ""},
		{"success-with-failed-code", `"success":true,"code":"FAILED"`, false, ""},
		{"malformed", `"success":`, false, ""},
		{"failed-http-with-success-body", `"success":true`, false, "http"},
		{"lost-write-response", `"success":true`, false, "transport"},
	} {
		for _, stage := range []string{"/hcy/backup/createSnapshot", "/hcy/backup/completeSnapshot"} {
			t.Run(tc.name+stage, func(t *testing.T) {
				var order []string
				api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
					order = append(order, r.URL.Path)
					activity26AssertExperienceHeaders(t, r, "10000023", "v1")
					fields, data := `"success":true`, ""
					if r.URL.Path == stage {
						fields = tc.fields
					}
					switch r.URL.Path {
					case "/hcy/file/create":
						data = `{"fileId":"fixture-owned-photo","uploadId":"fixture-photo-upload","partInfos":[{"uploadUrl":"https://eos.fixture.invalid/photo"}]}`
					case "/hcy/file/complete":
					case "/hcy/backup/createSnapshot":
						data = `{"fileId":"fixture-snapshot","uploadId":"fixture-snapshot-upload","partInfos":[{"uploadUrl":"https://eos.fixture.invalid/snapshot"}]}`
					case "/hcy/backup/completeSnapshot":
						payload := activity26ExperiencePayload(t, r)
						if payload["fileId"] != "fixture-snapshot" || payload["uploadId"] != "fixture-snapshot-upload" {
							t.Error("snapshot completion lost its confirmed identifiers")
						}
					case "/hcy/recyclebin/batchTrash":
						payload := activity26ExperiencePayload(t, r)
						if !reflect.DeepEqual(payload, map[string]any{"fileIds": []any{"fixture-owned-photo"}}) {
							t.Error("backup cleanup touched a snapshot or an unowned file")
						}
					default:
						t.Fatalf("unexpected snapshot path %s", r.URL.Path)
					}
					status := http.StatusOK
					if r.URL.Path == stage {
						if tc.failure == "transport" {
							return nil, errors.New("fixture-server-secret")
						}
						if tc.failure == "http" {
							status = http.StatusServiceUnavailable
						}
					}
					return activity26Response(r, status, activity26NativeFileEnvelope(fields, data)), nil
				})))
				result, err := api.activity26BackupWithMedia(context.Background(), activity26ExperienceMedia{
					upload: func(_ context.Context, rawURL string, _ []byte) error {
						order = append(order, "PUT "+rawURL)
						return nil
					},
				})
				wantOrder := []string{"/hcy/file/create", "PUT https://eos.fixture.invalid/photo", "/hcy/file/complete", "/hcy/backup/createSnapshot", "PUT https://eos.fixture.invalid/snapshot", "/hcy/backup/completeSnapshot", "/hcy/recyclebin/batchTrash"}
				if !tc.accepted && stage == "/hcy/backup/createSnapshot" {
					wantOrder = append(wantOrder[:4], "/hcy/recyclebin/batchTrash")
				}
				if (err == nil) != tc.accepted || (result != nil && result.Performed) != tc.accepted || (!tc.accepted && !errors.Is(err, ErrActivity26OutcomeUnknown)) || !reflect.DeepEqual(order, wantOrder) {
					t.Fatalf("snapshot acknowledgement or cleanup boundary changed: result=%v err=%v order=%v", result, err, order)
				}
				if err != nil && strings.Contains(err.Error(), "fixture-server-secret") {
					t.Fatal("snapshot failure exposed response content")
				}
			})
		}
	}
}

func TestActivity26NativeFileSuccessDoesNotLoosenAIEnvelopes(t *testing.T) {
	for _, fields := range []string{
		`"success":true`, `"success":true,"code":null`, `"success":true,"code":"+0"`,
		`"success":true,"code":"00000"`, `"success":true,"code":0.0`,
	} {
		t.Run(fields, func(t *testing.T) {
			body := activity26NativeFileEnvelope(fields, `{}`)
			if _, err := activity26ExperienceData("AI fixture", body, true); !errors.Is(err, ErrActivity26OutcomeUnknown) {
				t.Fatalf("AI experience decoder accepted a non-AI success envelope: %v", err)
			}
			calls := 0
			api := NewCaiyunAPI(activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path != "/api/image/aiRecognize" {
					t.Fatal("AI acknowledgement test reached an unrelated endpoint")
				}
				return activity26Response(r, 200, body), nil
			})))
			_, err := api.activity26AIRawContext(context.Background(), http.MethodPost, "/api/image/aiRecognize", map[string]any{}, false)
			if !errors.Is(err, ErrActivity26OutcomeUnknown) || calls != 1 {
				t.Fatalf("AI write lost its strict code requirement or was retried: calls=%d err=%v", calls, err)
			}
		})
	}
}
