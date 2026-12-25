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

	"github.com/qtgolang/SunnyNet/src/netdiag"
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
		netdiag.Begin("mac_listen", "localhost", netdiag.Accept).Finish(0, err)
		return "", func() {}
	}
	relay := &macUpstreamRelay{
		ln:          ln,
		proxyURL:    "http://" + ln.Addr().String(),
		healthyAddr: make(map[string]cachedHealthyIP),
	}
	ctx, stop := context.WithCancel(context.Background())
	go relay.serve(ctx)
	return relay.proxyURL, func() {
		stop()
		_ = ln.Close()
	}
}

func (r *macUpstreamRelay) serve(ctx context.Context) {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			netdiag.Begin("mac_listen", "localhost", netdiag.Accept).Finish(0, err)
			return
		}
		go r.handleConn(ctx, conn)
	}
}

func (r *macUpstreamRelay) handleConn(ctx context.Context, client net.Conn) {
	defer client.Close()
	stopClient := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopClient()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(client)
	started := time.Now()
	req, err := http.ReadRequest(br)
	if err != nil {
		if err != io.EOF {
			netdiag.Observe("mac_read", "localhost", netdiag.Headers, started, 2*time.Second, err)
		}
		return
	}

	tunnel := strings.EqualFold(req.Method, http.MethodConnect)
	target := req.Host
	if target == "" {
		target = req.URL.Host
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		port := "80"
		if tunnel {
			port = "443"
		}
		target = net.JoinHostPort(strings.Trim(target, "[]"), port)
	}
	dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	trace := netdiag.Begin("mac_relay", target, netdiag.TCP)
	upstream, err := r.dialFastest(dialCtx, target, trace)
	cancel()
	if err != nil {
		trace.Finish(http.StatusBadGateway, err)
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer upstream.Close()
	stopUpstream := context.AfterFunc(ctx, func() { _ = upstream.Close() })
	defer stopUpstream()

	trace.Next(netdiag.Write)
	if tunnel {
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			trace.Finish(0, err)
			return
		}
		trace.Finish(http.StatusOK, nil)
		_ = client.SetDeadline(time.Time{})
		// br 中可能已有 TLS 握手字节，继续从同一个 reader 读取。
		relayTunnel(client, upstream, br, target, 90*time.Second, 2*time.Second)
		return
	}

	// 普通 HTTP 每个连接只转发一次请求。
	req.Close = true
	_ = upstream.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := req.Write(upstream); err != nil {
		trace.Finish(0, err)
		return
	}
	trace.Finish(0, nil)
	_ = client.SetDeadline(time.Time{})
	idle := time.AfterFunc(90*time.Second, func() {
		netdiag.Observe("mac_http", target, netdiag.Idle, time.Now().Add(-90*time.Second), 0, context.DeadlineExceeded)
		_ = upstream.Close()
		_ = client.Close()
	})
	defer idle.Stop()
	started = time.Now()
	if _, err := io.Copy(relayWriter{client, idle, 90 * time.Second}, upstream); err != nil {
		netdiag.Observe("mac_http", target, netdiag.Body, started, 0, err)
	}
}

// 两个方向共享空闲计时，持续传输的长视频不受建连超时限制。
type relayWriter struct {
	dst   io.Writer
	timer *time.Timer
	idle  time.Duration
}

func (w relayWriter) Write(b []byte) (int, error) {
	n, err := w.dst.Write(b)
	if n > 0 {
		w.timer.Reset(w.idle)
	}
	return n, err
}

func relayTunnel(client, upstream net.Conn, br *bufio.Reader, target string, idle, drain time.Duration) {
	started := time.Now()
	closeBoth := func() {
		_ = client.Close()
		_ = upstream.Close()
	}
	timer := time.AfterFunc(idle, func() {
		netdiag.Observe("mac_tunnel", target, netdiag.Idle, time.Now().Add(-idle), 0, context.DeadlineExceeded)
		closeBoth()
	})
	defer timer.Stop()
	done := make(chan error, 2)
	copyTo := func(dst net.Conn, src io.Reader) {
		_, err := io.Copy(relayWriter{dst, timer, idle}, src)
		if tcp, ok := dst.(*net.TCPConn); ok && err == nil {
			err = tcp.CloseWrite()
		}
		done <- err
	}
	go copyTo(upstream, br)
	go copyTo(client, upstream)
	if err := <-done; err != nil {
		netdiag.Observe("mac_tunnel", target, netdiag.Body, started, 0, err)
		closeBoth()
	} else {
		// 一侧正常结束时保留短暂的反向收尾时间，避免永久等待失联对端。
		stop := time.AfterFunc(drain, closeBoth)
		defer stop.Stop()
	}
	<-done
}

func (r *macUpstreamRelay) dialFastest(ctx context.Context, target string, trace *netdiag.Trace) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		trace.Attempts++
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	}

	// 优先尝试最近验证过的健康 IP（1.5 秒快速路径）
	r.mu.RLock()
	cached, ok := r.healthyAddr[target]
	r.mu.RUnlock()
	if ok && time.Now().Before(cached.expiresAt) {
		trace.Attempts++
		fastCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		conn, err := (&net.Dialer{}).DialContext(fastCtx, "tcp", cached.addr)
		cancel()
		if err == nil {
			return conn, nil
		}
		trace.FailedAttempt(err)
		r.mu.Lock()
		delete(r.healthyAddr, target)
		r.mu.Unlock()
	}

	// 解析全部 IPv4 地址并并发竞速，自动跳过黑洞/超时节点
	trace.Next(netdiag.DNS)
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

	trace.Next(netdiag.TCP)
	trace.Attempts++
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
