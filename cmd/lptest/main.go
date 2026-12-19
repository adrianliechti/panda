// Command lptest runs Lightpanda's HTML web API tests against scout.
//
// The tests are not vendored (Lightpanda is AGPL): point -dir (or
// LIGHTPANDA_DIR) at a checkout of https://github.com/lightpanda-io/browser.
// Like Lightpanda's own runner, it serves the checkout on 127.0.0.1:9582,
// loads each page with a "Lightpanda/" user agent and polls
// testing.assertOk() until it returns true, throws or times out.
package main

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

const testRoot = "src/browser/tests"

type result struct {
	Name   string  `json:"name"`
	Pass   bool    `json:"pass"`
	Error  string  `json:"error,omitempty"`
	Millis float64 `json:"ms"`
}

func main() {
	dir := flag.String("dir", os.Getenv("LIGHTPANDA_DIR"), "Lightpanda checkout (or set LIGHTPANDA_DIR)")
	filter := flag.String("run", "", "only run tests whose path matches this regexp")
	timeout := flag.Duration("timeout", 3*time.Second, "per-test timeout")
	jsonOut := flag.String("json", "", "write results as JSON to this file")
	verbose := flag.Bool("v", false, "print console output of failing tests")
	jobs := flag.Int("j", 1, "number of tests to run in parallel")
	local := flag.String("file", "", "debug: run this local HTML file (served next to the tests) and print its console")
	cpuProfile := flag.String("cpuprofile", "", "debug: write a CPU profile to this file")
	flag.Parse()
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fatal(err)
		}
		_ = pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "lptest: set -dir or LIGHTPANDA_DIR to a Lightpanda checkout")
		os.Exit(2)
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		fatal(err)
	}
	tests, err := discover(root)
	if err != nil {
		fatal(err)
	}
	loadCSSTestOptions(root) // routes_css.go
	if *filter != "" {
		re := regexp.MustCompile(*filter)
		var keep []string
		for _, t := range tests {
			if re.MatchString(t) {
				keep = append(keep, t)
			}
		}
		tests = keep
	}

	handler := &testServer{root: root}
	if *local != "" {
		body, err := os.ReadFile(*local)
		if err != nil {
			fatal(err)
		}
		handler.local = body
		transport := &inprocTransport{handler: handler, fallback: http.DefaultTransport}
		r := runOne("__local.html", *timeout, true, transport)
		fmt.Printf("pass=%v\n%s\n", r.Pass, r.Error)
		return
	}
	// Pages are served in-process (see inprocTransport), so several runs can
	// share the machine. The real listener is only needed by tests that open
	// raw sockets (WebSocket, ...); another run may already hold the port.
	if ln, err := net.Listen("tcp", "127.0.0.1:9582"); err == nil {
		srv := &http.Server{Handler: handler}
		go srv.Serve(ln)
		defer srv.Close()
	}
	transport := &inprocTransport{handler: handler, fallback: http.DefaultTransport}

	results := make([]result, len(tests))
	var mu sync.Mutex
	next := 0
	var wg sync.WaitGroup
	for w := 0; w < max(1, *jobs); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				mu.Unlock()
				if i >= len(tests) {
					return
				}
				results[i] = runOne(tests[i], *timeout, *verbose, transport)
			}
		}()
	}
	wg.Wait()
	pass := 0
	for i, t := range tests {
		r := results[i]
		status := "FAIL"
		if r.Pass {
			status = "ok  "
			pass++
		}
		line := fmt.Sprintf("%s %s (%.0fms)", status, t, r.Millis)
		if !r.Pass {
			line += ": " + firstLine(r.Error)
		}
		fmt.Println(line)
	}
	fmt.Printf("\n%d/%d passed (%.1f%%)\n", pass, len(tests), 100*float64(pass)/float64(max(1, len(tests))))
	if *jsonOut != "" {
		b, _ := json.Marshal(results, wire.Encode, jsontext.WithIndent("  "))
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			fatal(err)
		}
	}
}

