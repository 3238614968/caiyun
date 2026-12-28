package http

import (
	"bytes"
	"caiyun/internal/core/shumei"
	"caiyun/internal/utils"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const (
	defaultMaxRetries              = 3
	defaultRetryDelay              = time.Second
	retryDrainBodyLimit            = 64 << 10
	defaultCircuitFailureThreshold = 10
	defaultCircuitOpenTimeout      = 30 * time.Second
	defaultCircuitHalfOpenRequests = 5
)

// ErrUpstreamCircuitOpen indicates that the upstream protection circuit is
// open. Callers can surface a retryable operation failure without issuing more
// traffic to a known-unhealthy upstream.
var ErrUpstreamCircuitOpen = errors.New("upstream circuit is open")

// CircuitBreakerConfig controls the per-client upstream circuit breaker.
type CircuitBreakerConfig struct {
	FailureThreshold int
	OpenTimeout      time.Duration
	HalfOpenRequests int
}

func defaultCircuitBreakerConfig() CircuitBreakerConfig {
	return CircuitBreakerConfig{
		FailureThreshold: defaultCircuitFailureThreshold,
		OpenTimeout:      defaultCircuitOpenTimeout,
		HalfOpenRequests: defaultCircuitHalfOpenRequests,
	}
}

func normalizeCircuitBreakerConfig(config CircuitBreakerConfig) CircuitBreakerConfig {
	defaults := defaultCircuitBreakerConfig()
	if config.FailureThreshold <= 0 {
		config.FailureThreshold = defaults.FailureThreshold
	}
	if config.OpenTimeout <= 0 {
		config.OpenTimeout = defaults.OpenTimeout
	}
	if config.HalfOpenRequests <= 0 {
		config.HalfOpenRequests = defaults.HalfOpenRequests
	}
	return config
}

// circuitBreaker is deliberately small and dependency-free. It tracks complete
// logical requests, so a retry sequence counts at most one upstream failure.
type circuitBreaker struct {
	mu               sync.Mutex
	config           CircuitBreakerConfig
	consecutiveFails int
	openUntil        time.Time
	halfOpenInFlight int
}

func newCircuitBreaker(config CircuitBreakerConfig) *circuitBreaker {
	return &circuitBreaker{config: normalizeCircuitBreakerConfig(config)}
}

func (b *circuitBreaker) allow(now time.Time) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return nil
	}
	if now.Before(b.openUntil) {
		return ErrUpstreamCircuitOpen
	}
	if b.halfOpenInFlight >= b.config.HalfOpenRequests {
		return ErrUpstreamCircuitOpen
	}
	b.halfOpenInFlight++
	return nil
}

func (b *circuitBreaker) recordSuccess() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.consecutiveFails = 0
	b.openUntil = time.Time{}
	b.halfOpenInFlight = 0
}

func (b *circuitBreaker) recordFailure(now time.Time) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() {
		b.openUntil = now.Add(b.config.OpenTimeout)
		b.halfOpenInFlight = 0
		return
	}
	b.consecutiveFails++
	if b.consecutiveFails >= b.config.FailureThreshold {
		b.openUntil = now.Add(b.config.OpenTimeout)
		b.halfOpenInFlight = 0
	}
}

// ClientOption configures a Client without expanding global mutable state.
type ClientOption func(*Client)

// WithTransport replaces the outbound transport, primarily for deterministic
// protocol tests that must never contact upstream services.
func WithTransport(transport http.RoundTripper) ClientOption {
	return func(client *Client) {
		if transport != nil {
			client.client.Transport = transport
		}
	}
}

// WithCircuitBreakerConfig configures upstream fault protection. It is useful
// for tests and for deployments that need a stricter recovery budget.
func WithCircuitBreakerConfig(config CircuitBreakerConfig) ClientOption {
	return func(client *Client) {
		client.breaker = newCircuitBreaker(config)
	}
}

// RequestOption controls opt-in retry behavior for a single request.
// Safe methods (GET, HEAD and OPTIONS) retry by default; all other methods
// require an explicit idempotency guarantee.
type RequestOption func(*requestOptions)

type requestOptions struct {
	idempotencyKey        string
	timeout               time.Duration
	withoutCookieJar      bool
	withoutRetries        bool
	withoutDefaultHeaders bool
	withoutRedirects      bool
}

