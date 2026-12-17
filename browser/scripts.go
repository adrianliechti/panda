package browser

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/net/html"
	"panda/internal/htmlparse"
	"panda/js"
)

// ---------------------------------------------------------------------------
// Compilation with a shared cache, for the browser's own scripts (compiled
// scripts are shared by every runtime; page scripts are compiled by the
// realm that runs them).

type programCache struct {
	mu    sync.Mutex
	items map[[32]byte]*js.Script
}

var progCache = &programCache{items: map[[32]byte]*js.Script{}}

func (b *Browser) compile(name, src string) (*js.Script, error) {
	key := sha256.Sum256([]byte(name + "\x00" + src))
	progCache.mu.Lock()
	defer progCache.mu.Unlock()
	if p := progCache.items[key]; p != nil {
		return p, nil
	}
	prg, err := js.Compile(name, src)
	if err != nil {
		return nil, err
	}
	progCache.items[key] = prg
	return prg, nil
}

// ---------------------------------------------------------------------------
// Script elements

type scriptKind int

const (
	scriptNone scriptKind = iota
	scriptClassic
	scriptModule
)

func scriptKindOf(n *html.Node) scriptKind {
	if n.Namespace != "" && n.Namespace != "svg" {
		return scriptNone
	}
	typ := strings.ToLower(strings.TrimSpace(attr(n, "type")))
	if typ == "" {
		if lang, ok := getAttr(n, "language"); ok && lang != "" && !strings.HasPrefix(strings.ToLower(lang), "javascript") {
			return scriptNone
		}
		return scriptClassic
	}
	switch typ {
	case "module":
		return scriptModule
	case "text/javascript", "application/javascript", "text/ecmascript", "application/ecmascript",
		"application/x-javascript", "application/x-ecmascript", "text/jscript", "text/livescript",
		"text/javascript1.0", "text/javascript1.1", "text/javascript1.2", "text/javascript1.3",
		"text/javascript1.4", "text/javascript1.5", "text/x-javascript", "text/x-ecmascript":
		return scriptClassic
	}
	return scriptNone
}

type scriptFetch struct {
	done   chan struct{}
	src    string // the body, UTF-8 decoded
	url    *url.URL
	reqURL string
	err    error
	raw    []byte // the body when not ASCII-only, for classic scripts (encoding.go)
	ctype  string // the response's Content-Type
}

// fetchScript fetches a script, adopting a preload (the preload scanner's
// or a <link rel=preload/modulepreload> hint's) of the same URL if any.
func (c *Context) fetchScript(u *url.URL) *scriptFetch {
	if f := c.preloads[u.String()]; f != nil {
		delete(c.preloads, u.String())
		return f
	}
	return c.startFetch(u, "no-cors")
}

// moduleFetch is fetchScript for a module script (a cors request), adopting
// a preload of it.
func (c *Context) moduleFetch(u *url.URL) *scriptFetch {
	if f := c.preloads[u.String()]; f != nil {
		delete(c.preloads, u.String())
		return f
	}
	return c.startFetch(u, "cors")
}

// preload starts a speculative fetch of u for a later consumer.
func (c *Context) preload(u *url.URL) *scriptFetch {
	if c.preloads == nil {
		c.preloads = map[string]*scriptFetch{}
	}
	if f := c.preloads[u.String()]; f != nil {
		return f
	}
	f := c.startFetch(u, "no-cors")
	c.preloads[u.String()] = f
	return f
}

// linkConnected handles <link rel=preload as=script> and
// <link rel=modulepreload> hints: fetch once, fire load/error at the link.
func (c *Context) linkConnected(n *html.Node) {
	if c.linkHints[n] || n.Namespace != "" {
		return
	}
	rels := strings.Fields(strings.ToLower(attr(n, "rel")))
	hint := false
	for _, r := range rels {
		if r == "modulepreload" || (r == "preload" && strings.EqualFold(strings.TrimSpace(attr(n, "as")), "script")) {
			hint = true
		}
	}
	href, ok := getAttr(n, "href")
	if !hint || !ok || strings.TrimSpace(href) == "" {
		return
	}
	u, err := c.resolve(href)
	if err != nil {
		return
	}
	if c.linkHints == nil {
		c.linkHints = map[*html.Node]bool{}
	}
	c.linkHints[n] = true
	if c.hintedURLs == nil {
		c.hintedURLs = map[string]bool{}
	}
	d := c.delayLoad()
	fire := func(typ string) {
		if !c.disposed {
			c.dispatchSimple(c.wrap(n), typ, false, false)
		}
		if d {
			c.undelayLoad()
		}
	}
	if c.hintedURLs[u.String()] {
		// A duplicate hint: no fetch, a synthetic load event.
		c.page.post(func() { fire("load") })
		return
	}
	c.hintedURLs[u.String()] = true
	f := c.preload(u)
	go func() {
		<-f.done
		c.page.post(func() {
			if f.err != nil {
				fire("error")
			} else {
				fire("load")
			}
		})
	}()
}

