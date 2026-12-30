//go:build windows

package deploy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func handleIdentity(h windows.Handle, exe string) (string, error) {
	var name [32768]uint16
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(h, 0, &name[0], &size); err != nil {
		return "", err
	}
	full, err := filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(windows.UTF16ToString(name[:size]), full) {
		return "", errors.New("process executable identity changed")
	}
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", created.HighDateTime, created.LowDateTime), nil
}

// checkOtherGames refuses unmanaged/duplicate processes for this installation.
// An inaccessible DayZ process is not assumed safe to ignore.
func checkOtherGames(exe string, except int) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if int(entry.ProcessID) == except || !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "DayZServer_x64.exe") {
			continue
		}
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if errors.Is(e, windows.ERROR_INVALID_PARAMETER) {
			continue
		}
		if e != nil {
			return fmt.Errorf("cannot inspect other DayZ process %d: %w", entry.ProcessID, e)
		}
		var name [32768]uint16
		size := uint32(len(name))
		e = windows.QueryFullProcessImageName(h, 0, &name[0], &size)
		windows.CloseHandle(h)
		if e != nil {
			return e
		}
		full, _ := filepath.Abs(exe)
		if strings.EqualFold(windows.UTF16ToString(name[:size]), full) {
			return fmt.Errorf("unmanaged or duplicate game process %d blocks maintenance", entry.ProcessID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	return nil
}

func (g *NativeGame) HardStop(ctx context.Context, state State) error {
	return g.stopProcess(ctx, state, true)
}

func (g *NativeGame) Stop(ctx context.Context, state State) error {
	return g.stopProcess(ctx, state, false)
}

func (g *NativeGame) stopProcess(ctx context.Context, state State, hard bool) error {
	exe := filepath.Join(g.Config.InstallDir, "DayZServer_x64.exe")
	if state.PID == 0 {
		if err := checkOtherGames(exe, 0); err != nil {
			return err
		}
		return g.waitCapture(ctx)
	}
	if state.PID < 0 || state.PID > math.MaxUint32 {
		return errors.New("invalid managed process ID")
	}
	pid := uint32(state.PID)
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE)
	if hard {
		access |= windows.PROCESS_TERMINATE
	}
	h, err := windows.OpenProcess(access, false, pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		if err := checkOtherGames(exe, 0); err != nil {
			return err
		}
		return g.waitCapture(ctx)
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	token, err := handleIdentity(h, exe)
	if err != nil {
		return err
	}
	if token != state.ProcessToken {
		return errors.New("process creation token changed; refusing stop")
	}
	if err = checkOtherGames(exe, state.PID); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	var code uint32
	if err = windows.GetExitCodeProcess(h, &code); err != nil {
		return err
	}
	if code != 259 {
		return g.waitCapture(ctx)
	}
	if hard {
		err = windows.TerminateProcess(h, 1)
	} else {
		err = requestClose(pid)
	}
	if err != nil {
		return err
	}
	for {
		result, e := windows.WaitForSingleObject(h, 100)
		if e != nil {
			return e
		}
		if result == windows.WAIT_OBJECT_0 {
			return g.waitCapture(ctx)
		}
		if result != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("unexpected process wait result %d", result)
		}
		if err = ctx.Err(); err != nil {
			return fmt.Errorf("identified process did not exit after stop request: %w", err)
		}
	}
}

// Use a single callback for the lifetime of the service. EnumWindows is synchronous.
type closeRequest struct {
	pid  uint32
	sent bool
	err  error
}

var postMessage = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
var closeWindow = windows.NewCallback(func(hwnd windows.HWND, param *closeRequest) uintptr {
	var owner uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &owner); err == nil && owner == param.pid && !param.sent {
		const wmClose = 0x0010
		ok, _, err := postMessage.Call(uintptr(hwnd), wmClose, 0, 0)
		if ok == 0 {
			param.err = err
		} else {
			param.sent = true
		}
	}
	return 1
})

func requestClose(pid uint32) error {
	req := closeRequest{pid: pid}
	if err := windows.EnumWindows(closeWindow, unsafe.Pointer(&req)); err != nil { // #nosec G103 -- Synchronous enumeration borrows a pointer-free request only during this call.
		return err
	}
	if req.sent {
		return nil
	}
	if req.err != nil {
		return fmt.Errorf("request DayZ window close: %w", req.err)
	}
	return errors.New("managed DayZ process has no top-level window; cannot request graceful shutdown")
}
