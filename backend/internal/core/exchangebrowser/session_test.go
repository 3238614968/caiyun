package exchangebrowser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeBrowser struct {
	live   atomic.Bool
	closes atomic.Int32
	run    func(context.Context, string) (Session, error)
}

func newFakeBrowser(run func(context.Context, string) (Session, error)) *fakeBrowser {
	b := &fakeBrowser{run: run}
	b.live.Store(true)
	return b
}

func (b *fakeBrowser) alive() bool { return b.live.Load() }
func (b *fakeBrowser) close() {
	b.closes.Add(1)
	b.live.Store(false)
}
func (b *fakeBrowser) mint(ctx context.Context, pageURL string) (Session, error) {
	return b.run(ctx, pageURL)
}

func fakeSession() Session {
	return Session{JWTToken: "offline-jwt", DeviceID: " sdk-verbatim+/== ", UserAgent: DefaultUserAgent}
}

func managerForTest(t *testing.T, start launcher) *manager {
	t.Helper()
	m := newManager(func() (browserConfig, error) { return browserConfig{}, nil }, start)
	t.Cleanup(m.close)
	return m
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("offline worker did not finish")
		var zero T
		return zero
	}
}

func TestSignInURLEncoding(t *testing.T) {
	for _, sso := range []string{"plain", "a+b/c==", "中文 &token=other?#%\n", " leading and trailing "} {
		u, err := url.Parse(signInURL(sso))
		if err != nil {
			t.Fatal(err)
		}
		if u.Scheme != "https" || u.Host != "m.mcloud.139.com" || u.Path != "/portal/newsignin/index.html" || u.Fragment != "" {
			t.Fatal("unexpected sign-in URL structure")
		}
		q := u.Query()
		if len(q) != 4 || len(q["token"]) != 1 || q.Get("token") != sso || q.Get("sourceid") != "1002" || q.Get("enableShare") != "1" || q.Get("targetSourceId") != "001005" {
			t.Fatal("sign-in query failed to round-trip")
		}
	}
}

func TestConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, executable, websocket string
		invalid                     bool
	}{
		{name: "automatic discovery"},
		{name: "explicit executable", executable: " C:/test browser/chrome.exe "},
		{name: "trusted websocket", websocket: "ws://127.0.0.1:9222/devtools/browser/offline"},
		{name: "secure endpoint", websocket: "wss://trusted.invalid/cdp?token=offline-only"},
		{name: "bare debugging port", websocket: "ws://127.0.0.1:9222"},
		{name: "conflicting options", executable: "chrome", websocket: "ws://localhost:9222", invalid: true},
		{name: "not websocket", websocket: "https://trusted.invalid", invalid: true},
		{name: "no host", websocket: "ws:///devtools/browser/offline", invalid: true},
		{name: "bad URL", websocket: "ws://[bad", invalid: true},
		{name: "page endpoint", websocket: "ws://localhost:9222/devtools/page/other-tab", invalid: true},
		{name: "fragment", websocket: "ws://localhost:9222/#offline-secret", invalid: true},
		{name: "nul executable", executable: "chrome\x00secret", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseConfig(tc.executable, tc.websocket)
			if tc.invalid {
				if !errors.Is(err, ErrBrowserUnavailable) || cfg != (browserConfig{}) || strings.Contains(err.Error(), "secret") {
					t.Fatal("invalid configuration was not safely rejected")
				}
				return
			}
			if err != nil || cfg.executable != strings.TrimSpace(tc.executable) || cfg.websocket != strings.TrimSpace(tc.websocket) {
				t.Fatal("valid configuration was not preserved")
			}
		})
	}
	t.Setenv(executableEnv, "offline-chrome")
	t.Setenv(websocketEnv, "")
	cfg, err := readConfig()
	if err != nil || cfg.executable != "offline-chrome" || cfg.websocket != "" {
		t.Fatal("environment configuration was not read")
	}
}

