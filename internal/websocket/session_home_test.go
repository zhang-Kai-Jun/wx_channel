package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	json "github.com/json-iterator/go"
)

// 使用真实连接核对 reset，避免仅检查选择器而漏掉 Close 对首页桥的影响。
func sessionSocket(t *testing.T, h *Hub, href string, ready bool, work string, active int) *Client {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		accepted <- conn
	}))
	ctx, cancel := context.WithCancel(context.Background())
	peer, _, err := websocket.Dial(ctx, server.URL, nil)
	if err != nil {
		server.Close()
		cancel()
		t.Fatal(err)
	}
	conn := <-accepted
	t.Cleanup(func() { cancel(); peer.CloseNow(); conn.CloseNow(); server.Close() })
	go func() {
		for {
			if _, _, err := peer.Read(ctx); err != nil {
				return
			}
		}
	}()
	client := NewClient(conn, h)
	u, err := url.Parse(href)
	if err != nil {
		t.Fatal(err)
	}
	client.UpdateState(ClientStateBody{PageInstanceID: "reset-test", PagePath: u.Path, Href: href, WorkID: work, APIReady: ready, Methods: map[string]bool{"finderUserPage": true}})
	atomic.StoreInt32(&client.activeRequests, int32(active))
	h.clients[client] = true
	return client
}

func TestResetSessionRetainsOnlyIdleMacHomeBridge(t *testing.T) {
	for _, tc := range []struct {
		name, href, work string
		ready            bool
		active           int
		keepMac          bool
	}{
		{"web-home", "https://channels.weixin.qq.com/web/pages/home", "", true, 0, true},
		{"lite-home", "https://liteapp.weixin.qq.com/a/finder/app/pages/lite/home?context_id=test", "", true, 0, true},
		{"profile", "https://channels.weixin.qq.com/web/pages/profile?username=test", "", true, 0, false},
		{"feed", "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1", "", true, 0, false},
		{"home-work", "https://channels.weixin.qq.com/web/pages/home", "old-work", true, 0, false},
		{"home-busy", "https://channels.weixin.qq.com/web/pages/home", "", true, 1, false},
		{"home-not-ready", "https://channels.weixin.qq.com/web/pages/home", "", false, 0, false},
		{"foreign-home", "https://example.com/web/pages/home", "", true, 0, false},
		{"home-port", "https://channels.weixin.qq.com:8443/web/pages/home", "", true, 0, false},
		{"home-http", "http://channels.weixin.qq.com/web/pages/home", "", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHub(nil)
			client := sessionSocket(t, h, tc.href, tc.ready, tc.work, tc.active)
			h.lastClient = client
			h.ResetSession()
			client.mu.Lock()
			closed := client.closed
			client.mu.Unlock()
			keep := runtime.GOOS == "darwin" && tc.keepMac
			if closed == keep {
				t.Fatalf("reset closed=%v; expected preserve=%v on %s", closed, keep, runtime.GOOS)
			}
			if h.lastClient != nil {
				t.Fatal("旧任务导航引用必须清除")
			}
			if keep {
				if selected, err := h.macNavigationClient(); err != nil || selected != client {
					t.Fatalf("保留首页应能继续开窗: %v", err)
				}
			}
		})
	}
}

func TestMacHomeResetKeepsConfirmedCommentReceipt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac 首页桥场景")
	}
	h := NewHub(nil)
	sessionSocket(t, h, "https://channels.weixin.qq.com/web/pages/home", true, "", 0)
	id := commentTestID()
	body := DOMActionBody{Action: "do_comment", Content: "fixture"}
	var submits atomic.Int32
	submit := func() (json.RawMessage, error) { submits.Add(1); return json.RawMessage(`{"success":true}`), nil }
	if err := h.startCommentOperation(id, body, submit); err != nil {
		t.Fatal(err)
	}
	awaitComment(t, h, id)
	h.ResetSession()
	if err := h.startCommentOperation(id, body, submit); err != nil {
		t.Fatal(err)
	}
	awaitComment(t, h, id)
	if submits.Load() != 1 {
		t.Fatal("重置不能使已确认的评论再次派发")
	}
}
