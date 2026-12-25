package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"wx_channel/internal/config"
	"wx_channel/internal/websocket"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	"github.com/qtgolang/SunnyNet/public"
)

func TestBrowserStartupHealth(t *testing.T) {
	h := NewAPIHandler(&config.Config{}, websocket.NewHub(nil))
	check := func(platform, status string, ready bool) {
		t.Helper()
		h.platform = platform
		conn := &SunnyNet.HttpConn{Type: public.HttpSendRequest,
			Request: httptest.NewRequest("GET", "http://127.0.0.1:2025/__wx_channels_api/health", nil)}
		if !h.Handle(conn) || conn.Response == nil || conn.Response.StatusCode != 200 {
			t.Fatal("health endpoint unavailable during startup")
		}
		defer conn.Response.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(conn.Response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["status"] != status || body["hub_ready"] != ready || body["apiReady"] != false || body["clientCount"] != float64(0) {
			t.Fatalf("%s: got %v, want status=%s hub_ready=%t", platform, body, status, ready)
		}
	}
	check("windows", "healthy", true)
	check("darwin", "starting", false)
	// 初始化完成后必须允许打开第一个页面，不能反过来等待页面连接。
	h.MarkBrowserReady()
	check("darwin", "healthy", true)
}
