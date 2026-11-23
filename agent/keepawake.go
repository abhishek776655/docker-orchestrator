package agent

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// keepAwake stops the machine sleeping while it runs workloads, by holding a
// platform inhibitor process (caffeinate on macOS, a systemd inhibit lock on
// Linux) that ends by itself if the agent dies. It is released when nothing
// runs, so an idle spare machine can sleep. HACO_KEEP_AWAKE=0 turns it off.
//
// This cannot stop a closed lid from sleeping a laptop that is on battery;
// it covers idle timeouts and, on power, most lid-closed setups.
type keepAwake struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	gaveUp bool

	// command builds the inhibitor for the agent's pid; nil means this OS
	// has none. Replaceable in tests.
	command func(pid int) *exec.Cmd
	// lookPath finds the tool; replaceable in tests.
	lookPath func(string) (string, error)
}

func inhibitCommand(pid int) *exec.Cmd {
	p := strconv.Itoa(pid)
	switch runtime.GOOS {
	case "darwin":
		// -i: no idle sleep; -s: no system sleep on power; -w: until pid exits.
		return exec.Command("caffeinate", "-i", "-s", "-w", p)
	case "linux":
		return exec.Command("systemd-inhibit", "--what=sleep:idle", "--who=haco", "--why=running workloads", "--mode=block",
			"tail", "--pid="+p, "-f", "/dev/null")
	}
	return nil
}

// Set holds the inhibitor while active, and releases it when not.
func (k *keepAwake) Set(active bool) {
	if os.Getenv("HACO_KEEP_AWAKE") == "0" {
		active = false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if active == (k.cmd != nil) || (active && k.gaveUp) {
		return
	}
	if !active {
		k.release()
		return
	}
	build := k.command
	if build == nil {
		build = inhibitCommand
	}
	cmd := build(os.Getpid())
	if cmd == nil {
		k.gaveUp = true
		return
	}
	look := k.lookPath
	if look == nil {
		look = exec.LookPath
	}
	if _, err := look(cmd.Args[0]); err != nil {
		log.Printf("keep-awake: %s not found; this machine may sleep while it runs services", cmd.Args[0])
		k.gaveUp = true
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("keep-awake: %v; this machine may sleep while it runs services", err)
		k.gaveUp = true
		return
	}
	k.cmd = cmd
	go func() { _ = cmd.Wait() }()
	log.Printf("keep-awake: holding the machine awake while it runs services (%s)", cmd.Args[0])
}

func (k *keepAwake) release() {
	if k.cmd == nil {
		return
	}
	_ = k.cmd.Process.Kill()
	k.cmd = nil
	log.Printf("keep-awake: released; nothing is running here")
}

// formFactor says "laptop" when the machine has a battery, else "desktop".
func formFactor() string {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("pmset", "-g", "batt").Output()
		if err == nil && strings.Contains(strings.ToLower(string(out)), "internalbattery") {
			return "laptop"
		}
	case "linux":
		if m, _ := filepath.Glob("/sys/class/power_supply/BAT*"); len(m) > 0 {
			return "laptop"
		}
	}
	return "desktop"
}

// updateKeepAwake holds the machine awake exactly while a managed container
// is running here.
func (a *Agent) updateKeepAwake(ctx context.Context) {
	managed, err := a.docker.ManagedContainers(ctx)
	if err != nil {
		return // leave things as they are
	}
	running := false
	for _, c := range managed {
		if c.Running {
			running = true
			break
		}
	}
	a.awake.Set(running)
}

// sleepGap notices that the agent's own loop did not run for a long while,
// which on a laptop means the lid was closed or the machine slept. It uses
// wall-clock time (monotonic clocks stop during sleep).
type sleepGap struct {
	last time.Time
	gap  time.Duration
}

// minSleepGap is the shortest silence reported as a pause.
const minSleepGap = 30 * time.Second

func (g *sleepGap) tick(now time.Time) {
	now = now.Round(0) // drop the monotonic reading
	if !g.last.IsZero() {
		if d := now.Sub(g.last); d >= minSleepGap && d > g.gap {
			g.gap = d
		}
	}
	g.last = now
}

// pending is the silence to report, in whole seconds, or 0.
func (g *sleepGap) pending() int { return int(g.gap / time.Second) }

// reported clears the silence once the control plane has heard about it.
func (g *sleepGap) reported() { g.gap = 0 }
