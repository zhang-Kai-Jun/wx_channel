//go:build darwin

package SunnyNet

import (
	"bytes"
	"strings"
	"time"

	"github.com/qtgolang/SunnyNet/public"
)

// completeLiteAppHeader keeps a fragmented HTTPS request for the LiteApp SDK
// host on the HTTP callback path. SunnyNet's generic reader may return after
// seeing only the first byte; forwarding that byte as raw TCP bypasses script
// injection and lets the original year-long CDN response enter Chromium's cache.
func (s *ProxyRequest) completeLiteAppHeader(raw []byte, tag string) ([]byte, bool) {
	if s.Target == nil || !strings.EqualFold(s.Target.Host, "res.wx.qq.com") || tag != public.TagTcpSSLAgreement {
		return raw, true
	}
	const maxHeaderBytes = 16 << 10
	headerEnd := bytes.Index(raw, []byte("\r\n\r\n"))
	if headerEnd < 0 {
		_ = s.Conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		defer s.Conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		var chunk [512]byte
		for headerEnd < 0 && len(raw) <= maxHeaderBytes {
			n, err := s.RwObj.Read(chunk[:])
			if n > 0 {
				raw = append(raw, chunk[:n]...)
				headerEnd = bytes.Index(raw, []byte("\r\n\r\n"))
			}
			if err != nil {
				_ = s.Conn.Close()
				return nil, false
			}
		}
	}
	if headerEnd < 0 || headerEnd > maxHeaderBytes || !public.IsHttpMethod(public.GetMethod(raw)) {
		_ = s.Conn.Close()
		return nil, false
	}
	return raw, true
}
