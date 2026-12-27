// Package exchangebrowser obtains exchange sessions through the official H5 SDK
// in a headed, isolated Chromium context. It does not register or synthesize devices.
package exchangebrowser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultUserAgent is the desktop UA of the verified browser initialization flow.
const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

const (
	defaultTimeout = 60 * time.Second
	maxMints       = 2
	executableEnv  = "CAIYUN_EXCHANGE_BROWSER_EXECUTABLE"
	websocketEnv   = "CAIYUN_EXCHANGE_BROWSER_WS_URL"
)

// Session is one complete, uncached account tuple from one isolated page.
// DeviceID is returned verbatim, without decoding, trimming or regeneration.
type Session struct {
	JWTToken  string
	DeviceID  string
	UserAgent string
}

// ErrBrowserUnavailable indicates a missing/crashed browser, an unusable CDP
// connection, invalid configuration, or a manager that has been closed.
var ErrBrowserUnavailable = errors.New("exchange browser: headed browser unavailable")

var (
	errInvalidConfig = fmt.Errorf("%w: invalid configuration", ErrBrowserUnavailable)
	errHeadless      = fmt.Errorf("%w: headless browsers are not supported", ErrBrowserUnavailable)
	errMissingSSO    = errors.New("exchange browser: fresh SSO is required")
	errMissingCtx    = errors.New("exchange browser: caller context is required")
	errPageNotReady  = errors.New("exchange browser: sign-in page did not become ready")
	errSDKNotReady   = errors.New("exchange browser: official SDK did not provide a device ID")
	errJWTMissing    = errors.New("exchange browser: page jwtToken cookie is missing")
	errIncomplete    = errors.New("exchange browser: incomplete session")
	errSessionInit   = errors.New("exchange browser: session initialization failed")
)

var sessions = newManager(readConfig, startBrowser)

// Mint opens the sign-in H5 with a fresh SSO in a new incognito context. The
// caller's cancellation/deadline includes queueing and startup; a 60-second
// total limit also applies. At most two jobs, including their cleanup, run at
// once. No account tuple is cached. Errors never contain browser/page data.
func Mint(ctx context.Context, sso string) (Session, error) {
	return sessions.mint(ctx, sso)
}

// Close is idempotent. It cancels pending mints and waits for owned resources to
// be released. Further Mint calls fail with ErrBrowserUnavailable. Remote mode
// disconnects only our CDP connection; it never closes the user's browser.
func Close() { sessions.close() }

type browserConfig struct {
	executable string
	websocket  string
}

func readConfig() (browserConfig, error) {
	return parseConfig(os.Getenv(executableEnv), os.Getenv(websocketEnv))
}

func parseConfig(executable, websocket string) (browserConfig, error) {
	cfg := browserConfig{strings.TrimSpace(executable), strings.TrimSpace(websocket)}
	if strings.ContainsRune(cfg.executable, '\x00') || (cfg.executable != "" && cfg.websocket != "") {
		return browserConfig{}, errInvalidConfig
	}
	if cfg.websocket != "" {
		u, err := url.Parse(cfg.websocket)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.Fragment != "" || strings.HasPrefix(u.Path, "/devtools/page/") {
			return browserConfig{}, errInvalidConfig
		}
	}
	return cfg, nil
}

func signInURL(sso string) string {
	u := url.URL{Scheme: "https", Host: "m.mcloud.139.com", Path: "/portal/newsignin/index.html"}
	u.RawQuery = url.Values{
		"sourceid":       {"1002"},
		"enableShare":    {"1"},
		"token":          {sso},
		"targetSourceId": {"001005"},
	}.Encode()
	return u.String()
}

type managedBrowser interface {
	alive() bool
	mint(context.Context, string) (Session, error)
	close()
}

type launcher func(context.Context, browserConfig) (managedBrowser, error)

type manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	slots  chan struct{}
	gate   chan struct{} // serializes startup/replacement, but waits are cancellable
	config func() (browserConfig, error)
	start  launcher
	active managedBrowser // protected by gate, or accessed after workers.Wait

	mu        sync.Mutex // admission must not race workers.Wait in close
	closed    bool
	workers   sync.WaitGroup
	closeOnce sync.Once
}