// discover lists test pages the way Lightpanda's suite registers them:
// every htmlRunner("x") call names a file or a directory whose *.html files
// (not recursive) are tests.
func discover(root string) ([]string, error) {
	re := regexp.MustCompile(`htmlRunner\("([^"]+)"`)
	seen := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(root, "src"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".zig") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			seen[m[1]] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for name := range seen {
		full := filepath.Join(root, testRoot, name)
		st, err := os.Stat(full)
		if err != nil {
			continue
		}
		if !st.IsDir() {
			out = append(out, name)
			continue
		}
		ents, _ := os.ReadDir(full)
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".html") {
				out = append(out, filepath.ToSlash(filepath.Join(name, e.Name())))
			}
		}
	}
	sort.Strings(out)
	// de-duplicate (a file can be listed directly and through its directory)
	uniq := out[:0]
	for i, t := range out {
		if i == 0 || t != out[i-1] {
			uniq = append(uniq, t)
		}
	}
	return uniq, nil
}

func runOne(name string, timeout time.Duration, verbose bool, transport http.RoundTripper) (res result) {
	start := time.Now()
	res.Name = name
	defer func() {
		res.Millis = float64(time.Since(start).Microseconds()) / 1000
		if r := recover(); r != nil {
			res.Pass = false
			res.Error = fmt.Sprintf("panic: %v", r)
		}
	}()
	b := browser.New(browser.Options{
		UserAgent:         "Lightpanda/1.0",
		NavigationTimeout: timeout,
		ScriptTimeout:     timeout,
		Logger:            testLogger(),
		Transport:         transport,
		SkipStylesheets:   skipStylesheets(name), // routes_css.go
		LoadImages:        loadImages(name),      // routes_images.go
	})
	defer b.Close()
	if name == "clipboard_granted.html" {
		b.SetPermission("clipboard-read", "granted") // as Lightpanda's runner does for it
	}
	p := b.NewPage()
	p.SetDialogBehavior(false, "") // headless: confirm() is false, prompt() null
	if name == "inject_script.html" {
		// The runner's injected-script option for this test.
		p.AddInitScript("window.__injected = true; window.__injectValue = 42;")
	}
	var logs []string
	unsub := p.Subscribe(func(ev browser.Event) {
		switch e := ev.(type) {
		case browser.ConsoleEvent:
			logs = append(logs, e.Level+": "+e.Text)
		case browser.ExceptionEvent:
			logs = append(logs, "exception: "+e.Message)
		}
	})
	defer unsub()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	url := "http://127.0.0.1:9582/" + testRoot + "/" + name
	if err := p.Navigate(ctx, url); err != nil {
		res.Error = "navigate: " + err.Error()
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		var ok bool
		var evalErr error
		err := p.Do(func(c *browser.Context) {
			v, err := c.Evaluate("typeof testing === 'undefined' ? false : testing.assertOk()")
			if err != nil {
				evalErr = err
				return
			}
			ok = v.Truthy()
		})
		if err != nil {
			res.Error = err.Error()
			return
		}
		if evalErr != nil {
			res.Error = evalErr.Error()
			break
		}
		if ok {
			res.Pass = true
			return
		}
		if time.Now().After(deadline) {
			res.Error = "timeout"
			_ = p.Do(func(c *browser.Context) {
				_, _ = c.Evaluate("testing.printTimeoutState && testing.printTimeoutState()")
			})
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if verbose && len(logs) > 0 {
		res.Error += "\n    " + strings.Join(logs, "\n    ")
	}
	return
}

// testServer serves the checkout like Lightpanda's TestHTTPServer: files
// (with optional "<file>.headers" sidecars) plus a few dynamic routes.
type testServer struct {
	root  string
	local []byte // served as tests/__local.html (-file)
}

func (s *testServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if !delayRequest(r) {
		return
	}
	if s.local != nil && path == "/"+testRoot+"/__local.html" {
		w.Header().Set("Content-Type", "text/html")
		w.Write(s.local)
		return
	}
	text := func(status int, ct, body string) {
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		if w.Header().Get("Content-Length") == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
	if serveNetRoute(w, r, text) {
		return
	}
	if serveCSSRoute(w, r, text) { // routes_css.go
		return
	}
	if serveCharsetRoute(w, r, text) { // routes_charset.go
		return
	}
	if serveImageRoute(w, r) { // routes_images.go
		return
	}
	switch {
	case path == "/":
		text(200, "text/html; charset=utf-8", "<html><head></head><body></body></html>")
		return
	case path == "/xhr":
		text(200, "text/html; charset=utf-8", strings.Repeat("1234567890", 10))
		return
	case path == "/xhr/slow":
		time.Sleep(100 * time.Millisecond)
		text(200, "text/plain", "slow")
		return
	case path == "/xhr_empty":
		text(200, "text/html; charset=utf-8", "")
		return
	case path == "/xhr/json":
		text(200, "application/json", `{"over":"9000!!!","updated_at":1765867200000}`)
		return
	case path == "/xhr/xml":
		text(200, "application/xml", `<?xml version="1.0"?><catalog><item id="a"/><item id="b"/><pubDate>2026</pubDate></catalog>`)
		return
	case path == "/xhr/redirect":
		w.Header().Set("Location", "http://127.0.0.1:9582/xhr")
		w.WriteHeader(http.StatusFound)
		return
	case path == "/redirect-target":
		text(200, "text/html; charset=utf-8", "<!DOCTYPE html><title>landed</title>")
		return
	case path == "/xhr/404":
		text(404, "text/plain", "Not Found")
		return
	case path == "/xhr/500":
		text(500, "text/plain", "Internal Server Error")
		return
	case strings.HasPrefix(path, "/status/"):
		code, err := strconv.Atoi(strings.TrimPrefix(path, "/status/"))
		if err == nil {
			w.WriteHeader(code)
			return
		}
	case path == "/resource-timing/plain":
		text(200, "text/javascript", "window.__rt_plain = true;")
		return
	case path == "/resource-timing/tao":
		w.Header().Set("Timing-Allow-Origin", "*")
		text(200, "text/javascript", "window.__rt_tao = true;")
		return
	case path == "/resource-timing/redirect":
		w.Header().Set("Location", "/resource-timing/plain")
		w.WriteHeader(http.StatusFound)
		return
	case path == "/redirect-no-fragment":
		w.Header().Set("Location", "/redirect-target")
		w.WriteHeader(http.StatusFound)
		return
	case path == "/echo-authorization":
		v := r.Header.Get("Authorization")
		if v == "" {
			v = "NONE"
		}
		text(200, "", v)
		return
	}
	file := filepath.Join(s.root, filepath.FromSlash(strings.TrimPrefix(path, "/")))
	if !strings.HasPrefix(file, s.root) {
		http.NotFound(w, r)
		return
	}
	body, err := os.ReadFile(file)
	if err != nil {
		text(404, "", "server error")
		return
	}
	w.Header().Set("Content-Type", contentType(file))
	if ct := charsetContentType(file); ct != "" { // routes_charset.go
		w.Header().Set("Content-Type", ct)
	}
	if hb, err := os.ReadFile(file + ".headers"); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(hb), "\r\n", "\n"), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok {
				w.Header().Add(strings.TrimSpace(k), strings.TrimSpace(v))
			}
		}
	}
	w.Write(body)
}

