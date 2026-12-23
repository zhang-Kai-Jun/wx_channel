//go:build darwin

package SunnyNet

// Mac 允许页面快照请求最多 16 MiB，页面端在 14 MiB 截止并留出余量。
func (s *ProxyRequest) maxUploadLength() int { return 16 * 1024 * 1024 }
