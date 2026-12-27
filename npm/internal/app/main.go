package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	walsy "walsy-system1"
)

// v1: stdio relay. Client spawns this binary as its MCP `type:local` command
// and passes the real upstream command in argv. Frames pass through verbatim;
// the advisory decision engine never breaks the stream and never returns 503.
// Flags are package-level so flag.Lookup sees them at init time (acceptance).
var (
	flagTransport   = flag.String("transport", "stdio", "transport: stdio|unix|http|dashboard|tools")
	flagListen      = flag.String("listen", "", "unix socket path or http listen addr")
	flagUpstream    = flag.String("upstream", "", "upstream unix socket path (unix) or http(s) URL (http)")
	flagPrintConfig = flag.Bool("print-client-config", false, "print OpenCode MCP client config and exit")
	flagVersion     = flag.Bool("version", false, "print the release version and exit")
	flagDashboard   = flag.Bool("dashboard", false, "run loopback combo dashboard")
	flagDashboardIn = flag.String("dashboard-listen", "", "also serve the loopback dashboard on this port, so it comes up with the MCP server")
)

// Main is the process entry point; cmd/walsy-system1 only calls this.
func Main() {
	flag.Parse()
	if *flagVersion {
		fmt.Println(currentVersion())
		return
	}
	if *flagPrintConfig {
		fmt.Println(opencodeMCPSnippet("walsy-system1", *flagTransport, *flagListen, *flagUpstream, *flagDashboardIn, flag.Args()))
		return
	}
	if *flagDashboard {
		*flagTransport = "dashboard" // -dashboard is an alias for -transport dashboard
	}
	if err := soModeStartupError(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	mcpOwner := true
	if *flagTransport == "tools" {
		claim, path, err := claimMCPInstance()
		switch {
		case errors.Is(err, errMCPInstanceLive):
			mcpOwner = false
		case err != nil:
			fmt.Fprintln(os.Stderr, "MCP instance:", err)
			os.Exit(1)
		default:
			defer releaseMCPInstance(path, claim)
			// A new MCP owner starts with a clean audit view. Earlier restarts
			// leave no log ring or audit file behind; the claim makes this once.
			if err := clearLogs(); err != nil {
				fmt.Fprintln(os.Stderr, "logs: clear on restart:", err)
			}
		}
	}
	// The dashboard rides along with the MCP server instead of a boot agent:
	// it comes up when the client starts the transport and goes down with it.
	ctx, cancel := context.WithCancel(context.Background())
	go routerReceiptHealthLoop(ctx)
	var cleanupDashboard func()
	defer func() {
		cancel()
		if cleanupDashboard != nil {
			cleanupDashboard()
		}
	}()
	if *flagDashboardIn != "" && *flagTransport != "dashboard" && mcpOwner {
		cleanupDashboard = startDashboardWithMCP(ctx, *flagDashboardIn)
	}

	switch *flagTransport {
	case "stdio":
		runStdio(flag.Args())
	case "unix":
		runUnix(*flagListen, *flagUpstream)
	case "http":
		runHTTP(*flagListen, *flagUpstream)
	case "dashboard":
		if err := RunDashboard(*flagListen); err != nil {
			fmt.Fprintln(os.Stderr, "dashboard:", err)
			os.Exit(1)
		}
	case "tools":
		runToolsServer(os.Stdin, os.Stdout)
	default:
		fmt.Fprintln(os.Stderr, "transport must be stdio, unix, http, dashboard or tools")
		os.Exit(2)
	}
}

func currentVersion() string {
	return walsy.ReleaseVersion()
}

func runStdio(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: walsy-system1 [-transport stdio] <upstream MCP command> [args...]")
		os.Exit(2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A signal cancels the same context as a vanished client stream, so one
	// upstream lifecycle rule covers both: the child is always reaped.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = upstreamWaitDelay
	// Upstream stderr shares the metric channel; give it a distinct prefix the
	// upstream cannot forge as a session metric (metric lines start with '{').
	cmd.Stderr = &prefixWriter{w: os.Stderr, prefix: []byte("upstream: ")}

	upIn, err := cmd.StdinPipe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "upstream stdin:", err)
		os.Exit(1)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "upstream stdout:", err)
		os.Exit(1)
	}
	cmd.Stdout = outW
	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		fmt.Fprintln(os.Stderr, "upstream start:", err)
		os.Exit(1)
	}
	outW.Close()

	emitMetric(metric{Seq: 1, PID: os.Getpid(), Decision: "passthrough", Reason: "shadow", Passthrough: true})
	clientGone, relayed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(relayed)
		relayStdio(&notifyEOF{r: os.Stdin, gone: clientGone}, os.Stdout, upIn, outR)
	}()
	signaled := false
	select {
	case <-relayed:
	case <-sigCh:
		signaled = true
	case <-clientGone:
		// stdin is half-closed: a well-behaved child flushes and exits. Only
		// kill it if it still holds the relay after the drain window.
		drain := upstreamDrainGrace
		if upstreamWaitDelay > 0 && upstreamWaitDelay < drain {
			drain = upstreamWaitDelay
		}
		select {
		case <-relayed:
		case <-sigCh:
			signaled = true
		case <-time.After(drain):
		}
	}
	if signaled {
		signal.Stop(sigCh)
		signal.Reset(syscall.SIGTERM, syscall.SIGINT)
	}
	// No upstream may outlive the relay that spawned it. One cancel, one caller.
	cancel()
	// Record the upstream exit in the session metric boolean field; never as a secret.
	if err := cmd.Wait(); err != nil {
		emitMetric(metric{Seq: 2, PID: os.Getpid(), UpstreamExit: "error", Decision: "passthrough"})
	}
	outR.Close()
}

