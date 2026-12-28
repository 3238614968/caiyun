package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	corehttp "caiyun/internal/core/http"

	"github.com/google/uuid"
)

const (
	activity26AdURL        = "https://ad.mcloud.139.com/advertapi/adv-config/adv-config/adFilter/batchGetAdInfos"
	activity26FileOrigin   = "https://personal-kd-njs.yun.139.com"
	activity26ScanSaveURL  = "https://orches.yun.139.com/adaptor/ai-camera/scans/pic/save"
	activity26AdAppKey     = "1967764451616755712|1967764455861391360"
	activity26AdSigningKey = "7fd8071cabc748a9"
	activity26ImageLimit   = 8 << 20
	activity26JSONLimit    = 2 << 20
	activity26ScanPolls    = 10
)

// Only media transport is replaceable in synthetic tests. Production always
// uses the credential-free, DNS-checked public transport, never the cloud jar.
type activity26ExperienceMedia struct {
	download func(context.Context, string, string) ([]byte, error)
	upload   func(context.Context, string, []byte) error
}

// Public images have an exact business-domain allowlist. Upload/result URLs
// instead originate in authenticated service responses and may use dynamic EOS
// hosts; they still require HTTPS, no userinfo/IP literal, and public DNS only.
func activity26MediaURL(rawURL string, publicImage bool) error {
	if len(rawURL) == 0 || len(rawURL) > 8192 || strings.TrimSpace(rawURL) != rawURL {
		return errors.New("活动素材地址格式无效")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return errors.New("活动素材只允许无凭据的HTTPS地址")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(host, ".") || net.ParseIP(host) != nil || strings.ContainsAny(host, "\\%\r\n\t") {
		return errors.New("活动素材主机格式无效")
	}
	if publicImage && host != "mcloud.139.com" && host != "yun.139.com" && !strings.HasSuffix(host, ".mcloud.139.com") && !strings.HasSuffix(host, ".yun.139.com") {
		return errors.New("活动图片主机尚未确认")
	}
	return nil
}

var activity26NonPublicNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("fec0::/10"),
}

func activity26PublicIP(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range activity26NonPublicNetworks {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// Resolve once, reject a mixed public/private response, and dial only a checked
// IP. TLS still verifies the URL hostname. There is no second DNS lookup and no
// proxy/default transport that can sidestep the address check.
func activity26DialPublic(ctx context.Context, network, address string,
	lookup func(context.Context, string) ([]net.IPAddr, error),
	dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || net.ParseIP(host) != nil {
		return nil, errors.New("活动素材连接地址无效")
	}
	addresses, err := lookup(ctx, host)
	if err != nil || len(addresses) == 0 || len(addresses) > 32 {
		return nil, errors.New("活动素材公网解析未确认")
	}
	for _, candidate := range addresses {
		if candidate.Zone != "" || !activity26PublicIP(candidate.IP) {
			return nil, errors.New("活动素材解析含非公网地址，未连接")
		}
	}
	for _, candidate := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		connection, err := dial(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return connection, nil
		}
	}
	return nil, errors.New("活动素材公网连接未完成")
}

func activity26MediaHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return activity26DialPublic(ctx, network, address, net.DefaultResolver.LookupIPAddr, dialer.DialContext)
		},
	}
	return &http.Client{Transport: transport, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func activity26DownloadMediaContext(ctx context.Context, rawURL, userAgent string) ([]byte, error) {
	client := activity26MediaHTTPClient()
	defer client.CloseIdleConnections()
	return activity26DownloadMediaWithClient(ctx, rawURL, userAgent, client)
}

func activity26DownloadMediaWithClient(ctx context.Context, rawURL, userAgent string, client *http.Client) ([]byte, error) {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := activity26MediaURL(rawURL, true); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("工位图片下载参数无效")
	}
	req.Header.Set("Accept", "image/png,image/jpeg")
	req.Header.Set("User-Agent", userAgent)
	// Even an injected test client cannot add a cookie jar or follow redirects.
	isolated := *client
	isolated.Jar = nil
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := isolated.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("工位图片下载未完成")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > activity26ImageLimit {
		return nil, errors.New("工位图片下载状态或体积不符合限制")
	}
	content, err := io.ReadAll(io.LimitReader(resp.Body, activity26ImageLimit+1))
	if err != nil || len(content) == 0 || len(content) > activity26ImageLimit {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("工位图片下载内容无效或超过上限")
	}
	return content, nil
}

