package NFapi

import (
	"net"
	"strconv"

	"github.com/qtgolang/SunnyNet/src/iphlpapi"
)

// isOwnOrWeChatLoopback 判断回环目标端口是否归属于本服务自身（如 2025/2026）或微信自身进程。
// 第三方本地代理（如 Clash/Mihomo 127.0.0.1:7897）返回 false，以便进入 SunnyNet 拦截注入。
func isOwnOrWeChatLoopback(remote net.IP, port uint16, callerPID uint32) bool {
	portStr := strconv.Itoa(int(port))
	var candidates []string
	if v4 := remote.To4(); v4 != nil {
		candidates = append(candidates, v4.String()+":"+portStr, "0.0.0.0:"+portStr)
	} else {
		candidates = append(candidates, "127.0.0.1:"+portStr, "0.0.0.0:"+portStr)
	}
	for _, addr := range candidates {
		ownerStr := iphlpapi.GetTcpInfoPID(addr, 0)
		if ownerStr == "" {
			continue
		}
		owner, err := strconv.ParseUint(ownerStr, 10, 32)
		if err != nil {
			continue
		}
		ownerPID := uint32(owner)
		if ownerPID == uint32(ExePid) || ownerPID == callerPID {
			return true
		}
		proxyLock.Lock()
		isWeChat := proxyPid[ownerPID]
		proxyLock.Unlock()
		if isWeChat {
			return true
		}
		return false
	}
	return false
}