// startFetch fetches a script in the given request mode (no-cors for a
// classic script, cors for a module).
func (c *Context) startFetch(u *url.URL, mode string) *scriptFetch {
	f := &scriptFetch{done: make(chan struct{}), url: u, reqURL: u.String()}
	p := c.page
	p.requestStarted()
	referrer, docURL := c.url.String(), c.url
	ctx, untrack := c.stoppableLoad() // window.stop() aborts it (navigation.go)
	go func() {
		defer close(f.done)
		defer p.post(func() { untrack(); p.requestFinished() })
		res, err := p.doRequest(ctx, resourceRequest{url: u, typ: "Script", loaderID: c.loaderID, referrer: referrer,
			dest: "script", mode: mode, initiator: docURL, headers: http.Header{"Accept": {"*/*"}}})
		if err != nil {
			f.err = err
			return
		}
		if res.status >= 400 {
			f.err = fmt.Errorf("HTTP %d", res.status)
			return
		}
		f.setBody(res.body, res.headers.Get("Content-Type")) // encoding.go
		f.url = res.url
	}()
	return f
}

func (c *Context) resolve(ref string) (*url.URL, error) {
	// The URL parser drops leading and trailing C0 controls and spaces,
	// and ASCII tabs and newlines anywhere.
	ref = strings.TrimFunc(ref, func(r rune) bool { return r <= ' ' })
	if strings.ContainsAny(ref, "\t\n\r") {
		ref = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, ref)
	}
	base := c.baseURL()
	r, err := url.Parse(ref)
	if err != nil {
		// Go rejects some input the WHATWG parser accepts.
		if w := c.parseURLW(ref); w != nil {
			return w.toNetURL(), nil
		}
		return nil, err
	}
	return base.ResolveReference(r), nil
}

// resolveNav resolves a navigation URL (location setters, window.open):
// it fails, like the WHATWG parser, on input that isn't a valid URL even
// where Go's lenient parser would accept it.
func (c *Context) resolveNav(ref string) (*url.URL, error) {
	w := c.parseURLW(ref)
	if w == nil {
		return nil, errInvalidURL
	}
	if u, err := c.resolve(ref); err == nil {
		return u, nil
	}
	return w.toNetURL(), nil
}

func (c *Context) baseURL() *url.URL {
	fallback := c.fallbackBaseURL() // about:blank/srcdoc: the creator's base
	// Cached per tree version and fallback (URL getters call this often).
	fs := fallback.String()
	if c.baseCache != nil && c.baseCacheVer == c.treeVersion && c.baseCacheFallback == fs {
		u := *c.baseCache
		return &u
	}
	u := *c.computeBaseURL(fallback)
	c.baseCache, c.baseCacheVer, c.baseCacheFallback = &u, c.treeVersion, fs
	cp := u
	return &cp
}

func (c *Context) computeBaseURL(fallback *url.URL) *url.URL {
	if b := findFirst(c.doc, func(n *html.Node) bool { return isTag(n, "base") && hasAttr(n, "href") }); b != nil {
		href := strings.TrimFunc(attr(b, "href"), func(r rune) bool { return r <= ' ' })
		href = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(href)
		if r, err := url.Parse(href); err == nil {
			u := fallback.ResolveReference(r)
			// HTML "set the frozen base URL": data: and javascript: URLs
			// can't be base URLs.
			if u.Scheme != "data" && u.Scheme != "javascript" {
				return u
			}
		}
	}
	return fallback
}

func (c *Context) resolveAttrURL(n *html.Node, name string) string {
	v, ok := getAttr(n, name)
	if !ok {
		return ""
	}
	u, err := c.resolve(v)
	if err != nil {
		return v
	}
	return u.String()
}

// parseStep is one node of the parsed document, in tree order, with the
// parent the parser put it in. A step with run set executes a pending
// parser-blocking script instead.
type parseStep struct {
	n, parent *html.Node
	run       *scriptRun
}

