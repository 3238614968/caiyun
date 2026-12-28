package tasks

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestAlbumBackupRecordDoesNotInferOrReportDeviceState(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		{"remembered-on", `{"exist":true,"status":1}`},
		{"remembered-off", `{"exist":true,"status":0}`},
		{"remembered-unspecified", `{"exist":true,"status":null}`},
		{"no-match", `{"exist":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An old global value must not become an observation for either device.
			t.Setenv("CAIYUN_ALBUM_BACKUP_STATUS", "1")
			for _, phone := range []string{"13800000001", "13800000002"} {
				t.Setenv("CAIYUN_ALBUM_BACKUP_STATUS_"+phone, "")
				calls := 0
				client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					if req.URL.Path != "/openapi/albumAutoBackup/getStatus" {
						t.Fatal("a marketing record triggered a device-state write or activity completion")
					}
					var payload map[string]string
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					if len(payload) != 2 || payload["encodeType"] != "2" || payload["encodeData"] == "" {
						t.Fatal("task did not provide its encoded account identity")
					}
					return hiddenRewardReply(req, `{"resultCode":"200","resultData":`+tc.data+`}`), nil
				})))
				task := NewAlbumBackupReportTask(client, nil).SetAccountContext(phone, "fixture-auth")
				if err := task.Run(); err != nil {
					t.Fatal(err)
				}
				if calls != 1 {
					t.Fatalf("requests=%d want=1", calls)
				}
				if !strings.Contains(task.Message(), "不能证明设备已开启自动备份") {
					t.Fatal("task presented a marketing record as a live device state")
				}
			}
		})
	}
}

func TestAlbumBackupRecordTaskRequiresAccountBeforeRequest(t *testing.T) {
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Fatal("task with no account made an upstream request")
		return nil, nil
	})))
	if err := NewAlbumBackupReportTask(client, nil).Run(); err == nil {
		t.Fatal("task with no account silently succeeded")
	}
}
