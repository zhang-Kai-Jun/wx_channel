package handlers

import (
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	public "github.com/qtgolang/SunnyNet/public"
)

func TestMacNavigationDiagnosticsIsolation(t *testing.T) {
	body, err := os.ReadFile("../assets/inject/api_client.js")
	if err != nil {
		t.Fatal(err)
	}
	h := newScriptResponseTestHandler(t)
	h.apiClientJS = body
	h.platform = "windows"
	before := h.buildInjectedScripts("/web/pages/s")
	if !strings.Contains(before, "<script>"+string(body)+"</script>") || strings.Contains(before, "navigation_click_returned") {
		t.Fatal("Windows API client was modified")
	}
	h.platform = "darwin"
	after := h.buildInjectedScripts("/web/pages/s")
	if !strings.Contains(after, "<script>"+string(body)+"</script>") {
		t.Fatal("Mac API client was modified")
	}
	for _, event := range []string{"navigation_card_selected", "navigation_click_failed", "navigation_click_returned", "navigation_card_missing"} {
		if strings.Contains(after, event) {
			t.Fatalf("unexpected Mac diagnostic %s", event)
		}
	}
}

func TestMacPageErrorPreservesRequestBody(t *testing.T) {
	for _, body := range []string{`{"message":"failed","stack":"https://example.com/?secret=private"}`, strings.Repeat("x", 8192)} {
		h := newScriptResponseTestHandler(t)
		h.platform = "darwin"
		request := httptest.NewRequest("POST", "https://channels.weixin.qq.com/web/report-error", strings.NewReader(body))
		h.Handle(&SunnyNet.HttpConn{Type: public.HttpSendRequest, Request: request})
		actual, err := io.ReadAll(request.Body)
		request.Body.Close()
		if err != nil || string(actual) != body {
			t.Fatal("page error observer changed forwarded body")
		}
	}
}

func TestMacReadinessSignalsArePageSpecific(t *testing.T) {
	h := newScriptResponseTestHandler(t)
	for _, platform := range []string{"darwin", "windows"} {
		h.platform = platform
		for _, page := range []string{"/web/pages/home", "/web/pages/feed", "/finder-preview/pages/sph", "/web/pages/profile"} {
			code := h.buildInjectedScripts(page)
			if strings.Contains(code, "window.__sph_mac_feed=true;") != (platform == "darwin" && page == "/web/pages/feed") || strings.Contains(code, "window.__sph_mac_home_port=") != (platform == "darwin" && page == "/web/pages/home") {
				t.Fatalf("unexpected flags: %s %s", platform, page)
			}
		}
	}
}
