package NFapi

import (
	"net"
	"testing"
	"unsafe"
)

func TestPIDRulesBypassPort80AndCoverHTTPSAndLocalProxy(t *testing.T) {
	// NF_RULE 是 DLL 按字节对齐的结构体，批量传递不能有额外填充。
	if unsafe.Sizeof(NF_RULE{}) != 83 {
		t.Fatalf("unexpected NF_RULE size: %d", unsafe.Sizeof(NF_RULE{}))
	}
	if len(pidRules([]uint32{0, uint32(ExePid)})) != 0 {
		t.Fatal("cannot install wildcard or proxy PID rules")
	}
	rules := pidRules([]uint32{42, 43})
	if len(rules) != 8 {
		t.Fatal("unexpected rule count", len(rules))
	}
	for i := range rules {
		r := &rules[i]
		if r.ProcessId.Get() != uint32(42+i/4) || r.Protocol.Get() != IPPROTO_TCP || r.Direction != uint8(D_OUT) {
			t.Fatal("unexpected capture scope", r)
		}
	}
	// 模拟 NF 顺序匹配：80 端口直通，443 和本地系统代理（如 127.0.0.1:7897）进入回调。
	for _, tc := range []struct {
		addr   string
		port   uint16
		family int16
		want   FILTERING_FLAG
	}{
		{"112.65.193.167", 80, AF_INET, NF_ALLOW},
		{"240e:e1:aa00:4002::5", 80, AF_INET6, NF_ALLOW},
		{"198.18.0.173", 443, AF_INET, NF_INDICATE_CONNECT_REQUESTS},
		{"2001:2::9e", 443, AF_INET6, NF_INDICATE_CONNECT_REQUESTS},
		{"127.0.0.1", 7897, AF_INET, NF_INDICATE_CONNECT_REQUESTS},
		{"::1", 7897, AF_INET6, NF_INDICATE_CONNECT_REQUESTS},
	} {
		var addr IpAddress
		addr.SetIP(tc.family == AF_INET, net.ParseIP(tc.addr))
		var got FILTERING_FLAG = NF_BLOCK
		for _, rule := range rules {
			if rule.IpFamily.Get() != tc.family {
				continue
			}
			if rulePort := rule.RemotePort.BigEndianGet(); rulePort != 0 && rulePort != tc.port {
				continue
			}
			match := true
			for i, b := range addr {
				if b&rule.RemoteIpAddressMask[i] != rule.RemoteIpAddress[i] {
					match = false
					break
				}
			}
			if match {
				got = FILTERING_FLAG(rule.FilteringFlag.Get())
				break
			}
		}
		if got != tc.want {
			t.Errorf("%s:%d: flag %d, want %d", tc.addr, tc.port, got, tc.want)
		}
	}
}
