//go:build darwin

package liteapp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writeSimpleEntry(t *testing.T, path, key string) []byte {
	t.Helper()
	header := make([]byte, 24)
	binary.LittleEndian.PutUint64(header, 0xfcfb6d1ba7725c30)
	binary.LittleEndian.PutUint32(header[8:], 5)
	binary.LittleEndian.PutUint32(header[12:], uint32(len(key)))
	entry := append(header, key...)
	if err := os.WriteFile(path, entry, 0600); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestDarwinRemovesOnlyTargetScriptCache(t *testing.T) {
	profiles := t.TempDir()
	cacheDir := filepath.Join(profiles, "multitab", "Cache", "Cache_Data")
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeEntry := func(name, key string) {
		t.Helper()
		writeSimpleEntry(t, filepath.Join(cacheDir, name), key)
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

func TestCleanupWhileBrowserHoldsScript(t *testing.T) {
	profiles := t.TempDir()
	dir := filepath.Join(profiles, "multitab", "Cache", "Cache_Data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const key = "1/0/https://res.wx.qq.com/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js"
	const name = "00000000000000ab_0"
	path := filepath.Join(dir, name)
	entry := writeSimpleEntry(t, path, key)
	// Chromium may still have a reader on the old inode. Never truncate it.
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := cleanupProfileCaches(context.Background(), profiles); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cached SDK still reachable: %v", err)
	}
	if data, err := io.ReadAll(reader); err != nil || !bytes.Equal(data, entry) {
		t.Fatalf("open reader was disturbed: %v", err)
	}
	if err := cleanupProfileCaches(context.Background(), profiles); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(profiles, "multitab", "wxchannels-liteapp-sdk-backup", "*", name))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected exactly one backup: %v, %v", files, err)
	}
	if data, err := os.ReadFile(files[0]); err != nil || !bytes.Equal(data, entry) {
		t.Fatalf("backup mismatch: %v", err)
	}
}

func TestScanSimpleCacheChecksEveryPartitionAndIgnoresSymlinks(t *testing.T) {
	dir := t.TempDir()
	const sdk = "https://res.wx.qq.com/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js"
	for i := 0; i < 37; i++ {
		key := "1/0/_dk_https://qq.com " + sdk
		if i%3 == 0 {
			key = "https://other.example/asset?url=" + sdk
		}
		writeSimpleEntry(t, filepath.Join(dir, fmt.Sprintf("%016x_0", i)), key)
	}
	if err := os.Symlink(filepath.Join(dir, "0000000000000001_0"), filepath.Join(dir, "ffffffffffffffff_0")); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := scanSimpleCache(context.Background(), dir, files)
	if err != nil || len(paths) != 24 {
		t.Fatalf("matched %d, want 24 (%v)", len(paths), err)
	}
	for _, p := range paths {
		if filepath.Base(p) == "ffffffffffffffff_0" {
			t.Fatal("followed a symlink")
		}
	}
}

func TestBackupDoesNotMoveSDKWhenCompanionIsSymlink(t *testing.T) {
	dir := t.TempDir()
	const key = "https://res.wx.qq.com/t/wx_fed/cdn_libs/res/libpag/4.3.48/libpag.min.js"
	path := filepath.Join(dir, "0000000000000001_0")
	writeSimpleEntry(t, path, key)
	if err := os.Symlink(path, filepath.Join(dir, "0000000000000001_1")); err != nil {
		t.Fatal(err)
	}
	if backup, err := moveSimpleCache(path); err == nil || backup != "" {
		t.Fatalf("invalid backup: %q, %v", backup, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
