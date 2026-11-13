//go:build windows

// 테스트용 가짜 카카오톡: 이름 붙은 세마포어로 중복 실행을 막는다.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func main() {
	self, _ := os.Executable()
	logf, _ := os.OpenFile(filepath.Join(filepath.Dir(self), "fake.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	lock := "{97C4DDD9-D36D-48b5-BB47-2C8299BA7D1E}"
	if v := os.Getenv("FAKE_LOCK_NAME"); v != "" {
		lock = v
	}
	name, _ := windows.UTF16PtrFromString(lock)
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateSemaphoreW")
	h, _, e := proc.Call(0, 1, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 || e == syscall.Errno(windows.ERROR_ALREADY_EXISTS) {
		fmt.Fprintf(logf, "pid %d: ALREADY RUNNING -> exit (%v)\n", os.Getpid(), e)
		os.Exit(2)
	}
	fmt.Fprintf(logf, "pid %d: started\n", os.Getpid())
	logf.Close()
	time.Sleep(90 * time.Second)
}
