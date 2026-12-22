package SunnyNet

import (
	"io"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/qtgolang/SunnyNet/public"
)

func TestRejectOversizedLiteAppRequestClosesConnection(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac-only connection policy")
	}
	client, peer := net.Pipe()
	defer peer.Close()
	request := &ProxyRequest{
		Conn: client, RwObj: public.NewReadWriteObject(client),
		Target: &TargetInfo{Host: "res.wx.qq.com"},
	}
	done := make(chan bool, 1)
	go func() { done <- request.rejectOversizedLiteAppRequest() }()
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	response, err := io.ReadAll(peer)
	if err != nil {
		t.Fatal(err)
	}
	if !<-done || !strings.Contains(string(response), "413 Payload Too Large") || !strings.Contains(string(response), "Connection: close") {
		t.Fatalf("oversized request did not terminate the reusable connection: %q", response)
	}
}

func TestMacUploadLimit(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac-only upload limit")
	}
	request := &ProxyRequest{}
	if got := request.maxUploadLength(); got != 16*1024*1024 {
		t.Fatalf("Mac upload limit = %d, want 16 MiB", got)
	}
}

func TestOversizedLiteAppHTTPDoesNotEnterTCPForwarding(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac-only connection policy")
	}
	client, peer := net.Pipe()
	defer peer.Close()
	request := &ProxyRequest{
		Conn: client, RwObj: public.NewReadWriteObject(client),
		Target: &TargetInfo{Host: "res.wx.qq.com"},
	}
	done := make(chan struct{})
	go func() {
		request.httpProcessing(nil, "443", public.TagTcpSSLAgreement)
		close(done)
	}()
	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	_, err := io.WriteString(peer, "POST /__wx_channels_api/save_page_content HTTP/1.1\r\nHost: res.wx.qq.com\r\nContent-Length: 17000000\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(peer)
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if !strings.Contains(string(response), "413 Payload Too Large") || !strings.Contains(string(response), "Connection: close") {
		t.Fatalf("oversized HTTP request did not get a closing response: %q", response)
	}
}

func TestRejectOversizedLiteAppRequestLeavesOtherHostsAlone(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	request := &ProxyRequest{Conn: client, Target: &TargetInfo{Host: "example.com"}}
	if request.rejectOversizedLiteAppRequest() {
		t.Fatal("unrelated host was rejected")
	}
}
