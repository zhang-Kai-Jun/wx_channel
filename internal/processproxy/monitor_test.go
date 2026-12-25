package processproxy

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

type recordingDriver struct {
	ready  bool
	events chan string
}

func (d *recordingDriver) StartPIDProxy() bool { return d.ready }
func (d *recordingDriver) SetProxyPIDs(pids []uint32) error {
	d.events <- fmt.Sprintf("set:%v", pids)
	if !d.ready {
		return errors.New("driver unavailable")
	}
	return nil
}

func TestReconcileReleasesPIDBeforeProcessHandle(t *testing.T) {
	driver := &recordingDriver{ready: true, events: make(chan string, 20)}
	active := make(map[uint32]processInfo)
	main := processInfo{pid: 1, name: "Weixin.exe", image: `C:\Tencent\Weixin\Weixin.exe`, created: 1,
		release: func() { driver.events <- "close:1" }}
	other := processInfo{pid: 2, name: "WeChatAppEx.exe", image: `C:\QQMusic\WeChatAppEx.exe`, created: 2,
		release: func() { driver.events <- "close:2" }}
	reconcile(driver, active, []processInfo{main, other}, "")
	if got := []string{<-driver.events, <-driver.events}; !reflect.DeepEqual(got, []string{"set:[1]", "close:2"}) {
		t.Fatal(got)
	}
	duplicate := main
	duplicate.release = func() { driver.events <- "close:duplicate" }
	reconcile(driver, active, []processInfo{duplicate}, "")
	if got := <-driver.events; got != "close:duplicate" {
		t.Fatal(got)
	}
	reconcile(driver, active, nil, "")
	if got := []string{<-driver.events, <-driver.events}; !reflect.DeepEqual(got, []string{"set:[]", "close:1"}) {
		t.Fatal(got)
	}
	if len(active) != 0 || len(driver.events) != 0 {
		t.Fatal("stale PID or unexpected driver operation")
	}
}

func TestMonitorDiscoversNewProcessesAndStops(t *testing.T) {
	driver := &recordingDriver{ready: true, events: make(chan string, 20)}
	var mu sync.Mutex
	var processes []processInfo
	scan := func() ([]processInfo, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]processInfo(nil), processes...), nil
	}
	stop, err := start(driver, scan, "")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	mu.Lock()
	processes = []processInfo{{pid: 12, name: "WeChat.exe", image: `D:\Apps\WeChat\WeChat.exe`, created: 1}}
	mu.Unlock()
	select {
	case event := <-driver.events:
		if event != "set:[12]" {
			t.Fatal(event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("new WeChat process was not discovered")
	}
	stop()
	stop()
	if event := <-driver.events; event != "set:[]" || len(driver.events) != 0 {
		t.Fatal("cleanup did not remove only the registered PID")
	}
}

func TestStartupFailureDoesNotRegisterProcesses(t *testing.T) {
	driver := &recordingDriver{events: make(chan string, 20)}
	released := false
	scan := func() ([]processInfo, error) {
		return []processInfo{{release: func() { released = true }}}, nil
	}
	if stop, err := start(driver, scan, ""); err == nil || stop != nil || !released || len(driver.events) != 0 {
		t.Fatal("driver failure leaked handles or installed filters")
	}
	if stop, err := start(driver, func() ([]processInfo, error) { return nil, errors.New("snapshot failure") }, ""); err == nil || stop != nil {
		t.Fatal("snapshot failure ignored")
	}
}

func TestFailedUpdateKeepsPreviousProcessHandle(t *testing.T) {
	driver := &recordingDriver{events: make(chan string, 4)}
	oldClosed, newClosed := false, false
	active := map[uint32]processInfo{1: {pid: 1, created: 1, release: func() { oldClosed = true }}}
	next := processInfo{pid: 2, name: "Weixin.exe", image: `C:\Tencent\Weixin\Weixin.exe`, created: 2, release: func() { newClosed = true }}
	if err := reconcile(driver, active, []processInfo{next}, ""); err == nil || oldClosed || !newClosed || len(active) != 1 || active[1].pid != 1 {
		t.Fatal("failed update changed active handles")
	}
	driver.ready = true
	if err := reconcile(driver, active, nil, ""); err != nil || !oldClosed || len(active) != 0 {
		t.Fatal("retry did not release previous process")
	}
}
