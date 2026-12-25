package NFapi

import (
	"net"
	"testing"
	"unsafe"
)

func TestPIDRulesCoverExplicitPIDsIncludingLocalProxy(t *testing.T) {
	// NF_RULE 是 DLL 按字节对齐的结构体，批量传递不能有额外填充。
	if unsafe.Sizeof(NF_RULE{}) != 83 {
		t.Fatalf("unexpected NF_RULE size: %d", unsafe.Sizeof(NF_RULE{}))
	}
	if len(pidRules([]uint32{0, uint32(ExePid)})) != 0 {
		t.Fatal("cannot install wildcard or proxy PID rules")
	}
	rules := pidRules([]uint32{42, 43})
	if len(rules) != 4 {
		t.Fatal("unexpected rule count", len(rules))
	}
	for i := range rules {
		r := &rules[i]
		if r.ProcessId.Get() != uint32(42+i/2) || r.Protocol.Get() != IPPROTO_TCP || r.Direction != uint8(D_OUT) {
			t.Fatal("unexpected capture scope", r)
		}
		if FILTERING_FLAG(r.FilteringFlag.Get()) != NF_INDICATE_CONNECT_REQUESTS {
			t.Fatalf("rule %d flag=%d, want NF_INDICATE_CONNECT_REQUESTS", i, r.FilteringFlag.Get())
		}
	}
	// 驱动层不对回环整段 NF_ALLOW，确保微信走本地系统代理（如 127.0.0.1:7897）仍可进入回调。
	for _, tc := range []struct {
		addr   string
		family int16
	}{
		{"127.0.0.1", AF_INET},
		{"::1", AF_INET6},
		{"::ffff:127.0.0.1", AF_INET6},
		{"192.0.2.3", AF_INET},
		{"2001:db8::1", AF_INET6},
	} {
		var addr IpAddress
		addr.SetIP(tc.family == AF_INET, net.ParseIP(tc.addr))
		var got FILTERING_FLAG = NF_BLOCK
		for _, rule := range rules {
			if rule.IpFamily.Get() != tc.family {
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
		if got != NF_INDICATE_CONNECT_REQUESTS {
			t.Errorf("%s: flag %d, want NF_INDICATE_CONNECT_REQUESTS", tc.addr, got)
		}
	}
}