// WithoutRedirects keeps a sensitive independent protocol on its configured
// endpoint. The redirect response is returned for normal status validation.
func WithoutRedirects() RequestOption {
	return func(options *requestOptions) { options.withoutRedirects = true }
}

// WithoutDefaultHeaders is for an independent upstream protocol whose explicit
// headers must not inherit cloud Basic/JWT credentials or cloud device fields.
func WithoutDefaultHeaders() RequestOption {
	return func(options *requestOptions) { options.withoutDefaultHeaders = true }
}

// WithoutRetries is for upstream mutation endpoints exposed as HTTP GET.
// A timeout may mean the action happened, so transport retries are unsafe.
func WithoutRetries() RequestOption {
	return func(options *requestOptions) { options.withoutRetries = true }
}

// WithoutCookieJar uses only the request's explicit cookies. It prevents a
// shared jar from adding a stale, duplicate session cookie; the shared client
// and its jar are not modified. Set-Cookie is still available on the response.
func WithoutCookieJar() RequestOption {
	return func(options *requestOptions) { options.withoutCookieJar = true }
}

// WithRequestTimeout overrides the timeout for this request, including body reads,
// while preserving the shared transport and cookie jar.
func WithRequestTimeout(timeout time.Duration) RequestOption {
	return func(options *requestOptions) { options.timeout = timeout }
}

// WithIdempotencyKey opts a request into retries and sends Idempotency-Key.
// An empty key is ignored and therefore does not enable retries for an unsafe
// method.
func WithIdempotencyKey(key string) RequestOption {
	return func(options *requestOptions) {
		key = strings.TrimSpace(key)
		if key != "" {
			options.idempotencyKey = key
		}
	}
}

// Client HTTP 客户端
type Client struct {
	client           *http.Client
	maxRetries       int
	retryDelay       time.Duration
	userAgent        string
	auth             string // Basic Auth
	jwtToken         string
	jwtTokenGP       string // gp.mcloud.139.com 域专用 JWT（2026-11-03 起服务端按网关分域）
	ssoToken         string
	userDomain       string
	clientInfo       string
	deviceInfo       string
	deviceID         string
	deviceMu         sync.RWMutex
	deviceOnce       sync.Once
	deviceErr        error
	deviceLive       bool
	account          string
	netType          string
	channelSrc       string
	cookieJar        *cookiejar.Jar
	breaker          *circuitBreaker
	sessionMu        sync.Mutex
	preparedSessions map[string]time.Time
}

// NewClient 创建 HTTP 客户端
func NewClient(options ...ClientOption) *Client {
	jar, _ := cookiejar.New(nil)

	// 使用新版 Android 客户端信息（与最新版移动云盘脚本一致）
	androidClientInfo := "6|127.0.0.1|1|12.5.4|realme|RMX5060|BCFF2BBA6881DD8E4971803C63DDB5E4|02-00-00-00-00-00|android 15|1264X2592|zh||||032|0|"
	deviceID := "BCFF2BBA6881DD8E4971803C63DDB5E4"

	client := &Client{
		client: &http.Client{
			Timeout:   30 * time.Second,
			Jar:       jar,
			Transport: otelhttp.NewTransport(NewCoc3ProfileTransport(taskTransport)),
		},
		maxRetries: defaultMaxRetries,
		retryDelay: defaultRetryDelay,
		userAgent:  shumei.RandomMarketUserAgent(),
		clientInfo: androidClientInfo,
		deviceInfo: androidClientInfo,
		deviceID:   deviceID,
		netType:    "1",
		channelSrc: "10000023",
		cookieJar:  jar,
		breaker:    newCircuitBreaker(defaultCircuitBreakerConfig()),
	}
	for _, option := range options {
		if option != nil {
			option(client)
		}
	}
	return client
}

