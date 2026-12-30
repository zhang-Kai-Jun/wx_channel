package domainpolicy

import (
	"net"
	"net/http"
	"regexp"
	"runtime"
	"strings"
)

var liteAppSDKPattern = regexp.MustCompile(`^/t/wx_fed/cdn_libs/res/libpag/[^/]+/libpag(?:\.min)?\.js$`)

const LiteAppAssetPrefix = "/__assets/wxchannels/liteapp/"
const LiteAppOrigin = "https://liteapp.weixin.qq.com"

// NormalizeHost 统一处理域名、带端口的地址及 IPv6 字面量。
func NormalizeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if value, _, err := net.SplitHostPort(host); err == nil {
		host = value
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func RequestHost(req *http.Request) string {
	if req == nil {
		return ""
	}
	if req.URL != nil && req.URL.Host != "" {
		return NormalizeHost(req.URL.Host)
	}
	return NormalizeHost(req.Host)
}

func IsLocalHost(host string) bool {
	switch NormalizeHost(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func IsChannelPageHost(host string) bool {
	switch NormalizeHost(host) {
	case "channels.weixin.qq.com", "weixin.qq.com":
		return true
	}
	return false
}

func IsTargetHost(host string) bool {
	return IsChannelPageHost(host) || NormalizeHost(host) == "res.wx.qq.com"
}

// IsWeChatSearchAPIPath 判断是否为搜一搜采集脚本回传 DOM 的私有 API 路径。
func IsWeChatSearchAPIPath(path string) bool {
	return path == "/__wx_channels_api/save_page_dom"
}

func AllowsChannelAPI(host string) bool {
	return AllowsChannelAPIForPlatform(host, runtime.GOOS)
}

func AllowsChannelAPIForPlatform(host, platform string) bool {
	normalized := NormalizeHost(host)
	return IsLocalHost(normalized) || IsChannelPageHost(normalized) || (platform == "darwin" && normalized == "res.wx.qq.com")
}

func IsLiteAppSDKResource(host, path string) bool {
	return NormalizeHost(host) == "res.wx.qq.com" && liteAppSDKPattern.MatchString(path)
}

func IsLiteAppAssetPath(host, path string) bool {
	return NormalizeHost(host) == "res.wx.qq.com" && strings.HasPrefix(path, LiteAppAssetPrefix)
}

func IsChannelPage(host, path string) bool {
	if !IsChannelPageHost(host) {
		return false
	}
	path = strings.TrimSuffix(path, "/")
	return path == "" || path == "/web/pages" || strings.HasPrefix(path, "/web/pages/") ||
		path == "/finder-preview" || strings.HasPrefix(path, "/finder-preview/") ||
		path == "/sph" || strings.HasPrefix(path, "/sph/")
}

func IsJavaScriptResource(host, path string) bool {
	return IsJavaScriptResourceForPlatform(host, path, runtime.GOOS)
}

// IsJavaScriptResourceForPlatform 保留 Windows finder Web 资源保护，其他平台沿用现有范围。
func IsJavaScriptResourceForPlatform(host, path, platform string) bool {
	if !strings.HasSuffix(strings.ToLower(path), ".js") {
		return false
	}
	if platform == "windows" && NormalizeHost(host) == "res.wx.qq.com" && strings.HasPrefix(path, "/t/wx_fed/finder/") {
		return true
	}
	return IsChannelPageHost(host) ||
		(NormalizeHost(host) == "res.wx.qq.com" && strings.Contains(path, "/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register")) ||
		(platform == "darwin" && IsLiteAppSDKResource(host, path))
}

func MayRewrite(host, path string) bool {
	return IsChannelPage(host, path) || IsJavaScriptResource(host, path)
}
