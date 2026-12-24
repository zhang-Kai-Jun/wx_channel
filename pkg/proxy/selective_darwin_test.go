//go:build darwin

package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSelectiveProxyPreservesOriginalSettings(t *testing.T) {
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Authenticated = false
	system.proxies["socksfirewallproxy"] = socks
	system.autoURL = "http://old.example/proxy.pac"
	original := newTestNetworkSetup()
	original.proxies["socksfirewallproxy"] = socks
	original.autoURL = system.autoURL
	restore, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.NoError(t, err)
	require.True(t, system.autoEnabled)
	for _, p := range system.proxies {
		require.False(t, p.Enabled)
	}
	resp, err := http.Get(system.autoURL)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	for _, host := range []string{"channels.weixin.qq.com", "weixin.qq.com", "res.wx.qq.com"} {
		require.Contains(t, string(body), `host === "`+host+`"`)
	}
	require.NotContains(t, string(body), "*.qq.com")
	require.Contains(t, string(body), `return "PROXY 127.0.0.1:2025"`)
	require.Contains(t, string(body), `"PROXY original:8080"`)
	require.NoError(t, restore())
	require.False(t, system.autoEnabled)
	require.Equal(t, original.autoURL, system.autoURL)
	require.Equal(t, original.proxies, system.proxies)
}

func TestSelectiveProxyRefusesExistingPACWithoutChangingNetwork(t *testing.T) {
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Authenticated = false
	system.proxies["socksfirewallproxy"] = socks
	system.autoURL = "http://127.0.0.1:1/company.pac"
	system.autoEnabled = true
	_, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.ErrorContains(t, err, "读取原自动代理脚本失败")
	require.True(t, system.autoEnabled)
	require.True(t, strings.Contains(system.autoURL, "company.pac"))
}

func TestSelectiveProxyPreservesEnterprisePAC(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`function FindProxyForURL(url, host) { return "PROXY company.example:8080"; }`))
	}))
	defer upstream.Close()
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Authenticated = false
	system.proxies["socksfirewallproxy"] = socks
	system.autoURL = upstream.URL + "/proxy.pac"
	system.autoEnabled = true
	restore, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.NoError(t, err)
	resp, err := http.Get(system.autoURL)
	require.NoError(t, err)
	defer resp.Body.Close()
	combined, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if _, err := exec.LookPath("node"); err == nil {
		for _, tc := range []struct{ host, want string }{{"www.baidu.com", "PROXY company.example:8080"}, {"channels.weixin.qq.com", "PROXY 127.0.0.1:2025"}} {
			script := string(combined) + "\nprocess.stdout.write(FindProxyForURL('https://" + tc.host + "/', '" + tc.host + "'));"
			out, err := exec.Command("node", "-e", script).CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.Equal(t, tc.want, string(out))
		}
	}
	require.NoError(t, restore())
	require.Equal(t, upstream.URL+"/proxy.pac", system.autoURL)
	require.True(t, system.autoEnabled)
}

func TestSelectiveProxyRefusesStaleVideoPAC(t *testing.T) {
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Authenticated = false
	system.proxies["socksfirewallproxy"] = socks
	system.autoURL = "http://127.0.0.1:33331/worker3-video.pac"
	system.autoEnabled = true
	_, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.ErrorContains(t, err, "上次残留")
	require.True(t, system.autoEnabled)
	require.Equal(t, "http://127.0.0.1:33331/worker3-video.pac", system.autoURL)
}

func TestSelectiveProxyLeavesWPADUnchanged(t *testing.T) {
	system := newTestNetworkSetup()
	system.autoDiscovery = true
	_, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.ErrorContains(t, err, "自动代理发现")
	require.True(t, system.autoDiscovery)
	require.Equal(t, newTestNetworkSetup().proxies, system.proxies)
}

func TestSelectiveProxyAllowsDisabledAuthenticatedSetting(t *testing.T) {
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Enabled = false
	system.proxies["socksfirewallproxy"] = socks
	restore, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.NoError(t, err)
	require.NoError(t, restore())
}

func TestSelectiveProxyRestoresAfterPartialSetupFailure(t *testing.T) {
	system := newTestNetworkSetup()
	socks := system.proxies["socksfirewallproxy"]
	socks.Authenticated = false
	system.proxies["socksfirewallproxy"] = socks
	original := newTestNetworkSetup()
	original.proxies["socksfirewallproxy"] = socks
	failed := false
	system.fail = func(args []string) error {
		if args[0] == "-setsecurewebproxystate" && !failed {
			failed = true
			return errors.New("networksetup failed")
		}
		return nil
	}
	restore, err := enableSelectiveProxy(testProxyTarget, system.run)
	require.Nil(t, restore)
	require.ErrorContains(t, err, "networksetup failed")
	require.False(t, system.autoEnabled)
	require.Equal(t, original.proxies, system.proxies)
}