func contentType(p string) string {
	switch filepath.Ext(p) {
	case ".js", ".mjs":
		return "text/javascript"
	case ".html":
		return "text/html"
	case ".css":
		return "text/css"
	case ".json":
		return "application/json"
	case ".xml":
		return "application/xml"
	case ".xhtml":
		return "application/xhtml+xml"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".txt":
		return "text/plain"
	}
	return "application/octet-stream"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 && !strings.Contains(s, "\n    ") {
		return s[:i]
	}
	return s
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "lptest:", err)
	os.Exit(1)
}

// inprocTransport answers requests for the test origin by calling the test
// handler directly, without a socket.
type inprocTransport struct {
	handler  http.Handler
	fallback http.RoundTripper
}

func (t *inprocTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "127.0.0.1:9584" {
		return serveWSInproc(req)
	}
	if req.URL.Host != "127.0.0.1:9582" && req.URL.Host != "localhost:9582" {
		return t.fallback.RoundTrip(req)
	}
	if req.Body == nil {
		req.Body = http.NoBody
	}
	r := req.Clone(req.Context())
	r.RequestURI = req.URL.RequestURI()
	r.RemoteAddr = "127.0.0.1:1"
	return serveInproc(t.handler, r, req)
}

// ---------------------------------------------------------------------------
// Streaming in-process responses

