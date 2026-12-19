package webdriver

import (
	"sort"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

// bidiState is a session's WebDriver BiDi state.
type bidiState struct {
	mu    sync.Mutex
	conns map[*bidiConn]bool
	subs  []*subscription

	// guarded by Session.mu
	ctxs     map[string]*bctx       // browsing contexts by id
	realms   map[string]*realm      // by realm id
	byDoc    map[realmKey]*realm    // by document and sandbox
	users    map[string]*userCtx    // user contexts by id
	preloads []*preloadScript       // script.addPreloadScript
	loaders  map[string]string      // navigation (loader) id -> browsing context id
	navWait  map[*navWaiter]bool    // browsingContext.navigate and friends
	requests map[string]*netReq     // network requests in flight or kept for network.getData
	reqOrder []string               // requests, oldest first
	reqBytes int                    // body bytes kept
	collect  map[string]*collector  // network.addDataCollector
	inputs   map[string]*inputState // input state by top-level browsing context
}

// bctx is a browsing context: a page's top-level one, a popup or an iframe.
type bctx struct {
	id     string
	frame  browser.Frame
	ps     *pageState
	parent *bctx // nil for top-level ones
	opener string
	url    string
	closed bool
	seq    int64 // creation order
}

var ctxSeq atomic.Int64

func (b *bctx) top() *bctx {
	for b.parent != nil {
		b = b.parent
	}
	return b
}

// userCtx is a user context: a browser with its own cookies and storage.
type userCtx struct {
	id string
	b  *browser.Browser
}

type realmKey struct {
	c       *browser.Context
	sandbox string
}

// realm is a script realm: a document's global, or a sandbox of it: an
// isolated world of the document (browser.Context.IsolatedWorld), as in
// Chrome, where a sandbox is the CDP isolated world of that name.
type realm struct {
	id      string
	c       *browser.Context // the document (its main world)
	w       *browser.Context // the world scripts run in (c for no sandbox)
	sandbox string
	ctx     *bctx
	handles map[string]js.Value
}

func newBidiState() *bidiState {
	return &bidiState{
		conns:    map[*bidiConn]bool{},
		ctxs:     map[string]*bctx{},
		realms:   map[string]*realm{},
		byDoc:    map[realmKey]*realm{},
		users:    map[string]*userCtx{},
		loaders:  map[string]string{},
		navWait:  map[*navWaiter]bool{},
		requests: map[string]*netReq{},
		collect:  map[string]*collector{},
		inputs:   map[string]*inputState{},
	}
}

// ---------------------------------------------------------------------------
// Browsing context ids

// idOfLocked returns the id of browsing context f, assigning one (def, or
// a new one) the first time. A top-level context's id is its window handle.
func (ss *Session) idOfLocked(f browser.Frame, def string) string {
	if id, ok := ss.frameIDs[f]; ok {
		return id
	}
	if def == "" {
		def = newHexID() // like Chrome's frame ids (and scout's page ids)
	}
	if len(ss.frameIDs) >= ss.frameIDsSweep {
		// forget discarded frames (a Frame holds on to its documents)
		for g := range ss.frameIDs {
			if g.Discarded() {
				delete(ss.frameIDs, g)
			}
		}
		ss.frameIDsSweep = max(64, 2*len(ss.frameIDs))
	}
	ss.frameIDs[f] = def
	return def
}

func (ss *Session) idOf(f browser.Frame) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.idOfLocked(f, "")
}

