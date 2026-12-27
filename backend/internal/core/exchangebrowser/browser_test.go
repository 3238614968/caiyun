package exchangebrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/chromedp"
	"github.com/gorilla/websocket"
)

func TestExecutableFlagsAndFailedStartupCleanup(t *testing.T) {
	// Only capture the command; replacing its executable guarantees that no
	// browser is started. DISPLAY only permits this read-only capture on Linux.
	t.Setenv("DISPLAY", ":offline-test")
	missing := filepath.Join(t.TempDir(), "missing-browser-offline-secret")
	var args []string
	_, err := launchBrowser(context.Background(), browserConfig{executable: missing}, chromedp.ModifyCmdFunc(func(cmd *exec.Cmd) {
		args = append([]string(nil), cmd.Args...)
		cmd.Path = missing
	}))
	if !errors.Is(err, ErrBrowserUnavailable) || strings.Contains(err.Error(), "offline-secret") {
		t.Fatal("missing executable did not return a sanitized availability error")
	}
	if len(args) == 0 {
		t.Fatal("browser command was not constructed")
	}
	flags := make(map[string]string)
	for _, arg := range args[1:] {
		key, value, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		flags[key] = value
	}
	for _, flag := range []string{"headless", "no-sandbox", "disable-web-security", "ignore-certificate-errors", "disable-setuid-sandbox", "disable-ipc-flooding-protection", "remote-debugging-port"} {
		if _, ok := flags[flag]; ok {
			t.Fatalf("unexpected browser flag %q", flag)
		}
	}
	if flags["disable-blink-features"] != "AutomationControlled" || flags["user-agent"] != DefaultUserAgent || flags["window-size"] != "1280,800" || flags["lang"] != "zh-CN" {
		t.Fatal("verified headed desktop settings were not applied")
	}
	profile := flags["user-data-dir"]
	if profile == "" || !strings.HasPrefix(filepath.Base(profile), "chromedp-runner") {
		t.Fatal("allocator did not create a fresh temporary profile")
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatal("failed startup leaked a temporary profile")
	}
}

type offlineCDP struct {
	url          string
	methods      chan string
	disconnected chan struct{}
}

type offlineCDPOptions struct {
	headless        bool
	silent          bool
	failDispose     bool
	loseCreateReply bool
	emptyContext    bool
}

func newOfflineCDP(t *testing.T, opts offlineCDPOptions) offlineCDP {
	t.Helper()
	cdp := offlineCDP{methods: make(chan string, 32), disconnected: make(chan struct{})}
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		defer once.Do(func() { close(cdp.disconnected) })
		for {
			var request struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if conn.ReadJSON(&request) != nil {
				return
			}
			cdp.methods <- request.Method
			if opts.silent || (opts.loseCreateReply && request.Method == "Target.createBrowserContext") {
				continue
			}
			result := map[string]any{}
			response := map[string]any{"id": request.ID, "result": result}
			switch request.Method {
			case "Browser.getVersion":
				product := "Chrome/131.0.0.0"
				if opts.headless {
					product = "HeadlessChrome/131.0.0.0"
				}
				result["product"], result["userAgent"] = product, product
			case "Target.createBrowserContext":
				var params struct {
					DisposeOnDetach bool `json:"disposeOnDetach"`
				}
				if json.Unmarshal(request.Params, &params) != nil || !params.DisposeOnDetach {
					result["browserContextId"] = "invalid"
				} else if !opts.emptyContext {
					result["browserContextId"] = "offline-owned-context"
				}
			case "Target.createTarget":
				delete(response, "result")
				response["error"] = map[string]any{"code": -32000, "message": "offline-private-URL-cookie-device"}
			case "Target.disposeBrowserContext":
				if opts.failDispose {
					delete(response, "result")
					response["error"] = map[string]any{"code": -32000, "message": "offline-private-disposal"}
				}
			}
			if conn.WriteJSON(response) != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	cdp.url = "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/browser/offline"
	return cdp
}

func assertOnlyMethods(t *testing.T, methods <-chan string, want ...string) {
	t.Helper()
	for _, expected := range want {
		if got := receive(t, methods); got != expected {
			t.Fatalf("CDP method = %q, want %q", got, expected)
		}
	}
	select {
	case method := <-methods:
		t.Fatalf("unexpected CDP method %q", method)
	default:
	}
}

func TestRemoteCloseNeverClosesOrInspectsUserTabs(t *testing.T) {
	cdp := newOfflineCDP(t, offlineCDPOptions{})
	caller, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := launchBrowser(caller, browserConfig{websocket: cdp.url})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.close)
	cancel()
	if !b.alive() {
		t.Fatal("managed browser inherited the first caller's lifetime")
	}
	b.close()
	b.close()
	receive(t, cdp.disconnected)
	assertOnlyMethods(t, cdp.methods, "Browser.getVersion")
}

