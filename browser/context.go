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

	"golang.org/x/net/html"
	"panda/js"
)

var contextSeq atomic.Int64

// Context is a document together with the JavaScript realm that scripts it.
// A new Context is created for every cross-document navigation. All methods
// must be called on the page's event loop (see Page.Do).
type Context struct {
	ID   int64
	page *Page
	// rejected promises without a handler yet (reported after a checkpoint)
	pendingRejections map[*js.Object]bool
	// onDispose hooks run once when the document is discarded (perf.go).
	onDispose []func()
	// worker is set in a dedicated worker's realm (worker.go).
	worker   *workerState
	vm       *js.Realm
	doc      *html.Node
	url      *url.URL
	loaderID string
	mimeType string
	disposed bool

	idleEmitted     bool
	readyState      string
	timeOrigin      time.Time
	inErrorDispatch bool
	handlerProps    map[*js.Object]map[string]js.Value

	mutationDeliveryQueued bool
	mutationHook           MutationHook
	writeDepth             int
	customElements         map[string]*customElementDef
	customState            map[*html.Node]string
	ce                     ceState
	thrower                callable
	quietMove              *html.Node
	inertDocs              map[*html.Node]*html.Node // document -> template contents owner
	dynamicMarkupBlock     int
	attrDocs               map[*js.Object]*html.Node
	shadowInfos            map[*html.Node]*shadowInfo
	serialShadows          func(host *html.Node) *html.Node
	manualAssigned         map[*html.Node][]*html.Node
	dsdParse               bool
	sp                     *parserState
	orderedScripts         []*scriptRun
	preloads               map[string]*scriptFetch // URL -> unconsumed speculative fetch
	linkHints              map[*html.Node]bool
	hintedURLs             map[string]bool
	scriptPos              map[*html.Node][2]int
	moduleSrc              map[string]*scriptFetch // module URL -> prefetched source
	docDomain              string                  // document.domain after a valid assignment
	emptyFragment          bool                    // the URL ends with an empty fragment ("#")
	nextEmptyFragment      bool                    // the fragment navigation in progress is to "#"
	docBuiltins            map[string]bool         // names on HTMLDocument.prototype's chain (doc_named.go)
	importsInFlight        map[string]js.Value     // module URL -> pending import() promise
	validityObjs           map[*html.Node]*js.Object
	validityNodes          map[*js.Object]*html.Node
	plainDocs              map[*html.Node]bool
	attrNodes              map[attrKey]*js.Object
	tokenLists             map[*html.Node]*js.Object
	styleObjs              map[*html.Node]*js.Object
	datasets               map[*html.Node]*js.Object
	ranges                 []*js.Object
	lists                  map[*js.Object]*listObject
	childLists             map[*js.Object]js.Value
	childrenLists          map[*js.Object]js.Value
	cdata                  map[*html.Node]bool
	piTarget               map[*html.Node]string
	nodeDocs               map[*html.Node]*html.Node
	xmlDocs                map[*html.Node]bool
	docContentTypes        map[*html.Node]string // XML document -> content type (xml.go)
	attrOwners             map[*js.Object]*html.Node
	attrNamesOf            map[*js.Object]string
	attrValues             map[*js.Object]string
	nnms                   map[*html.Node]*js.Object
	nnmOwners              map[*js.Object]*html.Node
	shadowModes            map[*html.Node]string
	docCollections         map[*html.Node]map[string]js.Value
	writtenAfter           map[*html.Node]bool
	referrer               string
	designMode             string
	domImpl                *js.Object
	fonts                  js.Value
	mediaProps             map[*js.Object]map[string]js.Value
	nonAsync               map[*html.Node]bool
	dialogReturn           map[*html.Node]string
	otherTokenLists        map[attrKey]*js.Object
	tokenListState         map[*js.Object]*tokenList
	selection              map[*html.Node][2]int
	indeterminate          map[*html.Node]bool
	customValidity         map[*html.Node]string
	userValidity           map[*html.Node]bool
	submitting             map[*html.Node]bool
	selectOptionLists      map[*js.Object]js.Value
	optionListOwner        map[*js.Object]*html.Node
	formElementLists       map[*js.Object]js.Value
	customRegistry         *js.Object
	clicking               map[*html.Node]bool
	dirty                  map[*html.Node]bool
	hovered, pressed       *html.Node
	target                 *html.Node
	scrollRestoration      string
	cloneDepth             int
	navigator              *js.Object
	performance            *js.Object
	storages               map[*js.Object]*storageMap
	depth                  int
	interrupt              *time.Timer
	sel                    selectorState // selector.go

	wrappers map[*html.Node]*js.Object
	nodes    map[*js.Object]*html.Node
	classes  map[string]*class

	listeners map[*js.Object][]*listener
	events    map[*js.Object]*eventState
	evr       *eventRealm // per-realm event binding state (js_events.go)
	// eventParents links script-implemented event targets to their parent
	// in the event path (idb.go).
	eventParents map[*js.Object]*js.Object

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
	namedFrame func(name string) js.Value
	// fr is the frame/membrane state of the realm (frames.go, membrane.go).
	fr              *frameRealm
	fragments       map[*html.Node]bool
	templateContent map[*html.Node]*html.Node
	handlerCache    map[*html.Node]map[string]js.Value
	shadowRoots     map[*html.Node]*html.Node
	shadowHosts     map[*html.Node]*html.Node
	mutationVersion int
	layoutCache     *layoutState
	// css is the style sheet and cascade state (css_cascade.go).
	css         *cssState
	hs          *htmlState // per-document HTML element state (html_elements.go)
	writeBuffer *strings.Builder

	window   *js.Object
	location *js.Object
	history  *js.Object
	native   *js.Object
	helpers  jsHelpers

	mutationObservers []*mutationObserver
	modules           map[string]*js.Object
	modulePromises    map[string]js.Value
	historyState      js.Value
	localStorage      *storageArea
	sessionStorage    *storageArea

	// Remote object handles for automation clients (CDP).
	Handles *HandleTable
}