const upstreamDrainGrace = 2 * time.Second

var upstreamWaitDelay = 2 * time.Second

// notifyEOF marks a vanished client stream without killing the upstream: the
// relay half-closes stdin first so a child can flush its last reply.
type notifyEOF struct {
	r    io.Reader
	gone chan struct{}
	once sync.Once
}

func (c *notifyEOF) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err != nil {
		c.once.Do(func() { close(c.gone) })
	}
	return n, err
}

// prefixWriter tags each upstream stderr Write so it cannot be mistaken for a
// session metric line (which is always one JSON object starting with '{').
type prefixWriter struct {
	w       interface{ Write([]byte) (int, error) }
	prefix  []byte
	midLine bool
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	// Prefix every line, not just the first: a multi-line chunk would otherwise
	// leave unprefixed lines an upstream could pass off as metric records.
	out := make([]byte, 0, len(b)+len(p.prefix))
	for _, c := range b {
		if !p.midLine {
			out = append(out, p.prefix...)
			p.midLine = true
		}
		out = append(out, c)
		if c == '\n' {
			p.midLine = false
		}
	}
	if _, err := p.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}

// runUnix listens on a loopback unix socket and, when -upstream is given, dials
// one upstream unix connection per client. No upstream keeps the legacy
// transparent no-op: no 503 and no synthetic error frame.
func runUnix(path, upstream string) {
	if path == "" {
		fmt.Fprintln(os.Stderr, "-listen unix socket path required")
		os.Exit(2)
	}
	l, err := listenUnix(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "unix listen:", err)
		os.Exit(1)
	}
	var dial func() (net.Conn, error)
	if upstream != "" {
		dial = func() (net.Conn, error) { return net.DialTimeout("unix", upstream, unixDialTimeout) }
	}
	emitMetric(metric{Seq: 1, PID: os.Getpid(), Decision: "passthrough", Reason: "shadow", Passthrough: true, ListenAddr: l.Addr().String()})
	serveUnix(l, dial)
}

func runHTTP(addr, upstream string) {
	if upstream != "" {
		u, err := url.Parse(upstream)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fmt.Fprintln(os.Stderr, "-upstream must be an http(s) URL")
			os.Exit(2)
		}
	}
	l, err := listenHTTP(addr) // emits listen_addr metric with the OS-chosen port
	if err != nil {
		fmt.Fprintln(os.Stderr, "http listen:", err)
		os.Exit(1)
	}
	serveHTTPOrExit(l, upstream)
}

func serveHTTPOrExit(l net.Listener, upstream string) {
	if err := serveHTTP(l, upstream); err != nil {
		fmt.Fprintln(os.Stderr, "http serve:", err)
		os.Exit(1)
	}
}