// serveInproc runs the handler in its own goroutine and returns the response
// as soon as its headers are committed (WriteHeader, the first Write or a
// Flush), streaming the body through a buffer, so handlers can stream (SSE).
// Two test-only headers set by a handler are applied and dropped:
// X-Lptest-Reason replaces the reason phrase, and X-Lptest-Body-Error makes
// the body end with io.ErrUnexpectedEOF (a malformed transfer).
func serveInproc(h http.Handler, r, orig *http.Request) (*http.Response, error) {
	ctx := r.Context()
	w := &inprocWriter{header: http.Header{}, ready: make(chan struct{}), body: newInprocBody()}
	done := make(chan struct{})
	var panicked any
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				panicked = p
				w.body.finish(io.ErrUnexpectedEOF)
				return
			}
			w.commit(http.StatusOK)
			w.body.finish(w.endErr)
		}()
		h.ServeHTTP(w, r)
	}()
	select {
	case <-w.ready:
	case <-done:
		if panicked != nil && !w.committed() {
			return nil, fmt.Errorf("lptest: handler panic: %v", panicked)
		}
	case <-ctx.Done():
		w.body.Close()
		return nil, ctx.Err()
	}
	// Abort the body read when the request is cancelled.
	go func() {
		select {
		case <-ctx.Done():
			w.body.closeWith(ctx.Err())
		case <-done:
		case <-w.body.closed:
		}
	}()
	resp := &http.Response{
		Status:        fmt.Sprintf("%03d %s", w.status, w.reason),
		StatusCode:    w.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        w.snapshot,
		Body:          w.body,
		ContentLength: -1,
		Request:       orig,
	}
	if cl := w.snapshot.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			resp.ContentLength = n
		}
	}
	return resp, nil
}

type inprocWriter struct {
	mu       sync.Mutex
	header   http.Header
	snapshot http.Header
	status   int
	reason   string
	endErr   error
	ready    chan struct{}
	body     *inprocBody
}

func (w *inprocWriter) Header() http.Header { return w.header }

func (w *inprocWriter) committed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.snapshot != nil
}

func (w *inprocWriter) commit(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.snapshot != nil {
		return
	}
	snap := w.header.Clone()
	w.reason = http.StatusText(code)
	if v := snap.Get("X-Lptest-Reason"); v != "" {
		w.reason = v
	}
	if snap.Get("X-Lptest-Body-Error") != "" {
		w.endErr = io.ErrUnexpectedEOF
	}
	snap.Del("X-Lptest-Reason")
	snap.Del("X-Lptest-Body-Error")
	w.status, w.snapshot = code, snap
	close(w.ready)
}

func (w *inprocWriter) WriteHeader(code int) { w.commit(code) }

func (w *inprocWriter) Write(b []byte) (int, error) {
	if !w.committed() {
		if _, ok := w.header["Content-Type"]; !ok && len(b) > 0 && w.header.Get("Transfer-Encoding") == "" {
			w.header.Set("Content-Type", http.DetectContentType(b))
		}
		w.commit(http.StatusOK)
	}
	return w.body.write(b)
}

func (w *inprocWriter) Flush() { w.commit(http.StatusOK) }

// inprocBody is an unbounded pipe: the handler's writes never block.
type inprocBody struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	done   bool
	err    error
	closed chan struct{}
	once   sync.Once
}

func newInprocBody() *inprocBody {
	b := &inprocBody{closed: make(chan struct{})}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *inprocBody) write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done {
		return 0, io.ErrClosedPipe
	}
	b.buf = append(b.buf, p...)
	b.cond.Broadcast()
	return len(p), nil
}

func (b *inprocBody) finish(err error) {
	b.mu.Lock()
	if !b.done {
		b.done, b.err = true, err
	}
	b.cond.Broadcast()
	b.mu.Unlock()
}

func (b *inprocBody) closeWith(err error) {
	b.mu.Lock()
	b.buf = nil
	if !b.done || b.err == nil {
		b.done, b.err = true, err
	}
	b.cond.Broadcast()
	b.mu.Unlock()
	b.once.Do(func() { close(b.closed) })
}

