package websocket

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/coder/websocket"
	json "github.com/json-iterator/go"
)

func TestMacEntryIgnoresHiddenStaleProfilesAndRealWorks(t *testing.T) {
	h := NewHub(nil)
	home := navigationClient(h, "/a/finder/app/pages/lite/home", 1, 0)
	home.visible = true
	hidden := navigationClient(h, feedPagePath, 5, 0)
	hidden.href = "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1"
	stale := navigationClient(h, feedPagePath, 6, 0)
	stale.visible, stale.href, stale.lastSeen = true, hidden.href, time.Now().Add(-41*time.Second)
	work := navigationClient(h, feedPagePath, 7, 0)
	work.visible, work.href, work.workID = true, hidden.href, "old-work"
	profile := navigationClient(h, profilePagePath, 8, 0)
	profile.visible = true
	for _, c := range []*Client{home, hidden, stale, work, profile} {
		h.clients[c] = true
	}
	selected, err := h.macNavigationClient()
	if err != nil || selected != home {
		t.Fatalf("wrong entry: %p %v", selected, err)
	}
	blank := navigationClient(h, feedPagePath, 2, 0)
	blank.visible, blank.href = true, hidden.href
	blank.href += "&exportkey=synthetic%2Bkey&pass_ticket=synthetic%2Fticket"
	h.clients[blank] = true
	selected, err = h.macNavigationClient()
	if err != nil || selected != blank {
		t.Fatal("visible blank Web entry should be preferred")
	}
	blank.apiReady = false
	selected, err = h.macNavigationClient()
	if err != nil || selected != home {
		t.Fatal("closing entry must not be chosen")
	}
}

func TestMacBlankEntryRejectsWorkAndForeignURLs(t *testing.T) {
	for _, href := range []string{
		"https://channels.weixin.qq.com/web/pages/feed?exportkey=old",
		"https://channels.weixin.qq.com/web/pages/feed?oid=old",
		"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&exportkey=synthetic&oid=old",
		"https://example.com/web/pages/feed",
		"https://channels.weixin.qq.com:1234/web/pages/feed",
		"http://channels.weixin.qq.com/web/pages/feed",
	} {
		if isMacBlankEntry(href) {
			t.Fatalf("not a blank entry: %s", href)
		}
	}
	if !isMacBlankEntry("https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&wx_header=0") {
		t.Fatal("valid blank entry rejected")
	}
	if !isMacBlankEntry("https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&wx_header=0&exportkey=synthetic%2Bkey&pass_ticket=synthetic%2Fticket") {
		t.Fatal("WeChat-added authentication parameters must not turn the blank entry into a work")
	}
}

func TestMacBackgroundHomeCanOpenNewWindowButHiddenWorkCannot(t *testing.T) {
	h := NewHub(nil)
	home := navigationClient(h, "/a/finder/app/pages/lite/home", 1, 0)
	home.visible = false
	h.clients[home] = true
	selected, err := h.macNavigationClient()
	if err != nil || selected != home {
		t.Fatal("fresh background home bridge must be available for a new native window", err)
	}
	delete(h.clients, home)
	work := navigationClient(h, feedPagePath, 2, 0)
	work.visible, work.workID = false, "old-work"
	h.clients[work] = true
	if _, err := h.macNavigationClient(); err == nil {
		t.Fatal("hidden works must not become navigation entries")
	}
}

func TestMacCloseHiddenOrRetiredPageIsNotExit(t *testing.T) {
	for _, ready := range []bool{true, false} {
		h := NewHub(nil)
		c := navigationClient(h, feedPagePath, 1, 0)
		c.apiReady, c.visible, c.workID = ready, false, "old-work"
		h.clients[c] = true
		if err := h.waitMacPageExit(c.Status(), time.Now().Add(50*time.Millisecond), 10*time.Millisecond); err == nil {
			t.Fatal("hidden or retired live page was treated as closed")
		}
	}
}

func TestMacCloseDetectsReconnectWithSameWork(t *testing.T) {
	h := NewHub(nil)
	old := navigationClient(h, feedPagePath, 1, 0)
	old.workID = "old-work"
	go func() {
		time.Sleep(25 * time.Millisecond)
		replacement := navigationClient(h, feedPagePath, 2, 0)
		replacement.workID = old.workID
		h.mu.Lock()
		h.clients[replacement] = true
		h.mu.Unlock()
	}()
	if err := h.waitMacPageExit(old.Status(), time.Now().Add(100*time.Millisecond), 60*time.Millisecond); err == nil {
		t.Fatal("new instance of old work must invalidate the quiet period")
	}
}

func TestMacCloseRejectsFailedNativeReply(t *testing.T) {
	h := NewHub(nil)
	c := navigationClient(h, feedPagePath, 1, 0)
	h.clients[c] = true
	err := navigationReply(t, h, c, "close_mac_current", `{"success":false}`, func() error {
		_, err := h.CallMacCloseCurrent(time.Second)
		return err
	})
	if err == nil {
		t.Fatal("rejected native close must not succeed")
	}
}