func isScriptElement(n *html.Node) bool {
	return isTag(n, "script") || (n.Type == html.ElementNode && n.Namespace == "svg" && n.Data == "script")
}

// scriptRun is a prepared script element waiting to execute.
type scriptRun struct {
	n           *html.Node
	kind        scriptKind
	external    bool
	fetch       *scriptFetch
	source      string // inline source text, as it was when prepared
	ready       bool   // ordered scripts: fetched
	graphLoaded bool   // module scripts: static imports fetched
	delaying    bool   // delays the load event
	encoding    string // classic external scripts: the fallback encoding (encoding.go)
}

// parserState is the state of the document's (emulated) parser.
type parserState struct {
	steps    []parseStep
	pos      int
	insertAt int  // where markup written by the running script goes
	paused   bool // a written parser-blocking script is pending
	blocking *scriptRun
	deferred []*scriptRun
	prefetch map[*html.Node]*scriptFetch
	subst    map[*html.Node]*html.Node // parser node -> constructed element
}

// collectSteps takes the children of p apart into parse steps (script
// elements keep their content).
func collectSteps(p *html.Node, steps []parseStep) []parseStep {
	var collect func(p *html.Node)
	collect = func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			steps = append(steps, parseStep{n: ch, parent: p})
			if !isScriptElement(ch) {
				collect(ch)
			}
		}
	}
	first := len(steps)
	collect(p)
	for _, st := range steps[first:] {
		if !isScriptElement(st.n) {
			st.n.FirstChild, st.n.LastChild = nil, nil
		}
		st.n.Parent, st.n.PrevSibling, st.n.NextSibling = nil, nil, nil
	}
	p.FirstChild, p.LastChild = nil, nil
	return steps
}

// load builds the document and runs its scripts like an incremental parser
// would, then fires the load events.
//
// The markup was parsed up front (x/net/html has no script-pausing parser),
// so the tree is taken apart and its nodes are inserted again one by one in
// tree order: a script only sees the nodes before it, document.write output
// lands after the running script, mutation observers and custom elements see
// parser insertions, and a script that moves or removes an open element
// doesn't stop the parser from appending to it.
func (c *Context) load() {
	if c.disposed {
		return
	}
	sp := &parserState{prefetch: map[*html.Node]*scriptFetch{}}
	sp.steps = collectSteps(c.doc, nil)
	c.sp = sp

	// Speculative fetch of external scripts (the preload scanner),
	// resolved against the <base> seen so far.
	base := c.url
	for _, st := range sp.steps {
		n := st.n
		if isTag(n, "base") && base == c.url {
			if href, ok := getAttr(n, "href"); ok {
				if r, err := url.Parse(strings.TrimSpace(href)); err == nil {
					base = c.url.ResolveReference(r)
				}
			}
		}
		if isTag(n, "link") {
			rel := " " + strings.ToLower(attr(n, "rel")) + " "
			if strings.Contains(rel, " modulepreload ") || (strings.Contains(rel, " preload ") && strings.EqualFold(attr(n, "as"), "script")) {
				if r, err := url.Parse(strings.TrimSpace(attr(n, "href"))); err == nil && strings.TrimSpace(attr(n, "href")) != "" {
					c.preload(base.ResolveReference(r))
				}
			}
			continue
		}
		if !isScriptElement(n) {
			continue
		}
		kind := scriptKindOf(n)
		if kind == scriptNone || (kind == scriptClassic && hasAttr(n, "nomodule")) {
			continue
		}
		if src, ok := getAttr(n, "src"); ok && strings.TrimSpace(src) != "" {
			if r, err := url.Parse(strings.TrimSpace(src)); err == nil {
				sp.prefetch[n] = c.preload(base.ResolveReference(r))
			}
		}
	}

	c.parsing = true
	for sp.pos = 0; sp.pos < len(sp.steps); sp.pos++ {
		if c.disposed || c.page.pendingNav != nil {
			break
		}
		sp.insertAt, sp.paused = sp.pos+1, false
		st := sp.steps[sp.pos]
		if st.run != nil {
			c.runBlocking(st.run)
			continue
		}
		if b := c.parserInsert(st); b != nil {
			c.runBlocking(b)
		}
	}
	c.parsing = false
	c.sp = nil
	if c.disposed {
		return
	}
	c.microtaskCheckpoint()
	c.setReadyState("interactive")
	c.runDeferred(sp.deferred, c.afterParsing)
}

