package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"wx_channel/internal/domainpolicy"
	// "wx_channel/internal/utils"

	"github.com/qtgolang/SunnyNet/SunnyNet"
)

// LiteAppHandler 处理来自 LiteApp 容器对 res.wx.qq.com/__assets/wxchannels/liteapp/* 的引导与状态请求。
type LiteAppHandler struct {
	scriptHandler *ScriptHandler
	mu            sync.Mutex
	lastStatus    string
}

func NewLiteAppHandler(scriptHandler *ScriptHandler) *LiteAppHandler {
	return &LiteAppHandler{
		scriptHandler: scriptHandler,
		lastStatus:    "{}",
	}
}

func (h *LiteAppHandler) Handle(Conn *SunnyNet.HttpConn) bool {
	if h.scriptHandler.targetOS() != "darwin" {
		return false
	}
	if Conn == nil || Conn.Request == nil || Conn.Request.URL == nil {
		return false
	}
	host := domainpolicy.RequestHost(Conn.Request)
	pathname := Conn.Request.URL.Path
	if !domainpolicy.IsLiteAppAssetPath(host, pathname) {
		return false
	}

	headers := http.Header{}
	headers.Set("Access-Control-Allow-Origin", domainpolicy.LiteAppOrigin)
	headers.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, OPTIONS")
	headers.Set("Access-Control-Allow-Headers", "Content-Type")
	headers.Set("Cache-Control", "no-store")
	headers.Set("Content-Type", "application/json; charset=utf-8")
	headers.Set("X-Content-Type-Options", "nosniff")

	if origin := Conn.Request.Header.Get("Origin"); origin != "" && origin != domainpolicy.LiteAppOrigin {
		Conn.StopRequest(http.StatusForbidden, `{"error":"unexpected origin"}`, headers)
		return true
	}

	if Conn.Request.Method == http.MethodOptions {
		Conn.StopRequest(http.StatusNoContent, "", headers)
		return true
	}

	if pathname == domainpolicy.LiteAppAssetPrefix+"bootstrap" && Conn.Request.Method == http.MethodGet {
		pagePath := strings.TrimSpace(Conn.Request.URL.Query().Get("path"))
		if pagePath == "" {
			pagePath = "/web/pages/feed"
		}
		if h.scriptHandler == nil {
			Conn.StopRequest(http.StatusInternalServerError, `{"error":"script handler unavailable"}`, headers)
			return true
		}
		bootstrapHTML := "<html><head>\n" + h.scriptHandler.buildInjectedScripts(pagePath) + "\n</head><body></body></html>"
		payload, _ := json.Marshal(map[string]string{"bootstrap": bootstrapHTML})
		Conn.StopRequest(http.StatusOK, string(payload), headers)
		return true
	}

	if pathname == domainpolicy.LiteAppAssetPrefix+"status" {
		if Conn.Request.Method == http.MethodPost {
			var status struct {
				Stage        string `json:"stage"`
				Revision     string `json:"revision"`
				Methods      int    `json:"methods"`
				InitEvents   int    `json:"init_events"`
				DetailEvents int    `json:"detail_events"`
				AppPreserved bool   `json:"app_preserved"`
				Error        string `json:"error,omitempty"`
			}
			body, err := io.ReadAll(io.LimitReader(Conn.Request.Body, 4097))
			if err != nil || len(body) > 4096 || json.Unmarshal(body, &status) != nil {
				Conn.StopRequest(http.StatusBadRequest, `{"error":"invalid status"}`, headers)
				return true
			}
			encoded, _ := json.Marshal(status)
			h.mu.Lock()
			h.lastStatus = string(encoded)
			h.mu.Unlock()
			// utils.Info("[LiteApp] 状态上报: %s", string(encoded))
		}
		if Conn.Request.Method == http.MethodGet || Conn.Request.Method == http.MethodPost {
			h.mu.Lock()
			body := h.lastStatus
			h.mu.Unlock()
			Conn.StopRequest(http.StatusOK, body, headers)
			return true
		}
	}

	Conn.StopRequest(http.StatusNotFound, `{"error":"unknown LiteApp asset"}`, headers)
	return true
}
