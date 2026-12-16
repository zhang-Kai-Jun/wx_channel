package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	public "github.com/qtgolang/SunnyNet/public"
)

const feedBundlePath = "/t/wx_fed/finder/web/finder-preview/res/assets/feed.test.js"
const feedNavigationSource = `const existing="https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&eid=old";const next="https://channels.weixin.qq.com/web/pages/feed?eid="+id+"&context_id="+context;import "./detail.js";`

func TestPlatformNavigationRedirect(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, location := range []string{
			"https://channels.weixin.qq.com/web/pages/feed?eid=a%2Bb&context_id=kept#comments",
			"/web/pages/feed?eid=relative#comments",
			"//channels.weixin.qq.com/finder-preview/pages/sph?id=preview",
			"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=0&eid=kept",
			"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&eid=kept",
			"https://channels.weixin.qq.com/web/pages/feed?eid=kept&skipLiteApp=0&skipLiteApp=1",
			"https://channels.weixin.qq.com.attacker.test/web/pages/feed?eid=external",
			"https://other.test/?next=channels.weixin.qq.com",
		} {
			t.Run(platform+"/"+location, func(t *testing.T) {
				h := newScriptResponseTestHandler(t)
				h.platform = platform
				conn := &SunnyNet.HttpConn{Type: public.HttpResponseOK,
					Request:  httptest.NewRequest(http.MethodGet, "https://channels.weixin.qq.com/web/pages/s?q=travel", nil),
					Response: &http.Response{StatusCode: 302, Header: http.Header{"Location": {location}}},
				}
				h.Handle(conn)
				got := conn.Response.Header.Get("Location")
				parsed, _ := url.Parse(location)
				if platform != "windows" || (parsed.Hostname() != "" && parsed.Hostname() != "channels.weixin.qq.com") {
					if got != location {
						t.Fatalf("unrelated navigation changed: %s", got)
					}
					return
				}
				actual, err := url.Parse(got)
				if err != nil || actual.Query().Get("skipLiteApp") != "1" || len(actual.Query()["skipLiteApp"]) != 1 || actual.Query().Get("eid") != parsed.Query().Get("eid") || actual.Fragment != parsed.Fragment {
					t.Fatalf("Windows redirect lost identity or Web protection: %s (%v)", got, err)
				}
				h.Handle(conn)
				if conn.Response.Header.Get("Location") != got {
					t.Fatal("redirect rewrite is not idempotent")
				}
			})
		}
	}
}

func TestPlatformNavigationResponseAndCDN(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			h := newScriptResponseTestHandler(t)
			h.platform = platform
			conn := &SunnyNet.HttpConn{Type: public.HttpResponseOK,
				Request:  httptest.NewRequest(http.MethodGet, "https://res.wx.qq.com"+feedBundlePath, nil),
				Response: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/javascript"}}, Body: io.NopCloser(strings.NewReader(feedNavigationSource))},
			}
			handled := h.Handle(conn)
			body, _ := io.ReadAll(conn.Response.Body)
			conn.Response.Body.Close()
			want := feedNavigationSource
			if platform == "windows" {
				want = strings.Replace(want, "feed?eid=", "feed?skipLiteApp=1&eid=", 1)
				want = strings.Replace(want, `detail.js"`, `detail.js?v=test"`, 1)
			}
			if string(body) != want || handled != (platform == "windows") {
				t.Fatalf("response navigation: handled=%v body=%s", handled, body)
			}
			if again, _ := h.RewriteJSBody("res.wx.qq.com", feedBundlePath, body); string(again) != want {
				t.Fatal("JS rewrite is not idempotent")
			}

			if platform == "windows" {
				return
			}
			proxy := NewCDNProxyHandler(h)
			requests := 0
			proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				if requests == 2 && req.Header.Get("If-None-Match") != "\"native\"" {
					t.Fatalf("conditional request did not reach upstream: %q", req.Header.Get("If-None-Match"))
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/javascript"}, "ETag": {"\"native\""}}, Body: io.NopCloser(strings.NewReader(feedNavigationSource))}, nil
			})
			for i := 0; i < 2; i++ {
				request := httptest.NewRequest(http.MethodGet, "https://res.wx.qq.com"+feedBundlePath, nil)
				if i == 1 {
					request.Header.Set("If-None-Match", "\"native\"")
				}
				conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: request}
				if !proxy.Handle(conn) {
					t.Fatal("CDN response unhandled")
				}
				body, _ := io.ReadAll(conn.Response.Body)
				conn.Response.Body.Close()
				if string(body) != want {
					t.Fatalf("CDN request %d lost platform policy: %s", i, body)
				}
			}
			if requests != 2 {
				t.Fatalf("expected cache revalidation, requests=%d", requests)
			}
			cached := &SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: httptest.NewRequest(http.MethodGet, "https://res.wx.qq.com"+feedBundlePath, nil)}
			if !proxy.Handle(cached) || requests != 2 {
				t.Fatalf("expected static resource cache hit, requests=%d", requests)
			}
			cached.Response.Body.Close()
		})
	}
}

