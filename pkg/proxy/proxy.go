package proxy

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

type ProxySettings struct {
	Device   string
	Hostname string
	Port     string
}

func (p ProxySettings) WithDefaults() ProxySettings {
	if p.Device == "" {
		p.Device, _ = ProxyTargetDescriptionInMacOS("")
	}
	if p.Hostname == "" {
		p.Hostname = "127.0.0.1"
	}
	if p.Port == "" {
		p.Port = "2025"
	}
	return p
}

type networkProxyInfo struct {
	Enabled       bool
	Server        string
	Port          string
	Authenticated bool
}

var serviceUUIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

const (
	globalIPv4Key = "State:/Network/Global/IPv4"
	globalIPv6Key = "State:/Network/Global/IPv6"
)

// EnableProxyInMacOS captures every setting before making changes and returns a restore function.
func EnableProxyInMacOS(args ProxySettings) (func() error, error) {
	return enableMacOSProxy(args.WithDefaults(), func(args ...string) (string, error) {
		output, err := exec.Command("/usr/sbin/networksetup", args...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("networksetup %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
		}
		return string(output), nil
	})
}

type networkSetup func(args ...string) (string, error)

func enableMacOSProxy(target ProxySettings, run networkSetup) (func() error, error) {
	device := target.Device
	proxyCommands := []string{"webproxy", "securewebproxy", "socksfirewallproxy"}
	old := make(map[string]networkProxyInfo, len(proxyCommands))
	for _, name := range proxyCommands {
		info, err := readNetworkProxy(run, name, device)
		if err != nil {
			return nil, err
		}
		if name != "socksfirewallproxy" && info.Authenticated {
			return nil, fmt.Errorf("网络服务 %s 的 %s 启用了代理认证，无法还原其凭据", device, name)
		}
		old[name] = info
	}
	bypass, err := readBypassDomains(run, device)
	if err != nil {
		return nil, err
	}

	var undo []func(bool) error
	restore := func(startupFailure bool) error {
		var err error
		for i := len(undo) - 1; i >= 0; i-- {
			err = errors.Join(err, undo[i](startupFailure))
		}
		return err
	}
	owned := make(map[string]bool, 2)
	for _, name := range proxyCommands[:2] {
		before := old[name]
		alreadyLocal := before.Enabled && strings.EqualFold(before.Server, target.Hostname) && before.Port == target.Port
		owned[name] = alreadyLocal
		if alreadyLocal {
			// An earlier instance may have exited without restoring this listener.
			before.Enabled = false
		}
		undo = append(undo, func(startupFailure bool) error {
			if !owned[name] {
				return nil
			}
			current, readErr := readNetworkProxy(run, name, device)
			if readErr != nil && !startupFailure {
				return readErr
			}
			if readErr == nil && (current == before || current.Authenticated ||
				!strings.EqualFold(current.Server, target.Hostname) || current.Port != target.Port ||
				(!startupFailure && !current.Enabled)) {
				return nil
			}
			// Disable first when restoring a disabled proxy, even if its saved address cannot be reset.
			if !before.Enabled {
				_, err := run("-set"+name+"state", device, "off")
				if err != nil || (strings.EqualFold(before.Server, target.Hostname) && before.Port == target.Port) {
					return errors.Join(readErr, err)
				}
			}
			_, setErr := run("-set"+name, device, before.Server, before.Port)
			if !before.Enabled {
				_, stateErr := run("-set"+name+"state", device, "off")
				return errors.Join(readErr, setErr, stateErr)
			}
			return errors.Join(readErr, setErr)
		})
	}
	for _, name := range proxyCommands[:2] {
		if owned[name] {
			continue
		}
		owned[name] = true
		if _, err := run("-set"+name, device, target.Hostname, target.Port); err != nil {
			return nil, errors.Join(err, restore(true))
		}
	}

	if socks := old["socksfirewallproxy"]; socks.Enabled {
		disabled := socks
		disabled.Enabled = false
		undo = append(undo, func(startupFailure bool) error {
			current, readErr := readNetworkProxy(run, "socksfirewallproxy", device)
			if (readErr != nil && !startupFailure) || (readErr == nil && current != disabled) {
				return readErr
			}
			_, err := run("-setsocksfirewallproxystate", device, "on")
			return errors.Join(readErr, err)
		})
		if _, err := run("-setsocksfirewallproxystate", device, "off"); err != nil {
			return nil, errors.Join(err, restore(true))
		}
	}

	installedBypass := slices.Clone(bypass)
	for _, loopback := range []string{"127.0.0.1", "localhost", "::1"} {
		if !slices.ContainsFunc(installedBypass, func(domain string) bool { return strings.EqualFold(domain, loopback) }) {
			installedBypass = append(installedBypass, loopback)
		}
	}
	if !slices.Equal(bypass, installedBypass) {
		undo = append(undo, func(startupFailure bool) error {
			current, readErr := readBypassDomains(run, device)
			if (readErr != nil && !startupFailure) || (readErr == nil && !slices.Equal(current, installedBypass)) {
				return readErr
			}
			return errors.Join(readErr, setBypassDomains(run, device, bypass))
		})
		if err := setBypassDomains(run, device, installedBypass); err != nil {
			return nil, errors.Join(err, restore(true))
		}
	}
	return func() error { return restore(false) }, nil
}

// ProxyTargetDescriptionInMacOS 返回将要写入系统代理的主网络服务名及降级告警。
func ProxyTargetDescriptionInMacOS(configured string) (string, string) {
	if strings.TrimSpace(configured) != "" {
		return strings.TrimSpace(configured), ""
	}
	name, err := primaryNetworkService()
	if err != nil {
		return "Wi-Fi", fmt.Sprintf("未能自动识别主网络服务 (%v)，已回退为 Wi-Fi；如使用 VPN 且按钮未生效，请检查 networksetup -listallnetworkservices", err)
	}
	return name, ""
}

func readNetworkProxy(run networkSetup, name, device string) (networkProxyInfo, error) {
	output, err := run("-get"+name, device)
	if err != nil {
		return networkProxyInfo{}, err
	}
	var info networkProxyInfo
	var foundEnabled, foundServer, foundPort bool
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		value := strings.TrimSpace(parts[1])
		switch key {
		case "enabled":
			info.Enabled = strings.EqualFold(value, "yes")
			foundEnabled = info.Enabled || strings.EqualFold(value, "no")
		case "server":
			info.Server = value
			foundServer = true
		case "port":
			info.Port = value
			foundPort = true
		case "authenticated proxy enabled":
			info.Authenticated = value == "1" || strings.EqualFold(value, "yes")
		}
	}
	if !foundEnabled || !foundServer || !foundPort || (info.Enabled && (info.Server == "" || info.Port == "")) {
		return networkProxyInfo{}, fmt.Errorf("无法读取网络服务 %s 的 %s 设置", device, name)
	}
	return info, nil
}

