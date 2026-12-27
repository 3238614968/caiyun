package exchangebrowser

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

const (
	startupTimeout = 20 * time.Second
	appTimeout     = 20 * time.Second
	cleanupTimeout = 5 * time.Second
	pollInterval   = 100 * time.Millisecond
)

type chromiumBrowser struct {
	ctx       context.Context
	browser   *chromedp.Browser
	cancel    context.CancelFunc
	closeOnce sync.Once
}

func quietLog(string, ...any) {}

func startBrowser(ctx context.Context, cfg browserConfig) (managedBrowser, error) {
	return launchBrowser(ctx, cfg)
}

func launchBrowser(caller context.Context, cfg browserConfig, extra ...chromedp.ExecAllocatorOption) (*chromiumBrowser, error) {
	startup, cancelStartup := context.WithTimeout(caller, startupTimeout)
	defer cancelStartup()
	// The managed browser must outlive the caller that happens to start it.
	// During startup only, propagate that caller's cancellation to its lifetime.
	life, cancelLife := context.WithCancel(context.Background())
	stop := context.AfterFunc(startup, cancelLife)
	defer stop()

	var alloc context.Context
	var cancelAlloc context.CancelFunc
	if cfg.websocket != "" {
		alloc, cancelAlloc = remote.NewAllocator(life, cfg.websocket)
	} else {
		opts := append(execOptions(cfg.executable), extra...)
		alloc, cancelAlloc = chromedp.NewExecAllocator(life, opts...)
	}
	ctx, cancelBrowser := chromedp.NewContext(alloc,
		chromedp.WithLogf(quietLog), chromedp.WithErrorf(quietLog), chromedp.WithDebugf(quietLog))
	b := &chromiumBrowser{ctx: ctx}
	b.cancel = func() {
		// Cancel, not Browser.close: a remote browser belongs to the user.
		cancelLife()
		cancelBrowser()
		cancelAlloc()
		chromedp.FromContext(alloc).Allocator.Wait()
	}

	// A browser-level command initializes only the connection/process. In
	// remote mode we never attach to, enumerate or read any existing page.
	version, err := chromedp.CallBrowser(ctx, browser.GetVersion, cdp.Empty{})
	if err != nil {
		b.close()
		return nil, ErrBrowserUnavailable
	}
	b.browser = chromedp.FromContext(ctx).Browser
	if strings.Contains(strings.ToLower(version.Product+" "+version.UserAgent), "headless") {
		b.close()
		return nil, errHeadless
	}
	if !stop() || startup.Err() != nil {
		b.close()
		return nil, ErrBrowserUnavailable
	}
	return b, nil
}

func execOptions(executable string) []chromedp.ExecAllocatorOption {
	// Do not copy DefaultExecAllocatorOptions: they enable headless and disable
	// some browser protections. An explicit false prevents chromedp from adding
	// --no-sandbox automatically when the service happens to run as root.
	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.VisibleWindow,
		chromedp.Flag("start-maximized", false),
		chromedp.Flag("no-sandbox", false),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-default-apps", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("metrics-recording-only", true),
		chromedp.Flag("lang", "zh-CN"),
		chromedp.WindowSize(1280, 800),
		chromedp.UserAgent(DefaultUserAgent),
		chromedp.Flag("enable-logging", false),
		chromedp.Flag("log-level", "3"),
		chromedp.CombinedOutput(io.Discard),
		chromedp.NoInheritEnv,
	}
	// Pass only desktop/process essentials, not service account credentials or
	// arbitrary application environment variables, to the child process.
	for _, key := range []string{
		"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "WINDIR", "LOCALAPPDATA", "APPDATA",
		"TEMP", "TMP", "TMPDIR", "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY",
		"XDG_RUNTIME_DIR", "XDG_CONFIG_DIRS", "DBUS_SESSION_BUS_ADDRESS",
	} {
		if value, ok := os.LookupEnv(key); ok {
			opts = append(opts, chromedp.Env(key+"="+value))
		}
	}
	if executable != "" {
		opts = append(opts, chromedp.ExecPath(executable))
	}
	return opts
}

func (b *chromiumBrowser) alive() bool {
	if b.ctx.Err() != nil || b.browser == nil {
		return false
	}
	select {
	case <-b.browser.LostConnection:
		return false
	default:
		return true
	}
}

func (b *chromiumBrowser) close() { b.closeOnce.Do(b.cancel) }

