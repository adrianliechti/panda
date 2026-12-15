// Command panda loads a web page in panda's headless browser, runs its
// JavaScript and prints the result.
//
// Usage:
//
//	panda <command> [flags] <url|file|-> [args]
//
// Commands:
//
//	markdown, md  page content as Markdown
//	text          page content as plain text
//	html          the DOM serialized as HTML, after scripts ran
//	state         what an AI agent sees: content plus interactive [id]s
//	eval          evaluate a JavaScript expression in the page: panda eval URL 'document.title'
//	screenshot    render the page to PNG or JPEG: panda screenshot URL -o page.png [-full] [-selector X] [-scale 2]
//
// The page can be a URL (https:// is added when the scheme is missing), a
// local HTML file, or - to read HTML from stdin. Flags may come before or
// after the URL; run "panda help" for the list.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"time"

	"panda/agent"
	"panda/browser"
)

const usage = `panda loads a web page in a headless browser, runs its JavaScript and prints the result.

usage: panda <command> [flags] <url|file|-> [args]

commands:
  markdown, md   page content as Markdown
  text           page content as plain text
  html           the DOM serialized as HTML, after scripts ran
  state          what an AI agent sees: content plus interactive [id]s
  eval           evaluate JavaScript in the page: panda eval URL 'document.title'
  screenshot     render the page to an image: panda screenshot URL -o page.png

The page is a URL (https:// is added if missing), a local HTML file, or -
for HTML on stdin. Reading commands snapshot the page shortly after
DOMContentLoaded and then stop its scripts; for pages that render late use
-until load, -until idle, -wait 2s or -wait-for SELECTOR.

examples:
  panda md example.com
  panda md -selector main -images https://go.dev/doc/
  panda state -wait-for '#results' https://duckduckgo.com/html/?q=panda
  panda eval https://example.com 'document.querySelectorAll("a").length'
  panda screenshot -full -scale 2 -o go.png https://go.dev
  curl -s https://example.com | panda text -

flags:
`

type options struct {
	selector, waitFor, until, userAgent, viewport, logLevel, cpuProfile string
	out                                                                 string
	links, images, verbose, noJS, full                                  bool
	wait, timeout                                                       time.Duration
	max, quality                                                        int
	scale                                                               float64
}

