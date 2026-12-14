package websocket

import (
	"errors"
	"time"

	json "github.com/json-iterator/go"
)

// CallManualOpenLink is isolated from task navigation and its load balancer.
func (h *Hub) CallManualOpenLink(url string, timeout time.Duration) (json.RawMessage, error) {
	return h.callManualOpenLink("open_link", url, timeout)
}

// CallMacOpenLink 通过微信原生桥接（openUrlWithExtraWebview）在 Mac 端打开传入的目标链接。
func (h *Hub) CallMacOpenLink(url string, timeout time.Duration) (json.RawMessage, error) {
	return h.callManualOpenLink("open_mac_link", url, timeout)
}

func (h *Hub) callManualOpenLink(action, url string, timeout time.Duration) (json.RawMessage, error) {
	client, err := h.manualNavigationClient()
	if err != nil {
		return nil, err
	}
	return h.callAPIOnClient(client, domActionKey, DOMActionBody{
		Action: action, Target: "page", URL: url,
	}, timeout)
}

// CallMacCloseCurrent 优先向最新的 feed 详情页（或最新注册的非首页弹窗）发送 close_mac_current。
func (h *Hub) CallMacCloseCurrent(timeout time.Duration) (json.RawMessage, error) {
	client, err := h.macCloseTargetClient()
	if err != nil {
		return nil, err
	}
	return h.callAPIOnClient(client, domActionKey, DOMActionBody{
		Action: "close_mac_current", Target: "page",
	}, timeout)
}

func (h *Hub) macCloseTargetClient() (*Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var latestFeed *Client
	var latestNonHome *Client
	for client := range h.clients {
		client.mu.Lock()
		closed := client.closed
		pagePath := client.pagePath
		client.mu.Unlock()
		if closed || !client.SupportsKey(domActionKey) {
			continue
		}
		isFeed := pagePathMatches(pagePath, feedPagePath)
		if isFeed && (latestFeed == nil || client.registeredSequence > latestFeed.registeredSequence) {
			latestFeed = client
		}
		isHome := pagePathMatches(pagePath, "/web/pages/home")
		if !isHome && (latestNonHome == nil || client.registeredSequence > latestNonHome.registeredSequence) {
			latestNonHome = client
		}
	}
	if latestFeed != nil {
		return latestFeed, nil
	}
	if latestNonHome != nil {
		return latestNonHome, nil
	}
	return nil, errors.New("no popup client to close")
}

func (h *Hub) manualNavigationClient() (*Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	// Older pages may remain connected after navigation. Only manual opens use registration order.
	var latest *Client
	for client := range h.clients {
		client.mu.Lock()
		closed := client.closed
		client.mu.Unlock()
		if !closed && (latest == nil || client.registeredSequence > latest.registeredSequence) {
			latest = client
		}
	}
	// A loading latest page must not send the command back to an older page.
	if latest == nil || !latest.SupportsKey(domActionKey) {
		return nil, errors.New("manual navigation page is not ready")
	}
	return latest, nil
}
