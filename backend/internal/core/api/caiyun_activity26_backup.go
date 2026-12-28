package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"
)

func (api *CaiyunAPI) Activity26BackupContext(ctx context.Context) (*Activity26ActionResult, error) {
	return api.activity26BackupWithMedia(ctx, activity26ExperienceMedia{})
}

// This uploads an actual new photo and an actual archive before completing the
// snapshot. It does not report a fabricated device switch or an arbitrary event.
func (api *CaiyunAPI) activity26BackupWithMedia(ctx context.Context, media activity26ExperienceMedia) (result *Activity26ActionResult, runErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	photo, err := GenerateUniqueSampleJPEG(600, 800)
	if err != nil {
		return nil, errors.New("备份照片生成失败")
	}
	photo, err = activity26UniqueWorkstationPNG(photo)
	if err != nil {
		return nil, err
	}
	owned, err := api.activity26UploadImage(ctx, photo, media, true)
	if owned != "" {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := api.activity26RecycleWorkstation(cleanup, owned); err != nil {
				runErr = errors.Join(runErr, errors.New("本次备份临时照片回收待确认"), err)
			}
		}()
	}
	if err != nil {
		return nil, err
	}
	if owned == "" {
		return nil, ErrActivity26OutcomeUnknown
	}
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("photo.png")
	if err != nil {
		return nil, errors.New("备份归档创建失败")
	}
	if _, err = entry.Write(photo); err != nil {
		return nil, errors.New("备份归档写入失败")
	}
	if err = writer.Close(); err != nil {
		return nil, errors.New("备份归档封装失败")
	}
	content := archive.Bytes()
	hash := sha256Hex(content)
	size := len(content)
	headers, err := api.activity26FileHeaders()
	if err != nil {
		return nil, err
	}
	headers["x-yun-op-type"], headers["x-yun-sub-op-type"] = "2", "200"
	create := map[string]any{
		"contentHash": hash, "contentHashAlgorithm": "SHA256", "count": 1, "fileExtension": "zip",
		"partInfos": []map[string]any{{"end": size, "partNumber": 1, "partSize": size, "start": 0}},
		"size":      size, "timestamp": time.Now().UnixMilli(),
	}
	body, err := api.activity26ExperienceRaw(ctx, "创建真实备份快照", activity26FileOrigin+"/hcy/backup/createSnapshot", headers, create, true, 30*time.Second)
	if err != nil {
		return nil, err
	}
	data, err := activity26NativeFileData("创建真实备份快照", body, true)
	if err != nil {
		return nil, err
	}
	var snapshot struct {
		FileID      string `json:"fileId"`
		UploadID    string `json:"uploadId"`
		RapidUpload bool   `json:"rapidUpload"`
		PartInfos   []struct {
			URL string `json:"uploadUrl"`
		} `json:"partInfos"`
	}
	if json.Unmarshal(data, &snapshot) != nil || snapshot.FileID == "" || snapshot.UploadID == "" || snapshot.RapidUpload || len(snapshot.PartInfos) != 1 || snapshot.PartInfos[0].URL == "" {
		return nil, ErrActivity26OutcomeUnknown
	}
	put := media.upload
	if put == nil {
		put = activity26PutMediaContext
	}
	if err := put(ctx, snapshot.PartInfos[0].URL, content); err != nil {
		return nil, ErrActivity26OutcomeUnknown
	}
	complete := map[string]any{
		"contentHash": hash, "contentHashAlgorithm": "SHA256", "count": 1, "fileId": snapshot.FileID,
		"size": size, "timestamp": time.Now().UnixMilli(), "uploadId": snapshot.UploadID,
	}
	body, err = api.activity26ExperienceRaw(ctx, "完成真实备份快照", activity26FileOrigin+"/hcy/backup/completeSnapshot", headers, complete, true, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if _, err = activity26NativeFileData("完成真实备份快照", body, true); err != nil {
		return nil, err
	}
	return &Activity26ActionResult{Performed: true, Message: "照片上传与真实备份快照已受理，自动备份任务以服务端复查为准"}, nil
}
