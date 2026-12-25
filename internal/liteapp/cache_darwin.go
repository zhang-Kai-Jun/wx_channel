//go:build darwin

package liteapp

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	// "time"
	// "wx_channel/internal/utils"
)

func cacheUser() (*user.User, error) {
	if uid := os.Getenv("SUDO_UID"); os.Geteuid() == 0 && uid != "" {
		return user.LookupId(uid)
	}
	return user.Current()
}

// StartCacheCleanup invalidates cached scripts before opening new pages.
// Existing WeChat windows and their browser processes remain running.
func StartCacheCleanup(ctx context.Context) error {
	owner, err := cacheUser()
	if err != nil {
		return fmt.Errorf("无法定位微信视频号脚本缓存目录: %w", err)
	}
	profilesRoot := filepath.Join(owner.HomeDir, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "app_data", "radium", "web", "profiles")

	return cleanupProfileCaches(ctx, profilesRoot)
}

func cleanupProfileCaches(ctx context.Context, profilesRoot string) error {
	// start := time.Now()
	_, err := prepareBrowserCache(ctx, profilesRoot)
	// for _, backupDir := range res.backupDirs {
	// 	utils.Info("✓ 已移走微信视频号脚本缓存，备份：%s", backupDir)
	// }
	if err != nil {
		return fmt.Errorf("微信视频号脚本缓存处理未完成: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// utils.Info("[LiteApp] 脚本缓存检查完成，匹配 %d 项，备份 %d 项，耗时 %s，保留微信浏览器", res.matched, len(res.backupDirs), time.Since(start).Round(time.Millisecond))
	return nil
}
