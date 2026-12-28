package tasks

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
)

type makewishNonexchangeTransport func(*http.Request) (*http.Response, error)

func (f makewishNonexchangeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makewishNonexchangeResponse(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func makewishNonexchangePayload(t *testing.T, req *http.Request) map[string]interface{} {
	t.Helper()
	var payload map[string]interface{}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

type makewishNonexchangeMemoryStore map[string]string

func (s makewishNonexchangeMemoryStore) Get(key string) (string, error) { return s[key], nil }
func (s makewishNonexchangeMemoryStore) Set(key, value string) error    { s[key] = value; return nil }
func (s makewishNonexchangeMemoryStore) Delete(key string) error        { delete(s, key); return nil }

type makewishNonexchangeFixture struct {
	snapshots     [][]api.MakeWishTask
	needBootstrap bool
	listCalls     int
	homeCalls     int
	calls         map[string]int
	handle        func(*http.Request) (*http.Response, error)
	client        *corehttp.Client
	store         makewishNonexchangeMemoryStore
}

func newMakewishNonexchangeFixture(t *testing.T, snapshots ...[]api.MakeWishTask) (*MakeWishTask, *makewishNonexchangeFixture) {
	t.Helper()
	t.Setenv("CAIYUN_SHUMEI_DEVICE_ID", "fixture-device")
	f := &makewishNonexchangeFixture{snapshots: snapshots, calls: make(map[string]int), store: make(makewishNonexchangeMemoryStore)}
	f.client = corehttp.NewClient(corehttp.WithTransport(makewishNonexchangeTransport(func(req *http.Request) (*http.Response, error) {
		f.calls[req.Method+" "+req.URL.Path]++
		switch req.URL.Path {
		case "/portal/hcyview/index.html":
			return makewishNonexchangeResponse(req, ""), nil
		case "/ycloud/makewish/page/home":
			f.homeCalls++
			return makewishNonexchangeResponse(req, `{"code":0,"result":{"config":{"canEarnCodes":true},"wish":{"wishId":1,"prizeName":"fixture-prize"},"raffleCodes":{"totalCount":7}}}`), nil
		case "/ycloud/makewish/task/list":
			index := f.listCalls
			f.listCalls++
			if index >= len(f.snapshots) {
				index = len(f.snapshots) - 1
			}
			body, err := json.Marshal(map[string]interface{}{"code": 0, "result": map[string]interface{}{"tasks": f.snapshots[index], "needAutoAdvance": f.needBootstrap && f.listCalls == 1}})
			if err != nil {
				t.Fatal(err)
			}
			return makewishNonexchangeResponse(req, string(body)), nil
		default:
			if f.handle != nil {
				return f.handle(req)
			}
			t.Fatalf("unexpected outbound request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})))
	// This unsigned token is fixture data consumed only by the synthetic transport.
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-user"}}`))
	f.client.SetJWTToken("fixture." + payload + ".fixture")
	task := NewMakeWishTask(f.client, logger.NewLogger(logger.LevelError)).SetStorage(f.store).SetAccountContext("fixture-phone", "fixture-auth")
	return task, f
}

func makewishNonexchangeRow(id int, code string, click, auto bool) api.MakeWishTask {
	return api.MakeWishTask{TaskID: id, TaskCode: code, TaskName: code, TaskState: "WAIT", ClickAdvance: click, AutoAdvance: auto, ViewAvailability: "AVAILABLE"}
}

func makewishNonexchangeFinished(rows []api.MakeWishTask) []api.MakeWishTask {
	finished := append([]api.MakeWishTask(nil), rows...)
	for i := range finished {
		finished[i].TaskState = "FINISH"
	}
	return finished
}

func TestMakeWishNonexchangeExcludedTasksStaySeparate(t *testing.T) {
	rows := []api.MakeWishTask{
		makewishNonexchangeRow(64021, "SHARE_ACTIVITY", true, false),
		makewishNonexchangeRow(64022, "CLOUD_EXCHANGE", true, false),
	}
	task, f := newMakewishNonexchangeFixture(t, rows)
	f.handle = func(req *http.Request) (*http.Response, error) {
		t.Fatalf("independent assist/exchange task was executed by make_wish: %s", req.URL.Path)
		return nil, nil
	}
	if err := task.Run(); err != nil || !task.Pending() || f.listCalls != 2 || f.homeCalls != 2 {
		t.Fatalf("pending=%v lists=%d homes=%d err=%v", task.Pending(), f.listCalls, f.homeCalls, err)
	}
	if !strings.Contains(task.Message(), "mutual_assist") || strings.Contains(task.Message(), "新获") {
		t.Fatalf("message = %s", task.Message())
	}
}

func TestMakeWishNonexchangeRegistrationRespectsServerFlagsAndAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, code, state, availability, route string
		click, auto, pending                   bool
	}{
		{name: "daily", code: "DAILY_CHECKIN", auto: true, route: "auto"},
		{name: "cloud-signin", code: "CLOUD_SIGN_IN", click: true, route: "click"},
		{name: "notification", code: "ENABLE_NOTIFICATION", auto: true, route: "auto"},
		{name: "notification-v2", code: "ENABLE_NOTIFICATION_V2", auto: true, route: "auto"},
		{name: "no-click-permission", code: "CLOUD_SIGN_IN", pending: true},
		{name: "no-auto-permission", code: "DAILY_CHECKIN", click: true, pending: true},
		{name: "disabled", code: "DAILY_CHECKIN", state: "DISABLED", auto: true, pending: true},
		{name: "unavailable", code: "CLOUD_SIGN_IN", availability: "UNAVAILABLE", click: true, pending: true},
		{name: "finished", code: "DAILY_CHECKIN", state: "FINISH", auto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := makewishNonexchangeRow(65073, tc.code, tc.click, tc.auto)
			if tc.state != "" {
				row.TaskState = tc.state
			}
			if tc.availability != "" {
				row.ViewAvailability = tc.availability
			}
			rows := []api.MakeWishTask{row}
			latest := rows
			if tc.route != "" {
				latest = makewishNonexchangeFinished(rows)
			}
			task, f := newMakewishNonexchangeFixture(t, rows, latest)
			mutations := 0
			f.handle = func(req *http.Request) (*http.Response, error) {
				mutations++
				payload := makewishNonexchangePayload(t, req)
				if tc.route == "auto" && req.URL.Path == "/ycloud/makewish/task/auto-advance" {
					if !reflect.DeepEqual(payload["advancedTasks"], []interface{}{float64(row.TaskID)}) {
						t.Fatalf("auto payload = %#v", payload)
					}
				} else if tc.route == "click" && req.URL.Path == "/ycloud/makewish/task/page/click" {
					if payload["taskId"] != float64(row.TaskID) {
						t.Fatalf("click payload = %#v", payload)
					}
				} else {
					t.Fatalf("unexpected mutation: %s", req.URL.Path)
				}
				return makewishNonexchangeResponse(req, `{"code":0,"result":{}}`), nil
			}
			if err := task.Run(); err != nil || task.Pending() != tc.pending {
				t.Fatalf("pending=%v err=%v", task.Pending(), err)
			}
			want := 0
			if tc.route != "" {
				want = 1
			}
			if mutations != want {
				t.Fatalf("mutations=%d want=%d", mutations, want)
			}
		})
	}
}

func TestMakeWishNonexchangeTerminalCodesStillRequireConfirmation(t *testing.T) {
	for _, code := range []string{"0", "96541037", "96541032"} {
		for _, confirmed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/confirmed=%v", code, confirmed), func(t *testing.T) {
				rows := []api.MakeWishTask{makewishNonexchangeRow(66081, "CLOUD_SIGN_IN", true, false)}
				latest := rows
				if confirmed {
					latest = makewishNonexchangeFinished(rows)
				}
				task, f := newMakewishNonexchangeFixture(t, rows, latest)
				f.handle = func(req *http.Request) (*http.Response, error) {
					if req.URL.Path != "/ycloud/makewish/task/page/click" {
						t.Fatalf("unexpected mutation: %s", req.URL.Path)
					}
					return makewishNonexchangeResponse(req, fmt.Sprintf(`{"code":%s,"msg":"fixture-private-token","result":{"rewardCount":99}}`, code)), nil
				}
				if err := task.Run(); err != nil || task.Pending() == confirmed || f.listCalls != 2 {
					t.Fatalf("pending=%v lists=%d err=%v", task.Pending(), f.listCalls, err)
				}
				if !strings.Contains(task.Message(), "抽奖码7张") || strings.Contains(task.Message(), "99") || strings.Contains(task.Message(), "fixture-private-token") {
					t.Fatalf("message = %s", task.Message())
				}
			})
		}
	}
}

func TestMakeWishNonexchangeAutoResponseCannotConfirmCompletion(t *testing.T) {
	rows := []api.MakeWishTask{makewishNonexchangeRow(66100, "DAILY_CHECKIN", false, true)}
	task, f := newMakewishNonexchangeFixture(t, rows, nil)
	f.handle = func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/ycloud/makewish/task/auto-advance" {
			t.Fatalf("unexpected mutation: %s", req.URL.Path)
		}
		return makewishNonexchangeResponse(req, `{"code":0,"result":{"advancedTasks":[{"taskId":66100,"taskState":"FINISH"}]}}`), nil
	}
	if err := task.Run(); err != nil || !task.Pending() || f.listCalls != 2 {
		t.Fatalf("pending=%v lists=%d err=%v", task.Pending(), f.listCalls, err)
	}
}

func TestMakeWishNonexchangeRefreshesAfterServerRequestedUnlock(t *testing.T) {
	rows := []api.MakeWishTask{makewishNonexchangeRow(67001, "CLOUD_SIGN_IN", true, false), makewishNonexchangeRow(67002, "DAILY_CHECKIN", false, true)}
	rows[0].TaskState = "DISABLED"
	unlocked := append([]api.MakeWishTask(nil), rows...)
	unlocked[0].TaskState = "WAIT"
	unlocked[1].TaskState = "FINISH"
	task, f := newMakewishNonexchangeFixture(t, rows, unlocked, makewishNonexchangeFinished(rows))
	f.needBootstrap = true
	var mutations []string
	f.handle = func(req *http.Request) (*http.Response, error) {
		mutations = append(mutations, req.URL.Path)
		payload := makewishNonexchangePayload(t, req)
		switch req.URL.Path {
		case "/ycloud/makewish/task/auto-advance":
			if _, present := payload["advancedTasks"]; present {
				t.Fatalf("bootstrap payload = %#v", payload)
			}
		case "/ycloud/makewish/task/page/click":
			if f.listCalls != 2 || payload["taskId"] != float64(67001) {
				t.Fatalf("did not use refreshed runtime task: lists=%d payload=%#v", f.listCalls, payload)
			}
		default:
			t.Fatalf("unexpected mutation: %s", req.URL.Path)
		}
		return makewishNonexchangeResponse(req, `{"code":0,"result":{}}`), nil
	}
	if err := task.Run(); err != nil || task.Pending() || f.listCalls != 3 || len(mutations) != 2 {
		t.Fatalf("mutations=%v lists=%d pending=%v err=%v", mutations, f.listCalls, task.Pending(), err)
	}
}

func TestMakeWishNonexchangePCUploadPrecedesClickAndStaysAccountIsolated(t *testing.T) {
	for _, account := range []string{"fixture-a", "fixture-b"} {
		t.Run(account, func(t *testing.T) {
			rows := []api.MakeWishTask{makewishNonexchangeRow(68001, "PC_UPLOAD", true, false)}
			task, f := newMakewishNonexchangeFixture(t, rows, makewishNonexchangeFinished(rows))
			task.SetAccountContext(account, "fixture-auth")
			f.client.SetJWTToken(account)
			f.client.SetAuth(account + "-basic")
			fileID := account + "-file"
			var events []string
			f.handle = func(req *http.Request) (*http.Response, error) {
				events = append(events, req.Method+" "+req.URL.Path)
				switch req.URL.Path {
				case "/hcy/file/create":
					if req.Header.Get("x-yun-app-channel") != "10200153" || req.Header.Get("Authorization") != "Basic "+account+"-basic" {
						t.Fatal("PC channel or account not isolated")
					}
					return makewishNonexchangeResponse(req, fmt.Sprintf(`{"success":true,"data":{"fileId":%q,"uploadId":"fixture-upload","partInfos":[{"uploadUrl":"https://storage.fixture.invalid/fixture-upload"}]}}`, fileID)), nil
				case "/fixture-upload":
					if req.Method != "PUT" || req.Header.Get("Authorization") != "" || req.Header.Get("jwtToken") != "" || req.Header.Get("Cookie") != "" {
						t.Fatal("presigned upload inherited account credentials")
					}
					content, _ := io.ReadAll(req.Body)
					if len(content) == 0 {
						t.Fatal("no real upload content")
					}
					return makewishNonexchangeResponse(req, ""), nil
				case "/hcy/file/complete":
					if req.Header.Get("x-yun-app-channel") != "10200153" || makewishNonexchangePayload(t, req)["fileId"] != fileID {
						t.Fatal("upload completion used another channel/file")
					}
					return makewishNonexchangeResponse(req, `{"success":true}`), nil
				case "/ycloud/makewish/task/page/click":
					if len(events) != 4 || req.Header.Get("jwtToken") != account || makewishNonexchangePayload(t, req)["taskId"] != float64(68001) {
						t.Fatal("registered before successful upload")
					}
					return makewishNonexchangeResponse(req, `{"code":0}`), nil
				default:
					t.Fatalf("unexpected request: %s", req.URL.Path)
				}
				return nil, nil
			}
			if err := task.Run(); err != nil || task.Pending() {
				t.Fatalf("pending=%v err=%v", task.Pending(), err)
			}
			want := []string{"POST /hcy/file/create", "PUT /fixture-upload", "POST /hcy/file/complete", "POST /ycloud/makewish/task/page/click"}
			if !reflect.DeepEqual(events, want) || f.store[KeyTempFiles] != fmt.Sprintf("[%q]", fileID) {
				t.Fatalf("events=%v cleanup=%s", events, f.store[KeyTempFiles])
			}
		})
	}
}

func TestMakeWishNonexchangeFailedUploadIsNotReplayedOrRegistered(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%v", cancel), func(t *testing.T) {
			rows := []api.MakeWishTask{makewishNonexchangeRow(68101, "PC_UPLOAD", true, false), makewishNonexchangeRow(68102, "PC_UPLOAD", true, false)}
			task, f := newMakewishNonexchangeFixture(t, rows)
			f.handle = func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/hcy/file/create" {
					t.Fatalf("failed upload was registered/replayed: %s", req.URL.Path)
				}
				if cancel {
					return nil, context.Canceled
				}
				resp := makewishNonexchangeResponse(req, `fixture-private-token`)
				resp.StatusCode = 503
				return resp, nil
			}
			err := task.Run()
			if err == nil || !task.Pending() || f.calls["POST /hcy/file/create"] != 1 || strings.Contains(err.Error(), "fixture-private-token") {
				t.Fatalf("calls=%v pending=%v err=%v", f.calls, task.Pending(), err)
			}
			if cancel && (!errors.Is(err, context.Canceled) || f.listCalls != 1 || f.homeCalls != 1) {
				t.Fatalf("cancellation continued requests: lists=%d homes=%d err=%v", f.listCalls, f.homeCalls, err)
			}
		})
	}
}

