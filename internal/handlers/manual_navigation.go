package handlers

import (
	"net/http"
	"strings"
	"time"

	json "github.com/json-iterator/go"
	"github.com/qtgolang/SunnyNet/SunnyNet"
	"wx_channel/internal/utils"
	"wx_channel/internal/websocket"
)

func (h *APIHandler) handleManualOpenLink(conn *SunnyNet.HttpConn, req websocket.DOMActionBody) {
	headers := http.Header{"Content-Type": {"application/json"}}
	h.setCORSHeadersFromConn(conn, headers)
	reject := func(message string) {
		data, _ := json.Marshal(map[string]interface{}{"success": false, "message": message})
		conn.StopRequest(200, string(data), headers)
	}
	mac := req.Action == "open_mac_link"
	if !mac && req.TaskID != "" {
		reject("手动打开链接不能携带任务编号")
		return
	}
	link := strings.TrimSpace(req.URL)
	if mac && link == "" {
		reject("缺少目标链接参数 url")
		return
	}
	call := h.domActionHub.CallManualOpenLink
	if mac {
		call = h.domActionHub.CallMacOpenLink
	}
	result, err := call(link, 10*time.Second)
	if err != nil {
		utils.LogWarn("[ManualOpenLink] %s 页面未确认收到打开指令: %v", req.Action, err)
		reject("视频号页面未就绪或打开链接回执超时，请稍后重试")
		return
	}
	conn.StopRequest(200, string(result), headers)
}

func (h *APIHandler) handleMacCloseCurrent(conn *SunnyNet.HttpConn) {
	headers := http.Header{"Content-Type": {"application/json"}}
	h.setCORSHeadersFromConn(conn, headers)
	reject := func(message string) {
		data, _ := json.Marshal(map[string]interface{}{"success": false, "message": message})
		conn.StopRequest(200, string(data), headers)
	}
	result, err := h.domActionHub.CallMacCloseCurrent(5 * time.Second)
	if err != nil {
		// utils.LogWarn("[MacCloseCurrent] 关闭当前页面失败: %v", err)
		reject("视频号页面未就绪或关闭回执超时")
		return
	}
	conn.StopRequest(200, string(result), headers)
}
