package app

import (
	"go/build"
	"testing"
	"wx_channel/internal/handlers"
)

func TestPlatformPageInterceptors(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		a := &App{ScriptHandler: handlers.NewScriptHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, "")}
		a.configurePageInterceptors(platform)
		want := 4
		if platform == "darwin" {
			want = 6
		}
		if len(a.requestInterceptors) != want || (a.CDNProxyHandler != nil) != (platform == "darwin") || (a.LiteAppHandler != nil) != (platform == "darwin") {
			t.Fatalf("%s interceptor isolation failed", platform)
		}
	}
}

func TestWindowsExcludesLiteAppCacheCleanup(t *testing.T) {
	target := build.Default
	target.GOOS, target.GOARCH = "windows", "amd64"
	pkg, err := target.ImportDir("../liteapp", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.GoFiles) != 1 || pkg.GoFiles[0] != "cache_other.go" {
		t.Fatalf("Windows should compile only the no-op cache entry point, got %v", pkg.GoFiles)
	}
}
