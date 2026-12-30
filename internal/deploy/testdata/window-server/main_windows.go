package main

import (
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

func main() {
	if len(os.Args) == 1 {
		for {
			time.Sleep(time.Second)
		}
	}
	runtime.LockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, _ := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		os.Exit(2)
	}
	if os.WriteFile(os.Args[1], nil, 0600) != nil {
		os.Exit(3)
	}
	var msg [64]byte
	result, _, _ := user.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0x0010, 0x0010)
	if result != 1 {
		os.Exit(4)
	}
}
