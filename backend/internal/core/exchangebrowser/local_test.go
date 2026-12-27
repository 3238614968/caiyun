package exchangebrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Opt-in only. It never reads the production executable/WS environment, starts
// with an allocator-owned temporary profile, and visits only the local server.
// The local stub accelerates its clock/timers, not the production SDK script.
func TestLocalHeadedBrowserSDK(t *testing.T) {
	executable := os.Getenv("CAIYUN_EXCHANGE_BROWSER_TEST_EXECUTABLE")
	if executable == "" {
		t.Skip("set CAIYUN_EXCHANGE_BROWSER_TEST_EXECUTABLE to a local headed Chromium executable for loopback-only tests")
	}
	var invalidHeaders, leakedCookies atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/session" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.UserAgent() != DefaultUserAgent || !strings.HasPrefix(r.Header.Get("Accept-Language"), "zh-CN") {
			invalidHeaders.Add(1)
		}
		if r.Header.Get("Cookie") != "" && r.URL.Query().Get("refreshed") != "1" {
			leakedCookies.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; connect-src 'none'")
		token, _ := json.Marshal(r.URL.Query().Get("token"))
		mode, _ := json.Marshal(r.URL.Query().Get("mode"))
		ua, _ := json.Marshal(DefaultUserAgent)
		_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><div id="app">offline SDK stub</div><script>
const token = %s, mode = %s, ua = %s;
const realTimeout = window.setTimeout.bind(window);
const realInterval = window.setInterval.bind(window);
const realNow = Date.now.bind(Date);
Date.now = () => realNow() * 10;
window.setTimeout = (fn, ms, ...args) => realTimeout(fn, ms / 10, ...args);
window.setInterval = (fn, ms, ...args) => realInterval(fn, ms / 10, ...args);
const device = " sdk:" + token + "+/== ";
const stored = " stored:" + token + "+/== ";
if (mode === "fallback" || mode === "emptySDK") sessionStorage.setItem("deviceId", stored);
if (mode !== "missingJWT" && mode !== "refresh") document.cookie = "jwtToken=jwt-" + token + "; Path=/";
if (mode === "missingJWT") document.cookie = "notjwtToken=must-not-match; Path=/";
const installSDK = () => {
  window.SMSdk = {
    ready(callback) {
      if (mode === "fallback" || mode === "pending") return;
      callback();
      if (mode === "refresh") {
        const next = new URL(location.href);
        next.searchParams.set("mode", "ok");
        next.searchParams.set("refreshed", "1");
        realTimeout(() => location.replace(next.href), 30);
      }
    },
    getDeviceId() {
      if (mode === "emptySDK") return "";
      // Installed ICU data can best-fit zh-CN to another Chinese region.
      // navigator.language and the request header above must still be zh-CN.
      if (innerWidth !== 1280 || innerHeight !== 800 || navigator.userAgent !== ua ||
          navigator.language !== "zh-CN" ||
          new Intl.Locale(Intl.DateTimeFormat().resolvedOptions().locale).language !== "zh") return "";
      return mode === "refresh" ? "old-document-device-must-not-escape" : device;
    }
  };
};
if (mode === "delayedSDK") realTimeout(installSDK, 60);
else if (mode !== "missingSDK") installSDK();
</script></html>`, token, mode, ua)
	}))
	defer server.Close()

	b, err := launchBrowser(context.Background(), browserConfig{executable: executable},
		// Non-loopback traffic cannot leave the machine, even browser background
		// requests: all such requests use a deliberately closed loopback proxy.
		chromedp.Flag("proxy-server", "http://127.0.0.1:9"),
		chromedp.Flag("proxy-bypass-list", "127.0.0.1;localhost;[::1]"),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost"),
		chromedp.Flag("disable-component-update", true))
	if err != nil {
		t.Fatal("local headed browser did not start (no browser download or headless fallback attempted)")
	}
	defer b.close()

	localURL := func(mode, token string) string {
		return server.URL + "/session?" + url.Values{"mode": {mode}, "token": {token}}.Encode()
	}
	assertDisposed := func(t *testing.T) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		contexts, err := cdp.Call(ctx, b.browser, target.GetBrowserContexts, cdp.Empty{})
		if err != nil || len(contexts.BrowserContextIDs) != 0 {
			t.Fatal("local incognito context was not disposed")
		}
	}

	for _, tc := range []struct {
		mode string
		want error
	}{
		{"ok", nil},
		{"delayedSDK", nil},
		{"fallback", nil},
		{"missingSDK", errSDKNotReady},
		{"emptySDK", errSDKNotReady},
		{"missingJWT", errJWTMissing},
		{"refresh", nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			s, err := b.mint(ctx, localURL(tc.mode, "offline-local"))
			if tc.want != nil {
				if !errors.Is(err, tc.want) || s != (Session{}) {
					t.Fatal("local missing-field scenario did not fail atomically")
				}
			} else {
				device := " sdk:offline-local+/== "
				if tc.mode == "fallback" {
					device = " stored:offline-local+/== "
				}
				if err != nil || s.JWTToken != "jwt-offline-local" || s.DeviceID != device || s.UserAgent != DefaultUserAgent {
					t.Fatal("local SDK tuple, viewport, UA or locale did not match")
				}
			}
			assertDisposed(t)
		})
	}

	t.Run("concurrent account isolation", func(t *testing.T) {
		results := make(chan error, 2)
		for _, token := range []string{"offline-first", "offline-second"} {
			go func(token string) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				s, err := b.mint(ctx, localURL("ok", token))
				if err == nil && (s.JWTToken != "jwt-"+token || s.DeviceID != " sdk:"+token+"+/== ") {
					err = errors.New("local incognito account tuples crossed")
				}
				results <- err
			}(token)
		}
		for i := 0; i < 2; i++ {
			if receive(t, results) != nil {
				t.Fatal("concurrent local SDK mint failed")
			}
		}
		assertDisposed(t)
	})

	t.Run("SDK wait cancellation", func(t *testing.T) {
		m := newManager(func() (browserConfig, error) { return browserConfig{}, nil }, func(context.Context, browserConfig) (managedBrowser, error) {
			return &localPageBrowser{chromiumBrowser: b, pageURL: localURL("pending", "offline-cancel")}, nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := m.mint(ctx, "offline-unused")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("local SDK wait did not preserve caller deadline")
		}
		m.workers.Wait()
		assertDisposed(t)
		// The wrapper borrows this test's browser; close the manager without
		// closing that browser so the outer test can inspect/stop it itself.
		m.close()
	})

	if invalidHeaders.Load() != 0 || leakedCookies.Load() != 0 {
		t.Fatal("local page headers were wrong or cookies crossed incognito contexts")
	}

	t.Run("owned browser process exit", func(t *testing.T) {
		process := b.browser.Process()
		if process == nil || process.Kill() != nil {
			t.Fatal("could not stop the allocator-owned test browser")
		}
		receive(t, b.browser.LostConnection)
		if s, err := b.mint(context.Background(), localURL("ok", "offline-after-exit")); !errors.Is(err, ErrBrowserUnavailable) || s != (Session{}) || b.alive() {
			t.Fatal("exited local browser did not fail closed")
		}
	})
}

type localPageBrowser struct {
	*chromiumBrowser
	pageURL string
}

func (b *localPageBrowser) mint(ctx context.Context, _ string) (Session, error) {
	return b.chromiumBrowser.mint(ctx, b.pageURL)
}
func (b *localPageBrowser) close() {}
