package deploy

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type supervisionGame struct {
	*fakeGame
	updates   int
	updateErr error
}

func (g *supervisionGame) Update(ctx context.Context, target Target) error {
	g.updates++
	if g.updateErr != nil {
		return g.updateErr
	}
	return g.fakeGame.Update(ctx, target)
}

func supervisionFixture(t *testing.T) (*Agent, *supervisionGame, time.Time) {
	t.Helper()
	s := testStore(t)
	g := &supervisionGame{fakeGame: &fakeGame{store: s}}
	a := &Agent{Store: s, Game: g}
	if r := a.Process(t.Context(), submitTest(t, s, testBundle(t, nil), false)); r.Status != "succeeded" {
		t.Fatal(r)
	}
	s.State.Paused = false
	return a, g, time.Now().UTC()
}

func superviseAt(t *testing.T, a *Agent, now time.Time) {
	t.Helper()
	if err := a.supervise(t.Context(), now); err != nil {
		t.Fatal(err)
	}
}

func launchRetryAt(t *testing.T, a *Agent, now time.Time, attempts int) time.Time {
	t.Helper()
	s := a.Store.State
	r := s.Retry
	if s.Paused || r == nil || r.Kind != "launch" || r.Attempts != attempts || !r.NextAt.After(now) || r.Error == "" {
		t.Fatalf("want launch retry %d after %v, got %+v paused=%v", attempts, now, r, s.Paused)
	}
	return r.NextAt
}

func TestSupervisionBackoffCapsWithJitter(t *testing.T) {
	for i, limit := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		if delay := retryDelay(i + 1); delay > limit || delay < limit*9/10 {
			t.Fatalf("attempt %d delayed %v, want 90-100%% of %v", i+1, delay, limit)
		}
	}
}

