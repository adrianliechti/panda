// Command pagecompare renders pages in scout and in a local Chrome and shows
// where they differ: a side-by-side image with the differing pixels, and the
// elements whose boxes differ, with the computed styles that differ on them.
//
//	go run ./tools/pagecompare [flags] URL|FILE...
//
// See README.md.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed dump.js
var dumpJS string

var errOut io.Writer = os.Stderr

type options struct {
	w, h      int
	full      bool
	maxHeight float64
	noJS      bool
	snapshot  bool
	font      string
	wait      time.Duration
	timeout   time.Duration
	out       string
	top       int
	tol       float64
	pixTol    int
	chrome    string
}

func main() {
	var o options
	var viewport string
	flag.StringVar(&viewport, "viewport", "1440x900", "viewport size WxH")
	flag.BoolVar(&o.full, "full", false, "compare the whole page, not just the viewport")
	flag.Float64Var(&o.maxHeight, "max-height", 6000, "with -full: compare at most this many CSS px")
	flag.BoolVar(&o.noJS, "no-js", false, "disable the page's JavaScript in both browsers")
	flag.BoolVar(&o.snapshot, "snapshot", false, "load the page in scout once, then show both browsers that DOM as static HTML\n(scripts removed): same input, so only rendering differs; for live sites")
	flag.StringVar(&o.font, "font", "", "force this font family on every element in both browsers (e.g. Arial), to\nfactor out differences in fonts and text shaping")
	flag.DurationVar(&o.wait, "wait", time.Second, "time to let the page run after the load event")
	flag.DurationVar(&o.timeout, "timeout", 30*time.Second, "load timeout")
	flag.StringVar(&o.out, "o", "pagecompare-out", "output directory")
	flag.IntVar(&o.top, "top", 40, "element differences to print (all go to NAME-boxes.txt)")
	flag.Float64Var(&o.tol, "tol", 2, "box differences up to this many CSS px are ignored")
	flag.IntVar(&o.pixTol, "pixel-tol", 24, "per-channel color difference up to which pixels count as equal")
	flag.StringVar(&o.chrome, "chrome", "", "Chrome, Chromium or Edge binary (default: $CHROME_BIN, then the usual places)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: pagecompare [flags] URL|FILE...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if _, err := fmt.Sscanf(viewport, "%dx%d", &o.w, &o.h); err != nil || o.w <= 0 || o.h <= 0 {
		fatal(fmt.Errorf("bad -viewport %q", viewport))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, o, flag.Args()); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "pagecompare:", err)
	os.Exit(1)
}