// SetAuth 设置认证信息（只存储base64部分，不包含"Basic "前缀）
func (c *Client) SetAuth(auth string) {
	// Authorization scheme names are case-insensitive per HTTP; callers may
	// paste either "Basic" or "basic" from a client trace.
	auth = strings.TrimSpace(auth)
	if len(auth) >= 6 && strings.EqualFold(auth[:6], "Basic ") {
		auth = strings.TrimSpace(auth[6:])
	}
	c.auth = auth
	// The App WebView carries its current Basic payload as cookieTokenKey.
	// Keep this account credential scoped to the activity host; public downloads
	// use the separate credential-free client.
	if c.cookieJar != nil {
		u, _ := url.Parse("https://m.mcloud.139.com/")
		cookie := &http.Cookie{Name: "cookieTokenKey", Path: "/", Secure: true, MaxAge: -1}
		if decoded, err := base64.StdEncoding.DecodeString(auth); err == nil && strings.Count(string(decoded), ":") >= 2 {
			cookie.Value, cookie.MaxAge = url.QueryEscape(auth), 0
		}
		c.cookieJar.SetCookies(u, []*http.Cookie{cookie})
	}
}

// GetBasicAuthorization returns this client's native credential for explicitly
// scoped API requests. Callers must never log or persist the returned header.
func (c *Client) GetBasicAuthorization() string {
	if c.auth == "" {
		return ""
	}
	return "Basic " + c.auth
}

func (c *Client) GetUserAgent() string { return c.userAgent }

// SetJWTToken 设置 JWT Token
func (c *Client) SetJWTToken(token string) {
	c.jwtToken = token
	if token == "" {
		return
	}
	c.userDomain = extractUserDomainIDFromJWT(token)

	for _, domain := range []string{"m.mcloud.139.com", "mrp.mcloud.139.com", "caiyun.feixin.10086.cn"} {
		c.SetCookie("jwtToken", token, domain)
	}
	c.SetCookie("sensors_stay_time", fmt.Sprintf("%d", time.Now().UnixMilli()), "m.mcloud.139.com")
	if c.userDomain != "" {
		c.SetCookie("userDomainId", c.userDomain, "m.mcloud.139.com")
	}
}

// SetJWTTokenGP 设置 gp.mcloud.139.com 域专用 JWT。
// 2026-11-03 起服务端 JWT 严格按网关分域：m/caiyun 只认 m 票，gp 只认 gp 票
// （拿 m 票打 gp 的 signin/shake/bill/luckybag 回 90001 未登录）。
// gp 票须用单独的 ssoToken 经 gp auth-service 换取（sso 单次消费）。
func (c *Client) SetJWTTokenGP(token string) {
	c.jwtTokenGP = strings.TrimSpace(token)
	if c.jwtTokenGP == "" {
		return
	}
	c.SetCookie("jwtToken", c.jwtTokenGP, "gp.mcloud.139.com")
}

// GetJWTTokenGP 获取 gp 域 JWT（可能为空，调用方自行降级）。
func (c *Client) GetJWTTokenGP() string {
	return c.jwtTokenGP
}

// GetJWTTokenForURL 按目标 URL 选择 JWT（2026-11-03 网关分域）：
//   - gp 域 /ycloud/*（signin/bill/luckybag 等新服务）只认 gp 票；
//   - gp 域 /market/*（shake-server/manager/prizeApi 等老营销平台）只认 m 票
//     ★ shake-server 拿 gp 票回 90001，拿 m/7071 票正常 —— 按路径而非主机区分；
//   - 其余主机一律 m 票。gp 票未设置时回落 m 票（旧行为）。
func (c *Client) GetJWTTokenForURL(rawurl string) string {
	if u, err := url.Parse(rawurl); err == nil &&
		u.Hostname() == "gp.mcloud.139.com" &&
		!strings.HasPrefix(u.Path, "/market/") && c.jwtTokenGP != "" {
		return c.jwtTokenGP
	}
	return c.jwtToken
}

// SetSSOToken 设置当前 SSO Token
func (c *Client) SetSSOToken(token string) {
	c.ssoToken = strings.TrimSpace(token)
}

// SetMarketAccount 设置当前账号标识，用于写入新版签到页依赖的 .thumbcache_* 设备指纹 Cookie。
func (c *Client) SetMarketAccount(account string) {
	account = strings.TrimSpace(account)

	c.deviceMu.Lock()
	c.account = account
	deviceID := c.deviceID
	deviceLive := c.deviceLive
	c.deviceMu.Unlock()

	if deviceLive {
		c.seedMarketDeviceCookie(deviceID, account)
	}
}

