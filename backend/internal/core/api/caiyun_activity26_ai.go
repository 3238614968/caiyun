package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	corehttp "caiyun/internal/core/http"

	"github.com/google/uuid"
)

// Performed means the real operation was accepted, never that its activity task
// completed. Only a subsequent task-list read may establish completion.
type Activity26ActionResult struct {
	Performed bool
	Message   string
}

func (api *CaiyunAPI) activity26DeviceHeaders() (map[string]string, error) {
	if api == nil || api.client == nil {
		return nil, errors.New("活动客户端未初始化")
	}
	auth := api.client.GetBasicAuthorization()
	info := strings.TrimSpace(api.client.GetClientInfo())
	if auth == "" || info == "" {
		return nil, errors.New("活动缺少当前账号原生认证或设备资料")
	}
	parts := strings.Split(info, "|")
	if len(parts) < 9 || parts[5] == "" || parts[8] == "" {
		return nil, errors.New("活动设备资料不完整")
	}
	return map[string]string{
		"Authorization": auth, "Content-Type": "application/json", "Accept": "application/json",
		"User-Agent": api.client.GetUserAgent(), "x-yun-client-info": info, "x-DeviceInfo": info,
		"x-yun-user-agent":  "android|" + parts[5] + "|" + parts[8] + "|mCloud" + activity26Version + "-032",
		"x-yun-api-version": "v1", "x-yun-app-channel": "101", "x-yun-uni": api.client.GetUserDomainID(),
		"x-yun-tid": uuid.NewString(), "Origin": "https://yun.139.com", "Referer": "https://yun.139.com/",
		"X-Requested-With": "com.chinamobile.mcloud",
	}, nil
}

func (api *CaiyunAPI) activity26AIRawContext(ctx context.Context, method, path string, payload any, stream bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if (method != "GET" && method != "POST") || !strings.HasPrefix(path, "/api/") || strings.ContainsAny(path, "\\\r\n") || strings.Contains(path, "://") {
		return "", errors.New("AI活动接口路径无效")
	}
	headers, err := api.activity26DeviceHeaders()
	if err != nil {
		return "", err
	}
	if headers["x-yun-uni"] == "" {
		return "", errors.New("AI活动缺少当前账号用户标识")
	}
	timeout := 60 * time.Second
	if stream {
		headers["Accept"] = "text/event-stream, application/json"
		timeout = 90 * time.Second
	}
	response, err := api.client.RequestWithContextOptions(ctx, method, AIYunURL+path, headers, payload,
		corehttp.WithoutDefaultHeaders(), corehttp.WithoutCookieJar(), corehttp.WithoutRetries(), corehttp.WithoutRedirects(), corehttp.WithRequestTimeout(timeout))
	write := method == "POST"
	switch path {
	case "/api/videosec/videocreation/config/get", "/api/videosec/videocreation/task/estimate", "/api/openclaw/list", "/api/adapter/assistant/agent/list":
		write = false
	}
	unknown := func() (string, error) {
		if write {
			if ctx.Err() != nil {
				return "", errors.Join(ErrActivity26OutcomeUnknown, ctx.Err())
			}
			return "", ErrActivity26OutcomeUnknown
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("AI活动读取未确认")
	}
	if err != nil {
		return unknown()
	}
	body, err := api.client.ReadResponseBody(response)
	if err != nil || response.StatusCode != 200 {
		return unknown()
	}
	if !stream {
		if _, err := activity26AIData("AI活动", body); err != nil {
			var business *ActivityBusinessError
			if errors.As(err, &business) {
				return "", err
			}
			return unknown()
		}
	}
	return body, nil
}

func activity26AIData(operation, body string) (json.RawMessage, error) {
	var envelope struct {
		Code   json.RawMessage `json:"code"`
		Data   json.RawMessage `json:"data"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal([]byte(body), &envelope) != nil || len(envelope.Code) == 0 {
		return nil, errors.New("AI活动响应格式无效")
	}
	code := strings.TrimSpace(string(envelope.Code))
	if strings.HasPrefix(code, "\"") {
		if json.Unmarshal(envelope.Code, &code) != nil {
			return nil, errors.New("AI活动响应业务码无效")
		}
	}
	value, err := strconv.ParseInt(code, 10, 64)
	if err != nil || (value == 0 && code != "0" && code != "0000") {
		return nil, errors.New("AI活动响应业务码无效")
	}
	if value != 0 {
		return nil, &ActivityBusinessError{Operation: operation, Code: strconv.FormatInt(value, 10), Message: "服务端未受理；未自动重试"}
	}
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		return envelope.Data, nil
	}
	return envelope.Result, nil
}