func (b *chromiumBrowser) mint(caller context.Context, pageURL string) (session Session, err error) {
	job, cancelJob := context.WithCancel(b.ctx)
	defer cancelJob()
	stop := context.AfterFunc(caller, cancelJob)
	defer stop()
	if caller.Err() != nil {
		return Session{}, caller.Err()
	}

	created, err := cdp.Call(job, b.browser, target.CreateBrowserContext, target.CreateBrowserContextParams{DisposeOnDetach: ptr(true)})
	if err != nil || created.BrowserContextID == "" {
		// A cancelled/lost reply may still have created a context whose ID we
		// never received. Retire this connection so disposeOnDetach releases it.
		// An empty ID must never fall through to the user's default context.
		b.close()
		return Session{}, ErrBrowserUnavailable
	}
	// Own the context explicitly instead of relying solely on a tab's cancel:
	// creating/attaching a target can fail before chromedp owns that target.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		_, disposeErr := cdp.Call(cleanup, b.browser, target.DisposeBrowserContext, target.DisposeBrowserContextParams{BrowserContextID: created.BrowserContextID})
		cancel()
		if disposeErr != nil {
			// Dropping our connection guarantees disposeOnDetach even when the
			// page/browser is unresponsive. Never reuse a possibly dirty context.
			b.close()
			session, err = Session{}, ErrBrowserUnavailable
		}
	}()

	// Detach only our tab on cancellation; explicit context disposal below
	// closes it. This also avoids chromedp's browser-wide target enumeration
	// when waiting for an ordinary tab-close operation to complete.
	tab, cancelTab := chromedp.NewContext(job,
		chromedp.WithExistingBrowserContext(created.BrowserContextID), chromedp.WithDetachOnCancel())
	defer cancelTab()
	if err := chromedp.Do(tab); err != nil {
		return Session{}, err
	}
	if _, err := chromedp.Call(tab, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{
		UserAgent: DefaultUserAgent, AcceptLanguage: "zh-CN", Platform: "Win32",
	}); err != nil {
		return Session{}, err
	}
	if _, err := chromedp.Call(tab, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
		Width: 1280, Height: 800, DeviceScaleFactor: 1, Mobile: false,
	}); err != nil {
		return Session{}, err
	}
	if _, err := chromedp.Call(tab, emulation.SetLocaleOverride, emulation.SetLocaleOverrideParams{Locale: "zh-CN"}); err != nil {
		return Session{}, err
	}
	// Do not wait for all network activity/load handlers. The reference waits
	// for DOMContentLoaded and #app, not a permanently quiet network.
	navigation, err := chromedp.Call(tab, page.Navigate, page.NavigateParams{URL: pageURL})
	if err != nil || navigation.ErrorText != "" {
		return Session{}, errPageNotReady
	}
	return collectSession(tab)
}

func collectSession(ctx context.Context) (Session, error) {
	// A navigation can destroy an outstanding SDK promise. Restart the *whole*
	// tuple read on that same page, never combine an old document's device ID
	// with a new document's cookie. Both retry count and total time are bounded.
	for attempt := 0; attempt < 3; attempt++ {
		if err := waitForApp(ctx); err != nil {
			return Session{}, err
		}
		values, err := chromedp.Run(ctx, chromedp.Evaluate[pageSession](readSessionJS, chromedp.EvalAwaitPromise, chromedp.EvalIgnoreExceptions))
		if err != nil {
			if contextRefreshed(err) && attempt < 2 {
				continue
			}
			return Session{}, err
		}
		if strings.TrimSpace(values.DeviceID) == "" {
			return Session{}, errSDKNotReady
		}
		if strings.TrimSpace(values.JWTToken) == "" {
			return Session{}, errJWTMissing
		}
		return Session{JWTToken: values.JWTToken, DeviceID: values.DeviceID, UserAgent: DefaultUserAgent}, nil
	}
	return Session{}, errSessionInit
}

func waitForApp(ctx context.Context) error {
	ready, cancel := context.WithTimeout(ctx, appTimeout)
	defer cancel()
	for {
		ok, err := chromedp.Run(ready, chromedp.Evaluate[bool](appReadyJS, chromedp.EvalIgnoreExceptions))
		if err == nil && ok {
			return nil
		}
		if err != nil && !contextRefreshed(err) {
			return errPageNotReady
		}
		if err := pause(ready, pollInterval); err != nil {
			return errPageNotReady
		}
	}
}

func contextRefreshed(err error) bool {
	var protocolErr *cdproto.Error
	if !errors.As(err, &protocolErr) {
		return false
	}
	message := strings.ToLower(protocolErr.Message)
	return strings.Contains(message, "execution context was destroyed") ||
		strings.Contains(message, "inspected target navigated or closed") ||
		strings.Contains(message, "cannot find context with") ||
		strings.Contains(message, "cannot find default execution context")
}

func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func ptr[T any](value T) *T { return &value }
