package deploy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	retryLaunch = "launch"
	retryDZSA   = "dzsa"
	stableRun   = 5 * time.Minute
)

var errEarlyExit = errors.New("game exited before becoming healthy")

// RetryState is persisted alongside the process identity. Paused always wins.
type RetryState struct {
	Kind     string    `json:"kind"`
	Attempts int       `json:"attempts"`
	NextAt   time.Time `json:"nextAt"`
	Error    string    `json:"error"`
}

func retryDelay(attempt int) time.Duration {
	delays := [...]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}
	delay := delays[min(max(attempt-1, 0), len(delays)-1)]
	// Spread retries across hosts without exceeding the 15 minute cap.
	var jitter [1]byte
	if _, err := rand.Read(jitter[:]); err != nil {
		return delay
	}
	return delay - delay*time.Duration(jitter[0])/2550
}

func (s *State) schedule(kind string, now time.Time, err error) {
	attempt := 1
	if s.Retry != nil && s.Retry.Kind == kind {
		attempt = s.Retry.Attempts + 1
	}
	if kind == retryLaunch {
		attempt = max(attempt, s.ShortRuns)
	}
	s.Paused = false
	s.Retry = &RetryState{Kind: kind, Attempts: attempt, NextAt: now.Add(retryDelay(attempt)), Error: err.Error()}
}

func (a *Agent) localReady(commit string) {
	s := &a.Store.State
	s.RunningCommit = commit
	s.ReadyAt = time.Now().UTC()
	s.RestartRequired = false
	s.Paused = false
	s.Error = ""
	s.Retry = nil
}

// Verification can finish after the original operation has already failed.
// Complete the enrollment and rollback receipt without rewriting its result.
func (a *Agent) recordSuccess() error {
	c := a.Store.Config
	needed, err := provisioningNeeded(c)
	if err != nil {
		return err
	}
	if needed {
		if err := finishProvisioning(c); err != nil {
			return err
		}
	}
	m := a.Store.State.Installed
	return WriteJSON(filepath.Join(c.StateDir, "releases", m.ID+".success.json"), m)
}

// Only retry recognized, safe failures. A live game with a failed public
// check needs verification, never another launch or a configuration rollback.
func (a *Agent) retryStartup(ctx context.Context, r *Result, err error, retryExit bool) bool {
	s := &a.Store.State
	if ctx.Err() != nil || s.Installed == nil {
		return false
	}
	switch {
	case errors.Is(err, ErrDZSAUnconfirmed) && a.Game.Alive(*s):
		a.localReady(r.Commit)
		s.schedule(retryDZSA, time.Now().UTC(), err)
		r.Recovery = "game left running with installed configuration; DZSA verification will retry"
	case errors.Is(err, ErrSteamTransient) || (retryExit && errors.Is(err, errEarlyExit)):
		if a.Game.Alive(*s) {
			return false
		}
		s.schedule(retryLaunch, time.Now().UTC(), err)
		r.Recovery = "automatic retry scheduled for the installed release"
	default:
		return false
	}
	return true
}

// recoverLaunch closes its own result even on failure. Leaving it "running"
// would cause the next service start to treat it as interrupted maintenance.
func (a *Agent) recoverLaunch(ctx context.Context, req Request, previous *Manifest) (string, error) {
	if err := a.stopMode(ctx, req.Hard); err != nil {
		return "", err
	}
	b, err := LoadBundle(packagePath(a.Store.Config.StateDir, previous.ID), req.Target)
	if err != nil {
		return "", err
	}
	r := Result{Version: Protocol, ID: NewID(), Target: req.Target, Commit: previous.Commit, Status: "running", Cause: "recovery"}
	if err = a.start(ctx, b, &r, false); err != nil {
		r.Status, r.Error = "failed", err.Error()
		if a.retryStartup(ctx, &r, err, true) {
			err = nil
		}
		return r.Recovery, errors.Join(err, a.progress(&r, "failed"))
	}
	r.Status = "succeeded"
	return "previous configuration recovered; DayZ/mod updates were not reverted", a.progress(&r, "complete")
}

// supervise runs after inbox processing. Backoff never sleeps in the request
// loop, and each automatic launch has its own immutable operation result.
func (a *Agent) supervise(ctx context.Context, now time.Time) error {
	s := &a.Store.State
	if ctx.Err() != nil || s.Paused || s.Installed == nil {
		return nil
	}
	if a.Game.Alive(*s) {
		if s.Retry != nil && s.Retry.Kind == retryDZSA && !now.Before(s.Retry.NextAt) {
			return a.recheckPublic(ctx, now)
		}
		return nil
	}
	for _, name := range []string{"journal.json", "restore.json"} {
		if _, err := os.Stat(filepath.Join(a.Store.Config.StateDir, name)); !os.IsNotExist(err) {
			return fmt.Errorf("cannot confirm recovery complete for %s; automatic launch blocked", name)
		}
	}
	if s.PID != 0 {
		a.event("exit", "unknown", nil)
	}
	s.PID, s.ProcessToken, s.RunningCommit, s.DZSA = 0, "", "", nil
	if s.Retry != nil && s.Retry.Kind == retryDZSA {
		s.Retry = nil
	}
	if !s.ReadyAt.IsZero() {
		uptime := now.Sub(s.ReadyAt)
		s.ReadyAt = time.Time{}
		if uptime < stableRun {
			s.ShortRuns++
			s.schedule(retryLaunch, now, errors.New("game exited within five minutes of readiness"))
			s.Phase = "retrying"
			return a.Store.Save()
		}
		s.ShortRuns = 0
	}
	if s.Retry != nil && now.Before(s.Retry.NextAt) {
		return nil
	}
	r := Result{Version: Protocol, ID: NewID(), Target: s.Target, Status: "running", Cause: "automatic", Commit: s.Installed.Commit}
	b, err := LoadBundle(packagePath(a.Store.Config.StateDir, s.Installed.ID), s.Target)
	if err == nil {
		err = a.start(ctx, b, &r, true)
	}
	if err == nil {
		err = a.recordSuccess()
	}
	if err != nil {
		if !a.retryStartup(ctx, &r, err, true) {
			s.Paused = true
			s.Retry = nil
		}
		s.Error = err.Error()
		r.Status, r.Error = "failed", err.Error()
		a.event("failure", r.Cause, &r)
		return a.progress(&r, "failed")
	}
	r.Status = "succeeded"
	if err = a.progress(&r, "complete"); err != nil {
		return err
	}
	if err = a.Store.Retain(); err != nil {
		r.Recovery = "automatic launch completed; retention cleanup needs attention: " + err.Error()
		return WriteJSON(a.resultPath(r.ID), r)
	}
	return nil
}

func (a *Agent) recheckPublic(ctx context.Context, now time.Time) error {
	s := &a.Store.State
	if s.RestartRequired || s.Installed.Commit != s.RunningCommit {
		s.Retry = nil
		return a.Store.Save()
	}
	report, err := a.Game.Healthy(ctx, s.Installed.Launcher)
	if ctx.Err() != nil || !a.Game.Alive(*s) {
		return nil
	}
	// A different operation may have failed while discovery was pending.
	ownError := s.Error == s.Retry.Error
	if err == nil {
		err = a.recordSuccess()
	}
	if err != nil {
		s.schedule(retryDZSA, now, err)
		if ownError {
			s.Error = err.Error()
		}
	} else {
		s.DZSA, s.Retry = report, nil
		if ownError {
			s.Error = ""
			s.Phase = "complete"
		}
		a.event("ready", "automatic", nil)
	}
	return a.Store.Save()
}
