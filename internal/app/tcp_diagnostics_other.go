//go:build !darwin

package app

import "github.com/qtgolang/SunnyNet/SunnyNet"

func liteAppTCPCallback() func(*SunnyNet.TcpConn) { return nil }
