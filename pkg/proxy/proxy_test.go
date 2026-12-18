package proxy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type testNetworkSetup struct {
	proxies       map[string]networkProxyInfo
	bypass        []string
	autoURL       string
	autoEnabled   bool
	autoDiscovery bool
	fail          func([]string) error
}

func newTestNetworkSetup() *testNetworkSetup {
	return &testNetworkSetup{proxies: map[string]networkProxyInfo{
		"webproxy":           {Enabled: true, Server: "original", Port: "8080"},
		"securewebproxy":     {Server: "saved", Port: "4443"},
		"socksfirewallproxy": {Enabled: true, Server: "socks", Port: "1080", Authenticated: true},
	}}
}

func (n *testNetworkSetup) run(args ...string) (string, error) {
	if n.fail != nil {
		if err := n.fail(args); err != nil {
			return "", err
		}
	}
	switch args[0] {
	case "-getproxyautodiscovery":
		state := "Off"
		if n.autoDiscovery {
			state = "On"
		}
		return "Auto Proxy Discovery: " + state + "\n", nil
	case "-getautoproxyurl":
		state := "No"
		if n.autoEnabled {
			state = "Yes"
		}
		return fmt.Sprintf("URL: %s\nEnabled: %s\n", n.autoURL, state), nil
	case "-setautoproxyurl":
		n.autoURL = args[2]
		return "", nil
	case "-setautoproxystate":
		n.autoEnabled = args[2] == "on"
		return "", nil
	case "-getproxybypassdomains":
		return strings.Join(n.bypass, "\n"), nil
	case "-setproxybypassdomains":
		if slices.Equal(args[2:], []string{"Empty"}) {
			n.bypass = nil
		} else {
			n.bypass = slices.Clone(args[2:])
		}
		return "", nil
	}
	if name, get := strings.CutPrefix(args[0], "-get"); get {
		current := n.proxies[name]
		enabled := "No"
		if current.Enabled {
			enabled = "Yes"
		}
		authenticated := 0
		if current.Authenticated {
			authenticated = 1
		}
		return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %s\nAuthenticated Proxy Enabled: %d",
			enabled, current.Server, current.Port, authenticated), nil
	}
	name := strings.TrimPrefix(args[0], "-set")
	if name, state := strings.CutSuffix(name, "state"); state {
		current := n.proxies[name]
		current.Enabled = args[2] == "on"
		n.proxies[name] = current
	} else {
		n.proxies[name] = networkProxyInfo{Enabled: true, Server: args[2], Port: args[3]}
	}
	return "", nil
}

var testProxyTarget = ProxySettings{Device: "Wi-Fi", Hostname: "127.0.0.1", Port: "2025"}

func TestMacOSProxyRollsBackPartialStartup(t *testing.T) {
	for _, command := range []string{"-setsecurewebproxy", "-setsocksfirewallproxystate", "-setproxybypassdomains"} {
		t.Run(command, func(t *testing.T) {
			system := newTestNetworkSetup()
			failure := errors.New("failed after writing a setting")
			run := func(args ...string) (string, error) {
				output, err := system.run(args...)
				if args[0] == command && err == nil && failure != nil {
					result := failure
					failure = nil
					return "", result
				}
				return output, err
			}
			restore, err := enableMacOSProxy(testProxyTarget, run)
			require.ErrorContains(t, err, "failed after writing")
			require.Nil(t, restore)
			require.Equal(t, newTestNetworkSetup().proxies, system.proxies)
			require.Empty(t, system.bypass)
		})
	}
}

func TestMacOSProxyRequiresCompleteSnapshotBeforeWriting(t *testing.T) {
	system := newTestNetworkSetup()
	var writes int
	system.fail = func(args []string) error {
		if strings.HasPrefix(args[0], "-set") {
			writes++
		}
		if args[0] == "-getproxybypassdomains" {
			return errors.New("snapshot unavailable")
		}
		return nil
	}
	_, err := enableMacOSProxy(testProxyTarget, system.run)
	require.ErrorContains(t, err, "snapshot unavailable")
	require.Zero(t, writes)
}

func TestMacOSProxyClearsStaleLocalListener(t *testing.T) {
	for _, failStartup := range []bool{false, true} {
		system := newTestNetworkSetup()
		local := networkProxyInfo{Enabled: true, Server: testProxyTarget.Hostname, Port: testProxyTarget.Port}
		system.proxies["securewebproxy"] = local
		system.fail = func(args []string) error {
			if failStartup && args[0] == "-setwebproxy" {
				return errors.New("web proxy unavailable")
			}
			if args[0] == "-setsecurewebproxy" {
				t.Fatal("already configured listener was written again")
			}
			return nil
		}
		restore, err := enableMacOSProxy(testProxyTarget, system.run)
		if failStartup {
			require.ErrorContains(t, err, "web proxy unavailable")
			require.Nil(t, restore)
		} else {
			require.NoError(t, err)
			require.NoError(t, restore())
		}
		local.Enabled = false
		require.Equal(t, local, system.proxies["securewebproxy"])
		require.Equal(t, newTestNetworkSetup().proxies["webproxy"], system.proxies["webproxy"])
	}
}

func TestMacOSProxyRestorePreservesExternalChangesAndReportsFailures(t *testing.T) {
	system := newTestNetworkSetup()
	restore, err := enableMacOSProxy(testProxyTarget, system.run)
	require.NoError(t, err)
	expectedWeb := networkProxyInfo{Enabled: true, Server: "new-manual-proxy", Port: "9090"}
	system.proxies["webproxy"] = expectedWeb
	system.fail = func(args []string) error {
		if args[0] == "-setsocksfirewallproxystate" {
			return errors.New("SOCKS restore failed")
		}
		return nil
	}
	require.ErrorContains(t, restore(), "SOCKS restore failed")
	require.Empty(t, system.bypass)
	require.Equal(t, expectedWeb, system.proxies["webproxy"])
	require.Equal(t, newTestNetworkSetup().proxies["securewebproxy"], system.proxies["securewebproxy"])
}
