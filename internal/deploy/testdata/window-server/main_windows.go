package main

import (
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
	hwnd, _, _ := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0) // #nosec G103 -- CreateWindowExW reads a NUL-terminated UTF-16 class name during the call.
	if hwnd == 0 {
		os.Exit(2)
	}
	if os.WriteFile("ready", nil, 0600) != nil {
		os.Exit(3)
	}
	var msg [8]uint64
	result, _, _ := user.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0x0010, 0x0010) // #nosec G103 -- Aligned 64-byte buffer holds the Windows MSG structure.
	if result != 1 {
		os.Exit(4)
	}
}