// GetMarketAccount returns the current account for native cloud API requests.
func (c *Client) GetMarketAccount() string {
	c.deviceMu.Lock()
	defer c.deviceMu.Unlock()
	return c.account
}

// SetUserAgent 设置 User-Agent
func (c *Client) SetUserAgent(ua string) {
	c.userAgent = ua
}

// SetClientInfo 设置客户端信息
func (c *Client) SetClientInfo(info string) {
	c.clientInfo = info
	c.deviceInfo = info
}

func (c *Client) GetClientInfo() string { return c.clientInfo }

// GetJWTToken 获取当前 JWT Token
func (c *Client) GetJWTToken() string {
	return c.jwtToken
}

// GetSSOToken 获取当前 SSO Token
func (c *Client) GetSSOToken() string {
	return c.ssoToken
}

// GetUserDomainID 获取当前 userDomainId
func (c *Client) GetUserDomainID() string {
	return c.userDomain
}

// GetDeviceID 获取当前设备标识
func (c *Client) GetDeviceID() string {
	c.deviceMu.RLock()
	defer c.deviceMu.RUnlock()
	return c.deviceID
}

// SetDeviceID 设置当前设备标识。传入不带 B 前缀的数美 deviceId 时会自动补齐。
func (c *Client) SetDeviceID(deviceID string) {
	c.setDeviceID(deviceID, true)
}

// EnsureShumeiDeviceID 懒加载数美 deviceprofile/v4 deviceId。
func (c *Client) EnsureShumeiDeviceID(ctx context.Context) error {
	return c.EnsureShumeiDeviceIDWithUserAgent(ctx, c.userAgent)
}

func (c *Client) EnsureShumeiDeviceIDWithUserAgent(ctx context.Context, userAgent string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	c.deviceOnce.Do(func() {
		var err error
		if manualDeviceID := strings.TrimSpace(os.Getenv("CAIYUN_SHUMEI_DEVICE_ID")); manualDeviceID != "" {
			c.setDeviceID(manualDeviceID, true)
		} else {
			var deviceID string
			deviceID, err = shumei.FetchDeviceIDWithUserAgent(ctx, c.client, "", userAgent)
			if err == nil && deviceID != "" {
				c.setDeviceID(deviceID, true)
			}
		}

		c.deviceMu.Lock()
		c.deviceErr = err
		c.deviceMu.Unlock()
	})

	c.deviceMu.RLock()
	defer c.deviceMu.RUnlock()
	if c.deviceLive && c.deviceID != "" {
		return nil
	}
	return c.deviceErr
}

// SetCookie 设置 Cookie
func (c *Client) SetCookie(name, value, domain string) {
	u, _ := url.Parse("https://" + domain)
	cookie := &http.Cookie{
		Name:   name,
		Value:  value,
		Domain: domain,
		Path:   "/",
	}
	c.cookieJar.SetCookies(u, []*http.Cookie{cookie})
}

func (c *Client) setDeviceID(deviceID string, deviceLive bool) {
	deviceID = shumei.NormalizeDeviceID(deviceID)
	if deviceID == "" {
		return
	}

	c.deviceMu.Lock()
	c.deviceID = deviceID
	if deviceLive {
		c.deviceLive = true
	}
	account := c.account
	shouldSeedCookie := c.deviceLive
	c.deviceMu.Unlock()

	if shouldSeedCookie {
		c.seedMarketDeviceCookie(deviceID, account)
	}
}

func (c *Client) seedMarketDeviceCookie(deviceID, account string) {
	shumei.SeedDeviceCookies(c.cookieJar, "https://m.mcloud.139.com/", deviceID, "")
}

// GetCookies 获取指定域名的所有 Cookie
func (c *Client) GetCookies(domain string) []*http.Cookie {
	u, _ := url.Parse("https://" + domain)
	return c.cookieJar.Cookies(u)
}

