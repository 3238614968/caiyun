package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// LoginExchange obtains a new, single-use 001005 SSO ticket and consumes it
// exactly once at the exchange H5 gateway. Neither step uses a cookie jar or
// the native cloud client's default headers. Other activities keep their login.
func LoginExchange(ctx context.Context, client *http.Client, authorization, phone, userAgent string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(authorization) == "" || strings.TrimSpace(phone) == "" || strings.TrimSpace(userAgent) == "" {
		return "", errors.New("抢兑登录缺少账号授权或客户端信息")
	}
	var issued SpecTokenResp
	if err := exchangeAuthJSON(ctx, client, authQuerySpecTokenURL,
		map[string]any{"account": phone, "toSourceId": authTargetSourceID},
		map[string]string{"Authorization": ensureBasicAuth(authorization), "User-Agent": "okhttp/4.12.0", "Content-Type": "application/json"}, &issued); err != nil {
		return "", err
	}
	sso, err := issued.issuedTicket(authTargetSourceID)
	if errors.Is(err, ErrCredentialExpired) {
		return "", fmt.Errorf("抢兑单次 SSO 签发失败: %w", ErrCredentialExpired)
	}
	if err != nil || strings.TrimSpace(sso) == "" {
		return "", errors.New("抢兑单次 SSO 签发失败")
	}
	requestID, err := uuid.NewRandom()
	if err != nil {
		return "", errors.New("抢兑登录随机源不可用")
	}
	nonce, err := uuid.NewRandom()
	if err != nil {
		return "", errors.New("抢兑登录随机源不可用")
	}
	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	var login TyrzLoginResp
	if err := exchangeAuthJSON(ctx, client, "https://m.mcloud.139.com/ycloud/auth-service/auth/tyrzLogin",
		map[string]any{"token": sso, "openAccount": 0, "marketName": "sign_in_3", "sourceId": authTargetSourceID},
		map[string]string{
			"User-Agent": userAgent, "Content-Type": "application/json;charset=UTF-8",
			"Origin": "https://m.mcloud.139.com", "Referer": "https://m.mcloud.139.com/portal/newsignin/index.html",
			"x-request-id": requestID.String(), "x-timestamp": timestamp, "x-nonce": nonce.String(),
			"x-signature": h5AuthSignature(requestID.String(), timestamp, nonce.String()),
		}, &login); err != nil {
		return "", err
	}
	if login.Code == nil || *login.Code != 0 || strings.TrimSpace(login.Result.Token) == "" {
		return "", errors.New("抢兑 H5 登录未成功")
	}
	return login.Result.Token, nil
}

func exchangeAuthJSON(ctx context.Context, client *http.Client, endpoint string, payload any, headers map[string]string, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("抢兑登录请求格式无效")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("抢兑登录地址无效")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	if client == nil {
		client = http.DefaultClient
	}
	isolated := *client
	isolated.Jar = nil
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := isolated.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// net/url.Error and arbitrary transport errors may contain credentials.
		return errors.New("抢兑登录请求失败")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("抢兑登录 HTTP 状态异常: %d", response.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("抢兑登录响应读取失败或超过限制")
	}
	if err := json.Unmarshal(data, result); err != nil {
		return errors.New("抢兑登录响应格式无效")
	}
	return nil
}