func main() {
	if len(os.Args) < 2 || os.Args[1] == "help" || os.Args[1] == "-h" || os.Args[1] == "--help" {
		fmt.Fprint(os.Stderr, usage)
		newFlags(&options{}).PrintDefaults()
		if len(os.Args) < 2 {
			os.Exit(2)
		}
		return
	}
	cmd := os.Args[1]
	switch cmd {
	case "md":
		cmd = "markdown"
	case "markdown", "text", "html", "state", "eval", "screenshot":
	default:
		fatalf("unknown command %q (run \"panda help\")", cmd)
	}

	var o options
	fs := newFlags(&o)
	pos, err := parseInterleaved(fs, os.Args[2:])
	if err != nil {
		os.Exit(2)
	}
	if cmd == "screenshot" {
		// screenshots wait for the load event (images, late layout) unless
		// told otherwise
		set := false
		fs.Visit(func(f *flag.Flag) { set = set || f.Name == "until" })
		if !set {
			o.until = "load"
		}
	}
	want := 1
	if cmd == "eval" {
		want = 2
	}
	if len(pos) != want {
		if cmd == "eval" {
			fatalf("eval needs a page and an expression: panda eval URL 'document.title'")
		}
		fatalf("%s needs exactly one page (URL, file or -)", cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.cpuProfile != "" {
		f, err := os.Create(o.cpuProfile)
		if err != nil {
			fatalf("%v", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fatalf("%v", err)
		}
		defer pprof.StopCPUProfile()
	}
	out, err := run(ctx, cmd, pos, o)
	if errors.Is(err, context.Canceled) {
		fatalf("interrupted")
	}
	if err != nil {
		fatalf("%v", err)
	}
	fmt.Print(out)
	if out != "" && !strings.HasSuffix(out, "\n") {
		fmt.Println()
	}
}

func newFlags(o *options) *flag.FlagSet {
	fs := flag.NewFlagSet("panda", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&o.selector, "selector", "", "only this element (CSS selector): markdown, text, html, screenshot")
	fs.StringVar(&o.out, "o", "screenshot.png", "screenshot: output file (.png, .jpg or .jpeg; - for stdout)")
	fs.BoolVar(&o.full, "full", false, "screenshot: the whole page, not just the viewport")
	fs.Float64Var(&o.scale, "scale", 1, "screenshot: device scale factor, e.g. 2 for retina")
	fs.IntVar(&o.quality, "quality", 85, "screenshot: JPEG quality (1-100)")
	fs.BoolVar(&o.links, "links", true, "markdown: include link URLs")
	fs.BoolVar(&o.images, "images", false, "markdown: include images")
	fs.IntVar(&o.max, "max", 0, "state: character budget (default 6000)")
	fs.StringVar(&o.waitFor, "wait-for", "", "wait until an element matching this CSS selector exists")
	fs.StringVar(&o.until, "until", "dcl", "when the page counts as loaded: dcl (DOMContentLoaded), load, or idle (network quiet too); then up to 500ms for scripts to render, unless idle")
	fs.DurationVar(&o.wait, "wait", 0, "extra time to let the page run after loading, e.g. 2s")
	fs.BoolVar(&o.noJS, "no-js", false, "do not run the page's JavaScript (fastest for server-rendered pages)")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Second, "navigation and wait timeout")
	fs.StringVar(&o.userAgent, "user-agent", "", "user agent (default: panda.UserAgent, Chrome on macOS)")
	fs.StringVar(&o.viewport, "viewport", "1440x900", "viewport size WxH")
	fs.BoolVar(&o.verbose, "v", false, "print what happened (navigation, dialogs, page errors) to stderr")
	fs.StringVar(&o.logLevel, "log", "error", "browser log level (stderr): debug, info, warn, error")
	fs.StringVar(&o.cpuProfile, "cpuprofile", "", "write a CPU profile to this file (go tool pprof)")
	return fs
}

// parseInterleaved parses flags that may come before, between or after the
// positional arguments. Everything after "--" is positional.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			return append(pos, rest...), nil
		}
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func run(ctx context.Context, cmd string, pos []string, o options) (string, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(o.logLevel)); err != nil {
		return "", fmt.Errorf("bad -log: %v", err)
	}
	w, h, err := parseSize(o.viewport)
	if err != nil {
		return "", fmt.Errorf("bad -viewport: %v", err)
	}
	b := browser.New(browser.Options{
		UserAgent:         o.userAgent,
		NavigationTimeout: o.timeout,
		ViewportWidth:     w,
		ViewportHeight:    h,
		Logger:            slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})),
	})
	defer b.Close()
	until := map[string]string{"dcl": "domcontentloaded", "domcontentloaded": "domcontentloaded", "load": "load", "idle": "idle"}[o.until]
	if until == "" {
		return "", fmt.Errorf("bad -until %q: want dcl, load or idle", o.until)
	}
	s := agent.New(b, agent.Options{
		StateMax:       o.max,
		NavigationWait: o.timeout,
		WaitUntil:      until,
		AllowFileURLs:  true,
		// Reading commands take one snapshot of the page: stop the page's
		// scripts once it has loaded (unless -wait/-wait-for give them
		// more time), so ads and trackers don't delay the result.
		StopScriptsAfterLoad: cmd != "eval" && until != "idle" && o.wait == 0 && o.waitFor == "",
	})
	if o.noJS {
		if cmd == "eval" {
			return "", errors.New("eval needs JavaScript: drop -no-js")
		}
		s.NewTab().Page.SetScriptsEnabled(false)
	}
	defer s.Close()

	if err := open(ctx, s, pos[0], o); err != nil {
		return "", err
	}
	t := s.Active()
	if o.verbose {
		defer func() { fmt.Fprintf(os.Stderr, "panda: %s done (%.2fs)\n", cmd, time.Since(start).Seconds()) }()
	}

	switch cmd {
	case "markdown":
		md, _, _, err := s.Markdown(ctx, agent.MarkdownOptions{Max: math.MaxInt32, Links: o.links, Images: o.images, Selector: o.selector})
		return md, err
	case "text":
		return t.Text(o.selector)
	case "html":
		return t.HTML(o.selector)
	case "state":
		return s.State(ctx, agent.StateOptions{Max: o.max})
	case "eval":
		v, res, err := s.Eval(ctx, pos[1], o.timeout)
		report(o, res)
		return v, err
	case "screenshot":
		return screenshot(ctx, t.Page, o)
	}
	return "", nil
}

