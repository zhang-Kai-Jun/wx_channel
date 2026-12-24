//go:build darwin

package liteapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wx_channel/internal/utils"
)

type wechatProcess struct {
	parent int
	path   string
}

var processLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(\d+)\s+(.+)$`)

// wechatAppExPID limits the restart to the browser process of the selected user's WeChat instance.
func wechatAppExPID(ctx context.Context, uid string) (int, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(checkCtx, "/bin/ps", "-axww", "-o", "pid=,ppid=,uid=,comm=").Output()
	if err != nil {
		return 0, fmt.Errorf("检查 WeChatAppEx 进程失败: %w", err)
	}
	return findWeChatAppExPID(string(output), uid), nil
}

func findWeChatAppExPID(processes, uid string) int {
	owned := make(map[int]wechatProcess)
	mainPID := 0
	bundlePrefix := ""
	for _, line := range strings.Split(processes, "\n") {
		fields := processLine.FindStringSubmatch(line)
		if len(fields) == 0 || fields[3] != uid {
			continue
		}
		pid, _ := strconv.Atoi(fields[1])
		parent, _ := strconv.Atoi(fields[2])
		executable := strings.TrimSpace(fields[4])
		if pid <= 0 || !path.IsAbs(executable) {
			continue
		}
		owned[pid] = wechatProcess{parent: parent, path: executable}
		if strings.HasSuffix(executable, "/WeChat.app/Contents/MacOS/WeChat") {
			if mainPID != 0 {
				return 0
			}
			mainPID = pid
			bundlePrefix = strings.TrimSuffix(executable, "MacOS/WeChat")
		}
	}
	if mainPID == 0 {
		return 0
	}
	browserPID := 0
	for pid, process := range owned {
		if !strings.HasPrefix(process.path, bundlePrefix) || path.Base(process.path) != "WeChatAppEx" {
			continue
		}
		for parent := process.parent; parent > 1; {
			if parent == mainPID {
				if browserPID != 0 {
					return 0
				}
				browserPID = pid
				break
			}
			ancestor, ok := owned[parent]
			if !ok || ancestor.parent == parent {
				break
			}
			parent = ancestor.parent
		}
	}
	return browserPID
}

func cacheUser() (*user.User, error) {
	if uid := os.Getenv("SUDO_UID"); os.Geteuid() == 0 && uid != "" {
		return user.LookupId(uid)
	}
	return user.Current()
}

// StartCacheCleanup restarts WeChatAppEx only after moving matching cache entries successfully.
func StartCacheCleanup(ctx context.Context) error {
	owner, err := cacheUser()
	if err != nil {
		return fmt.Errorf("无法定位微信视频号脚本缓存目录: %w", err)
	}
	profilesRoot := filepath.Join(owner.HomeDir, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "app_data", "radium", "web", "profiles")

	res, err := prepareBrowserCache(ctx, profilesRoot)
	for _, backupDir := range res.backupDirs {
		utils.Info("✓ 已移走微信视频号脚本缓存，备份：%s", backupDir)
	}
	if err != nil {
		return fmt.Errorf("微信视频号脚本缓存处理未完成: %w", err)
	}
	if len(res.backupDirs) == 0 || ctx.Err() != nil {
		return ctx.Err()
	}
	pid, err := wechatAppExPID(ctx, owner.Uid)
	if err != nil {
		return err
	}
	if pid == 0 || ctx.Err() != nil {
		return ctx.Err()
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer process.Release()
	if err := process.Signal(syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return fmt.Errorf("重置微信内置浏览器失败: %w", err)
	}
	utils.Info("✓ 已请求重启微信内置浏览器 (WeChatAppEx) 以刷新注入")
	// 发送信号时旧进程可能仍在接收开窗请求。新进程允许由首次开窗按需拉起。
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := waitBrowserExit(waitCtx, process); err != nil {
		return fmt.Errorf("等待旧微信内置浏览器退出失败: %w", err)
	}
	return nil
}

func waitBrowserExit(ctx context.Context, process *os.Process) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := process.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
