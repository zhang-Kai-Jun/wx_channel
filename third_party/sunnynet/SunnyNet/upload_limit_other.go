//go:build !darwin

package SunnyNet

import "github.com/qtgolang/SunnyNet/public"

// 其他平台保留 SunnyNet 原有的 10,240,000 字节上限。
func (s *ProxyRequest) maxUploadLength() int { return public.MaxUploadLength }
