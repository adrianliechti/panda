package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

func (c *Context) installWindow() {
	vm := c.vm
	w := c.window
	et := c.classes["EventTarget"]
	win := c.defineClass("Window", et, nil)
	_ = w.SetPrototype(win.proto)
	c.installWindowNamed()
	c.defineHandlerProps(win.proto, windowHandlerNames()) // js_events.go

	self := func(name string) {
		_ = w.DefineAccessorProperty(name, vm.ToValue(func(goja.FunctionCall) goja.Value { return w }), nil, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	for _, name := range []string{"window", "top"} {
		self(name)
	}
	ro := func(name string, get func() goja.Value) {
		_ = w.DefineAccessorProperty(name, vm.ToValue(func(goja.FunctionCall) goja.Value { return get() }), nil, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	rw := func(name string, get func() goja.Value) {
		// Replaceable attribute: reading uses get until a script assigns.
		var override goja.Value
		_ = w.DefineAccessorProperty(name,
			vm.ToValue(func(goja.FunctionCall) goja.Value {
				if override != nil {
					return override
				}
				return get()
			}),
			vm.ToValue(func(call goja.FunctionCall) goja.Value { override = call.Argument(0); return goja.Undefined() }),
			goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	for _, name := range []string{"self", "parent", "frames"} { // [Replaceable]
		rw(name, func() goja.Value { return w })
	}
	ro("document", func() goja.Value { return c.wrap(c.doc) })
	ro("frameElement", func() goja.Value { return goja.Null() })
	rw("opener", func() goja.Value { return goja.Null() })
	ro("closed", func() goja.Value { return vm.ToValue(false) })
	rw("length", func() goja.Value { return vm.ToValue(0) })
	ro("origin", func() goja.Value { return vm.ToValue(c.origin()) })
	ro("isSecureContext", func() goja.Value {
		return vm.ToValue(c.url.Scheme == "https" || c.url.Hostname() == "localhost" || c.url.Hostname() == "127.0.0.1" || c.url.Scheme == "file")
	})
	ro("crossOriginIsolated", func() goja.Value { return vm.ToValue(false) })
	vw, vh := c.viewport()
	prof := c.page.profile() // outer size, position and pixel ratio agree with screen
	for name, v := range map[string]float64{"innerWidth": vw, "innerHeight": vh,
		"outerWidth": float64(prof.OuterWidth), "outerHeight": float64(prof.OuterHeight),
		"devicePixelRatio": prof.DevicePixelRatio,
		"screenX":          0, "screenY": float64(prof.AvailTop), "screenLeft": 0, "screenTop": float64(prof.AvailTop)} {
		v := v
		rw(name, func() goja.Value { return vm.ToValue(v) })
	}
	nameVal := ""
	_ = w.DefineAccessorProperty("name",
		vm.ToValue(func(goja.FunctionCall) goja.Value { return vm.ToValue(nameVal) }),
		vm.ToValue(func(call goja.FunctionCall) goja.Value { nameVal = call.Argument(0).String(); return goja.Undefined() }),
		goja.FLAG_TRUE, goja.FLAG_TRUE)
	status := ""
	_ = w.DefineAccessorProperty("status",
		vm.ToValue(func(goja.FunctionCall) goja.Value { return vm.ToValue(status) }),
		vm.ToValue(func(call goja.FunctionCall) goja.Value { status = call.Argument(0).String(); return goja.Undefined() }),
		goja.FLAG_TRUE, goja.FLAG_TRUE)

	c.installLocation()
	_ = w.DefineAccessorProperty("location",
		vm.ToValue(func(goja.FunctionCall) goja.Value { return c.location }),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			_ = c.location.Set("href", call.Argument(0))
			return goja.Undefined()
		}),
		goja.FLAG_FALSE, goja.FLAG_TRUE)
	c.installHistory()
	ro("history", func() goja.Value { return c.history })
	nav := c.installNavigator()
	ro("navigator", func() goja.Value { return nav })
	ro("clientInformation", func() goja.Value { return nav })
	screen := c.installScreen()
	rw("screen", func() goja.Value { return screen })
	ro("customElements", func() goja.Value { return c.customRegistry })

	// Storage
	c.installStorage()
	ls := c.storageObject(c.localStorage, "local")
	ss := c.storageObject(c.sessionStorage, "session")
	ro("localStorage", func() goja.Value { return ls })
	ro("sessionStorage", func() goja.Value { return ss })

	// Timers
	timerArgs := func(call goja.FunctionCall) (goja.Value, time.Duration, []goja.Value) {
		fn := call.Argument(0)
		// The timeout is a WebIDL long: 2**31 wraps to a negative, i.e. 0.
		ms := float64(toInt32(call.Argument(1)))
		if ms < 0 {
			ms = 0
		}
		var args []goja.Value
		if len(call.Arguments) > 2 {
			args = append(args, call.Arguments[2:]...)
		}
		if _, ok := goja.AssertFunction(fn); !ok {
			if _, isSym := fn.(*goja.Symbol); isSym {
				c.throwType("Failed to execute 'setTimeout' on 'Window': Cannot convert a Symbol value to a string")
			}
			fn = vm.ToValue(fn.String())
		}
		return fn, time.Duration(ms * float64(time.Millisecond)), args
	}
	_ = w.Set("setTimeout", func(call goja.FunctionCall) goja.Value {
		fn, d, args := timerArgs(call)
		return vm.ToValue(c.addTimer(fn, d, false, args))
	})
	_ = w.Set("setInterval", func(call goja.FunctionCall) goja.Value {
		fn, d, args := timerArgs(call)
		if c.liveIntervals >= maxLiveIntervals {
			c.throwDOM("QuotaExceededError", "Failed to execute 'setInterval' on 'Window': too many active intervals.")
		}
		return vm.ToValue(c.addTimer(fn, d, true, args))
	})
	clear := func(call goja.FunctionCall) goja.Value {
		c.clearTimer(int(call.Argument(0).ToInteger()))
		return goja.Undefined()
	}
	_ = w.Set("clearTimeout", clear)
	_ = w.Set("clearInterval", clear)
	for _, name := range []string{"setTimeout", "setInterval"} {
		if f, ok := w.Get(name).(*goja.Object); ok {
			_ = f.DefineDataProperty("length", vm.ToValue(1), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
		}
	}
	_ = w.Set("requestAnimationFrame", func(call goja.FunctionCall) goja.Value {
		fn := call.Argument(0)
		cb, ok := goja.AssertFunction(fn)
		if !ok {
			c.throwType("Failed to execute 'requestAnimationFrame' on 'Window': The callback provided as parameter 1 is not a function.")
		}
		wrapped := vm.ToValue(func(goja.FunctionCall) goja.Value {
			return goja.Undefined()
		})
		wrapped = vm.ToValue(func(goja.FunctionCall) goja.Value {
			c.focusFixup() // the rendering update's focus fixup rule (html_dialog.go)
			v, err := cb(w, vm.ToValue(c.now()))
			if err != nil {
				panic(err) // reported like any callback's exception
			}
			return v
		})
		return vm.ToValue(c.addTimer(wrapped, 16*time.Millisecond, false, nil))
	})
	_ = w.Set("cancelAnimationFrame", clear)
	_ = w.Set("requestIdleCallback", func(call goja.FunctionCall) goja.Value {
		cb, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			c.throwType("Failed to execute 'requestIdleCallback' on 'Window': parameter 1 is not of type 'IdleRequestCallback'.")
		}
		wrapped := vm.ToValue(func(goja.FunctionCall) goja.Value {
			// A fresh IdleDeadline per callback, with up to 50ms of idle time.
			deadline := c.classes["IdleDeadline"].instance()
			start := time.Now()
			c.idleStarts[deadline] = start
			defer delete(c.idleStarts, deadline) // the idle period ends with the callback
			v, err := cb(w, deadline)
			if err != nil {
				panic(err)
			}
			return v
		})
		return vm.ToValue(c.addTimer(wrapped, time.Millisecond, false, nil))
	})
	_ = w.Set("cancelIdleCallback", clear)
	idle := c.defineClass("IdleDeadline", nil, nil)
	c.idleStarts = map[*goja.Object]time.Time{}
	idle.method("timeRemaining", func(call goja.FunctionCall) goja.Value {
		o, _ := call.This.(*goja.Object)
		start, ok := c.idleStarts[o]
		if !ok {
			return vm.ToValue(0)
		}
		left := 50 - float64(time.Since(start).Microseconds())/1000
		if left < 0 {
			left = 0
		}
		return vm.ToValue(left)
	})
	idle.getter("didTimeout", func(this goja.Value) goja.Value { return vm.ToValue(false) })

	// Base64
	_ = w.Set("btoa", func(call goja.FunctionCall) goja.Value {
		s := argString(call, 0)
		b := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 255 {
				c.throwDOM("InvalidCharacterError", "Failed to execute 'btoa' on 'Window': The string to be encoded contains characters outside of the Latin1 range.")
			}
			b = append(b, byte(r))
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(b))
	})
	_ = w.Set("atob", func(call goja.FunctionCall) goja.Value {
		s := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r' {
				return -1
			}
			return r
		}, argString(call, 0))
		if len(s)%4 == 0 {
			s = strings.TrimSuffix(strings.TrimSuffix(s, "="), "=")
		}
		if len(s)%4 == 1 {
			c.throwDOM("InvalidCharacterError", "Failed to execute 'atob' on 'Window': The string to be decoded is not correctly encoded.")
		}
		b, err := base64.RawStdEncoding.DecodeString(s)
		if err != nil {
			c.throwDOM("InvalidCharacterError", "Failed to execute 'atob' on 'Window': The string to be decoded is not correctly encoded.")
		}
		r := make([]rune, len(b))
		for i, x := range b {
			r[i] = rune(x)
		}
		return vm.ToValue(string(r))
	})

	// Dialogs (answered automatically, reported as page events)
	dialog := func(typ string, def func(call goja.FunctionCall) goja.Value) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			msg := ""
			if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
				msg = call.Arguments[0].String()
			}
			defPrompt := ""
			if typ == "prompt" && len(call.Arguments) > 1 {
				defPrompt = call.Arguments[1].String()
			}
			c.page.emit(DialogEvent{Type: typ, Message: msg, DefaultPrompt: defPrompt, URL: c.url.String()})
			return def(call)
		}
	}
	_ = w.Set("alert", dialog("alert", func(goja.FunctionCall) goja.Value { return goja.Undefined() }))
	_ = w.Set("confirm", dialog("confirm", func(goja.FunctionCall) goja.Value { return vm.ToValue(c.page.dialogAccept()) }))
	_ = w.Set("prompt", dialog("prompt", func(call goja.FunctionCall) goja.Value {
		if !c.page.dialogAccept() {
			return goja.Null()
		}
		if t := c.page.dialogPromptText(); t != "" {
			return vm.ToValue(t)
		}
		if len(call.Arguments) > 1 {
			return call.Arguments[1]
		}
		return vm.ToValue("")
	}))
	_ = w.Set("print", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = w.Set("open", func(call goja.FunctionCall) goja.Value {
		u := argString(call, 0)
		if goja.IsUndefined(call.Argument(0)) {
			u = "about:blank"
		}
		if r, err := c.resolve(u); err == nil {
			c.page.emit(WindowOpenEvent{URL: r.String()})
		}
		return goja.Null()
	})
	noop := func(goja.FunctionCall) goja.Value { return goja.Undefined() }
	for _, name := range []string{"close", "focus", "blur", "moveTo",
		"moveBy", "resizeTo", "resizeBy", "captureEvents", "releaseEvents"} {
		_ = w.Set(name, noop)
	}
	c.installWindowScroll(w, rw) // scroll.go
	_ = w.Set("stop", func(goja.FunctionCall) goja.Value {
		c.stopLoading() // navigation.go
		return goja.Undefined()
	})
	_ = w.Set("postMessage", func(call goja.FunctionCall) goja.Value {
		data := call.Argument(0)
		var ports goja.Value = vm.NewArray()
		// polyfill.js: structured serialization with the transfer list.
		if prep, ok := goja.AssertFunction(c.native.Get("prepareWindowMessage")); ok {
			r, err := prep(goja.Undefined(), call.Arguments...)
			if err != nil {
				panic(err)
			}
			o := r.ToObject(vm)
			data, ports = o.Get("data"), o.Get("ports")
		}
		origin := c.origin()
		c.addTimer(vm.ToValue(func(goja.FunctionCall) goja.Value {
			ev := c.newEventObject("MessageEvent", "message", false, false)
			c.setEventField(ev, "data", data)
			c.setEventField(ev, "origin", origin)
			c.setEventField(ev, "source", w)
			c.setEventField(ev, "ports", ports)
			c.dispatch(w, ev)
			return goja.Undefined()
		}), 0, false, nil)
		return goja.Undefined()
	})
	_ = w.Set("getComputedStyle", func(call goja.FunctionCall) goja.Value {
		n := c.nodeArg(call.Argument(0))
		if n == nil || n.Type != html.ElementNode {
			c.throwType("Failed to execute 'getComputedStyle' on 'Window': parameter 1 is not of type 'Element'.")
		}
		return c.computedStyle(n)
	})
	_ = w.Set("matchMedia", func(call goja.FunctionCall) goja.Value {
		q := argString(call, 0)
		return c.mediaQueryList(q)
	})
	_ = w.Set("reportError", func(call goja.FunctionCall) goja.Value {
		c.reportErrorValue(call.Argument(0)) // js_events.go
		return goja.Undefined()
	})

	_ = w.DefineDataProperty("__panda_import", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return c.moduleImport(argString(call, 0), c.baseURL())
	}), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)

	c.installConsole()
	c.installPerformance()
	c.installFrameWindow()
}