func TestPlatformNavigationHTML(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			h := newScriptResponseTestHandler(t)
			h.platform = platform
			source := `<html><head><link rel="modulepreload" href="https://res.wx.qq.com` + webAPITestPath + `"></head></html>`
			conn := &SunnyNet.HttpConn{Type: public.HttpResponseOK,
				Request:  httptest.NewRequest(http.MethodGet, "https://channels.weixin.qq.com/web/pages/feed", nil),
				Response: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(source))},
			}
			if !h.Handle(conn) {
				t.Fatal("HTML injection missing")
			}
			body, _ := io.ReadAll(conn.Response.Body)
			conn.Response.Body.Close()
			if bytes.Contains(body, []byte(`type="importmap"`)) != (platform == "darwin") {
				t.Fatal("Mac Web API import map isolation changed")
			}
			if bytes.Contains(body, []byte("__worker3_windows_web_hook__")) != (platform == "windows") {
				t.Fatal("Windows bridge isolation changed")
			}
		})
	}
}

func TestPlatformNavigationWindowsFreshScripts(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			h := newScriptResponseTestHandler(t)
			h.platform = platform
			source := `import {api} from "./api.js";import "./side.js";const lazy=import("./lazy.js");`
			body, _ := h.RewriteJSBody("res.wx.qq.com", feedBundlePath, []byte(source))
			if strings.Contains(string(body), "api.js?v=test") != (platform == "windows") {
				t.Fatal("Windows dependency refresh missing or applied to Mac")
			}
			if again, _ := h.RewriteJSBody("res.wx.qq.com", feedBundlePath, body); string(again) != string(body) {
				t.Fatal("dependency versions added twice")
			}
		})
	}
}

func TestPlatformNavigationTemplateURL(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		h := newScriptResponseTestHandler(t)
		h.platform = platform
		for _, prefix := range []string{"https://", "//"} {
			source := "const target=`" + prefix + "channels.weixin.qq.com/web/pages/feed?eid=${id}#${anchor}`;"
			want := source
			if platform == "windows" {
				want = strings.Replace(source, "feed?eid=", "feed?skipLiteApp=1&eid=", 1)
			}
			body, _ := h.RewriteJSBody("res.wx.qq.com", feedBundlePath, []byte(source))
			if string(body) != want {
				t.Fatalf("%s template corrupted: got %s want %s", platform, body, want)
			}
		}
	}
}

