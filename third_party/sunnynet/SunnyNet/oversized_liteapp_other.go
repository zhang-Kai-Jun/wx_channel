//go:build !darwin

package SunnyNet

// 其他平台保留 SunnyNet 原有的超限处理流程。
func (s *ProxyRequest) rejectOversizedLiteAppRequest() bool { return false }
