package websocket

import (
	"errors"
	"fmt"
	"github.com/coder/websocket"
	"testing"
	"time"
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