// runDeferred executes the deferred scripts in order, each once it (and
// its module graph) has downloaded; the event loop runs (async scripts,
// timers) while waiting.
func (c *Context) runDeferred(list []*scriptRun, then func()) {
	c.runDeferredGen(list, then, c.parseGen)
}

// runDeferredGen stops when document.open() aborted the parser (parseGen
// changed): the remaining deferred scripts and "the end" are dropped.
func (c *Context) runDeferredGen(list []*scriptRun, then func(), gen int) {
	if c.disposed || c.parseGen != gen {
		return
	}
	if len(list) == 0 || c.page.pendingNav != nil {
		then()
		return
	}
	r := list[0]
	c.whenScriptReady(r, func() {
		if c.disposed || c.parseGen != gen {
			return
		}
		c.executeScript(r)
		c.runDeferredGen(list[1:], then, gen)
	})
}

// whenScriptReady calls fn once r's source has downloaded and, for a
// module, its static imports too: right away when that is already the
// case, else from a task (delaying the load event meanwhile).
func (c *Context) whenScriptReady(r *scriptRun, fn func()) {
	if r.fetch != nil {
		select {
		case <-r.fetch.done:
		default:
			d := c.delayLoad()
			go func() {
				<-r.fetch.done
				c.page.post(func() {
					if !c.disposed {
						c.whenScriptReady(r, fn)
					}
					if d {
						c.undelayLoad()
					}
				})
			}()
			return
		}
	}
	if r.kind != scriptModule || r.graphLoaded {
		fn()
		return
	}
	code, base := r.source, c.url
	if r.fetch != nil {
		if r.fetch.err != nil {
			fn()
			return
		}
		code, base = r.fetch.src, r.fetch.url
	}
	d := false
	sync := true
	c.loadModuleGraph(base, code, func() {
		r.graphLoaded = true
		if !sync && c.disposed {
			return
		}
		fn()
		if d {
			c.undelayLoad()
		}
	})
	sync = false
	if !r.graphLoaded {
		d = c.delayLoad()
	}
}

// afterParsing fires DOMContentLoaded and schedules the load event.
func (c *Context) afterParsing() {
	c.dispatchSimple(c.wrap(c.doc), "DOMContentLoaded", true, false)
	c.page.emit(LifecycleEvent{Name: "DOMContentLoaded", LoaderID: c.loaderID})
	c.emitFrame(FrameDOMContentLoaded)
	if c.disposed {
		return
	}
	// Async and ordered scripts, and child frames still loading, delay the
	// load event (frames.go).
	c.finishLoad(func() {
		c.firingLoad++
		defer func() { c.firingLoad-- }()
		c.setReadyState("complete")
		c.dispatchWithTargetOverride(c.newEventObject("Event", "load", false, false)) // target: the document
		c.navTimingMark("loadEventEnded")                                             // perf_nav.go
		ev := c.newEventObject("PageTransitionEvent", "pageshow", false, false)
		c.setEventField(ev, "persisted", false)
		c.dispatch(c.window, ev)
		c.emitFrame(FrameLoaded)
		c.page.onDocumentLoaded(c)
	})
}

// parserInsert inserts the node of one parse step. For a script it then
// prepares it, returning the parser-blocking script to execute, if any.
func (c *Context) parserInsert(st parseStep) *scriptRun {
	sp := c.sp
	n, parent := st.n, st.parent
	if r := sp.subst[parent]; r != nil {
		parent = r
	}
	if !isScriptElement(n) {
		if r := c.parserCreateElement(n); r != n {
			if sp.subst == nil {
				sp.subst = map[*html.Node]*html.Node{}
			}
			sp.subst[n] = r
			n = r
		}
		if n.Parent != nil || c.hostIncludingContains(n, parent) {
			// A callback already gave the element a parent: the parser
			// leaves it there (whatwg/html#12494).
			return nil
		}
		if last := parent.LastChild; n.Type == html.TextNode && last != nil && last.Type == html.TextNode {
			// The parser appends characters to an adjacent Text node.
			c.setData(last, last.Data+n.Data)
			return nil
		}
		c.ceScope(func() {
			prev := parent.LastChild
			parent.AppendChild(n)
			c.queueMutation(mutationRecord{typ: "childList", target: parent, added: []*html.Node{n}, prev: prev})
			c.afterInsert([]*html.Node{n})
		})
		return nil
	}
	// A script created by the parser: parser-inserted, not force-async.
	c.parserScripts[n] = true
	c.nonAsync[n] = true
	prev := parent.LastChild
	parent.AppendChild(n)
	c.queueMutation(mutationRecord{typ: "childList", target: parent, added: []*html.Node{n}, prev: prev})
	// Pending microtasks (mutation observers of the nodes parsed so far)
	// run before the script is prepared.
	c.microtaskCheckpoint()
	sp.blocking = nil
	c.prepareScript(n)
	b := sp.blocking
	sp.blocking = nil
	return b
}

