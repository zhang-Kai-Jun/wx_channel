package GoWinHttp

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/src/netdiag"
)

func TestDNSWaitDoesNotHoldCacheLock(t *testing.T) {
	started := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	done := make(chan error, 1)
	go func() {
		_, err := resolveAddress(ctx, "stall.invalid.:443", resolver)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("lookup did not start")
	}
	if !dnsLock.TryLock() {
		t.Fatal("DNS lookup blocked unrelated cache access")
	}
	dnsLock.Unlock()
	if got := IpDns("127.0.0.1:2025"); got != "127.0.0.1:2025" {
		t.Fatal(got)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancelled lookup")
		}
	case <-time.After(time.Second):
		t.Fatal("DNS did not stop")
	}
}

func TestHandshakeFailuresCloseEveryAttempt(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	closed := make(chan error, 3)
	go func() {
		for i := 0; i < 3; i++ {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				// 收完 ClientHello，避免有未读字节导致 TCP RST。
				var header [5]byte
				if _, err := io.ReadFull(c, header[:]); err != nil {
					closed <- err
					return
				}
				_, _ = io.CopyN(io.Discard, c, int64(header[3])*256+int64(header[4]))
				_, _ = c.Write([]byte("BADTLS"))
				_, err := io.Copy(io.Discard, c)
				closed <- err
			}(conn)
		}
	}()
	req, _ := http.NewRequest("GET", "https://"+ln.Addr().String(), nil)
	w := NewGoWinHttp()
	w.Trace = netdiag.Begin("http", req.URL.Hostname(), netdiag.Handler)
	_, err = w.Do(req)
	if err == nil {
		t.Fatal("expected handshake failure")
	}
	w.Trace.Finish(0, err)
	if w.Trace.Attempts != 3 || w.Trace.Stage != netdiag.TLS || w.Trace.Reason != "invalid_tls_record" {
		t.Fatalf("attempts=%d stage=%s reason=%s", w.Trace.Attempts, w.Trace.Stage, w.Trace.Reason)
	}
	for i := 0; i < 3; i++ {
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal("failed attempt left open", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("unreleased connection or missing retry")
		}
	}
}

func TestConnectBudgetCoversSilentPeer(t *testing.T) {
	for _, mode := range []string{"tls", "connect", "socks5"} {
		t.Run(mode, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			peer := make(chan int64, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				n, _ := io.Copy(io.Discard, c)
				peer <- n
			}()
			w := NewGoWinHttp().SetOutTime(3000, 500, 3000)
			target := ln.Addr().String()
			if mode != "tls" {
				w.SetProxy(&Proxy{Address: target, Timeout: 60000, S5TypeProxy: mode == "socks5"})
				target = "upstream.invalid:443"
			}
			req, _ := http.NewRequest("GET", "https://"+target, nil)
			w.Trace = netdiag.Begin("http", req.URL.Hostname(), netdiag.Handler)
			start := time.Now()
			_, err = w.Do(req)
			if err == nil {
				t.Fatal("silent peer succeeded")
			}
			w.Trace.Finish(0, err)
			wantStage := netdiag.Proxy
			if mode == "tls" {
				wantStage = netdiag.TLS
			}
			if w.Trace.Stage != wantStage || w.Trace.Reason != "timeout" || w.Trace.Times[wantStage] < 300*time.Millisecond {
				t.Fatalf("stage=%s reason=%s elapsed=%s", w.Trace.Stage, w.Trace.Reason, w.Trace.Times[wantStage])
			}
			if d := time.Since(start); d > 1250*time.Millisecond {
				t.Fatal("budget restarted", d)
			}
			select {
			case n := <-peer:
				if n == 0 {
					t.Fatal("missing handshake")
				}
			case <-time.After(time.Second):
				t.Fatal("peer not released")
			}
		})
	}
}

func TestConnectionDeadlineDoesNotCutResponse(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(650 * time.Millisecond)
		_, _ = io.WriteString(w, "alive")
	}))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	// SunnyNet 的请求保留原始 Host 头，Go 的 NewRequest 默认只设置 req.Host。
	req.Header.Set("Host", req.Host)
	w := NewGoWinHttp().SetOutTime(3000, 500, 3000)
	defer w.Shutdown()
	w.Trace = netdiag.Begin("http", req.URL.Hostname(), netdiag.Handler)
	w.Trace.Limit = 500 * time.Millisecond
	resp, err := w.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	w.Trace.Next(netdiag.Body)
	w.Trace.Finish(resp.StatusCode, nil)
	if w.Trace.Reason != "slow" || w.Trace.Stage != netdiag.Headers || w.Trace.Times[netdiag.Headers] < 600*time.Millisecond {
		t.Fatalf("stage=%s reason=%s", w.Trace.Stage, w.Trace.Reason)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "alive" {
		t.Fatal(err, string(body))
	}
}

func TestProxyRefusalIsNotPooled(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }))
	defer proxy.Close()
	request, _ := http.NewRequest("GET", "https://upstream.invalid", nil)
	w := NewGoWinHttp().SetProxyIP(proxy.Listener.Addr().String())
	resp, err := w.Do(request)
	if err != nil || resp.StatusCode != 502 {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	w.Save()
	if w.WinPool != nil || w.PoolName != "" {
		t.Fatal("proxy error returned to pool")
	}
}

func TestPoolDoesNotOverwriteIdleConnections(t *testing.T) {
	pool := &Pool{MAP: make(map[string]map[int]*PoolInfo)}
	for i := 0; i < 4; i++ {
		pool.Put("example", &PoolInfo{})
	}
	for i := 0; i < 4; i++ {
		if c := pool.GET("example"); c == nil || c.Time.IsZero() {
			t.Fatal("missing idle connection", i)
		}
	}
	if pool.GET("example") != nil {
		t.Fatal("duplicate connection")
	}
}
