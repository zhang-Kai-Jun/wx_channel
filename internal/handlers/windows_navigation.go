package handlers

import (
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"

	"wx_channel/internal/domainpolicy"

	"github.com/qtgolang/SunnyNet/SunnyNet"
)

// 平台来自服务运行环境；测试可覆盖此值，同时验证两端的实际处理链路。
func (h *ScriptHandler) targetOS() string {
	if h != nil && h.platform != "" {
		return h.platform
	}
	return runtime.GOOS
}

func (h *ScriptHandler) isJavaScriptResource(host, path string) bool {
	return domainpolicy.IsJavaScriptResourceForPlatform(host, path, h.targetOS())
}

// 仅修改跳转参数，保留签名、作品身份等参数的原始编码。
func windowsWebURL(raw string, base *url.URL) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Host == "" && u.Path == "") {
		return raw
	}
	target := u
	if base != nil {
		target = base.ResolveReference(u)
	}
	if (target.Scheme != "https" && target.Scheme != "http") ||
		!strings.EqualFold(target.Hostname(), "channels.weixin.qq.com") {
		return raw
	}
	parts := strings.Split(u.RawQuery, "&")
	kept := make([]string, 0, len(parts))
	count := 0
	for _, part := range parts {
		key, _, _ := strings.Cut(part, "=")
		decoded, _ := url.QueryUnescape(key)
		if decoded == "skipLiteApp" {
			count++
			continue
		}
		if part != "" {
			kept = append(kept, part)
		}
	}
	if count == 1 && u.Query().Get("skipLiteApp") == "1" {
		return raw
	}
	query := "skipLiteApp=1"
	if len(kept) > 0 {
		query += "&" + strings.Join(kept, "&")
	}
	// 不重新序列化 fragment：JS 模板中的 ${...} 必须保留可执行表达式。
	address, fragment, hasFragment := strings.Cut(raw, "#")
	address, _, _ = strings.Cut(address, "?")
	address += "?" + query
	if hasFragment {
		address += "#" + fragment
	}
	return address
}

func (h *ScriptHandler) rewriteWindowsRedirect(conn *SunnyNet.HttpConn) {
	if h.targetOS() != "windows" || conn.Response == nil || conn.Request == nil ||
		conn.Response.StatusCode < http.StatusMultipleChoices || conn.Response.StatusCode >= http.StatusBadRequest {
		return
	}
	raw := getResponseHeaderCaseInsensitive(conn.Response.Header, "Location")
	if updated := windowsWebURL(raw, conn.Request.URL); updated != raw {
		for key := range conn.Response.Header {
			if strings.EqualFold(key, "Location") {
				delete(conn.Response.Header, key)
			}
		}
		conn.Response.Header.Set("Location", updated)
	}
}

// 每个 URL 独立补参，避免同一 bundle 内已有带参链接时漏掉其他作品链接。
var windowsFeedURLPattern = regexp.MustCompile(`(?:https?:)?//channels\.weixin\.qq\.com/web/pages/feed\?[^"'` + "`" + `\s<>\\]*`)

func (h *ScriptHandler) rewriteWindowsFeedLinks(content string) string {
	if h.targetOS() != "windows" {
		return content
	}
	return windowsFeedURLPattern.ReplaceAllStringFunc(content, func(raw string) string {
		return windowsWebURL(raw, &url.URL{Scheme: "https"})
	})
}

var windowsHTMLScriptReference = regexp.MustCompile(`((?:src|href)=")([^"]+\.js)(")`)
var windowsJSFromReference = regexp.MustCompile(`from\s*"([^"]+)\.js"`)
var windowsJSDependencyReference = regexp.MustCompile(`"js/([^"]+)\.js"`)
var windowsJSLazyReference = regexp.MustCompile(`import\("([^"]+)\.js"\)`)
var windowsJSImportReference = regexp.MustCompile(`import\s*"([^"]+)\.js"`)

// 恢复 develop 的 Windows 版本刷新，避免浏览器复用未改写的原始模块。
// Mac 继续使用 versionWebAPIBundle，不改写它的模块依赖 URL。
func (h *ScriptHandler) rewriteWindowsHTMLReferences(content string) string {
	if h.targetOS() != "windows" || h.version == "" {
		return content
	}
	return windowsHTMLScriptReference.ReplaceAllString(content, `${1}${2}`+h.version+`${3}`)
}

func (h *ScriptHandler) rewriteWindowsJSReferences(content string) string {
	if h.targetOS() != "windows" || h.version == "" {
		return content
	}
	content = windowsJSFromReference.ReplaceAllString(content, `from "$1.js`+h.version+`"`)
	content = windowsJSDependencyReference.ReplaceAllString(content, `"js/$1.js`+h.version+`"`)
	content = windowsJSLazyReference.ReplaceAllString(content, `import("$1.js`+h.version+`")`)
	return windowsJSImportReference.ReplaceAllString(content, `import "$1.js`+h.version+`"`)
}

// Windows 保持 Web 导航；macOS 不安装此 Hook，保留其原生 Web / LiteApp 选择。
func (h *ScriptHandler) windowsNavigationScript() string {
	if h.targetOS() != "windows" {
		return ""
	}
	return `<script>
(function () {
  window.__wx_windows_web_navigation__ = true;
  function protectURL(raw) {
    try {
      var target = new URL(raw, window.location && window.location.href);
      if ((target.protocol !== 'https:' && target.protocol !== 'http:') ||
          target.hostname.toLowerCase() !== 'channels.weixin.qq.com') return raw;
      if (target.searchParams.getAll('skipLiteApp').length === 1 && target.searchParams.get('skipLiteApp') === '1') return raw;
      var kept = target.search.slice(1).split('&').filter(function (part) {
        return part && decodeURIComponent(part.split('=')[0].replace(/\+/g, ' ')) !== 'skipLiteApp';
      });
      target.search = 'skipLiteApp=1' + (kept.length ? '&' + kept.join('&') : '');
      return target.href;
    } catch (e) { return raw; }
  }
  function hookBridge(bridge) {
    if (!bridge || typeof bridge.invoke !== 'function' || bridge.__worker3_windows_web_hook__ === bridge.invoke) return;
    var original = bridge.invoke;
    bridge.invoke = function (action, params) {
      var args = Array.prototype.slice.call(arguments);
      if (action === 'openUrlWithExtraWebview' && params && typeof params.url === 'string') {
        var updated = protectURL(params.url);
        if (updated !== params.url) args[1] = Object.assign({}, params, {url: updated});
      }
      return original.apply(this, args);
    };
    bridge.__worker3_windows_web_hook__ = bridge.invoke;
  }
  if (window.WeixinJSBridge) {
    hookBridge(window.WeixinJSBridge);
  } else {
    var bridge;
    try {
      Object.defineProperty(window, 'WeixinJSBridge', {
        configurable: true, enumerable: true,
        get: function () { return bridge; },
        set: function (value) { bridge = value; hookBridge(value); }
      });
    } catch (e) {}
  }
  document.addEventListener('WeixinJSBridgeReady', function () { hookBridge(window.WeixinJSBridge); });
})();
</script>`
}

func (h *APIHandler) targetOS() string {
	if h.platform != "" {
		return h.platform
	}
	return runtime.GOOS
}