// runBlocking executes a parser-blocking script once it has downloaded.
func (c *Context) runBlocking(r *scriptRun) {
	c.microtaskCheckpoint()
	c.cssBlockingWait() // script-blocking style sheets (css_link.go)
	c.executeScript(r)
}

// parserWrite handles document.write while the parser runs a script: the
// markup is parsed and inserted after the script right away, running inline
// scripts as it goes; a parser-blocking script and everything after it wait
// until the running script returns.
func (c *Context) parserWrite(markup string) bool {
	sp := c.sp
	if sp == nil || c.currentScript == nil || c.currentScript.Parent == nil {
		return false
	}
	parent := c.currentScript.Parent
	holder := &html.Node{Type: html.ElementNode, Data: parent.Data, DataAtom: parent.DataAtom, Namespace: parent.Namespace}
	if parent.Type != html.ElementNode {
		holder.Data, holder.DataAtom, holder.Namespace = "body", 0, ""
	}
	ctx := &html.Node{Type: html.ElementNode, Data: holder.Data, DataAtom: holder.DataAtom, Namespace: holder.Namespace}
	nodes, err := htmlparse.ParseFragmentWithOptions(strings.NewReader(markup), ctx, htmlparse.ParseOptionEnableScripting(true), htmlparse.ParseOptionHeadContextInHead())
	if err != nil {
		return true
	}
	for _, n := range nodes {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
		holder.AppendChild(n)
	}
	c.extractTemplates(holder)
	c.attachDeclarativeShadows(holder, nil)
	steps := collectSteps(holder, nil)
	for i := range steps {
		if steps[i].parent == holder {
			steps[i].parent = parent
		}
	}
	splice := func(rest []parseStep) {
		if len(rest) == 0 {
			return
		}
		at := sp.insertAt
		if at > len(sp.steps) {
			at = len(sp.steps)
		}
		tail := append(append([]parseStep(nil), rest...), sp.steps[at:]...)
		sp.steps = append(sp.steps[:at], tail...)
		sp.insertAt = at + len(rest)
	}
	if sp.paused {
		splice(steps)
		return true
	}
	for i, st := range steps {
		if b := c.parserInsert(st); b != nil {
			splice(append([]parseStep{{run: b}}, steps[i+1:]...))
			sp.paused = true
			return true
		}
		if sp.paused {
			splice(steps[i+1:])
			return true
		}
	}
	return true
}

// childText returns the concatenated data of n's Text children.
func childText(n *html.Node) string {
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			sb.WriteString(ch.Data)
		}
	}
	return sb.String()
}

