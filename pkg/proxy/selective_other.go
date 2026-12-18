//go:build !darwin

package proxy

import "errors"

// Windows 使用独立的进程代理，此入口只用于保持跨平台编译。
func EnableSelectiveProxyInMacOS(ProxySettings) (func() error, error) {
	return nil, errors.New("选择性系统代理仅支持 macOS")
}
