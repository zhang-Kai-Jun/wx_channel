//go:build darwin

package proxy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type autoProxyInfo struct {
	enabled bool
	url     string
}

func networksetup(args ...string) (string, error) {
	out, err := exec.Command("/usr/sbin/networksetup", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("networksetup %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func readAutoProxy(run networkSetup, device string) (autoProxyInfo, error) {
	text, err := run("-getautoproxyurl", device)
	if err != nil {
		return autoProxyInfo{}, err
	}
	enabled, url := fieldValue(text, "Enabled"), fieldValue(text, "URL")
	if enabled != "Yes" && enabled != "No" {
		return autoProxyInfo{}, fmt.Errorf("无法读取自动代理状态")
	}
	if enabled == "Yes" && url == "" {
		return autoProxyInfo{}, fmt.Errorf("自动代理已启用但缺少地址")
	}
	return autoProxyInfo{enabled == "Yes", url}, nil
}

func readAutoDiscovery(run networkSetup, device string) (bool, error) {
	text, err := run("-getproxyautodiscovery", device)
	if err != nil {
		return false, err
	}
	switch fieldValue(text, "Auto Proxy Discovery") {
	case "On":
		return true, nil
	case "Off":
		return false, nil
	default:
		return false, fmt.Errorf("无法读取自动代理发现状态")
	}
}

func fieldValue(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func pacProxy(info networkProxyInfo) string {
	if !info.Enabled || info.Server == "" || info.Port == "" {
		return "DIRECT"
	}
	return "PROXY " + net.JoinHostPort(info.Server, info.Port)
}

func pacScript(target ProxySettings, old map[string]networkProxyInfo) string {
	web, secure := pacProxy(old["webproxy"]), pacProxy(old["securewebproxy"])
	socks := "DIRECT"
	if p := old["socksfirewallproxy"]; p.Enabled && p.Server != "" && p.Port != "" {
		socks = "SOCKS5 " + net.JoinHostPort(p.Server, p.Port)
	}
	if web == "DIRECT" {
		web = socks
	}
	if secure == "DIRECT" {
		secure = socks
	}
	return fmt.Sprintf(`function FindProxyForURL(url, host) {
  host = host.toLowerCase().replace(/\.$/, "");
  if (host === "channels.weixin.qq.com" || host === "weixin.qq.com" || host === "res.wx.qq.com") return "PROXY %s:%s";
  if (host === "localhost" || host === "127.0.0.1" || host === "::1") return "DIRECT";
  if (url.substring(0, 6).toLowerCase() === "https:") return %q;
  if (url.substring(0, 5).toLowerCase() === "http:") return %q;
  return %q;
}`, target.Hostname, target.Port, secure, web, socks)
}

func readOriginalPAC(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil {
		return "", err
	}
	var body []byte
	switch u.Scheme {
	case "http", "https":
		client := &http.Client{Timeout: 10 * time.Second}
		response, err := client.Get(address)
		if err != nil {
			return "", fmt.Errorf("读取原自动代理脚本失败: %w", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return "", fmt.Errorf("原自动代理脚本返回 HTTP %d", response.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
		if err != nil {
			return "", err
		}
	case "file":
		body, err = os.ReadFile(u.Path)
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("不支持原自动代理地址协议 %q", u.Scheme)
	}
	if len(body) == 0 || len(body) > 1024*1024 || !strings.Contains(string(body), "FindProxyForURL") {
		return "", fmt.Errorf("原自动代理脚本无效或超过 1 MB")
	}
	return string(body), nil
}

func combinedPAC(target ProxySettings, old map[string]networkProxyInfo, original string) string {
	if original == "" {
		return pacScript(target, old)
	}
	return original + fmt.Sprintf(`
var worker3OriginalFindProxyForURL = FindProxyForURL;
FindProxyForURL = function(url, host) {
  host = host.toLowerCase().replace(/\.$/, "");
  if (host === "channels.weixin.qq.com" || host === "weixin.qq.com" || host === "res.wx.qq.com") return "PROXY %s:%s";
  return worker3OriginalFindProxyForURL(url, host);
};`, target.Hostname, target.Port)
}

// EnableSelectiveProxyInMacOS 仅把视频号域名送入本地代理，并保留原有静态代理。
func EnableSelectiveProxyInMacOS(target ProxySettings) (func() error, error) {
	target = target.WithDefaults()
	run := func(args ...string) (string, error) {
		return networksetup(args...)
	}
	return enableSelectiveProxy(target, run)
}

func enableSelectiveProxy(target ProxySettings, run networkSetup) (func() error, error) {
	device := target.Device
	discovery, err := readAutoDiscovery(run, device)
	if err != nil {
		return nil, err
	}
	if discovery {
		return nil, fmt.Errorf("当前网络启用了自动代理发现，无法安全叠加视频号代理")
	}
	old := make(map[string]networkProxyInfo, 3)
	for _, name := range []string{"webproxy", "securewebproxy", "socksfirewallproxy"} {
		p, err := readNetworkProxy(run, name, device)
		if err != nil {
			return nil, err
		}
		if p.Enabled && p.Authenticated {
			return nil, fmt.Errorf("原代理需要认证，无法安全切换")
		}
		if p.Enabled && p.Server == target.Hostname && p.Port == target.Port {
			p.Enabled = false
		}
		old[name] = p
	}
	auto, err := readAutoProxy(run, device)
	if err != nil {
		return nil, err
	}
	if auto.enabled {
		if strings.HasPrefix(auto.url, "http://127.0.0.1:") && strings.HasSuffix(auto.url, "/worker3-video.pac") {
			return nil, fmt.Errorf("检测到上次残留的视频号自动代理，请先恢复网络设置后重试")
		}
	}
	originalPAC := ""
	if auto.enabled {
		originalPAC, err = readOriginalPAC(auto.url)
		if err != nil {
			return nil, err
		}
	}
	bypass, err := readBypassDomains(run, device)
	if err != nil {
		return nil, err
	}
	installedBypass := slices.Clone(bypass)
	for _, local := range []string{"127.0.0.1", "localhost", "::1"} {
		if !slices.ContainsFunc(installedBypass, func(entry string) bool { return strings.EqualFold(entry, local) }) {
			installedBypass = append(installedBypass, local)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/worker3-video.pac" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(combinedPAC(target, old, originalPAC)))
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	url := "http://" + listener.Addr().String() + "/worker3-video.pac"
	rollback := func() error {
		var result error
		currentBypass, bypassErr := readBypassDomains(run, device)
		result = errors.Join(result, bypassErr)
		if bypassErr == nil && !slices.Equal(installedBypass, bypass) && slices.Equal(currentBypass, installedBypass) {
			result = errors.Join(result, setBypassDomains(run, device, bypass))
		}
		currentAuto, e := readAutoProxy(run, device)
		result = errors.Join(result, e)
		ownedAuto := e == nil && currentAuto.url == url
		if ownedAuto {
			if auto.url != "" {
				_, e := run("-setautoproxyurl", device, auto.url)
				result = errors.Join(result, e)
			}
			state := "off"
			if auto.enabled {
				state = "on"
			}
			_, e := run("-setautoproxystate", device, state)
			result = errors.Join(result, e)
		}
		for _, name := range []string{"webproxy", "securewebproxy", "socksfirewallproxy"} {
			p := old[name]
			current, readErr := readNetworkProxy(run, name, device)
			result = errors.Join(result, readErr)
			if readErr != nil || !ownedAuto || current.Enabled || current.Server != p.Server || current.Port != p.Port {
				continue
			}
			if p.Enabled {
				_, e := run("-set"+name, device, p.Server, p.Port)
				result = errors.Join(result, e)
			} else {
				_, e := run("-set"+name+"state", device, "off")
				result = errors.Join(result, e)
			}
		}
		return result
	}
	if _, err = run("-setautoproxyurl", device, url); err == nil {
		_, err = run("-setautoproxystate", device, "on")
	}
	if err == nil {
		if !slices.Equal(installedBypass, bypass) {
			err = setBypassDomains(run, device, installedBypass)
		}
	}
	if err == nil {
		for _, name := range []string{"webproxy", "securewebproxy", "socksfirewallproxy"} {
			if _, err = run("-set"+name+"state", device, "off"); err != nil {
				break
			}
		}
	}
	if err != nil {
		_ = rollback()
		_ = listener.Close()
		return nil, err
	}
	return func() error { defer listener.Close(); return rollback() }, nil
}
