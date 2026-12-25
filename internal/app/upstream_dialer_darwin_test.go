package app

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/src/netdiag"
)

func TestMacRelayIdleAndHalfClose(t *testing.T) {
	events := make(chan netdiag.Event, 8)
	netdiag.SetReporter(func(e netdiag.Event) { events <- e })
	defer netdiag.SetReporter(nil)
	for _, active := range []bool{false, true} {
		client, downstream := net.Pipe()
		server, upstream := net.Pipe()
		defer client.Close()
		defer server.Close()
		// net.Pipe 连零字节写入也要等对端读取。消费 bufio.Reader 的初始空写，
		// 避免上行协程卡在测试管道里，无法收到 client.Close() 的 EOF。
		go io.Copy(io.Discard, server)
		_ = client.SetDeadline(time.Now().Add(4 * time.Second))
		_ = server.SetDeadline(time.Now().Add(4 * time.Second))
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer downstream.Close()
			defer upstream.Close()
			relayTunnel(downstream, upstream, bufio.NewReader(downstream), "channels.weixin.qq.com:443", 350*time.Millisecond, 80*time.Millisecond)
		}()
		if active {
			// 单向下载超过空闲期限仍应继续。
			go func() {
				for i := 0; i < 6; i++ {
					if _, err := server.Write([]byte("a")); err != nil {
						return
					}
					time.Sleep(100 * time.Millisecond)
				}
			}()
			var data [6]byte
			if _, err := io.ReadFull(client, data[:]); err != nil || string(data[:]) != "aaaaaa" {
				t.Fatal("active stream interrupted", err)
			}
			_ = client.Close()
		}
		select {
		case <-done:
		case <-time.After(1500 * time.Millisecond):
			t.Fatal("relay stuck on silent peer")
		}
		if !active {
			select {
			case e := <-events:
				if e.Stage != netdiag.Idle || e.Reason != "timeout" || e.Times[netdiag.Idle] < 350*time.Millisecond {
					t.Fatal(e)
				}
			default:
				t.Fatal("missing idle timeout")
			}
		}
		if len(events) != 0 {
			t.Fatal("unexpected transfer log", <-events)
		}
	}
}

func TestMacRelayForwardsBufferedTLSAndStops(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, downstream := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(4 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &macUpstreamRelay{}
	done := make(chan struct{})
	go func() { defer close(done); r.handleConn(ctx, downstream) }()
	target := l.Addr().String()
	if _, err := io.WriteString(client, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\nhello"); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(client).ReadString('\n')
	if err != nil || !strings.Contains(status, "200") {
		t.Fatal(status, err)
	}
	_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var b [5]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil || string(b[:]) != "hello" {
		t.Fatal("lost buffered data", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown left tunnel open")
	}
}

func TestMacRelayHTTP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })}
	go srv.Serve(l)
	defer srv.Close()
	client, downstream := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	go (&macUpstreamRelay{}).handleConn(context.Background(), downstream)
	target := l.Addr().String()
	_, _ = io.WriteString(client, "GET http://"+target+"/ HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	result, err := io.ReadAll(client)
	if err != nil || !strings.HasSuffix(string(result), "ok") {
		t.Fatal("HTTP relay failed", err)
	}
}

func TestMacRelayRefusedConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := l.Addr().String()
	l.Close()
	events := make(chan netdiag.Event, 2)
	netdiag.SetReporter(func(e netdiag.Event) { events <- e })
	defer netdiag.SetReporter(nil)
	client, downstream := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	go (&macUpstreamRelay{}).handleConn(context.Background(), downstream)
	_, _ = io.WriteString(client, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	reply, err := io.ReadAll(client)
	if err != nil || !strings.Contains(string(reply), "502") {
		t.Fatal("expected 502", err)
	}
	select {
	case e := <-events:
		if e.Kind != "mac_relay" || e.Stage != netdiag.TCP || e.Reason != "refused" || e.Status != 502 {
			t.Fatal(e)
		}
	default:
		t.Fatal("missing relay error")
	}
}
