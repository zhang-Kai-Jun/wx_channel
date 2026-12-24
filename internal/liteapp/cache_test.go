//go:build darwin

package liteapp

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDarwinRemovesOnlyTargetScriptCache(t *testing.T) {
	profiles := t.TempDir()
	cacheDir := filepath.Join(profiles, "multitab", "Cache", "Cache_Data")
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeEntry := func(name, key string) {
		t.Helper()
		header := make([]byte, 24)
		binary.LittleEndian.PutUint64(header, 0xfcfb6d1ba7725c30)
		binary.LittleEndian.PutUint32(header[8:], 5)
		binary.LittleEndian.PutUint32(header[12:], uint32(len(key)))
		if err := os.WriteFile(filepath.Join(cacheDir, name), append(header, key...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const webBundle = "res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publishDbt4DMWKnM.js"
	writeEntry("0000000000000001_0", "1/0/_dk_https://qq.com https://"+webBundle)
	writeEntry("0000000000000002_0", "https://res.wx.qq.com/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js")
	writeEntry("0000000000000003_0", "https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/FinderHome.publish.js")
	writeEntry("0000000000000004_0", "https://other.example/"+webBundle)
	companion := "0000000000000001_1"
	if err := os.WriteFile(filepath.Join(cacheDir, companion), []byte("companion stream"), 0600); err != nil {
		t.Fatal(err)
	}

	if sdkCacheKeyMatches([]byte("https://" + webBundle)) {
		t.Fatal("LiteApp-only cleanup selected the Web bundle")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := prepareBrowserCache(ctx, profiles); !errors.Is(err, context.Canceled) || len(result.backupDirs) != 0 {
		t.Fatalf("cancelled cache cleanup = %+v, %v", result, err)
	}
	result, err := prepareBrowserCache(context.Background(), profiles)
	if err != nil || result.matched != 2 || len(result.backupDirs) != 2 {
		t.Fatalf("cache cleanup = %+v, %v", result, err)
	}
	for _, name := range []string{"0000000000000001_0", companion, "0000000000000002_0"} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("target entry %s remains in cache: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(result.backupDirs[0], name)); err != nil {
			if _, err := os.Stat(filepath.Join(result.backupDirs[1], name)); err != nil {
				t.Errorf("target entry %s has no backup: %v", name, err)
			}
		}
	}
	for _, name := range []string{"0000000000000003_0", "0000000000000004_0"} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); err != nil {
			t.Errorf("unrelated entry %s missing: %v", name, err)
		}
	}
}

func TestWeChatAppExRestartFindsOnlyTheCacheOwnersBrowser(t *testing.T) {
	const processes = `
 10 1 502 /Applications/WeChat.app/Contents/MacOS/WeChat
 11 10 502 /Applications/WeChat.app/Contents/Frameworks/WeChatAppEx.app/Contents/MacOS/WeChatAppEx
 20 1 501 /Applications/WeChat.app/Contents/MacOS/WeChat
 21 20 501 /Applications/WeChat.app/Contents/Frameworks/WeChatAppEx.app/Contents/MacOS/WeChatAppEx
 22 21 501 /Applications/WeChat.app/Contents/Frameworks/WeChatAppEx.app/Contents/MacOS/WeChatAppEx Helper
 23 20 501 /tmp/WeChatAppEx
 24 1 501 /Applications/WeChat.app/Contents/Frameworks/WeChatAppEx.app/Contents/MacOS/WeChatAppEx
`
	if pid := findWeChatAppExPID(processes, "501"); pid != 21 {
		t.Fatalf("process selected: %d, want 21", pid)
	}
	if pid := findWeChatAppExPID(processes, "503"); pid != 0 {
		t.Fatalf("selected a process owned by a different user: %d", pid)
	}
	if pid := findWeChatAppExPID(processes+"\n 30 1 501 /Applications/Other Copy/WeChat.app/Contents/MacOS/WeChat", "501"); pid != 0 {
		t.Fatalf("selected an ambiguous WeChat instance: %d", pid)
	}
}

func TestWaitBrowserExit(t *testing.T) {
	// 用可控的子进程代替微信，验证存活时不能放行，退出后无需等新进程。
	cmd := exec.Command("/bin/cat")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	process, err := os.FindProcess(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := waitBrowserExit(ctx, process); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("live process: got %v, want deadline", err)
	}
	input.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := waitBrowserExit(ctx, process); err != nil {
		t.Fatalf("exited process: %v", err)
	}
}