func activity26PutMediaContext(ctx context.Context, rawURL string, content []byte) error {
	client := activity26MediaHTTPClient()
	defer client.CloseIdleConnections()
	return activity26PutMediaWithClient(ctx, rawURL, content, client)
}

func activity26PutMediaWithClient(ctx context.Context, rawURL string, content []byte, client *http.Client) error {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if activity26MediaURL(rawURL, false) != nil || len(content) == 0 || len(content) > activity26ImageLimit {
		return errors.New("活动图片上传地址或体积不符合限制")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, bytes.NewReader(content))
	if err != nil {
		return errors.New("活动图片上传参数无效")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("User-Agent", "")
	isolated := *client
	isolated.Jar = nil
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := isolated.Do(req)
	if err != nil {
		return activity26ExperienceUnknown("活动图片上传", ctx.Err())
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return activity26ExperienceUnknown("活动图片上传状态未确认", nil)
	}
	return nil
}

func activity26ExperienceContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func activity26ExperienceUnknown(operation string, cause error) error {
	if cause != nil && (errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded)) {
		return fmt.Errorf("%s: %w", operation, errors.Join(ErrActivity26OutcomeUnknown, cause))
	}
	return fmt.Errorf("%s: %w", operation, ErrActivity26OutcomeUnknown)
}

