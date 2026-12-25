package diagnostics

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/qtgolang/SunnyNet/src/netdiag"
	"wx_channel/internal/domainpolicy"
)

// 即使磁盘写入变慢，也不让日志阻塞驱动回调或 2025 的请求。
func StartNetworkLog(write func(string)) func() {
	queue := make(chan netdiag.Event, 256)
	done := make(chan struct{})
	var dropped atomic.Uint64
	go func() {
		defer close(done)
		for event := range queue {
			line := networkLine(event)
			if n := dropped.Swap(0); n > 0 {
				line += fmt.Sprintf(" dropped=%d", n)
			}
			write(line)
		}
	}()
	netdiag.SetReporter(func(e netdiag.Event) {
		// 进入队列前只保留已知目标，杜绝 URL、查询参数、IP 和动态路径外泄。
		e.Host = networkTarget(e.Host, e.Path)
		e.Path = ""
		select {
		case queue <- e:
		default:
			dropped.Add(1)
		}
	})
	return func() {
		netdiag.SetReporter(nil)
		close(queue)
		<-done
	}
}

func networkTarget(host, path string) string {
	host = domainpolicy.NormalizeHost(host)
	if domainpolicy.IsLocalHost(host) {
		if strings.HasPrefix(path, "/__wx_channels_api/action/") {
			return "local/__wx_channels_api/action"
		}
		switch path {
		case "/__wx_channels_api/health", "/__wx_channels_api/reset_session", "/__wx_channels_api/action",
			"/__wx_channels_api/probe", "/__wx_channels_api/response_callback", "/__wx_channels_api/clear_navigating",
			"/__wx_channels_api/matching_result", "/__wx_channels_api/matching_progress", "/__wx_channels_api/matching_callback",
			"/__wx_channels_api/fetch_comments_result", "/__wx_channels_api/fetch_comments_callback",
			"/api/health", "/ws/health":
			return "local" + path
		}
		return "local"
	}
	if domainpolicy.IsTargetHost(host) || host == "liteapp.weixin.qq.com" {
		return host
	}
	return "other"
}

func networkLine(e netdiag.Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[SunnyNet][network] os=%s start=%s kind=%s target=%s stage=%s reason=%s status=%d total_ms=%d attempts=%d reused=%t active=%d",
		runtime.GOOS, e.Started.Format(time.RFC3339Nano), e.Kind, e.Host, e.Stage, e.Reason, e.Status, e.Elapsed.Milliseconds(), e.Attempts, e.Reused, e.Active)
	// 瞬时失败在 Windows 可能小于时钟分辨率，故障阶段仍需显示。
	for i, d := range e.Times {
		if d > 0 || netdiag.Stage(i) == e.Stage {
			fmt.Fprintf(&b, " %s_ms=%d", netdiag.Stage(i), d.Milliseconds())
		}
	}
	return b.String()
}
