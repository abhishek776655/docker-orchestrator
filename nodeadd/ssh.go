package nodeadd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// SSH is a Runner that uses the system ssh and scp binaries.
type SSH struct {
	Target string   // user@host
	Args   []string // extra options for both ssh and scp, e.g. -i <key>
	Port   string   // optional port; ssh takes -p, scp takes -P
	// Batch never prompts (for a password or passphrase) and gives up on a
	// machine that does not answer within a few seconds: for connecting
	// many nodes at once from a background process.
	Batch bool
}

func (s SSH) sshArgs() []string {
	a := []string{"-o", "BatchMode=no", "-o", "StrictHostKeyChecking=accept-new"}
	if s.Batch {
		a = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=accept-new"}
	}
	if s.Port != "" {
		a = append(a, "-p", s.Port)
	}
	return append(a, s.Args...)
}

func (s SSH) scpArgs() []string {
	a := []string{"-o", "StrictHostKeyChecking=accept-new"}
	if s.Port != "" {
		a = append(a, "-P", s.Port)
	}
	return append(a, s.Args...)
}

func (s SSH) Run(ctx context.Context, script string) (string, error) {
	args := append(s.sshArgs(), s.Target, "sh", "-c", shellQuote(script))
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func (s SSH) Copy(ctx context.Context, localPath, remotePath string) error {
	args := append(s.scpArgs(), localPath, s.Target+":"+remotePath)
	if out, err := exec.CommandContext(ctx, "scp", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// IsConnectError reports whether err from SSH.Run means ssh itself could
// not reach or log in to the machine (ssh exits 255), as opposed to the
// remote command failing.
func IsConnectError(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 255
}

var targetPattern = regexp.MustCompile(`^([A-Za-z0-9._-]+@)?([A-Za-z0-9][A-Za-z0-9.-]*)(:([0-9]{1,5}))?$`)

// ParseTarget checks a stored SSH target ("user@host", "host",
// "user@host:port") and splits off the port. It refuses anything ssh could
// read as an option, since the target is passed to ssh as an argument.
func ParseTarget(raw string) (target, port string, err error) {
	m := targetPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", "", fmt.Errorf("SSH target %q must look like user@host or user@host:port", raw)
	}
	if m[4] != "" {
		if n, _ := strconv.Atoi(m[4]); n < 1 || n > 65535 {
			return "", "", fmt.Errorf("SSH port %s is out of range", m[4])
		}
	}
	return m[1] + m[2], m[4], nil
}