// These are fixed native service URLs, not URLs supplied by advertising data.
// All credentials are explicit and neither retries nor redirects are allowed.
func (api *CaiyunAPI) activity26ExperienceRaw(ctx context.Context, operation, endpoint string, headers map[string]string, payload any, write bool, timeout time.Duration) (string, error) {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if api == nil || api.client == nil {
		return "", errors.New("活动体验缺少客户端，未发送请求")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("活动体验接口地址无效，未发送请求")
	}
	switch u.Host {
	case "ad.mcloud.139.com", "personal-kd-njs.yun.139.com", "ai.yun.139.com", "orches.yun.139.com":
	default:
		return "", errors.New("活动体验接口主机未确认，未发送请求")
	}
	fail := func(cause error) (string, error) {
		if write {
			return "", activity26ExperienceUnknown(operation, cause)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s请求或响应未确认", operation)
	}
	resp, err := api.client.RequestWithContextOptions(ctx, http.MethodPost, endpoint, headers, payload,
		corehttp.WithoutDefaultHeaders(), corehttp.WithoutCookieJar(), corehttp.WithoutRetries(), corehttp.WithoutRedirects(), corehttp.WithRequestTimeout(timeout))
	if err != nil {
		return fail(ctx.Err())
	}
	if resp == nil || resp.Body == nil {
		return fail(nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(nil)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, activity26JSONLimit+1))
	if err != nil || len(body) > activity26JSONLimit {
		return fail(ctx.Err())
	}
	return string(body), nil
}

func activity26ExperienceData(operation, body string, write bool) (json.RawMessage, error) {
	data, err := activity26AIData(operation, body)
	if err == nil {
		return data, nil
	}
	var business *ActivityBusinessError
	if !write || errors.As(err, &business) {
		return nil, err
	}
	return nil, activity26ExperienceUnknown(operation, err)
}

// Native HCY files acknowledge success with success=true and/or code=0/0000.
// Like validateFileUploadResponse, reject contradictory fields and missing acks.
// Keep this separate from the AI decoder: success=true alone is not an AI ack.
func activity26NativeFileData(operation, body string, write bool) (json.RawMessage, error) {
	fail := func(message string) (json.RawMessage, error) {
		if write {
			return nil, activity26ExperienceUnknown(operation, nil)
		}
		return nil, fmt.Errorf("%s: %s", operation, message)
	}
	var envelope struct {
		Success *bool           `json:"success"`
		Code    any             `json:"code"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(body), &envelope) != nil {
		return fail("原生文件响应格式无效")
	}
	if envelope.Code != nil {
		code := fmt.Sprint(envelope.Code)
		if code != "0" && code != "0000" {
			if envelope.Success != nil && *envelope.Success {
				return fail("原生文件成功标记与业务码冲突")
			}
			// Preserve numeric business failures without echoing arbitrary server
			// strings, objects, messages or upload URLs in an error.
			if value, err := strconv.ParseInt(code, 10, 64); err == nil && value != 0 {
				return nil, &ActivityBusinessError{Operation: operation, Code: strconv.FormatInt(value, 10), Message: "服务端未受理；未自动重试"}
			}
			return fail("原生文件响应业务码未确认成功")
		}
	}
	if envelope.Success != nil && !*envelope.Success {
		return fail("原生文件响应明确失败")
	}
	if envelope.Success == nil && envelope.Code == nil {
		return fail("原生文件响应缺少成功确认")
	}
	return envelope.Data, nil
}

// Implements only the signature format and constants supplied with the request.
// It does not extract keys or probe/alter the service's cryptographic checks.
func activity26AdSignature(randValue, tid string) (string, error) {
	if len(randValue) < aes.BlockSize || len(tid) == 0 {
		return "", errors.New("广告请求标识无效")
	}
	plain := []byte(strings.ToUpper("x-yun-app-key=" + activity26AdAppKey + "&x-yun-rand=" + randValue + "&x-yun-tid=" + tid))
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher([]byte(activity26AdSigningKey))
	if err != nil {
		return "", errors.New("广告请求签名初始化失败")
	}
	encoded := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, []byte(randValue[len(randValue)-aes.BlockSize:])).CryptBlocks(encoded, plain)
	return base64.StdEncoding.EncodeToString(encoded), nil
}

// activity26AdTemplatesContext returns the selected position's raw JSON array
// from body[position]. No account or template identifiers are copied from probes.
func (api *CaiyunAPI) activity26AdTemplatesContext(ctx context.Context, position string) (json.RawMessage, error) {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if position != "66679" && position != "49589" {
		return nil, errors.New("未确认的活动广告位，未发送请求")
	}
	headers, err := api.activity26DeviceHeaders()
	if err != nil {
		return nil, err
	}
	if headers["x-yun-uni"] == "" {
		return nil, errors.New("活动广告缺少当前账号用户标识")
	}
	number, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return nil, errors.New("生成广告请求标识失败")
	}
	stamp := fmt.Sprint(time.Now().UnixMilli())
	randValue := fmt.Sprint(number.Int64()+100000) + stamp
	tid := stamp + uuid.NewString()
	signature, err := activity26AdSignature(randValue, tid)
	if err != nil {
		return nil, err
	}
	headers["x-yun-app-key"] = activity26AdAppKey
	headers["x-yun-rand"] = randValue
	headers["x-yun-tid"] = tid
	headers["x-yun-neauth"] = signature
	body, err := api.activity26ExperienceRaw(ctx, "活动素材广告", activity26AdURL, headers, map[string]any{
		"adposIdList": []string{position}, "channel": "10000023", "client": "android", "version": activity26Version,
		"userId": api.client.GetUserDomainID(),
	}, false, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var result struct {
		ReturnCode json.RawMessage            `json:"returnCode"`
		Body       map[string]json.RawMessage `json:"body"`
	}
	if json.Unmarshal([]byte(body), &result) != nil {
		return nil, errors.New("活动素材广告响应格式无效")
	}
	code := strings.TrimSpace(string(result.ReturnCode))
	if strings.HasPrefix(code, `"`) && json.Unmarshal(result.ReturnCode, &code) != nil {
		return nil, errors.New("活动素材广告业务码无效")
	}
	if len(code) == 0 || len(code) > 16 {
		return nil, errors.New("活动素材广告业务码无效")
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return nil, errors.New("活动素材广告业务码无效")
		}
	}
	if code != "0" && code != "0000" {
		return nil, &ActivityBusinessError{Operation: "活动素材广告", Code: code, Message: "服务端未受理；未自动重试"}
	}
	materials := result.Body[position]
	var items []json.RawMessage
	if json.Unmarshal(materials, &items) != nil || len(items) == 0 || len(items) > 64 {
		return nil, errors.New("活动广告位未返回有界素材列表")
	}
	for _, item := range items {
		if !strings.HasPrefix(strings.TrimSpace(string(item)), "{") {
			return nil, errors.New("活动广告素材格式无效")
		}
	}
	return materials, nil
}