func TestMakeWishNonexchangeCreateNoteUsesExistingActionBeforeRegistration(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(fmt.Sprintf("success=%v", success), func(t *testing.T) {
			rows := []api.MakeWishTask{makewishNonexchangeRow(69002, "CREATE_NOTE", true, false)}
			latest := rows
			if success {
				latest = makewishNonexchangeFinished(rows)
			}
			task, f := newMakewishNonexchangeFixture(t, rows, latest)
			var events []string
			var noteID string
			f.handle = func(req *http.Request) (*http.Response, error) {
				events = append(events, req.URL.Path)
				switch req.URL.Path {
				case "/noteServer/api/authTokenRefresh.do":
					payload := makewishNonexchangePayload(t, req)
					if payload["authToken"] != "fixture-auth" || payload["userPhone"] != "fixture-phone" {
						t.Fatal("note used another account")
					}
					resp := makewishNonexchangeResponse(req, `{}`)
					resp.Header.Set("app_auth", "fixture-note-auth")
					return resp, nil
				case "/noteServer/api/createNote.do":
					payload := makewishNonexchangePayload(t, req)
					noteID, _ = payload["noteid"].(string)
					if noteID == "" || req.Header.Get("app_auth") != "fixture-note-auth" || payload["userphone"] != "fixture-phone" {
						t.Fatal("missing real note or account context")
					}
					if !success {
						return makewishNonexchangeResponse(req, `{"code":123,"msg":"fixture-private-token"}`), nil
					}
					return makewishNonexchangeResponse(req, `{"code":0}`), nil
				case "/noteServer/api/moveToRecycleBin.do":
					payload := makewishNonexchangePayload(t, req)
					if !success || !reflect.DeepEqual(payload["noteids"], []interface{}{map[string]interface{}{"noteid": noteID}}) {
						t.Fatal("deleted unrelated note")
					}
					return makewishNonexchangeResponse(req, `{"code":0}`), nil
				case "/ycloud/makewish/task/page/click":
					if !success || len(events) != 4 || makewishNonexchangePayload(t, req)["taskId"] != float64(69002) {
						t.Fatal("registered failed/incomplete note action")
					}
					return makewishNonexchangeResponse(req, `{"code":0}`), nil
				default:
					t.Fatalf("unexpected request: %s", req.URL.Path)
				}
				return nil, nil
			}
			err := task.Run()
			if (err == nil) != success || task.Pending() == success || (err != nil && strings.Contains(err.Error(), "fixture-private-token")) {
				t.Fatalf("events=%v pending=%v err=%v", events, task.Pending(), err)
			}
			wantEvents := 2
			if success {
				wantEvents = 4
			}
			if len(events) != wantEvents {
				t.Fatalf("events=%v", events)
			}
		})
	}
}

