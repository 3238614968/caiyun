package shumei

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const MaxDeviceTemplateBytes = 64 << 10

var ErrDeviceTemplate = errors.New("设备模板无效或包含账号凭据")

// ValidateDeviceTemplate accepts an already prepared SDK field object. It does
// not derive a fingerprint, decrypt a capture, or load any account credentials.
func ValidateDeviceTemplate(data []byte) error {
	_, err := decodeDeviceTemplate(data)
	return err
}

func decodeDeviceTemplate(data []byte) (map[string]json.RawMessage, error) {
	if len(data) == 0 || len(data) > MaxDeviceTemplateBytes {
		return nil, ErrDeviceTemplate
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&fields); err != nil || len(fields) == 0 {
		return nil, ErrDeviceTemplate
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, ErrDeviceTemplate
	}
	var smid *string
	if err := json.Unmarshal(fields["smid"], &smid); err != nil || smid == nil {
		return nil, ErrDeviceTemplate
	}
	for key := range fields {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "authorization", "auth", "jwttoken", "token", "password", "cookie", "cookies", "phone", "account":
			return nil, ErrDeviceTemplate
		}
	}
	return fields, nil
}

// templateDeviceProfile preserves supplied SDK fields without running their
// field-obfuscation/checksum transformation for a second time.
func templateDeviceProfile(template []byte, uid, smid string) ([]byte, error) {
	fields, err := decodeDeviceTemplate(template)
	if err != nil {
		return nil, err
	}
	fields["smid"], _ = json.Marshal(smid)
	var plain bytes.Buffer
	encoder := json.NewEncoder(&plain)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(fields); err != nil {
		return nil, ErrDeviceTemplate
	}
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	writer.Header.OS = 3
	if _, err := writer.Write(bytes.TrimSuffix(plain.Bytes(), []byte{'\n'})); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	encoded, err := sdkAES(base64.StdEncoding.EncodeToString(compressed.Bytes()), md5Hex(uid)[:16])
	if err != nil {
		return nil, err
	}
	ep, err := rsaEncrypt(uid)
	if err != nil {
		return nil, err
	}
	return json.Marshal(deviceProfileRequest{AppID: appID, Organization: organization, EP: ep, Data: encoded, OS: "web", Encode: 5, Compress: 2})
}

// FetchDeviceIDWithTemplate uses a user-configured local SDK template. The
// caller's cookie jar is never read or updated; only the server's ID is returned.
func FetchDeviceIDWithTemplate(ctx context.Context, client *http.Client, endpoint string, template []byte) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	uid, err := uuid.NewRandom()
	if err != nil {
		return "", errors.New("设备会话随机源不可用")
	}
	localID, err := uuid.NewRandom()
	if err != nil {
		return "", errors.New("设备会话随机源不可用")
	}
	smid := time.Now().Format("20060102150405") + strings.ReplaceAll(localID.String(), "-", "")
	payload, err := templateDeviceProfile(template, uid.String(), smid)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = defaultDeviceProfileURL
	}
	if client == nil {
		client = http.DefaultClient
	}
	isolated := *client
	isolated.Jar = nil
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("设备会话地址无效")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://m.mcloud.139.com")
	request.Header.Set("Referer", "https://m.mcloud.139.com/")
	response, err := isolated.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("设备模板请求失败")
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body, 1<<20)
	if err != nil {
		return "", errors.New("设备模板响应读取失败")
	}
	var result deviceProfileResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", errors.New("设备模板响应格式无效")
	}
	if response.StatusCode != http.StatusOK || result.Code != 1100 || strings.TrimSpace(result.Detail.DeviceID) == "" {
		return "", fmt.Errorf("设备模板请求未成功: http_status=%d code=%d", response.StatusCode, result.Code)
	}
	return "B" + strings.TrimSpace(result.Detail.DeviceID), nil
}