func TestSupervisionSteamRetrySurvivesReopen(t *testing.T) {
	a, g, now := supervisionFixture(t)
	g.updateErr = fmt.Errorf("no connection: %w", ErrSteamTransient)
	superviseAt(t, a, now)
	next := launchRetryAt(t, a, now, 1)
	first := a.Store.State.LastOperation
	var failed Result
	if err := ReadJSON(a.resultPath(first), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.ID != first || failed.Status != "failed" || failed.Error == "" || g.updates != 1 || g.launches != 0 {
		t.Fatalf("first update failure: %+v", failed)
	}
	path := "results/" + first + ".json"
	original := readTest(t, a.Store.Config.StateDir, path)
	reopened, err := OpenStore(a.Store.Config)
	if err != nil {
		t.Fatal(err)
	}
	a = &Agent{Store: reopened, Game: g}
	g.store = reopened
	if got := launchRetryAt(t, a, now, 1); !got.Equal(next) {
		t.Fatalf("retry time changed on restart from %v to %v", next, got)
	}
	superviseAt(t, a, next.Add(-time.Nanosecond))
	if g.updates != 1 || reopened.State.LastOperation != first {
		t.Fatal("retried before deadline")
	}
	superviseAt(t, a, next)
	second := reopened.State.LastOperation
	if second == first || g.updates != 2 || g.launches != 0 {
		t.Fatalf("second update did not get its own operation: %+v", reopened.State)
	}
	due := launchRetryAt(t, a, next, 2)
	g.updateErr = nil
	superviseAt(t, a, due)
	s := reopened.State
	if s.LastOperation == first || s.LastOperation == second || s.Paused || s.Retry != nil || s.Error != "" ||
		s.RunningCommit != s.Installed.Commit || s.RestartRequired || g.updates != 3 || !g.alive || g.launches != 1 {
		t.Fatalf("recovery: %+v events=%v", s, g.events)
	}
	if got := readTest(t, reopened.Config.StateDir, path); got != original {
		t.Fatal("retry rewrote the failed operation")
	}
}

func TestSupervisionPermanentUpdateFailurePauses(t *testing.T) {
	a, g, now := supervisionFixture(t)
	g.updateErr = errors.New("invalid credentials")
	superviseAt(t, a, now)
	superviseAt(t, a, now.Add(24*time.Hour))
	s := a.Store.State
	if !s.Paused || s.Retry != nil || s.Error == "" || g.updates != 1 || g.launches != 0 {
		t.Fatalf("permanent failure did not pause: %+v", s)
	}
}

func TestSupervisionRequestedRestartRetry(t *testing.T) {
	a, g, _ := supervisionFixture(t)
	g.updateErr = ErrSteamTransient
	req := Request{Version: Protocol, Action: "restart", Target: a.Store.Config.Target, ID: NewID()}
	result := a.Process(t.Context(), req)
	if result.Status != "failed" || g.updates != 1 || g.launches != 0 {
		t.Fatalf("expected a failed restart without a fallback launch: %+v events=%v", result, g.events)
	}
	due := launchRetryAt(t, a, result.Updated, 1)
	g.updateErr = nil
	superviseAt(t, a, due)
	if !g.alive || g.launches != 1 || g.updates != 2 || a.Store.State.Retry != nil {
		t.Fatalf("restart retry failed: %+v", a.Store.State)
	}
	replayed := a.Process(t.Context(), req)
	if replayed.Status != "failed" || replayed.Error != result.Error || g.launches != 1 || g.updates != 2 {
		t.Fatalf("redelivery changed the original request: %+v", replayed)
	}
}

func TestPermanentSteamFailureDoesNotLaunchPartialUpdate(t *testing.T) {
	a, g, now := supervisionFixture(t)
	g.updateErr = errors.New("invalid credentials")
	r := a.Process(t.Context(), Request{Version: Protocol, Action: "restart", Target: a.Store.Config.Target, ID: NewID()})
	superviseAt(t, a, now.Add(time.Hour))
	if r.Status != "failed" || !a.Store.State.Paused || a.Store.State.Retry != nil || g.launches != 0 || g.updates != 1 {
		t.Fatalf("unsafe fallback after update failure: %+v, %v", r, g.events)
	}
}

func TestSupervisionCopyOnlyDuringVerification(t *testing.T) {
	a, g, now := supervisionFixture(t)
	superviseAt(t, a, now)
	s := &a.Store.State
	s.schedule(retryDZSA, now, ErrDZSAUnconfirmed)
	due := s.Retry.NextAt
	next := testBundle(t, nil)
	result := a.Process(t.Context(), submitTest(t, a.Store, next, false))
	count := len(g.events)
	superviseAt(t, a, due)
	if result.Status != "succeeded" || !s.RestartRequired || s.Retry != nil || len(g.events) != count || g.launches != 1 {
		t.Fatalf("copy-only must not verify a previous process against new settings: %+v, %v", s, g.events)
	}
}

func TestSupervisionRespectsGuards(t *testing.T) {
	for _, guard := range []string{"paused", "no release", "canceled", "alive", "journal.json", "restore.json"} {
		t.Run(guard, func(t *testing.T) {
			a, g, now := supervisionFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch guard {
			case "paused":
				a.Store.State.Paused = true
			case "no release":
				a.Store.State.Installed = nil
			case "canceled":
				cancel()
			case "alive":
				g.alive = true
			default:
				writeTest(t, a.Store.Config.StateDir, guard, "{}")
			}
			err := a.supervise(ctx, now)
			if guard == "journal.json" || guard == "restore.json" {
				if err == nil {
					t.Fatal("expected recovery blocker")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if g.updates != 0 || g.launches != 0 {
				t.Fatalf("unexpected activity: %v", g.events)
			}
		})
	}
}

func TestSupervisionExitBeforeReady(t *testing.T) {
	a, g, now := supervisionFixture(t)
	g.failFirst = true
	superviseAt(t, a, now)
	due := launchRetryAt(t, a, now, 1)
	superviseAt(t, a, due.Add(-time.Nanosecond))
	if g.launches != 1 || g.alive {
		t.Fatal("unexpected relaunch before deadline")
	}
	superviseAt(t, a, due)
	if g.launches != 2 || !g.alive || a.Store.State.Retry != nil || a.Store.State.Paused {
		t.Fatalf("failed to recover after exit: %+v", a.Store.State)
	}
}

func TestSupervisionShortRunBackoffAndStableRelaunch(t *testing.T) {
	a, g, now := supervisionFixture(t)
	superviseAt(t, a, now)
	for i := 1; i <= 2; i++ {
		ready := a.Store.State.ReadyAt
		if ready.IsZero() || !g.alive {
			t.Fatal("expected ready game")
		}
		g.alive = false
		exit := ready.Add(time.Minute)
		superviseAt(t, a, exit)
		due := launchRetryAt(t, a, exit, i)
		superviseAt(t, a, due.Add(-time.Nanosecond))
		if g.launches != i || a.Store.State.ShortRuns != i {
			t.Fatalf("short run %d did not back off: %+v", i, a.Store.State)
		}
		superviseAt(t, a, due)
	}
	g.alive = false
	superviseAt(t, a, a.Store.State.ReadyAt.Add(3*time.Hour))
	if g.launches != 4 || !g.alive || a.Store.State.ShortRuns != 0 || a.Store.State.Retry != nil {
		t.Fatalf("stable run did not relaunch immediately: %+v", a.Store.State)
	}
}
