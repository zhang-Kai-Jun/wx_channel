package handlers

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"wx_channel/internal/domainpolicy"
	"wx_channel/internal/utils"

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
	body        []byte
	contentType string
}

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
	if Conn.Request.Method != http.MethodGet || Conn.Request.Header.Get("Range") != "" {
		return false
	}
	host := domainpolicy.RequestHost(Conn.Request)
	if host != "res.wx.qq.com" {
		return false
	}
	path := Conn.Request.URL.Path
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
			utils.Info("[Web API] 收到本次页面的业务模块请求，资源=%s", path)
		}
	}
	cacheKey := upstream.RequestURI()
	cacheable := needsRewrite || isCacheableStaticCDNPath(path)
	if cacheable {
		h.mu.RLock()
		cached, ok := h.rewriteCache[cacheKey]
		h.mu.RUnlock()
		if ok && (!strictWebAPICache || bytes.Contains(cached.body, []byte(webAPIRegistrationMarker))) {
			headers := http.Header{}
			headers.Set("Content-Type", cached.contentType)
			if needsRewrite {
				headers.Set("Cache-Control", "no-store")
			} else {
				headers.Set("Cache-Control", "public, max-age=86400")
			}
			headers.Set("Access-Control-Allow-Origin", "*")
			Conn.StopRequest(http.StatusOK, cached.body, headers)
			return true
		}
	}

	targetURL := "https://res.wx.qq.com" + cacheKey
	statusCode, respHeaders, body, err := h.fetchWithRetry(targetURL, Conn.Request.Header, needsRewrite)
	if err != nil {
		utils.Warn("[CDN代理] 拉取失败 %s: %v", targetURL, err)
		return false
	}

	outHeaders := copySafeResponseHeaders(respHeaders)
	canCacheBody := !strictWebAPICache
	if needsRewrite && statusCode == http.StatusOK {
		rewritten, rewrote := h.scriptHandler.RewriteJSBody(host, path, body)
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
			utils.Warn("[Web API] 模块未能注册 APILoaded，资源=%s；本次响应不缓存", path)
		}
	}
	if cacheable && canCacheBody && statusCode == http.StatusOK && len(body) > 0 && len(body) <= 4<<20 {
		if outHeaders.Get("Content-Type") == "" {
			outHeaders.Set("Content-Type", inferCDNContentType(path))
		}
		if !needsRewrite {
			outHeaders.Set("Cache-Control", "public, max-age=86400")
		}
		h.mu.Lock()
		if len(h.rewriteCache) < 256 {
			h.rewriteCache[cacheKey] = cachedCDNResponse{
				body:        body,
				contentType: outHeaders.Get("Content-Type"),
			}
		}
		h.mu.Unlock()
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

func (h *CDNProxyHandler) fetchWithRetry(targetURL string, origHeaders http.Header, skipConditional bool) (int, http.Header, []byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequest(http.MethodGet, targetURL, nil)
		if err != nil {
			return 0, nil, nil, err
		}
		for _, k := range []string{"User-Agent", "Referer", "Origin", "Accept", "Accept-Language", "Range"} {
			if v := origHeaders.Get(k); v != "" {
				req.Header.Set(k, v)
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
			time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBodySize+1))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
			continue
		}
		if len(body) > maxRewriteBodySize {
			return 0, nil, nil, errors.New("cdn response exceeds max size")
		}
		return resp.StatusCode, resp.Header, body, nil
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
