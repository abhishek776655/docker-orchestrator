package agent

import (
	"bufio"
	"context"
	"crypto/md5"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestHelperConnEndsWhenTheServerCloses is an opt-in check against the local
// Docker daemon (HACO_DOCKER_TEST=1). It dials a server through the helper
// container, the path Docker Desktop takes, and checks that the server
// closing its end reaches the caller as EOF. Without that, a port-forward
// leaves the client holding a connection that looks open but goes nowhere,
// and a browser that reuses it waits forever.
func TestHelperConnEndsWhenTheServerCloses(t *testing.T) {
	if os.Getenv("HACO_DOCKER_TEST") != "1" {
		t.Skip("set HACO_DOCKER_TEST=1 to run against the local Docker daemon")
	}
	ctx := context.Background()
	d, err := NewDocker("itest-node", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const netName = "haco-helper-itest"
	const server = "haco-helper-itest-server"
	_ = exec.Command("docker", "rm", "-f", server).Run()
	_ = exec.Command("docker", "network", "rm", netName).Run()
	if out, err := exec.Command("docker", "network", "create", netName).CombinedOutput(); err != nil {
		t.Fatalf("network create: %v %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", server).Run()
		_ = exec.Command("docker", "network", "rm", netName).Run()
	})
	// A server that answers one line, keeps the connection idle for three
	// seconds, then closes it, as gunicorn does with an idle keep-alive.
	script := `nc -lk -p 8080 -e sh -c 'read l; echo "got $l"; sleep 3'`
	if out, err := exec.Command("docker", "run", "-d", "--name", server, "--network", netName,
		forwarderImage(), "sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("start server: %v %s", err, out)
	}
	ip, err := exec.Command("docker", "inspect", "-f", "{{(index .NetworkSettings.Networks \""+netName+"\").IPAddress}}", server).Output()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)

	conn, err := d.dialThroughHelper(ctx, netName, strings.TrimSpace(string(ip)), 8080)
	if err != nil {
		t.Fatalf("dialThroughHelper: %v", err)
	}
	defer conn.Close()

	sent := time.Now()
	if _, err := io.WriteString(conn, "ping\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil || line != "got ping\n" {
		t.Fatalf("first line: %q %v", line, err)
	}
	if took := time.Since(sent); took > 2*time.Second {
		t.Fatalf("the answer took %s: bytes are held until the connection closes", took)
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, r)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read after the server closed: %v (want a clean EOF)", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the server closed the connection but the helper connection never reported EOF")
	}
}

