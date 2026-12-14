package proxy

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

type ProxySettings struct {
	Device   string
	Hostname string
	Port     string
}

func (p ProxySettings) WithDefaults() ProxySettings {
	if p.Device == "" {
		p.Device = "Wi-Fi" // 默认回退使用 Wi-Fi
		device, err := getNetworkInterfaces()
		if err == nil && device != nil && device.Port != "" {
			p.Device = device.Port
		}
	}
	if p.Hostname == "" {
		p.Hostname = "127.0.0.1"
	}
	if p.Port == "" {
		p.Port = "2025"
	}
	return p
}

type HardwarePort struct {
	Device    string
	Port      string
	Interface string
}

type networkProxyInfo struct {
	Enabled bool
	Server  string
	Port    string
}

// MacOSProxySnapshot 记录开启本地代理前的系统 HTTP/HTTPS/SOCKS 代理状态，退出时用于无损还原。
type MacOSProxySnapshot struct {
	Device string
	Web    networkProxyInfo
	Secure networkProxyInfo
	Socks  networkProxyInfo
}

// CaptureProxySnapshotInMacOS 捕获指定网络服务当前的 HTTP/HTTPS/SOCKS 代理配置。
func CaptureProxySnapshotInMacOS(device string) (*MacOSProxySnapshot, error) {
	settings := (ProxySettings{Device: device}).WithDefaults()
	webInfo, err := readNetworkProxy(settings.Device, false)
	if err != nil {
		return nil, err
	}
	secureInfo, err := readNetworkProxy(settings.Device, true)
	if err != nil {
		return nil, err
	}
	socksInfo, _ := readNetworkProxyByCmd(settings.Device, "-getsocksfirewallproxy")
	snap := &MacOSProxySnapshot{
		Device: settings.Device,
		Web:    *webInfo,
		Secure: *secureInfo,
	}
	if socksInfo != nil {
		snap.Socks = *socksInfo
	}
	return snap, nil
}

// RestoreProxySnapshotInMacOS 仅当当前系统代理仍指向 expected 时，无损还原为启动前的代理状态。
func RestoreProxySnapshotInMacOS(snap *MacOSProxySnapshot, expected ProxySettings) error {
	expected = expected.WithDefaults()
	if snap == nil {
		_, err := DisableProxyIfMatchesInMacOS(expected)
		return err
	}
	device := snap.Device
	if device == "" {
		device = expected.Device
	}
	curWeb, err := readNetworkProxy(device, false)
	if err == nil && curWeb.Enabled && strings.EqualFold(curWeb.Server, expected.Hostname) && curWeb.Port == expected.Port {
		if snap.Web.Enabled && snap.Web.Server != "" && snap.Web.Port != "" &&
			!(strings.EqualFold(snap.Web.Server, expected.Hostname) && snap.Web.Port == expected.Port) {
			_ = exec.Command("networksetup", "-setwebproxy", device, snap.Web.Server, snap.Web.Port).Run()
		} else {
			_ = exec.Command("networksetup", "-setwebproxystate", device, "off").Run()
		}
	}
	curSecure, err := readNetworkProxy(device, true)
	if err == nil && curSecure.Enabled && strings.EqualFold(curSecure.Server, expected.Hostname) && curSecure.Port == expected.Port {
		if snap.Secure.Enabled && snap.Secure.Server != "" && snap.Secure.Port != "" &&
			!(strings.EqualFold(snap.Secure.Server, expected.Hostname) && snap.Secure.Port == expected.Port) {
			_ = exec.Command("networksetup", "-setsecurewebproxy", device, snap.Secure.Server, snap.Secure.Port).Run()
		} else {
			_ = exec.Command("networksetup", "-setsecurewebproxystate", device, "off").Run()
		}
	}
	if snap.Socks.Enabled && snap.Socks.Server != "" && snap.Socks.Port != "" {
		curSocks, err := readNetworkProxyByCmd(device, "-getsocksfirewallproxy")
		if err == nil && !curSocks.Enabled {
			_ = exec.Command("networksetup", "-setsocksfirewallproxy", device, snap.Socks.Server, snap.Socks.Port).Run()
		}
	}
	return nil
}

var serviceUUIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

const (
	globalIPv4Key = "State:/Network/Global/IPv4"
	globalIPv6Key = "State:/Network/Global/IPv6"
)

func EnableProxyInMacOS(args ProxySettings) error {
	args = args.WithDefaults()
	cmd1 := exec.Command("networksetup", "-setwebproxy", args.Device, args.Hostname, args.Port)
	if output, err := cmd1.CombinedOutput(); err != nil {
		return fmt.Errorf("设置 HTTP 代理失败 (%s): %v %s", args.Device, err, strings.TrimSpace(string(output)))
	}
	cmd2 := exec.Command("networksetup", "-setsecurewebproxy", args.Device, args.Hostname, args.Port)
	if output, err := cmd2.CombinedOutput(); err != nil {
		return fmt.Errorf("设置 HTTPS 代理失败 (%s): %v %s", args.Device, err, strings.TrimSpace(string(output)))
	}
	// macOS 上 Chromium/WeChatAppEx 优先走 SOCKS 代理；若残留 Clash 等 SOCKS 代理，
	// 会直接绕过本地 HTTP/HTTPS 代理导致拦截失效，因此开启期间暂关 SOCKS，退出时按快照无损还原。
	_ = exec.Command("networksetup", "-setsocksfirewallproxystate", args.Device, "off").Run()
	_ = ensureLoopbackBypassInMacOS(args.Device)
	return nil
}

