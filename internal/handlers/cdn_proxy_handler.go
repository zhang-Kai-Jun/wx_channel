package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"wx_channel/internal/domainpolicy"
	// "wx_channel/internal/utils"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	"github.com/qtgolang/SunnyNet/src/netdiag"
)

// CDNProxyHandler 使用 Go 标准库 HTTP/2 客户端代理 res.wx.qq.com 的静态资源 GET 请求，
// 自动重试 unexpected EOF，并对改写后的核心 JS（virtual_svg-icons-register / libpag）做内存缓存，
// 避免 SunnyNet 在高并发静态资源加载时偶发 EOF 导致视频号白屏。
type CDNProxyHandler struct {
	scriptHandler *ScriptHandler
	client        *http.Client
	mu            sync.RWMutex
	rewriteCache  map[string]cachedCDNResponse
}

type cachedCDNResponse struct {
	body      []byte
	headers   http.Header
	variant   http.Header
	storedAt  time.Time
	expiresAt time.Time
	age       time.Duration
}

var cdnRequestHeaders = []string{"User-Agent", "Referer", "Origin", "Accept", "Accept-Language"}

func NewCDNProxyHandler(scriptHandler *ScriptHandler) *CDNProxyHandler {
	transport := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	return &CDNProxyHandler{
		scriptHandler: scriptHandler,
		client: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
		},
		rewriteCache: make(map[string]cachedCDNResponse),
	}
}

func (h *CDNProxyHandler) Handle(Conn *SunnyNet.HttpConn) bool {
	if h.scriptHandler == nil || h.scriptHandler.targetOS() != "darwin" {
		return false
	}
	if Conn == nil || Conn.Request == nil || Conn.Request.URL == nil {
		return false
	}
	host := domainpolicy.RequestHost(Conn.Request)
	if host != "res.wx.qq.com" {
		return false
	}
	path := Conn.Request.URL.Path
	if Conn.Request.Method != http.MethodGet || Conn.Request.Header.Get("Range") != "" {
		return false
	}
	if strings.HasPrefix(path, "/__wx_channels_api/") || domainpolicy.IsLiteAppAssetPath(host, path) {
		return false
	}

	needsRewrite := h.scriptHandler.isJavaScriptResource(host, path)
	upstream := *Conn.Request.URL
	sdk := domainpolicy.IsLiteAppSDKResource(host, path)
	strictWebAPICache := needsRewrite && !sdk
	if strictWebAPICache {
		query := upstream.Query()
		if query.Has(webAPICacheKey) {
			query.Del(webAPICacheKey)
			upstream.RawQuery = query.Encode()
		}
	}
	cacheKey := upstream.RequestURI()
	staticResource := needsRewrite || isCacheableStaticCDNPath(path)
	var store, reuse bool
	if staticResource {
		store, reuse = cdnCacheRequest(Conn.Request.Header)
	}
	if reuse {
		now := time.Now()
		cached, ok := h.cachedResponse(cacheKey, Conn.Request.Header, now)
		if ok {
			if sdk {
				utils.LogFileInfo("[LiteAppSDK] cache=hit status=200 bytes=%d", len(cached.body))
			}
			Conn.StopRequest(http.StatusOK, cached.body, cached.responseHeaders(now))
			return true
		}
	}

	targetURL := "https://res.wx.qq.com" + cacheKey
	ctx := Conn.Request.Context()
	if sdk {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
	}
	statusCode, respHeaders, body, err := h.fetchWithRetry(ctx, targetURL, Conn.Request.Header, needsRewrite, sdk)
	if sdk && (err != nil || statusCode != http.StatusOK) {
		// 失败响应不能作为有效脚本落盘，也不要再交给通用转发器重复请求。
		headers := copySafeResponseHeaders(respHeaders)
		headers.Set("Cache-Control", "no-store")
		if err != nil {
			statusCode = http.StatusBadGateway
			body = nil
		}
		utils.Warn("[LiteAppSDK] load_failed status=%d bytes=%d", statusCode, len(body))
		Conn.StopRequest(statusCode, body, headers)
		return true
	}
	if err != nil {
		return false
	}

	outHeaders := copySafeResponseHeaders(respHeaders)
	canCacheBody := !strictWebAPICache
	if needsRewrite && statusCode == http.StatusOK {
		rewritten, rewrote := h.scriptHandler.RewriteJSBody(host, path, body)
		if sdk {
			if !rewrote {
				utils.Warn("[LiteAppSDK] runtime_unavailable")
				Conn.StopRequest(http.StatusBadGateway, []byte{}, http.Header{"Cache-Control": {"no-store"}})
				return true
			}
			utils.LogFileInfo("[LiteAppSDK] cache=miss status=200 source_bytes=%d output_bytes=%d", len(body), len(rewritten))
		}
		if rewrote {
			body = rewritten
			canCacheBody = !strictWebAPICache || bytes.Contains(body, []byte(webAPIRegistrationMarker))
		}
		if rewrote || strictWebAPICache {
			outHeaders.Del("ETag")
			outHeaders.Del("Last-Modified")
			outHeaders.Set("Cache-Control", "no-store")
		}
		if strictWebAPICache && !canCacheBody {
			// utils.Warn("[Web API] 模块未能注册 APILoaded，资源=%s；本次响应不缓存", path)
		}
	}
	if statusCode == http.StatusOK && staticResource && outHeaders.Get("Content-Type") == "" {
		outHeaders.Set("Content-Type", inferCDNContentType(path))
	}
	if store && (statusCode == http.StatusOK || statusCode == http.StatusNotModified) {
		var cached cachedCDNResponse
		if statusCode == http.StatusOK && canCacheBody && len(body) > 0 && len(body) <= 4<<20 {
			cached = newCachedCDNResponse(Conn.Request.Header, respHeaders, outHeaders, body, time.Now())
		}
		// A 304 has no body and can change the cache policy or Vary fields.
		h.storeResponse(cacheKey, Conn.Request.Header, cached)
	}

	Conn.StopRequest(statusCode, body, outHeaders)
	return true
}