func TestPlatformNavigationBridgeAndLiteAppIsolation(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			h := newScriptResponseTestHandler(t)
			h.platform = platform
			injected := h.buildInjectedScripts("/web/pages/s")
			if strings.Contains(injected, "__worker3_windows_web_hook__") != (platform == "windows") {
				t.Fatal("Windows bridge policy not isolated by platform")
			}
			h.SetLiteAppRuntimeScript([]byte("window.__liteapp_test__=true;"))
			body, changed := h.RewriteJSBody("res.wx.qq.com", "/t/wx_fed/cdn_libs/res/libpag/4.3/libpag.min.js", []byte("native();"))
			if platform == "windows" {
				if changed || string(body) != "native();" {
					t.Fatal("Windows SDK modified")
				}
				return
			}
			if !changed || !bytes.Contains(body, []byte("__liteapp_test__")) || bytes.Contains(body, []byte("skipLiteApp")) {
				t.Fatal("LiteApp SDK injection changed")
			}
		})
	}
}

func TestPlatformNavigationBridgeExecutes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	h := newScriptResponseTestHandler(t)
	h.platform = "windows"
	var hook string
	for _, match := range regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(h.buildInjectedScripts("/web/pages/s"), -1) {
		if strings.Contains(match[1], "__worker3_windows_web_hook__") {
			hook = match[1]
			break
		}
	}
	if hook == "" {
		t.Fatal("Windows bridge hook missing")
	}
	encoded, _ := json.Marshal(hook)
	script := `const assert=require('node:assert/strict'),vm=require('node:vm');
const hook=` + string(encoded) + `;
for(const lazy of [false,true]){
 const calls=[],listeners={};
 const bridge={invoke:function(...args){calls.push({self:this,args});return 'native-result';}};
 const context={URL,window:{},document:{addEventListener:(name,fn)=>{listeners[name]=fn;}},console};
 if(!lazy)context.window.WeixinJSBridge=bridge;
 vm.createContext(context);vm.runInContext(hook,context);vm.runInContext(hook,context);
 if(lazy)context.window.WeixinJSBridge=bridge;
 if(listeners.WeixinJSBridgeReady)listeners.WeixinJSBridgeReady();
 const callback=()=>{};
 for(const raw of [
 'https://channels.weixin.qq.com/web/pages/feed?eid=a%2Bb&context_id=kept#comments',
 'https://channels.weixin.qq.com/web/pages/feed?eid=two&skipLiteApp=0',
 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&eid=three',
 'https://channels.weixin.qq.com/other-native-entry?eid=alternate',
 'https://channels.weixin.qq.com.attacker.test/web/pages/feed?eid=external',
 'https://other.test/?next=channels.weixin.qq.com',
 'javascript:alert(1)']){
  const params={url:raw,extra:'kept'};
  assert.equal(bridge.invoke('openUrlWithExtraWebview',params,callback,'fourth'),'native-result');
  const call=calls.at(-1);assert.equal(call.self,bridge);assert.equal(call.args[2],callback);assert.equal(call.args[3],'fourth');assert.equal(call.args[1].extra,'kept');assert.equal(params.url,raw);
  const target=new URL(raw),actual=new URL(call.args[1].url);
  if(target.hostname==='channels.weixin.qq.com'){
   assert.deepEqual(actual.searchParams.getAll('skipLiteApp'),['1']);assert.equal(actual.searchParams.get('eid'),target.searchParams.get('eid'));assert.equal(actual.hash,target.hash);
   assert.ok(call.args[1].url.includes('eid='+target.searchParams.get('eid')) || call.args[1].url.includes('eid=a%2Bb'));
  }else assert.equal(call.args[1].url,raw);
 }
 const params={url:'https://channels.weixin.qq.com/web/pages/feed?eid=untouched'};
 bridge.invoke('otherAction',params);assert.equal(calls.at(-1).args[1],params);assert.equal(calls.length,8);
 bridge.invoke=function(...args){calls.push({self:this,args});return 'replaced-native';};
 listeners.WeixinJSBridgeReady();
 assert.equal(bridge.invoke('openUrlWithExtraWebview',params),'replaced-native');
 assert.equal(new URL(calls.at(-1).args[1].url).searchParams.get('skipLiteApp'),'1');
}`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("bridge failed: %v\n%s", err, out)
	}
}