func (api *CaiyunAPI) activity26WorkstationImageURL(ctx context.Context) (string, error) {
	data, err := api.activity26AdTemplatesContext(ctx, "66679")
	if err != nil {
		return "", err
	}
	var materials []struct {
		HitPic string `json:"hitPic"`
	}
	if json.Unmarshal(data, &materials) != nil {
		return "", errors.New("工位广告图片格式无效")
	}
	for _, material := range materials {
		if activity26MediaURL(material.HitPic, true) == nil {
			return material.HitPic, nil
		}
	}
	return "", errors.New("工位图片主机尚未确认，未下载素材")
}

// Re-encode the actual runtime hitPic, not a substitute image. A fresh PNG text
// chunk prevents content-hash reuse; an existing cloud object is never deleted.
func activity26UniqueWorkstationPNG(content []byte) ([]byte, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || (format != "png" && format != "jpeg") || config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 || int64(config.Width)*int64(config.Height) > 4<<20 {
		return nil, errors.New("工位广告图片格式或尺寸不符合限制")
	}
	img, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, errors.New("工位广告图片解码失败")
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil || buf.Len() > activity26ImageLimit-128 {
		return nil, errors.New("工位广告图片编码失败或超过上限")
	}
	text := []byte("activity26\x00" + uuid.NewString())
	chunk := make([]byte, 12+len(text))
	binary.BigEndian.PutUint32(chunk[:4], uint32(len(text)))
	copy(chunk[4:8], "tEXt")
	copy(chunk[8:], text)
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	encoded := buf.Bytes()
	output := make([]byte, 0, len(encoded)+len(chunk))
	output = append(output, encoded[:len(encoded)-12]...)
	output = append(output, chunk...)
	output = append(output, encoded[len(encoded)-12:]...)
	return output, nil
}

func (api *CaiyunAPI) activity26FileHeaders() (map[string]string, error) {
	headers, err := api.activity26DeviceHeaders()
	if err != nil {
		return nil, err
	}
	if headers["x-yun-uni"] == "" {
		return nil, errors.New("活动文件操作缺少当前账号用户标识")
	}
	headers["x-yun-app-channel"] = "10000023"
	headers["x-huawei-channelSrc"] = "10000023"
	headers["x-yun-op-type"] = "1"
	headers["x-yun-sub-op-type"] = "100"
	return headers, nil
}

func activity26ExperienceID(raw json.RawMessage) string {
	var value string
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		if json.Unmarshal(raw, &value) != nil {
			return ""
		}
	} else {
		value = string(raw)
		for _, c := range value {
			if c < '0' || c > '9' {
				return ""
			}
		}
	}
	if value == "" || value == "0" || value == "null" || value == "/" || len(value) > 256 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\t") {
		return ""
	}
	return value
}

// Return only a resource confirmed as newly created by this invocation, even
// when a later upload stage fails. The caller may recycle that resource alone.
func (api *CaiyunAPI) activity26UploadWorkstation(ctx context.Context, content []byte, media activity26ExperienceMedia) (string, error) {
	return api.activity26UploadImage(ctx, content, media, false)
}

