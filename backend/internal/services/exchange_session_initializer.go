package services

import (
	"caiyun/internal/core/auth"
	"caiyun/internal/core/exchangebrowser"
	"caiyun/internal/core/shumei"
	"caiyun/internal/models"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var errExchangeSessionConfig = errors.New("抢兑会话配置无效；请检查 CAIYUN_EXCHANGE_SESSION_MODE 和可读的 CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE")

type exchangeSessionConfig struct {
	mode     string
	template []byte
}

// Auto selects from configuration only. A failed template/login/device request
// never falls back to a different provider or consumes another SSO ticket.
func loadExchangeSessionConfig() (exchangeSessionConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("CAIYUN_EXCHANGE_SESSION_MODE")))
	path := strings.TrimSpace(os.Getenv("CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE"))
	if mode == "" || mode == "auto" {
		mode = "browser"
		if path != "" {
			mode = "template"
		}
	}
	config := exchangeSessionConfig{mode: mode}
	switch mode {
	case "browser":
		return config, nil
	case "template":
		if path == "" {
			return exchangeSessionConfig{}, errExchangeSessionConfig
		}
	default:
		return exchangeSessionConfig{}, errExchangeSessionConfig
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > shumei.MaxDeviceTemplateBytes {
		return exchangeSessionConfig{}, errExchangeSessionConfig
	}
	file, err := os.Open(path)
	if err != nil {
		return exchangeSessionConfig{}, errExchangeSessionConfig
	}
	defer file.Close()
	config.template, err = io.ReadAll(io.LimitReader(file, shumei.MaxDeviceTemplateBytes+1))
	if err != nil || shumei.ValidateDeviceTemplate(config.template) != nil {
		return exchangeSessionConfig{}, errExchangeSessionConfig
	}
	return config, nil
}

func initializeExchangeUpstreamSessionContext(ctx context.Context, account *models.ExchangeAccount, credentials *exchangeAuthContext) (exchangebrowser.Session, error) {
	return initializeExchangeSessionWithClient(ctx, account, credentials, nil)
}

func initializeExchangeSessionWithClient(ctx context.Context, account *models.ExchangeAccount, credentials *exchangeAuthContext, client *http.Client) (exchangebrowser.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return exchangebrowser.Session{}, err
	}
	config, err := loadExchangeSessionConfig()
	if err != nil {
		return exchangebrowser.Session{}, err
	}
	if credentials == nil || strings.TrimSpace(credentials.authorization) == "" {
		return exchangebrowser.Session{}, fmt.Errorf("缺少刷新活动会话所需的账号授权")
	}
	phone := ""
	if account != nil {
		phone = strings.TrimSpace(account.Phone)
	}
	if parsed, err := auth.ParseToken(credentials.authorization); err == nil && parsed.Phone != "" {
		if phone != "" && phone != parsed.Phone {
			return exchangebrowser.Session{}, fmt.Errorf("账号授权与抢兑账号不匹配")
		}
		phone = parsed.Phone
	}
	if phone == "" {
		return exchangebrowser.Session{}, fmt.Errorf("缺少活动会话对应的账号")
	}
	if config.mode == "browser" {
		return initializeExchangeBrowserSessionContext(ctx, phone, credentials.authorization)
	}
	jwt, err := auth.LoginExchange(ctx, client, credentials.authorization, phone, exchangebrowser.DefaultUserAgent)
	if err != nil {
		return exchangebrowser.Session{}, err
	}
	if before, after := exchangeUserDomainID(credentials.jwtToken), exchangeUserDomainID(jwt); before != "" && before != after {
		return exchangebrowser.Session{}, fmt.Errorf("活动会话账号不匹配")
	}
	if expires := jwtExpiresAt(jwt); !expires.IsZero() && !expires.After(time.Now().Add(15*time.Second)) {
		return exchangebrowser.Session{}, fmt.Errorf("活动 JWT 已过期或即将过期")
	}
	deviceCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	deviceID, err := shumei.FetchDeviceIDWithTemplate(deviceCtx, client, "", config.template)
	if err != nil {
		return exchangebrowser.Session{}, err
	}
	return exchangebrowser.Session{JWTToken: jwt, DeviceID: deviceID, UserAgent: exchangebrowser.DefaultUserAgent}, nil
}
