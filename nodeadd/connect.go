package nodeadd

import (
	"context"
	"fmt"
	"strings"
)

// Start outcomes reported by StartAgent.
const (
	Started   = "started"    // the agent was (re)started
	NotJoined = "not joined" // the machine holds no agent credential
	NoAgent   = "no agent"   // no agent binary was found
)

// StartScript starts an already-joined agent on a machine the way it was
// installed: the systemd user unit or LaunchAgent `haco node add` sets up,
// else a background `agent run` (or `haco agent run`). It never joins: a
// machine without a saved credential is reported, not enrolled. Output
// ends with one HACO_* line saying what happened.
func StartScript(agentPath string) string {
	return dockerPath + `
export PATH="$PATH:$HOME/go/bin:$HOME/.haco/bin"
ls "$HOME"/.haco/agent-credentials/*.json >/dev/null 2>&1 || { echo HACO_NOT_JOINED; exit 0; }
if command -v systemctl >/dev/null 2>&1 && [ -f "$HOME/.config/systemd/user/haco-agent.service" ]; then
  systemctl --user restart haco-agent || exit 1
  echo "HACO_STARTED systemd user service haco-agent"
  exit 0
fi
if [ -f "$HOME/Library/LaunchAgents/co.haco.agent.plist" ]; then
  launchctl bootout "gui/$(id -u)/co.haco.agent" 2>/dev/null
  launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/co.haco.agent.plist" || exit 1
  echo "HACO_STARTED LaunchAgent co.haco.agent"
  exit 0
fi
set -- 
for candidate in ` + shellQuote(agentPath) + ` "$HOME/.haco/bin/agent" "$(command -v agent 2>/dev/null)"; do
  if [ -n "$candidate" ] && [ -x "$candidate" ]; then set -- "$candidate" run; break; fi
done
if [ $# -eq 0 ] && command -v haco >/dev/null 2>&1; then set -- "$(command -v haco)" agent run; fi
[ $# -eq 0 ] && { echo HACO_NO_AGENT; exit 0; }
mkdir -p "$HOME/.haco/logs"
pkill -f "$1 .*run" 2>/dev/null && sleep 1
nohup "$@" >>"$HOME/.haco/logs/agent.log" 2>&1 </dev/null &
echo "HACO_STARTED $* (log: ~/.haco/logs/agent.log)"
`
}

// StartAgent runs StartScript on r and reads its outcome. detail says how
// it was started, or why not.
func StartAgent(ctx context.Context, r Runner, agentPath string) (outcome, detail string, err error) {
	out, err := r.Run(ctx, StartScript(agentPath))
	if err != nil {
		return "", strings.TrimSpace(out), err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "HACO_NOT_JOINED":
			return NotJoined, "no agent credential on that machine; join it with haco agent join", nil
		case line == "HACO_NO_AGENT":
			return NoAgent, "no agent binary found; set its path with haco node ssh <id> <target> --agent PATH", nil
		case strings.HasPrefix(line, "HACO_STARTED "):
			return Started, strings.TrimPrefix(line, "HACO_STARTED "), nil
		}
	}
	return "", strings.TrimSpace(out), fmt.Errorf("unexpected output from the start script")
}