func TestMakeWishNonexchangeAIReusesExistingImageActionsOnlyWhenOptedIn(t *testing.T) {
	for _, tc := range []struct{ code, endpoint string }{
		{"AI_ERASE", "/api/image/edit/erasure"},
		{"AI_AVATAR", "/api/image/avatar/cartoon"},
		{"AI_SNAPSHOT", "/api/image/faceswap"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			row := makewishNonexchangeRow(70003, tc.code, true, false)
			rows := []api.MakeWishTask{row, row, makewishNonexchangeRow(70004, tc.code, true, false)}
			task, f := newMakewishNonexchangeFixture(t, rows)
			generated, clicks := 0, 0
			f.handle = func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/advertapi/adv-config/adv-config/AdInfoFilter/getAdInfos":
					if tc.code != "AI_SNAPSHOT" {
						t.Fatal("unexpected template query")
					}
					return makewishNonexchangeResponse(req, `{"returnCode":0,"body":[{"templateId":"7301","materialList":[{"materialUrl":"https://material.fixture.invalid/image.jpg"}]}]}`), nil
				case tc.endpoint:
					generated++
					payload := makewishNonexchangePayload(t, req)
					if tc.code == "AI_SNAPSHOT" && payload["style"] != float64(7301) {
						t.Fatal("snapshot did not use runtime template")
					}
					return makewishNonexchangeResponse(req, `{"code":"0000","data":{"taskId":"fixture-async"}}`), nil
				case "/ycloud/makewish/task/page/click":
					clicks++
					if generated != 1 || makewishNonexchangePayload(t, req)["taskId"] != float64(70002+clicks) {
						t.Fatal("registered before successful image submission or repeated a runtime ID")
					}
					return makewishNonexchangeResponse(req, `{"code":0}`), nil
				default:
					t.Fatalf("unexpected image request: %s", req.URL.Path)
				}
				return nil, nil
			}
			if err := task.Run(); err != nil || !task.Pending() || generated != 1 || clicks != 2 {
				t.Fatalf("generated=%d clicks=%d pending=%v err=%v", generated, clicks, task.Pending(), err)
			}
		})
	}
}