// buildHeaders 构建请求头
func (c *Client) buildHeaders(reqURL string, customHeaders map[string]string) map[string]string {
	headers := make(map[string]string)

	// 默认请求头
	headers["User-Agent"] = c.userAgent
	headers["Accept"] = "application/json, text/plain, */*"
	headers["Content-Type"] = "application/json;charset=UTF-8"
	headers["x-yun-client-info"] = c.clientInfo
	headers["x-DeviceInfo"] = c.deviceInfo
	headers["x-NetType"] = c.netType
	headers["x-requested-with"] = "com.chinamobile.mcloud"
	headers["charset"] = "utf-8"
	if deviceID := c.GetDeviceID(); deviceID != "" {
		headers["deviceId"] = deviceID
	}

	// 解析 URL
	u, _ := url.Parse(reqURL)
	hostname := u.Hostname()

	// 根据域名设置 Authorization
	// c.auth 存储的是纯 base64 字符串（不包含 "Basic " 前缀）
	// 对于 caiyun/mrp/m 域名:
	//   authorization = "Basic " + c.auth
	//   jwttoken = m 域票
	// 对于 gp 域名（2026-11-03 起网关分域）:
	//   jwttoken = gp 域票（未设置时回落 m 票，保持旧行为）
	// 对于其他域名:
	//   authorization = "Basic " + c.auth
	if hostname == "gp.mcloud.139.com" {
		if token := c.GetJWTTokenForURL(reqURL); token != "" {
			headers["jwttoken"] = token
			headers["jwtToken"] = token
		}
		if c.auth != "" {
			headers["Authorization"] = "Basic " + c.auth
		}
	} else if strings.Contains(hostname, "caiyun.feixin.10086.cn") ||
		strings.Contains(hostname, "mrp.mcloud.139.com") ||
		strings.Contains(hostname, "m.mcloud.139.com") {
		if c.jwtToken != "" {
			headers["jwttoken"] = c.jwtToken
			headers["jwtToken"] = c.jwtToken
		}
		if c.auth != "" {
			headers["Authorization"] = "Basic " + c.auth
		}
	} else if c.auth != "" {
		headers["Authorization"] = "Basic " + c.auth
	}

	// HTTP field names are case-insensitive. Merge defaults before overrides,
	// otherwise jwtToken/jwttoken become two values on the wire and custom
	// x-deviceinfo can coexist with (rather than replace) x-DeviceInfo.
	merged := make(map[string]string, len(headers)+len(customHeaders))
	for key, value := range headers {
		merged[http.CanonicalHeaderKey(key)] = value
	}
	for key, value := range customHeaders {
		if value != "" {
			merged[http.CanonicalHeaderKey(key)] = value
		}
	}

	// gp 域票兜底强制：活动层通用头（buildMarketHeaders 等）可能显式带上 m 票，
	// 目标是 gp /ycloud/* 时必须换成 gp 票，否则服务端回 90001（2026-11-03 分域）。
	// ★ 例外：gp /market/*（shake-server 等老营销平台）反而只认 m 票，不换。
	if hostname == "gp.mcloud.139.com" && !strings.HasPrefix(u.Path, "/market/") && c.jwtTokenGP != "" {
		merged[http.CanonicalHeaderKey("jwtToken")] = c.jwtTokenGP
	}

	return merged
}

// Request HTTP 请求方法。GET、HEAD 和 OPTIONS 会在网络错误、超时或
// 5xx 响应时自动重试；其他方法默认只发送一次。
func (c *Client) Request(method, reqURL string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.RequestWithOptions(method, reqURL, headers, body)
}

// RequestWithOptions performs a request without a caller-provided context.
// Unsafe methods retry only when a non-empty WithIdempotencyKey is
// supplied explicitly and the upstream honors that key.
func (c *Client) RequestWithOptions(method, reqURL string, headers map[string]string, body interface{}, options ...RequestOption) (*http.Response, error) {
	return c.RequestWithContextOptions(context.Background(), method, reqURL, headers, body, options...)
}

// RequestWithContext HTTP 请求方法（带 context 取消）。GET、HEAD 和
// OPTIONS 默认重试；POST、PATCH、PUT、DELETE 等方法默认禁止自动重试。
func (c *Client) RequestWithContext(ctx context.Context, method, reqURL string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.RequestWithContextOptions(ctx, method, reqURL, headers, body)
}

