//go:build darwin

package liteapp

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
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
