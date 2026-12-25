package processproxy

import (
	"fmt"
	"os"
	"sync"
	"time"

	"wx_channel/internal/utils"
)

type Driver interface {
	StartPIDProxy() bool
	SetProxyPIDs([]uint32) error
}

// Start 不注册进程名、不切换全进程开关，也不修改系统代理。
func Start(driver Driver) (func(), error) {
	return start(driver, scanProcesses, os.Getenv("APPDATA"))
}

func start(driver Driver, scan func() ([]processInfo, error), appData string) (func(), error) {
	processes, err := scan()
	if err != nil {
		return nil, fmt.Errorf("读取微信进程失败: %w", err)
	}
	if !driver.StartPIDProxy() {
		releaseProcesses(processes)
		return nil, fmt.Errorf("进程代理驱动启动失败，请检查管理员权限及驱动状态；未启用系统代理")
	}
	active := make(map[uint32]processInfo)
	if err := reconcile(driver, active, processes, appData); err != nil {
		return nil, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				if err := reconcile(driver, active, nil, appData); err != nil {
					utils.LogWarn("清理微信进程规则失败: %v", err)
				}
				return
			case <-ticker.C:
				processes, err := scan()
				if err != nil {
					// 保留进程句柄，PID 不会被其他软件复用；不扩大接管范围。
					utils.LogWarn("刷新微信进程失败: %v", err)
					continue
				}
				if err := reconcile(driver, active, processes, appData); err != nil {
					utils.LogWarn("刷新微信进程规则失败: %v", err)
				}
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(stop); <-done }) }, nil
}

func releaseProcesses(processes []processInfo) {
	for _, process := range processes {
		if process.release != nil {
			process.release()
		}
	}
}

func reconcile(driver Driver, active map[uint32]processInfo, processes []processInfo, appData string) error {
	wanted := selectWeChat(processes, appData)
	changed := len(wanted) != len(active)
	for pid, process := range wanted {
		if old, ok := active[pid]; !ok || old.created != process.created {
			changed = true
			break
		}
	}
	if !changed {
		releaseProcesses(processes)
		return nil
	}

	// 驱动确认整批替换后再释放旧进程句柄，更新失败时保留旧集合供下一次重试。
	pids := make([]uint32, 0, len(wanted))
	for pid := range wanted {
		pids = append(pids, pid)
	}
	if err := driver.SetProxyPIDs(pids); err != nil {
		releaseProcesses(processes)
		return err
	}
	for pid, process := range active {
		current, ok := wanted[pid]
		if !ok || current.created != process.created {
			if process.release != nil {
				process.release()
			}
			delete(active, pid)
		}
	}
	for _, process := range processes {
		_, wanted := wanted[process.pid]
		_, alreadyActive := active[process.pid]
		if wanted && !alreadyActive {
			active[process.pid] = process
			utils.LogFileInfo("[进程代理] PID=%d Image=%s", process.pid, process.image)
		} else if process.release != nil {
			process.release()
		}
	}
	return nil
}