func DisableProxyInMacOS(args ProxySettings) error {
	args = args.WithDefaults()
	cmd1 := exec.Command("networksetup", "-setwebproxystate", args.Device, "off")
	if output, err := cmd1.CombinedOutput(); err != nil {
		return fmt.Errorf("禁用 HTTP 代理失败 (%s): %v %s", args.Device, err, strings.TrimSpace(string(output)))
	}
	cmd2 := exec.Command("networksetup", "-setsecurewebproxystate", args.Device, "off")
	if output, err := cmd2.CombinedOutput(); err != nil {
		return fmt.Errorf("禁用 HTTPS 代理失败 (%s): %v %s", args.Device, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// DisableProxyIfMatchesInMacOS 仅当当前系统代理指向指定主机和端口时才关闭，避免误关用户原有代理。
func DisableProxyIfMatchesInMacOS(args ProxySettings) (bool, error) {
	args = args.WithDefaults()
	cur, err := fetchCurrentProxyInMacOS(args)
	if err != nil {
		return false, err
	}
	if cur == nil {
		return false, nil
	}
	if !strings.EqualFold(cur.Hostname, args.Hostname) || cur.Port != args.Port {
		return false, nil
	}
	if err := DisableProxyInMacOS(args); err != nil {
		return false, err
	}
	return true, nil
}

// ProxyTargetDescriptionInMacOS 返回将要写入系统代理的主网络服务名及降级告警。
func ProxyTargetDescriptionInMacOS(configured string) (string, string) {
	if strings.TrimSpace(configured) != "" {
		return strings.TrimSpace(configured), ""
	}
	port, err := getNetworkInterfaces()
	if err != nil || port == nil || port.Port == "" {
		return "Wi-Fi", fmt.Sprintf("未能自动识别主网络服务 (%v)，已回退为 Wi-Fi；如使用 VPN 且按钮未生效，请检查 networksetup -listallnetworkservices", err)
	}
	return port.Port, ""
}

func fetchCurrentProxyInMacOS(args ProxySettings) (*ProxySettings, error) {
	device := args.Device
	if device == "" {
		if port, err := getNetworkInterfaces(); err == nil && port != nil {
			device = port.Port
		}
	}
	if device == "" {
		device = "Wi-Fi"
	}
	for _, secure := range []bool{false, true} {
		info, err := readNetworkProxy(device, secure)
		if err != nil {
			return nil, err
		}
		if info.Enabled && info.Server != "" && info.Port != "" {
			return &ProxySettings{
				Device:   device,
				Hostname: info.Server,
				Port:     info.Port,
			}, nil
		}
	}
	return nil, nil
}

func readNetworkProxy(device string, secure bool) (*networkProxyInfo, error) {
	command := "-getwebproxy"
	if secure {
		command = "-getsecurewebproxy"
	}
	return readNetworkProxyByCmd(device, command)
}

func readNetworkProxyByCmd(device, command string) (*networkProxyInfo, error) {
	output, err := exec.Command("networksetup", command, device).Output()
	if err != nil {
		return nil, fmt.Errorf("读取系统代理失败: %w", err)
	}
	info := &networkProxyInfo{}
	for _, line := range strings.Split(string(output), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		value := strings.TrimSpace(parts[1])
		switch key {
		case "enabled":
			info.Enabled = strings.EqualFold(value, "yes")
		case "server":
			info.Server = value
		case "port":
			info.Port = value
		}
	}
	return info, nil
}

func ensureLoopbackBypassInMacOS(device string) error {
	output, err := exec.Command("networksetup", "-getproxybypassdomains", device).Output()
	if err != nil {
		return err
	}
	existing := make([]string, 0, 8)
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(output), "\n") {
		entry := strings.TrimSpace(line)
		if entry == "" || strings.HasPrefix(entry, "There aren't any") {
			continue
		}
		lower := strings.ToLower(entry)
		if !seen[lower] {
			seen[lower] = true
			existing = append(existing, entry)
		}
	}
	changed := false
	for _, required := range []string{"127.0.0.1", "localhost", "::1"} {
		if !seen[required] {
			seen[required] = true
			existing = append(existing, required)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	args := append([]string{"-setproxybypassdomains", device}, existing...)
	return exec.Command("networksetup", args...).Run()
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

// getNetworkInterfaces 通过 scutil 查询当前生效的主网络服务（兼容物理网卡和 VPN utun）。
func getNetworkInterfaces() (*HardwarePort, error) {
	for _, globalKey := range []string{globalIPv4Key, globalIPv6Key} {
		uuid, err := scutilField(globalKey, "PrimaryService")
		if err != nil {
			return nil, err
		}
		if uuid == "" {
			continue
		}
		if !serviceUUIDRe.MatchString(uuid) {
			return nil, fmt.Errorf("主网络服务标识格式异常: %q", uuid)
		}
		name, err := scutilField("Setup:/Network/Service/"+uuid, "UserDefinedName")
		if err != nil {
			return nil, err
		}
		if name == "" {
			return nil, fmt.Errorf("主网络服务 %s 没有名称", uuid)
		}
		iface, _ := scutilField(globalKey, "PrimaryInterface")
		return &HardwarePort{Port: name, Device: iface, Interface: iface}, nil
	}
	return nil, fmt.Errorf("未找到主网络服务，当前可能没有活动网络")
}
