//go:build darwin

package app

import (
	"github.com/qtgolang/SunnyNet/SunnyNet"
	"github.com/qtgolang/SunnyNet/public"

	"wx_channel/internal/domainpolicy"
	// "wx_channel/internal/utils"
)

func liteAppTCPCallback() func(*SunnyNet.TcpConn) {
	return func(conn *SunnyNet.TcpConn) {
		if conn == nil || domainpolicy.NormalizeHost(conn.RemoteAddr) != "res.wx.qq.com" {
			return
		}
		switch conn.Type {
		case public.SunnyNetMsgTypeTCPAboutToConnect:
			// utils.Warn("[LiteAppTrace] sdk_tcp_fallback remote=%s client=%s pid=%d connection=%d", conn.RemoteAddr, conn.LocalAddr, conn.Pid, conn.Theology)
		case public.SunnyNetMsgTypeTCPClientSend:
			// body := conn.GetBody()
			// utils.Info("[LiteAppTrace] sdk_tcp_send remote=%s connection=%d bytes=%d prefix_hex=%x", conn.RemoteAddr, conn.Theology, len(body), body[:min(len(body), 24)])
		}
	}
}
