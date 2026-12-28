package tasks

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"caiyun/internal/core/api"
)

func TestMakeWishNonexchangeEventActionsDoNotRequireRegistrationFlags(t *testing.T) {
	for _, code := range []string{"AI_CAMERA", "BACKUP_FILE", "BACKUP_FILE_V2", "PC_UPLOAD"} {
		for _, state := range []string{"FINISH", "WAIT", "missing"} {
			t.Run(code+"/"+state, func(t *testing.T) {
				row := makewishNonexchangeRow(75001, code, false, false)
				other := row
				other.TaskID++
				if code == "BACKUP_FILE" {
					other.TaskCode = "BACKUP_FILE_V2"
				}
				rows := []api.MakeWishTask{row, row, other}
				latest := rows
				if state == "FINISH" {
					latest = makewishNonexchangeFinished(rows)
				} else if state == "missing" {
					latest = nil
				}
				task, f := newMakewishNonexchangeFixture(t, rows, latest)
				var events []string
				f.handle = func(req *http.Request) (*http.Response, error) {
					events = append(events, req.URL.Path)
					switch req.URL.Path {
					case "/hcy/file/create":
						payload := makewishNonexchangePayload(t, req)
						if size, _ := payload["size"].(float64); size <= 0 {
							t.Fatal("event action did not create real content")
						}
						return makewishNonexchangeResponse(req, `{"success":true,"data":{"fileId":"fixture-event-file","rapidUpload":true}}`), nil
					case "/api/image/aiRecognize":
						payload := makewishNonexchangePayload(t, req)
						if code != "AI_CAMERA" || payload["fileId"] != "fixture-event-file" || payload["sendType"] != "3" {
							t.Fatal("recognition did not use this run's real upload")
						}
						return makewishNonexchangeResponse(req, `{"success":true,"code":"0000"}`), nil
					case "/api/outer/assistant/chat/v2/add":
						return makewishNonexchangeResponse(req, "data: {\"code\":\"0000\"}\n\n"), nil
					case "/hcy/recyclebin/batchTrash":
						if !reflect.DeepEqual(makewishNonexchangePayload(t, req)["fileIds"], []interface{}{"fixture-event-file"}) {
							t.Fatal("camera cleanup selected an unrelated resource")
						}
						return makewishNonexchangeResponse(req, `{"success":true,"code":"0000"}`), nil
					case "/hcy/backup/createSnapshot":
						return makewishNonexchangeResponse(req, `{"success":true,"data":{"fileId":"fixture-event-snapshot","uploadId":"fixture-event-upload","rapidUpload":true}}`), nil
					case "/hcy/backup/completeSnapshot":
						if makewishNonexchangePayload(t, req)["fileId"] != "fixture-event-snapshot" {
							t.Fatal("backup completed an unrelated snapshot")
						}
						return makewishNonexchangeResponse(req, `{"success":true}`), nil
					default:
						t.Fatalf("event-only action must not register or use another route: %s", req.URL.Path)
						return nil, nil
					}
				}
				if err := task.Run(); err != nil || task.Pending() != (state != "FINISH") || f.listCalls != 2 || f.homeCalls != 2 {
					t.Fatalf("pending=%v lists=%d homes=%d err=%v", task.Pending(), f.listCalls, f.homeCalls, err)
				}
				want := []string{"/hcy/file/create"}
				switch code {
				case "AI_CAMERA":
					want = append(want, "/api/image/aiRecognize", "/api/outer/assistant/chat/v2/add", "/hcy/recyclebin/batchTrash")
				case "BACKUP_FILE", "BACKUP_FILE_V2":
					want = append(want, "/hcy/backup/createSnapshot", "/hcy/backup/completeSnapshot")
				}
				if !reflect.DeepEqual(events, want) {
					t.Fatalf("action was skipped or replayed: events=%v want=%v", events, want)
				}
				if strings.Contains(task.Message(), "fixture-event-") {
					t.Fatal("task message exposed a private resource identifier")
				}
			})
		}
	}
}

func TestMakeWishNonexchangeEventActionsStillRequireServerAvailability(t *testing.T) {
	for _, code := range []string{"AI_CAMERA", "BACKUP_FILE", "PC_UPLOAD"} {
		for _, tc := range []struct{ state, availability string }{
			{"DISABLED", "AVAILABLE"}, {"FINISH", "AVAILABLE"}, {"UNKNOWN", "AVAILABLE"},
			{"WAIT", "UNAVAILABLE"}, {"WAIT", "LOCKED"},
		} {
			t.Run(fmt.Sprintf("%s/%s/%s", code, tc.state, tc.availability), func(t *testing.T) {
				row := makewishNonexchangeRow(75003, code, false, false)
				row.TaskState, row.ViewAvailability = tc.state, tc.availability
				task, f := newMakewishNonexchangeFixture(t, []api.MakeWishTask{row})
				f.handle = func(req *http.Request) (*http.Response, error) {
					t.Fatalf("server-gated event action executed: %s", req.URL.Path)
					return nil, nil
				}
				if err := task.Run(); err != nil || task.Pending() != (tc.state != "FINISH") {
					t.Fatalf("pending=%v err=%v", task.Pending(), err)
				}
			})
		}
	}
}

func TestMakeWishNonexchangeUncertainEventActionIsNotReplayedViaRegistration(t *testing.T) {
	rows := []api.MakeWishTask{
		makewishNonexchangeRow(75004, "PC_UPLOAD", false, false),
		makewishNonexchangeRow(75005, "PC_UPLOAD", true, true),
	}
	task, f := newMakewishNonexchangeFixture(t, rows)
	f.handle = func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/hcy/file/create" {
			t.Fatalf("uncertain event was followed by another write: %s", req.URL.Path)
		}
		return nil, errors.New("fixture-private-resource outcome unknown")
	}
	if err := task.Run(); err == nil || !task.Pending() || f.calls["POST /hcy/file/create"] != 1 || strings.Contains(err.Error(), "fixture-private-resource") {
		t.Fatalf("pending=%v creates=%d err=%v", task.Pending(), f.calls["POST /hcy/file/create"], err)
	}
}
