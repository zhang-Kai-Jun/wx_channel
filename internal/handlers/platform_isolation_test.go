package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	public "github.com/qtgolang/SunnyNet/public"
	"wx_channel/internal/assets"
	"wx_channel/internal/config"
	"wx_channel/internal/websocket"
)

func TestWindowsBypassesMacCDNProxy(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "windows"})
	proxy.client.Transport = testCDNTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("Windows must use develop response path")
		return nil, nil
	})
	conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("GET", "https://res.wx.qq.com"+webAPITestPath, nil)}
	if proxy.Handle(conn) || conn.Response != nil {
		t.Fatal("Mac CDN proxy intercepted Windows")
	}
}

func TestMacCDNCachePreservesMeaningfulQuery(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	requests := 0
	proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		body := `const flavor="` + req.URL.Query().Get("flavor") + `";const api={};export{api};`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/javascript"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for i, flavor := range []string{"a", "b", "a"} {
		conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("GET", "https://res.wx.qq.com"+webAPITestPath+"?flavor="+flavor+"&__w3_web_api="+strings.Repeat("x", i+1), nil)}
		if !proxy.Handle(conn) {
			t.Fatal("Mac CDN unhandled")
		}
		body, _ := io.ReadAll(conn.Response.Body)
		conn.Response.Body.Close()
		if !strings.Contains(string(body), `flavor="`+flavor+`"`) {
			t.Fatalf("cached a different resource: %s", body)
		}
	}
	if requests != 2 {
		t.Fatalf("expected two upstream resources, got %d", requests)
	}
}

func TestMacCDNDoesNotReuseUnregisteredOrPartialResources(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	proxy.rewriteCache[webAPITestPath] = cachedCDNResponse{body: []byte("native-only"), contentType: "application/javascript"}
	requests := 0
	proxy.client.Transport = testCDNTransport(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("const nativeOnly=1;"))}, nil
	})
	for i := 0; i < 2; i++ {
		conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("GET", "https://res.wx.qq.com"+webAPITestPath, nil)}
		if !proxy.Handle(conn) {
			t.Fatal("Mac response unhandled")
		}
		conn.Response.Body.Close()
	}
	if requests != 2 {
		t.Fatal("unregistered API response was reused")
	}
	request := httptest.NewRequest("GET", "https://res.wx.qq.com"+webAPITestPath, nil)
	request.Header.Set("Range", "bytes=0-10")
	if proxy.Handle(&SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: request}) || requests != 2 {
		t.Fatal("partial resource passed through CDN cache")
	}
}

func TestPlatformPrivateAPIBoundaries(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		h := NewAPIHandler(&config.Config{}, websocket.NewHub(nil))
		h.platform = platform
		conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("GET", "https://res.wx.qq.com/__wx_channels_api/health", nil)}
		if h.Handle(conn) != (platform == "darwin") {
			t.Fatalf("%s private CDN API boundary changed", platform)
		}
		conn = &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest("OPTIONS", "https://channels.weixin.qq.com/__wx_channels_api/health", nil)}
		conn.Request.Header.Set("Origin", "https://liteapp.weixin.qq.com")
		h.handleCORS(conn)
		if (conn.Response.Header.Get("Access-Control-Allow-Origin") != "") != (platform == "darwin") {
			t.Fatalf("%s inherited Mac CORS", platform)
		}
	}
}

func TestPlatformCopiedVideoLinks(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	source := string(assets.FeedJS)
	start := strings.Index(source, "copyLinkIconWrapper.onclick = function () {")
	if start < 0 {
		t.Fatal("copy handler missing")
	}
	end := strings.Index(source[start:], "// 复制到剪贴板函数")
	if end < 0 {
		t.Fatal("copy handler missing")
	}
	handler := strings.Replace(source[start:start+end], "copyLinkIconWrapper.onclick", "window.copyLink", 1)
	encoded, _ := json.Marshal(handler)
	script := `const assert=require('node:assert/strict'),vm=require('node:vm');
 for(const windows of [true,false])for(const home of [true,false])for(const lite of [false,true]){
  if(windows && lite)continue;
  let copied;
  const context={URL,URLSearchParams,window:{__wx_windows_web_navigation__:windows,location:{href:(lite?'https://liteapp.weixin.qq.com/a/finder/test/pages/lite/feed':'https://channels.weixin.qq.com/web/pages/'+(home?'home':'feed'))+'?oid='+(home?'':'work')+'&nid=nonce&skipLiteApp=1'},__wx_channels_store__:{profile:{id:'profile-work'}}},__copy_to_clipboard:x=>copied=x};
  vm.createContext(context);vm.runInContext(` + string(encoded) + `,context);context.window.copyLink();
  const u=new URL(copied);assert.equal(u.pathname,'/web/pages/feed');assert.equal(u.searchParams.get('oid'),home?'profile-work':'work');assert.equal(u.searchParams.get('skipLiteApp'),windows?'1':null);
 }`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("copy link: %v\n%s", err, out)
	}
}
