//go:build darwin

package liteapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"wx_channel/internal/utils"
)

// wechatCacheInUse 仅检测占用 radium 浏览器缓存的 WeChatAppEx 子进程。
func wechatCacheInUse(ctx context.Context) (bool, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := exec.CommandContext(checkCtx, "pgrep", "-x", "WeChatAppEx.*").Run()
	if checkCtx.Err() != nil {
		return false, checkCtx.Err()
	}
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("检查 WeChatAppEx 进程失败: %w", err)
}

func forceRestartWeChatAppEx(ctx context.Context) {
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(stopCtx, "pkill", "-9", "-x", "WeChatAppEx.*").Run()
}

func cacheProfilesRoot() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(homeDir, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "app_data", "radium", "web", "profiles"), nil
}

// StartCacheCleanup 备份移走可能未注入的 LiteApp SDK 和 Web API 模块缓存，再重置 WeChatAppEx。
func StartCacheCleanup(ctx context.Context, _ string) {
	profilesRoot, err := cacheProfilesRoot()
	if err != nil {
		utils.Warn("无法定位微信视频号脚本缓存目录：%v", err)
		return
	}
	// macOS 微信会立即重启内置浏览器。先备份命中的条目，再重置进程，使其重新读取磁盘缓存。
	res, err := prepareBrowserCache(profilesRoot, func() (bool, error) {
		return false, ctx.Err()
	}, darwinCacheKeyMatches)
	for _, backupDir := range res.backupDirs {
		utils.Info("✓ 已移走微信视频号脚本缓存，备份：%s", backupDir)
	}
	if err != nil && ctx.Err() == nil {
		utils.Warn("微信视频号脚本缓存处理未完成：%v", err)
	}
	if running, runErr := wechatCacheInUse(ctx); runErr == nil && running {
		utils.Info("✓ 正在重置微信内置浏览器进程 (WeChatAppEx) 以刷新注入，不会退出微信主程序...")
		forceRestartWeChatAppEx(ctx)
	}
}
