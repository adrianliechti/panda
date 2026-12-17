package browser

import (
	"strings"

	"golang.org/x/net/html"
	"panda/internal/htmlparse"
)

// liveParser runs the incremental HTML parser (internal/htmlparse) on input
// that arrives in chunks, mirroring the parser's tree into the live DOM as
// it goes: the script-created parser of document.open() and the HTML
// streaming methods. The parser builds its own tree; every mutation it makes
// there is repeated on the DOM node mapped to each parser node, through the
// DOM's mutation machinery (mutation records, custom element reactions,
// script and style hooks). Character data is coalesced per pump, like the
// spec's pending text.
type liveParser struct {
	c        *Context
	ps       *htmlparse.Parser
	doc      *html.Node                // the document the nodes belong to
	real     map[*html.Node]*html.Node // parser node -> DOM node
	content  map[*html.Node]*html.Node // parser template -> its declarative shadow root
	merged   map[*html.Node]bool       // parser Text nodes merged into an existing DOM Text node
	rootRef  *html.Node                // top-level nodes go before this DOM node (streaming)
	fragment bool                      // a fragment parser (streaming): no synchronous custom elements
	scripts  bool                      // scripts run (else they're marked already started)
	dsd      bool                      // declarative shadow roots

	// filter, when set, decides as each element or comment is first
	// inserted (the streaming methods' sanitizer): 0 keep, 1 drop (with its
	// subtree), 2 replace with its children.
	filter  func(r *html.Node) int
	seen    map[*html.Node]bool
	seenDSD map[*html.Node]bool
	dropped map[*html.Node]bool
	slots   map[*html.Node]liveSlot // parser node replaced with its children: where they go
	refGone bool                    // the reference node left the target: nothing more goes in

	text        *liveText
	scriptDepth int
	sp          *parserState // receives the blocking and deferred scripts
	blocking    *scriptRun   // the pending parsing-blocking script
	stopped     bool
}

type liveSlot struct{ parent, ref *html.Node }

// liveText is character data not yet put into the DOM.
type liveText struct {
	n          *html.Node // the DOM Text node
	parent     *html.Node // for a new node: where it goes
	ref        *html.Node
	data       string
	isNew      bool
	hadPrefix  bool // n is an existing Text node the parser's text was merged into
	parserNode *html.Node
}

func newLiveParser(c *Context, doc *html.Node) *liveParser {
	lp := &liveParser{c: c, doc: doc, real: map[*html.Node]*html.Node{}, content: map[*html.Node]*html.Node{},
		merged: map[*html.Node]bool{}, seen: map[*html.Node]bool{}, seenDSD: map[*html.Node]bool{}, dropped: map[*html.Node]bool{},
		slots: map[*html.Node]liveSlot{}, scripts: true, dsd: true, sp: &parserState{}}
	return lp
}

func (lp *liveParser) hooks() *htmlparse.Hooks {
	return &htmlparse.Hooks{
		Insert:     lp.onInsert,
		Remove:     lp.onRemove,
		AppendText: lp.onAppendText,
		AddAttrs:   lp.onAddAttrs,
	}
}

// node returns the DOM node for parser node n, creating it first.
func (lp *liveParser) node(n *html.Node) *html.Node {
	if r := lp.real[n]; r != nil {
		return r
	}
	c := lp.c
	r := &html.Node{Type: n.Type, Data: n.Data, DataAtom: n.DataAtom, Namespace: n.Namespace}
	if len(n.Attr) > 0 {
		r.Attr = append([]html.Attribute(nil), n.Attr...)
	}
	c.createdIn(lp.doc, r)
	if r.Type == html.RawNode {
		c.piTarget[r] = r.Namespace
		r.Namespace = ""
	}
	if r.Type == html.ElementNode {
		if lp.fragment {
			// No synchronous custom elements: defined ones get upgrade
			// reactions.
			if is, ok := getAttr(r, "is"); ok && r.Namespace == "" {
				c.ceInit()
				c.ce.isValues[r] = is
			}
			c.elementsCreatedAsync([]*html.Node{r})
		} else {
			r = c.parserCreateElement(r)
		}
		if isTag(r, "template") && c.templateContent[r] == nil {
			c.templateContent[r] = c.newTemplateContent(r)
		}
		if isScriptElement(r) {
			c.parserScripts[r] = true
			c.nonAsync[r] = true
			if !lp.scripts {
				c.startedScripts[r] = true
			}
		}
	}
	lp.real[n] = r
	return r
}

// container returns the DOM node the children of parser node n go into.
func (lp *liveParser) container(n *html.Node) *html.Node {
	if root := lp.content[n]; root != nil {
		return root
	}
	if sl, ok := lp.slots[n]; ok {
		return sl.parent
	}
	r := lp.node(n)
	if isTag(r, "template") {
		if f := lp.c.templateContent[r]; f != nil {
			return f
		}
	}
	return r
}

