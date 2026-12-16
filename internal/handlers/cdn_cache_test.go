package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	sunnyPublic "github.com/qtgolang/SunnyNet/public"
	"github.com/stretchr/testify/require"
)

func TestMacCDNRespectsNoStoreEvenForRewrittenResources(t *testing.T) {
	for _, path := range []string{"/style.css", webAPITestPath} {
		proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
		requests := 0
		proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Cache-Control": {"no-store"}},
				Body:       io.NopCloser(strings.NewReader("const api = {}; export {api};")),
			}, nil
		})
		for i := 0; i < 2; i++ {
			conn := &SunnyNet.HttpConn{Type: sunnyPublic.HttpSendRequest, Request: httptest.NewRequest("GET", "https://res.wx.qq.com"+path, nil)}
			require.True(t, proxy.Handle(conn))
			require.Equal(t, "no-store", conn.Response.Header.Get("Cache-Control"))
			conn.Response.Body.Close()
		}
		require.Equal(t, 2, requests, path)
	}
}

func TestMacCDNPreservesResponseVariantsAndHeaders(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	requests := 0
	proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		headers := make(http.Header)
		headers.Set("Cache-Control", "public, max-age=300")
		headers.Set("Access-Control-Allow-Origin", req.Header.Get("Origin"))
		headers.Set("Vary", "Accept-Language, Accept-Encoding")
		headers.Set("ETag", "\"upstream\"")
		return &http.Response{
			StatusCode: http.StatusOK, Header: headers,
			Body: io.NopCloser(strings.NewReader(req.Header.Get("Origin") + "|" + req.Header.Get("Accept-Language"))),
		}, nil
	})
	for _, request := range []struct {
		origin   string
		language string
	}{
		{"https://channels.weixin.qq.com", "zh"},
		{"https://channels.weixin.qq.com", "zh"},
		{"https://channels.weixin.qq.com", "en"},
		{"https://liteapp.weixin.qq.com", "en"},
		{"https://liteapp.weixin.qq.com", "en"},
	} {
		req := httptest.NewRequest("GET", "https://res.wx.qq.com/style.css", nil)
		req.Header.Set("Origin", request.origin)
		req.Header.Set("Accept-Language", request.language)
		conn := &SunnyNet.HttpConn{Type: sunnyPublic.HttpSendRequest, Request: req}
		require.True(t, proxy.Handle(conn))
		body, err := io.ReadAll(conn.Response.Body)
		require.NoError(t, err)
		conn.Response.Body.Close()
		require.Equal(t, request.origin+"|"+request.language, string(body))
		require.Equal(t, request.origin, conn.Response.Header.Get("Access-Control-Allow-Origin"))
		require.Equal(t, "Accept-Language, Accept-Encoding", conn.Response.Header.Get("Vary"))
		require.Equal(t, "\"upstream\"", conn.Response.Header.Get("ETag"))
		require.Equal(t, "public, max-age=300", conn.Response.Header.Get("Cache-Control"))
	}
	require.Equal(t, 3, requests)
}

func TestMacCDNCacheExpirationAndUncacheableVariants(t *testing.T) {
	request := make(http.Header)
	response := http.Header{"Cache-Control": {"max-age=120, s-maxage=10"}, "Age": {"7"}}
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	item := newCachedCDNResponse(request, response, response, []byte("data"), now)
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	proxy.storeResponse("/style.css", request, item)
	_, fresh := proxy.cachedResponse("/style.css", request, now.Add(2*time.Second))
	require.True(t, fresh)
	require.Equal(t, "9", item.responseHeaders(now.Add(2*time.Second)).Get("Age"))
	_, fresh = proxy.cachedResponse("/style.css", request, now.Add(3*time.Second))
	require.False(t, fresh)

	for _, vary := range []string{"*", "Cookie", "Authorization"} {
		response.Set("Vary", vary)
		uncacheable := newCachedCDNResponse(request, response, response, []byte("data"), now)
		require.True(t, uncacheable.expiresAt.IsZero(), vary)
	}
}

func TestMacCDNInvalidatesCachedBodyOnNotModified(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	requests := 0
	proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.Header.Get("If-None-Match") != "" {
			return &http.Response{
				StatusCode: http.StatusNotModified,
				Header:     http.Header{"Cache-Control": {"no-store"}, "Vary": {"Accept-Language"}},
				Body:       http.NoBody,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Cache-Control": {"max-age=60"}},
			Body:       io.NopCloser(strings.NewReader("resource")),
		}, nil
	})
	for _, tag := range []string{"", "\"previous\"", ""} {
		req := httptest.NewRequest("GET", "https://res.wx.qq.com/style.css", nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		conn := &SunnyNet.HttpConn{Type: sunnyPublic.HttpSendRequest, Request: req}
		require.True(t, proxy.Handle(conn))
		if tag != "" {
			require.Equal(t, http.StatusNotModified, conn.Response.StatusCode)
			require.Equal(t, "no-store", conn.Response.Header.Get("Cache-Control"))
		} else {
			require.Equal(t, http.StatusOK, conn.Response.StatusCode)
		}
		conn.Response.Body.Close()
	}
	require.Equal(t, 3, requests, "the next request must refetch after the 304 updated the cache policy")
}