// RequestWithContextOptions performs a request with explicit per-request retry
// options. WithIdempotencyKey both enables retries for an unsafe method and
// attaches the key. Unsafe operations cannot opt in without a server-side key.
func (c *Client) RequestWithContextOptions(ctx context.Context, method, reqURL string, headers map[string]string, body interface{}, optionFns ...RequestOption) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.breaker.allow(time.Now()); err != nil {
		return nil, fmt.Errorf("upstream request rejected: %w", err)
	}

	requestOptions := requestOptions{}
	for _, apply := range optionFns {
		if apply != nil {
			apply(&requestOptions)
		}
	}
	requestClient := c.client
	if requestOptions.timeout > 0 || requestOptions.withoutCookieJar || requestOptions.withoutRedirects {
		localClient := *c.client
		if requestOptions.timeout > 0 {
			localClient.Timeout = requestOptions.timeout
		}
		if requestOptions.withoutCookieJar {
			localClient.Jar = nil
		}
		if requestOptions.withoutRedirects {
			localClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		requestClient = &localClient
	}

	maxRetries := 0
	if !requestOptions.withoutRetries && (methodRetriesByDefault(method) || requestOptions.idempotencyKey != "") {
		maxRetries = c.maxRetries
		if maxRetries < 0 {
			maxRetries = 0
		}
	}
	retryDelay := c.retryDelay
	if retryDelay < 0 {
		retryDelay = 0
	}

	// 预先序列化请求体为 []byte，确保允许重试时可以重新构建 Reader。
	var bodyBytes []byte
	if body != nil {
		switch value := body.(type) {
		case string:
			bodyBytes = []byte(value)
		case []byte:
			bodyBytes = value
		default:
			jsonData, err := json.Marshal(body)
			if err != nil {
				return nil, fmt.Errorf("序列化请求体失败: %w", err)
			}
			bodyBytes = jsonData
		}
	}

	var lastResp *http.Response
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 && retryDelay > 0 {
			timer := time.NewTimer(retryBackoff(retryDelay, attempt))
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		var reqBody io.Reader
		if bodyBytes != nil {
			reqBody = bytes.NewReader(bodyBytes)
		}

		req, err := http.NewRequestWithContext(ctx, method, reqURL, reqBody)
		if err != nil {
			return nil, fmt.Errorf("创建请求失败: %w", err)
		}

		var allHeaders map[string]string
		if requestOptions.withoutDefaultHeaders {
			allHeaders = make(map[string]string, len(headers))
			for key, value := range headers {
				allHeaders[http.CanonicalHeaderKey(key)] = value
			}
		} else {
			allHeaders = c.buildHeaders(reqURL, headers)
		}
		if requestOptions.idempotencyKey != "" {
			allHeaders["Idempotency-Key"] = requestOptions.idempotencyKey
		}
		for key, value := range allHeaders {
			req.Header.Set(key, value)
		}

		resp, err := requestClient.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			lastErr = fmt.Errorf("请求失败: %w", err)
			lastResp = nil
			continue
		}

		if resp.StatusCode >= http.StatusInternalServerError {
			lastResp = resp
			lastErr = nil
			if attempt < maxRetries {
				// Drain a bounded prefix so keep-alive connections can be reused
				// without buffering an untrusted large error response.
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, retryDrainBodyLimit))
				_ = resp.Body.Close()
			}
			continue
		}

		// 成功或 4xx 响应均立即返回，并关闭/复位断路器。
		c.breaker.recordSuccess()
		return resp, nil
	}

	if lastResp != nil {
		c.breaker.recordFailure(time.Now())
		return lastResp, nil
	}
	if lastErr != nil {
		c.breaker.recordFailure(time.Now())
	}
	return nil, lastErr
}

// retryBackoff applies capped exponential backoff plus up to 25% jitter so
// concurrent clients do not retry a recovering upstream in lockstep.
func retryBackoff(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt < 1 {
		attempt = 1
	}
	shift := attempt - 1
	if shift > 6 {
		shift = 6
	}
	backoff := base * time.Duration(1<<shift)
	jitterWindow := backoff / 4
	if jitterWindow <= 0 {
		return backoff
	}
	return backoff + time.Duration(rand.Int63n(int64(jitterWindow)+1))
}