// prepareScript implements "prepare the script element".
func (c *Context) prepareScript(n *html.Node) {
	if c.startedScripts[n] || c.disposed {
		return
	}
	if c.page.scriptsOff() {
		return // "if scripting is disabled for el, then return" (scripting.go)
	}
	parserInserted := c.parserScripts[n]
	delete(c.parserScripts, n)
	if parserInserted && !hasAttr(n, "async") {
		delete(c.nonAsync, n) // force async
	}
	src, hasSrc := getAttr(n, "src")
	source := childText(n)
	if !hasSrc && source == "" {
		return
	}
	if !c.isConnected(n) {
		return
	}
	kind := scriptKindOf(n)
	importMap := kind == scriptNone && n.Namespace == "" && strings.EqualFold(strings.TrimSpace(attr(n, "type")), "importmap")
	if kind == scriptNone && !importMap {
		return
	}
	if parserInserted {
		c.parserScripts[n] = true
		c.nonAsync[n] = true
	}
	c.startedScripts[n] = true
	if kind == scriptClassic && hasAttr(n, "nomodule") {
		return
	}
	if importMap {
		if hasSrc {
			c.queueScriptError(n)
		}
		return // import maps are read from the document (importMap)
	}
	r := &scriptRun{n: n, kind: kind}
	if hasSrc {
		if strings.TrimSpace(src) == "" {
			c.queueScriptError(n)
			return
		}
		u, err := c.resolve(src)
		if err != nil {
			c.queueScriptError(n)
			return
		}
		r.external = true
		r.fetch = c.fetchScript(u)
		if kind == scriptClassic {
			r.encoding = c.scriptEncoding(n) // encoding.go
		}
	} else {
		r.source = source
	}
	async := hasAttr(n, "async")
	switch {
	case parserInserted && !async && ((r.external && kind == scriptClassic && hasAttr(n, "defer")) || kind == scriptModule):
		if c.sp != nil {
			c.sp.deferred = append(c.sp.deferred, r)
		} else {
			c.scriptASAP(r)
		}
	case parserInserted && !async && r.external:
		if c.sp != nil {
			c.sp.blocking = r
		} else {
			c.executeScript(r)
		}
	case r.external || kind == scriptModule:
		if async || !c.nonAsync[n] {
			c.scriptASAP(r)
		} else {
			c.scriptOrdered(r)
		}
	default:
		if parserInserted {
			c.cssBlockingWait() // script-blocking style sheets (css_link.go)
		}
		c.executeScript(r)
	}
}

// queueScriptError fires error at a script element from a task.
func (c *Context) queueScriptError(n *html.Node) {
	d := c.delayLoad()
	c.page.post(func() {
		if !c.disposed {
			c.dispatchSimple(c.wrap(n), "error", false, false)
		}
		if d {
			c.undelayLoad()
		}
	})
}

// scriptASAP adds r to the set of scripts that execute as soon as
// possible: from a task, once downloaded.
func (c *Context) scriptASAP(r *scriptRun) {
	r.delaying = c.delayLoad()
	run := func() {
		if !c.disposed {
			c.executeScript(r)
		}
		if r.delaying {
			r.delaying = false
			c.undelayLoad()
		}
	}
	c.page.post(func() { c.whenScriptReady(r, run) })
}

// scriptOrdered adds r to the list of scripts that execute in order as
// soon as possible.
func (c *Context) scriptOrdered(r *scriptRun) {
	r.delaying = c.delayLoad()
	c.orderedScripts = append(c.orderedScripts, r)
	ready := func() {
		r.ready = true
		for len(c.orderedScripts) > 0 && c.orderedScripts[0].ready && !c.disposed {
			h := c.orderedScripts[0]
			c.orderedScripts = c.orderedScripts[1:]
			c.executeScript(h)
			if h.delaying {
				h.delaying = false
				c.undelayLoad()
			}
		}
	}
	c.page.post(func() { c.whenScriptReady(r, ready) })
}

// delayLoad delays the document's load event; undelayLoad releases it.
func (c *Context) delayLoad() bool {
	if c.readyState == "complete" {
		return false
	}
	c.fx().delayCount++
	return true
}

func (c *Context) undelayLoad() {
	r := c.fx()
	if r.delayCount > 0 {
		r.delayCount--
	}
	if r.delayCount == 0 && r.loadWaiter != nil {
		w := r.loadWaiter
		r.loadWaiter = nil
		c.page.post(func() {
			if !c.disposed {
				w()
			}
		})
	}
}

// prefetched returns the speculative fetch of a script if it still matches
// the script's URL, or nil.
func (c *Context) prefetched(n *html.Node, f *scriptFetch) *scriptFetch {
	if f == nil {
		return nil
	}
	src, ok := getAttr(n, "src")
	if !ok {
		return nil
	}
	u, err := c.resolve(src)
	if err != nil || u.String() != f.reqURL {
		return nil
	}
	return f
}

// microtaskCheckpoint runs pending promise jobs. The engine performs one
// itself when the outermost call into JavaScript returns; this covers jobs
// queued from Go.
func (c *Context) microtaskCheckpoint() {
	if c.disposed || c.page.jsDepth > 0 {
		return
	}
	_, _ = c.guard(func() (js.Value, error) { return js.Undefined, c.rt.RunJobs() })
}

func (c *Context) setReadyState(s string) {
	c.readyState = s
	c.dispatchSimple(c.wrap(c.doc), "readystatechange", false, false)
}

