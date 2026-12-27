package services

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"testing"

	"caiyun/internal/models"
	"time"
)

func TestWarmupGroupsOnlyEligibleTasksByCloudAccount(t *testing.T) {
	active := models.ExchangeAccount{AccountID: 7, Account: models.Account{ID: 7, IsActive: true, Auth: "fixture"}}
	tasks := []*models.ExchangeTask{
		{ID: 1, ExchangeAccount: active}, {ID: 2, ExchangeAccount: models.ExchangeAccount{AccountID: 8}}, {ID: 3, ExchangeAccount: active},
		nil, {ID: 4}, {ID: 5, ExchangeAccount: models.ExchangeAccount{AccountID: 9, Account: models.Account{ID: 9}}},
		{ID: 6, ExchangeAccount: models.ExchangeAccount{AccountID: 10, Account: models.Account{ID: 10, IsActive: true}}},
	}
	groups := groupExchangeWarmupTasks("16:00", tasks)
	if len(groups) != 2 || len(groups[7]) != 2 || groups[7][0] != tasks[0] || groups[7][1] != tasks[2] || len(groups[8]) != 1 {
		t.Fatalf("warm-up grouping lost a task, mixed accounts, or included a disabled account: %v", groups)
	}
}

func TestWarmSessionMaintenanceDoesNotDiscardLiveSessions(t *testing.T) {
	s := &ExchangeScheduler{}
	now := time.Now()
	prepared := &exchangePreparedSession{}
	s.warmSessions = map[uint]exchangeWarmSession{
		1: {accountID: 7, prepared: prepared, expiresAt: now.Add(-time.Second)},
		2: {accountID: 7, prepared: prepared, expiresAt: now},
		3: {accountID: 7, prepared: prepared, expiresAt: now.Add(time.Minute)},
	}
	s.storeWarmSession(4, 8, prepared)
	if len(s.warmSessions) != 4 {
		t.Fatal("inserting one session scanned the existing map")
	}
	// Expired sessions must be rejected even before periodic maintenance.
	if got := s.takeWarmSession(1, 7, "fixture"); got == prepared {
		t.Fatal("expired session reused before cleanup")
	}
	s.pruneWarmSessions(now)
	if len(s.warmSessions) != 2 || s.warmSessions[3].prepared != prepared || s.warmSessions[4].prepared != prepared {
		t.Fatal("maintenance retained an expired entry or removed a valid one")
	}
	if got := s.tasksNeedingWarmup([]*models.ExchangeTask{{ID: 3, ExchangeAccount: models.ExchangeAccount{AccountID: 7}}}); len(got) != 0 {
		t.Fatal("valid session was initialized again")
	}
	s.storeWarmSession(5, 9, nil)
	if got := s.takeWarmSession(5, 9, ""); got == nil || got.http != nil {
		t.Fatal("empty session should fall back to cold initialization")
	}
}

func TestWarmSessionStoreTakeAndMaintenanceCanOverlap(t *testing.T) {
	s := &ExchangeScheduler{}
	var wg sync.WaitGroup
	for id := uint(1); id <= 32; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				prepared := &exchangePreparedSession{sourceAuth: "fixture"}
				s.storeWarmSession(id, id+100, prepared)
				s.pruneWarmSessions(time.Now())
				if got := s.takeWarmSession(id, id+100, "fixture"); got != prepared {
					t.Error("concurrent session operations mixed accounts or discarded a live session")
				}
			}
		}()
	}
	wg.Wait()
	if len(s.warmSessions) != 0 {
		t.Fatal("consumed sessions remained cached")
	}
}

func TestWarmExchangeSessionAvoidsColdStartAndDoesNotMixCookiesOrAccounts(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse("https://m.mcloud.139.com")
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "base"}})
	base := &exchangePreparedSession{auth: &exchangeAuthContext{jwtToken: "fixture-jwt"}, http: &exchangeHTTPSession{client: &http.Client{Jar: jar}, deviceID: "device", captchaTID: "old"}, sourceAuth: "Basic original"}
	a, b := cloneExchangeWarmSession(base), cloneExchangeWarmSession(base)
	a.auth.jwtToken = "renewed-a"
	if b.auth.jwtToken != "fixture-jwt" || base.auth.jwtToken != "fixture-jwt" {
		t.Fatal("warm tasks share mutable authentication")
	}
	a.http.client.Jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "a"}})
	if b.http.client.Jar.Cookies(u)[0].Value != "base" || b.http.captchaTID != "" {
		t.Fatal("captcha/cookies shared between tasks")
	}
	s := &ExchangeScheduler{}
	s.storeWarmSession(1, 7, a)
	if got := s.takeWarmSession(1, 7, "Basic original"); got != a {
		t.Fatal("warmup was discarded on execution path")
	}
	if s.takeWarmSession(1, 7, "Basic original").http != nil {
		t.Fatal("session handed out twice")
	}
	s.storeWarmSession(2, 7, b)
	if s.takeWarmSession(2, 8, "Basic original").auth != nil {
		t.Fatal("another account received credentials")
	}
	s.storeWarmSession(3, 7, b)
	if s.takeWarmSession(3, 7, "Basic changed").auth != nil {
		t.Fatal("credential update ignored")
	}
	s.storeWarmSession(4, 7, b)
	entry := s.warmSessions[4]
	entry.expiresAt = time.Now().Add(-time.Second)
	s.warmSessions[4] = entry
	if s.takeWarmSession(4, 7, "Basic original").http != nil {
		t.Fatal("expired warmup reused")
	}
}
