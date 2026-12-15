package browser

import (
	"bytes"
	"container/heap"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

var contextSeq atomic.Int64

// Context is a document together with the JavaScript realm that scripts it.
// A new Context is created for every cross-document navigation. All methods
// must be called on the page's event loop (see Page.Do).
type Context struct {
	ID   int64
	page *Page
	// rejected promises without a handler yet (reported after a checkpoint)
	pendingRejections map[*goja.Promise]bool
	// onDispose hooks run once when the document is discarded (perf.go).
	onDispose []func()
	// worker is set in a dedicated worker's realm (worker.go).
	worker   *workerState
	vm       *goja.Runtime
	doc      *html.Node
	url      *url.URL
	loaderID string
	mimeType string
	disposed bool

	idleEmitted     bool
	readyState      string
	timeOrigin      time.Time
	inErrorDispatch bool
	handlerProps    map[*goja.Object]map[string]goja.Value

	mutationDeliveryQueued  bool
	mutationHook            MutationHook
	writeDepth              int
	customElements          map[string]*customElementDef
	customState             map[*html.Node]string
	ce                      ceState
	thrower                 goja.Callable
	quietMove               *html.Node
	inertDocs               map[*html.Node]*html.Node // document -> template contents owner
	dynamicMarkupBlock      int
	attrDocs                map[*goja.Object]*html.Node
	shadowInfos             map[*html.Node]*shadowInfo
	serialShadows           func(host *html.Node) *html.Node
	manualAssigned          map[*html.Node][]*html.Node
	dsdParse                bool
	sp                      *parserState
	orderedScripts          []*scriptRun
	preloads                map[string]*scriptFetch // URL -> unconsumed speculative fetch
	linkHints               map[*html.Node]bool
	hintedURLs              map[string]bool
	scriptPos               map[*html.Node][2]int
	moduleSrc               map[string]*scriptFetch     // module URL -> prefetched source
	docDomain               string                      // document.domain after a valid assignment
	emptyFragment           bool                        // the URL ends with an empty fragment ("#")
	nextEmptyFragment       bool                        // the fragment navigation in progress is to "#"
	treeVersion             int                         // bumped on every DOM mutation record
	suppressObservers       int                         // >0: mutation records aren't delivered (replace)
	firingLoad              int                         // >0 while the window load event is dispatched
	slotAssigned            map[*html.Node][]*html.Node // last known assigned nodes per slot (slotchange.go)
	signalSlots             []*html.Node                // slots awaiting slotchange
	parseGen                int                         // bumped by document.open() (aborts the parser)
	iframeLoadInProgress    bool                        // the container's load event is being fired
	muteIframeLoad          bool                        // document.open() during that event
	ignoreDestructiveWrites int                         // HTML: external/module script executing
	idleStarts              map[*goja.Object]time.Time  // IdleDeadline -> idle period start
	docBuiltins             map[string]bool             // names on HTMLDocument.prototype's chain (doc_named.go)
	importsInFlight         map[string]goja.Value       // module URL -> pending import() promise
	validityObjs            map[*html.Node]*goja.Object
	validityNodes           map[*goja.Object]*html.Node
	plainDocs               map[*html.Node]bool
	attrNodes               map[attrKey]*goja.Object
	tokenLists              map[*html.Node]*goja.Object
	styleObjs               map[*html.Node]*goja.Object
	datasets                map[*html.Node]*goja.Object
	ranges                  *rangeState // live ranges and the selection (range.go)
	lists                   map[*goja.Object]*listObject
	childLists              map[*goja.Object]goja.Value
	childrenLists           map[*goja.Object]goja.Value
	cdata                   map[*html.Node]bool
	piTarget                map[*html.Node]string
	nodeDocs                map[*html.Node]*html.Node
	xmlDocs                 map[*html.Node]bool
	docContentTypes         map[*html.Node]string // XML document -> content type (xml.go)
	charset                 string                // the document's character encoding; "" = UTF-8 (encoding.go)
	attrOwners              map[*goja.Object]*html.Node
	attrNamesOf             map[*goja.Object]string
	attrValues              map[*goja.Object]string
	nnms                    map[*html.Node]*goja.Object
	nnmOwners               map[*goja.Object]*html.Node
	shadowModes             map[*html.Node]string
	docCollections          map[*html.Node]map[string]goja.Value
	writtenAfter            map[*html.Node]bool
	referrer                string
	designMode              string
	domImpl                 *goja.Object
	fonts                   goja.Value
	mediaProps              map[*goja.Object]map[string]goja.Value
	nonAsync                map[*html.Node]bool
	dialogReturn            map[*html.Node]string
	otherTokenLists         map[attrKey]*goja.Object
	tokenListState          map[*goja.Object]*tokenList
	selection               map[*html.Node][2]int
	indeterminate           map[*html.Node]bool
	customValidity          map[*html.Node]string
	userValidity            map[*html.Node]bool
	submitting              map[*html.Node]bool
	selectOptionLists       map[*goja.Object]goja.Value
	optionListOwner         map[*goja.Object]*html.Node
	formElementLists        map[*goja.Object]goja.Value
	customRegistry          *goja.Object
	clicking                map[*html.Node]bool
	dirty                   map[*html.Node]bool
	hovered, pressed        *html.Node
	target                  *html.Node
	scrollRestoration       string
	cloneDepth              int
	navigator               *goja.Object
	performance             *goja.Object
	storages                map[*goja.Object]*storageMap
	depth                   int
	interrupt               *time.Timer
	sel                     selectorState // selector.go

	wrappers map[*html.Node]*goja.Object
	nodes    map[*goja.Object]*html.Node
	classes  map[string]*class

	listeners map[*goja.Object][]*listener
	events    map[*goja.Object]*eventState
	evr       *eventRealm // per-realm event binding state (js_events.go)
	// eventParents links script-implemented event targets to their parent
	// in the event path (idb.go).
	eventParents map[*goja.Object]*goja.Object

	timers   timerQueue
	timerMap map[int]*jsTimer
	timerSeq int

	values         map[*html.Node]string
	checkedState   map[*html.Node]bool
	selectedState  map[*html.Node]bool
	focused        *html.Node
	currentScript  *html.Node
	startedScripts map[*html.Node]bool
	parserScripts  map[*html.Node]bool
	parsing        bool
	// namedFrame resolves a child browsing context by name or index for
	// window named access (nil value: none).
	namedFrame func(name string) goja.Value
	// fr is the frame/membrane state of the realm (frames.go, membrane.go).
	fr              *frameRealm
	fragments       map[*html.Node]bool
	templateContent map[*html.Node]*html.Node
	handlerCache    map[*html.Node]map[string]goja.Value
	shadowRoots     map[*html.Node]*html.Node
	shadowHosts     map[*html.Node]*html.Node
	mutationVersion int
	layoutCache     *layoutState
	// css is the style sheet and cascade state (css_cascade.go).
	css          *cssState
	hs           *htmlState    // per-document HTML element state (html_elements.go)
	scriptParser *scriptParser // document.open()'s parser (docwrite.go)

	window   *goja.Object
	location *goja.Object
	history  *goja.Object
	native   *goja.Object
	helpers  jsHelpers

	mutationObservers []*mutationObserver
	modules           map[string]*goja.Object
	baseCache         *url.URL // document base URL cache (scripts.go baseURL)
	baseCacheVer      int
	baseCacheFallback string
	navTiming         *navTiming                 // the navigation's fetch timing (perf_nav.go)
	liveIntervals     int                        // setInterval timers not cleared (maxLiveIntervals)
	moduleTransforms  map[string]moduleTransform // transformed module sources
	moduleErrors      map[string]error           // modules whose evaluation threw (module map errors)
	modulePromises    map[string]goja.Value
	historyState      goja.Value
	localStorage      *storageArea
	sessionStorage    *storageArea

	// Remote object handles for automation clients (CDP).
	Handles *HandleTable
}

type jsHelpers struct {
	queueMicrotask  goja.Callable
	structuredClone goja.Callable
	newEvent        goja.Callable
	domException    goja.Callable
	newUint8Array   goja.Callable
}

func newContext(p *Page, u *url.URL, body []byte, mimeType, loaderID string) *Context {
	doc, err := html.ParseWithOptions(bytes.NewReader(body), html.ParseOptionEnableScripting(true))
	if err != nil || doc == nil {
		doc, _ = html.Parse(strings.NewReader("<html><head></head><body></body></html>"))
	}
	c := &Context{
		ID:                contextSeq.Add(1),
		page:              p,
		doc:               doc,
		url:               u,
		loaderID:          loaderID,
		mimeType:          mimeType,
		readyState:        "loading",
		timeOrigin:        time.Now(),
		wrappers:          map[*html.Node]*goja.Object{},
		nodes:             map[*goja.Object]*html.Node{},
		classes:           map[string]*class{},
		listeners:         map[*goja.Object][]*listener{},
		events:            map[*goja.Object]*eventState{},
		timerMap:          map[int]*jsTimer{},
		values:            map[*html.Node]string{},
		checkedState:      map[*html.Node]bool{},
		selectedState:     map[*html.Node]bool{},
		startedScripts:    map[*html.Node]bool{},
		parserScripts:     map[*html.Node]bool{},
		fragments:         map[*html.Node]bool{},
		templateContent:   map[*html.Node]*html.Node{},
		handlerCache:      map[*html.Node]map[string]goja.Value{},
		shadowRoots:       map[*html.Node]*html.Node{},
		shadowHosts:       map[*html.Node]*html.Node{},
		modules:           map[string]*goja.Object{},
		modulePromises:    map[string]goja.Value{},
		customElements:    map[string]*customElementDef{},
		customState:       map[*html.Node]string{},
		attrNodes:         map[attrKey]*goja.Object{},
		tokenLists:        map[*html.Node]*goja.Object{},
		styleObjs:         map[*html.Node]*goja.Object{},
		datasets:          map[*html.Node]*goja.Object{},
		lists:             map[*goja.Object]*listObject{},
		childLists:        map[*goja.Object]goja.Value{},
		childrenLists:     map[*goja.Object]goja.Value{},
		cdata:             map[*html.Node]bool{},
		piTarget:          map[*html.Node]string{},
		nodeDocs:          map[*html.Node]*html.Node{},
		xmlDocs:           map[*html.Node]bool{},
		attrOwners:        map[*goja.Object]*html.Node{},
		attrNamesOf:       map[*goja.Object]string{},
		attrValues:        map[*goja.Object]string{},
		attrDocs:          map[*goja.Object]*html.Node{},
		plainDocs:         map[*html.Node]bool{},
		nnms:              map[*html.Node]*goja.Object{},
		nnmOwners:         map[*goja.Object]*html.Node{},
		shadowModes:       map[*html.Node]string{},
		docCollections:    map[*html.Node]map[string]goja.Value{},
		writtenAfter:      map[*html.Node]bool{},
		designMode:        "off",
		mediaProps:        map[*goja.Object]map[string]goja.Value{},
		nonAsync:          map[*html.Node]bool{},
		dialogReturn:      map[*html.Node]string{},
		otherTokenLists:   map[attrKey]*goja.Object{},
		tokenListState:    map[*goja.Object]*tokenList{},
		selection:         map[*html.Node][2]int{},
		indeterminate:     map[*html.Node]bool{},
		customValidity:    map[*html.Node]string{},
		userValidity:      map[*html.Node]bool{},
		submitting:        map[*html.Node]bool{},
		selectOptionLists: map[*goja.Object]goja.Value{},
		optionListOwner:   map[*goja.Object]*html.Node{},
		formElementLists:  map[*goja.Object]goja.Value{},
		clicking:          map[*html.Node]bool{},
		dirty:             map[*html.Node]bool{},
		scrollRestoration: "auto",
		storages:          map[*goja.Object]*storageMap{},
	}
	c.takeNavTiming(p)                                      // perf_nav.go
	if d := c.parseNavigatedXML(body, mimeType); d != nil { // xml_nav.go
		doc = d
		c.doc = d
	}
	if mimeType != "" && mimeType != "text/html" {
		c.setDocContentType(doc, mimeType) // document.contentType
	}
	c.scriptPos = scriptPositions(body, doc)
	c.extractTemplates(doc)
	c.attachDeclarativeShadows(doc, nil)
	c.Handles = newHandleTable()
	origin := c.origin()
	c.localStorage = p.b.storageFor(origin)
	if s := p.sessionStorage[origin]; s != nil {
		c.sessionStorage = s
	} else {
		c.sessionStorage = newStorageArea()
		p.sessionStorage[origin] = c.sessionStorage
	}
	return c
}

// Page returns the page that owns the context.
func (c *Context) Page() *Page { return c.page }

// VM returns the JavaScript runtime. Only use it on the event loop.
func (c *Context) VM() *goja.Runtime { return c.vm }

// Document returns the root document node.
func (c *Context) Document() *html.Node { return c.doc }

// URL returns the document URL.
func (c *Context) URL() *url.URL { return c.url }

// LoaderID identifies the navigation that created the context.
func (c *Context) LoaderID() string { return c.loaderID }

// Disposed reports whether the document has been navigated away from.
func (c *Context) Disposed() bool { return c.disposed }

// ReadyState returns document.readyState.
func (c *Context) ReadyState() string { return c.readyState }

func (c *Context) origin() string {
	if o, ok := c.originOverride(); ok {
		return o
	}
	switch c.url.Scheme {
	case "http", "https", "ws", "wss":
		return c.url.Scheme + "://" + c.url.Host
	case "file":
		return "file://"
	case "blob": // a blob URL's origin is its creator's (blob:https://host/uuid)
		return urlOrigin(c.url)
	}
	return "null"
}

func (c *Context) dispose() {
	if c.disposed {
		return
	}
	if c.vm != nil && c.readyState == "complete" {
		c.dispatchSimple(c.window, "pagehide", false, false)
		c.dispatchSimple(c.window, "unload", false, false)
	}
	c.discardChildFrames()
	c.disposed = true
	for _, f := range c.onDispose {
		f()
	}
	c.onDispose = nil
	c.timers = nil
	c.timerMap = map[int]*jsTimer{}
	// A frame's realm stays usable by the realms holding its objects.
	if c.vm != nil && !c.isChildBrowsingContext() {
		c.vm.Interrupt("context disposed")
	}
}

// ---------------------------------------------------------------------------
// Realm setup

func (c *Context) install() {
	vm := goja.New()
	c.vm = vm
	vm.SetMaxCallStackSize(2000)
	vm.SetPromiseRejectionTracker(c.trackRejection)
	c.window = vm.GlobalObject()

	c.installEventClasses()
	c.installDOMClasses()
	c.installHTMLClasses()
	c.installWindow()
	c.installNetwork()
	c.installFrameHelpers()
	c.installPutForwards()
	c.tagClasses()
	c.runPolyfill()

	inits, bindings, _ := c.page.config()
	for _, b := range bindings {
		c.installBinding(b)
	}
	for _, s := range inits {
		c.runScriptSource(s.Source, "")
	}
}

// class describes a JavaScript interface backed by Go.
type class struct {
	name   string
	ctor   *goja.Object
	proto  *goja.Object
	parent *class
	c      *Context
}

func (c *Context) defineClass(name string, parent *class, construct func(call goja.ConstructorCall) *goja.Object) *class {
	vm := c.vm
	if construct == nil && parent != nil && name != "HTMLUnknownElement" && c.isHTMLElementClass(parent) {
		construct = func(call goja.ConstructorCall) *goja.Object { return c.htmlConstruct(name, call) }
	}
	if construct == nil {
		construct = func(call goja.ConstructorCall) *goja.Object {
			panic(vm.NewTypeError("Illegal constructor"))
		}
	}
	ctor := vm.ToValue(construct).(*goja.Object)
	_ = ctor.DefineDataProperty("name", vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	if strings.HasSuffix(name, "Event") && name != "Event" || name == "Event" {
		// Event constructors take one required argument, the type.
		_ = ctor.DefineDataProperty("length", vm.ToValue(1), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
	proto := ctor.Get("prototype").(*goja.Object)
	if parent != nil {
		_ = proto.SetPrototype(parent.proto)
		_ = ctor.SetPrototype(parent.ctor)
	}
	_ = proto.DefineDataPropertySymbol(goja.SymToStringTag, vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	_ = c.window.DefineDataProperty(name, ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	cl := &class{name: name, ctor: ctor, proto: proto, parent: parent, c: c}
	c.classes[name] = cl
	return cl
}

// isHTMLElementClass reports whether cl is HTMLElement or a subclass.
func (c *Context) isHTMLElementClass(cl *class) bool {
	for ; cl != nil; cl = cl.parent {
		if cl.name == "HTMLElement" {
			return true
		}
	}
	return false
}

// method defines a method. Every call is a [CEReactions] scope: custom
// element reactions it enqueues run before it returns.
func (cl *class) method(name string, fn func(call goja.FunctionCall) goja.Value) *class {
	c := cl.c
	wrapped := func(call goja.FunctionCall) (ret goja.Value) {
		if v, ok := c.forwardThis(call, name); ok { // borrowed by another realm (membrane.go)
			return v
		}
		c.ce.stack = append(c.ce.stack, nil)
		defer c.cePop()
		return fn(call)
	}
	f := cl.c.vm.ToValue(wrapped).(*goja.Object)
	_ = f.DefineDataProperty("name", cl.c.vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	if n, ok := idlMethodLength[name]; ok {
		_ = f.DefineDataProperty("length", cl.c.vm.ToValue(n), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
	_ = cl.proto.DefineDataProperty(name, f, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	return cl
}

// tagClasses gives the prototypes of the Go-defined interfaces their
// Symbol.toStringTag (so Object.prototype.toString reports the interface).
func (c *Context) tagClasses() {
	names := make([]string, 0, len(c.classes))
	for name := range c.classes {
		names = append(names, strconv.Quote(name))
	}
	_, _ = c.vm.RunString(`(function (names) {
  // The engine's own tag on the global object hides Window.prototype's.
  if (Object.prototype.hasOwnProperty.call(globalThis, Symbol.toStringTag)) delete globalThis[Symbol.toStringTag];
  for (const n of names) {
    const C = globalThis[n];
    const p = typeof C === 'function' ? C.prototype : null;
    if (p && !Object.prototype.hasOwnProperty.call(p, Symbol.toStringTag))
      Object.defineProperty(p, Symbol.toStringTag, { value: n, configurable: true });
  }
})([` + strings.Join(names, ",") + `])`)
}

// idlMethodLength gives the WebIDL "length" (required argument count) of
// common DOM methods; the names mean the same on every interface using them.
var idlMethodLength = map[string]int{
	"createElement": 1, "createElementNS": 2, "createTextNode": 1, "createComment": 1,
	"createAttribute": 1, "createAttributeNS": 2, "createEvent": 1, "createTreeWalker": 1,
	"createNodeIterator": 1, "createProcessingInstruction": 2, "createCDATASection": 1,
	"importNode": 1, "adoptNode": 1, "getElementById": 1, "getElementsByTagName": 1,
	"getElementsByTagNameNS": 2, "getElementsByClassName": 1, "getElementsByName": 1,
	"querySelector": 1, "querySelectorAll": 1, "appendChild": 1, "insertBefore": 2,
	"removeChild": 1, "replaceChild": 2, "compareDocumentPosition": 1,
	"isEqualNode": 1, "isSameNode": 1, "lookupPrefix": 1, "lookupNamespaceURI": 1,
	"isDefaultNamespace": 1, "getAttribute": 1, "getAttributeNS": 2, "setAttribute": 2,
	"setAttributeNS": 3, "removeAttribute": 1, "removeAttributeNS": 2, "hasAttribute": 1,
	"hasAttributeNS": 2, "toggleAttribute": 1, "getAttributeNode": 1, "getAttributeNodeNS": 2,
	"setAttributeNode": 1, "setAttributeNodeNS": 1, "removeAttributeNode": 1, "matches": 1,
	"closest": 1, "webkitMatchesSelector": 1, "insertAdjacentElement": 2,
	"insertAdjacentText": 2, "insertAdjacentHTML": 2, "attachShadow": 1,
	"addEventListener": 2, "removeEventListener": 2, "dispatchEvent": 1, "item": 1,
	"namedItem": 1, "getNamedItem": 1, "getNamedItemNS": 2, "setNamedItem": 1,
	"setNamedItemNS": 1, "removeNamedItem": 1, "removeNamedItemNS": 2, "appendData": 1,
	"insertData": 2, "deleteData": 2, "replaceData": 3, "substringData": 2, "splitText": 1,
	"moveBefore": 2, "setHTMLUnsafe": 1, "elementFromPoint": 2, "elementsFromPoint": 2,
	"createDocumentType": 3, "createDocument": 2, "createHTMLDocument": 0,
	"setStart": 2, "setEnd": 2, "setStartBefore": 1, "setStartAfter": 1, "setEndBefore": 1,
	"setEndAfter": 1, "selectNode": 1, "selectNodeContents": 1, "compareBoundaryPoints": 2,
	"insertNode": 1, "surroundContents": 1, "isPointInRange": 2, "comparePoint": 2,
	"intersectsNode": 1, "initEvent": 1, "getModifierState": 1,
}

func (cl *class) static(name string, v any) *class {
	_ = cl.ctor.DefineDataProperty(name, cl.c.vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	return cl
}

func (cl *class) constant(name string, v any) *class {
	cl.static(name, v)
	_ = cl.proto.DefineDataProperty(name, cl.c.vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	return cl
}

func (cl *class) getter(name string, get func(this goja.Value) goja.Value) *class {
	return cl.accessor(name, get, nil)
}

func (cl *class) accessor(name string, get func(this goja.Value) goja.Value, set func(this goja.Value, v goja.Value)) *class {
	c := cl.c
	if get != nil {
		inner := get
		get = func(this goja.Value) goja.Value {
			if v, ok := c.forwardGet(this, name); ok { // another realm's object (membrane.go)
				return v
			}
			return inner(this)
		}
	}
	if set != nil {
		inner := set
		set = func(this goja.Value, v goja.Value) {
			if c.forwardSet(this, name, v) {
				return
			}
			c.ce.stack = append(c.ce.stack, nil)
			defer c.cePop()
			inner(this, v)
		}
	}
	defineAccessor(cl.c.vm, cl.proto, name, get, set)
	return cl
}

func defineAccessor(vm *goja.Runtime, obj *goja.Object, name string, get func(this goja.Value) goja.Value, set func(this goja.Value, v goja.Value)) {
	var g, s goja.Value
	if get != nil {
		g = vm.ToValue(func(call goja.FunctionCall) goja.Value { return get(call.This) })
		_ = g.(*goja.Object).DefineDataProperty("name", vm.ToValue("get "+name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
	if set != nil {
		s = vm.ToValue(func(call goja.FunctionCall) goja.Value {
			set(call.This, call.Argument(0))
			return goja.Undefined()
		})
		_ = s.(*goja.Object).DefineDataProperty("name", vm.ToValue("set "+name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
	_ = obj.DefineAccessorProperty(name, g, s, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// instance creates a plain object whose prototype is the class prototype.
func (cl *class) instance() *goja.Object {
	o := cl.c.vm.NewObject()
	_ = o.SetPrototype(cl.proto)
	return o
}

// ---------------------------------------------------------------------------
// Helpers for bindings

func (c *Context) throwType(format string, args ...any) {
	panic(c.vm.NewTypeError(append([]any{format}, args...)...))
}

// throwDOM throws a DOMException with the given name.
func (c *Context) throwDOM(name, msg string) {
	if c.helpers.domException != nil {
		v, err := c.helpers.domException(goja.Undefined(), c.vm.ToValue(msg), c.vm.ToValue(name))
		if err == nil {
			panic(v)
		}
	}
	panic(c.vm.NewGoError(fmt.Errorf("%s: %s", name, msg)))
}

func (c *Context) str(s string) goja.Value { return c.vm.ToValue(s) }

func (c *Context) strOrNull(s string, ok bool) goja.Value {
	if !ok {
		return goja.Null()
	}
	return c.vm.ToValue(s)
}

func argString(call goja.FunctionCall, i int) string {
	v := call.Argument(i)
	if goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	return v.String()
}

func isNullish(v goja.Value) bool { return v == nil || goja.IsUndefined(v) || goja.IsNull(v) }

func (c *Context) array(items []goja.Value) *goja.Object {
	arr := make([]any, len(items))
	for i, v := range items {
		arr[i] = v
	}
	return c.vm.NewArray(arr...)
}

// nodeList returns a static NodeList-like array of node wrappers.
func (c *Context) nodeList(nodes []*html.Node) goja.Value {
	items := make([]any, len(nodes))
	for i, n := range nodes {
		items[i] = c.wrap(n)
	}
	arr := c.vm.NewArray(items...)
	if cl := c.classes["NodeList"]; cl != nil {
		_ = arr.SetPrototype(cl.proto)
	}
	return arr
}

func (c *Context) htmlCollection(nodes []*html.Node) goja.Value {
	v := c.nodeList(nodes).(*goja.Object)
	if cl := c.classes["HTMLCollection"]; cl != nil {
		_ = v.SetPrototype(cl.proto)
	}
	return v
}

func (c *Context) callable(v goja.Value) (goja.Callable, bool) {
	if isNullish(v) {
		return nil, false
	}
	return goja.AssertFunction(v)
}

// ---------------------------------------------------------------------------
// Running JavaScript

// guard runs fn as a top-level JavaScript entry point with a timeout and
// reports uncaught exceptions.
func (c *Context) guard(fn func() (goja.Value, error)) (goja.Value, error) {
	if c.disposed {
		return goja.Undefined(), errors.New("context disposed")
	}
	if c.page.js.frozen.Load() {
		return goja.Undefined(), errFrozen
	}
	if c.depth == 0 {
		vm := c.vm
		c.interrupt = time.AfterFunc(c.page.b.opts.ScriptTimeout, func() { vm.Interrupt("script timeout") })
		c.page.js.running.Store(vm)
		if c.page.js.frozen.Load() { // frozen meanwhile: stop at once
			vm.Interrupt("page frozen")
		}
	}
	c.depth++
	popRealm := c.pushRealm(c)
	v, err := fn()
	popRealm()
	c.depth--
	if c.depth == 0 {
		c.interrupt.Stop()
		c.page.js.running.CompareAndSwap(c.vm, nil)
		if !c.disposed {
			c.vm.ClearInterrupt()
		}
	}
	return v, err
}

// Call invokes a JavaScript function as a top-level task and reports
// uncaught exceptions to the page.
func (c *Context) Call(fn goja.Callable, this goja.Value, args ...goja.Value) (goja.Value, error) {
	v, err := c.guard(func() (goja.Value, error) { return fn(this, args...) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

func (c *Context) runScriptSource(src, name string) (goja.Value, error) {
	prg, err := c.page.b.compile(name, src, false)
	if err != nil {
		c.reportException(err)
		return nil, err
	}
	v, err := c.guard(func() (goja.Value, error) { return c.vm.RunProgram(prg) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

// Evaluate runs source in the global scope without reporting exceptions to
// the page. It is meant for automation clients.
func (c *Context) Evaluate(src string) (goja.Value, error) {
	prg, err := c.page.b.compile("", src, false)
	if err != nil {
		return nil, err
	}
	return c.guard(func() (goja.Value, error) { return c.vm.RunProgram(prg) })
}

// CallFunction compiles functionDeclaration and calls it with this and args,
// without reporting exceptions to the page.
func (c *Context) CallFunction(functionDeclaration string, this goja.Value, args ...goja.Value) (goja.Value, error) {
	fnv, err := c.Evaluate("(" + functionDeclaration + "\n)")
	if err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(fnv)
	if !ok {
		return nil, errors.New("given expression does not evaluate to a function")
	}
	return c.guard(func() (goja.Value, error) { return fn(this, args...) })
}

// reportValue reports a thrown JS value (e.g. a rejected module evaluation).
func (c *Context) reportValue(val goja.Value) {
	if c.disposed {
		return
	}
	msg := c.FormatValue(val, 0)
	stack := ""
	if o, ok := val.(*goja.Object); ok {
		if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
			name := "Error"
			if n := o.Get("name"); n != nil && !goja.IsUndefined(n) {
				name = n.String()
			}
			msg = name + ": " + m.String()
		}
		if s := o.Get("stack"); s != nil && !goja.IsUndefined(s) {
			stack = s.String()
		}
	}
	c.page.emit(ExceptionEvent{Context: c, Message: msg, Stack: stack, URL: c.url.String(), Value: val})
	c.dispatchErrorEvent(msg, val)
}

// adoptForeign returns v as seen from c when it is an object of another
// realm of the page that escaped the membrane (goja panics on using it).
func (c *Context) adoptForeign(v goja.Value) goja.Value {
	if _, ok := v.(*goja.Object); !ok || c.ownsValue(v) {
		return v
	}
	for _, src := range c.page.frameContexts() {
		if src != c && src.vm != nil && src.ownsValue(v) {
			return c.importValue(src, v)
		}
	}
	return goja.Undefined()
}

// ownsValue reports whether v can be used in c's runtime.
func (c *Context) ownsValue(v goja.Value) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	c.vm.ToValue(v)
	return true
}

func (c *Context) reportException(err error) {
	if c.disposed {
		return
	}
	var ex *goja.Exception
	var intr *goja.InterruptedError
	switch {
	case errors.As(err, &intr):
		c.page.log.Warn("script interrupted", "reason", intr.Value(), "url", c.url.String())
		c.page.emit(ExceptionEvent{Context: c, Message: fmt.Sprint("Script interrupted: ", intr.Value())})
		return
	case errors.As(err, &ex):
		val := c.adoptForeign(ex.Value())
		msg := ex.Error()
		if o, ok := val.(*goja.Object); ok {
			// The message is read once (a getter may be expensive).
			if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
				name := "Error"
				if n := o.Get("name"); n != nil && !goja.IsUndefined(n) {
					name = n.String()
				}
				ms := m.String()
				if v8 := v8Message(ms); v8 != ms {
					_ = o.Set("message", v8)
					ms = v8
				}
				msg = name + ": " + ms
			}
		}
		file, line, col := errorPosition(ex.String())
		c.page.emit(ExceptionEvent{Context: c, Message: msg, Stack: ex.String(), URL: c.url.String(), Value: val})
		c.dispatchErrorEventAt(msg, val, file, line, col)
	default:
		c.page.emit(ExceptionEvent{Context: c, Message: err.Error(), URL: c.url.String()})
		// A compile error: report a SyntaxError object.
		text := err.Error()
		file, line, col := errorPosition(text)
		errVal := c.vm.ToValue(text)
		if ctor, ok := c.vm.Get("SyntaxError").(*goja.Object); ok {
			m := strings.TrimPrefix(text, "SyntaxError: ")
			if i := strings.LastIndex(m, " at "); i > 0 && line > 0 {
				m = m[:i]
			}
			if o, err := c.vm.New(ctor, c.vm.ToValue(m)); err == nil {
				errVal = o
				text = "SyntaxError: " + m
			}
		}
		c.dispatchErrorEventAt(text, errVal, file, line, col)
	}
}

func (c *Context) trackRejection(p *goja.Promise, op goja.PromiseRejectionOperation) {
	if op != goja.PromiseRejectionReject {
		// A handler was attached after the rejection: no longer unhandled.
		if c.pendingRejections[p] {
			delete(c.pendingRejections, p)
			return
		}
		c.rejectionHandled(p) // js_events.go: rejectionhandled
		return
	}
	// Report after the current microtask checkpoint, if still unhandled.
	reason := p.Result()
	if c.pendingRejections == nil {
		c.pendingRejections = map[*goja.Promise]bool{}
	}
	c.pendingRejections[p] = true
	c.page.post(func() {
		if !c.pendingRejections[p] {
			return
		}
		if c.disposed {
			delete(c.pendingRejections, p)
			return
		}
		msg := "Uncaught (in promise)"
		if o, ok := reason.(*goja.Object); ok {
			if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
				msg += " " + m.String()
			}
		} else if reason != nil {
			msg += " " + reason.String()
		}
		ev := c.newEventObject("PromiseRejectionEvent", "unhandledrejection", false, true)
		c.setEventField(ev, "reason", reason)
		c.setEventField(ev, "promise", p)
		c.dispatch(c.window, ev)
		if c.pendingRejections[p] { // still unhandled after the listeners
			c.markRejectionOutstanding(p) // js_events.go
		}
		delete(c.pendingRejections, p)
		if !c.events[ev].defaultPrevented {
			c.page.emit(ExceptionEvent{Context: c, Message: msg, URL: c.url.String(), Value: reason})
		}
	})
}

func (c *Context) installBinding(name string) {
	page := c.page
	fn := func(call goja.FunctionCall) goja.Value {
		payload := argString(call, 0)
		page.emit(BindingCalledEvent{Context: c, Name: name, Payload: payload})
		return goja.Undefined()
	}
	_ = c.window.Set(name, fn)
}

// ---------------------------------------------------------------------------
// Timers

type jsTimer struct {
	id       int
	when     time.Time
	interval time.Duration
	repeat   bool
	fn       goja.Value
	args     []goja.Value
	seq      int
	index    int
}

type timerQueue []*jsTimer

func (q timerQueue) Len() int { return len(q) }
func (q timerQueue) Less(i, j int) bool {
	if q[i].when.Equal(q[j].when) {
		return q[i].seq < q[j].seq
	}
	return q[i].when.Before(q[j].when)
}
func (q timerQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].index = i
	q[j].index = j
}
func (q *timerQueue) Push(x any) {
	t := x.(*jsTimer)
	t.index = len(*q)
	*q = append(*q, t)
}
func (q *timerQueue) Pop() any {
	old := *q
	n := len(old)
	t := old[n-1]
	old[n-1] = nil
	t.index = -1
	*q = old[:n-1]
	return t
}

var seqCounter atomic.Int64

func (c *Context) addTimer(fn goja.Value, delay time.Duration, repeat bool, args []goja.Value) int {
	if delay < 0 {
		delay = 0
	}
	if repeat && delay < 4*time.Millisecond {
		delay = 4 * time.Millisecond
	}
	c.timerSeq++
	t := &jsTimer{id: c.timerSeq, when: time.Now().Add(delay), interval: delay, repeat: repeat, fn: fn, args: args, seq: int(seqCounter.Add(1))}
	c.timerMap[t.id] = t
	heap.Push(&c.timers, t)
	if repeat {
		c.liveIntervals++
	}
	return t.id
}

// maxLiveIntervals caps a document's live setInterval timers: a runaway
// page can't make the browser spin on thousands of them.
const maxLiveIntervals = 2048

func (c *Context) clearTimer(id int) {
	t := c.timerMap[id]
	if t == nil {
		return
	}
	delete(c.timerMap, id)
	if t.repeat {
		c.liveIntervals--
	}
	if t.index >= 0 && t.index < len(c.timers) && c.timers[t.index] == t {
		heap.Remove(&c.timers, t.index)
	}
}

func (c *Context) nextTimerDelay() (time.Duration, bool) {
	if len(c.timers) == 0 || c.disposed {
		return 0, false
	}
	d := time.Until(c.timers[0].when)
	if d < 0 {
		d = 0
	}
	return d, true
}

// PendingTimers returns the number of scheduled timers.
func (c *Context) PendingTimers() int { return len(c.timers) }

func (c *Context) runDueTimers() {
	now := time.Now()
	for i := 0; i < 256 && len(c.timers) > 0 && !c.disposed; i++ {
		t := c.timers[0]
		if t.when.After(now) {
			return
		}
		heap.Pop(&c.timers)
		if t.repeat {
			t.when = time.Now().Add(t.interval)
			t.seq = int(seqCounter.Add(1))
			heap.Push(&c.timers, t)
		} else {
			delete(c.timerMap, t.id)
		}
		if fn, ok := c.callable(t.fn); ok {
			_, _ = c.Call(fn, c.window, t.args...)
		} else if !isNullish(t.fn) {
			c.runScriptSource(t.fn.String(), "")
		}
		if c.page.pendingNav != nil {
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Microtasks

func (c *Context) queueMicrotask(fn func()) {
	if c.helpers.queueMicrotask == nil {
		fn()
		return
	}
	cb := c.vm.ToValue(func(goja.FunctionCall) goja.Value { fn(); return goja.Undefined() })
	_, _ = c.helpers.queueMicrotask(goja.Undefined(), cb)
}