func TestMintValidatesBeforeStartingBrowser(t *testing.T) {
	var starts atomic.Int32
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) {
		starts.Add(1)
		return nil, errors.New("must not start")
	})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	for _, tc := range []struct {
		ctx  context.Context
		sso  string
		want error
	}{
		{nil, "offline", errMissingCtx},
		{context.Background(), " \t\n", errMissingSSO},
		{cancelled, "offline", context.Canceled},
		{expired, "offline", context.DeadlineExceeded},
	} {
		session, err := m.mint(tc.ctx, tc.sso)
		if !errors.Is(err, tc.want) || session != (Session{}) {
			t.Fatal("invalid or cancelled request did not fail atomically")
		}
	}
	if starts.Load() != 0 {
		t.Fatal("invalid request started a browser")
	}
}

func TestMintTupleValidationAndNoAccountCache(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session Session
		want    error
	}{
		{"verbatim", fakeSession(), nil},
		{"missing device", Session{JWTToken: "offline-jwt", UserAgent: DefaultUserAgent}, errIncomplete},
		{"blank device", Session{DeviceID: " \t", JWTToken: "offline-jwt", UserAgent: DefaultUserAgent}, errIncomplete},
		{"missing JWT", Session{DeviceID: "offline-sdk", UserAgent: DefaultUserAgent}, errIncomplete},
		{"missing UA", Session{DeviceID: "offline-sdk", JWTToken: "offline-jwt"}, errIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var starts, calls atomic.Int32
			b := newFakeBrowser(func(ctx context.Context, pageURL string) (Session, error) {
				calls.Add(1)
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > defaultTimeout || time.Until(deadline) < 55*time.Second {
					return Session{}, errors.New("missing total timeout")
				}
				u, _ := url.Parse(pageURL)
				if u.Query().Get("token") != "offline+sso/==" {
					return Session{}, errors.New("wrong account URL")
				}
				return tc.session, nil
			})
			m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) {
				starts.Add(1)
				return b, nil
			})
			for i := 0; i < 2; i++ {
				session, err := m.mint(context.Background(), "offline+sso/==")
				if tc.want != nil {
					if !errors.Is(err, tc.want) || session != (Session{}) {
						t.Fatal("partial tuple escaped")
					}
				} else if err != nil || session != tc.session {
					t.Fatal("SDK tuple was changed")
				}
			}
			if starts.Load() != 1 || calls.Load() != 2 {
				t.Fatal("browser was not reused, or an account tuple was cached")
			}
		})
	}
}

func TestMintLimitsParallelResources(t *testing.T) {
	const count = 12
	var starts, active, maximum atomic.Int32
	entered := make(chan struct{}, count)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	b := newFakeBrowser(func(ctx context.Context, pageURL string) (Session, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return Session{}, ctx.Err()
		}
		u, _ := url.Parse(pageURL)
		s := fakeSession()
		s.JWTToken = u.Query().Get("token")
		return s, nil
	})
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) {
		starts.Add(1)
		return b, nil
	})
	errorsCh := make(chan error, count)
	for i := 0; i < count; i++ {
		go func(i int) {
			account := fmt.Sprintf("offline-%d", i)
			s, err := m.mint(context.Background(), account)
			if err == nil && s.JWTToken != account {
				err = errors.New("account tuples crossed")
			}
			errorsCh <- err
		}(i)
	}
	receive(t, entered)
	receive(t, entered)
	select {
	case <-entered:
		t.Fatal("more than two mints entered")
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	for i := 0; i < count; i++ {
		if err := receive(t, errorsCh); err != nil {
			t.Fatal(err)
		}
	}
	m.close()
	if maximum.Load() != maxMints || starts.Load() != 1 || b.closes.Load() != 1 || len(m.slots) != 0 {
		t.Fatal("parallel resource lifecycle was not bounded/released")
	}
}