func TestMakeWishNonexchangeBackupV2ReusesRealBackupThenAutoAdvance(t *testing.T) {
	rows := []api.MakeWishTask{makewishNonexchangeRow(71004, "BACKUP_FILE_V2", false, true)}
	task, f := newMakewishNonexchangeFixture(t, rows, makewishNonexchangeFinished(rows))
	var events []string
	f.handle = func(req *http.Request) (*http.Response, error) {
		events = append(events, req.URL.Path)
		if strings.HasPrefix(req.URL.Path, "/hcy/") && (req.Header.Get("x-yun-op-type") != "2" || req.Header.Get("x-yun-sub-op-type") != "200") {
			t.Fatal("not using the existing backup channel")
		}
		switch req.URL.Path {
		case "/hcy/file/create":
			if makewishNonexchangePayload(t, req)["contentType"] != "image/jpeg" {
				t.Fatal("missing real backup photo")
			}
			return makewishNonexchangeResponse(req, `{"success":true,"data":{"fileId":"fixture-photo","rapidUpload":true}}`), nil
		case "/hcy/backup/createSnapshot":
			return makewishNonexchangeResponse(req, `{"success":true,"data":{"fileId":"fixture-snapshot","uploadId":"fixture-upload","rapidUpload":true}}`), nil
		case "/hcy/backup/completeSnapshot":
			if makewishNonexchangePayload(t, req)["fileId"] != "fixture-snapshot" {
				t.Fatal("completed a snapshot not returned by the server")
			}
			return makewishNonexchangeResponse(req, `{"success":true}`), nil
		case "/ycloud/makewish/task/auto-advance":
			if len(events) != 4 || !reflect.DeepEqual(makewishNonexchangePayload(t, req)["advancedTasks"], []interface{}{float64(71004)}) {
				t.Fatal("advanced before real backup succeeded")
			}
			return makewishNonexchangeResponse(req, `{"code":0}`), nil
		default:
			t.Fatalf("unexpected backup request: %s", req.URL.Path)
		}
		return nil, nil
	}
	if err := task.Run(); err != nil || task.Pending() || len(events) != 4 {
		t.Fatalf("events=%v pending=%v err=%v", events, task.Pending(), err)
	}
}

