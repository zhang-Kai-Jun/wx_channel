//go:build !darwin

package SunnyNet

func (s *ProxyRequest) handleLiteAppHTTPS(_ []byte, _ string) bool { return false }
