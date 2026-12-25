//go:build !windows
// +build !windows

package NFapi

import "errors"

func InitPIDProxy() bool          { return false }
func SetProxyPIDs([]uint32) error { return errors.New("PID proxy requires Windows") }

func NFapi_Api_NfUdpPostSend(id uint64, remoteAddress any, buf []byte, option any) (int32, error) {
	return 0, nil
}