func run(ctx context.Context, o options, pages []string) error {
	bin, err := findChrome(o.chrome)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	srv, err := newServer()
	if err != nil {
		return err
	}
	defer srv.close()
	ch, err := startChrome(ctx, bin, o.w, o.h)
	if err != nil {
		return fmt.Errorf("starting %s: %v", bin, err)
	}
	defer ch.close()
	fmt.Fprintf(errOut, "pagecompare: comparing with %s\n", bin)
	failed := 0
	for _, page := range pages {
		if err := compare(ctx, o, ch, srv, page); err != nil {
			fmt.Fprintf(errOut, "pagecompare: %s: %v\n", page, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d pages failed", failed, len(pages))
	}
	return nil
}

// compare renders one page in both browsers and writes the results.
func compare(ctx context.Context, o options, ch *chrome, srv *server, page string) error {
	u, name, err := srv.pageURL(page)
	if err != nil {
		return err
	}
	if o.snapshot {
		html, err := snapshot(ctx, o, u)
		if err != nil {
			return fmt.Errorf("snapshot: %v", err)
		}
		os.WriteFile(filepath.Join(o.out, name+"-snapshot.html"), []byte(html), 0o644)
		u = srv.add("/"+name+".html", html)
		o.noJS = true // nothing left to run, and both must stay as loaded
	}

	type side struct {
		shot   []byte
		dump   string
		errors []pageError
		err    error
	}
	var pd, cd side
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // scout
		defer wg.Done()
		pp := newScout(o)
		defer pp.close()
		if pd.err = pp.load(ctx, o, u); pd.err != nil {
			return
		}
		if o.font != "" {
			pp.eval(fontJS(o.font))
		}
		if pd.shot, pd.err = pp.screenshot(ctx, o); pd.err != nil {
			return
		}
		pd.dump, pd.err = pp.eval(dumpJS)
		pd.errors = pp.pageErrors()
	}()
	func() { // Chrome
		if cd.err = ch.load(ctx, o, u); cd.err != nil {
			return
		}
		if o.font != "" {
			ch.eval(ctx, fontJS(o.font))
		}
		if cd.shot, cd.err = ch.screenshot(ctx, o); cd.err != nil {
			return
		}
		cd.dump, cd.err = ch.eval(ctx, dumpJS)
		cd.errors = ch.pageErrors()
	}()
	wg.Wait()
	if pd.err != nil {
		return fmt.Errorf("scout: %v", pd.err)
	}
	if cd.err != nil {
		return fmt.Errorf("chrome: %v", cd.err)
	}

	base := filepath.Join(o.out, name)
	os.WriteFile(base+"-scout.png", pd.shot, 0o644)
	os.WriteFile(base+"-chrome.png", cd.shot, 0o644)
	share, img, err := pixelDiff(pd.shot, cd.shot, o.pixTol)
	if err != nil {
		return err
	}
	f, err := os.Create(base + ".png")
	if err != nil {
		return err
	}
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		return err
	}

	pe, err := parseDump(pd.dump)
	if err != nil {
		return fmt.Errorf("scout element dump: %v", err)
	}
	ce, err := parseDump(cd.dump)
	if err != nil {
		return fmt.Errorf("chrome element dump: %v", err)
	}
	diffs, mismatched, missing := diffBoxes(pe, ce, o.tol)

	var sb strings.Builder
	mode := []string{}
	if o.snapshot {
		mode = append(mode, "snapshot")
	} else if o.noJS {
		mode = append(mode, "no-js")
	}
	if o.font != "" {
		mode = append(mode, "font "+o.font)
	}
	fmt.Fprintf(&sb, "%s", page)
	if len(mode) > 0 {
		fmt.Fprintf(&sb, " (%s)", strings.Join(mode, ", "))
	}
	fmt.Fprintf(&sb, "\n  pixels: %.1f%% differ\n", share*100)
	fmt.Fprintf(&sb, "  elements: scout %d, chrome %d; %d boxes differ by more than %gpx", len(pe), len(ce), len(diffs), o.tol)
	if mismatched > 0 || missing > 0 {
		fmt.Fprintf(&sb, "; DOMs differ (%d tag mismatches, %d elements only in scout)", mismatched, missing)
	}
	sb.WriteString("\n")
	if len(pd.errors)+len(cd.errors) > 0 {
		fmt.Fprintf(&sb, "  page errors: scout %d, chrome %d\n", len(pd.errors), len(cd.errors))
		inChrome := map[string]bool{}
		for _, e := range cd.errors {
			inChrome[e.msg] = true
		}
		for _, e := range pd.errors {
			if inChrome[e.msg] {
				continue
			}
			fmt.Fprintf(&sb, "    scout only: %s\n", e.msg)
			for i, l := range strings.Split(strings.TrimSpace(e.stack), "\n") {
				if i == 3 || l == "" {
					break
				}
				fmt.Fprintf(&sb, "      %s\n", strings.TrimSpace(l))
			}
		}
	}
	var full strings.Builder
	full.WriteString(sb.String())
	for i, d := range diffs {
		line := d.String() + "\n"
		full.WriteString(line)
		if i < o.top {
			sb.WriteString(line)
		}
	}
	if len(diffs) > o.top {
		fmt.Fprintf(&sb, "  … %d more in %s-boxes.txt\n", len(diffs)-o.top, base)
	}
	fmt.Fprintf(&sb, "  wrote %s.png (scout | Chrome | differences)\n", base)
	os.WriteFile(base+"-boxes.txt", []byte(full.String()), 0o644)
	fmt.Print(sb.String())
	return nil
}

func fontJS(family string) string {
	css := "*, *::before, *::after { font-family: " + strconv.Quote(family) + ", sans-serif !important }"
	return `(() => { const s = document.createElement('style'); s.textContent = ` + strconv.Quote(css) +
		`; (document.head || document.documentElement).append(s); return '' })()`
}

// ---------------------------------------------------------------------------
// Local server: snapshots, and local files (served over http so both
// browsers see the same origin rules).

type server struct {
	ln    net.Listener
	mu    sync.Mutex
	pages map[string]string
	files map[string]string // URL path prefix -> directory
}

func newServer() (*server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &server{ln: ln, pages: map[string]string{}, files: map[string]string{}}
	go http.Serve(ln, s)
	return s, nil
}

func (s *server) close() { s.ln.Close() }

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	html, ok := s.pages[r.URL.Path]
	var dir, prefix string
	for p, d := range s.files {
		if strings.HasPrefix(r.URL.Path, p) {
			dir, prefix = d, p
		}
	}
	s.mu.Unlock()
	if ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, html)
		return
	}
	if dir != "" {
		http.StripPrefix(prefix, http.FileServer(http.Dir(dir))).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *server) add(path, html string) string {
	s.mu.Lock()
	s.pages[path] = html
	s.mu.Unlock()
	return "http://" + s.ln.Addr().String() + path
}

var nameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// pageURL returns the URL both browsers load for a command-line page, and
// a file name for its results.
func (s *server) pageURL(page string) (string, string, error) {
	if st, err := os.Stat(page); err == nil && !st.IsDir() {
		abs, err := filepath.Abs(page)
		if err != nil {
			return "", "", err
		}
		s.mu.Lock()
		prefix := fmt.Sprintf("/f%d/", len(s.files))
		s.files[prefix] = filepath.Dir(abs)
		s.mu.Unlock()
		name := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
		return "http://" + s.ln.Addr().String() + prefix + url.PathEscape(filepath.Base(abs)), name, nil
	}
	if !strings.Contains(page, "://") {
		page = "https://" + page
	}
	u, err := url.Parse(page)
	if err != nil {
		return "", "", err
	}
	name := strings.Trim(nameRE.ReplaceAllString(u.Host+u.Path, "_"), "_.")
	if name == "" {
		name = "page"
	}
	return u.String(), name, nil
}