func methodRetriesByDefault(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// Get GET 请求
func (c *Client) Get(url string, headers map[string]string) (*http.Response, error) {
	return c.Request("GET", url, headers, nil)
}

func (c *Client) GetWithContext(ctx context.Context, url string, headers map[string]string) (*http.Response, error) {
	return c.RequestWithContext(ctx, "GET", url, headers, nil)
}

// Post POST 请求
func (c *Client) Post(url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.Request("POST", url, headers, body)
}

func (c *Client) PostWithTimeout(url string, headers map[string]string, body interface{}, timeout time.Duration) (*http.Response, error) {
	return c.RequestWithOptions("POST", url, headers, body, WithRequestTimeout(timeout))
}

func (c *Client) PostWithContext(ctx context.Context, url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.RequestWithContext(ctx, "POST", url, headers, body)
}

// Put PUT 请求
func (c *Client) Put(url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.Request("PUT", url, headers, body)
}

// PutPresigned sends bytes to a presigned upload URL without the cloud account's
// Authorization, JWT, device headers or cookies. Signed object-storage URLs
// must receive only the headers included in their signature.
func (c *Client) PutPresigned(rawURL, contentType string, data []byte) (*http.Response, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("无效的预签名上传地址")
	}
	req, err := http.NewRequest(http.MethodPut, rawURL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// Use a fresh client so the account cookie jar is not consulted for this host.
	return (&http.Client{Timeout: c.client.Timeout, Transport: c.client.Transport}).Do(req)
}

// GetPublicBytes fetches an HTTPS asset without account headers or cookies.
// It shares only the transport, so tests can replace it without live network.
func (c *Client) GetPublicBytes(rawURL string, maxBytes int64) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("无效的公开素材地址")
	}
	if maxBytes <= 0 {
		maxBytes = utils.DefaultMaxResponseBodyBytes
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "image/*")
	resp, err := (&http.Client{Timeout: c.client.Timeout, Transport: c.client.Transport}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("公开素材请求状态码: %d", resp.StatusCode)
	}
	return utils.ReadLimitedBody(resp.Body, maxBytes)
}

func (c *Client) PutWithContext(ctx context.Context, url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.RequestWithContext(ctx, "PUT", url, headers, body)
}

// Delete DELETE 请求
func (c *Client) Delete(url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.Request("DELETE", url, headers, body)
}

func (c *Client) DeleteWithContext(ctx context.Context, url string, headers map[string]string, body interface{}) (*http.Response, error) {
	return c.RequestWithContext(ctx, "DELETE", url, headers, body)
}

// ParseJSONResponse 解析 JSON 响应
func (c *Client) ParseJSONResponse(resp *http.Response, result interface{}) error {
	if resp == nil {
		return fmt.Errorf("响应为空")
	}
	defer resp.Body.Close()

	body, err := utils.ReadLimitedBody(resp.Body, utils.DefaultMaxResponseBodyBytes)
	if err != nil {
		return fmt.Errorf("读取响应体失败: %w", err)
	}

	if err := json.Unmarshal(body, result); err != nil {
		// 截断上游响应体片段，避免把整个 5MB 响应塞进 error 链路造成日志膨胀或泄漏。
		snippet := string(body)
		if len(snippet) > 512 {
			snippet = snippet[:512] + "...(truncated)"
		}
		return fmt.Errorf("解析 JSON 失败: %w, body: %s", err, snippet)
	}

	return nil
}

// ReadResponseBody 读取响应体（返回字符串）
func (c *Client) ReadResponseBody(resp *http.Response) (string, error) {
	if resp == nil {
		return "", fmt.Errorf("响应为空")
	}
	defer resp.Body.Close()

	body, err := utils.ReadLimitedBody(resp.Body, utils.DefaultMaxResponseBodyBytes)
	if err != nil {
		return "", fmt.Errorf("读取响应体失败: %w", err)
	}

	return string(body), nil
}

// Sleep 休眠（毫秒）
func (c *Client) Sleep(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

func extractUserDomainIDFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}

	payload := parts[1]
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}

	var body struct {
		Sub interface{} `json:"sub"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ""
	}

	switch sub := body.Sub.(type) {
	case map[string]interface{}:
		if value, ok := sub["userDomainId"].(string); ok {
			return strings.TrimSpace(value)
		}
	case string:
		var nested map[string]interface{}
		if err := json.Unmarshal([]byte(sub), &nested); err == nil {
			if value, ok := nested["userDomainId"].(string); ok {
				return strings.TrimSpace(value)
			}
		}
	}

	return ""
}