func newManager(config func() (browserConfig, error), start launcher) *manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &manager{
		ctx: ctx, cancel: cancel, config: config, start: start,
		slots: make(chan struct{}, maxMints), gate: make(chan struct{}, 1),
	}
}

func (m *manager) mint(caller context.Context, sso string) (Session, error) {
	if caller == nil {
		return Session{}, errMissingCtx
	}
	ctx, cancel := context.WithTimeout(caller, defaultTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(sso) == "" {
		return Session{}, errMissingSSO
	}
	select {
	case <-ctx.Done():
		return Session{}, ctx.Err()
	case <-m.ctx.Done():
		return Session{}, safeError(ctx, ErrBrowserUnavailable)
	case m.slots <- struct{}{}:
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		<-m.slots
		return Session{}, safeError(ctx, ErrBrowserUnavailable)
	}
	m.workers.Add(1)
	m.mu.Unlock()

	type result struct {
		session Session
		err     error
	}
	results := make(chan result, 1)
	// Cancellation returns promptly even when Chromium needs time to dispose a
	// context. The worker keeps its slot until cleanup actually finishes, so a
	// stream of cancelled callers cannot create unbounded browser resources.
	go func() {
		defer m.workers.Done()
		defer func() { <-m.slots }()
		job, jobCancel := context.WithCancel(ctx)
		defer jobCancel()
		stop := context.AfterFunc(m.ctx, jobCancel)
		defer stop()
		session, err := m.run(job, sso)
		results <- result{session, err}
	}()

	select {
	case <-ctx.Done():
		return Session{}, ctx.Err()
	case <-m.ctx.Done():
		return Session{}, safeError(ctx, ErrBrowserUnavailable)
	case r := <-results:
		if err := ctx.Err(); err != nil {
			return Session{}, err
		}
		if m.ctx.Err() != nil {
			return Session{}, ErrBrowserUnavailable
		}
		return r.session, r.err
	}
}

func (m *manager) run(ctx context.Context, sso string) (Session, error) {
	b, err := m.browser(ctx)
	if err != nil {
		return Session{}, safeError(ctx, err)
	}
	session, err := b.mint(ctx, signInURL(sso))
	if err != nil {
		if !b.alive() && ctx.Err() == nil {
			err = ErrBrowserUnavailable
		}
		return Session{}, safeError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(session.DeviceID) == "" || strings.TrimSpace(session.JWTToken) == "" || session.UserAgent != DefaultUserAgent {
		return Session{}, errIncomplete
	}
	return session, nil
}

func (m *manager) browser(ctx context.Context) (managedBrowser, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case m.gate <- struct{}{}:
	}
	defer func() { <-m.gate }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.active != nil {
		if m.active.alive() {
			return m.active, nil
		}
		m.active.close()
		m.active = nil
	}
	// Configuration is read lazily, once per browser generation. Changing it
	// does not migrate in-flight account sessions to another browser.
	cfg, err := m.config()
	if err != nil {
		return nil, errInvalidConfig
	}
	b, err := m.start(ctx, cfg)
	if err != nil {
		if errors.Is(err, errHeadless) {
			return nil, errHeadless
		}
		return nil, safeError(ctx, ErrBrowserUnavailable)
	}
	m.active = b
	return b, nil
}

func (m *manager) close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		m.mu.Unlock()
		m.workers.Wait()
		if m.active != nil {
			m.active.close()
			m.active = nil
		}
	})
}

// Only a fixed allowlist of errors may cross the package boundary. Do not wrap
// an original chromedp/CDP/JavaScript error, even with a redacted Error string:
// errors.Unwrap/As could otherwise expose the private URL, cookies or SDK data.
func safeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, allowed := range []error{errInvalidConfig, errHeadless, ErrBrowserUnavailable, errPageNotReady, errSDKNotReady, errJWTMissing, errIncomplete} {
		if errors.Is(err, allowed) {
			return allowed
		}
	}
	return errSessionInit
}