func TestMakeWishNonexchangeLegacyUploadUsesClickFlagWithoutSpuriousAutoAdvance(t *testing.T) {
	row := makewishNonexchangeRow(72005, "UPLOAD_20", true, false)
	row.TaskDescription = "本月累计上传文件20个"
	rows := []api.MakeWishTask{row, row}
	task, f := newMakewishNonexchangeFixture(t, rows, makewishNonexchangeFinished(rows))
	f.handle = func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/ycloud/makewish/task/page/click" || makewishNonexchangePayload(t, req)["taskId"] != float64(row.TaskID) {
			t.Fatalf("unexpected legacy mutation: %s", req.URL.Path)
		}
		return makewishNonexchangeResponse(req, `{"code":0}`), nil
	}
	if err := task.Run(); err != nil || task.Pending() || f.calls["POST /ycloud/makewish/task/page/click"] != 1 {
		t.Fatalf("calls=%v pending=%v err=%v", f.calls, task.Pending(), err)
	}
}

func TestMakeWishNonexchangeCancellationStopsRegistrationSequence(t *testing.T) {
	rows := []api.MakeWishTask{makewishNonexchangeRow(73006, "CLOUD_SIGN_IN", true, false), makewishNonexchangeRow(73007, "DAILY_CHECKIN", false, true)}
	task, f := newMakewishNonexchangeFixture(t, rows)
	f.handle = func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/ycloud/makewish/task/page/click" {
			t.Fatalf("continued after cancellation: %s", req.URL.Path)
		}
		return nil, context.Canceled
	}
	err := task.Run()
	if !errors.Is(err, context.Canceled) || !task.Pending() || f.listCalls != 1 || f.homeCalls != 1 || f.calls["POST /ycloud/makewish/task/page/click"] != 1 {
		t.Fatalf("calls=%v pending=%v err=%v", f.calls, task.Pending(), err)
	}
}

func TestMakeWishNonexchangeRegistrationBudgetIsBounded(t *testing.T) {
	var rows []api.MakeWishTask
	for i := 0; i < makewishMaxTaskRegistrations+3; i++ {
		rows = append(rows, makewishNonexchangeRow(74000+i, "DAILY_CHECKIN", false, true))
	}
	task, f := newMakewishNonexchangeFixture(t, rows)
	f.handle = func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/ycloud/makewish/task/auto-advance" {
			t.Fatalf("unexpected mutation: %s", req.URL.Path)
		}
		payload := makewishNonexchangePayload(t, req)
		ids, _ := payload["advancedTasks"].([]interface{})
		if len(ids) != makewishMaxTaskRegistrations || ids[0] != float64(74000) || ids[len(ids)-1] != float64(74000+makewishMaxTaskRegistrations-1) {
			t.Fatalf("unbounded/incorrect IDs: %#v", ids)
		}
		return makewishNonexchangeResponse(req, `{"code":0}`), nil
	}
	if err := task.Run(); err != nil || !task.Pending() || f.calls["POST /ycloud/makewish/task/auto-advance"] != 1 {
		t.Fatalf("calls=%v pending=%v err=%v", f.calls, task.Pending(), err)
	}
}
