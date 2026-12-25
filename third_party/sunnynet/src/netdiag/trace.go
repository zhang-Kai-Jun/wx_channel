// Package netdiag 只上报网络异常和慢请求，正常请求不产生日志。
package netdiag

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type Stage int

const (
	Handler Stage = iota
	DNS
	TCP
	Proxy
	TLS
	Write
	Headers
	Body
	Accept
	Dispatch
	Read
	Driver
	Fetch
	Idle
	stageCount
)

func (s Stage) String() string {
	return [...]string{"handler", "dns", "tcp", "proxy", "tls", "write", "headers", "body", "accept", "dispatch", "read", "driver", "fetch", "idle"}[s]
}

// Host 和 Path 仅供宿主分类，不能直接写入日志。错误只保留类型。
type Event struct {
	Kind, Host, Path string
	Started          time.Time
	Elapsed          time.Duration
	Times            [stageCount]time.Duration
	Stage            Stage
	Reason           string
	Status, Attempts int
	Active           int64
	Reused           bool
}

var active int64
var sink struct {
	sync.RWMutex
	report func(Event)
}

// SetReporter 在服务启动和退出时调用。回调必须非阻塞。
func SetReporter(report func(Event)) {
	sink.Lock()
	sink.report = report
	sink.Unlock()
}

func ConnectionOpened() { atomic.AddInt64(&active, 1) }
func ConnectionClosed() { atomic.AddInt64(&active, -1) }

type Trace struct {
	Event
	since   time.Time
	Limit   time.Duration
	failed  Stage
	failure string
}

func Begin(kind, host string, stage Stage) *Trace {
	now := time.Now()
	return &Trace{Event: Event{Kind: kind, Host: host, Stage: stage, Started: now}, since: now, Limit: 2 * time.Second}
}

// Next 累加同一请求多次尝试的阶段耗时。
func (t *Trace) Next(stage Stage) {
	if t == nil {
		return
	}
	now := time.Now()
	t.Times[t.Stage] += now.Sub(t.since)
	t.Stage, t.since = stage, now
}

func (t *Trace) FailedAttempt(err error) {
	if t != nil && err != nil {
		t.failed, t.failure = t.Stage, reason(err)
	}
}

func (t *Trace) Finish(status int, err error) {
	if t == nil || errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
		return
	}
	t.Next(t.Stage)
	t.Elapsed = t.since.Sub(t.Started)
	t.Status = status
	switch {
	case err != nil:
		t.Reason = reason(err)
	case status >= 400:
		t.Reason = "http_error"
		if t.Stage == Write && t.Attempts == 0 {
			t.Stage = Handler
		}
	case t.failure != "":
		t.Reason = "recovered_" + t.failure
		t.Stage = t.failed
	case t.Elapsed >= t.Limit:
		t.Reason = "slow"
		for stage, d := range t.Times {
			if d > t.Times[t.Stage] {
				t.Stage = Stage(stage)
			}
		}
	default:
		return
	}
	t.Active = atomic.LoadInt64(&active)
	sink.RLock()
	defer sink.RUnlock()
	if sink.report != nil {
		sink.report(t.Event)
	}
}

// Observe 记录单个阶段，跳过正常回调，避免在驱动热路径上构造请求跟踪对象。
func Observe(kind, host string, stage Stage, started time.Time, limit time.Duration, err error) {
	if err == nil && time.Since(started) < limit {
		return
	}
	t := Begin(kind, host, stage)
	t.Started, t.since, t.Limit = started, started, limit
	t.Finish(0, err)
}

func reason(err error) string {
	var n net.Error
	var dns *net.DNSError
	var badRecord tls.RecordHeaderError
	var errno syscall.Errno
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout():
		return "timeout"
	case errors.As(err, &dns):
		if dns.IsNotFound {
			return "dns_not_found"
		}
		return "dns_failed"
	case errors.As(err, &badRecord):
		return "invalid_tls_record"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, syscall.EPIPE):
		return "broken_pipe"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return "address_unavailable"
	case errors.Is(err, syscall.EMFILE):
		return "too_many_files"
	case errors.Is(err, syscall.ENOBUFS):
		return "no_buffers"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH):
		return "unreachable"
	case errors.As(err, &errno):
		// Windows 的 Winsock 错误码和 Go 的 POSIX 兼容常量取值不同。
		if runtime.GOOS == "windows" {
			switch errno {
			case 10024:
				return "too_many_files"
			case 10049:
				return "address_unavailable"
			case 10051, 10065:
				return "unreachable"
			case 10053:
				return "aborted"
			case 10054:
				return "reset"
			case 10055:
				return "no_buffers"
			case 10060:
				return "timeout"
			case 10061:
				return "refused"
			}
		}
		return "errno_" + strconv.FormatUint(uint64(errno), 10)
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	default:
		return "failed"
	}
}
