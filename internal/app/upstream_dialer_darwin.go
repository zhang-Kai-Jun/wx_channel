//go:build darwin

package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	// "wx_channel/internal/utils"
)

type macUpstreamRelay struct {
	ln       net.Listener
	proxyURL string

	mu          sync.RWMutex
	healthyAddr map[string]cachedHealthyIP
}

type cachedHealthyIP struct {
	addr      string
	expiresAt time.Time
}

// startMacUpstreamRelay 启动本地多 IP 竞速上游转发器（仅 macOS），
// 规避 SunnyNet/GoWinHttp IpDns 单 IP 缓存 30 分钟命中黑洞节点（如 117.89.176.107）导致全站超时的问题。
func startMacUpstreamRelay() (string, func()) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// utils.Warn("[UpstreamRelay] 启动本地上游转发器失败: %v", err)
		return "", func() {}
	}
	relay := &macUpstreamRelay{
		ln:          ln,
		proxyURL:    "http://" + ln.Addr().String(),
		healthyAddr: make(map[string]cachedHealthyIP),
	}
	go relay.serve()
	// utils.Info("[UpstreamRelay] macOS 多 IP 竞速上游转发器已启动: %s", relay.proxyURL)
	return relay.proxyURL, func() {
		_ = ln.Close()
	}
}

func (r *macUpstreamRelay) serve() {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		go r.handleConn(conn)
	}
}

func (r *macUpstreamRelay) handleConn(clientConn net.Conn) {
	defer clientConn.Close()
	br := bufio.NewReader(clientConn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	if strings.EqualFold(req.Method, http.MethodConnect) {
		target := req.Host
		if _, _, err := net.SplitHostPort(target); err != nil {
			target = net.JoinHostPort(target, "443")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		upstream, err := r.dialFastest(ctx, target)
		cancel()
		if err != nil {
			_, _ = io.WriteString(clientConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			return
		}
		defer upstream.Close()
		_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n")

		// 先把 bufio 中可能已预读的字节转发给上游
		if n := br.Buffered(); n > 0 {
			if buffered, err := br.Peek(n); err == nil {
				_, _ = upstream.Write(buffered)
			}
		}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = io.Copy(upstream, clientConn)
			if tc, ok := upstream.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		go func() {
			defer wg.Done()
			_, _ = io.Copy(clientConn, upstream)
			if tc, ok := clientConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		wg.Wait()
		return
	}

	// 普通 HTTP 代理请求转发
	target := req.Host
	if target == "" {
		target = req.URL.Host
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "80")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	upstream, err := r.dialFastest(ctx, target)
	cancel()
	if err != nil {
		_, _ = io.WriteString(clientConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer upstream.Close()
	if err := req.Write(upstream); err != nil {
		return
	}
	_, _ = io.Copy(clientConn, upstream)
}

func (r *macUpstreamRelay) dialFastest(ctx context.Context, target string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	}

	// 优先尝试最近验证过的健康 IP（1.5 秒快速路径）
	r.mu.RLock()
	cached, ok := r.healthyAddr[target]
	r.mu.RUnlock()
	if ok && time.Now().Before(cached.expiresAt) {
		fastCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		conn, err := (&net.Dialer{}).DialContext(fastCtx, "tcp", cached.addr)
		cancel()
		if err == nil {
			return conn, nil
		}
		r.mu.Lock()
		delete(r.healthyAddr, target)
		r.mu.Unlock()
	}

	// 解析全部 IPv4 地址并并发竞速，自动跳过黑洞/超时节点
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("DNS lookup failed for %s: %w", host, err)
		}
	}

	type dialResult struct {
		conn net.Conn
		addr string
		err  error
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()
	results := make(chan dialResult, len(ips))

	for _, ip := range ips {
		addr := net.JoinHostPort(ip.String(), port)
		go func(a string) {
			conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(raceCtx, "tcp", a)
			results <- dialResult{conn: conn, addr: a, err: err}
		}(addr)
	}

	var firstErr error
	var winner net.Conn
	for i := 0; i < len(ips); i++ {
		res := <-results
		if res.err == nil && winner == nil {
			winner = res.conn
			cancelRace()
			r.mu.Lock()
			r.healthyAddr[target] = cachedHealthyIP{
				addr:      res.addr,
				expiresAt: time.Now().Add(5 * time.Minute),
			}
			r.mu.Unlock()
		} else if res.conn != nil {
			_ = res.conn.Close()
		} else if firstErr == nil {
			firstErr = res.err
		}
	}
	if winner != nil {
		return winner, nil
	}
	return nil, firstErr
}