func TestSelectivePACRoutesOnlyVideoHosts(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("需要 Node 验证 PAC JavaScript")
	}
	old := map[string]networkProxyInfo{
		"webproxy":       {Enabled: true, Server: "existing-proxy", Port: "8080"},
		"securewebproxy": {Enabled: true, Server: "existing-proxy", Port: "8080"},
	}
	for _, tc := range []struct{ host, expected string }{
		{"channels.weixin.qq.com", "PROXY 127.0.0.1:2025"},
		{"weixin.qq.com", "PROXY 127.0.0.1:2025"},
		{"res.wx.qq.com", "PROXY 127.0.0.1:2025"},
		{"www.baidu.com", "PROXY existing-proxy:8080"},
		{"channels.weixin.qq.com.attacker.test", "PROXY existing-proxy:8080"},
		{"localhost", "DIRECT"},
	} {
		script := pacScript(testProxyTarget, old) + "\nprocess.stdout.write(FindProxyForURL('https://" + tc.host + "/', '" + tc.host + "'));"
		out, err := exec.Command("node", "-e", script).CombinedOutput()
		require.NoError(t, err, "%s", out)
		require.Equal(t, tc.expected, string(out), tc.host)
	}
	direct := pacScript(testProxyTarget, map[string]networkProxyInfo{}) + "\nprocess.stdout.write(FindProxyForURL('https://www.baidu.com/', 'www.baidu.com'));"
	out, err := exec.Command("node", "-e", direct).CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Equal(t, "DIRECT", string(out))
}

func macTestSettings() *testNetworkSetup {
	n := newTestNetworkSetup()
	p := n.proxies["socksfirewallproxy"]
	p.Authenticated = false
	n.proxies["socksfirewallproxy"] = p
	return n
}

func TestRestoreStaticBeforeRemovingPAC(t *testing.T) {
	n := macTestSettings()
	restore, err := enableSelectiveProxy(testProxyTarget, n.run)
	require.NoError(t, err)
	n.fail = func(args []string) error {
		if args[0] == "-setautoproxystate" && args[2] == "off" {
			require.True(t, n.proxies["webproxy"].Enabled)
			require.True(t, n.proxies["socksfirewallproxy"].Enabled)
		}
		return nil
	}
	require.NoError(t, restore())
}

func TestRestoreVerifiesWritesAndRetries(t *testing.T) {
	for _, bad := range []string{"-setwebproxystate", "-setautoproxystate", "-setproxybypassdomains"} {
		t.Run(bad, func(t *testing.T) {
			n := macTestSettings()
			armed := false
			run := func(args ...string) (string, error) {
				if armed && args[0] == bad {
					return "", nil
				}
				return n.run(args...)
			}
			restore, err := enableSelectiveProxy(testProxyTarget, run)
			require.NoError(t, err)
			armed = true
			require.Error(t, restore())
			armed = false
			require.NoError(t, restore())
			require.False(t, n.autoEnabled)
			require.Equal(t, macTestSettings().proxies, n.proxies)
			require.Empty(t, n.bypass)
		})
	}
}

func TestRestorePreservesUserChanges(t *testing.T) {
	n := macTestSettings()
	restore, err := enableSelectiveProxy(testProxyTarget, n.run)
	require.NoError(t, err)
	other := networkProxyInfo{Enabled: true, Server: "new.example", Port: "8765"}
	n.proxies["webproxy"] = other
	n.bypass = []string{"new.example"}
	require.NoError(t, restore())
	require.Equal(t, other, n.proxies["webproxy"])
	require.Equal(t, []string{"new.example"}, n.bypass)
	require.True(t, n.proxies["socksfirewallproxy"].Enabled)
}

func TestRestoreResumesAfterPACURLWrite(t *testing.T) {
	n := macTestSettings()
	n.autoURL = "http://saved.example/disabled.pac"
	original := n.autoURL
	restore, err := enableSelectiveProxy(testProxyTarget, n.run)
	require.NoError(t, err)
	failed := false
	n.fail = func(a []string) error {
		if a[0] == "-setautoproxystate" && !failed {
			failed = true
			return errors.New("interrupted")
		}
		return nil
	}
	require.NoError(t, restore())
	require.True(t, failed)
	require.Equal(t, original, n.autoURL)
	require.False(t, n.autoEnabled)
}

func TestGuardIdentityBeforeChangingProxy(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.Chdir(dir))
	defer os.Chdir(wd)
	n := macTestSettings()
	n.autoURL = "http://saved.example/disabled.pac"
	t.Setenv("WORKER3_VIDEO_PROXY_DEVICE", "another device")
	_, err = enableSelectiveProxy(testProxyTarget, n.run)
	require.Error(t, err)
	require.False(t, n.autoEnabled)
	t.Setenv("WORKER3_VIDEO_PROXY_DEVICE", testProxyTarget.Device)
	restore, err := enableSelectiveProxy(testProxyTarget, n.run)
	require.NoError(t, err)
	installed := n.autoURL
	record, err := os.ReadFile(".worker3-video-proxy-pac")
	require.NoError(t, err)
	require.Equal(t, installed, string(record))
	require.NoError(t, restore())
	record, err = os.ReadFile(".worker3-video-proxy-pac")
	require.NoError(t, err)
	require.Equal(t, installed+"\nrestoring", string(record))
}
