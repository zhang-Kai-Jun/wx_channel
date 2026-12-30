//go:build darwin

package SunnyNet

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/public"
)

// 用内存连接覆盖实际 HTTP 读取循环，回调返回本地响应，不访问网络。
func liteAppPipe(t *testing.T, handle func(*HttpConn)) net.Conn {
	t.Helper()
	server, client := net.Pipe()
	s := &ProxyRequest{
		Global:     &Sunny{proxyRegexp: regexp.MustCompile(".*")},
		Conn:       server,
		RwObj:      public.NewReadWriteObject(server),
		Target:     &TargetInfo{Host: "res.wx.qq.com", Port: 443},
		HttpGoCall: handle,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		s.httpProcessing(nil, "443", public.TagTcpSSLAgreement)
	}()
	t.Cleanup(func() { client.Close(); server.Close(); <-done })
	client.SetDeadline(time.Now().Add(8 * time.Second))
	return client
}

func TestLiteAppProfileThenScript(t *testing.T) {
	for _, mode := range []string{"delayed", "partial", "chunked", "continue", "splitHeader"} {
		t.Run(mode, func(t *testing.T) {
			body := `{"title":"demo","items":[` + strings.Repeat(`{"image":"https://example.invalid/photo"},`, 660) + `{}]}`
			const sdk = "/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js"
			client := liteAppPipe(t, func(c *HttpConn) {
				b, err := io.ReadAll(c.Request.Body)
				if err != nil || c.Request.URL.Host != "res.wx.qq.com" || c.Request.URL.Scheme != "https" {
					t.Errorf("request: %v, host=%s", err, c.Request.URL.Host)
				}
				if c.Request.URL.Path == "/__wx_channels_api/profile" {
					if !bytes.Equal(b, []byte(body)) || c.Request.ContentLength != int64(len(body)) {
						t.Errorf("profile bytes=%d want=%d", len(b), len(body))
						c.StopRequest(500, "invalid")
						return
					}
					c.StopRequest(200, "profile", http.Header{})
				} else if c.Request.URL.Path == sdk && c.Request.Method == "GET" {
					c.StopRequest(200, "script", http.Header{})
				} else {
					t.Errorf("unexpected request")
					c.StopRequest(400, "bad")
				}
			})
			header := fmt.Sprintf("POST /__wx_channels_api/profile HTTP/1.1\r\nHost: res.wx.qq.com\r\nContent-Length: %d\r\nX-Pad: ", len(body))
			header += strings.Repeat("a", 620-len(header)-4) + "\r\n\r\n"
			get := "GET " + sdk + " HTTP/1.1\r\nHost: res.wx.qq.com\r\nConnection: close\r\n\r\n"
			reader := bufio.NewReader(client)
			read := func(status int, want string) {
				t.Helper()
				resp, err := http.ReadResponse(reader, nil)
				if err != nil {
					t.Fatal(err)
				}
				b, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != status || string(b) != want {
					t.Fatalf("response: %d, body=%q, err=%v", resp.StatusCode, b, err)
				}
			}
			if mode == "delayed" {
				time.Sleep(1150 * time.Millisecond)
			}
			if mode == "continue" {
				io.WriteString(client, strings.Replace(header, "X-Pad:", "Expect: 100-continue\r\nX-Pad:", 1))
				read(100, "")
			}
			go func() {
				switch mode {
				case "delayed":
					io.WriteString(client, header)
					io.WriteString(client, body)
				case "partial":
					io.WriteString(client, header+body[:123])
					time.Sleep(50 * time.Millisecond)
					io.WriteString(client, body[123:]+get)
				case "splitHeader":
					io.WriteString(client, header[:1])
					io.WriteString(client, header[1:len(header)-1])
					io.WriteString(client, header[len(header)-1:]+body)
				case "chunked":
					fmt.Fprintf(client, "POST /__wx_channels_api/profile HTTP/1.1\r\nHost: res.wx.qq.com\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", len(body), body)
				case "continue":
					io.WriteString(client, body)
				}
			}()
			read(200, "profile")
			if mode != "partial" {
				if _, err := io.WriteString(client, get); err != nil {
					t.Fatal(err)
				}
			}
			read(200, "script")
		})
	}
}

// 对端提前断开时，不能把不完整的 JSON 交给处理器。
func TestLiteAppIncompleteBody(t *testing.T) {
	client := liteAppPipe(t, func(c *HttpConn) {
		t.Error("truncated profile reached HTTP callback")
		c.StopRequest(500, "unexpected")
	})
	if _, err := io.WriteString(client, "POST /__wx_channels_api/profile HTTP/1.1\r\nHost: res.wx.qq.com\r\nContent-Length: 100\r\n\r\n{}"); err != nil {
		t.Fatal(err)
	}
	client.Close()
}

func TestLiteAppClosesInvalidRequest(t *testing.T) {
	for name, wire := range map[string]string{
		"invalid method": "invalid\r\nHost: res.wx.qq.com\r\n\r\n",
		"wrong host":     "GET / HTTP/1.1\r\nHost: example.invalid\r\n\r\n",
		"invalid length": "POST / HTTP/1.1\r\nHost: res.wx.qq.com\r\nContent-Length: invalid\r\n\r\n",
		"long header":    "GET / HTTP/1.1\r\nHost: res.wx.qq.com\r\nX-Pad: " + strings.Repeat("a", 16<<10) + "\r\n\r\n",
		"header timeout": "POST / HTTP/1.1\r\nHost: res.wx.qq.com\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := liteAppPipe(t, func(c *HttpConn) {
				t.Error("invalid request reached HTTP callback")
				c.StopRequest(500, "unexpected")
			})
			go io.WriteString(client, wire)
			if n, err := client.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatalf("wanted connection close, n=%d, err=%v", n, err)
			}
		})
	}
}