func TestRemoteRejectsKnownHeadlessBrowser(t *testing.T) {
	cdp := newOfflineCDP(t, offlineCDPOptions{headless: true})
	_, err := launchBrowser(context.Background(), browserConfig{websocket: cdp.url})
	if !errors.Is(err, ErrBrowserUnavailable) || !errors.Is(err, errHeadless) {
		t.Fatal("headless endpoint was not rejected")
	}
	receive(t, cdp.disconnected)
	assertOnlyMethods(t, cdp.methods, "Browser.getVersion")
}

func TestRemoteDisposesContextWhenTargetCreationFails(t *testing.T) {
	for _, failDispose := range []bool{false, true} {
		t.Run(map[bool]string{false: "target failure", true: "target and disposal failure"}[failDispose], func(t *testing.T) {
			cdp := newOfflineCDP(t, offlineCDPOptions{failDispose: failDispose})
			m := newManager(func() (browserConfig, error) { return browserConfig{websocket: cdp.url}, nil }, startBrowser)
			t.Cleanup(m.close)
			s, err := m.mint(context.Background(), "offline-only")
			if s != (Session{}) || err == nil || strings.Contains(err.Error(), "offline-private") {
				t.Fatal("target creation failure returned private browser data")
			}
			if failDispose && !errors.Is(err, ErrBrowserUnavailable) {
				t.Fatal("failed disposal did not retire the connection")
			}
			m.close()
			receive(t, cdp.disconnected)
			assertOnlyMethods(t, cdp.methods, "Browser.getVersion", "Target.createBrowserContext", "Target.createTarget", "Target.disposeBrowserContext")
		})
	}
}

func TestRemoteStartupCancellationDropsOnlyOurConnection(t *testing.T) {
	cdp := newOfflineCDP(t, offlineCDPOptions{silent: true})
	m := newManager(func() (browserConfig, error) { return browserConfig{websocket: cdp.url}, nil }, startBrowser)
	t.Cleanup(m.close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := m.mint(ctx, "offline-only"); result <- err }()
	if receive(t, cdp.methods) != "Browser.getVersion" {
		t.Fatal("startup inspected a target")
	}
	cancel()
	if !errors.Is(receive(t, result), context.Canceled) {
		t.Fatal("startup did not preserve caller cancellation")
	}
	m.close()
	receive(t, cdp.disconnected)
	assertOnlyMethods(t, cdp.methods)
}

func TestRemoteLostContextCreationReplyRetiresConnection(t *testing.T) {
	cdp := newOfflineCDP(t, offlineCDPOptions{loseCreateReply: true})
	m := newManager(func() (browserConfig, error) { return browserConfig{websocket: cdp.url}, nil }, startBrowser)
	t.Cleanup(m.close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := m.mint(ctx, "offline-only"); result <- err }()
	for _, expected := range []string{"Browser.getVersion", "Target.createBrowserContext"} {
		if receive(t, cdp.methods) != expected {
			t.Fatal("unexpected method before losing the context creation reply")
		}
	}
	cancel()
	if !errors.Is(receive(t, result), context.Canceled) {
		t.Fatal("context creation cancellation was not preserved")
	}
	// Even though the caller no longer knows the new context ID, disconnecting
	// must release it through disposeOnDetach rather than leaving it reusable.
	m.workers.Wait()
	receive(t, cdp.disconnected)
	m.close()
	assertOnlyMethods(t, cdp.methods)
}

func TestRemoteEmptyContextIDCannotUseDefaultProfile(t *testing.T) {
	cdp := newOfflineCDP(t, offlineCDPOptions{emptyContext: true})
	m := newManager(func() (browserConfig, error) { return browserConfig{websocket: cdp.url}, nil }, startBrowser)
	t.Cleanup(m.close)
	if s, err := m.mint(context.Background(), "offline-only"); !errors.Is(err, ErrBrowserUnavailable) || s != (Session{}) {
		t.Fatal("empty context ID did not fail closed")
	}
	m.close()
	receive(t, cdp.disconnected)
	assertOnlyMethods(t, cdp.methods, "Browser.getVersion", "Target.createBrowserContext")
}

func TestExecutionContextRefreshClassification(t *testing.T) {
	for _, message := range []string{"Execution context was destroyed.", "Inspected target navigated or closed", "Cannot find context with specified id", "Cannot find default execution context"} {
		if !contextRefreshed(&cdproto.Error{Code: -32000, Message: message}) {
			t.Fatal("transient document refresh was not recognized")
		}
	}
	for _, err := range []error{context.Canceled, errors.New("Execution context was destroyed"), &cdproto.Error{Code: -32000, Message: "Target closed"}} {
		if contextRefreshed(err) {
			t.Fatal("non-refresh failure was classified as retryable")
		}
	}
}

func TestPauseCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(pause(ctx, time.Hour), context.Canceled) {
		t.Fatal("pause ignored cancellation")
	}
}
