package handlers

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/qtgolang/SunnyNet/SunnyNet"
	sunnyPublic "github.com/qtgolang/SunnyNet/public"
)

const webAPITestPath = "/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publishDbt4DMWKnM.js"

func TestWebAPIBundlePreloadAndImportUseTheSameFreshURL(t *testing.T) {
	const base = "https://res.wx.qq.com" + webAPITestPath
	const unmodified = `<script type="module" src="//res.wx.qq.com/index.js"></script>`
	original := `<link rel="modulepreload" href="` + base + `?existing=kept" crossorigin>` + unmodified
	seen := make(map[string]bool)
	for i := 0; i < 2; i++ {
		updated, importMap, err := versionWebAPIBundle(original)
		if err != nil || importMap == "" {
			t.Fatalf("construct import map: %q, %v", importMap, err)
		}
		mapJSON := strings.TrimSuffix(strings.TrimPrefix(importMap, `<script type="importmap">`), `</script>`)
		var data struct{ Imports map[string]string }
		if err := json.Unmarshal([]byte(mapJSON), &data); err != nil {
			t.Fatal(err)
		}
		freshURL := data.Imports[base+"?existing=kept"]
		parsed, err := url.Parse(freshURL)
		if err != nil || parsed.Path != webAPITestPath {
			t.Fatalf("unexpected module URL %q: %v", freshURL, err)
		}
		nonce := parsed.Query().Get(webAPICacheKey)
		if nonce == "" || seen[nonce] || parsed.Query().Get("existing") != "kept" {
			t.Fatalf("invalid module query %q", parsed.RawQuery)
		}
		seen[nonce] = true
		if !strings.Contains(updated, `href="`+html.EscapeString(freshURL)+`"`) || !strings.Contains(updated, unmodified) {
			t.Fatalf("preload URL disagrees with import map or unrelated markup changed: %s", updated)
		}
	}
}

type testCDNTransport func(*http.Request) (*http.Response, error)

func (f testCDNTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCDNRefetchesAPIBundleAfterAnUnmodifiedResponse(t *testing.T) {
	proxy := NewCDNProxyHandler(&ScriptHandler{platform: "darwin"})
	count := 0
	proxy.client.Transport = testCDNTransport(func(req *http.Request) (*http.Response, error) {
		count++
		if req.URL.Query().Has(webAPICacheKey) || req.URL.Query().Get("existing") != "kept" {
			t.Fatalf("unexpected upstream query %q", req.URL.RawQuery)
		}
		body := "const nativeOnly = 1;"
		if count == 2 {
			body = "const api = {}; export {api};"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Cache-Control": {"public"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for i, nonce := range []string{"first", "second", "third"} {
		address := "https://res.wx.qq.com" + webAPITestPath + "?existing=kept&" + webAPICacheKey + "=" + nonce
		conn := &SunnyNet.HttpConn{Type: sunnyPublic.HttpSendRequest, Request: httptest.NewRequest(http.MethodGet, address, nil)}
		if !proxy.Handle(conn) {
			t.Fatal("module response was not handled")
		}
		body, err := io.ReadAll(conn.Response.Body)
		_ = conn.Response.Body.Close()
		if err != nil || strings.Contains(string(body), "APILoaded") != (i > 0) {
			t.Fatalf("request %d response %q: %v", i, body, err)
		}
		if got := conn.Response.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("unexpected browser cache policy %q", got)
		}
	}
	if count != 2 {
		t.Fatalf("expected refetch of unmodified response followed by reuse of patched module, got %d upstream requests", count)
	}
}
