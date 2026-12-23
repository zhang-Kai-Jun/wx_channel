# Local SunnyNet patch

This directory contains SunnyNet v1.0.3, excluding upstream build artifacts and
tests. `go.mod` pins the application to this copy.

On macOS, an incomplete HTTPS request header for `res.wx.qq.com` could make
SunnyNet treat an ordinary GET as raw TCP. That bypasses the application's HTTP
callback and sends the unmodified LiteApp SDK to Chromium with the CDN's long
cache lifetime. `liteapp_header_darwin.go` waits up to two seconds for the
complete header and closes an incomplete or invalid request instead of
forwarding it raw. `liteapp_header_other.go` returns the original input
unchanged on every other platform.