func TestMacCloseConfirmsAbsenceWithoutRequiringHomeToExit(t *testing.T) {
	h := NewHub(nil)
	old := navigationClient(h, feedPagePath, 1, 0)
	old.workID = "old-work"
	home := navigationClient(h, "/web/pages/home", 2, 0)
	h.clients[home] = true
	if err := h.waitMacPageExit(old.Status(), time.Now().Add(time.Second), 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestMacCloseVisibleWorkWinsOverHiddenReconnect(t *testing.T) {
	h := NewHub(nil)
	visible := navigationClient(h, feedPagePath, 1, 0)
	visible.visible, visible.workID = true, "current-work"
	hidden := navigationClient(h, feedPagePath, 99, 0)
	hidden.visible, hidden.workID = false, "old-work"
	h.clients[visible], h.clients[hidden] = true, true
	selected, err := h.macCloseTargetClient()
	if err != nil || selected != visible {
		t.Fatal("hidden reconnect must not steal close from the current work")
	}
}

func TestMacCloseEvidenceOnlyAcceptsPageHide(t *testing.T) {
	for _, tc := range []struct {
		err      error
		expected bool
	}{
		{websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "Mac page closed"}, true},
		{fmt.Errorf("wrapped: %w", websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "Mac page closed"}), true},
		{websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "Page unloading"}, false},
		{websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: ""}, false},
		{errors.New("network disconnected"), false},
	} {
		c := NewClient(nil, NewHub(nil))
		c.recordMacPageClose(tc.err)
		if c.macPageClosed != tc.expected {
			t.Fatalf("wrong unload evidence for %v", tc.err)
		}
	}
}

func TestMacLegacyErrorRecoveryTargetsOriginalConnection(t *testing.T) {
	h := NewHub(nil)
	c := navigationClient(h, "/web/pages/error", 1, 0)
	c.href = "https://channels.weixin.qq.com/web/pages/error"
	home := navigationClient(h, "/a/finder/app/pages/lite/home", 2, 0)
	h.clients[c], h.clients[home] = true, true
	before := c.Status()
	c.apiReady = false
	done := make(chan error, 1)
	go func() { done <- h.recoverLegacyMacError(c, before, time.Now().Add(time.Second)) }()
	select {
	case <-c.send:
		t.Fatal("navigation before the failed native close restored readiness")
	case <-time.After(50 * time.Millisecond):
	}
	c.UpdateState(ClientStateBody{PageInstanceID: before.PageInstanceID, PagePath: before.PagePath, Href: before.Href, APIReady: true, Methods: before.Methods})
	select {
	case <-home.send:
		t.Fatal("must not navigate the newer home bridge")
	case data := <-c.send:
		var msg WSMessage
		var req APICallRequest
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Fatal(err)
		}
		body := req.Body.(map[string]any)
		if body["action"] != "open_link" || body["url"] != "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1" || body["page_instance_id"] != before.PageInstanceID {
			t.Fatalf("unexpected fallback: %+v", body)
		}
		h.SubmitResponse(APICallResponse{ID: req.ID, Data: json.RawMessage(`{"success":true}`)})
	case <-time.After(2 * time.Second):
		t.Fatal("no recovery sent to original error page")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if c.macPageClosed {
		t.Fatal("navigation acknowledgement is not evidence of pagehide")
	}
}

func TestMacLegacyErrorRecoveryRejectsUnrelatedPages(t *testing.T) {
	page := ClientStatus{PagePath: "/web/pages/error", PageInstanceID: "stuck", Href: "https://channels.weixin.qq.com/web/pages/error"}
	if !isMacErrorPage(page) {
		t.Fatal("missing official error page")
	}
	for _, change := range []func(*ClientStatus){
		func(p *ClientStatus) { p.Href = "https://example.com/web/pages/error" },
		func(p *ClientStatus) { p.Href = "http://channels.weixin.qq.com/web/pages/error" },
		func(p *ClientStatus) { p.Href = "https://channels.weixin.qq.com/web/pages/profile" },
		func(p *ClientStatus) { p.PagePath = "/web/pages/home" },
		func(p *ClientStatus) { p.PageInstanceID = "" },
		func(p *ClientStatus) { p.WorkID = "work" },
		func(p *ClientStatus) { p.ActiveRequests = 1 },
	} {
		other := page
		change(&other)
		if isMacErrorPage(other) {
			t.Fatalf("unsafe recovery candidate: %+v", other)
		}
	}
}

func TestMacLegacyErrorRecoveryStopsOnIdentityChangeOrDisconnect(t *testing.T) {
	for _, change := range []func(*Client){
		func(c *Client) { c.pageInstanceID = "new" },
		func(c *Client) { c.href += "?changed" },
		func(c *Client) { c.cancel() },
		func(c *Client) { c.workID = "work" },
		func(c *Client) { c.IncrementActiveRequests() },
	} {
		h := NewHub(nil)
		c := navigationClient(h, "/web/pages/error", 1, 0)
		c.href = "https://channels.weixin.qq.com/web/pages/error"
		h.clients[c] = true
		before := c.Status()
		c.apiReady = false
		change(c)
		if err := h.recoverLegacyMacError(c, before, time.Now().Add(200*time.Millisecond)); err != nil || len(c.send) != 0 {
			t.Fatalf("unexpected fallback: %v", err)
		}
	}
}
