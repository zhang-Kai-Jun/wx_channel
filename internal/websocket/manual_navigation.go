package websocket

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	json "github.com/json-iterator/go"
)

// CallManualOpenLink is isolated from task navigation and its load balancer.
func (h *Hub) CallManualOpenLink(url string, timeout time.Duration) (json.RawMessage, error) {
	return h.callManualOpenLink("open_link", url, timeout)
}

// CallMacOpenLink 通过微信原生桥接（openUrlWithExtraWebview）在 Mac 端打开传入的目标链接。
func (h *Hub) CallMacOpenLink(url string, timeout time.Duration) (json.RawMessage, error) {
	client, err := h.macNavigationClient()
	if err != nil {
		return nil, err
	}
	h.beginMacShare(url)
	return h.callAPIOnClient(client, domActionKey, DOMActionBody{
		Action: "open_mac_link", Target: "page", URL: url, PageInstanceID: client.Status().PageInstanceID,
	}, timeout)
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
	deadline := time.Now().Add(timeout)
	client, err := h.macCloseTargetClient()
	if err != nil {
		return nil, err
	}
	before := client.Status()
	if before.PageInstanceID == "" {
		return nil, errors.New("Mac close target has no page instance")
	}
	result, err := h.callAPIOnClient(client, domActionKey, DOMActionBody{
		Action: "close_mac_current", Target: "page", PageInstanceID: before.PageInstanceID,
		WorkID: before.WorkID, URL: before.Href,
	}, time.Until(deadline))
	if err != nil {
		return nil, err
	}
	var reply struct {
		Success       bool `json:"success"`
		ErrorFallback bool `json:"errorFallback"`
	}
	if err := json.Unmarshal(result, &reply); err != nil || !reply.Success {
		return nil, errors.New("Mac close request was not accepted")
	}
	// 升级前已加载的页面不会自动换脚本。只在旧脚本原生关窗失败、恢复就绪时，
	// 通过原连接切走错误文档，不能走按最新连接选页的手动开窗接口。
	if !reply.ErrorFallback && isMacErrorPage(before) {
		if err := h.recoverLegacyMacError(client, before, deadline); err != nil {
			return nil, err
		}
	}
	// 回执不是关闭成功。覆盖旧页约 3 秒的自动重连间隔，隐藏和 apiReady=false 都不算退出。
	if err := h.waitMacPageExit(before, deadline, 3200*time.Millisecond); err != nil {
		return nil, err
	}
	client.mu.Lock()
	unloaded := client.macPageClosed
	client.mu.Unlock()
	if !unloaded {
		return nil, errors.New("Mac close not confirmed: connection lost without pagehide evidence")
	}
	return json.Marshal(map[string]interface{}{"success": true, "closed": true, "message": "旧页面已确认退出"})
}

func isMacErrorPage(page ClientStatus) bool {
	u, err := url.Parse(page.Href)
	return err == nil && u.Scheme == "https" && u.Host == "channels.weixin.qq.com" && u.User == nil &&
		(u.Path == "/web/pages/error" || u.Path == "/web/pages/error/") && page.PagePath == u.Path && page.WorkID == "" &&
		page.PageInstanceID != "" && page.ActiveRequests == 0
}

func (h *Hub) recoverLegacyMacError(client *Client, before ClientStatus, deadline time.Time) error {
	// 旧版先上报 apiReady=false，1.5 秒内未收到 pagehide 才恢复 true。
	// 没有这次状态转换、页面已变化或原连接已断开时，不补发导航。
	if !before.APIReady || client.Status().APIReady {
		return nil
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		select {
		case <-client.ctx.Done():
			return nil
		case <-ticker.C:
		}
		state := client.Status()
		if !isMacErrorPage(state) || state.PageInstanceID != before.PageInstanceID || state.Href != before.Href {
			return nil
		}
		if remaining := time.Until(deadline); state.APIReady && remaining > 0 {
			_, err := h.callAPIOnClient(client, domActionKey, DOMActionBody{
				Action: "open_link", Target: "page", PageInstanceID: before.PageInstanceID,
				URL: "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1",
			}, remaining)
			return err
		}
	}
	return nil
}

