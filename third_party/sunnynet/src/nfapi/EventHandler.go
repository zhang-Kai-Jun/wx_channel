//go:build windows
// +build windows

package NFapi

import "C"
import (
	"github.com/qtgolang/SunnyNet/public"
	"github.com/qtgolang/SunnyNet/src/netdiag"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var Api = new(NFApi)
var ProcessPortInt uint16
var SunnyPointer = uintptr(0)
var IsInit = false
var UdpSendReceiveFunc func(Type int8, Theoni int64, pid uint32, LocalAddress, RemoteAddress string, data []byte) []byte

// Is64Windows 系统是否是 64位 系统
var Is64Windows = IsX64CPU()

func IsX64CPU() bool {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	GetSystemWow64DirectoryA := kernel32.NewProc("GetSystemWow64DirectoryA")
	Lstrcpyn := kernel32.NewProc("lstrcpyn")
	lpBuffer := make([]byte, 255)
	p := uintptr(unsafe.Pointer(&lpBuffer[0]))
	r, _, _ := Lstrcpyn.Call(p, p, 0)
	r, _, _ = GetSystemWow64DirectoryA.Call(r, 255)
	return r > 0
}

// WindowsX64 当前进程是否64位进程
const WindowsX64 = 4<<(^uintptr(0)>>63) == 8

var proxyName = make(map[string]bool)
var proxyPid = make(map[uint32]bool)
var proxy = make(map[uint16]*ProcessInfo)
var proxyLock sync.Mutex

var HookProcess bool

func SetHookProcess(b bool) {
	proxyLock.Lock()
	for u := range proxyName {
		delete(proxyName, u)
	}
	for u := range proxyPid {
		delete(proxyPid, u)
	}
	HookProcess = b
	proxyLock.Unlock()
	ClosePidTCP(-1)
}

func GetTcpConnectInfo(u uint16) *ProcessInfo {
	proxyLock.Lock()
	k := proxy[u]
	proxyLock.Unlock()
	if k == nil {
		return nil
	}
	return k
}
func DelTcpConnectInfo(u uint16) {
	proxyLock.Lock()
	delete(proxy, u)
	proxyLock.Unlock()
}
func AddName(u string) bool {
	proxyLock.Lock()
	proxyName[strings.ToLower(u)] = true
	proxyLock.Unlock()
	CloseNameTCP(u)
	return true
}
func DelName(u string) bool {
	proxyLock.Lock()
	delete(proxyName, strings.ToLower(u))
	proxyLock.Unlock()
	CloseNameTCP(u)
	return true
}
func AddPid(u uint32) bool {
	proxyLock.Lock()
	proxyPid[u] = true
	proxyLock.Unlock()
	ClosePidTCP(int(u))
	return true
}
func DelPid(u uint32) bool {
	proxyLock.Lock()
	delete(proxyPid, u)
	proxyLock.Unlock()
	ClosePidTCP(int(u))
	return true
}

func CancelAll() bool {
	proxyLock.Lock()
	for u := range proxyName {
		CloseNameTCP(u)
		delete(proxyName, u)
	}
	for u := range proxyPid {
		ClosePidTCP(int(u))
		delete(proxyPid, u)
	}
	proxyLock.Unlock()
	return true
}

func threadStart() {

}

func threadEnd() {

}
func GetPid() string {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	GetCurrentProcessId := kernel32.NewProc("GetCurrentProcessId")
	pid, _, _ := GetCurrentProcessId.Call()
	return strconv.Itoa(int(pid))
}

var ExePid, _ = strconv.Atoi(GetPid())

// 实现 tcpConnectRequest 函数，用于处理 TCP 连接请求
func tcpConnectRequest(id uint64, pConnInfo *NF_TCP_CONN_INFO) {
	if pConnInfo == nil {
		return
	}
	// 如果 ProcessPortInt 等于 0，则直接返回
	if ProcessPortInt == 0 {
		return
	}
	// 如果进程 ID 等于 ExePid，则直接返回
	if pConnInfo.ProcessId.Get() == uint32(ExePid) {
		return
	}

	defer netdiag.Observe("win_connect", "", netdiag.Driver, time.Now(), 200*time.Millisecond, nil)
	pid := pConnInfo.ProcessId.Get()
	proxyLock.Lock()
	allowed := HookProcess || proxyPid[pid]
	checkName := len(proxyName) != 0
	proxyLock.Unlock()
	if !allowed && checkName {
		_, _, name := Api.NfgetProcessNameA(pid)
		proxyLock.Lock()
		allowed = proxyName[strings.ToLower(name)]
		proxyLock.Unlock()
	}
	if !allowed {
		_, _ = Api.NfTcpDisableFiltering(id)
		return
	}

	// 外部 80 端口为微信短连接（MMTLS / 票据等），不涉及视频号 HTTPS 注入，直接放行避免经代理/TUN 建连超时。
	// 回环连接仅放行本服务自身端口及微信内部 IPC；发往本地系统代理（如 127.0.0.1:7897）的流量必须继续重定向进 SunnyNet。
	_, remote := pConnInfo.RemoteAddress.GetIP()
	remotePort := pConnInfo.RemoteAddress.GetPort()
	if !remote.IsLoopback() && remotePort == 80 {
		return
	}
	if remote.IsLoopback() {
		if remotePort == ProcessPortInt {
			return
		}
		if isOwnOrWeChatLoopback(remote, remotePort, pid) {
			return
		}
	}

	// 如果连接是 IPv6 的，则将连接的远程地址改为本地 IPv6 地址，并保存到代理列表中
	if pConnInfo.RemoteAddress.IsIpv6() {
		_, IP := pConnInfo.RemoteAddress.GetIP()
		p4 := IP.To4()
		if len(p4) != net.IPv4len {
			//这里是IPV6
			Process := &ProcessInfo{Pid: strconv.Itoa(int(pConnInfo.ProcessId.Get())), RemoteAddress: IP.String(), RemoteProt: pConnInfo.RemoteAddress.GetPort(), Id: id, V6: true}
			proxyLock.Lock()
			proxy[pConnInfo.LocalAddress.GetPort()] = Process
			proxyLock.Unlock()
			pConnInfo.RemoteAddress.SetIP(false, localIPv6())
			pConnInfo.RemoteAddress.SetPort(ProcessPortInt)
			return
		}

		//这里实际上还是IPV4
		Process := &ProcessInfo{Pid: strconv.Itoa(int(pConnInfo.ProcessId.Get())), RemoteAddress: p4.String(), RemoteProt: pConnInfo.RemoteAddress.GetPort(), Id: id}
		pConnInfo.RemoteAddress.Data2[12] = 127
		pConnInfo.RemoteAddress.Data2[13] = 0
		pConnInfo.RemoteAddress.Data2[14] = 0
		pConnInfo.RemoteAddress.Data2[15] = 1
		var Port UINT16
		Port.BigEndianSet(ProcessPortInt)
		pConnInfo.RemoteAddress.Port = Port
		proxyLock.Lock()
		proxy[pConnInfo.LocalAddress.GetPort()] = Process
		proxyLock.Unlock()
		return
	}

	// 如果连接是 IPv4 的，则将连接的远程地址改为本地 IPv4 地址，并保存到代理列表中
	_, i := pConnInfo.RemoteAddress.GetIP()
	Process := &ProcessInfo{Pid: strconv.Itoa(int(pConnInfo.ProcessId.Get())), RemoteAddress: i.String(), RemoteProt: pConnInfo.RemoteAddress.GetPort(), Id: id}
	proxyLock.Lock()
	proxy[pConnInfo.LocalAddress.GetPort()] = Process
	proxyLock.Unlock()
	pConnInfo.RemoteAddress.SetIP(true, net.ParseIP("127.0.0.1"))
	pConnInfo.RemoteAddress.SetPort(ProcessPortInt)
}

func tcpConnected(id uint64, pConnInfo *NF_TCP_CONN_INFO) {
	return
}

func tcpClosed(id uint64, pConnInfo *NF_TCP_CONN_INFO) {
	if pConnInfo == nil {
		return
	}
	proxyLock.Lock()
	delete(proxy, pConnInfo.LocalAddress.GetPort())
	proxyLock.Unlock()
	return
}

func tcpReceive(id uint64, buf *byte, len int32) {
	//_, _ = Api.NfTcpPostReceive(id, buf, len)
	return
}

func tcpSend(id uint64, buf *byte, len int32) {
	//_, _ = Api.NfTcpPostSend(id, buf, len)
	return
}

func tcpCanReceive(id uint64) {

	return
}

func tcpCanSend(id uint64) {

	return
}

// 实现 isEmpower 函数，用于检查是否有权限发送 UDP 数据
func isEmpower(id uint64) (bool, SockaddrInx, uint32, NF_UDP_CONN_INFO) {
	// 获取 UDP 连接信息
	var pConnInfo NF_UDP_CONN_INFO
	Api.NfGetUDPConnInfo(id, &pConnInfo)

	// 如果 ProcessPortInt 等于 0，则直接返回 false，并将进程 ID 和本地地址返回
	if ProcessPortInt == 0 {
		return false, pConnInfo.LocalAddress, pConnInfo.ProcessId.Get(), pConnInfo
	}
	// 如果进程 ID 等于 ExePid，则直接返回 false，并将进程 ID 和本地地址返回
	if pConnInfo.ProcessId.Get() == uint32(ExePid) {
		return false, pConnInfo.LocalAddress, pConnInfo.ProcessId.Get(), pConnInfo
	}

	// 获取进程名，并检查是否在代理名单中
	_, _, ProcessName := Api.NfgetProcessNameA(pConnInfo.ProcessId.Get())
	proxyLock.Lock()
	if HookProcess == false {
		if proxyName[strings.ToLower(ProcessName)] == false {
			if proxyPid[pConnInfo.ProcessId.Get()] == false {
				proxyLock.Unlock()
				Api.NfUdpDisableFiltering(id)
				return false, pConnInfo.LocalAddress, pConnInfo.ProcessId.Get(), pConnInfo
			}
		}
	}
	proxyLock.Unlock()

	// 如果有权限，则返回 true，并将本地地址和进程 ID 返回
	return true, pConnInfo.LocalAddress, pConnInfo.ProcessId.Get(), pConnInfo
}

func udpCreated(id uint64, pConnInfo *NF_UDP_CONN_INFO) {
}
func udpConnectRequest(id uint64, pConnReq *NF_UDP_CONN_REQUEST) {
}

func udpClosed(id uint64, pConnInfo *NF_UDP_CONN_INFO) {
	if pConnInfo == nil {
		return
	}
	tid := NfIdGetTid(id)
	if tid < 1 {
		return
	}
	if UdpSendReceiveFunc != nil {
		o := NfTidGetObj(tid)
		if o != nil {
			UdpSendReceiveFunc(public.SunnyNetUDPTypeClosed, o.Theoni, pConnInfo.ProcessId.Get(), pConnInfo.LocalAddress.String(), o.Send.RemoteAddress.String(), nil)
		}
	}
	NfDelTid(tid)
	return
}

func udpReceive(id uint64, RemoteAddress *SockaddrInx, buf []byte, options *NF_UDP_OPTIONS) {
	if RemoteAddress == nil {
		return
	}
	if UdpSendReceiveFunc == nil {
		_, _ = Api.NfUdpDisableFiltering(id)
		_, _ = Api.NfUdpPostReceive(id, RemoteAddress, buf, options)
		return
	}
	_, LocalAddress, Pid, pConnInfo := isEmpower(id)
	k := pConnInfo.LocalAddress.String() + RemoteAddress.String()
	o := UdpSenders.GetObj(k)
	if o == nil {
		_, _ = Api.NfUdpPostReceive(id, RemoteAddress, buf, options)
		return
	}
	UdpLock.Lock()
	if o.Receive == nil {
		o.Receive = &NfSend{Id: id, RemoteAddress: RemoteAddress.Clone(), options: options.Clone()}
	}
	UdpLock.Unlock()
	bs := UdpSendReceiveFunc(public.SunnyNetUDPTypeReceive, o.Theoni, Pid, LocalAddress.String(), RemoteAddress.String(), buf)
	if len(bs) > 0 {
		_, _ = Api.NfUdpPostReceive(id, RemoteAddress, bs, options)
	}
	return
}

// 实现 udpSend 函数，用于发送 UDP 数据
func udpSend(id uint64, RemoteAddress *SockaddrInx, buf []byte, options *NF_UDP_OPTIONS) {
	if RemoteAddress == nil {
		return
	}
	if UdpSendReceiveFunc == nil {
		Api.NfUdpPostSend(id, RemoteAddress, buf, options)
		return
	}
	// 检查授权，并调用相应的 PID
	ok, LocalAddress, Pid, pConnInfo := isEmpower(id)
	if !ok {
		k := RemoteAddress.String() + pConnInfo.LocalAddress.String()
		o := UdpSenders.GetObj(k)
		if o == nil {
			Api.NfUdpPostSend(id, RemoteAddress, buf, options)
			return
		}
		UdpLock.Lock()
		if o.Receive == nil {
			o.Receive = &NfSend{Id: id, RemoteAddress: RemoteAddress.Clone(), options: options.Clone()}
		}
		UdpLock.Unlock()
		//这里因为是接收 所以 RemoteAddress 是本地地址 而 LocalAddress 是远程地址
		bs := UdpSendReceiveFunc(public.SunnyNetUDPTypeReceive, o.Theoni, Pid, RemoteAddress.String(), LocalAddress.String(), buf)
		if len(bs) > 0 {
			_, _ = Api.NfUdpPostSend(id, RemoteAddress, bs, options)
		}
		return
	}

	// 生成唯一键值并获取连接
	k := LocalAddress.String() + RemoteAddress.String()
	o := UdpSenders.GetObj(k)
	// 如果连接不存在，则新建连接并添加到连接池中
	if o == nil {
		Tid := atomic.AddInt64(&public.Theology, 1)
		UdpSenders.Add(k, nil, Tid, &NfSend{Id: id, RemoteAddress: RemoteAddress.Clone(), options: options.Clone()}, nil, nil, nil, nil)
		NfAddTid(id, Tid, k)
		bs := UdpSendReceiveFunc(public.SunnyNetUDPTypeSend, Tid, Pid, LocalAddress.String(), RemoteAddress.String(), buf)
		if len(bs) > 0 {
			_, _ = Api.NfUdpPostSend(id, RemoteAddress, bs, options)
		}
	} else {
		// 如果连接已建立，则发送数据
		bs := UdpSendReceiveFunc(public.SunnyNetUDPTypeSend, o.Theoni, Pid, LocalAddress.String(), RemoteAddress.String(), buf)
		if len(bs) > 0 {
			_, _ = Api.NfUdpPostSend(id, RemoteAddress, bs, options)
		}
	}
}

func udpCanReceive(id uint64) {
	return
}

func udpCanSend(id uint64) {
	return
}