func (api *CaiyunAPI) activity26UploadImage(ctx context.Context, content []byte, media activity26ExperienceMedia, backup bool) (ownedID string, taskErr error) {
	headers, err := api.activity26FileHeaders()
	if err != nil {
		return "", err
	}
	if backup {
		headers["x-yun-op-type"] = "2"
		headers["x-yun-sub-op-type"] = "200"
	}
	if len(content) == 0 || len(content) > activity26ImageLimit {
		return "", errors.New("活动图片上传体积不符合限制")
	}
	size := len(content)
	hash := sha256Hex(content)
	part := map[string]any{"parallelHashCtx": map[string]any{"partOffset": 0}, "partNumber": 1, "partSize": size, "start": 0, "end": size - 1}
	body, err := api.activity26ExperienceRaw(ctx, "工位图片创建", activity26FileOrigin+"/hcy/file/create", headers, map[string]any{
		"parentFileId": "/", "name": "activity26_workstation_" + uuid.NewString() + ".png", "type": "file", "size": size,
		"fileRenameMode": "auto_rename", "contentHash": hash, "contentHashAlgorithm": "SHA256", "contentType": "image/png",
		"parallelUpload": false, "partInfos": []any{part},
	}, true, 60*time.Second)
	if err != nil {
		return "", err
	}
	data, err := activity26NativeFileData("工位图片创建", body, true)
	if err != nil {
		return "", err
	}
	var created struct {
		FileID      json.RawMessage `json:"fileId"`
		UploadID    string          `json:"uploadId"`
		Exist       bool            `json:"exist"`
		RapidUpload bool            `json:"rapidUpload"`
		PartInfos   []struct {
			UploadURL string `json:"uploadUrl"`
		} `json:"partInfos"`
	}
	if json.Unmarshal(data, &created) != nil || activity26ExperienceID(created.FileID) == "" || created.Exist || created.RapidUpload {
		return "", activity26ExperienceUnknown("未确认工位图片为本次新建资源，未清理已有文件", nil)
	}
	ownedID = activity26ExperienceID(created.FileID)
	if created.UploadID == "" || len(created.PartInfos) > 16 {
		return ownedID, activity26ExperienceUnknown("工位图片创建未返回有效上传信息", nil)
	}
	uploadURL := ""
	for _, partInfo := range created.PartInfos {
		if partInfo.UploadURL != "" {
			uploadURL = partInfo.UploadURL
			break
		}
	}
	if uploadURL == "" {
		body, err = api.activity26ExperienceRaw(ctx, "工位图片上传地址", activity26FileOrigin+"/hcy/file/getUploadUrl", headers, map[string]any{
			"fileId": ownedID, "uploadId": created.UploadID, "partInfos": []any{part},
		}, false, 30*time.Second)
		if err != nil {
			return ownedID, err
		}
		data, err = activity26NativeFileData("工位图片上传地址", body, false)
		if err != nil {
			return ownedID, err
		}
		var urls struct {
			UploadURL string `json:"uploadUrl"`
			PartInfos []struct {
				UploadURL string `json:"uploadUrl"`
			} `json:"partInfos"`
		}
		if json.Unmarshal(data, &urls) != nil || len(urls.PartInfos) > 16 {
			return ownedID, errors.New("工位图片上传地址格式无效")
		}
		uploadURL = urls.UploadURL
		for _, partInfo := range urls.PartInfos {
			if uploadURL == "" {
				uploadURL = partInfo.UploadURL
			}
		}
	}
	if err := activity26MediaURL(uploadURL, false); err != nil {
		return ownedID, errors.New("工位图片上传主机尚未确认，未发送图片")
	}
	if media.upload == nil {
		media.upload = activity26PutMediaContext
	}
	if err := media.upload(ctx, uploadURL, content); err != nil {
		return ownedID, err
	}
	body, err = api.activity26ExperienceRaw(ctx, "工位图片上传完成", activity26FileOrigin+"/hcy/file/complete", headers, map[string]any{
		"fileId": ownedID, "uploadId": created.UploadID, "contentHash": hash, "contentHashAlgorithm": "SHA256",
	}, true, 60*time.Second)
	if err != nil {
		return ownedID, err
	}
	_, err = activity26NativeFileData("工位图片上传完成", body, true)
	return ownedID, err
}

func (api *CaiyunAPI) activity26RecycleWorkstation(ctx context.Context, fileID string) error {
	headers, err := api.activity26FileHeaders()
	if err != nil {
		return err
	}
	body, err := api.activity26ExperienceRaw(ctx, "回收本次工位图片", activity26FileOrigin+"/hcy/recyclebin/batchTrash", headers, map[string]any{"fileIds": []string{fileID}}, true, 30*time.Second)
	if err != nil {
		return err
	}
	_, err = activity26NativeFileData("回收本次工位图片", body, true)
	return err
}