// Where refIn says a node goes.
const (
	refOK   = iota
	refDrop // the node is dropped
	refLost // the stream's reference node left its target: the stream errors
)

// refIn returns the DOM node to insert before in DOM parent rp, the
// container of parser node parent, for parser reference node ref (nil:
// append).
func (lp *liveParser) refIn(parent, rp, ref *html.Node) (*html.Node, int) {
	if lp.fragment && lp.rootRef != nil && rp == lp.real[lp.ps.Root()] && lp.rootRef.Parent != rp {
		return nil, refLost
	}
	if ref != nil {
		if r := lp.real[ref]; r != nil && r.Parent == rp {
			return r, refOK
		}
		if lp.fragment {
			return nil, refDrop
		}
		return nil, refOK
	}
	if sl, has := lp.slots[parent]; has {
		if sl.ref != nil && sl.ref.Parent != rp {
			return nil, refDrop
		}
		return sl.ref, refOK
	}
	if lp.fragment && parent == lp.ps.Root() {
		return lp.rootRef, refOK
	}
	return nil, refOK
}

func (lp *liveParser) onInsert(parent, n, ref *html.Node) {
	if lp.stopped {
		return
	}
	c := lp.c
	if n.Type == html.TextNode {
		lp.flushText()
		rp := lp.container(parent)
		rref, st := lp.refIn(parent, rp, ref)
		if st != refOK {
			if st == refLost {
				lp.refLost()
			}
			lp.real[n] = lp.node(n)
			return
		}
		prev := rp.LastChild
		if rref != nil {
			prev = rref.PrevSibling
		}
		if prev != nil && prev.Type == html.TextNode {
			// Characters go into an adjacent Text node.
			lp.real[n] = prev
			lp.merged[n] = true
			lp.text = &liveText{n: prev, data: n.Data, parserNode: n}
			return
		}
		t := lp.node(n)
		t.Data = ""
		lp.text = &liveText{n: t, parent: rp, ref: rref, data: n.Data, isNew: true, parserNode: n}
		return
	}
	lp.flushText()
	rp := lp.container(parent)
	rref, st := lp.refIn(parent, rp, ref)
	r := lp.node(n)
	if st != refOK {
		if st == refLost {
			lp.refLost()
		}
		return
	}
	if lp.dropped[n] {
		return
	}
	if lp.filter != nil && !lp.seen[n] && (r.Type == html.ElementNode || r.Type == html.CommentNode) {
		lp.seen[n] = true
		switch lp.filter(r) {
		case 1:
			lp.dropped[n] = true
			return
		case 2:
			if isTag(r, "template") {
				// A template's children are its content: nothing to hoist.
				lp.dropped[n] = true
			} else {
				lp.slots[n] = liveSlot{rp, rref}
			}
			return
		}
	}
	if _, ok := lp.slots[n]; ok {
		return
	}
	if lp.dsd && isTag(r, "template") && !lp.seenDSD[n] {
		lp.seenDSD[n] = true
		if lp.attachDSD(parent, n, r) {
			return
		}
	}
	if c.isDocument(rp) && !docAccepts(rp, r) {
		return // script left the document a child the node can't join
	}
	if r.Parent != nil {
		c.removeNode(r)
	}
	if r == rp || containsNode(r, rp) {
		return
	}
	c.ceScope(func() {
		prev := rp.LastChild
		if rref != nil {
			prev = rref.PrevSibling
		}
		rp.InsertBefore(r, rref)
		c.queueMutation(mutationRecord{typ: "childList", target: rp, added: []*html.Node{r}, prev: prev, next: rref})
		c.afterInsert([]*html.Node{r})
	})
}

// attachDSD makes template n a declarative shadow root of parent's DOM
// node, if it can be one; the template itself is not inserted.
func (lp *liveParser) attachDSD(parent, n, r *html.Node) bool {
	mode := strings.ToLower(attr(r, "shadowrootmode"))
	if mode != "open" && mode != "closed" {
		return false
	}
	if _, slot := lp.slots[parent]; slot || (lp.fragment && parent == lp.ps.Root()) {
		return false // the host would be the fragment's root
	}
	host := lp.container(parent)
	if host.Type != html.ElementNode || lp.c.shadowRoots[host] != nil {
		return false
	}
	root, msg := lp.c.attachShadowRoot(host, shadowInit{mode: mode,
		delegatesFocus: hasAttr(r, "shadowrootdelegatesfocus"),
		clonable:       hasAttr(r, "shadowrootclonable"),
		serializable:   hasAttr(r, "shadowrootserializable"),
		declarative:    true})
	if msg != "" {
		return false
	}
	lp.content[n] = root
	return true
}

