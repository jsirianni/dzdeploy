//go:build windows

package deploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeHardStopExactIdentity(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "DayZServer_x64.exe")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", exe, "./testdata/window-server")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	child := exec.Command(exe)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	token, err := processToken(child.Process.Pid, exe)
	if err != nil {
		t.Fatal(err)
	}
	g := NativeGame{Config: HostConfig{InstallDir: dir}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = g.HardStop(ctx, State{PID: child.Process.Pid, ProcessToken: "reused"}); err == nil {
		t.Fatal("reused PID accepted")
	}
	if _, err = processToken(child.Process.Pid, exe); err != nil {
		t.Fatal("wrong identity was killed")
	}
	if err = g.Stop(ctx, State{PID: child.Process.Pid, ProcessToken: token}); err == nil {
		t.Fatal("windowless process accepted close request")
	}
	if !g.Alive(State{PID: child.Process.Pid, ProcessToken: token}) {
		t.Fatal("ordinary stop killed windowless process")
	}
	// A second process in the same installation must prevent any termination.
	other := exec.Command(exe)
	if err = other.Start(); err != nil {
		t.Fatal(err)
	}
	if err = g.HardStop(ctx, State{PID: child.Process.Pid, ProcessToken: token}); err == nil {
		_ = other.Process.Kill()
		_ = other.Wait()
		t.Fatal("duplicate process accepted")
	}
	_ = other.Process.Kill()
	_ = other.Wait()
	if _, err = processToken(child.Process.Pid, exe); err != nil {
		t.Fatal("original was killed on duplicate refusal")
	}
	if err = g.HardStop(ctx, State{PID: child.Process.Pid, ProcessToken: token}); err != nil {
		t.Fatal(err)
	}
	if g.Alive(State{PID: child.Process.Pid, ProcessToken: token}) {
		t.Fatal("identified process still alive")
	}

	// A hidden top-level window acknowledges WM_CLOSE by exiting successfully.
	ready := filepath.Join(dir, "ready")
	window := exec.CommandContext(ctx, exe, "window")
	window.Dir = dir
	if err = window.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if window.ProcessState == nil {
			cancel()
			if e := window.Wait(); e != nil {
				t.Log(e)
			}
		}
	}()
	for {
		if _, e := os.Stat(ready); e == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("hidden window never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	pid := window.Process.Pid
	token, err = processToken(pid, exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Stop(ctx, State{PID: pid, ProcessToken: token}); err != nil {
		t.Fatal(err)
	}
	if err = window.Wait(); err != nil {
		t.Fatal(err)
	}
}