type jsHelpers struct {
	queueMicrotask  callable
	structuredClone callable
	newEvent        callable
	domException    callable
	newUint8Array   callable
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
		wrappers:          map[*html.Node]*js.Object{},
		nodes:             map[*js.Object]*html.Node{},
		classes:           map[string]*class{},
		listeners:         map[*js.Object][]*listener{},
		events:            map[*js.Object]*eventState{},
		timerMap:          map[int]*jsTimer{},
		values:            map[*html.Node]string{},
		checkedState:      map[*html.Node]bool{},
		selectedState:     map[*html.Node]bool{},
		startedScripts:    map[*html.Node]bool{},
		parserScripts:     map[*html.Node]bool{},
		fragments:         map[*html.Node]bool{},
		templateContent:   map[*html.Node]*html.Node{},
		handlerCache:      map[*html.Node]map[string]js.Value{},
		shadowRoots:       map[*html.Node]*html.Node{},
		shadowHosts:       map[*html.Node]*html.Node{},
		modules:           map[string]*js.Object{},
		modulePromises:    map[string]js.Value{},
		customElements:    map[string]*customElementDef{},
		customState:       map[*html.Node]string{},
		attrNodes:         map[attrKey]*js.Object{},
		tokenLists:        map[*html.Node]*js.Object{},
		styleObjs:         map[*html.Node]*js.Object{},
		datasets:          map[*html.Node]*js.Object{},
		lists:             map[*js.Object]*listObject{},
		childLists:        map[*js.Object]js.Value{},
		childrenLists:     map[*js.Object]js.Value{},
		cdata:             map[*html.Node]bool{},
		piTarget:          map[*html.Node]string{},
		nodeDocs:          map[*html.Node]*html.Node{},
		xmlDocs:           map[*html.Node]bool{},
		attrOwners:        map[*js.Object]*html.Node{},
		attrNamesOf:       map[*js.Object]string{},
		attrValues:        map[*js.Object]string{},
		attrDocs:          map[*js.Object]*html.Node{},
		plainDocs:         map[*html.Node]bool{},
		nnms:              map[*html.Node]*js.Object{},
		nnmOwners:         map[*js.Object]*html.Node{},
		shadowModes:       map[*html.Node]string{},
		docCollections:    map[*html.Node]map[string]js.Value{},
		writtenAfter:      map[*html.Node]bool{},
		designMode:        "off",
		mediaProps:        map[*js.Object]map[string]js.Value{},
		nonAsync:          map[*html.Node]bool{},
		dialogReturn:      map[*html.Node]string{},
		otherTokenLists:   map[attrKey]*js.Object{},
		tokenListState:    map[*js.Object]*tokenList{},
		selection:         map[*html.Node][2]int{},
		indeterminate:     map[*html.Node]bool{},
		customValidity:    map[*html.Node]string{},
		userValidity:      map[*html.Node]bool{},
		submitting:        map[*html.Node]bool{},
		selectOptionLists: map[*js.Object]js.Value{},
		optionListOwner:   map[*js.Object]*html.Node{},
		formElementLists:  map[*js.Object]js.Value{},
		clicking:          map[*html.Node]bool{},
		dirty:             map[*html.Node]bool{},
		scrollRestoration: "auto",
		storages:          map[*js.Object]*storageMap{},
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
func (c *Context) VM() *js.Realm { return c.realm }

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
	}
	return "null"
}