func readBypassDomains(run networkSetup, device string) ([]string, error) {
	output, err := run("-getproxybypassdomains", device)
	if err != nil {
		return nil, err
	}
	var domains []string
	for _, line := range strings.Split(output, "\n") {
		entry := strings.TrimSpace(line)
		if entry != "" && !strings.HasPrefix(entry, "There aren't any") {
			domains = append(domains, entry)
		}
	}
	return domains, nil
}

func setBypassDomains(run networkSetup, device string, domains []string) error {
	if len(domains) == 0 {
		domains = []string{"Empty"}
	}
	_, err := run(append([]string{"-setproxybypassdomains", device}, domains...)...)
	return err
}

func scutilField(key string, field string) (string, error) {
	cmd := exec.Command("scutil")
	cmd.Stdin = strings.NewReader("show " + key + "\n")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("执行 scutil show %s 失败: %w", key, err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		if strings.TrimSpace(parts[0]) == field {
			return strings.TrimSpace(parts[1]), nil
		}
	}
	return "", nil
}

// primaryNetworkService 通过 scutil 查询当前生效的主网络服务（兼容物理网卡和 VPN utun）。
func primaryNetworkService() (string, error) {
	for _, globalKey := range []string{globalIPv4Key, globalIPv6Key} {
		uuid, err := scutilField(globalKey, "PrimaryService")
		if err != nil {
			return "", err
		}
		if uuid == "" {
			continue
		}
		if !serviceUUIDRe.MatchString(uuid) {
			return "", fmt.Errorf("主网络服务标识格式异常: %q", uuid)
		}
		name, err := scutilField("Setup:/Network/Service/"+uuid, "UserDefinedName")
		if err != nil {
			return "", err
		}
		if name == "" {
			return "", fmt.Errorf("主网络服务 %s 没有名称", uuid)
		}
		return name, nil
	}
	return "", fmt.Errorf("未找到主网络服务，当前可能没有活动网络")
}