func TestCancellationReturnsBeforeCleanupButKeepsSlots(t *testing.T) {
	entered := make(chan struct{}, 2)
	cleaning := make(chan struct{}, 2)
	releaseCleanup := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(releaseCleanup) }) }
	defer unblock()
	var calls atomic.Int32
	b := newFakeBrowser(func(ctx context.Context, _ string) (Session, error) {
		calls.Add(1)
		entered <- struct{}{}
		<-ctx.Done()
		cleaning <- struct{}{}
		<-releaseCleanup
		return Session{}, ctx.Err()
	})
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) { return b, nil })
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() { _, err := m.mint(ctx, "offline"); result <- err }()
		receive(t, entered)
		cancel()
		if !errors.Is(receive(t, result), context.Canceled) {
			t.Fatal("caller cancellation was lost")
		}
		receive(t, cleaning)
	}
	queued, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if s, err := m.mint(queued, "queued-offline"); !errors.Is(err, context.DeadlineExceeded) || s != (Session{}) || calls.Load() != 2 {
		t.Fatal("cancelled cleanup released its slot too early")
	}
	closed := make(chan struct{})
	go func() { m.close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close did not wait for cleanup")
	case <-time.After(20 * time.Millisecond):
	}
	unblock()
	receive(t, closed)
	m.close()
	if b.closes.Load() != 1 || len(m.slots) != 0 {
		t.Fatal("Close was not idempotent or leaked slots")
	}
	if s, err := m.mint(context.Background(), "offline"); !errors.Is(err, ErrBrowserUnavailable) || s != (Session{}) {
		t.Fatal("closed manager accepted a mint")
	}
}

func TestStartupWaitIsCancellableAndSerialized(t *testing.T) {
	entered := make(chan struct{}, 2)
	releaseCleanup := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(releaseCleanup) }) }
	defer unblock()
	var starts atomic.Int32
	m := managerForTest(t, func(ctx context.Context, _ browserConfig) (managedBrowser, error) {
		starts.Add(1)
		entered <- struct{}{}
		<-ctx.Done()
		<-releaseCleanup
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := m.mint(ctx, "offline"); first <- err }()
	receive(t, entered)
	cancel()
	if !errors.Is(receive(t, first), context.Canceled) {
		t.Fatal("startup cancellation was not returned")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if _, err := m.mint(ctx2, "second-offline"); !errors.Is(err, context.DeadlineExceeded) || starts.Load() != 1 {
		t.Fatal("startup gate was not cancellable/serialized")
	}
	unblock()
	m.close()
}

func TestBrowserCrashIsSanitizedAndNextMintCanRestart(t *testing.T) {
	b1 := newFakeBrowser(nil)
	b1.run = func(context.Context, string) (Session, error) {
		b1.live.Store(false)
		return Session{}, errors.New("offline-private-url-and-cookie")
	}
	b2 := newFakeBrowser(func(context.Context, string) (Session, error) { return fakeSession(), nil })
	var starts atomic.Int32
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) {
		if starts.Add(1) == 1 {
			return b1, nil
		}
		return b2, nil
	})
	if s, err := m.mint(context.Background(), "offline"); !errors.Is(err, ErrBrowserUnavailable) || s != (Session{}) || strings.Contains(err.Error(), "private") {
		t.Fatal("browser crash was not sanitized")
	}
	if s, err := m.mint(context.Background(), "offline"); err != nil || s != fakeSession() {
		t.Fatal("next mint could not restart the browser")
	}
	m.close()
	if starts.Load() != 2 || b1.closes.Load() != 1 || b2.closes.Load() != 1 {
		t.Fatal("browser generation resources were not released once")
	}
}

func TestErrorsNeverExposeUnderlyingBrowserData(t *testing.T) {
	secret := errors.New("https://private.invalid/?token=offline-secret jwtToken=offline-secret deviceId=offline-secret")
	for _, raw := range []error{secret, fmt.Errorf("%w: %w", errSDKNotReady, secret), fmt.Errorf("%w: %w", errJWTMissing, secret)} {
		b := newFakeBrowser(func(context.Context, string) (Session, error) { return fakeSession(), raw })
		m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) { return b, nil })
		s, err := m.mint(context.Background(), "offline-secret")
		if s != (Session{}) || err == nil || strings.Contains(err.Error(), "offline-secret") || errors.Is(err, secret) {
			t.Fatal("private browser data escaped through error or partial tuple")
		}
	}
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) { return nil, secret })
	if _, err := m.mint(context.Background(), "offline"); !errors.Is(err, ErrBrowserUnavailable) || strings.Contains(err.Error(), "offline-secret") || errors.Is(err, secret) {
		t.Fatal("private startup data escaped")
	}
}

func TestConcurrentCloseWithoutStartup(t *testing.T) {
	m := managerForTest(t, func(context.Context, browserConfig) (managedBrowser, error) {
		return nil, errors.New("must not start")
	})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m.close() }()
	}
	wg.Wait()
	if _, err := m.mint(context.Background(), "offline"); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatal("closed manager restarted")
	}
}