func (c *Context) dispose() {
	if c.disposed {
		return
	}
	if c.realm != nil && c.readyState == "complete" {
		c.dispatchSimple(c.window.Value(), "pagehide", false, false)
		c.dispatchSimple(c.window.Value(), "unload", false, false)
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
	if c.realm != nil && !c.isChildBrowsingContext() {
		c.realm.Runtime().Interrupt("context disposed")
	}
}

// ---------------------------------------------------------------------------
// Realm setup

func (c *Context) install() {
	vm := goja.New()
	c.realm = vm
	vm.SetMaxCallStackSize(2000)
	vm.SetPromiseRejectionTracker(c.trackRejection)
	c.window = vm.Global()

	c.installEventClasses()
	c.installDOMClasses()
	c.installHTMLClasses()
	c.installWindow()
	c.installNetwork()
	c.installFrameHelpers()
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
	ctor   *js.Object
	proto  *js.Object
	parent *class
	c      *Context
}

func (c *Context) defineClass(name string, parent *class, construct func(call *js.Call) *js.Object) *class {
	vm := c.realm
	if construct == nil && parent != nil && name != "HTMLUnknownElement" && c.isHTMLElementClass(parent) {
		construct = func(call *js.Call, this *js.Object) (*js.Object, error) { return c.htmlConstruct(name, call), nil }
	}
	if construct == nil {
		construct = func(call *js.Call, this *js.Object) (*js.Object, error) {
			return nil, js.TypeError("Illegal constructor")
		}
	}
	ctor := toValue(vm, construct).Object()
	_ = defineData(ctor, "name", js.Str(name), false, true, false)
	if strings.HasSuffix(name, "Event") && name != "Event" || name == "Event" {
		// Event constructors take one required argument, the type.
		_ = defineData(ctor, "length", js.Int(1), false, true, false)
	}
	proto := get(ctor, "prototype").Object()
	if parent != nil {
		_ = proto.SetPrototype(parent.proto)
		_ = ctor.SetPrototype(parent.ctor)
	}
	_ = defineDataAtom(proto, js.SymbolToStringTag, js.Str(name), false, true, false)
	_ = defineData(c.window, name, ctor.Value(), true, true, false)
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
func (cl *class) method(name string, fn func(call *js.Call) js.Value) *class {
	c := cl.c
	wrapped := func(call *js.Call) (ret js.Value, err error) {
		if v, ok := c.forwardThis(call, name); ok { // borrowed by another realm (membrane.go)
			return v, nil
		}
		c.ce.stack = append(c.ce.stack, nil)
		defer c.cePop()
		return fn(call), nil
	}
	f := newFn(cl.c.realm, "", wrapped).Object()
	_ = defineData(f, "name", js.Str(name), false, true, false)
	if n, ok := idlMethodLength[name]; ok {
		_ = defineData(f, "length", js.Int(int64(n)), false, true, false)
	}
	_ = defineData(cl.proto, name, f.Value(), true, true, true)
	return cl
}

// tagClasses gives the prototypes of the Go-defined interfaces their
// Symbol.toStringTag (so Object.prototype.toString reports the interface).
func (c *Context) tagClasses() {
	names := make([]string, 0, len(c.classes))
	for name := range c.classes {
		names = append(names, strconv.Quote(name))
	}
	_, _ = c.realm.RunScript("", `(function (names) {
  // The engine's own tag on the global object hides Window.prototype's.
  if (Object.prototype.hasOwnProperty.call(globalThis, Symbol.toStringTag)) delete globalThis[Symbol.toStringTag];
  for (const n of names) {
    const C = globalThis[n];
    const p = typeof C === 'function' ? C.prototype : null;
    if (p && !Object.prototype.hasOwnProperty.call(p, Symbol.toStringTag))
      Object.defineProperty(p, Symbol.toStringTag, { value: n, configurable: true });
  }
})([`+strings.Join(names, ",")+`])`)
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
	_ = defineData(cl.ctor, name, toValue(cl.c.realm, v), false, false, true)
	return cl
}

func (cl *class) constant(name string, v any) *class {
	cl.static(name, v)
	_ = defineData(cl.proto, name, toValue(cl.c.realm, v), false, false, true)
	return cl
}

func (cl *class) getter(name string, get func(this js.Value) js.Value) *class {
	return cl.accessor(name, get, nil)
}

func (cl *class) accessor(name string, get func(this js.Value) js.Value, set func(this js.Value, v js.Value)) *class {
	c := cl.c
	if get != nil {
		inner := get
		get = func(this js.Value) (js.Value, error) {
			if v, ok := c.forwardGet(this, name); ok { // another realm's object (membrane.go)
				return v, nil
			}
			return inner(this), nil
		}
	}
	if set != nil {
		inner := set
		set = func(this js.Value, v js.Value) error {
			if c.forwardSet(this, name, v) {
				return nil
			}
			c.ce.stack = append(c.ce.stack, nil)
			defer c.cePop()
			inner(this, v)
			return nil
		}
	}
	defineAccessor(cl.c.realm, cl.proto, name, get, set)
	return cl
}

func defineAccessor(vm *js.Realm, obj *js.Object, name string, get func(this js.Value) js.Value, set func(this js.Value, v js.Value)) {
	var g, s js.Value
	if get != nil {
		g = newFn(vm, "", func(call *js.Call) (js.Value, error) { return get(call.This()), nil })
		_ = defineData(g.Object(), "name", js.Str("get "+name), false, true, false)
	}
	if set != nil {
		s = newFn(vm, "", func(call *js.Call) (js.Value, error) {
			set(call.This(), call.Arg(0))
			return js.Undefined, nil
		})
		_ = defineData(s.Object(), "name", js.Str("set "+name), false, true, false)
	}
	_ = defineAccessorProp(obj, name, g, s, true, true)
}

// instance creates a plain object whose prototype is the class prototype.
func (cl *class) instance() *js.Object {
	o := cl.c.realm.NewObject()
	_ = o.SetPrototype(cl.proto)
	return o
}

// ---------------------------------------------------------------------------
// Helpers for bindings

func (c *Context) throwType(format string, args ...any) {
	throwErr(js.TypeError(append([]any{format}, args...)))
}

// throwDOM throws a DOMException with the given name.
func (c *Context) throwDOM(name, msg string) {
	if c.helpers.domException != nil {
		v, err := c.helpers.domException(js.Undefined, js.Str(msg), js.Str(name))
		if err == nil {
			throwErr(js.Throw(v))
		}
	}
	throwErr(fmt.Errorf("%s: %s", name, msg))
}

func (c *Context) str(s string) js.Value { return js.Str(s) }

func (c *Context) strOrNull(s string, ok bool) js.Value {
	if !ok {
		return js.Null
	}
	return js.Str(s)
}

func argString(call *js.Call, i int) string {
	v := call.Arg(i)
	if v.IsUndefined() {
		return "undefined"
	}
	if v.IsNull() {
		return "null"
	}
	return toStr(v)
}

func isNullish(v js.Value) bool { return v.IsUndefined() || v.IsNull() }

func (c *Context) array(items []js.Value) *js.Object {
	arr := make([]any, len(items))
	for i, v := range items {
		arr[i] = v
	}
	return toValue(c.realm, arr).Object()
}

// nodeList returns a static NodeList-like array of node wrappers.
func (c *Context) nodeList(nodes []*html.Node) js.Value {
	items := make([]any, len(nodes))
	for i, n := range nodes {
		items[i] = c.wrap(n)
	}
	arr := toValue(c.realm, items).Object()
	if cl := c.classes["NodeList"]; cl != nil {
		_ = arr.SetPrototype(cl.proto)
	}
	return arr.Value()
}

func (c *Context) htmlCollection(nodes []*html.Node) js.Value {
	v := c.nodeList(nodes).Object()
	if cl := c.classes["HTMLCollection"]; cl != nil {
		_ = v.SetPrototype(cl.proto)
	}
	return v.Value()
}

func (c *Context) callable(v js.Value) (callable, bool) {
	if isNullish(v) {
		return nil, false
	}
	return assertFunction(v)
}

// ---------------------------------------------------------------------------
// Running JavaScript

// guard runs fn as a top-level JavaScript entry point with a timeout and
// reports uncaught exceptions.
func (c *Context) guard(fn func() (js.Value, error)) (js.Value, error) {
	if c.disposed {
		return js.Undefined, errors.New("context disposed")
	}
	if c.depth == 0 {
		vm := c.realm
		c.interrupt = time.AfterFunc(c.page.b.opts.ScriptTimeout, func() { vm.Runtime().Interrupt("script timeout") })
	}
	c.depth++
	popRealm := c.pushRealm(c)
	v, err := fn()
	popRealm()
	c.depth--
	if c.depth == 0 {
		c.interrupt.Stop()
		if !c.disposed {
			c.realm.Runtime().ClearInterrupt()
		}
	}
	return v, err
}

// Call invokes a JavaScript function as a top-level task and reports
// uncaught exceptions to the page.
func (c *Context) Call(fn callable, this js.Value, args ...js.Value) (js.Value, error) {
	v, err := c.guard(func() (js.Value, error) { return fn(this, args...) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

func (c *Context) runScriptSource(src, name string) (js.Value, error) {
	prg, err := c.page.b.compile(name, src, false)
	if err != nil {
		c.reportException(err)
		return js.Undefined, err
	}
	v, err := c.guard(func() (js.Value, error) { return c.realm.Run(prg) })
	if err != nil {
		c.reportException(err)
	}
	return v, err
}

// Evaluate runs source in the global scope without reporting exceptions to
// the page. It is meant for automation clients.
func (c *Context) Evaluate(src string) (js.Value, error) {
	prg, err := c.page.b.compile("", src, false)
	if err != nil {
		return js.Undefined, err
	}
	return c.guard(func() (js.Value, error) { return c.realm.Run(prg) })
}

// CallFunction compiles functionDeclaration and calls it with this and args,
// without reporting exceptions to the page.
func (c *Context) CallFunction(functionDeclaration string, this js.Value, args ...js.Value) (js.Value, error) {
	fnv, err := c.Evaluate("(" + functionDeclaration + "\n)")
	if err != nil {
		return js.Undefined, err
	}
	fn, ok := assertFunction(fnv)
	if !ok {
		return js.Undefined, errors.New("given expression does not evaluate to a function")
	}
	return c.guard(func() (js.Value, error) { return fn(this, args...) })
}

// reportValue reports a thrown JS value (e.g. a rejected module evaluation).
func (c *Context) reportValue(val js.Value) {
	if c.disposed {
		return
	}
	msg := c.FormatValue(val, 0)
	stack := ""
	if o, ok := asObj(val); ok {
		if m := get(o, "message"); !m.IsUndefined() {
			name := "Error"
			if n := get(o, "name"); !n.IsUndefined() {
				name = toStr(n)
			}
			msg = name + ": " + toStr(m)
		}
		if s := get(o, "stack"); !s.IsUndefined() {
			stack = toStr(s)
		}
	}
	c.page.emit(ExceptionEvent{Context: c, Message: msg, Stack: stack, URL: c.url.String(), Value: val})
	c.dispatchErrorEvent(msg, val)
}

func (c *Context) reportException(err error) {
	if c.disposed {
		return
	}
	var ex *js.Exception
	var intr *js.InterruptedError
	switch {
	case errors.As(err, &intr):
		c.page.log.Warn("script interrupted", "reason", intr.Value(), "url", c.url.String())
		c.page.emit(ExceptionEvent{Context: c, Message: fmt.Sprint("Script interrupted: ", intr.Value())})
		return
	case errors.As(err, &ex):
		val := ex.Value()
		msg := ex.Error()
		if o, ok := asObj(val); ok {
			if m := get(o, "message"); !m.IsUndefined() {
				name := "Error"
				if n := get(o, "name"); !n.IsUndefined() {
					name = toStr(n)
				}
				msg = name + ": " + toStr(m)
			}
		}
		if o, ok := asObj(val); ok {
			if m := get(o, "message"); !m.IsUndefined() {
				if v8 := v8Message(toStr(m)); v8 != toStr(m) {
					_ = o.Set("message", js.Str(v8))
					msg = strings.Replace(msg, toStr(m), v8, 1)
				}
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
		errVal := js.Str(text)
		if ctor, ok := asObj(get(c.realm.Global(), "SyntaxError")); ok {
			m := strings.TrimPrefix(text, "SyntaxError: ")
			if i := strings.LastIndex(m, " at "); i > 0 && line > 0 {
				m = m[:i]
			}
			if o, err := construct(ctor.Value(), js.Str(m)); err == nil {
				errVal = o.Value()
				text = "SyntaxError: " + m
			}
		}
		c.dispatchErrorEventAt(text, errVal, file, line, col)
	}
}

func (c *Context) trackRejection(p *js.Object, op js.RejectionOp) {
	if op != js.RejectionReject {
		// A handler was attached after the rejection: no longer unhandled.
		if c.pendingRejections[p] {
			delete(c.pendingRejections, p)
			return
		}
		c.rejectionHandled(p) // js_events.go: rejectionhandled
		return
	}
	// Report after the current microtask checkpoint, if still unhandled.
	reason := promiseResult(p)
	if c.pendingRejections == nil {
		c.pendingRejections = map[*js.Object]bool{}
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
		if o, ok := asObj(reason); ok {
			if m := get(o, "message"); !m.IsUndefined() {
				msg += " " + toStr(m)
			}
		} else if !reason.IsUndefined() {
			msg += " " + toStr(reason)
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
	fn := func(call *js.Call) (js.Value, error) {
		payload := call.String(0)
		page.emit(BindingCalledEvent{Context: c, Name: name, Payload: payload})
		return js.Undefined, nil
	}
	_ = c.window.Set(name, newFn(c.realm, "", fn))
}

// ---------------------------------------------------------------------------
// Timers

type jsTimer struct {
	id       int
	when     time.Time
	interval time.Duration
	repeat   bool
	fn       js.Value
	args     []js.Value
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

func (c *Context) addTimer(fn js.Value, delay time.Duration, repeat bool, args []js.Value) int {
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
	return t.id
}

func (c *Context) clearTimer(id int) {
	t := c.timerMap[id]
	if t == nil {
		return
	}
	delete(c.timerMap, id)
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
			_, _ = c.Call(fn, c.window.Value(), t.args...)
		} else if !isNullish(t.fn) {
			c.runScriptSource(toStr(t.fn), "")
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
	cb := newFn(c.realm, "", func(*js.Call) (js.Value, error) { fn(); return js.Undefined, nil })
	_, _ = c.helpers.queueMicrotask(js.Undefined, cb)
}