func (b *inprocBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.buf) == 0 && !b.done {
		b.cond.Wait()
	}
	if len(b.buf) > 0 {
		n := copy(p, b.buf)
		b.buf = b.buf[n:]
		return n, nil
	}
	if b.err != nil {
		return 0, b.err
	}
	return 0, io.EOF
}

func (b *inprocBody) Close() error {
	b.closeWith(io.ErrClosedPipe)
	return nil
}

// ---------------------------------------------------------------------------
// Network test routes (net/*, scripts)

// delayRequest honors ?delay_ms=N on any route. It reports false when the
// request was cancelled meanwhile.
func delayRequest(r *http.Request) bool {
	ms, err := strconv.Atoi(r.URL.Query().Get("delay_ms"))
	if err != nil || ms <= 0 {
		return true
	}
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return true
	case <-r.Context().Done():
		return false
	}
}

var serveCounts = struct {
	sync.Mutex
	m map[string]int
}{m: map[string]int{}}

var sseFlag = make(chan struct{}, 16)

var beacons = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

// writeRaw answers with a status line and body the in-process transport
// can't express with a ResponseWriter alone (see serveInproc); over a real
// socket the connection is hijacked.
func writeRaw(w http.ResponseWriter, status int, reason string, header http.Header, body string, badChunk bool) {
	if _, inproc := w.(*inprocWriter); !inproc {
		if hj, ok := w.(http.Hijacker); ok {
			conn, buf, err := hj.Hijack()
			if err == nil {
				defer conn.Close()
				fmt.Fprintf(buf, "HTTP/1.1 %03d %s\r\n", status, reason)
				for k, vs := range header {
					for _, v := range vs {
						fmt.Fprintf(buf, "%s: %s\r\n", k, v)
					}
				}
				if badChunk {
					fmt.Fprintf(buf, "Transfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\nZZ\r\n", len(body), body)
				} else {
					fmt.Fprintf(buf, "Content-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
				}
				buf.Flush()
				return
			}
		}
	}
	for k, vs := range header {
		w.Header()[k] = vs
	}
	w.Header().Set("X-Lptest-Reason", reason)
	if badChunk {
		w.Header().Set("X-Lptest-Body-Error", "1")
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// serveNetRoute serves the dynamic routes of the network tests. It reports
// whether it handled the request.
func serveNetRoute(w http.ResponseWriter, r *http.Request, text func(status int, ct, body string)) bool {
	path := r.URL.Path
	h := w.Header()
	switch {
	case strings.HasPrefix(path, "/serve-count/"):
		file := strings.TrimPrefix(path, "/serve-count/")
		ext := filepath.Ext(file)
		name := strings.TrimSuffix(file, ext)
		serveCounts.Lock()
		serveCounts.m[name]++
		n := serveCounts.m[name]
		serveCounts.Unlock()
		h.Set("Cache-Control", "no-store")
		if ext == ".css" {
			if strings.HasSuffix(name, "_failed") {
				h.Set("X-Lptest-Body-Error", "1")
			}
			text(200, "text/css", fmt.Sprintf(":root { --serve-count-%s: %d; }", name, n))
		} else {
			text(200, "text/javascript", fmt.Sprintf("window.__serve_count_%s = %d;", name, n))
		}
	case path == "/xhr/binary":
		text(200, "application/octet-stream", "\x00\x00\x01\x02\x00\x00\x09")
	case path == "/xhr/latin1":
		text(200, "text/plain; charset=iso-8859-1", "caf\xe9")
	case path == "/xhr/shift_jis":
		text(200, "text/plain; charset=shift_jis", "\x82\xa0\x93\xfa")
	case path == "/xhr/utf16le_bom":
		text(200, "text/plain; charset=iso-8859-1", "\xff\xfeh\x00i\x00")
	case path == "/xhr/latin1.html":
		text(200, "text/html; charset=iso-8859-1", "<p>caf\xe9</p>")
	case path == "/xhr/latin1_meta.html":
		text(200, "text/html", "<meta charset=\"iso-8859-1\"><p>caf\xe9</p>")
	case path == "/xhr/utf8_bom.html":
		text(200, "text/html; charset=iso-8859-1", "\xef\xbb\xbf<p>caf\xc3\xa9</p>")
	case path == "/xhr/latin1.xml":
		text(200, "application/xml", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><r>caf\xe9</r>")
	case path == "/xhr/latin1_header.xml":
		text(200, "application/xml; charset=iso-8859-1", "<?xml version=\"1.0\"?><r>caf\xe9</r>")
	case path == "/xhr/xml_as_text":
		text(200, "text/plain", `<?xml version="1.0"?><catalog><item id="a"/><item id="b"/></catalog>`)
	case path == "/xhr/invalid_content_type":
		text(200, "application/json, charset=utf-8", `{"over":"9000!!!"}`)
	case path == "/xhr/no_content_type":
		h["Content-Type"] = nil // no sniffing
		text(200, "", "1234567890")
	case path == "/xhr/duplicate_headers":
		h["Content-Type"] = nil
		h.Set("X-A", "a")
		h.Add("X-B", "1")
		h.Add("X-B", "2")
		h.Add("X-B", "3")
		h["x_c"] = []string{"c"}
		text(200, "", "")
	case path == "/xhr/reason":
		writeRaw(w, 503, "HOUSTON WE HAVE A", http.Header{"Content-Type": {"text/plain"}}, "reason", false)
	case path == "/raw/status_999":
		writeRaw(w, 999, "Request denied", http.Header{"Content-Type": {"text/plain"}}, "denied", false)
	case path == "/raw/bad_chunk":
		writeRaw(w, 200, "OK", http.Header{"Content-Type": {"text/plain"}}, "partial", true)
	case path == "/raw/cacheable":
		h.Set("Cache-Control", "public, max-age=3600")
		text(200, "text/plain", "cacheable")
	case path == "/xhr/401":
		h.Set("WWW-Authenticate", `Basic realm="lptest"`)
		text(401, "text/plain", "Unauthorized")
	case path == "/xhr/hang":
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
			return true
		}
		text(200, "text/plain", "hang")
	case path == "/xhr/bad_gzip":
		h.Set("Content-Encoding", "gzip")
		text(200, "text/plain", "this is not gzip")
	case path == "/echo_headers":
		var names []string
		for k := range r.Header {
			names = append(names, k)
		}
		sort.Strings(names)
		var sb strings.Builder
		for _, k := range names {
			fmt.Fprintf(&sb, "%s: %s\n", k, strings.Join(r.Header[k], ", "))
		}
		h.Set("Access-Control-Allow-Origin", "*")
		text(200, "text/plain", sb.String())
	case path == "/echo_body":
		h.Set("Access-Control-Allow-Origin", "*")
		b, _ := io.ReadAll(r.Body)
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = "text/plain"
		}
		text(200, ct, string(b))
	case path == "/echo_method":
		h.Set("Access-Control-Allow-Origin", "*")
		text(200, "text/html; charset=utf-8", "<html><body>method="+r.Method+"</body></html>")
	case strings.HasPrefix(path, "/redirect-127/"):
		http.Redirect(w, r, "http://127.0.0.1:9582/"+strings.TrimPrefix(path, "/redirect-127/"), http.StatusFound)
	case path == "/set-cookie-lax":
		h.Set("Set-Cookie", "xsite_redirect_lax=1; SameSite=Lax")
		text(200, "text/html", "<p>lax")
	case path == "/echo_referer":
		h.Set("Access-Control-Allow-Origin", "*")
		ref := r.Header.Get("Referer")
		if ref == "" {
			ref = "NONE"
		}
		text(200, "text/html; charset=utf-8", "<html><body>referer="+ref+"</body></html>")
	case path == "/redirect_same_echo_headers":
		http.Redirect(w, r, "/echo_headers", http.StatusFound)
	case path == "/redirect_cross_echo_headers":
		http.Redirect(w, r, "http://localhost:9582/echo_headers", http.StatusFound)
	case path == "/redirect_same_echo_referer":
		http.Redirect(w, r, "/echo_referer", http.StatusFound)
	case path == "/redirect_cross_echo_referer":
		http.Redirect(w, r, "http://localhost:9582/echo_referer", http.StatusFound)
	case path == "/redirect_a_b_a":
		http.Redirect(w, r, "http://localhost:9582/redirect_b_a", http.StatusFound)
	case path == "/redirect_b_a":
		h.Set("Access-Control-Allow-Origin", "*")
		http.Redirect(w, r, "http://127.0.0.1:9582/cors_expose_headers_listed", http.StatusFound)
	case path == "/cors_expose_headers_listed":
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", "X-Secret")
		h.Set("X-Secret", "s3cr3t")
		h.Set("X-Hidden", "hidden")
		text(200, "text/plain", "listed")
	case path == "/cors_expose_headers_unlisted":
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("X-Secret", "s3cr3t")
		text(200, "text/plain", "unlisted")
	case path == "/set_cookie":
		h.Add("Set-Cookie", "lptest_xhr=1; Path=/")
		h.Set("X-Visible", "yes")
		text(200, "text/plain", "cookie set")
	case strings.HasPrefix(path, "/sse/"):
		serveSSE(w, r, text)
	case strings.HasPrefix(path, "/beacon/store/"):
		id := strings.TrimPrefix(path, "/beacon/store/")
		b, _ := io.ReadAll(r.Body)
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = "(missing)"
		}
		start := b
		if len(start) > 32 {
			start = start[:32]
		}
		beacons.Lock()
		beacons.m[id] = fmt.Sprintf("%s|%s|%d|%s", r.Method, ct, len(b), start)
		beacons.Unlock()
		if r.Method == http.MethodOptions {
			text(204, "", "") // a preflight that allows nothing
		} else {
			text(200, "text/plain", "stored")
		}
	case strings.HasPrefix(path, "/beacon/read/"):
		beacons.Lock()
		rec, ok := beacons.m[strings.TrimPrefix(path, "/beacon/read/")]
		beacons.Unlock()
		if !ok {
			rec = "(missing)"
		}
		text(200, "text/plain", rec)
	default:
		return false
	}
	return true
}

func serveSSE(w http.ResponseWriter, r *http.Request, text func(status int, ct, body string)) {
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	switch strings.TrimPrefix(r.URL.Path, "/sse/") {
	case "simple":
		text(200, "text/event-stream", "data: first\n\nevent: custom\nid: 42\ndata: a\ndata: b\n\n")
	case "streaming":
		h.Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		io.WriteString(w, "data: first\n\n")
		flush()
		select {
		case <-sseFlag:
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, "data: second\n\n")
	case "flag":
		select {
		case sseFlag <- struct{}{}:
		default:
		}
		text(200, "text/plain", "ok")
	case "reconnect":
		if r.Header.Get("Last-Event-ID") == "" {
			text(200, "text/event-stream", "retry: 10\nid: 1\ndata: one\n\n")
		} else {
			text(200, "text/event-stream", "data: two\n\n")
		}
	case "long_retry":
		text(200, "text/event-stream", "retry: 60000\n\n")
	case "badmime":
		text(200, "text/plain", "data: nope\n\n")
	default:
		text(404, "text/plain", "Not Found")
	}
}

// testLogger discards logs unless LPTEST_LOG is set (then errors go to stderr).
func testLogger() *slog.Logger {
	if os.Getenv("LPTEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// ---------------------------------------------------------------------------
// WebSocket test server (ws://127.0.0.1:9584), served in-process over a pipe

// serveWSInproc answers a WebSocket upgrade with a 101 whose body is the
// client end of a pipe; wsServe runs the server end. Query parameters pick
// the Sec-WebSocket-Protocol reply: protocol=X sends X (even empty), and
// multiple-protocols=true sends two headers.
func serveWSInproc(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	key := req.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") || key == "" {
		return &http.Response{StatusCode: 400, Status: "400 Bad Request", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: http.Header{}, Body: io.NopCloser(strings.NewReader("not a websocket upgrade")), Request: req}, nil
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	h := http.Header{}
	h.Set("Upgrade", "websocket")
	h.Set("Connection", "Upgrade")
	h.Set("Sec-WebSocket-Accept", base64.StdEncoding.EncodeToString(sum[:]))
	q := req.URL.Query()
	if q.Get("multiple-protocols") == "true" {
		h["Sec-Websocket-Protocol"] = []string{"proto1", "proto2"}
	} else if q.Has("protocol") {
		h["Sec-Websocket-Protocol"] = []string{q.Get("protocol")}
	}
	client, server := net.Pipe()
	go wsServe(server, req.Header.Clone())
	return &http.Response{StatusCode: 101, Status: "101 Switching Protocols", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: h, Body: client, ContentLength: -1, Request: req}, nil
}

// wsServe is the echo server: text "x" -> "echo-x", binary b -> 0xEE+b, plus
// commands: send-large:N, send-fragmented, close:CODE:REASON, force-close,
// get-cookie and get-origin. A client close frame is echoed, then the
// connection closes.
func wsServe(conn net.Conn, hdr http.Header) {
	defer conn.Close()
	var wmu sync.Mutex
	send := func(fin bool, op byte, payload []byte) error {
		b := []byte{op}
		if fin {
			b[0] |= 0x80
		}
		switch n := len(payload); {
		case n < 126:
			b = append(b, byte(n))
		case n <= 0xffff:
			b = append(b, 126, byte(n>>8), byte(n))
		default:
			b = append(b, 127)
			b = binary.BigEndian.AppendUint64(b, uint64(n))
		}
		wmu.Lock()
		defer wmu.Unlock()
		_, err := conn.Write(append(b, payload...))
		return err
	}
	br := bufio.NewReader(conn)
	var msg []byte
	var msgOp byte
	closing := false
	for {
		var head [2]byte
		if _, err := io.ReadFull(br, head[:]); err != nil {
			return
		}
		fin, op := head[0]&0x80 != 0, head[0]&0x0f
		n := uint64(head[1] & 0x7f)
		switch n {
		case 126:
			var e [2]byte
			if _, err := io.ReadFull(br, e[:]); err != nil {
				return
			}
			n = uint64(binary.BigEndian.Uint16(e[:]))
		case 127:
			var e [8]byte
			if _, err := io.ReadFull(br, e[:]); err != nil {
				return
			}
			n = binary.BigEndian.Uint64(e[:])
		}
		if head[1]&0x80 == 0 || n > 64<<20 {
			return // client frames must be masked
		}
		var mask [4]byte
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
		switch op {
		case 0x8: // close: echo it (unless it answers ours) and hang up
			if !closing {
				_ = send(true, 0x8, payload)
			}
			return
		case 0x9:
			_ = send(true, 0xA, payload)
			continue
		case 0xA:
			continue
		case 0x0:
			msg = append(msg, payload...)
		case 0x1, 0x2:
			msgOp, msg = op, payload
		default:
			return
		}
		if !fin {
			continue
		}
		data := msg
		if msgOp == 0x2 {
			_ = send(true, 0x2, append([]byte{0xEE}, data...))
			continue
		}
		text := string(data)
		switch {
		case strings.HasPrefix(text, "send-large:"):
			size, _ := strconv.Atoi(strings.TrimPrefix(text, "send-large:"))
			b := make([]byte, size)
			for i := range b {
				b[i] = byte('A' + i%26)
			}
			_ = send(true, 0x1, b)
		case text == "send-fragmented":
			_ = send(false, 0x2, []byte{1})
			_ = send(true, 0x0, []byte{2, 3})
			_ = send(false, 0x1, []byte("ab"))
			_ = send(true, 0x9, []byte("ping")) // a control frame between fragments
			_ = send(false, 0x0, []byte("c"))
			_ = send(true, 0x0, []byte("d"))
			_ = send(true, 0x1, []byte("end"))
		case strings.HasPrefix(text, "close:"):
			parts := strings.SplitN(text, ":", 3)
			code, _ := strconv.Atoi(parts[1])
			p := binary.BigEndian.AppendUint16(nil, uint16(code))
			if len(parts) == 3 {
				p = append(p, parts[2]...)
			}
			_ = send(true, 0x8, p)
			// the loop reads the client's close reply, then hangs up
			closing = true
			conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		case text == "force-close":
			return
		case text == "get-cookie":
			_ = send(true, 0x1, []byte("cookie:"+hdr.Get("Cookie")))
		case text == "get-origin":
			_ = send(true, 0x1, []byte("origin:"+hdr.Get("Origin")))
		default:
			_ = send(true, 0x1, []byte("echo-"+text))
		}
	}
}
