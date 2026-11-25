package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

// connectResult mirrors controlplane.ConnectResult.
type connectResult struct {
	Node    string `json:"node"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail"`
}

// connectCmd implements `haco connect [node...]`: start the agent of every
// known node (or just the named ones) that is not heartbeating, over SSH,
// with the credential it already holds. The control plane does the work,
// so the web console's Connect buttons behave the same.
func connectCmd(baseURL string, args []string) error {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("unexpected flag %q\nusage: haco connect [node...]", a)
		}
	}
	if len(args) == 0 {
		fmt.Println("connecting every known node (nodes that are off show as unreachable)...")
	} else {
		fmt.Printf("connecting %s...\n", strings.Join(args, ", "))
	}
	body, _ := json.Marshal(map[string][]string{"nodes": args})
	// Each node gets a short SSH timeout and up to 45 s to report in, all at once.
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Post(baseURL+"/v1/admin/nodes/connect", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("reach the control plane at %s (start it with haco start): %w", baseURL, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			return fmt.Errorf("the running control plane predates haco connect; run ./install.sh, then haco stop-cluster and haco start")
		}
		return fmt.Errorf("connect: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var out struct {
		Results []connectResult `json:"results"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	printConnectResults(out.Results)
	return nil
}

func printConnectResults(results []connectResult) {
	if len(results) == 0 {
		fmt.Println("no nodes to connect")
		return
	}
	width := 0
	for _, r := range results {
		width = max(width, len(r.Node))
	}
	ok := 0
	for _, r := range results {
		line := fmt.Sprintf("  %-*s  %s", width, r.Node, colorConnect(r.Outcome))
		if r.Detail != "" {
			line += " (" + r.Detail + ")"
		}
		fmt.Println(line)
		if r.Outcome == "connected" || r.Outcome == "already running" {
			ok++
		}
	}
	fmt.Printf("%d of %d nodes up\n", ok, len(results))
}

func colorConnect(outcome string) string {
	switch outcome {
	case "connected", "already running":
		return "\033[32m" + outcome + "\033[0m"
	case "unreachable over SSH", "no SSH target", "not joined":
		return "\033[33m" + outcome + "\033[0m"
	default:
		return "\033[31m" + outcome + "\033[0m"
	}
}

// setNodeSSH implements `haco node ssh <id> <user@host[:port]> [--ssh-key FILE]
// [--agent PATH]` and `haco node ssh <id> --clear`.
func setNodeSSH(baseURL string, args []string) error {
	const usage = "usage: haco node ssh <id> <user@host[:port]> [--ssh-key FILE] [--agent PATH]\n       haco node ssh <id> --clear"
	if len(args) < 2 {
		return fmt.Errorf("%s", usage)
	}
	id := args[0]
	req := map[string]string{}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--clear":
			req["target"] = ""
		case "--ssh-key", "--agent":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value\n%s", args[i], usage)
			}
			key := map[string]string{"--ssh-key": "key", "--agent": "agent_path"}[args[i]]
			req[key] = args[i+1]
			i++
		default:
			if strings.HasPrefix(args[i], "-") || req["target"] != "" {
				return fmt.Errorf("unexpected argument %q\n%s", args[i], usage)
			}
			req["target"] = args[i]
		}
	}
	if _, set := req["target"]; !set {
		return fmt.Errorf("%s", usage)
	}
	body, _ := json.Marshal(req)
	return post(baseURL, "/v1/admin/nodes/"+neturl.PathEscape(id)+"/ssh", body)
}

// recordSSHTarget saves how `haco node add` reached a node, so `haco connect`
// can start its agent later. Failure only costs that convenience.
func recordSSHTarget(baseURL, id, target, port, key string) {
	if port != "" {
		target += ":" + port
	}
	body, _ := json.Marshal(map[string]string{"target": target, "key": key})
	if err := postQuiet(baseURL, "/v1/admin/nodes/"+neturl.PathEscape(id)+"/ssh", body); err != nil {
		fmt.Printf("  note: could not record the SSH target for haco connect (%v); set it with: haco node ssh %s %s\n", err, id, target)
	}
}