// screenshot renders the page into o.out.
func screenshot(ctx context.Context, p *browser.Page, o options) (string, error) {
	format := "png"
	if ext := strings.ToLower(filepath.Ext(o.out)); ext == ".jpg" || ext == ".jpeg" {
		format = "jpeg"
	}
	t0 := time.Now()
	data, err := p.Screenshot(ctx, browser.ScreenshotOptions{Format: format, Quality: o.quality, FullPage: o.full,
		Selector: o.selector, Scale: o.scale})
	if err != nil {
		return "", err
	}
	if o.out == "-" {
		_, err := os.Stdout.Write(data)
		return "", err
	}
	if err := os.WriteFile(o.out, data, 0o644); err != nil {
		return "", err
	}
	if o.verbose {
		fmt.Fprintf(os.Stderr, "panda: rendered in %.0fms\n", time.Since(t0).Seconds()*1000)
	}
	return fmt.Sprintf("wrote %s (%d bytes)", o.out, len(data)), nil
}

// open loads the page and waits as the flags ask.
func open(ctx context.Context, s *agent.Session, page string, o options) error {
	var res agent.Result
	var err error
	if page == "-" {
		src, rerr := io.ReadAll(os.Stdin)
		if rerr != nil {
			return rerr
		}
		if res, err = s.Navigate(ctx, "about:blank", false); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, o.timeout)
		defer cancel()
		if err := s.Active().Page.SetContent(cctx, string(src)); err != nil {
			return err
		}
		res.Summary = fmt.Sprintf("loaded %d bytes of HTML from stdin", len(src))
	} else {
		u, uerr := pageURL(page)
		if uerr != nil {
			return uerr
		}
		res, err = s.Navigate(ctx, u, false)
		if err != nil {
			return err
		}
	}
	report(o, res)
	if o.wait > 0 {
		select {
		case <-time.After(o.wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if o.waitFor != "" {
		res, err := s.Wait(ctx, o.waitFor, "", o.timeout)
		report(o, res)
		if err != nil {
			return err
		}
	}
	return nil
}

// pageURL turns the command-line page argument into a URL: an existing local
// file becomes a file: URL, a bare host gets https://.
func pageURL(arg string) (string, error) {
	if u, err := url.Parse(arg); err == nil && u.Scheme != "" && (u.Host != "" || u.Opaque != "" || u.Scheme == "file") {
		return arg, nil
	}
	if st, err := os.Stat(arg); err == nil && !st.IsDir() {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return "", err
		}
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String(), nil
	}
	if strings.ContainsAny(arg, " \t") || !strings.Contains(arg, ".") && !strings.HasPrefix(arg, "localhost") {
		return "", fmt.Errorf("%q is neither a URL nor a file", arg)
	}
	return "https://" + arg, nil
}

var start = time.Now()

func report(o options, res agent.Result) {
	if !o.verbose {
		return
	}
	if res.Summary != "" {
		fmt.Fprintf(os.Stderr, "panda: %s (%.2fs)\n", res.Summary, time.Since(start).Seconds())
	}
	for _, n := range res.Notes {
		fmt.Fprintln(os.Stderr, "panda: note:", n)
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
	fmt.Fprintln(os.Stderr, "panda: "+fmt.Sprintf(format, args...))
	pprof.StopCPUProfile()
	os.Exit(1)
}
