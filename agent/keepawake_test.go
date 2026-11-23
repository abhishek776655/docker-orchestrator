package agent

import (
	"os/exec"
	"testing"
	"time"
)

func fakeAwake(t *testing.T) (*keepAwake, *int) {
	t.Helper()
	started := 0
	k := &keepAwake{
		command: func(pid int) *exec.Cmd {
			started++
			return exec.Command("sleep", "30")
		},
		lookPath: func(string) (string, error) { return "/bin/sleep", nil },
	}
	t.Cleanup(func() { k.Set(false) })
	return k, &started
}

func TestKeepAwakeHoldsWhileActiveAndReleasesWhenIdle(t *testing.T) {
	k, started := fakeAwake(t)
	k.Set(true)
	k.Set(true) // already holding: no second inhibitor
	if *started != 1 || k.cmd == nil {
		t.Fatalf("started %d, cmd %v", *started, k.cmd)
	}
	proc := k.cmd.Process
	k.Set(false)
	if k.cmd != nil {
		t.Fatal("not released")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if proc.Signal(nil) != nil {
			break // the process is gone
		}
		time.Sleep(20 * time.Millisecond)
	}
	k.Set(false) // releasing twice is harmless
	k.Set(true)  // and it can hold again
	if *started != 2 || k.cmd == nil {
		t.Fatalf("restart: started %d", *started)
	}
}

func TestKeepAwakeGivesUpOnceWhenTheToolIsMissing(t *testing.T) {
	k := &keepAwake{
		command:  func(int) *exec.Cmd { return exec.Command("caffeinate-not-here") },
		lookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	}
	k.Set(true)
	if k.cmd != nil || !k.gaveUp {
		t.Fatal("should have given up quietly")
	}
	k.Set(true) // no retry storm, no panic
}

func TestKeepAwakeCanBeTurnedOff(t *testing.T) {
	t.Setenv("HACO_KEEP_AWAKE", "0")
	k, started := fakeAwake(t)
	k.Set(true)
	if *started != 0 || k.cmd != nil {
		t.Fatal("HACO_KEEP_AWAKE=0 must keep it off")
	}
}

func TestKeepAwakeHasNoInhibitorOnUnknownSystems(t *testing.T) {
	k := &keepAwake{command: func(int) *exec.Cmd { return nil }}
	k.Set(true)
	if k.cmd != nil || !k.gaveUp {
		t.Fatal("no command means nothing to hold")
	}
}

func TestSleepGapReportsALongSilenceOnceAndKeepsTheLargest(t *testing.T) {
	var g sleepGap
	t0 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	g.tick(t0)
	g.tick(t0.Add(5 * time.Second)) // an ordinary beat
	if g.pending() != 0 {
		t.Fatalf("ordinary beat reported %d", g.pending())
	}
	g.tick(t0.Add(5*time.Second + 2*time.Hour)) // the lid was closed
	if g.pending() != 7200 {
		t.Fatalf("pending = %d, want 7200", g.pending())
	}
	// The report failed and another long gap passed: keep the larger.
	g.tick(t0.Add(5*time.Second + 2*time.Hour + time.Minute))
	if g.pending() != 7200 {
		t.Fatalf("pending = %d, the larger unreported gap should stay", g.pending())
	}
	g.reported()
	if g.pending() != 0 {
		t.Fatal("a reported gap must clear")
	}
}