// ---------------------------------------------------------------------------
// Location

func (c *Context) installLocation() {
	vm := c.vm
	cl := c.defineClass("Location", nil, nil)
	loc := cl.instance()
	c.location = loc
	// locationNavigate is "Location-object navigate": until the document
	// is completely loaded, it replaces the current entry.
	locationNavigate := func(req *navRequest) {
		if !(c.readyState == "complete" && c.firingLoad == 0) {
			req.replace = true
		}
		c.requestNavigation(req)
	}
	navigateTo := func(raw string, replace bool) {
		// Relative to the calling script's document (entry settings).
		entry := c.incumbent()
		if entry.disposed {
			return // called by a function whose realm is gone (frames.go)
		}
		u, err := entry.resolve(raw)
		if err != nil {
			c.throwDOM("SyntaxError", "'"+raw+"' is not a valid URL.")
		}
		locationNavigate(&navRequest{url: u, method: http.MethodGet, referrer: entry.url.String(), replace: replace, histIndex: -1,
			initiator: entry, emptyFragment: u.Fragment == "" && strings.HasSuffix(strings.TrimSpace(raw), "#")})
	}
	def := func(name string, get func() string, set func(v string)) {
		var s goja.Value
		if set != nil {
			s = vm.ToValue(func(call goja.FunctionCall) goja.Value { set(call.Argument(0).String()); return goja.Undefined() })
		}
		_ = loc.DefineAccessorProperty(name, vm.ToValue(func(goja.FunctionCall) goja.Value { return vm.ToValue(get()) }), s, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	def("href", c.href, func(v string) { navigateTo(v, false) })
	def("origin", func() string { return urlOrigin(c.url) }, nil)
	for _, part := range []string{"protocol", "host", "hostname", "port", "pathname", "search", "username", "password"} {
		part := part
		def(part, func() string {
			if c.url.Scheme == "about" && part == "pathname" {
				return c.url.Opaque
			}
			return urlPart(c.url, part)
		}, func(v string) {
			u := *c.url
			setURLPart(&u, part, v)
			navigateTo(u.String(), false)
		})
	}
	def("hash", func() string { return urlPart(c.url, "hash") }, func(v string) {
		u := *c.url
		v = strings.TrimPrefix(v, "#")
		u.Fragment = v
		u.RawFragment = ""
		if v == c.url.Fragment {
			return // an unchanged fragment ("" also when there is none) is no navigation at all
		}
		// An empty fragment ("#") is still a fragment navigation; Go's URL
		// type can't hold it, so the request says so (navigation.go).
		locationNavigate(&navRequest{url: &u, method: http.MethodGet, histIndex: -1, initiator: c.incumbent(), emptyFragment: v == ""})
	})
	method := func(name string, fn func(call goja.FunctionCall) goja.Value) {
		f := vm.ToValue(fn).(*goja.Object)
		_ = loc.DefineDataProperty(name, f, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	method("assign", func(call goja.FunctionCall) goja.Value {
		if v, ok := c.forwardThis(call, "assign"); ok { // another window's Location
			return v
		}
		navigateTo(argString(call, 0), false)
		return goja.Undefined()
	})
	method("replace", func(call goja.FunctionCall) goja.Value {
		if v, ok := c.forwardThis(call, "replace"); ok {
			return v
		}
		navigateTo(argString(call, 0), true)
		return goja.Undefined()
	})
	method("reload", func(call goja.FunctionCall) goja.Value {
		if v, ok := c.forwardThis(call, "reload"); ok {
			return v
		}
		u := *c.url
		c.requestNavigation(&navRequest{url: &u, method: http.MethodGet, replace: true, reload: true, histIndex: -1,
			initiator: c.incumbent(), emptyFragment: c.emptyFragment})
		return goja.Undefined()
	})
	method("toString", func(call goja.FunctionCall) goja.Value { return vm.ToValue(c.url.String()) })
	method("valueOf", func(call goja.FunctionCall) goja.Value { return loc })
	anc, _ := vm.RunString(`(function(){ const l = []; l.contains = () => false; l.item = () => null; return l })()`)
	_ = loc.DefineDataProperty("ancestorOrigins", anc, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
}

// ---------------------------------------------------------------------------
// History

func (c *Context) installHistory() {
	vm := c.vm
	cl := c.defineClass("History", nil, nil)
	h := cl.instance()
	c.history = h
	c.historyState = goja.Null()
	cl.getter("length", func(goja.Value) goja.Value {
		if !c.fullyActive() {
			c.throwDOM("SecurityError", "Failed to read the 'length' property from 'History': May not use a History object associated with a Document that is not fully active")
		}
		return vm.ToValue(len(c.histFor().entries))
	})
	cl.getter("state", func(goja.Value) goja.Value { return c.historyState })
	cl.accessor("scrollRestoration", func(goja.Value) goja.Value { return vm.ToValue(c.scrollRestoration) },
		func(_ goja.Value, v goja.Value) {
			if s := v.String(); s == "auto" || s == "manual" {
				c.scrollRestoration = s
			}
		})
	// navigation.go: the URL rules, the navigate event and the entries.
	cl.method("pushState", func(call goja.FunctionCall) goja.Value { c.pushOrReplaceState(call, false); return goja.Undefined() })
	cl.method("replaceState", func(call goja.FunctionCall) goja.Value { c.pushOrReplaceState(call, true); return goja.Undefined() })
	// Traversal is synchronous: same-document entries are current (and
	// popstate fired) when the call returns, other documents start loading.
	traverse := func(name string, delta int) {
		if !c.fullyActive() {
			c.throwDOM("SecurityError", "Failed to execute '"+name+"' on 'History': May not use a History object associated with a Document that is not fully active")
		}
		c.historyGo(delta)
	}
	cl.method("back", func(call goja.FunctionCall) goja.Value { traverse("back", -1); return goja.Undefined() })
	cl.method("forward", func(call goja.FunctionCall) goja.Value { traverse("forward", 1); return goja.Undefined() })
	cl.method("go", func(call goja.FunctionCall) goja.Value {
		traverse("go", int(call.Argument(0).ToInteger()))
		return goja.Undefined()
	})
}

// ---------------------------------------------------------------------------
// Navigator and screen

func (c *Context) installNavigator() *goja.Object {
	vm := c.vm
	cl := c.defineClass("Navigator", nil, nil)
	nav := cl.instance()
	prof := c.page.profile() // one coherent identity, derived from the user agent
	ua := prof.UserAgent
	appVersion := strings.TrimPrefix(ua, "Mozilla/")
	props := map[string]any{
		"userAgent": ua, "appVersion": appVersion, "appName": "Netscape", "appCodeName": "Mozilla",
		"product": "Gecko", "productSub": "20030107", "vendor": prof.Vendor, "vendorSub": "",
		"platform": prof.Platform, "language": prof.Languages[0], "cookieEnabled": true, "onLine": true,
		"webdriver": false, "hardwareConcurrency": prof.HardwareConcurrency, "maxTouchPoints": prof.MaxTouchPoints,
		"doNotTrack": nil, "pdfViewerEnabled": false, "deviceMemory": prof.DeviceMemory,
	}
	if prof.DeviceMemory == 0 { // Safari and Firefox have no navigator.deviceMemory
		delete(props, "deviceMemory")
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := props[k]
		cl.getter(k, func(goja.Value) goja.Value {
			if v == nil {
				return goja.Null()
			}
			return vm.ToValue(v)
		})
	}
	langList := make([]any, len(prof.Languages))
	for i, l := range prof.Languages {
		langList[i] = l
	}
	langs := vm.NewArray(langList...)
	freeze(vm, langs)
	cl.getter("languages", func(goja.Value) goja.Value { return langs })
	c.installUAData(cl, prof)
	cl.method("javaEnabled", func(goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	cl.method("sendBeacon", func(call goja.FunctionCall) goja.Value {
		u, err := c.resolve(argString(call, 0))
		if err != nil {
			c.throwType("Failed to execute 'sendBeacon' on 'Navigator': Invalid URL")
		}
		body := []byte{}
		if d := call.Argument(1); !isNullish(d) {
			body = []byte(d.String())
		}
		p := c.page
		go func() {
			_, _ = p.doRequest(context.Background(), resourceRequest{url: u, method: http.MethodPost, body: body, typ: "Ping",
				headers: http.Header{"Content-Type": {"text/plain;charset=UTF-8"}}})
		}()
		return vm.ToValue(true)
	})
	c.navigator = nav
	return nav
}

func (c *Context) installScreen() *goja.Object {
	vm := c.vm
	cl := c.defineClass("Screen", nil, nil)
	s := cl.instance()
	// A screen larger than the window, as on a real desktop (see Profile).
	prof := c.page.profile()
	sw, sh := float64(prof.ScreenWidth), float64(prof.ScreenHeight)
	for k, v := range map[string]float64{"width": sw, "height": sh, "availWidth": sw,
		"availHeight": sh - float64(prof.AvailTop+prof.AvailBottom), "availLeft": 0, "availTop": float64(prof.AvailTop),
		"colorDepth": float64(prof.ColorDepth), "pixelDepth": float64(prof.ColorDepth)} {
		v := v
		cl.getter(k, func(goja.Value) goja.Value { return vm.ToValue(v) })
	}
	orient, _ := vm.RunString(`({type: "landscape-primary", angle: 0, addEventListener(){}, removeEventListener(){}, lock(){ return Promise.resolve() }, unlock(){}})`)
	cl.getter("orientation", func(goja.Value) goja.Value { return orient })
	return s
}

// ---------------------------------------------------------------------------
// Storage

type storageMap struct {
	c    *Context
	area *storageArea
	kind string
}

var storageMethods = map[string]bool{"getItem": true, "setItem": true, "removeItem": true, "clear": true, "key": true, "length": true}

func (s *storageMap) Get(key string) goja.Value {
	if storageMethods[key] {
		return nil
	}
	if v, ok := s.area.get(key); ok {
		return s.c.vm.ToValue(v)
	}
	return nil
}
func (s *storageMap) Set(key string, val goja.Value) bool {
	if storageMethods[key] {
		return false
	}
	s.c.storageSet(s, key, val.String())
	return true
}
func (s *storageMap) Has(key string) bool {
	_, ok := s.area.get(key)
	return ok && !storageMethods[key]
}
func (s *storageMap) Delete(key string) bool {
	s.c.storageRemove(s, key)
	return true
}
func (s *storageMap) Keys() []string { return s.area.list() }

func (c *Context) storageObject(area *storageArea, kind string) *goja.Object {
	sm := &storageMap{c: c, area: area, kind: kind}
	o := c.vm.NewDynamicObject(sm)
	_ = o.SetPrototype(c.classes["Storage"].proto)
	c.storages[o] = sm
	return o
}

func (c *Context) storageSet(s *storageMap, k, v string) {
	if storageQuotaExceeded(s.area, k, v) {
		c.throwDOM("QuotaExceededError", "Failed to execute 'setItem' on 'Storage': Setting the value of '"+k+"' exceeded the quota.")
	}
	old, had := s.area.get(k)
	s.area.set(k, v)
	if !had || old != v {
		c.storageEvent(s, k, old, had, &v)
	}
}

func (c *Context) storageRemove(s *storageMap, k string) {
	old, had := s.area.get(k)
	if !had {
		return
	}
	s.area.remove(k)
	c.storageEvent(s, k, old, had, nil)
}

// storageEvent notifies other pages sharing the area (same origin).
func (c *Context) storageEvent(s *storageMap, key, old string, had bool, nv *string) {
	if s.kind != "local" {
		return
	}
	for _, p := range c.page.b.Pages() {
		if p == c.page {
			continue
		}
		origin := c.origin()
		url := c.url.String()
		p.post(func() {
			oc := p.ctx
			if oc == nil || oc.disposed || oc.vm == nil || oc.origin() != origin {
				return
			}
			ev := oc.newEventObject("StorageEvent", "storage", false, false)
			oc.setEventField(ev, "key", key)
			if had {
				oc.setEventField(ev, "oldValue", old)
			}
			if nv != nil {
				oc.setEventField(ev, "newValue", *nv)
			}
			oc.setEventField(ev, "url", url)
			oc.dispatch(oc.window, ev)
		})
	}
}

func (c *Context) installStorage() {
	vm := c.vm
	cl := c.defineClass("Storage", nil, nil)
	get := func(this goja.Value) *storageMap {
		o, _ := this.(*goja.Object)
		if s := c.storages[o]; s != nil {
			return s
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(get(this).area.list())) })
	cl.method("getItem", func(call goja.FunctionCall) goja.Value {
		v, ok := get(call.This).area.get(argString(call, 0))
		return c.strOrNull(v, ok)
	})
	cl.method("setItem", func(call goja.FunctionCall) goja.Value {
		c.storageSet(get(call.This), argString(call, 0), argString(call, 1))
		return goja.Undefined()
	})
	cl.method("removeItem", func(call goja.FunctionCall) goja.Value {
		c.storageRemove(get(call.This), argString(call, 0))
		return goja.Undefined()
	})
	cl.method("clear", func(call goja.FunctionCall) goja.Value {
		get(call.This).area.clear()
		return goja.Undefined()
	})
	cl.method("key", func(call goja.FunctionCall) goja.Value {
		keys := get(call.This).area.list()
		i := int(call.Argument(0).ToInteger())
		if i < 0 || i >= len(keys) {
			return goja.Null()
		}
		return vm.ToValue(keys[i])
	})
}

// ---------------------------------------------------------------------------
// Console

func (c *Context) installConsole() {
	vm := c.vm
	console := vm.NewObject()
	counts := map[string]int{}
	timers := map[string]time.Time{}
	group := 0
	emit := func(level string, args []goja.Value) {
		text := c.formatConsole(args)
		if group > 0 {
			text = strings.Repeat("  ", group) + text
		}
		c.page.emit(ConsoleEvent{Context: c, Level: level, Args: args, Text: text, Time: time.Now()})
	}
	for _, lv := range []struct{ name, level string }{
		{"log", "log"}, {"info", "info"}, {"warn", "warning"}, {"error", "error"}, {"debug", "debug"},
		{"trace", "trace"}, {"dir", "dir"}, {"dirxml", "dirxml"}, {"table", "table"},
	} {
		lv := lv
		_ = console.Set(lv.name, func(call goja.FunctionCall) goja.Value {
			emit(lv.level, call.Arguments)
			return goja.Undefined()
		})
	}
	_ = console.Set("assert", func(call goja.FunctionCall) goja.Value {
		if !call.Argument(0).ToBoolean() {
			args := append([]goja.Value{vm.ToValue("Assertion failed:")}, call.Arguments[min(1, len(call.Arguments)):]...)
			emit("assert", args)
		}
		return goja.Undefined()
	})
	_ = console.Set("group", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			emit("startGroup", call.Arguments)
		}
		group++
		return goja.Undefined()
	})
	_ = console.Set("groupCollapsed", console.Get("group"))
	_ = console.Set("groupEnd", func(call goja.FunctionCall) goja.Value {
		if group > 0 {
			group--
		}
		return goja.Undefined()
	})
	_ = console.Set("clear", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	label := func(call goja.FunctionCall) string {
		if goja.IsUndefined(call.Argument(0)) {
			return "default"
		}
		return call.Argument(0).String()
	}
	_ = console.Set("count", func(call goja.FunctionCall) goja.Value {
		l := label(call)
		counts[l]++
		emit("count", []goja.Value{vm.ToValue(fmt.Sprintf("%s: %d", l, counts[l]))})
		return goja.Undefined()
	})
	_ = console.Set("countReset", func(call goja.FunctionCall) goja.Value { delete(counts, label(call)); return goja.Undefined() })
	_ = console.Set("time", func(call goja.FunctionCall) goja.Value { timers[label(call)] = time.Now(); return goja.Undefined() })
	timeLog := func(end bool) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			l := label(call)
			if t, ok := timers[l]; ok {
				emit("timeEnd", []goja.Value{vm.ToValue(fmt.Sprintf("%s: %.3f ms", l, float64(time.Since(t).Microseconds())/1000))})
				if end {
					delete(timers, l)
				}
			}
			return goja.Undefined()
		}
	}
	_ = console.Set("timeEnd", timeLog(true))
	_ = console.Set("timeLog", timeLog(false))
	_ = console.Set("timeStamp", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = console.Set("profile", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = console.Set("profileEnd", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = c.window.DefineDataProperty("console", console, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

// formatConsole renders console arguments roughly like browsers do.
func (c *Context) formatConsole(args []goja.Value) string {
	if len(args) == 0 {
		return ""
	}
	var parts []string
	start := 0
	if s, ok := args[0].Export().(string); ok && strings.Contains(s, "%") && len(args) > 1 {
		var sb strings.Builder
		ai := 1
		for i := 0; i < len(s); i++ {
			if s[i] == '%' && i+1 < len(s) {
				switch s[i+1] {
				case 's', 'd', 'i', 'f', 'o', 'O', 'c':
					if ai < len(args) {
						switch s[i+1] {
						case 'c':
						case 'd', 'i':
							sb.WriteString(strconv.FormatInt(args[ai].ToInteger(), 10))
						case 'f':
							sb.WriteString(formatNumber(args[ai].ToFloat()))
						default:
							sb.WriteString(c.FormatValue(args[ai], 1))
						}
						ai++
						i++
						continue
					}
				case '%':
					sb.WriteByte('%')
					i++
					continue
				}
			}
			sb.WriteByte(s[i])
		}
		parts = append(parts, sb.String())
		start = ai
	}
	for _, a := range args[start:] {
		if s, ok := a.Export().(string); ok && a.ExportType() != nil && a.ExportType().Kind() == 24 {
			parts = append(parts, s)
			continue
		}
		parts = append(parts, c.FormatValue(a, 2))
	}
	return strings.Join(parts, " ")
}

// FormatValue renders a value for logs (depth limits nesting).
func (c *Context) FormatValue(v goja.Value, depth int) string {
	switch {
	case v == nil || goja.IsUndefined(v):
		return "undefined"
	case goja.IsNull(v):
		return "null"
	}
	o, ok := v.(*goja.Object)
	if !ok {
		if s, ok := v.Export().(string); ok {
			if depth < 2 {
				return strconv.Quote(s)
			}
			return s
		}
		return v.String()
	}
	if n := c.nodes[o]; n != nil {
		switch n.Type {
		case html.ElementNode:
			s := "<" + n.Data
			if id := attr(n, "id"); id != "" {
				s += ` id="` + id + `"`
			}
			if cl := attr(n, "class"); cl != "" {
				s += ` class="` + cl + `"`
			}
			return s + ">"
		case html.TextNode:
			return "#text " + strconv.Quote(n.Data)
		}
		return nodeName(n)
	}
	if _, isFn := goja.AssertFunction(o); isFn {
		name := o.Get("name")
		if name != nil && name.String() != "" {
			return "ƒ " + name.String() + "()"
		}
		return "ƒ ()"
	}
	if o.ClassName() == "Error" {
		if st := o.Get("stack"); st != nil && !goja.IsUndefined(st) {
			return st.String()
		}
		return o.String()
	}
	if depth <= 0 {
		if o.ClassName() == "Array" {
			return "[...]"
		}
		return "{...}"
	}
	if o.ClassName() == "Array" {
		l := int(o.Get("length").ToInteger())
		items := make([]string, 0, min(l, 100))
		for i := 0; i < l && i < 100; i++ {
			items = append(items, c.FormatValue(o.Get(strconv.Itoa(i)), depth-1))
		}
		if l > 100 {
			items = append(items, fmt.Sprintf("... %d more", l-100))
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	switch o.ClassName() {
	case "Date", "RegExp", "Promise", "Map", "Set":
		return o.String()
	}
	keys := o.Keys()
	items := make([]string, 0, len(keys))
	for i, k := range keys {
		if i >= 50 {
			items = append(items, "...")
			break
		}
		items = append(items, k+": "+c.FormatValue(o.Get(k), depth-1))
	}
	return "{" + strings.Join(items, ", ") + "}"
}

// ---------------------------------------------------------------------------
// Performance, matchMedia

func (c *Context) installPerformance() {
	vm := c.vm
	et := c.classes["EventTarget"]
	cl := c.defineClass("Performance", et, nil)
	perf := cl.instance()
	origin := float64(c.timeOrigin.UnixMicro()) / 1000
	cl.method("now", func(goja.FunctionCall) goja.Value { return vm.ToValue(c.now()) })
	cl.getter("timeOrigin", func(goja.Value) goja.Value { return vm.ToValue(origin) })
	cl.method("toJSON", func(goja.FunctionCall) goja.Value {
		o := vm.NewObject()
		_ = o.Set("timeOrigin", origin)
		return o
	})
	_ = c.window.DefineDataProperty("performance", perf, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	c.performance = perf
}

func (c *Context) mediaQueryList(q string) goja.Value {
	vm := c.vm
	matches := c.evalMediaQuery(q)
	o := vm.NewObject()
	_ = o.Set("media", q)
	_ = o.Set("matches", matches)
	_ = o.Set("onchange", goja.Null())
	noop := func(goja.FunctionCall) goja.Value { return goja.Undefined() }
	for _, m := range []string{"addListener", "removeListener", "addEventListener", "removeEventListener"} {
		_ = o.Set(m, noop)
	}
	_ = o.Set("dispatchEvent", func(goja.FunctionCall) goja.Value { return vm.ToValue(true) })
	return o
}

// evalMediaQuery evaluates simple media queries against the viewport.
func (c *Context) evalMediaQuery(q string) bool {
	vw, vh := c.viewport()
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || q == "all" || q == "screen" {
		return true
	}
	for _, alt := range strings.Split(q, ",") {
		ok := true
		for _, part := range strings.Split(alt, " and ") {
			part = strings.TrimSpace(part)
			neg := false
			if strings.HasPrefix(part, "not ") {
				neg = true
				part = strings.TrimSpace(part[4:])
			}
			part = strings.TrimPrefix(part, "only ")
			res := true
			switch {
			case part == "screen" || part == "all":
			case part == "print" || part == "speech":
				res = false
			case strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")"):
				res = mediaFeature(strings.Trim(part, "()"), vw, vh)
			}
			if neg {
				res = !res
			}
			ok = ok && res
		}
		if ok {
			return true
		}
	}
	return false
}

func mediaFeature(f string, vw, vh float64) bool {
	name, val, _ := strings.Cut(f, ":")
	name, val = strings.TrimSpace(name), strings.TrimSpace(val)
	px := func(s string) float64 {
		s = strings.TrimSpace(s)
		mult := 1.0
		switch {
		case strings.HasSuffix(s, "px"):
			s = strings.TrimSuffix(s, "px")
		case strings.HasSuffix(s, "em"), strings.HasSuffix(s, "rem"):
			s = strings.TrimSuffix(strings.TrimSuffix(s, "rem"), "em")
			mult = 16
		}
		v, _ := strconv.ParseFloat(s, 64)
		return v * mult
	}
	switch name {
	case "min-width":
		return vw >= px(val)
	case "max-width":
		return vw <= px(val)
	case "min-height":
		return vh >= px(val)
	case "max-height":
		return vh <= px(val)
	case "width":
		return vw == px(val)
	case "orientation":
		if vw >= vh {
			return val == "landscape"
		}
		return val == "portrait"
	case "prefers-color-scheme":
		return val == "light"
	case "prefers-reduced-motion":
		return val == "no-preference"
	case "hover", "any-hover":
		return val == "hover" || val == ""
	case "pointer", "any-pointer":
		return val == "fine" || val == ""
	case "display-mode":
		return val == "browser"
	case "color":
		return true
	case "forced-colors":
		return val == "none"
	case "prefers-contrast":
		return val == "no-preference"
	}
	return false
}

// ---------------------------------------------------------------------------
// Cookies

func (c *Context) getCookie() string {
	jar := c.page.b.client.Jar
	if jar == nil || (c.url.Scheme != "http" && c.url.Scheme != "https") {
		return ""
	}
	var parts []string
	for _, ck := range jar.Cookies(c.url) {
		if c.page.b.isHTTPOnly(c.url, ck.Name) {
			continue
		}
		parts = append(parts, ck.Name+"="+ck.Value)
	}
	return strings.Join(parts, "; ")
}

func (c *Context) setCookie(s string) {
	jar := c.page.b.client.Jar
	if jar == nil || (c.url.Scheme != "http" && c.url.Scheme != "https") {
		return
	}
	// Whitespace around the name and the value is not part of them.
	if first, rest, ok := strings.Cut(s, ";"); true {
		if name, val, hasEq := strings.Cut(first, "="); hasEq {
			first = strings.TrimSpace(name) + "=" + strings.TrimSpace(val)
		}
		if ok {
			s = first + ";" + rest
		} else {
			s = first
		}
	}
	resp := http.Response{Header: http.Header{"Set-Cookie": {s}}}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		// Nameless cookies ("value" or "=value") are valid for document.cookie:
		// parse their attributes (Max-Age=0 deletes them) under a placeholder name.
		first, rest, hasRest := strings.Cut(s, ";")
		v := strings.TrimSpace(first)
		if strings.HasPrefix(v, "=") || !strings.Contains(v, "=") {
			v = strings.TrimSpace(strings.TrimPrefix(v, "="))
			if hasRest {
				rest = ";" + rest
			}
			r := http.Response{Header: http.Header{"Set-Cookie": {"x=" + v + rest}}}
			if cs := r.Cookies(); len(cs) == 1 && (v != "" || cs[0].MaxAge < 0 || (!cs[0].Expires.IsZero() && cs[0].Expires.Before(time.Now()))) {
				cs[0].Name = ""
				cookies = cs
			}
		}
	}
	var keep []*http.Cookie
	for _, ck := range cookies {
		if ck.HttpOnly {
			continue
		}
		keep = append(keep, ck)
	}
	jar.SetCookies(c.url, keep)
}

// ---------------------------------------------------------------------------

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

var _ = url.Parse
