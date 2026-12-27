package services

import (
	"caiyun/internal/core/auth"
	"caiyun/internal/core/exchangebrowser"
	"caiyun/internal/models"
	"caiyun/internal/repository"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Uses the existing MySQL DryRun fixture and synthetic rows only. There is no
// database connection, account data, or upstream transport behind this fixture.
func newExchangeCredentialManagerFixture(t *testing.T, load func() *models.Account) *TokenManager {
	t.Helper()
	_, db := newSlotGuardFixture(t, func(tx *gorm.DB) {
		if tx.Statement.Table != "accounts" {
			return
		}
		account := load()
		if account == nil {
			tx.AddError(gorm.ErrRecordNotFound)
			return
		}
		if destination, ok := tx.Statement.Dest.(*models.Account); ok {
			*destination = *account
			tx.RowsAffected = 1
		} else {
			t.Error("unexpected account fixture destination")
		}
	})
	return &TokenManager{accountRepo: repository.NewAccountRepository(db)}
}

func TestManagedExchangeUsesCurrentAuthorizationWithoutLegacyJWT(t *testing.T) {
	account := &models.Account{ID: 7, UserID: 3, Phone: "fixture-account", Auth: "Basic current-fixture", IsActive: true, ExpireAt: time.Now().Add(30 * 24 * time.Hour).UnixMilli()}
	loads := 0
	manager := newExchangeCredentialManagerFixture(t, func() *models.Account { loads++; return account })
	manager.tokenCache.Store(account.ID, &TokenInfo{Auth: "Basic stale-fixture", JWTToken: "stale-jwt", HealthStatus: "error", ExpiresAt: time.Now().Add(time.Hour)})
	rule := &models.ExchangeAccount{AccountID: 7, UserID: 3, Phone: account.Phone, Auth: "Basic stale-rule"}
	for range 2 {
		credentials, err := manager.PrepareExchangeAuthorization(context.Background(), rule)
		if err != nil || credentials.authorization != account.Auth || credentials.jwtToken != "" || credentials.ssoToken != "" {
			t.Fatalf("managed preparation required legacy JWT or used stale authorization: %v", err)
		}
		account.Auth = "Basic newly-updated-fixture"
	}
	if loads != 2 {
		t.Fatal("managed preparation did not load fresh account state each time")
	}
	account.IsActive = false
	if _, err := manager.PrepareExchangeAuthorization(context.Background(), rule); err == nil {
		t.Fatal("cached authorization bypassed an account disable")
	}
}

func TestManagedExchangeAccountValidationAndCancellationFailClosed(t *testing.T) {
	for _, failure := range []string{"missing", "inactive", "deleted", "owner", "account-id", "phone", "authorization"} {
		t.Run(failure, func(t *testing.T) {
			account := &models.Account{ID: 7, UserID: 3, Phone: "fixture-account", Auth: "Basic fixture", IsActive: true}
			switch failure {
			case "missing":
				account = nil
			case "inactive":
				account.IsActive = false
			case "deleted":
				account.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true}
			case "owner":
				account.UserID = 4
			case "account-id":
				account.ID = 8
			case "phone":
				account.Phone = "fixture-other-account"
			case "authorization":
				account.Auth = ""
			}
			manager := newExchangeCredentialManagerFixture(t, func() *models.Account { return account })
			credentials, err := manager.PrepareExchangeAuthorization(context.Background(), &models.ExchangeAccount{AccountID: 7, UserID: 3, Phone: "fixture-account"})
			if err == nil || credentials != nil {
				t.Fatal("invalid managed account was accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	manager := newExchangeCredentialManagerFixture(t, func() *models.Account { t.Error("canceled preparation queried accounts"); return nil })
	if _, err := manager.PrepareExchangeAuthorization(ctx, &models.ExchangeAccount{AccountID: 7}); !errors.Is(err, context.Canceled) {
		t.Fatal("credential preparation lost cancellation")
	}
}

func TestExchangeAuthorizationRotationUsesFutureLeadNotStaleMetadata(t *testing.T) {
	t.Setenv("CAIYUN_AUTH_REFRESH_LEAD_HOURS", "72")
	now := time.Now()
	for _, tc := range []struct {
		name    string
		expires int64
		rotate  bool
	}{
		{"missing-metadata", 0, false}, {"stale-metadata", now.Add(-time.Hour).UnixMilli(), false},
		{"outside-lead", now.Add(96 * time.Hour).UnixMilli(), false}, {"future-lead", now.Add(time.Hour).UnixMilli(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &models.Account{ID: 7, UserID: 3, Phone: "fixture-account", Auth: "Basic original-fixture", IsActive: true, ExpireAt: tc.expires}
			manager := newExchangeCredentialManagerFixture(t, func() *models.Account { return account })
			calls := 0
			credentials, err := manager.prepareExchangeAuthorizationWithRotation(context.Background(), &models.ExchangeAccount{AccountID: 7, UserID: 3, Phone: account.Phone}, func(ctx context.Context, current *models.Account) error {
				calls++
				current.Auth = "Basic rotated-fixture"
				return nil
			})
			wantCalls, wantAuth := 0, "Basic original-fixture"
			if tc.rotate {
				wantCalls, wantAuth = 1, "Basic rotated-fixture"
			}
			if err != nil || calls != wantCalls || credentials.authorization != wantAuth || credentials.jwtToken != "" {
				t.Fatal("authorization rotation used stale metadata, lost updated auth, or required a legacy JWT")
			}
		})
	}
}

func TestExchangeDeviceAndConfigurationFailuresDoNotMaintainOrPauseAccount(t *testing.T) {
	manager := newExchangeCredentialManagerFixture(t, func() *models.Account { t.Error("non-credential failure queried/modified account state"); return nil })
	for _, failure := range []error{errExchangeSessionConfig, errors.New("device initialization failed"), context.DeadlineExceeded} {
		if got := handleExchangeInitializationFailure(context.Background(), manager, &models.ExchangeAccount{AccountID: 7}, &exchangeAuthContext{authorization: "fixture"}, failure); got != failure {
			t.Fatal("device/configuration failure entered credential rotation")
		}
	}
}

func TestColdExchangeWithoutJWTReachesInitializerAndKeepsSubmissionBoundary(t *testing.T) {
	t.Setenv("CAIYUN_EXCHANGE_SESSION_MODE", "browser")
	mints := 0
	jwt := exchangeFixtureJWT("fixture-owner", time.Now().Add(time.Hour).Unix())
	stubExchangeBrowser(t, func(_ context.Context, _ *models.ExchangeAccount, credentials *exchangeAuthContext) (exchangebrowser.Session, error) {
		mints++
		if credentials.jwtToken != "" || credentials.ssoToken != "" || credentials.authorization != "Basic fixture" {
			t.Error("cold preparation still required the obsolete JWT/SSO pair")
		}
		return exchangebrowser.Session{JWTToken: jwt, DeviceID: "Bfixture-device", UserAgent: exchangebrowser.DefaultUserAgent}, nil
	})
	prepared := &exchangePreparedSession{}
	guards := 0
	result := performExchangePreparedContext(context.Background(), &models.ExchangeAccount{Auth: "Basic fixture"}, "invalid-prize", nil, prepared, func(context.Context) error { guards++; return nil })
	if mints != 1 || prepared.auth == nil || prepared.auth.jwtToken != jwt || prepared.http == nil || !prepared.http.loggedIn || guards != 0 || result.outcome != models.ExchangeOutcomeNotSubmitted {
		t.Fatal("cold initialization was gated by missing old JWT or crossed the submission boundary")
	}
}

func TestExchangeInitializerPreservesSanitizedCredentialExpiryCause(t *testing.T) {
	stubExchangeBrowser(t, func(context.Context, *models.ExchangeAccount, *exchangeAuthContext) (exchangebrowser.Session, error) {
		return exchangebrowser.Session{}, errors.Join(auth.ErrCredentialExpired, errors.New("fixture-private-auth"))
	})
	session := newExchangeHTTPSessionContext(context.Background(), nil, &exchangeAuthContext{authorization: "fixture"})
	if !errors.Is(session.bootstrapErr, auth.ErrCredentialExpired) || strings.Contains(session.bootstrapErr.Error(), "fixture-private") || session.loggedIn {
		t.Fatal("credential expiry was hidden, leaked private data, or initialized a session")
	}
}
