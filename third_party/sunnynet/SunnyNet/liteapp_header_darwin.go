//go:build darwin

package SunnyNet

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/qtgolang/SunnyNet/public"
)

const liteAppHeaderLimit = 16 << 10

// Mac 的资料上报和脚本 GET 共用 TLS 连接。整条连接按 HTTP 边界读取，
// 避免分段正文被误作下一个请求、改变目标主机或切换到原始 TCP 转发。
func (s *ProxyRequest) handleLiteAppHTTPS(ahead []byte, tag string) bool {
	if tag != public.TagTcpSSLAgreement || s.Target == nil || !strings.EqualFold(s.Target.Host, "res.wx.qq.com") {
		return false
	}
	defer s.Conn.Close()
	var source io.Reader = s.RwObj.Reader
	if len(ahead) > 0 {
		source = io.MultiReader(bytes.NewReader(ahead), source)
	}
	// 复用同一个缓冲区，保留已预读的下一条请求。
	r := bufio.NewReaderSize(source, liteAppHeaderLimit+4)
	for {
		_ = s.Conn.SetDeadline(time.Now().Add(public.WaitingTime))
		if _, err := r.Peek(1); err != nil {
			return true
		}
		_ = s.Conn.SetDeadline(time.Now().Add(2 * time.Second))
		if !hasLiteAppHeader(r) {
			return true
		}
		req, err := http.ReadRequest(r)
		if err != nil || !public.IsHttpMethod(req.Method) || req.Method == http.MethodConnect ||
			!strings.HasPrefix(req.RequestURI, "/") ||
			!(strings.EqualFold(req.Host, "res.wx.qq.com") || strings.EqualFold(req.Host, "res.wx.qq.com:443")) {
			return true
		}
		_ = s.Conn.SetDeadline(time.Now().Add(30 * time.Second))
		if !s.readLiteAppBody(req) {
			return true
		}
		req.URL.Scheme = "https"
		req.URL.Host = "res.wx.qq.com"
		req.Host = req.URL.Host
		req.RequestURI = ""
		s.sendHttp(req)
		if req.Close {
			return true
		}
		s.updateSocket5User()
	}
}

// 在交给 http.ReadRequest 前限制请求头大小，不把正文计入上限。
func hasLiteAppHeader(r *bufio.Reader) bool {
	for {
		b, _ := r.Peek(r.Buffered())
		if bytes.Contains(b, []byte("\r\n\r\n")) {
			return true
		}
		if _, err := r.Peek(len(b) + 1); err != nil {
			return false
		}
	}
}

func (s *ProxyRequest) readLiteAppBody(req *http.Request) bool {
	limit := int64(s.maxUploadLength())
	if req.ContentLength > limit {
		s.rejectOversizedLiteAppRequest()
		return false
	}
	if req.Body == http.NoBody {
		return true
	}
	if strings.EqualFold(req.Header.Get("Expect"), "100-continue") {
		if _, err := s.RwObj.WriteString(public.HttpResponseStatus100); err != nil {
			return false
		}
		req.Header.Del("Expect")
	}
	// ReadRequest 已按 Content-Length 或分块编码划定正文边界，提前 EOF 必须关连接。
	body, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	if err != nil {
		return false
	}
	if int64(len(body)) > limit {
		s.rejectOversizedLiteAppRequest()
		return false
	}
	if req.Body.Close() != nil {
		return false
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.TransferEncoding = nil
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return true
}