// TestDialContainerPortStopsTryingAnUnroutableAddress is an opt-in check
// against the local Docker daemon (HACO_DOCKER_TEST=1). Where container
// addresses cannot be reached from this process (Docker Desktop), the
// first forward pays the direct dial's timeout; later ones must not.
func TestDialContainerPortStopsTryingAnUnroutableAddress(t *testing.T) {
	if os.Getenv("HACO_DOCKER_TEST") != "1" {
		t.Skip("set HACO_DOCKER_TEST=1 to run against the local Docker daemon")
	}
	ctx := context.Background()
	d, err := NewDocker("itest-node", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const key = "helperitest/echo/latest"
	const netName = "haco-helper-itest2"
	name := ContainerName(key)
	_ = exec.Command("docker", "rm", "-f", name).Run()
	_ = exec.Command("docker", "network", "rm", netName).Run()
	if out, err := exec.Command("docker", "network", "create", netName).CombinedOutput(); err != nil {
		t.Fatalf("network create: %v %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
		_ = exec.Command("docker", "network", "rm", netName).Run()
	})
	if out, err := exec.Command("docker", "run", "-d", "--name", name, "--network", netName,
		forwarderImage(), "sh", "-c", `nc -lk -p 8080 -e echo hello`).CombinedOutput(); err != nil {
		t.Fatalf("start server: %v %s", err, out)
	}
	time.Sleep(500 * time.Millisecond)

	dial := func() time.Duration {
		start := time.Now()
		conn, err := d.DialContainerPort(ctx, key, 8080)
		if err != nil {
			t.Fatalf("DialContainerPort: %v", err)
		}
		line, err := bufio.NewReader(conn).ReadString('\n')
		took := time.Since(start)
		conn.Close()
		if err != nil || line != "hello\n" {
			t.Fatalf("read: %q %v", line, err)
		}
		return took
	}
	first := dial()
	if !d.noDirectDial.Load() {
		t.Skipf("container addresses are routable here (first dial %s): nothing to skip", first)
	}
	if second := dial(); second >= directDialTimeout {
		t.Fatalf("second dial took %s (first %s): it waited out the direct dial again", second, first)
	} else {
		t.Logf("first dial %s, second %s", first, second)
	}
}

// TestForwarderPassesClosesBothWays is an opt-in check against the local
// Docker daemon (HACO_DOCKER_TEST=1). A service calling another node's
// service through a forwarder must hear at once when that service closes the
// connection (an idle keep-alive ending), and the service must hear when the
// caller goes away, or both ends pile up connections that look open.
func TestForwarderPassesClosesBothWays(t *testing.T) {
	if os.Getenv("HACO_DOCKER_TEST") != "1" {
		t.Skip("set HACO_DOCKER_TEST=1 to run against the local Docker daemon")
	}
	ctx := context.Background()
	d, err := NewDocker("itest-node", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const project = "fwdcloseitest"
	netName := projectNetworkName(project)
	const server = "haco-fwdclose-itest-server"
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	_ = exec.Command("docker", "rm", "-f", server).Run()
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", server).Run()
		_ = d.RemoveForwardersExcept(ctx, map[string]bool{})
		_ = exec.Command("docker", "network", "rm", netName).Run()
	})
	if err := d.EnsureNetwork(ctx, netName); err != nil {
		t.Fatal(err)
	}
	// Port 8080 answers a line, then closes after three seconds idle. Port 8081
	// never closes on its own and writes "closed" to /log once its caller
	// has gone. Port 8082 serves a 1 MiB file over HTTP and closes.
	run("run", "-d", "--name", server, "--network", netName, forwarderImage(), "sh", "-c",
		`mkdir -p /w && head -c 1048576 /dev/urandom >/w/big && md5sum </w/big >/w/big.md5
		 httpd -p 8082 -h /w
		 nc -lk -p 8080 -e sh -c 'read l; echo "got $l"; sleep 3' &
		 nc -lk -p 8081 -e sh -c 'cat >/dev/null; echo closed >>/log'`)
	ip := run("inspect", "-f", "{{(index .NetworkSettings.Networks \""+netName+"\").IPAddress}}", server)
	groups := []forwarderGroup{{Services: []string{"svc"}, Forwards: []forward{
		{Service: "svc", ListenPort: 7000, Target: ip + ":8080"},
		{Service: "svc", ListenPort: 7001, Target: ip + ":8081"},
		{Service: "svc", ListenPort: 7002, Target: ip + ":8082"},
	}}}
	if err := d.SyncForwarders(ctx, project, groups); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)

	// Callers reach the forwarder through a helper container, which passes
	// closes on (TestHelperConnEndsWhenTheServerCloses); BusyBox's nc, the
	// other client at hand, does not.
	fwdIP := run("inspect", "-f", "{{(index .NetworkSettings.Networks \""+netName+"\").IPAddress}}", forwarderName(project, 0))

	// The service closes: the caller sees it within a few seconds.
	conn, err := d.dialThroughHelper(ctx, netName, fwdIP, 7000)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sent := time.Now()
	if _, err := io.WriteString(conn, "ping\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	if line, err := r.ReadString('\n'); err != nil || line != "got ping\n" {
		t.Fatalf("first line through the forwarder: %q %v", line, err)
	}
	if took := time.Since(sent); took > 2*time.Second {
		t.Fatalf("the answer took %s through the forwarder: bytes are held until the connection closes", took)
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, r)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read after the service closed: %v (want a clean EOF)", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the service closed after about 3s but the caller was never told")
	}

	// The caller goes away: the service hears it.
	caller, err := d.dialThroughHelper(ctx, netName, fwdIP, 7001)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(caller, "hi\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	caller.Close()
	deadline := time.Now().Add(8 * time.Second)
	for {
		logged, _ := exec.Command("docker", "exec", server, "cat", "/log").Output()
		if strings.Contains(string(logged), "closed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the caller went away but the service never saw its connection close")
		}
		time.Sleep(300 * time.Millisecond)
	}

	// A large answer arrives whole.
	big, err := d.dialThroughHelper(ctx, netName, fwdIP, 7002)
	if err != nil {
		t.Fatal(err)
	}
	defer big.Close()
	if _, err := io.WriteString(big, "GET /big HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := io.ReadAll(big)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(resp), "\r\n\r\n")
	want := strings.Fields(run("exec", server, "cat", "/w/big.md5"))[0]
	if got := fmt.Sprintf("%x", md5.Sum([]byte(body))); len(body) != 1<<20 || got != want {
		t.Fatalf("1 MiB through the forwarder arrived as %d bytes, md5 %s (want %s)", len(body), got, want)
	}

	// No connection left anything running in the forwarder but its
	// listeners.
	time.Sleep(500 * time.Millisecond)
	procs := run("top", forwarderName(project, 0))
	if n := strings.Count(procs, "\n"); n > 4 { // header, sh, three listeners
		t.Fatalf("forwarder still runs per-connection processes:\n%s", procs)
	}
}
