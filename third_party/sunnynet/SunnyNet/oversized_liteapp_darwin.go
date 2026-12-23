//go:build darwin

package SunnyNet

import "strings"

// 超限请求不能把 SDK 长连接永久切成原始 TCP，否则后续脚本请求无法注入。
// 拒绝请求并关闭连接，使后续请求建立新连接并重新经过 HTTP 解析。
func (s *ProxyRequest) rejectOversizedLiteAppRequest() bool {
	if s == nil || s.Target == nil || !strings.EqualFold(s.Target.Host, "res.wx.qq.com") {
		return false
	}
	if s.RwObj != nil {
		_, _ = s.RwObj.WriteString("HTTP/1.1 413 Payload Too Large\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
	}
	if s.Conn != nil {
		_ = s.Conn.Close()
	}
	return true
}
