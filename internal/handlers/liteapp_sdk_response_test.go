package handlers

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	"github.com/qtgolang/SunnyNet/public"
	"github.com/stretchr/testify/require"
)

const sdkTestURL = "https://res.wx.qq.com/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js"

func sdkRequest(ctx context.Context, url string) *SunnyNet.HttpConn {
	return &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("GET", url, nil).WithContext(ctx)}
}

func TestLiteAppSDKResponse(t *testing.T) {
	const source = "window.libpag={};"
	for _, tc := range []struct {
		name                  string
		status                int
		body                  string
		mime                  string
		repeat                bool
		wantCalls, wantStatus int
	}{
		{"empty400", 400, "", "text/plain", false, 2, 200},
		{"empty200", 200, " ", "application/javascript", false, 2, 200},
		{"html200", 200, "<!doctype html>", "text/html", false, 2, 200},
		{"gateway", 502, "bad gateway", "text/plain", false, 2, 200},
		{"exhausted400", 400, "", "text/plain", true, 3, 400},
		{"exhausted200", 200, "", "application/javascript", true, 3, 502},
		{"denied", 403, "denied", "text/plain", true, 1, 403},
		{"rateLimited", 429, "slow down", "text/plain", true, 1, 429},
		{"badRequest", 400, "bad request", "text/plain", true, 1, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin", liteAppRuntimeJS: []byte("runtime();")})
			calls := 0
			proxy.client.Transport = testCDNTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				status, body, kind := 200, source, "application/javascript"
				if calls == 1 || tc.repeat {
					status, body, kind = tc.status, tc.body, tc.mime
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}, "Cache-Control": {"max-age=3600"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			req := sdkRequest(context.Background(), sdkTestURL)
			require.True(t, proxy.Handle(req))
			require.Equal(t, tc.wantCalls, calls)
			require.Equal(t, tc.wantStatus, req.Response.StatusCode)
			b, err := io.ReadAll(req.Response.Body)
			require.NoError(t, err)
			req.Response.Body.Close()
			require.Equal(t, "no-store", req.Response.Header.Get("Cache-Control"))
			if tc.wantStatus == 200 {
				require.Equal(t, source+"\n;runtime();", string(b))
				require.True(t, proxy.Handle(sdkRequest(context.Background(), sdkTestURL)))
				require.Equal(t, tc.wantCalls, calls)
			} else {
				require.False(t, bytes.Contains(b, []byte("runtime();")))
				require.Empty(t, proxy.rewriteCache)
			}
		})
	}
}

func TestLiteAppSDKRetryScope(t *testing.T) {
	for _, url := range []string{sdkTestURL, "https://res.wx.qq.com/other.js"} {
		proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin", liteAppRuntimeJS: []byte("runtime();")})
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		proxy.client.Transport = testCDNTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if url == sdkTestURL {
				cancel()
			}
			return &http.Response{StatusCode: 400, Header: http.Header{}, Body: http.NoBody}, nil
		})
		req := sdkRequest(ctx, url)
		require.True(t, proxy.Handle(req))
		cancel()
		require.Equal(t, 1, calls)
		if url != sdkTestURL {
			require.Equal(t, 400, req.Response.StatusCode)
			require.Empty(t, req.Response.Header.Get("Cache-Control"))
		}
	}
}

// 使用真实连接回放一次空 400，验证下一次请求不会复用出错连接。
func TestLiteAppSDKRetryFreshConnection(t *testing.T) {
	peers := make(chan string, 3)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peers <- r.RemoteAddr
		if len(peers) == 1 {
			w.Header().Set("Content-Length", "0")
			w.Header().Set("X-ErrNo", "-104")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = io.WriteString(w, "window.libpag={};")
	}))
	defer origin.Close()
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	defer proxy.client.CloseIdleConnections()
	status, _, body, err := proxy.fetchWithRetry(context.Background(), origin.URL+"/libpag.min.js", nil, true, true)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "window.libpag={};", string(body))
	require.Len(t, peers, 2)
	first, second := <-peers, <-peers
	require.NotEqual(t, first, second)
}
