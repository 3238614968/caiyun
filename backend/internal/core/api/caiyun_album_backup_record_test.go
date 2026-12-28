package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
)

func TestAlbumBackupRecordQueryEncodesEachAccount(t *testing.T) {
	for _, phone := range []string{"13800000001", "13800000002"} {
		t.Run(phone, func(t *testing.T) {
			calls := 0
			client := corehttp.NewClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.Host != "middle.yun.139.com" || req.URL.Path != "/openapi/albumAutoBackup/getStatus" {
					t.Fatal("record query used an unexpected endpoint or method")
				}
				if req.Header.Get("version") != "V1.1" {
					t.Fatal("record query lost its native API version")
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatal(err)
				}
				var payload map[string]string
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Fatal(err)
				}
				if len(payload) != 2 || payload["encodeType"] != "2" || payload["encodeData"] == "" {
					t.Fatal("record query must contain only the encoded account and encoding type")
				}
				if strings.Contains(string(body), phone) {
					t.Fatal("record query exposed a plaintext account")
				}
				decoded, err := DecryptWithIV(caixunClientKeyRelease, payload["encodeData"])
				if err != nil || decoded != phone {
					t.Fatal("record query did not encode the current account")
				}
				return mailTestResponse(req, http.StatusOK, `{"resultCode":"200","resultData":{"exist":true,"status":1}}`), nil
			})))
			response, err := NewCaiyunAPI(client).AlbumAutoBackupStatus(" " + phone + " ")
			if err != nil || response == nil || fmt.Sprint(response.Code) != "0" {
				t.Fatalf("record query failed: err=%v", err)
			}
			if calls != 1 {
				t.Fatalf("requests=%d want=1", calls)
			}
		})
	}
}

func TestAlbumBackupRecordQueryRejectsMissingAccountBeforeRequest(t *testing.T) {
	client := corehttp.NewClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatal("missing account caused an upstream request")
		return nil, nil
	})))
	for _, phone := range []string{"", " \t\n"} {
		if _, err := NewCaiyunAPI(client).AlbumAutoBackupStatus(phone); err == nil {
			t.Fatal("missing account was accepted")
		}
	}
}
