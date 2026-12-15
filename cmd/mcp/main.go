// Command mcp runs panda as a Model Context Protocol server, giving AI
// agents a headless browser through tools (browser_navigate, browser_state,
// browser_click, browser_type, …).
//
// By default it speaks MCP over stdin/stdout, for clients that launch it:
//
//	{"mcpServers": {"panda": {"command": "/path/to/mcp"}}}
//
// With --port it serves streamable HTTP at http://127.0.0.1:PORT/mcp
// instead; every client session then gets its own tabs:
//
//	mcp --port 8931
//	{"mcpServers": {"panda": {"type": "http", "url": "http://127.0.0.1:8931/mcp"}}}
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"panda/agent"
	"panda/browser"
	"panda/mcp"
)

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func main() {
	port := flag.Int("port", 0, "serve streamable HTTP at http://HOST:PORT/mcp instead of stdio")
	host := flag.String("host", "127.0.0.1", "address to bind with --port")
	ua := flag.String("user-agent", "", "user agent (default: panda.UserAgent, Chrome on macOS)")
	viewport := flag.String("viewport", "1440x900", "viewport size WxH")
	navTimeout := flag.Duration("nav-timeout", 30*time.Second, "navigation timeout")
	stateMax := flag.Int("state-max", 6000, "default character budget of browser_state")
	noEval := flag.Bool("no-eval", false, "do not offer the browser_eval (JavaScript) tool")
	logLevel := flag.String("log", "warn", "log level (logs go to stderr): debug, info, warn, error")
	var allow, block listFlag
	flag.Var(&allow, "allow-domain", "only allow navigating to these domains and their subdomains (repeatable, comma-separated)")
	flag.Var(&block, "block-domain", "never navigate to these domains (repeatable, comma-separated)")
	flag.Parse()

	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		fatalf("bad -log: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	w, h, err := parseSize(*viewport)
	if err != nil {
		fatalf("bad -viewport: %v", err)
	}

	b := browser.New(browser.Options{
		UserAgent:         *ua,
		NavigationTimeout: *navTimeout,
		ViewportWidth:     w,
		ViewportHeight:    h,
		Logger:            logger,
	})
	defer b.Close()
	aopts := agent.Options{
		StateMax:       *stateMax,
		NavigationWait: *navTimeout,
		AllowedDomains: allow,
		BlockedDomains: block,
	}
	mopts := mcp.Options{DisableEval: *noEval, Logger: logger}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *port == 0 {
		sess := agent.New(b, aopts)
		defer sess.Close()
		if err := mcp.New(sess, mopts).Run(ctx, &sdk.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			fatalf("%v", err)
		}
		return
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.Handler(b, aopts, mopts))
	addr := net.JoinHostPort(*host, strconv.Itoa(*port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fatalf("%v", err)
	}
	if ip := net.ParseIP(*host); *host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		logger.Warn("listening on a non-loopback address: anyone who can reach it can drive the browser", "addr", addr)
	}
	fmt.Fprintf(os.Stderr, "panda MCP server on http://%s/mcp\n", ln.Addr())
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatalf("%v", err)
	}
}

func parseSize(s string) (int, int, error) {
	ws, hs, ok := strings.Cut(strings.ToLower(s), "x")
	if !ok {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	return w, h, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "mcp: "+format+"\n", args...)
	os.Exit(1)
}