// executeScript implements "execute the script element".
func (c *Context) executeScript(r *scriptRun) {
	if c.disposed {
		return
	}
	n := r.n
	var code, name string
	var line, col int
	var srcURL *url.URL
	if r.external {
		<-r.fetch.done
		if r.fetch.err != nil {
			c.page.log.Debug("script failed", "url", r.fetch.url.String(), "err", r.fetch.err)
			c.dispatchSimple(c.wrap(n), "error", false, false)
			return
		}
		code, name, srcURL = c.externalScriptText(r), r.fetch.url.String(), r.fetch.url // encoding.go
	} else {
		code, srcURL = r.source, c.url
		if p, ok := c.scriptPos[n]; ok {
			// A script of the document's source is named after it and
			// placed where it stands; one the page inserted or wrote is
			// unnamed (<anonymous> in stack traces), as in Chrome. A
			// //# sourceURL= comment renames either (the engine sees it).
			name, line, col = c.url.String(), p[0], p[1]
		}
	}
	prev := c.currentScript
	if r.external || r.kind == scriptModule {
		c.ignoreDestructiveWrites++
		defer func() { c.ignoreDestructiveWrites-- }()
	}
	if r.kind == scriptClassic {
		c.currentScript = n
		if c.shadowHosts[c.shadowIncludingRootOnly(n)] != nil {
			c.currentScript = nil
		}
		c.runScriptAt(code, name, line, col)
	} else if !r.external && !moduleSyntaxRe.MatchString(code) {
		// An inline module without imports, exports or await runs like a
		// strict script in its own scope (keeping document positions).
		c.currentScript = nil
		p := code
		if !sourceURLRe.MatchString(code) {
			p = c.positioned(n, code)
		}
		c.runScriptSource("(function () {'use strict';"+p+"\n}).call(undefined)", c.url.String())
	} else {
		c.currentScript = nil
		c.runModule(code, srcURL, !r.external)
	}
	c.currentScript = prev
	if r.external && !c.disposed {
		c.dispatchSimple(c.wrap(n), "load", false, false)
	}
}

var moduleSyntaxRe = regexp.MustCompile(`\b(import|export|await)\b`)

var sourceURLRe = regexp.MustCompile(`(?m)^[ \t]*//[#@][ \t]*sourceURL=[ \t]*(\S+)[ \t]*$`)

// shadowIncludingRootOnly returns n's root (not crossing shadow hosts).
func (c *Context) shadowIncludingRootOnly(n *html.Node) *html.Node {
	for n.Parent != nil {
		n = n.Parent
	}
	return n
}

// executeScriptElement runs a script element right away (frames and
// legacy callers); f is its pending download, if any.
func (c *Context) executeScriptElement(n *html.Node, f *scriptFetch) {
	if c.startedScripts[n] || c.disposed {
		return
	}
	c.startedScripts[n] = true
	kind := scriptKindOf(n)
	if kind == scriptNone {
		return
	}
	r := &scriptRun{n: n, kind: kind}
	if src, ok := getAttr(n, "src"); ok {
		if strings.TrimSpace(src) == "" {
			return
		}
		u, err := c.resolve(src)
		if err != nil {
			c.dispatchSimple(c.wrap(n), "error", false, false)
			return
		}
		r.external = true
		r.fetch = f
		if r.fetch == nil {
			r.fetch = c.fetchScript(u)
		}
	} else {
		r.source = childText(n)
	}
	c.executeScript(r)
}

// scriptConnected runs when a script element becomes connected.
func (c *Context) scriptConnected(n *html.Node) {
	if c.parserScripts[n] {
		return
	}
	c.prepareScript(n)
}

// scriptChildrenChanged runs when nodes were inserted into script n.
func (c *Context) scriptChildrenChanged(n *html.Node) {
	if c.parserScripts[n] || !c.isConnected(n) {
		return
	}
	c.prepareScript(n)
}

// scriptAttrChanged handles the async and src attributes of a script.
func (c *Context) scriptAttrChanged(n *html.Node, name string, had bool) {
	switch name {
	case "async":
		c.nonAsync[n] = true // setting async clears force async
	case "src":
		// Chrome prepares a connected, not yet started script whenever it
		// gets a non-empty src (the spec only on a first src).
		_ = had
		if strings.TrimSpace(attr(n, "src")) != "" && !c.parserScripts[n] && c.isConnected(n) {
			c.prepareScript(n)
		}
	}
}

// ---------------------------------------------------------------------------
// ES modules (modules.go)

