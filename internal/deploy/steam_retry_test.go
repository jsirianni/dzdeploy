package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestSteamUpdateHelper(t *testing.T) {
	switch os.Getenv("DZDEPLOY_STEAM_UPDATE_TEST") {
	case "offline":
		if _, err := fmt.Fprint(os.Stdout, "private-account\nERROR (No Connection)\nUnloading Steam API...OK\n"); err != nil {
			t.Fatal(err)
		}
	case "timeout":
		if _, err := fmt.Fprint(os.Stderr, "ERROR! Download item 123 failed (Timeout)."); err != nil {
			t.Fatal(err)
		}
	case "unknown":
		if _, err := fmt.Fprint(os.Stderr, "private-account"); err != nil {
			t.Fatal(err)
		}
	default:
		return
	}
	os.Exit(5)
}

func TestSteamUpdateFailure(t *testing.T) {
	game := NativeGame{Config: HostConfig{StateDir: t.TempDir()}}
	for _, mode := range []string{"offline", "timeout", "unknown"} {
		t.Setenv("DZDEPLOY_STEAM_UPDATE_TEST", mode)
		err := game.run(t.Context(), os.Args[0], "-test.run=^TestSteamUpdateHelper$")
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 5 || errors.Is(err, ErrSteamTransient) != (mode != "unknown") {
			t.Fatalf("%s: incorrect classification or lost exit code: %v", mode, err)
		}
		if strings.Contains(err.Error(), "private-account") || strings.Contains(err.Error(), "Download item") {
			t.Fatalf("%s: exposed raw Steam output", mode)
		}
	}
}

func TestTransientSteamFailure(t *testing.T) {
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Minute))
	defer stop()
	exit := &exec.ExitError{}
	const offline = "ERROR (No Connection)"
	for _, tc := range []struct {
		ctx    context.Context
		err    error
		output string
		want   bool
	}{
		{ctx, exit, "ERROR (Service Unavailable)", true},
		{expired, exit, "Downloading...", true},
		{expired, exit, "Enter Steam Guard code:", false},
		{ctx, exit, offline + "\nERROR (Invalid Password)", false},
		{ctx, exit, "Disk write failure\n" + offline, false},
		{ctx, exit, "ERROR (Access Denied)", false},
		{ctx, errors.Join(exit, &captureFailure{io.ErrShortWrite}), offline, false},
		{ctx, os.ErrNotExist, offline, false},
		{canceled, exit, offline, false},
	} {
		if got := transientSteamFailure(tc.ctx, tc.err, tc.output); got != tc.want {
			t.Errorf("output %q, context %v: transient = %v, want %v", tc.output, tc.ctx.Err(), got, tc.want)
		}
	}
}
