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
	isLiteAppSDK := domainpolicy.IsLiteAppSDKResource(host, path)
	if isLiteAppSDK {
		// utils.Info("[LiteAppTrace] sdk_request method=%s path=%s pid=%d range=%q cache_control=%q", Conn.Request.Method, path, Conn.PID, Conn.Request.Header.Get("Range"), Conn.Request.Header.Get("Cache-Control"))
	}
	if Conn.Request.Method != http.MethodGet || Conn.Request.Header.Get("Range") != "" {
		return false
	}
	if strings.HasPrefix(path, "/__wx_channels_api/") || domainpolicy.IsLiteAppAssetPath(host, path) {
		return false
	}

	needsRewrite := h.scriptHandler.isJavaScriptResource(host, path)
	upstream := *Conn.Request.URL
	strictWebAPICache := needsRewrite && !domainpolicy.IsLiteAppSDKResource(host, path)
	if strictWebAPICache {
		query := upstream.Query()
		if query.Has(webAPICacheKey) {
			query.Del(webAPICacheKey)
			upstream.RawQuery = query.Encode()
			// utils.Info("[Web API] 收到本次页面的业务模块请求，资源=%s", path)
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
			if isLiteAppSDK {
				// utils.Info("[LiteAppTrace] sdk_memory_cache path=%s bytes=%d", path, len(cached.body))
			}
			Conn.StopRequest(http.StatusOK, cached.body, cached.responseHeaders(now))
			return true
		}
	}

	targetURL := "https://res.wx.qq.com" + cacheKey
	statusCode, respHeaders, body, err := h.fetchWithRetry(Conn.Request.Context(), targetURL, Conn.Request.Header, needsRewrite)
	if err != nil {
		if isLiteAppSDK {
			// utils.Warn("[LiteAppTrace] sdk_upstream_error path=%s error=%v", path, err)
		}
		// utils.Warn("[CDN代理] 拉取失败 %s: %v", targetURL, err)
		return false
	}

	outHeaders := copySafeResponseHeaders(respHeaders)
	canCacheBody := !strictWebAPICache
	if needsRewrite && statusCode == http.StatusOK {
		rewritten, rewrote := h.scriptHandler.RewriteJSBody(host, path, body)
		if isLiteAppSDK {
			// utils.Info("[LiteAppTrace] sdk_rewrite path=%s rewritten=%t original_bytes=%d result_bytes=%d", path, rewrote, len(body), len(rewritten))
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
	if isLiteAppSDK && statusCode != http.StatusOK {
		// utils.Warn("[LiteAppTrace] sdk_upstream_status path=%s status=%d", path, statusCode)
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

func (h *CDNProxyHandler) fetchWithRetry(ctx context.Context, targetURL string, origHeaders http.Header, skipConditional bool) (int, http.Header, []byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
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
		resp, err := h.client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBodySize+1))
			_ = resp.Body.Close()
			if readErr == nil {
				if len(body) > maxRewriteBodySize {
					return 0, nil, nil, errors.New("cdn response exceeds max size")
				}
				return resp.StatusCode, resp.Header, body, nil
			}
			lastErr = readErr
		}
		if attempt < 2 {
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
