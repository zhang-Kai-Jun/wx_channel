package NFapi

import (
	"fmt"
	"time"

	"github.com/qtgolang/SunnyNet/src/iphlpapi"
	"github.com/qtgolang/SunnyNet/src/netdiag"
)

// NF 按顺序匹配。仅接收指定微信 PID 的外发 TCP 建连事件：
// 1. 先直通 80 端口（微信 MMTLS 短连接、geta8key 票据请求等不涉及视频号 HTTPS 注入，避免在代理/TUN 下建连超时）；
// 2. 不能在驱动层对 127.0.0.0/8 / ::1 整段 NF_ALLOW，否则微信走本地系统代理（如 127.0.0.1:7897）会绕过 SunnyNet；
//    回环连接改由 tcpConnectRequest 按目标端口归属精确放行（本服务与微信自身 IPC）。
func pidRules(pids []uint32) []NF_RULE {
	rules := make([]NF_RULE, 0, 4*len(pids))
	for _, pid := range pids {
		if pid == 0 || pid == uint32(ExePid) {
			continue
		}
		var allowHTTP NF_RULE
		allowHTTP.Protocol.Set(IPPROTO_TCP)
		allowHTTP.Direction = uint8(D_OUT)
		allowHTTP.ProcessId.Set(pid)
		allowHTTP.RemotePort.BigEndianSet(80)
		allowHTTP.FilteringFlag.Set(uint32(NF_ALLOW))
		allowHTTP.IpFamily.Set(AF_INET6)
		rules = append(rules, allowHTTP)
		allowHTTP.IpFamily.Set(AF_INET)
		rules = append(rules, allowHTTP)

		var rule NF_RULE
		rule.Protocol.Set(IPPROTO_TCP)
		rule.Direction = uint8(D_OUT)
		rule.ProcessId.Set(pid)
		rule.FilteringFlag.Set(uint32(NF_INDICATE_CONNECT_REQUESTS))
		rule.IpFamily.Set(AF_INET6)
		rules = append(rules, rule)
		rule.IpFamily.Set(AF_INET)
		rules = append(rules, rule)
	}
	return rules
}

// 由进程监视器串行更新。DLL 调用期间不持回调锁，失败时保留上次的 PID 集合。
// 先更新白名单再装规则：规则生效后到达的新 PID 连接不会因白名单缺失被放行直连。
func SetProxyPIDs(pids []uint32) (result error) {
	started := time.Now()
	defer func() { netdiag.Observe("win_rules", "", netdiag.Driver, started, 200*time.Millisecond, result) }()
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
	status, err := Api.NfSetRules(pidRules(pids))
	if status != NF_STATUS_SUCCESS {
		proxyLock.Lock()
		proxyPid = old
		proxyLock.Unlock()
		return fmt.Errorf("更新微信进程过滤规则失败 (status=%d, err=%v)", status, err)
	}
	// 仅新增 PID 需要让已有连接重新建连（含已建立的本地系统代理长连接，如 127.0.0.1:7897）。
	for pid := range next {
		if !old[pid] {
			iphlpapi.CloseCurrentSocket(int(pid), AF_INET)
		}
	}
	return nil
}
