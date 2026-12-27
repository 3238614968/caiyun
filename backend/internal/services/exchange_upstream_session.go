// Exchange upstream session keeps account/device initialization separate from
// the cookie-free HTTP challenge/submission path.
package services

import (
	"caiyun/internal/core/auth"
	"caiyun/internal/core/exchangebrowser"
	corehttp "caiyun/internal/core/http"
	"caiyun/internal/models"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const exchangeBusinessReferer = "https://m.mcloud.139.com/portal/mobilecloud/index.html?path=newsignin"

type exchangeHTTPSession struct {
	client       *http.Client
	deviceID     string
	userAgent    string
	referer      string
	captchaTID   string
	deviceErr    error
	bootstrapErr error
	loggedIn     bool
	cookieFree   bool
}

// Tests replace the whole initializer, never a real account's device data.
var initializeExchangeUpstreamSession = initializeExchangeUpstreamSessionContext

func newExchangeHTTPSession(account *models.ExchangeAccount, authCtx *exchangeAuthContext) *exchangeHTTPSession {
	return newExchangeHTTPSessionContext(context.Background(), account, authCtx)
}

func newExchangeHTTPSessionContext(ctx context.Context, account *models.ExchangeAccount, authCtx *exchangeAuthContext) *exchangeHTTPSession {
	if ctx == nil {
		ctx = context.Background()
	}
	session := &exchangeHTTPSession{
		client: &http.Client{
			Timeout: exchangeRequestTimeout,
			// Neither browser cookies nor a redirected submission belong in the
			// independently authenticated business HTTP session.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		userAgent:  exchangebrowser.DefaultUserAgent,
		referer:    exchangeBusinessReferer,
		cookieFree: true,
	}
	if authCtx == nil {
		session.bootstrapErr = fmt.Errorf("缺少抢兑登录凭据，未提交兑换")
		return session
	}
	if err := ctx.Err(); err != nil {
		session.bootstrapErr = fmt.Errorf("活动初始化已取消，未提交兑换: %w", err)
		return session
	}
	mintCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	fresh, err := initializeExchangeUpstreamSession(mintCtx, account, authCtx)
	if err == nil {
		err = mintCtx.Err()
	}
	if err != nil {
		if mintCtx.Err() != nil {
			session.bootstrapErr = fmt.Errorf("活动会话初始化未完成，未提交兑换: %w", mintCtx.Err())
		} else if errors.Is(err, auth.ErrCredentialExpired) {
			session.bootstrapErr = fmt.Errorf("抢兑账号授权已到期，未提交兑换: %w", auth.ErrCredentialExpired)
		} else if errors.Is(err, errExchangeSessionConfig) {
			session.bootstrapErr = fmt.Errorf("%w，未提交兑换", errExchangeSessionConfig)
		} else {
			// Do not propagate template paths, CDP URLs, response bodies, or credentials.
			session.bootstrapErr = fmt.Errorf("活动会话初始化失败，未提交兑换；请检查账号及所选设备模板或浏览器配置")
		}
		return session
	}
	if strings.TrimSpace(fresh.JWTToken) == "" || strings.TrimSpace(fresh.DeviceID) == "" || strings.TrimSpace(fresh.UserAgent) == "" {
		session.bootstrapErr = fmt.Errorf("活动会话不完整，未提交兑换")
		return session
	}
	if before, after := exchangeUserDomainID(authCtx.jwtToken), exchangeUserDomainID(fresh.JWTToken); before != "" && before != after {
		session.bootstrapErr = fmt.Errorf("活动会话账号不匹配，未提交兑换")
		return session
	}
	if expires := jwtExpiresAt(fresh.JWTToken); !expires.IsZero() && !expires.After(time.Now().Add(15*time.Second)) {
		session.bootstrapErr = fmt.Errorf("活动 JWT 已过期或即将过期，未提交兑换")
		return session
	}
	authCtx.jwtToken = fresh.JWTToken
	// Initialization already consumed its SSO ticket. It must not be replayed
	// by another login or exposed in the business Referer.
	authCtx.ssoToken = ""
	session.deviceID, session.userAgent = fresh.DeviceID, fresh.UserAgent
	session.loggedIn = true
	return session
}

func initializeExchangeBrowserSessionContext(ctx context.Context, phone, authorization string) (exchangebrowser.Session, error) {
	client := corehttp.NewClient()
	client.SetAuth(authorization)
	ssoCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	sso, err := auth.NewAuth(client).QuerySpecTokenForJWTContext(ssoCtx, phone)
	cancel()
	if err != nil || strings.TrimSpace(sso) == "" {
		if errors.Is(err, auth.ErrCredentialExpired) {
			return exchangebrowser.Session{}, auth.ErrCredentialExpired
		}
		if ctx.Err() != nil {
			return exchangebrowser.Session{}, ctx.Err()
		}
		return exchangebrowser.Session{}, fmt.Errorf("获取活动页面单次 SSO 失败")
	}
	return exchangebrowser.Mint(ctx, sso)
}

func ensureExchangeSessionLogin(ctx context.Context, session *exchangeHTTPSession, credentials *exchangeAuthContext) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if session == nil {
		return fmt.Errorf("缺少活动 HTTP 会话，未提交兑换")
	}
	if session.bootstrapErr != nil {
		return session.bootstrapErr
	}
	if session.deviceErr != nil {
		return session.deviceErr
	}
	if credentials == nil || !session.loggedIn {
		return fmt.Errorf("活动会话尚未初始化，未提交兑换")
	}
	return nil
}

func exchangeBusinessClient(session *exchangeHTTPSession) *http.Client {
	if !session.cookieFree {
		return session.client
	}
	client := *session.client
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

func buildExchangeHeaders(authCtx *exchangeAuthContext, session *exchangeHTTPSession, extra map[string]string) map[string]string {
	userAgent := exchangebrowser.DefaultUserAgent
	if session != nil && session.userAgent != "" {
		userAgent = session.userAgent
	}
	headers := map[string]string{
		"Content-Type": "application/json;charset=UTF-8",
		"User-Agent":   userAgent,
		"activityId":   exchangeActivityID,
		"Origin":       "https://m.mcloud.139.com",
		"Referer":      exchangeBusinessReferer,
	}
	if authCtx != nil && authCtx.jwtToken != "" {
		headers["jwtToken"] = authCtx.jwtToken
	}
	for key, value := range extra {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "cookie", "authorization", "x-yun-tid", "deviceid", "isdeviceid":
			continue
		}
		if strings.TrimSpace(value) != "" {
			headers[key] = value
		}
	}
	return headers
}

func exchangeUserDomainID(token string) string {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var body struct {
		Sub interface{} `json:"sub"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ""
	}
	switch sub := body.Sub.(type) {
	case map[string]interface{}:
		if value, ok := sub["userDomainId"].(string); ok {
			return strings.TrimSpace(value)
		}
	case string:
		var nested map[string]interface{}
		if err := json.Unmarshal([]byte(sub), &nested); err == nil {
			if value, ok := nested["userDomainId"].(string); ok {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}