func isCacheableStaticCDNPath(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".js") ||
		strings.HasSuffix(lower, ".css") ||
		strings.HasSuffix(lower, ".wasm")
}

func inferCDNContentType(path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".js"):
		return "application/javascript; charset=utf-8"
	case strings.HasSuffix(lower, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(lower, ".wasm"):
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}

// 只对固定的 LiteApp SDK 静态 GET 处理空 400 和临时网关故障。
// 有正文的 400、权限错误和限流等按上游状态直接返回。
func retryLiteAppSDK(status int, header http.Header, body []byte) bool {
	switch status {
	case http.StatusBadRequest:
		return len(body) == 0
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return header.Get("Retry-After") == ""
	case http.StatusOK:
		content := bytes.TrimSpace(body)
		kind := strings.ToLower(strings.TrimSpace(strings.SplitN(header.Get("Content-Type"), ";", 2)[0]))
		return len(content) == 0 || content[0] == '<' || kind == "text/html" || kind == "application/json"
	}
	return false
}

// 仅对重试请求使用独立连接，避免中断其他窗口正在使用的连接池。
func (h *CDNProxyHandler) fetchClient(fresh bool) *http.Client {
	transport, ok := h.client.Transport.(*http.Transport)
	if !fresh || !ok {
		return h.client
	}
	client := *h.client
	next := transport.Clone()
	next.DisableKeepAlives = true
	client.Transport = next
	return &client
}

func (h *CDNProxyHandler) fetchWithRetry(ctx context.Context, targetURL string, origHeaders http.Header, skipConditional, sdk bool) (status int, headers http.Header, data []byte, resultErr error) {
	// 拦截器成功响应的状态和总耗时由 SunnyNet 记录。这里补充回退前的失败和重试。
	trace := netdiag.Begin("mac_cdn", "res.wx.qq.com", netdiag.Fetch)
	defer func() {
		if resultErr != nil || trace.Attempts > 1 {
			trace.Finish(status, resultErr)
		}
	}()
	var lastErr error
	const attempts = 3
	for attempt := 0; attempt < attempts; attempt++ {
		trace.Attempts++
		trace.Next(netdiag.Fetch)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return 0, nil, nil, err
		}
		for _, k := range cdnRequestHeaders {
			for _, v := range origHeaders.Values(k) {
				req.Header.Add(k, v)
			}
		}
		if !skipConditional {
			for _, k := range []string{"If-None-Match", "If-Modified-Since"} {
				if v := origHeaders.Get(k); v != "" {
					req.Header.Set(k, v)
				}
			}
		}
		client := h.fetchClient(sdk && attempt > 0)
		if client != h.client {
			defer client.CloseIdleConnections()
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			trace.Next(netdiag.Body)
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBodySize+1))
			_ = resp.Body.Close()
			if readErr == nil {
				if len(body) > maxRewriteBodySize {
					return 0, nil, nil, errors.New("cdn response exceeds max size")
				}
				if !sdk || !retryLiteAppSDK(resp.StatusCode, resp.Header, body) {
					return resp.StatusCode, resp.Header, body, nil
				}
				utils.Warn("[LiteAppSDK] invalid_response attempt=%d status=%d bytes=%d", attempt+1, resp.StatusCode, len(body))
				if attempt+1 == attempts && resp.StatusCode != http.StatusOK {
					return resp.StatusCode, resp.Header, body, nil
				}
				readErr = errors.New("unusable LiteApp SDK response")
			}
			lastErr = readErr
		}
		trace.FailedAttempt(lastErr)
		if attempt+1 < attempts {
			select {
			case <-ctx.Done():
				return 0, nil, nil, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 150 * time.Millisecond):
			}
		}
	}
	return 0, nil, nil, lastErr
}

func copySafeResponseHeaders(src http.Header) http.Header {
	dst := http.Header{}
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "content-length", "content-encoding", "transfer-encoding", "connection", "keep-alive":
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
	return dst
}
