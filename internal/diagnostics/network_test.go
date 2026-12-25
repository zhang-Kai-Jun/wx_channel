package diagnostics

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/src/netdiag"
)

func TestNetworkLogFiltersAndRedacts(t *testing.T) {
	var lines []string
	stop := StartNetworkLog(func(line string) { lines = append(lines, line) })
	for _, err := range []error{nil, net.ErrClosed, context.Canceled} {
		netdiag.Begin("http", "channels.weixin.qq.com", netdiag.Headers).Finish(200, err)
	}
	netdiag.Observe("win_connect", "", netdiag.Driver, time.Now(), 200*time.Millisecond, nil)
	netdiag.Observe("win_connect", "", netdiag.Driver, time.Now().Add(-time.Second), 200*time.Millisecond, nil)

	trace := netdiag.Begin("http", "CHANNELS.WEIXIN.QQ.COM:443", netdiag.DNS)
	trace.Attempts = 2
	trace.FailedAttempt(&net.DNSError{Name: "secret", IsTimeout: true})
	trace.Next(netdiag.TCP)
	trace.Finish(200, nil)
	local := netdiag.Begin("local", "[::1]:2025", netdiag.Handler)
	local.Path = "/__wx_channels_api/action/secret"
	local.Finish(503, nil)
	netdiag.Begin("http", "secret.invalid", netdiag.TLS).Finish(0, errors.New("secret?token=secret"))
	netdiag.Begin("http", "192.0.2.1", netdiag.TCP).Finish(0, syscall.ECONNREFUSED)
	stop()
	want := []string{
		"stage=driver reason=slow",
		"target=channels.weixin.qq.com stage=dns reason=recovered_timeout status=200",
		"target=local/__wx_channels_api/action stage=handler reason=http_error status=503",
		"target=other stage=tls reason=failed",
		"target=other stage=tcp reason=refused",
	}
	if len(lines) != len(want) {
		t.Fatalf("unexpected events: %v", lines)
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, "[SunnyNet][network] os="+runtime.GOOS+" ") || !strings.Contains(line, want[i]) || strings.Contains(line, "secret") || strings.Contains(line, "192.0.2.1") {
			t.Errorf("event %d: %s", i, line)
		}
	}
	if !strings.Contains(lines[1], "attempts=2") || !strings.Contains(lines[1], "dns_ms=") {
		t.Fatal(lines[1])
	}
}

func TestNetworkLogBackpressure(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	count := 0
	dropped := false
	stop := StartNetworkLog(func(line string) {
		count++
		if count == 1 {
			close(started)
			<-release
		}
		if strings.Contains(line, " dropped=") {
			dropped = true
		}
	})
	send := func() { netdiag.Begin("http", "", netdiag.TCP).Finish(0, context.DeadlineExceeded) }
	send()
	<-started
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			send()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("network callback blocked on writer")
	}
	close(release)
	<-done
	stop()
	if !dropped || count >= 1001 {
		t.Fatalf("missing queue overflow count, wrote %d events", count)
	}
}