func (lp *liveParser) onRemove(parent, n *html.Node) {
	if lp.stopped {
		return
	}
	lp.flushText()
	if lp.merged[n] {
		// A parser Text node merged into an existing DOM one moves out
		// as a node of its own.
		delete(lp.merged, n)
		delete(lp.real, n)
		return
	}
	if r := lp.real[n]; r != nil && r.Parent != nil && lp.content[n] == nil {
		lp.c.removeNode(r)
	}
}

func (lp *liveParser) onAppendText(n *html.Node, s string) {
	if lp.stopped {
		return
	}
	if t := lp.text; t != nil && t.parserNode == n {
		t.data += s
		return
	}
	lp.flushText()
	r := lp.real[n]
	if r == nil {
		return
	}
	lp.text = &liveText{n: r, data: s, parserNode: n}
}

func (lp *liveParser) onAddAttrs(n *html.Node, attrs []html.Attribute) {
	if lp.stopped {
		return
	}
	lp.flushText()
	r := lp.real[n]
	if r == nil {
		return
	}
	for _, a := range attrs {
		if _, ok := getAttr(r, a.Key); !ok {
			lp.c.setAttribute(r, a.Key, a.Val)
		}
	}
}

// flushText puts pending character data into the DOM.
func (lp *liveParser) flushText() {
	t := lp.text
	if t == nil {
		return
	}
	lp.text = nil
	c := lp.c
	if !t.isNew {
		if t.data != "" {
			c.setData(t.n, t.n.Data+t.data)
		}
		return
	}
	if t.parent == nil {
		return
	}
	if t.ref != nil && t.ref.Parent != t.parent {
		lp.refLost()
		return
	}
	t.n.Data = t.data
	c.ceScope(func() {
		prev := t.parent.LastChild
		if t.ref != nil {
			prev = t.ref.PrevSibling
		}
		t.parent.InsertBefore(t.n, t.ref)
		c.queueMutation(mutationRecord{typ: "childList", target: t.parent, added: []*html.Node{t.n}, prev: prev, next: t.ref})
		c.afterInsert([]*html.Node{t.n})
	})
}

// write feeds markup: at the insertion point of the running script, else
// at the end.
func (lp *liveParser) write(markup string) {
	lp.ps.Insert(markup)
	lp.run()
}

// close ends the input and parses the rest.
func (lp *liveParser) close() {
	lp.ps.Close()
	lp.run()
}

// run parses what the input allows, running scripts at their end tags.
func (lp *liveParser) run() {
	c := lp.c
	for !lp.stopped && !c.disposed {
		if lp.blocking != nil {
			if lp.scriptDepth > 0 {
				return // a nested write: the outer parser runs it
			}
			b := lp.blocking
			lp.blocking = nil
			lp.withParser(func() { c.runBlocking(b) })
			continue
		}
		s := lp.ps.Pump()
		lp.flushText()
		if s == nil || lp.stopped {
			return
		}
		lp.runScript(s)
	}
}

// withParser runs fn as the parser: scripts prepared meanwhile report
// blocking and deferred scripts to lp.
func (lp *liveParser) withParser(fn func()) {
	c := lp.c
	prevSp := c.sp
	c.sp = lp.sp
	defer func() { c.sp = prevSp }()
	fn()
}

// runScript prepares the script element whose end tag was just parsed.
func (lp *liveParser) runScript(s *html.Node) {
	c := lp.c
	r := lp.real[s]
	if r == nil || !lp.scripts {
		return
	}
	lp.ps.EnterScript()
	lp.scriptDepth++
	lp.withParser(func() {
		c.microtaskCheckpoint()
		lp.sp.blocking = nil
		c.prepareScript(r)
		if b := lp.sp.blocking; b != nil {
			lp.sp.blocking = nil
			lp.blocking = b
		}
	})
	lp.scriptDepth--
	lp.ps.LeaveScript()
}

// refLost stops a streaming parser whose reference node left the target.
func (lp *liveParser) refLost() {
	lp.refGone = true
	lp.stopped = true
}

// stop aborts the parser: nothing more is inserted.
func (lp *liveParser) stop() {
	lp.flushText()
	lp.stopped = true
}

// docAccepts reports whether document d can take n as a child: one doctype,
// before any element, and one element.
func docAccepts(d, n *html.Node) bool {
	for ch := d.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch == n {
			continue
		}
		switch {
		case n.Type == html.DoctypeNode && (ch.Type == html.DoctypeNode || ch.Type == html.ElementNode):
			return false
		case n.Type == html.ElementNode && ch.Type == html.ElementNode:
			return false
		}
	}
	return true
}
