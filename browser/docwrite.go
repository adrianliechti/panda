package browser

import (
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// The script-created parser: document.open() empties the document and
// starts a parser that document.write() feeds and document.close() ends
// (HTML "dynamic markup insertion"). x/net/html can't parse incrementally,
// so each written chunk is parsed on its own and its nodes are inserted one
// by one like the main parser's replay (scripts.go): written scripts run as
// they're inserted, and a nested write lands right after the running script.

type scriptParser struct {
	pending      strings.Builder
	feeding      bool
	closePending bool
	deferred     []*scriptRun
}

// documentOpen implements document.open() for c's document.
func (c *Context) documentOpen(d *html.Node) {
	if d == c.doc {
		c.checkDynamicMarkup("open")
	}
	if d != c.doc || c.disposed {
		return
	}
	// A script run by an active parser: open() does nothing.
	if (c.parsing && c.scriptParser == nil) || (c.scriptParser != nil && c.scriptParser.feeding) {
		return
	}
	if c.scriptParser != nil {
		return // already open
	}
	c.parseGen++ // aborts the running parser's remaining steps
	if c.iframeLoadInProgress {
		c.muteIframeLoad = true
	}
	c.eraseListeners()
	c.replaceChildren(c.doc, nil)
	c.readyState = "loading"
	c.scriptParser = &scriptParser{}
}

// eraseListeners removes the event listeners and handlers of the window,
// the document and its shadow-including descendants (document.open()).
func (c *Context) eraseListeners() {
	objs := []*goja.Object{c.window}
	c.walkShadowIncluding(c.doc, func(n *html.Node) {
		if o := c.wrappers[n]; o != nil {
			objs = append(objs, o)
		}
	})
	for _, o := range objs {
		for _, l := range c.listeners[o] {
			l.removed = true
		}
		delete(c.listeners, o)
		delete(c.handlerProps, o)
	}
}

// scriptParserWrite feeds markup to the script-created parser.
func (c *Context) scriptParserWrite(markup string) {
	s := c.scriptParser
	if s.feeding && c.parsing && c.parserWrite(markup) {
		return // nested write from a written script: after that script
	}
	s.pending.WriteString(markup)
	if s.feeding {
		return
	}
	c.feedScriptParser()
}

func (c *Context) feedScriptParser() {
	s := c.scriptParser
	s.feeding = true
	for s.pending.Len() > 0 && !c.disposed && c.scriptParser == s {
		chunk := s.pending.String()
		s.pending.Reset()
		c.parseWritten(chunk, s)
	}
	s.feeding = false
	if s.closePending && c.scriptParser == s {
		c.finishScriptParser()
	}
}

// parseWritten parses one written chunk and inserts its nodes.
func (c *Context) parseWritten(chunk string, s *scriptParser) {
	var steps []parseStep
	if documentElement(c.doc) == nil {
		nd, err := html.ParseWithOptions(strings.NewReader(chunk), html.ParseOptionEnableScripting(true))
		if err != nil {
			return
		}
		c.extractTemplates(nd)
		c.attachDeclarativeShadows(nd, nil)
		steps = collectSteps(nd, nil)
		for i := range steps {
			if steps[i].parent == nd {
				steps[i].parent = c.doc
			}
		}
	} else {
		parent := docBody(c.doc)
		if parent == nil {
			parent = documentElement(c.doc)
		}
		holder := &html.Node{Type: html.ElementNode, Data: parent.Data, DataAtom: parent.DataAtom, Namespace: parent.Namespace}
		ctx := &html.Node{Type: html.ElementNode, Data: parent.Data, DataAtom: parent.DataAtom, Namespace: parent.Namespace}
		nodes, err := html.ParseFragmentWithOptions(strings.NewReader(chunk), ctx, html.ParseOptionEnableScripting(true))
		if err != nil {
			return
		}
		for _, n := range nodes {
			if n.Parent != nil {
				n.Parent.RemoveChild(n)
			}
			holder.AppendChild(n)
		}
		c.extractTemplates(holder)
		c.attachDeclarativeShadows(holder, nil)
		steps = collectSteps(holder, nil)
		for i := range steps {
			if steps[i].parent == holder {
				steps[i].parent = parent
			}
		}
	}
	sp := &parserState{steps: steps}
	prevSp, prevParsing := c.sp, c.parsing
	c.sp, c.parsing = sp, true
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
	c.sp, c.parsing = prevSp, prevParsing
	s.deferred = append(s.deferred, sp.deferred...)
}

// documentClose implements document.close().
func (c *Context) documentClose(d *html.Node) {
	if d == c.doc {
		c.checkDynamicMarkup("close")
	}
	s := c.scriptParser
	if d != c.doc || s == nil {
		return
	}
	if s.feeding {
		// A written script closed the document: finish once the feed
		// loop has drained what the script wrote.
		s.closePending = true
		return
	}
	c.finishScriptParser()
}

// finishScriptParser runs "the end" for the script-created parser.
func (c *Context) finishScriptParser() {
	s := c.scriptParser
	c.scriptParser = nil
	if c.disposed {
		return
	}
	c.microtaskCheckpoint()
	c.setReadyState("interactive")
	c.runDeferred(s.deferred, func() {
		if c.firingLoad > 0 || c.muteIframeLoad {
			// Closed from a load handler: no nested load event.
			c.dispatchSimple(c.wrap(c.doc), "DOMContentLoaded", true, false)
			c.setReadyState("complete")
			return
		}
		c.afterParsing()
	})
}
