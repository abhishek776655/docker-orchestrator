# haco node

Turns this machine into a worker for a haco cluster. Docker must be running.

1. Install, with one command:

       curl -fsSL https://raw.githubusercontent.com/abhishek776655/docker-orchestrator/main/get.sh | sh -s -- --node

   (it puts `agent` and `haco` in `~/.local/bin`), or unpack this bundle
   (macOS or Linux, same CPU type as the bundle) and use `./agent`, `./haco`:

       mkdir -p ~/haco && tar -xzf haco-node_*.tar.gz -C ~/haco && cd ~/haco

2. On the control-plane machine, get a join command (valid 10 minutes):

       haco node join-token

   or use **Add node** in the web console.

3. Join and run this node:

       ./agent join '<token>'

   The token carries the control plane's address, so this machine must be
   able to reach it (port 8443) on the network.

4. Keep it running across reboots and logouts (optional):

       ./haco service install agent

   After the first join, `./agent run` restarts it without a token.
   Logs: `~/.haco/logs/agent.log` (macOS), `journalctl --user -u haco-agent` (Linux).
