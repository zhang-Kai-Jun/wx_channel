package websocket

import (
	"net/url"
	"strings"
	"time"
)

// 手动开窗互斥。只跟踪最近一次 Mac 短链，不持久化分享地址或鉴权参数。
// 预览页可能在启动器两轮轮询之间退出，因此在收到页面状态时记录它。
type macShare struct {
	id                      string
	previewSeq              uint64
	expires                 time.Time
	preview, instance, work string
}

func (h *Hub) beginMacShare(raw string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.macShare = macShare{}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "weixin.qq.com" || u.User != nil {
		return
	}
	id, ok := strings.CutPrefix(u.Path, "/sph/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return
	}
	h.macShare = macShare{id: id, previewSeq: h.clientSequence + 1, expires: time.Now().Add(20 * time.Second)}
}

func (h *Hub) observeMacShare(c *Client, s ClientStateBody) {
	if s.PagePath != "/finder-preview/pages/sph" && !pagePathMatches(s.PagePath, feedPagePath) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	m := &h.macShare
	if m.id == "" || !h.clients[c] || c.registeredSequence < m.previewSeq || s.PageInstanceID == "" {
		return
	}
	if m.work != "" {
		if c.registeredSequence == m.previewSeq+1 && (m.work != s.WorkID || m.instance != s.PageInstanceID) {
			*m = macShare{}
		}
		return
	}
	if time.Now().After(m.expires) || h.clientSequence > m.previewSeq+1 {
		*m = macShare{}
		return
	}
	u, err := url.Parse(s.Href)
	if err != nil || u.User != nil || u.Scheme != "https" || u.Path != s.PagePath {
		return
	}
	if c.registeredSequence == m.previewSeq {
		ids := u.Query()["id"]
		if u.Host != "channels.weixin.qq.com" || u.Path != "/finder-preview/pages/sph" || len(ids) != 1 || ids[0] != m.id {
			*m = macShare{}
			return
		}
		m.preview = s.PageInstanceID
		return
	}
	// 微信转入新文档。只接受对应预览后紧接的一个带跳转参数的详情实例。
	if m.preview == "" || m.preview == s.PageInstanceID || !s.Visible || !s.APIReady || s.WorkID == "" {
		return
	}
	parts := strings.Split(u.Path, "/")
	lite := u.Host == "liteapp.weixin.qq.com" && len(parts) == 7 && parts[1] == "a" && parts[2] == "finder" && parts[3] != "" && parts[4] == "pages" && parts[5] == "lite" && parts[6] == "feed"
	web := u.Host == "channels.weixin.qq.com" && u.Path == feedPagePath
	if (!lite && !web) || u.Query().Get("eid") == "" || u.Query().Get("context_id") == "" {
		return
	}
	m.instance, m.work = s.PageInstanceID, s.WorkID
}