func (c *Context) runModule(code string, u *url.URL, inline bool) {
	key := u.String()
	if inline {
		// A unique key per inline script (a pointer could be reused after
		// garbage collection and alias an earlier module).
		key = fmt.Sprintf("%s#%s%d", u.String(), inlineModuleTag, seqCounter.Add(1))
	}
	_, _ = c.guard(func() (js.Value, error) {
		c.realm.LoadModule(key, code, func(ns *js.Object, err error) {
			if err != nil && !c.disposed {
				c.reportException(err)
			}
		})
		return js.Undefined, nil
	})
}

// importMap resolves a bare specifier using <script type=importmap>.
func (c *Context) importMap(spec string) string {
	n := findFirst(c.doc, func(n *html.Node) bool { return isTag(n, "script") && attr(n, "type") == "importmap" })
	if n == nil {
		return ""
	}
	v, err := c.realm.RunScript("", "("+textContent(n)+")")
	if err != nil {
		return ""
	}
	o, ok := asObj(v)
	if !ok {
		return ""
	}
	imports, ok := asObj(jsGet(o, "imports"))
	if !ok {
		return ""
	}
	if t := jsGet(imports, spec); !t.IsUndefined() {
		u, _ := c.resolve(toStr(t))
		return u.String()
	}
	for _, k := range keysOf(imports) {
		if strings.HasSuffix(k, "/") && strings.HasPrefix(spec, k) {
			u, _ := c.resolve(toStr(jsGet(imports, k)) + strings.TrimPrefix(spec, k))
			return u.String()
		}
	}
	return ""
}

// scriptPositions maps the inline scripts of a parsed document to the line
// and (UTF-16) column where their text starts in the markup, so errors in
// them report document positions. Elements with event handler attributes
// map to where their start tag ends, where Chrome places handler code.
func scriptPositions(body []byte, doc *html.Node) (scripts, handlers map[*html.Node][2]int) {
	type tok struct {
		line, col int
		text      string
	}
	var toks, htoks []tok // htoks: tag name and first on* attribute
	z := html.NewTokenizer(bytes.NewReader(body))
	off, line, lineStart := 0, 1, 0
	advance := func(to int) {
		for i := off; i < to && i < len(body); i++ {
			if body[i] == '\n' {
				line++
				lineStart = i + 1
			}
		}
		off = to
	}
	inScript := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		raw := len(z.Raw())
		if inScript && tt == html.TextToken {
			advance(off)
			col := utf16Len(string(body[lineStart:off])) + 1
			toks = append(toks, tok{line, col, string(z.Raw())})
		}
		inScript = false
		var handler string
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			name, more := z.TagName()
			if tt == html.StartTagToken && string(name) == "script" {
				inScript = true
			}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				if len(k) > 2 && k[0] == 'o' && k[1] == 'n' {
					handler = string(name) + "\x00" + string(k) + "\x00" + string(v)
					break
				}
			}
		}
		advance(off + raw)
		if handler != "" {
			htoks = append(htoks, tok{line, utf16Len(string(body[lineStart:off])) + 1, handler})
		}
	}
	scripts, handlers = map[*html.Node][2]int{}, map[*html.Node][2]int{}
	j, h := 0, 0
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && h < len(htoks) {
				for _, a := range ch.Attr {
					if a.Namespace == "" && len(a.Key) > 2 && strings.HasPrefix(a.Key, "on") {
						want := ch.Data + "\x00" + a.Key + "\x00" + a.Val
						for k := h; k < len(htoks) && k < h+8; k++ {
							if htoks[k].text == want {
								handlers[ch] = [2]int{htoks[k].line, htoks[k].col}
								h = k + 1
								break
							}
						}
						break
					}
				}
			}
			if isTag(ch, "script") {
				text := childText(ch)
				if text != "" {
					for k := j; k < len(toks) && k < j+8; k++ {
						if toks[k].text == text {
							scripts[ch] = [2]int{toks[k].line, toks[k].col}
							j = k + 1
							break
						}
					}
				}
				continue
			}
			walk(ch)
		}
	}
	walk(doc)
	return scripts, handlers
}

// positioned pads an inline script's source so that positions in it are
// document positions.
func (c *Context) positioned(n *html.Node, code string) string {
	p, ok := c.scriptPos[n]
	if !ok || p[0] < 1 || p[1] < 1 {
		return code
	}
	return strings.Repeat("\n", p[0]-1) + strings.Repeat(" ", p[1]-1) + code
}
