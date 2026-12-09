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

// StartCacheCleanup 每次代理启动后都会扫描并移走可能被无代理状态下重新写入的 LiteApp SDK 缓存，
// 同时重置正在运行的 WeChatAppEx 子进程（不退出微信主程序），确保下一次点开视频号一定走代理注入。
func StartCacheCleanup(ctx context.Context, _ string) {
	profilesRoot, err := cacheProfilesRoot()
	if err != nil {
		utils.Warn("无法定位微信 LiteApp SDK 缓存目录：%v", err)
		return
	}
	neverRunning := func() (bool, error) { return false, nil }
	res, err := prepareSDKCache(profilesRoot, neverRunning)
	for _, backupDir := range res.backupDirs {
		utils.Info("✓ 已移走微信 LiteApp SDK 缓存，备份：%s", backupDir)
	}
	if err != nil && ctx.Err() == nil {
		utils.Warn("微信 LiteApp SDK 缓存处理未完成：%v", err)
	}

	if running, runErr := wechatCacheInUse(ctx); runErr == nil && running {
		utils.Info("✓ 正在重置微信内置浏览器进程 (WeChatAppEx) 以刷新注入，不会退出微信主程序...")
		forceRestartWeChatAppEx(ctx)
	}
}
