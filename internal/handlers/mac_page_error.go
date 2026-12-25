package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	public "github.com/qtgolang/SunnyNet/public"
	// "wx_channel/internal/utils"
)

type replayErrorBody struct {
	io.Reader
	io.Closer
}

// 只观察 Mac 页面错误，保留请求体和原始请求转发行为。
func (h *ScriptHandler) logMacPageError(conn *SunnyNet.HttpConn) {
	if conn == nil || conn.Type != public.HttpSendRequest || conn.Request == nil || conn.Request.URL == nil || conn.Request.Body == nil ||
		conn.Request.URL.Hostname() != "channels.weixin.qq.com" || conn.Request.URL.Path != "/web/report-error" {
		return
	}
	body := conn.Request.Body
	prefix, _ := io.ReadAll(io.LimitReader(body, 4096))
	conn.Request.Body = &replayErrorBody{Reader: io.MultiReader(bytes.NewReader(prefix), body), Closer: body}
	var fields map[string]interface{}
	if json.Unmarshal(prefix, &fields) != nil {
		// utils.LogFileInfo("[MacNavigation] page_error bytes_sampled=%d format=non_json_or_truncated", len(prefix))
		return
	}
	// 不输出整包上报数据、页面链接或凭据，只保存用于定位的错误字段。
	safe := map[string]string{}
	for _, key := range []string{"name", "message", "errorMessage", "stack", "code"} {
		if value, ok := fields[key].(string); ok {
			value = regexp.MustCompile(`https?://[^\s"'<>]+`).ReplaceAllString(value, "[url]")
			if len(value) > 1024 {
				value = value[:1024]
			}
			safe[key] = value
		}
	}
	// encoded, _ := json.Marshal(safe)
	// utils.LogFileInfo("[MacNavigation] page_error %s", encoded)
}
