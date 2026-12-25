package NFapi

import (
	"fmt"
	"net"
	"time"

	"github.com/qtgolang/SunnyNet/src/iphlpapi"
	"github.com/qtgolang/SunnyNet/src/netdiag"
)

// NF 按顺序匹配。先直通回环地址，再接收指定进程的外发 TCP 建连事件。
func pidRules(pids []uint32) []NF_RULE {
	rules := make([]NF_RULE, 0, 5*len(pids))
	for _, pid := range pids {
		if pid == 0 || pid == uint32(ExePid) {
			continue
		}
		var rule NF_RULE
		rule.Protocol.Set(IPPROTO_TCP)
		rule.Direction = uint8(D_OUT)
		rule.ProcessId.Set(pid)
		rule.FilteringFlag.Set(uint32(NF_ALLOW))
		rule.IpFamily.Set(AF_INET)
		rule.RemoteIpAddress[0], rule.RemoteIpAddressMask[0] = 127, 255
		rules = append(rules, rule)
		rule.IpFamily.Set(AF_INET6)
		rule.RemoteIpAddress.SetIP(false, net.IPv6loopback)
		copy(rule.RemoteIpAddressMask[:], net.CIDRMask(128, 128))
		rules = append(rules, rule)
		rule.RemoteIpAddress.SetIP(false, net.IPv4(127, 0, 0, 0))
		copy(rule.RemoteIpAddressMask[:], net.CIDRMask(104, 128))
		rules = append(rules, rule)

		rule.RemoteIpAddress, rule.RemoteIpAddressMask = IpAddress{}, IpAddress{}
		rule.FilteringFlag.Set(uint32(NF_INDICATE_CONNECT_REQUESTS))
		rules = append(rules, rule)
		rule.IpFamily.Set(AF_INET)
		rules = append(rules, rule)
	}
	return rules
}

// 由进程监视器串行更新。DLL 调用期间不持回调锁，失败时保留上次的 PID 集合。
func SetProxyPIDs(pids []uint32) (result error) {
	started := time.Now()
	defer func() { netdiag.Observe("win_rules", "", netdiag.Driver, started, 200*time.Millisecond, result) }()
	status, err := Api.NfSetRules(pidRules(pids))
	if status != NF_STATUS_SUCCESS {
		return fmt.Errorf("更新微信进程过滤规则失败 (status=%d, err=%v)", status, err)
	}
	next := make(map[uint32]bool, len(pids))
	for _, pid := range pids {
		if pid != 0 && pid != uint32(ExePid) {
			next[pid] = true
		}
	}
	proxyLock.Lock()
	old := proxyPid
	proxyPid = next
	proxyLock.Unlock()
	// 仅新增 PID 需要让已有外部连接重新建连，保留本地连接。
	for pid := range next {
		if !old[pid] {
			iphlpapi.CloseCurrentSocket(int(pid), AF_INET)
		}
	}
	return nil
}
