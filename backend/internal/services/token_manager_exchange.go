package services

import (
	"caiyun/internal/core/auth"
	"caiyun/internal/models"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PrepareExchangeAuthorization loads the current managed account, not a cached
// generic JWT. The exchange initializer owns its fresh single-use SSO/login.
func (tm *TokenManager) PrepareExchangeAuthorization(ctx context.Context, rule *models.ExchangeAccount) (*exchangeAuthContext, error) {
	return tm.prepareExchangeAuthorizationWithRotation(ctx, rule, func(ctx context.Context, account *models.Account) error {
		session := newTokenRefreshSession(account)
		session.jwtToken = account.JWTToken // identity baseline only, never submitted
		return tm.rotateAuthorization(ctx, account, session, time.Now(), true)
	})
}

func (tm *TokenManager) prepareExchangeAuthorizationWithRotation(ctx context.Context, rule *models.ExchangeAccount, rotate func(context.Context, *models.Account) error) (*exchangeAuthContext, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tm == nil || tm.accountRepo == nil || rule == nil || rule.AccountID == 0 {
		return nil, fmt.Errorf("缺少抢兑账号管理配置，未提交兑换")
	}
	lock := tm.accountLock(rule.AccountID)
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	account, err := tm.accountRepo.WithContext(ctx).GetByID(rule.AccountID)
	if err != nil {
		return nil, fmt.Errorf("核对抢兑云盘账号失败，未提交兑换")
	}
	if _, err := exchangeAuthorizationForAccount(rule, account); err != nil {
		return nil, err
	}
	// A successful new login is authoritative for stale/missing expiry metadata.
	// Only a known future lead window causes proactive rotation here.
	if authorizationShouldRotateEarly(accountAuthorizationExpireAt(account), time.Now()) {
		if err := rotate(ctx, account); err != nil {
			return nil, fmt.Errorf("抢兑账号授权更新未完成，未提交兑换")
		}
	}
	return exchangeAuthorizationForAccount(rule, account)
}

func exchangeAuthorizationForAccount(rule *models.ExchangeAccount, account *models.Account) (*exchangeAuthContext, error) {
	if rule == nil || account == nil || account.ID == 0 || rule.AccountID != account.ID || account.UserID != rule.UserID || account.DeletedAt.Valid || !account.IsActive {
		return nil, fmt.Errorf("抢兑云盘账号不存在、已停用或归属不匹配，未提交兑换")
	}
	if phone := strings.TrimSpace(rule.Phone); phone != "" && phone != strings.TrimSpace(account.Phone) {
		return nil, fmt.Errorf("抢兑规则与云盘账号不匹配，未提交兑换")
	}
	authorization := sanitizeAuthValue(account.Auth)
	if authorization == "" {
		return nil, fmt.Errorf("抢兑账号授权为空，未提交兑换")
	}
	return &exchangeAuthContext{authorization: authorization, jwtToken: strings.TrimSpace(account.JWTToken)}, nil
}

// Only a typed credential-expiry response can trigger this maintenance. A
// template, browser, device, network, or challenge failure must not pause an
// account or change its credential health. Never repeat the exchange command.
func handleExchangeInitializationFailure(ctx context.Context, manager *TokenManager, rule *models.ExchangeAccount, credentials *exchangeAuthContext, failure error) error {
	if !errors.Is(failure, auth.ErrCredentialExpired) || manager == nil || manager.accountRepo == nil || rule == nil || credentials == nil {
		return failure
	}
	if err := manager.maintainExpiredExchangeAuthorization(ctx, rule, credentials.authorization); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("抢兑账号授权已到期或更新未完成，未提交兑换；请检查账号登录状态")
	}
	return fmt.Errorf("抢兑账号授权已更新，本次未提交兑换；请重新预热或手动重试")
}

func (tm *TokenManager) maintainExpiredExchangeAuthorization(ctx context.Context, rule *models.ExchangeAccount, usedAuthorization string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lock := tm.accountLock(rule.AccountID)
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	account, err := tm.accountRepo.WithContext(ctx).GetByID(rule.AccountID)
	if err != nil {
		return err
	}
	credentials, err := exchangeAuthorizationForAccount(rule, account)
	if err != nil {
		return err
	}
	if credentials.authorization != usedAuthorization {
		return errAccountCredentialsChanged
	}
	session := newTokenRefreshSession(account)
	session.jwtToken, session.authErr = account.JWTToken, auth.ErrCredentialExpired
	err = tm.rotateAuthorization(ctx, account, session, time.Now(), true)
	if errors.Is(err, auth.ErrCredentialExpired) {
		// Match existing confirmed-expiry handling, after a failed rotation and
		// only if these exact credentials are still current.
		current, readErr := tm.accountRepo.WithContext(ctx).GetByID(account.ID)
		if readErr != nil {
			return readErr
		}
		if sanitizeAuthValue(current.Auth) != usedAuthorization || !current.IsActive {
			return errAccountCredentialsChanged
		}
		if pauseErr := tm.accountRepo.WithContext(ctx).SetActiveStatus(account.ID, false); pauseErr != nil {
			return pauseErr
		}
		tm.tokenCache.Delete(account.ID)
	}
	return err
}
