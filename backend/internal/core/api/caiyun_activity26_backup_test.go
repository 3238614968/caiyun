package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

func TestActivity26BackupUploadsRealPhotoArchiveAndOnlyRecyclesOwnedPhoto(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		name := "confirmed"
		if uncertain {
			name = "uncertain"
		}
		t.Run(name, func(t *testing.T) {
			created, completed, recycled, puts := 0, 0, 0, 0
			snapshotHash := ""
			client := activity26ExperienceClient(activity26Transport(func(r *http.Request) (*http.Response, error) {
				activity26AssertExperienceHeaders(t, r, "10000023", "v1")
				if r.URL.Host != "personal-kd-njs.yun.139.com" {
					t.Fatal("backup sent native credentials to media host")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(r.URL.Path, "recyclebin") && (r.Header.Get("x-yun-op-type") != "2" || r.Header.Get("x-yun-sub-op-type") != "200") {
					t.Fatal("photo or snapshot lost its real backup operation tag")
				}
				switch r.URL.Path {
				case "/hcy/file/create":
					return activity26Response(r, 200, `{"code":"0000","data":{"fileId":"fixture-photo-new","uploadId":"fixture-photo-upload","partInfos":[{"uploadUrl":"https://eos.fixture.invalid/photo"}]}}`), nil
				case "/hcy/file/complete":
					return activity26Response(r, 200, `{"code":"0000","data":{}}`), nil
				case "/hcy/backup/createSnapshot":
					created++
					if uncertain {
						return nil, errors.New("fixture-private-server-error")
					}
					snapshotHash, _ = payload["contentHash"].(string)
					if payload["count"] != float64(1) || payload["fileExtension"] != "zip" {
						t.Fatal("snapshot does not describe its actual archive")
					}
					return activity26Response(r, 200, `{"code":"0000","data":{"fileId":"fixture-snapshot-new","uploadId":"fixture-snapshot-upload","partInfos":[{"uploadUrl":"https://eos.fixture.invalid/snapshot"}]}}`), nil
				case "/hcy/backup/completeSnapshot":
					completed++
					if payload["fileId"] != "fixture-snapshot-new" || payload["uploadId"] != "fixture-snapshot-upload" || payload["contentHash"] != snapshotHash {
						t.Fatal("snapshot completion lost runtime identity")
					}
					return activity26Response(r, 200, `{"code":"0000","data":{}}`), nil
				case "/hcy/recyclebin/batchTrash":
					recycled++
					ids, _ := payload["fileIds"].([]any)
					if len(ids) != 1 || ids[0] != "fixture-photo-new" {
						t.Fatal("cleanup touched an unowned file or backup")
					}
					return activity26Response(r, 200, `{"code":"0000","data":{}}`), nil
				default:
					t.Fatalf("unknown backup path %s", r.URL.Path)
					return nil, nil
				}
			}))
			media := activity26ExperienceMedia{upload: func(ctx context.Context, url string, content []byte) error {
				puts++
				if strings.HasSuffix(url, "/snapshot") {
					if sha256Hex(content) != snapshotHash {
						t.Fatal("archive content hash did not match submitted bytes")
					}
					archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
					if err != nil || len(archive.File) != 1 {
						t.Fatal("snapshot is not a real single-photo archive")
					}
					reader, err := archive.File[0].Open()
					if err != nil {
						t.Fatal(err)
					}
					defer reader.Close()
					if _, err := png.Decode(reader); err != nil {
						t.Fatal("snapshot did not contain the actual photo")
					}
				} else if _, err := png.Decode(bytes.NewReader(content)); err != nil {
					t.Fatal("backup upload is not an actual image")
				}
				return nil
			}}
			result, err := NewCaiyunAPI(client).activity26BackupWithMedia(context.Background(), media)
			if uncertain {
				if !errors.Is(err, ErrActivity26OutcomeUnknown) || strings.Contains(err.Error(), "fixture-private") || created != 1 || completed != 0 || recycled != 1 || puts != 1 {
					t.Fatalf("uncertain snapshot replayed or leaked: %v", err)
				}
			} else if err != nil || result == nil || !result.Performed || created != 1 || completed != 1 || recycled != 1 || puts != 2 {
				t.Fatalf("backup chain was not confirmed: %v", err)
			}
		})
	}
}
