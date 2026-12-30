package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wx_channel/internal/assets"
	"wx_channel/internal/response"
	"wx_channel/internal/utils"

	"github.com/fatih/color"
	"github.com/qtgolang/SunnyNet/SunnyNet"
)

// HandlePageURL 处理页面URL请求
func (h *APIHandler) HandlePageURL(Conn *SunnyNet.HttpConn) bool {
	// 如果是页面请求，记录URL
	// 匹配 fetch_feed 等页面加载请求
	// 或者主页面 url
	path := Conn.Request.URL.Path
	if path == "/__wx_channels_api/page_url" {
		var data struct {
			URL string `json:"url"`
		}
		body, err := io.ReadAll(Conn.Request.Body)
		if err == nil {
			// 忽略错误，因为不仅仅依靠这个
			json.Unmarshal(body, &data)
		}
		Conn.Request.Body.Close()

		if data.URL != "" {
			h.SetCurrentURL(data.URL)
			utils.LogInfo("[页面访问] URL=%s", data.URL)
		}

		// 返回空响应
		h.sendEmptyResponse(Conn)
		return true
	}

	return false
}

// HandleSavePageContent 处理页面内容保存请求
func (h *APIHandler) HandleSavePageContent(Conn *SunnyNet.HttpConn) bool {
	path := Conn.Request.URL.Path
	if path != "/__wx_channels_api/save_page_content" {
		return false
	}

	// 提前检查配置，如果功能未启用则直接返回成功，避免不必要的处理
	cfg := h.getConfig()
	if cfg == nil || !cfg.SavePageSnapshot {
		// 功能未启用，直接返回成功，不做任何处理
		headers := http.Header{}
		headers.Set("Content-Type", "application/json")
		headers.Set("__debug", "fake_resp")
		Conn.StopRequest(200, `{"code":0,"message":"页面快照功能未启用"}`, headers)
		return true
	}

	var contentData struct {
		URL       string `json:"url"`
		HTML      string `json:"html"`
		Timestamp int64  `json:"timestamp"`
	}
	body, err := io.ReadAll(Conn.Request.Body)
	if err != nil {
		utils.HandleError(err, "读取save_page_content请求体")
		return true
	}
	if err := Conn.Request.Body.Close(); err != nil {
		utils.HandleError(err, "关闭请求体")
	}

	// 检查请求体是否为空
	if len(body) == 0 {
		utils.Warn("save_page_content 请求体为空")
		headers := http.Header{}
		headers.Set("Content-Type", "application/json")
		headers.Set("__debug", "fake_resp")
		Conn.StopRequest(400, `{"code":-1,"message":"请求体为空"}`, headers)
		return true
	}

	// 记录请求体大小（用于调试）
	utils.LogInfo("save_page_content 请求体大小: %d 字节", len(body))

	err = json.Unmarshal(body, &contentData)
	if err != nil {
		// 记录更详细的错误信息
		utils.LogError("解析页面内容数据失败: %v, 请求体前100字节: %s", err, string(body[:min(100, len(body))]))
		utils.HandleError(err, "解析页面内容数据")

		// 返回错误响应
		headers := http.Header{}
		headers.Set("Content-Type", "application/json")
		headers.Set("__debug", "fake_resp")
		Conn.StopRequest(400, fmt.Sprintf(`{"code":-1,"message":"JSON解析失败: %s"}`, err.Error()), headers)
		return true
	}

	// 解析成功，保存页面内容
	parsedURL, err := url.Parse(contentData.URL)
	if err != nil {
		utils.HandleError(err, "解析页面内容URL")
	} else {
		h.saveDynamicHTML(contentData.HTML, parsedURL, contentData.URL, contentData.Timestamp)
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("__debug", "fake_resp")
	Conn.StopRequest(200, string(response.SuccessJSON(nil)), headers)
	return true
}

// saveDynamicHTML 保存动态页面的完整HTML内容
func (h *APIHandler) saveDynamicHTML(htmlContent string, parsedURL *url.URL, fullURL string, timestamp int64) {
	cfg := h.getConfig()
	if cfg == nil {
		utils.Warn("配置未初始化，无法保存页面内容: %s", fullURL)
		return
	}
	if !cfg.SavePageSnapshot {
		return
	}
	if htmlContent == "" || parsedURL == nil {
		return
	}

	if cfg.SaveDelay > 0 {
		time.Sleep(cfg.SaveDelay)
	}

	saveTime := time.Now()
	if timestamp > 0 {
		saveTime = time.Unix(0, timestamp*int64(time.Millisecond))
	}

	downloadsDir, err := utils.ResolveDataDir(cfg.DataDir)
	if err != nil {
		utils.HandleError(err, "解析下载目录用于保存页面内容")
		return
	}

	if err := utils.EnsureDir(downloadsDir); err != nil {
		utils.HandleError(err, "创建下载目录用于保存页面内容")
		return
	}

	pagesRoot := filepath.Join(downloadsDir, "page_snapshots")
	if err := utils.EnsureDir(pagesRoot); err != nil {
		utils.HandleError(err, "创建页面保存根目录")
		return
	}

	dateDir := filepath.Join(pagesRoot, saveTime.Format("2006-01-02"))
	if err := utils.EnsureDir(dateDir); err != nil {
		utils.HandleError(err, "创建页面保存日期目录")
		return
	}

	var filenameParts []string
	if parsedURL.Path != "" && parsedURL.Path != "/" {
		segments := strings.Split(parsedURL.Path, "/")
		for _, segment := range segments {
			segment = strings.TrimSpace(segment)
			if segment == "" || segment == "." {
				continue
			}
			filenameParts = append(filenameParts, utils.CleanFilename(segment))
		}
	}

	if parsedURL.RawQuery != "" {
		querySegment := strings.ReplaceAll(parsedURL.RawQuery, "&", "_")
		querySegment = strings.ReplaceAll(querySegment, "=", "-")
		querySegment = utils.CleanFilename(querySegment)
		if querySegment != "" {
			filenameParts = append(filenameParts, querySegment)
		}
	}

	if len(filenameParts) == 0 {
		filenameParts = append(filenameParts, "page")
	}

	baseName := strings.Join(filenameParts, "_")
	fileName := fmt.Sprintf("%s_%s.html", saveTime.Format("150405"), baseName)
	targetPath := utils.GenerateUniqueFilename(dateDir, fileName, 100)

	if err := os.WriteFile(targetPath, []byte(htmlContent), 0644); err != nil {
		utils.HandleError(err, "保存页面HTML内容")
		return
	}

	metaData := map[string]interface{}{
		"url":       fullURL,
		"host":      parsedURL.Host,
		"path":      parsedURL.Path,
		"query":     parsedURL.RawQuery,
		"saved_at":  saveTime.Format(time.RFC3339),
		"timestamp": timestamp,
	}

	metaBytes, err := json.MarshalIndent(metaData, "", "  ")
	if err == nil {
		metaPath := strings.TrimSuffix(targetPath, filepath.Ext(targetPath)) + ".meta.json"
		if err := os.WriteFile(metaPath, metaBytes, 0644); err != nil {
			utils.HandleError(err, "保存页面元数据")
		}
	}

	utils.LogInfo("[页面快照] 已保存: %s", targetPath)

	utils.PrintSeparator()
	color.Blue("💾 页面快照已保存")
	utils.PrintSeparator()
	utils.PrintLabelValue("📁", "保存路径", targetPath)
	utils.PrintLabelValue("🔗", "页面链接", fullURL)
	utils.PrintSeparator()
	fmt.Println()
	fmt.Println()
}

// HandleSavePageDOM 处理搜一搜等网页「获取DOM」按钮提交的页面完整 DOM。
// 该接口由用户主动点击触发，不依赖 SavePageSnapshot 配置开关。
func (h *APIHandler) HandleSavePageDOM(Conn *SunnyNet.HttpConn) bool {
	if Conn == nil || Conn.Request == nil || Conn.Request.URL == nil {
		return false
	}
	if Conn.Request.URL.Path != "/__wx_channels_api/save_page_dom" {
		return false
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json; charset=utf-8")
	headers.Set("__debug", "fake_resp")
	headers.Set("Cache-Control", "no-store")
	headers.Set("Access-Control-Allow-Origin", "*")
	headers.Set("Access-Control-Allow-Private-Network", "true")

	if Conn.Request.Method != http.MethodPost {
		Conn.StopRequest(http.StatusMethodNotAllowed, `{"code":405,"message":"仅支持 POST"}`, headers)
		return true
	}

	body, err := io.ReadAll(io.LimitReader(Conn.Request.Body, 32<<20))
	_ = Conn.Request.Body.Close()
	if err != nil {
		utils.HandleError(err, "读取save_page_dom请求体")
		Conn.StopRequest(http.StatusBadRequest, `{"code":400,"message":"读取请求体失败"}`, headers)
		return true
	}
	if len(body) == 0 {
		Conn.StopRequest(http.StatusBadRequest, `{"code":400,"message":"请求体为空"}`, headers)
		return true
	}

	var payload struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		HTML      string `json:"html"`
		RawJSON   string `json:"raw_json"`
		Timestamp int64  `json:"timestamp"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		utils.LogError("[DOM采集] 解析请求 JSON 失败: %v", err)
		Conn.StopRequest(http.StatusBadRequest, fmt.Sprintf(`{"code":400,"message":"JSON解析失败: %s"}`, err.Error()), headers)
		return true
	}
	if payload.HTML == "" {
		Conn.StopRequest(http.StatusBadRequest, `{"code":400,"message":"html 不能为空"}`, headers)
		return true
	}

	parsedURL, err := url.Parse(payload.URL)
	if err != nil || payload.URL == "" {
		parsedURL = &url.URL{Host: "unknown", Path: "/search"}
	}

	targetPath, metaPath, err := h.writeDOMSnapshot(payload.HTML, parsedURL, payload.URL, payload.Title, payload.Timestamp)
	if err != nil {
		utils.HandleError(err, "保存页面DOM快照")
		Conn.StopRequest(http.StatusInternalServerError, fmt.Sprintf(`{"code":500,"message":"保存失败: %s"}`, err.Error()), headers)
		return true
	}

	jsonPath := ""
	if payload.RawJSON != "" {
		jsonPath = strings.TrimSuffix(targetPath, filepath.Ext(targetPath)) + ".result.json"
		if err := os.WriteFile(jsonPath, []byte(payload.RawJSON), 0644); err != nil {
			utils.HandleError(err, "保存搜一搜原始JSON")
			jsonPath = ""
		}
	}

	utils.LogInfo("[DOM采集] 已保存: %s (%d bytes) JSON=%s URL=%s", targetPath, len(payload.HTML), jsonPath, payload.URL)

	respBody, _ := json.Marshal(map[string]interface{}{
		"code":    0,
		"message": "ok",
		"data": map[string]interface{}{
			"path":      targetPath,
			"meta_path": metaPath,
			"json_path": jsonPath,
			"bytes":     len(payload.HTML),
			"url":       payload.URL,
		},
	})
	Conn.StopRequest(http.StatusOK, string(respBody), headers)
	return true
}

func (h *APIHandler) writeDOMSnapshot(htmlContent string, parsedURL *url.URL, fullURL, title string, timestamp int64) (string, string, error) {
	saveTime := time.Now()
	if timestamp > 0 {
		saveTime = time.Unix(0, timestamp*int64(time.Millisecond))
	}

	dataDir := "downloads"
	if cfg := h.getConfig(); cfg != nil && cfg.DataDir != "" {
		dataDir = cfg.DataDir
	}
	downloadsDir, err := utils.ResolveDataDir(dataDir)
	if err != nil {
		return "", "", err
	}
	dateDir := filepath.Join(downloadsDir, "page_snapshots", saveTime.Format("2006-01-02"))
	if err := utils.EnsureDir(dateDir); err != nil {
		return "", "", err
	}

	nameParts := []string{"dom"}
	if parsedURL.Host != "" {
		nameParts = append(nameParts, utils.CleanFilename(parsedURL.Host))
	}
	if parsedURL.Path != "" && parsedURL.Path != "/" {
		for _, seg := range strings.Split(parsedURL.Path, "/") {
			seg = strings.TrimSpace(seg)
			if seg == "" || seg == "." {
				continue
			}
			nameParts = append(nameParts, utils.CleanFilename(seg))
		}
	}
	fileName := fmt.Sprintf("%s_%s.html", saveTime.Format("150405"), strings.Join(nameParts, "_"))
	if len(fileName) > 120 {
		fileName = fileName[:115] + ".html"
	}
	targetPath := utils.GenerateUniqueFilename(dateDir, fileName, 100)

	if err := os.WriteFile(targetPath, []byte(htmlContent), 0644); err != nil {
		return "", "", err
	}

	metaPath := strings.TrimSuffix(targetPath, filepath.Ext(targetPath)) + ".meta.json"
	metaData := map[string]interface{}{
		"url":       fullURL,
		"title":     title,
		"host":      parsedURL.Host,
		"path":      parsedURL.Path,
		"query":     parsedURL.RawQuery,
		"bytes":     len(htmlContent),
		"saved_at":  saveTime.Format(time.RFC3339),
		"timestamp": timestamp,
	}
	if metaBytes, err := json.MarshalIndent(metaData, "", "  "); err == nil {
		_ = os.WriteFile(metaPath, metaBytes, 0644)
	}
	return targetPath, metaPath, nil
}

// HandleDOMCaptureScript 动态下发最新的搜一搜采集脚本 dom_capture.js。
// 优先读取本地源码文件以便开发期免重编/免重启微信热更新，不存在时回退到内嵌资源。
func (h *APIHandler) HandleDOMCaptureScript(Conn *SunnyNet.HttpConn) bool {
	if Conn == nil || Conn.Request == nil || Conn.Request.URL == nil {
		return false
	}
	if Conn.Request.URL.Path != "/__wx_channels_api/dom_capture.js" {
		return false
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/javascript; charset=utf-8")
	headers.Set("Cache-Control", "no-store")
	headers.Set("Access-Control-Allow-Origin", "*")
	headers.Set("Access-Control-Allow-Private-Network", "true")
	headers.Set("__debug", "dom_capture_js")

	if Conn.Request.Method == http.MethodOptions {
		Conn.StopRequest(http.StatusNoContent, "", headers)
		return true
	}

	script := assets.DOMCaptureJS
	diskPath := filepath.Join("internal", "assets", "inject", "dom_capture.js")
	if data, err := os.ReadFile(diskPath); err == nil && len(data) > 0 {
		script = data
	}

	Conn.StopRequest(http.StatusOK, string(script), headers)
	return true
}
