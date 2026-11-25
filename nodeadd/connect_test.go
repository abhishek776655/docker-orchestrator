package nodeadd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// localRunner runs scripts with sh on this machine under a throwaway HOME,
// so StartScript is tested by running it, not by reading it.
type localRunner struct{ home string }

func (l localRunner) Run(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Env = []string{"HOME=" + l.home, "PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (l localRunner) Copy(context.Context, string, string) error { return errors.New("not used") }

func joinedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".haco", "agent-credentials")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "n1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestStartAgentRefusesAMachineThatNeverJoined(t *testing.T) {
	outcome, _, err := StartAgent(t.Context(), localRunner{home: t.TempDir()}, "")
	if err != nil || outcome != NotJoined {
		t.Fatalf("outcome %q, err %v", outcome, err)
	}
}

func TestStartAgentRunsTheAgentInTheBackground(t *testing.T) {
	home := joinedHome(t)
	marker := filepath.Join(home, "ran")
	fake := filepath.Join(home, "fake-agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" > '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	outcome, detail, err := StartAgent(t.Context(), localRunner{home: home}, fake)
	if err != nil || outcome != Started || !strings.Contains(detail, fake+" run") {
		t.Fatalf("outcome %q, detail %q, err %v", outcome, detail, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(marker); err == nil {
			if strings.TrimSpace(string(b)) != "run" {
				t.Fatalf("agent ran with %q", b)
			}
			if _, err := os.Stat(filepath.Join(home, ".haco", "logs", "agent.log")); err != nil {
				t.Fatalf("no agent log: %v", err)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the agent never ran")
}

func TestStartAgentSaysWhenThereIsNoAgent(t *testing.T) {
	for _, p := range []string{"/usr/local/bin/agent", "/usr/local/bin/haco", "/opt/homebrew/bin/agent", "/opt/homebrew/bin/haco"} {
		if _, err := os.Stat(p); err == nil {
			t.Skipf("%s exists on this machine, so the script would find it", p)
		}
	}
	outcome, _, err := StartAgent(t.Context(), localRunner{home: joinedHome(t)}, "/nonexistent/agent")
	if err != nil || outcome != NoAgent {
		t.Fatalf("outcome %q, err %v", outcome, err)
	}
}

func TestStartScriptQuotesTheAgentPath(t *testing.T) {
	if !strings.Contains(StartScript("/x/it's here"), `'/x/it'\''s here'`) {
		t.Fatal("agent path is not shell-quoted")
	}
}

func TestParseTarget(t *testing.T) {
	cases := []struct{ in, target, port string }{
		{"me@mac-mini.local", "me@mac-mini.local", ""},
		{"me@10.0.0.4:2222", "me@10.0.0.4", "2222"},
		{"box", "box", ""},
	}
	for _, c := range cases {
		target, port, err := ParseTarget(c.in)
		if err != nil || target != c.target || port != c.port {
			t.Errorf("%q: %q %q %v", c.in, target, port, err)
		}
	}
	for _, bad := range []string{"", "-oProxyCommand=evil", "me@-oProxyCommand=x", "me@host:99999", "me@host name", "me@host;rm"} {
		if _, _, err := ParseTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestIsConnectErrorOnlyForSSHItself(t *testing.T) {
	err255 := exec.Command("sh", "-c", "exit 255").Run()
	err1 := exec.Command("sh", "-c", "exit 1").Run()
	if !IsConnectError(err255) || IsConnectError(err1) || IsConnectError(errors.New("x")) {
		t.Fatal("misclassified")
	}
}

func TestBatchSSHNeverPrompts(t *testing.T) {
	args := strings.Join(SSH{Target: "me@h", Batch: true}.sshArgs(), " ")
	if !strings.Contains(args, "BatchMode=yes") || !strings.Contains(args, "ConnectTimeout=5") {
		t.Fatalf("args = %s", args)
	}
}