// Activity26WorkstationContext submits a real recognizeType=4 request using the
// current slot-66679 hitPic and this account's newly uploaded file. Performed is
// not activity completion; callers must re-read the activity task table.
func (api *CaiyunAPI) Activity26WorkstationContext(ctx context.Context) (*Activity26ActionResult, error) {
	return api.activity26WorkstationContext(ctx, activity26ExperienceMedia{})
}

func (api *CaiyunAPI) activity26WorkstationContext(ctx context.Context, media activity26ExperienceMedia) (result *Activity26ActionResult, taskErr error) {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	pictureURL, err := api.activity26WorkstationImageURL(ctx)
	if err != nil {
		return nil, err
	}
	if media.download == nil {
		media.download = activity26DownloadMediaContext
	}
	content, err := media.download(ctx, pictureURL, api.client.GetUserAgent())
	if err != nil {
		return nil, err
	}
	content, err = activity26UniqueWorkstationPNG(content)
	if err != nil {
		return nil, err
	}
	fileID, err := api.activity26UploadWorkstation(ctx, content, media)
	if fileID != "" {
		defer func() {
			// Ownership is already confirmed, including partial upload failures.
			// Recycle once even after task cancellation, but never without a bound.
			cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancelCleanup()
			if cleanupErr := api.activity26RecycleWorkstation(cleanupCtx, fileID); cleanupErr != nil {
				taskErr = errors.Join(taskErr, cleanupErr)
			}
		}()
	}
	if err != nil {
		return nil, err
	}
	body, err := api.activity26AIRawContext(ctx, http.MethodPost, "/api/image/aiRecognize", map[string]any{
		"channelId": "101", "userId": api.client.GetUserDomainID(), "recognizeType": "4", "fileId": fileID,
		"sendType": "3", "imageExt": "png", "supplierType": 7, "timeout": 30000, "keyWords": "工位",
	}, false)
	if err != nil {
		return nil, err
	}
	if _, err := activity26ExperienceData("工位识别", body, true); err != nil {
		return nil, err
	}
	return &Activity26ActionResult{Performed: true, Message: "已提交真实工位识别，完成状态以活动任务表为准"}, nil
}

func (api *CaiyunAPI) activity26ScanHeaders(save bool) (map[string]string, error) {
	headers, err := api.activity26DeviceHeaders()
	if err != nil {
		return nil, err
	}
	if headers["x-yun-uni"] == "" {
		return nil, errors.New("扫描文档缺少当前账号用户标识")
	}
	headers["x-yun-app-channel"] = "10000023"
	headers["x-huawei-channelSrc"] = "10000023"
	headers["x-NetType"] = "1"
	headers["x-MM-Source"] = "032"
	headers["x-SvcType"] = "1"
	if save {
		headers["x-yun-api-version"] = "3"
		headers["hcy-cool-flag"] = "1"
		headers["Content-Type"] = "application/json; charset=UTF-8"
	}
	return headers, nil
}

// Activity26ScanContext follows the existing 204 camera algorithm -> bounded
// resultList polling -> encrypted orches save chain. It never replays a write.
func (api *CaiyunAPI) Activity26ScanContext(ctx context.Context) (*Activity26ActionResult, error) {
	return api.activity26ScanContext(ctx, 6*time.Second)
}