func (h *Hub) waitMacPageExit(before ClientStatus, deadline time.Time, quietPeriod time.Duration) error {
	var absentSince time.Time
	for time.Now().Before(deadline) {
		present := false
		h.mu.RLock()
		for client := range h.clients {
			client.mu.Lock()
			closed := client.closed
			client.mu.Unlock()
			if closed {
				continue
			}
			state := client.Status()
			if state.PageInstanceID == before.PageInstanceID ||
				(before.WorkID != "" && pagePathMatches(state.PagePath, feedPagePath) && state.WorkID == before.WorkID) {
				present = true
				break
			}
		}
		h.mu.RUnlock()
		if present {
			absentSince = time.Time{}
		} else if absentSince.IsZero() {
			absentSince = time.Now()
		} else if time.Since(absentSince) >= quietPeriod {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining > 0 {
			time.Sleep(min(25*time.Millisecond, remaining))
		}
	}
	return fmt.Errorf("Mac close not confirmed: old page still alive or reconnected (instance=%s)", before.PageInstanceID)
}

func (h *Hub) macCloseTargetClient() (*Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var selected *Client
	bestScore := 0
	for client := range h.clients {
		client.mu.Lock()
		closed, visible, path := client.closed, client.visible, client.pagePath
		client.mu.Unlock()
		if closed || !client.SupportsKey(domActionKey) || pagePathMatches(path, "/web/pages/home") {
			continue
		}
		score := 1
		if visible {
			score++
		}
		if pagePathMatches(path, feedPagePath) {
			score += 2
		}
		if score > bestScore || (score == bestScore && (selected == nil || client.registeredSequence > selected.registeredSequence)) {
			selected, bestScore = client, score
		}
	}
	if selected != nil {
		return selected, nil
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

// 优先可见入口，也允许常驻后台的就绪首页通过原生桥打开新窗口；旧作品和个人页不参与。
func (h *Hub) macNavigationClient() (*Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var selected *Client
	bestScore := 0
	for client := range h.clients {
		client.mu.Lock()
		closed, visible, path, href, workID, seen := client.closed, client.visible, client.pagePath, client.href, client.workID, client.lastSeen
		client.mu.Unlock()
		if closed || time.Since(seen) > 40*time.Second || !client.SupportsKey(domActionKey) {
			continue
		}
		score := 0
		if visible && path == feedPagePath && workID == "" && isMacBlankEntry(href) {
			score = 3
		} else if workID == "" && pagePathMatches(path, "/web/pages/home") {
			score = 1
			if visible {
				score = 2
			}
		}
		if score > 0 && (score > bestScore || (score == bestScore && (selected == nil || client.registeredSequence > selected.registeredSequence))) {
			selected, bestScore = client, score
		}
	}
	if selected == nil {
		return nil, errors.New("no ready Mac entry page; reopen Channels from WeChat")
	}
	return selected, nil
}

// 带作品身份参数的 feed 不是空白入口，不能作为残留页接管后续开窗。
func isMacBlankEntry(href string) bool {
	entry, err := url.Parse(href)
	if err != nil || entry.Scheme != "https" || entry.Host != "channels.weixin.qq.com" || entry.Path != feedPagePath {
		return false
	}
	query := entry.Query()
	for key := range query {
		// 微信给显式空白入口附加的鉴权参数不表示作品身份。
		if (key == "exportkey" || key == "pass_ticket") && query.Get("skipLiteApp") == "1" {
			continue
		}
		if key != "skipLiteApp" && key != "fromSubPage" && key != "wx_header" {
			return false
		}
	}
	return true
}
