package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"wx_channel/internal/config"
	"wx_channel/internal/websocket"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	"github.com/qtgolang/SunnyNet/public"
)

func TestAPIHandlerSavePageDOMSavesFileUnconditionally(t *testing.T) {
	tmpDir := t.TempDir()
	handler := NewAPIHandler(&config.Config{DataDir: tmpDir, SavePageSnapshot: false}, websocket.NewHub(nil))
	handler.platform = "windows"

	payload := `{"url":"weixin://resourceid/Search/app.html?query=美食","title":"美食 - 搜一搜","html":"<html><body><div>美食结果</div></body></html>","raw_json":"{\"count\":1}","timestamp":1767064500000}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:2025/__wx_channels_api/save_page_dom", strings.NewReader(payload))
	conn := &SunnyNet.HttpConn{
		Type:    public.HttpSendRequest,
		Request: req,
	}

	if !handler.Handle(conn) {
		t.Fatal("expected APIHandler to handle save_page_dom on localhost")
	}
	if conn.Response == nil || conn.Response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected response: %+v", conn.Response)
	}
	respBytes, err := io.ReadAll(conn.Response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Path     string `json:"path"`
			MetaPath string `json:"meta_path"`
			JSONPath string `json:"json_path"`
			Bytes    int    `json:"bytes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("invalid json response %q: %v", string(respBytes), err)
	}
	if resp.Code != 0 || resp.Data.Path == "" || resp.Data.JSONPath == "" || resp.Data.Bytes == 0 {
		t.Fatalf("unexpected response body: %s", string(respBytes))
	}
	savedHTML, err := os.ReadFile(resp.Data.Path)
	if err != nil {
		t.Fatalf("failed to read saved html %q: %v", resp.Data.Path, err)
	}
	if !strings.Contains(string(savedHTML), "美食结果") {
		t.Fatalf("saved html content mismatch: %s", string(savedHTML))
	}
	if _, err := os.Stat(resp.Data.JSONPath); err != nil {
		t.Fatalf("expected result json at %q: %v", resp.Data.JSONPath, err)
	}
	if _, err := os.Stat(resp.Data.MetaPath); err != nil {
		t.Fatalf("expected meta json at %q: %v", resp.Data.MetaPath, err)
	}
}