// contextByID returns a live browsing context.
func (ss *Session) contextByID(id string) *bctx {
	if ss.bidi == nil {
		return nil
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if b := ss.bidi.ctxs[id]; b != nil && !b.closed {
		return b
	}
	return nil
}

// topAndUser returns the top-level browsing context and user context of a
// browsing context.
func (ss *Session) topAndUser(id string) (string, string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	b := ss.bidi.ctxs[id]
	if b == nil {
		return "", ""
	}
	return b.top().id, b.ps.user
}

func (ss *Session) userContext(id string) *userCtx {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.bidi.users[id]
}

// registerLocked records browsing context f of ps (called on its loop or
// with the page idle).
func (ss *Session) registerLocked(ps *pageState, f browser.Frame, def string) *bctx {
	id := ss.idOfLocked(f, def)
	if b := ss.bidi.ctxs[id]; b != nil {
		return b
	}
	b := &bctx{id: id, frame: f, ps: ps, url: "about:blank", seq: ctxSeq.Add(1)}
	if p := f.Parent(); !p.IsZero() {
		b.parent = ss.bidi.ctxs[ss.idOfLocked(p, "")]
	}
	ss.bidi.ctxs[id] = b
	return b
}

// contextInfoLocked is browsingContext.Info, with children to depth (< 0:
// all) if withChildren.
func (ss *Session) contextInfoLocked(b *bctx, depth int, withChildren bool) map[string]any {
	info := map[string]any{
		"context":        b.id,
		"url":            b.url,
		"userContext":    b.ps.user,
		"originalOpener": nil,
		"clientWindow":   b.top().id,
		"parent":         nil,
		"children":       nil,
	}
	if b.opener != "" {
		info["originalOpener"] = b.opener
	}
	if b.parent != nil {
		info["parent"] = b.parent.id
	}
	if withChildren {
		kids := []any{}
		if depth != 0 {
			for _, k := range ss.childrenLocked(b) {
				kids = append(kids, ss.contextInfoLocked(k, depth-1, true))
			}
		}
		info["children"] = kids
	}
	return info
}

func (ss *Session) childrenLocked(b *bctx) []*bctx {
	var out []*bctx
	for _, x := range ss.bidi.ctxOrder() {
		if x.parent == b && !x.closed {
			out = append(out, x)
		}
	}
	return out
}

// ctxOrder lists the contexts in a stable order (by creation).
func (bs *bidiState) ctxOrder() []*bctx {
	out := make([]*bctx, 0, len(bs.ctxs))
	for _, b := range bs.ctxs {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

// ---------------------------------------------------------------------------
// Realms

// realmForLocked returns the realm of document c (and sandbox), creating
// it; created reports a new one.
func (ss *Session) realmForLocked(c *browser.Context, sandbox string, b *bctx) (r *realm, created bool) {
	k := realmKey{c, sandbox}
	if r := ss.bidi.byDoc[k]; r != nil {
		return r, false
	}
	r = &realm{id: newID(), c: c, sandbox: sandbox, ctx: b, handles: map[string]js.Value{}}
	if sandbox == "" {
		r.w = c
	}
	ss.bidi.byDoc[k] = r
	ss.bidi.realms[r.id] = r
	return r, true
}

func realmInfo(r *realm, origin string) map[string]any {
	m := map[string]any{"realm": r.id, "origin": origin, "type": "window", "context": r.ctx.id}
	if r.sandbox != "" {
		m["sandbox"] = r.sandbox
	}
	return m
}

// dropRealmsLocked forgets the realms of b whose document is not keep and
// returns their ids.
func (ss *Session) dropRealmsLocked(b *bctx, keep *browser.Context) []string {
	var ids []string
	for k, r := range ss.bidi.byDoc {
		if r.ctx == b && k.c != keep {
			delete(ss.bidi.byDoc, k)
			delete(ss.bidi.realms, r.id)
			ids = append(ids, r.id)
		}
	}
	return ids
}

// ---------------------------------------------------------------------------
// Translating page events

// bidiEvent runs on the page loop (or a network goroutine) for every page
// event; it must not block.
func (ss *Session) bidiEvent(ps *pageState, ev browser.Event) {
	switch e := ev.(type) {
	case browser.FrameEvent:
		ss.onFrameEvent(ps, e)
	case browser.PageClosedEvent:
		ss.onPageClosed(ps)
	case browser.ConsoleEvent:
		ss.onConsole(ps, e)
	case browser.ExceptionEvent:
		ss.onException(ps, e)
	case browser.RequestEvent:
		ss.onRequest(ps, e)
	case browser.ResponseEvent:
		ss.onResponse(ps, e)
	case browser.RequestFinishedEvent:
		ss.onRequestFinished(ps, e)
	}
}

func (ss *Session) onFrameEvent(ps *pageState, e browser.FrameEvent) {
	now := timestamp()
	switch e.Kind {
	case browser.FrameCreated:
		ss.mu.Lock()
		b := ss.registerLocked(ps, e.Frame, "")
		b.url = e.URL
		if o := e.Frame.Opener(); !o.IsZero() {
			b.opener = ss.idOfLocked(o, "")
		}
		info := ss.contextInfoLocked(b, 0, false)
		info["children"] = nil
		r, _ := ss.realmForLocked(e.Context, "", b)
		ss.mu.Unlock()
		ss.emit("browsingContext.contextCreated", b.id, info)
		ss.emit("script.realmCreated", b.id, realmInfo(r, e.Context.Origin()))
		ss.runPreloads(b, e.Context)
		return
	case browser.FrameDestroyed:
		ss.mu.Lock()
		id, ok := ss.frameIDs[e.Frame]
		b := ss.bidi.ctxs[id]
		if !ok || b == nil || b.closed {
			ss.mu.Unlock()
			return
		}
		info := ss.contextInfoLocked(b, 0, false)
		info["children"] = nil
		realms := ss.dropRealmsLocked(b, nil)
		b.closed = true
		delete(ss.bidi.ctxs, id)
		delete(ss.frameIDs, e.Frame)
		ss.mu.Unlock()
		for _, r := range realms {
			ss.emit("script.realmDestroyed", id, map[string]any{"realm": r})
		}
		ss.emit("browsingContext.contextDestroyed", id, info)
		ss.navEvent(id, e)
		return
	}

	ss.mu.Lock()
	id, ok := ss.frameIDs[e.Frame]
	b := ss.bidi.ctxs[id]
	if !ok || b == nil {
		ss.mu.Unlock()
		return
	}
	nav := any(nil)
	if e.LoaderID != "" {
		nav = e.LoaderID
	}
	base := map[string]any{"context": id, "navigation": nav, "timestamp": now, "url": e.URL, "userContext": ps.user}
	switch e.Kind {
	case browser.FrameNavigating:
		ss.bidi.loaders[e.LoaderID] = id
		ss.mu.Unlock()
		ss.navEvent(id, e)
		ss.emit("browsingContext.navigationStarted", id, base)
	case browser.FrameFailed:
		ss.mu.Unlock()
		ss.navEvent(id, e)
		ss.emit("browsingContext.navigationFailed", id, base)
	case browser.FrameAborted:
		ss.mu.Unlock()
		ss.navEvent(id, e)
		ss.emit("browsingContext.navigationAborted", id, base)
	case browser.FrameCommitted:
		b.url = e.URL
		ss.bidi.loaders[e.LoaderID] = id
		old := ss.dropRealmsLocked(b, e.Context)
		r, _ := ss.realmForLocked(e.Context, "", b)
		ss.mu.Unlock()
		for _, x := range old {
			ss.emit("script.realmDestroyed", id, map[string]any{"realm": x})
		}
		ss.navEvent(id, e)
		ss.emit("browsingContext.navigationCommitted", id, base)
		ss.emit("script.realmCreated", id, realmInfo(r, e.Context.Origin()))
		ss.runPreloads(b, e.Context)
	case browser.FrameFragment:
		b.url = e.URL
		ss.mu.Unlock()
		base["navigation"] = newID()
		e.LoaderID = base["navigation"].(string)
		ss.navEvent(id, e)
		ss.emit("browsingContext.fragmentNavigated", id, base)
	case browser.FrameHistoryUpdated:
		b.url = e.URL
		ss.mu.Unlock()
		ss.emit("browsingContext.historyUpdated", id, map[string]any{"context": id, "timestamp": now, "url": e.URL, "userContext": ps.user})
	case browser.FrameDOMContentLoaded:
		ss.mu.Unlock()
		ss.navEvent(id, e)
		ss.emit("browsingContext.domContentLoaded", id, base)
	case browser.FrameLoaded:
		ss.mu.Unlock()
		ss.navEvent(id, e)
		ss.emit("browsingContext.load", id, base)
	default:
		ss.mu.Unlock()
	}
}

// onPageClosed forgets the page's browsing contexts.
func (ss *Session) onPageClosed(ps *pageState) {
	ss.mu.Lock()
	var gone []*bctx
	var infos []map[string]any
	var realms []string
	for _, b := range ss.bidi.ctxOrder() {
		if b.ps != ps || b.closed {
			continue
		}
		if b.parent == nil {
			info := ss.contextInfoLocked(b, 0, false)
			info["children"] = nil
			infos = append(infos, info)
			gone = append(gone, b)
		}
		realms = append(realms, ss.dropRealmsLocked(b, nil)...)
		b.closed = true
		delete(ss.bidi.ctxs, b.id)
		delete(ss.frameIDs, b.frame)
	}
	ss.mu.Unlock()
	for _, r := range realms {
		ss.emit("script.realmDestroyed", "", map[string]any{"realm": r})
	}
	for i, b := range gone {
		ss.emitClosed(b.id, infos[i])
	}
	for _, b := range gone {
		ss.navEvent(b.id, browser.FrameEvent{Kind: browser.FrameDestroyed})
	}
}

// emitClosed sends contextDestroyed for a context already forgotten (the
// subscription check needs its top-level id).
func (ss *Session) emitClosed(id string, info map[string]any) {
	ss.bidi.mu.Lock()
	match := false
	for _, s := range ss.bidi.subs {
		if s.events["browsingContext.contextDestroyed"] && (s.contexts == nil || s.contexts[id]) {
			match = true
		}
	}
	var conns []*bidiConn
	for c := range ss.bidi.conns {
		conns = append(conns, c)
	}
	ss.bidi.mu.Unlock()
	if !match {
		return
	}
	for _, c := range conns {
		c.send(map[string]any{"type": "event", "method": "browsingContext.contextDestroyed", "params": info})
	}
}

// ---------------------------------------------------------------------------
// Navigation waits

// navWaiter follows the navigations of one browsing context.
type navWaiter struct {
	ctx string
	ch  chan browser.FrameEvent
}

func (ss *Session) watchNav(ctx string) *navWaiter {
	w := &navWaiter{ctx: ctx, ch: make(chan browser.FrameEvent, 64)}
	ss.mu.Lock()
	ss.bidi.navWait[w] = true
	ss.mu.Unlock()
	return w
}

func (ss *Session) unwatchNav(w *navWaiter) {
	ss.mu.Lock()
	delete(ss.bidi.navWait, w)
	ss.mu.Unlock()
}

func (ss *Session) navEvent(ctx string, e browser.FrameEvent) {
	ss.mu.Lock()
	var ws []*navWaiter
	for w := range ss.bidi.navWait {
		if w.ctx == ctx {
			ws = append(ws, w)
		}
	}
	ss.mu.Unlock()
	for _, w := range ws {
		select {
		case w.ch <- e:
		default:
		}
	}
}

// promptContext returns the browsing context of the document that opened a
// user prompt (on the page loop): its own, else the page's top-level one.
func (ss *Session) promptContext(ps *pageState, c *browser.Context) string {
	if b := ss.ctxOfDoc(c); b != nil {
		return b.id
	}
	return ps.page.ID
}
