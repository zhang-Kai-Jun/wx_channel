//go:build !darwin

package SunnyNet

func (s *ProxyRequest) completeLiteAppHeader(raw []byte, _ string) ([]byte, bool) {
	return raw, true
}
