package services

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"
)

type exchangeWarmSession struct {
	accountID uint
	prepared  *exchangePreparedSession
	expiresAt time.Time
}

func cloneExchangeWarmSession(base *exchangePreparedSession) *exchangePreparedSession {
	var jar http.CookieJar
	if !base.http.cookieFree {
		legacyJar, _ := cookiejar.New(nil)
		endpoint, _ := url.Parse("https://m.mcloud.139.com")
		if base.http.client.Jar != nil {
			legacyJar.SetCookies(endpoint, base.http.client.Jar.Cookies(endpoint))
		}
		jar = legacyJar
	}
	client := &http.Client{Timeout: base.http.client.Timeout, Transport: base.http.client.Transport, Jar: jar, CheckRedirect: base.http.client.CheckRedirect}
	session := *base.http
	session.client = client
	session.captchaTID = ""
	credentials := *base.auth
	return &exchangePreparedSession{auth: &credentials, http: &session, sourceAuth: base.sourceAuth}
}

func (s *ExchangeScheduler) storeWarmSession(taskID, accountID uint, prepared *exchangePreparedSession) {
	s.queueMutex.Lock()
	defer s.queueMutex.Unlock()
	if s.warmSessions == nil {
		s.warmSessions = make(map[uint]exchangeWarmSession)
	}
	s.warmSessions[taskID] = exchangeWarmSession{accountID: accountID, prepared: prepared, expiresAt: time.Now().Add(2 * time.Minute)}
}

// Expiry is always checked on use. Sweep unused sessions once per maintenance
// tick, not once per insert while holding the lock needed by dispatch.
func (s *ExchangeScheduler) pruneWarmSessions(now time.Time) {
	s.queueMutex.Lock()
	defer s.queueMutex.Unlock()
	for key, item := range s.warmSessions {
		if !now.Before(item.expiresAt) {
			delete(s.warmSessions, key)
		}
	}
}

func (s *ExchangeScheduler) takeWarmSession(taskID, accountID uint, auth string) *exchangePreparedSession {
	s.queueMutex.Lock()
	defer s.queueMutex.Unlock()
	entry, ok := s.warmSessions[taskID]
	delete(s.warmSessions, taskID)
	if !ok || entry.prepared == nil || entry.accountID != accountID || !time.Now().Before(entry.expiresAt) {
		return &exchangePreparedSession{}
	}
	if entry.prepared.sourceAuth != "" && sanitizeAuthValue(entry.prepared.sourceAuth) != sanitizeAuthValue(auth) {
		return &exchangePreparedSession{}
	}
	return entry.prepared
}

func warmExchangePortal(ctx context.Context, session *exchangeHTTPSession, auth *exchangeAuthContext) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.referer, nil)
	if err != nil {
		return
	}
	for key, value := range buildExchangeHeaders(auth, session, nil) {
		req.Header.Set(key, value)
	}
	resp, err := session.client.Do(req)
	if err == nil && resp != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
	}
}
