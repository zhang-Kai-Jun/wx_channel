package domainpolicy

import (
	"net/http"
	"net/url"
	"testing"
)

func TestHostPolicy(t *testing.T) {
	for _, scenario := range []struct {
		raw, normalized string
		local, target   bool
	}{
		{"LOCALHOST.:2025", "localhost", true, false},
		{"[::1]:2025", "::1", true, false},
		{"::1", "::1", true, false},
		{"127.0.0.1:2025", "127.0.0.1", true, false},
		{"CHANNELS.WEIXIN.QQ.COM.:443", "channels.weixin.qq.com", false, true},
		{"res.wx.qq.com", "res.wx.qq.com", false, true},
		{"evil-weixin.qq.com", "evil-weixin.qq.com", false, false},
		{"channels.weixin.qq.com.attacker.test", "channels.weixin.qq.com.attacker.test", false, false},
		{"localhost.attacker.test", "localhost.attacker.test", false, false},
		{"finder.video.qq.com", "finder.video.qq.com", false, false},
	} {
		if NormalizeHost(scenario.raw) != scenario.normalized || IsLocalHost(scenario.raw) != scenario.local || IsTargetHost(scenario.raw) != scenario.target {
			t.Errorf("unexpected policy: %+v", scenario)
		}
	}
}

func TestRequestHostUsesProxyDestination(t *testing.T) {
	if got := RequestHost(&http.Request{URL: &url.URL{Host: "www.tapd.cn"}, Host: "localhost:2025"}); got != "www.tapd.cn" {
		t.Fatal(got)
	}
	if got := RequestHost(&http.Request{URL: &url.URL{Path: "/api/health"}, Host: "[::1]:2025"}); got != "::1" {
		t.Fatal(got)
	}
}

func TestSharedCDNIsLimitedToFinderScripts(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, scenario := range []struct {
			host, path string
			want       bool
		}{
			{"res.wx.qq.com", "/t/wx_fed/finder/web/finder-preview/res/assets/feed.js", platform == "windows"},
			{"res.wx.qq.com", "/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.test.js", true},
			{"res.wx.qq.com", "/t/wx_fed/cdn_libs/res/libpag/4.3/libpag.min.js", platform == "darwin"},
			{"res.wx.qq.com", "/other/app.js", false},
			{"res.wx.qq.com", "/t/wx_fed/finder-attacker/app.js", false},
			{"res.wx.qq.com.attacker.test", "/t/wx_fed/finder/app.js", false},
			{"res.wx.qq.com", "/t/wx_fed/finder/movie.mp4", false},
		} {
			if got := IsJavaScriptResourceForPlatform(scenario.host, scenario.path, platform); got != scenario.want {
				t.Errorf("%s: resource %s%s allowed=%v want=%v", platform, scenario.host, scenario.path, got, scenario.want)
			}
		}
	}
	// LiteApp bootstrap 使用 res.wx.qq.com 上的私有 API，沿用兼容分支的既有允许范围。
	if IsChannelPage("channels.weixin.qq.com", "/web/pages-attacker") || !AllowsChannelAPIForPlatform("res.wx.qq.com", "darwin") || AllowsChannelAPIForPlatform("res.wx.qq.com", "windows") {
		t.Fatal("resource boundary is incorrect")
	}
}

func TestWeChatSearchAPIPath(t *testing.T) {
	if !IsWeChatSearchAPIPath("/__wx_channels_api/save_page_dom") || IsWeChatSearchAPIPath("/__wx_channels_api/health") {
		t.Fatal("IsWeChatSearchAPIPath boundary is incorrect")
	}
}
