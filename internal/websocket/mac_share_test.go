package websocket

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMacShareFollowsPreviewAndPinsWork(t *testing.T) {
	const preview = "/finder-preview/pages/sph"
	const feed = "/a/finder/app/pages/lite/feed"
	for _, tc := range []struct {
		name, id string
		gap      uint64
		want     string
	}{
		{"exact", "Example1", 0, "Example1"}, {"other", "Example2", 0, ""}, {"ambiguous", "Example1", 1, ""}, {"duplicate", "Example1&id=other", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHub(nil)
			home := navigationClient(h, "/a/finder/app/pages/lite/home", 1, 0)
			h.clients[home] = true
			h.clientSequence = 1
			checkNavigationDispatch(t, h, home, "open_mac_link", func() error {
				_, err := h.CallMacOpenLink("https://weixin.qq.com/sph/Example1?from=share", time.Second)
				return err
			})
			add := func(path, link string) *Client {
				h.clientSequence++
				c := navigationClient(h, path, h.clientSequence, 0)
				h.clients[c] = true
				c.UpdateState(ClientStateBody{PagePath: path, Href: link, PageInstanceID: "doc" + path, Visible: true})
				return c
			}
			p := add(preview, "https://channels.weixin.qq.com"+preview+"?id="+tc.id)
			delete(h.clients, p) // 预览可能在两次健康轮询之间消失
			h.clientSequence += tc.gap
			f := add(feed, "https://liteapp.weixin.qq.com"+feed+"?eid=export%2Fvalue&context_id=one")
			check := func(want string) {
				t.Helper()
				for _, s := range h.ClientStatuses() {
					if s.PagePath != feed {
						continue
					}
					data, _ := json.Marshal(s)
					var v struct {
						Share string `json:"short_link_id"`
					}
					if err := json.Unmarshal(data, &v); err != nil || v.Share != want {
						t.Fatalf("short_link_id = %q, want %q", v.Share, want)
					}
					return
				}
				t.Fatal("missing feed")
			}
			check("")
			state := ClientStateBody{PagePath: feed, Href: f.href, PageInstanceID: f.pageInstanceID, WorkID: "correct", Visible: true, APIReady: true}
			f.UpdateState(state)
			check(tc.want)
			check(tc.want)
			state.WorkID = "different"
			f.UpdateState(state)
			check("")
		})
	}
}
