package NFapi

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

var (
	localIPv6Value   atomic.Value // net.IP
	localIPv6Refresh sync.Once
)

// 驱动回调里不能枚举网卡，地址由后台定时刷新，回调只读缓存。
func localIPv6() net.IP {
	if ip, ok := localIPv6Value.Load().(net.IP); ok {
		return ip
	}
	refreshLocalIPv6()
	localIPv6Refresh.Do(func() {
		go func() {
			for {
				time.Sleep(5 * time.Second)
				refreshLocalIPv6()
			}
		}()
	})
	ip, _ := localIPv6Value.Load().(net.IP)
	return ip
}

// 重定向到本机网卡的 IPv6 地址。回环 ::1 与外部源地址的作用域不匹配，驱动改写目标后无法建连。
// 优先公网 IPv6，其次 ULA，都没有时才回退 ::1。
func refreshLocalIPv6() {
	best, ula := net.IP(nil), net.IP(nil)
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP.To4() != nil || !ipNet.IP.IsGlobalUnicast() {
				continue
			}
			if ipNet.IP[0]&0xfe == 0xfc {
				if ula == nil {
					ula = ipNet.IP
				}
			} else if best == nil {
				best = ipNet.IP
			}
		}
	}
	if best == nil {
		best = ula
	}
	if best == nil {
		best = net.IPv6loopback
	}
	localIPv6Value.Store(best)
}
