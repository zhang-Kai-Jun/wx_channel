//go:build windows

package liteapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func wechatCacheInUse(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, fmt.Errorf("检查微信进程失败: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if isWeChatProcessName(windows.UTF16ToString(entry.ExeFile[:])) {
			return true, nil
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false, fmt.Errorf("检查微信进程失败: %w", err)
	}
	return false, nil
}

func isWeChatProcessName(name string) bool {
	switch strings.ToLower(name) {
	case "weixin.exe", "wechat.exe", "wechatappex.exe", "weixinappex.exe", "wechatplayer.exe", "weixinplayer.exe":
		return true
	}
	return false
}

func cacheProfilesRoot() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(configDir, "Tencent", "xwechat", "radium", "web", "profiles"), nil
}

// StartCacheCleanup 在代理启动后检查并清理微信 LiteApp SDK 磁盘缓存。
func StartCacheCleanup(ctx context.Context, fallbackVersion string) {
	version, err := wechatAppVersion()
	if err != nil || version == "" {
		version = fallbackVersion
	}
	startCacheCleanup(ctx, version, cacheProfilesRoot, wechatCacheInUse, prepareSDKCacheWhenIdle)
}

func wechatAppVersion() (string, error) {
	keys := []struct {
		root registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Tencent\Weixin`},
		{registry.CURRENT_USER, `Software\Tencent\WeChat`},
		{registry.LOCAL_MACHINE, `Software\WOW6432Node\Tencent\Weixin`},
		{registry.LOCAL_MACHINE, `Software\WOW6432Node\Tencent\WeChat`},
	}
	for _, entry := range keys {
		key, err := registry.OpenKey(entry.root, entry.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if v, _, err := key.GetStringValue("Version"); err == nil && strings.TrimSpace(v) != "" {
			key.Close()
			return strings.TrimSpace(v), nil
		}
		if v, _, err := key.GetIntegerValue("Version"); err == nil && v != 0 {
			key.Close()
			return fmt.Sprintf("%x", v), nil
		}
		key.Close()
	}
	return "", errors.New("未找到微信注册表版本信息")
}
