//go:build !darwin

package app

func startMacUpstreamRelay() (string, func()) {
	return "", func() {}
}