func (api *CaiyunAPI) activity26ScanContext(ctx context.Context, pollInterval time.Duration) (*Activity26ActionResult, error) {
	ctx = activity26ExperienceContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	headers, err := api.activity26ScanHeaders(false)
	if err != nil {
		return nil, err
	}
	portrait, _, err := funaiImageInputs()
	if err != nil {
		return nil, errors.New("扫描文档图片准备失败")
	}
	body, err := api.activity26ExperienceRaw(ctx, "扫描文档算法", AIYunURL+"/api/image/aiCamera/algorithmLayout", headers, map[string]any{
		"userId": api.client.GetUserDomainID(), "channelId": "100101", "algorithmNames": []string{"PhotoEnhance"},
		"angleDetection": false, "dewarp": false, "base64": portrait, "fileId": nil, "fileUrl": nil,
		"fileName": "activity26_scan_" + uuid.NewString(), "supplierType": 7, "sendType": 2, "imageExt": "jpg", "uploadToCloud": true,
	}, true, 120*time.Second)
	if err != nil {
		return nil, err
	}
	data, err := activity26ExperienceData("扫描文档算法", body, true)
	if err != nil {
		return nil, err
	}
	var created struct {
		TaskID json.RawMessage `json:"taskId"`
	}
	if json.Unmarshal(data, &created) != nil || activity26ExperienceID(created.TaskID) == "" {
		return nil, activity26ExperienceUnknown("扫描文档未返回有效任务标识", nil)
	}
	taskID := activity26ExperienceID(created.TaskID)
	fileURL := ""
	for attempt := 0; attempt < activity26ScanPolls; attempt++ {
		if attempt > 0 && pollInterval > 0 {
			timer := time.NewTimer(pollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, activity26ExperienceUnknown("扫描文档结果待确认", ctx.Err())
			case <-timer.C:
			}
		}
		body, err = api.activity26ExperienceRaw(ctx, "扫描文档结果查询", AIYunURL+"/api/outer/async/task/resultList", headers, map[string]any{
			"taskIds": []string{taskID}, "userId": api.client.GetUserDomainID(),
		}, false, 60*time.Second)
		if err != nil {
			return nil, activity26ExperienceUnknown("扫描文档结果待确认", err)
		}
		data, err = activity26ExperienceData("扫描文档结果查询", body, false)
		if err != nil {
			var business *ActivityBusinessError
			if errors.As(err, &business) {
				return nil, err
			}
			return nil, activity26ExperienceUnknown("扫描文档结果待确认", err)
		}
		var batches []struct {
			ResultList []struct {
				FileURLList []string `json:"fileUrlList"`
			} `json:"resultList"`
		}
		if json.Unmarshal(data, &batches) != nil || len(batches) > 16 {
			return nil, activity26ExperienceUnknown("扫描文档结果格式无效", nil)
		}
		for _, batch := range batches {
			if len(batch.ResultList) > 64 {
				return nil, activity26ExperienceUnknown("扫描文档结果超过上限", nil)
			}
			for _, item := range batch.ResultList {
				if len(item.FileURLList) > 0 {
					fileURL = item.FileURLList[0]
					break
				}
			}
			if fileURL != "" {
				break
			}
		}
		if fileURL != "" {
			break
		}
	}
	if fileURL == "" {
		return nil, activity26ExperienceUnknown("扫描文档轮询已达上限，未重建算法任务", nil)
	}
	if activity26MediaURL(fileURL, false) != nil {
		return nil, activity26ExperienceUnknown("扫描文档结果主机尚未确认，未提交保存", nil)
	}
	headers, err = api.activity26ScanHeaders(true)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(map[string]any{"scanType": 1, "fileInfoList": []map[string]any{{"order": 1, "picFileUrl": fileURL}}})
	if err != nil {
		return nil, errors.New("扫描文档保存参数编码失败")
	}
	encrypted, err := encryptScanTransport(plain)
	if err != nil {
		return nil, errors.New("扫描文档保存参数编码失败")
	}
	body, err = api.activity26ExperienceRaw(ctx, "扫描文档保存", activity26ScanSaveURL, headers, encrypted, true, 90*time.Second)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "{") {
		decoded, decryptErr := decryptScanTransport(body)
		if decryptErr != nil {
			return nil, activity26ExperienceUnknown("扫描文档保存响应无法确认", nil)
		}
		body = string(decoded)
	}
	data, err = activity26ExperienceData("扫描文档保存", body, true)
	if err != nil {
		return nil, err
	}
	var saved struct {
		ScanRecordID json.RawMessage `json:"scanRecordId"`
	}
	if json.Unmarshal(data, &saved) != nil || activity26ExperienceID(saved.ScanRecordID) == "" {
		return nil, activity26ExperienceUnknown("扫描文档保存未返回有效记录标识", nil)
	}
	return &Activity26ActionResult{Performed: true, Message: "已提交真实文档扫描并保存，完成状态以活动任务表为准"}, nil
}
