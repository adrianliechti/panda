package browser

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// listener is an event listener; handler marks the slot of the target's
// event handler (onX) for the type, which runs in registration order.
type listener struct {
	typ     string
	fn      goja.Value
	capture bool
	once    bool
	passive bool
	removed bool
	handler bool
}

// evPathEntry is a struct of an event's path (DOM "append to an event path").
type evPathEntry struct {
	item          *goja.Object // invocation target
	shadowTarget  *goja.Object // shadow-adjusted target, nil if none
	relatedTarget goja.Value
	inShadow      bool // invocation-target-in-shadow-tree
	rootOfClosed  bool // root-of-closed-tree
	slotInClosed  bool // slot-in-closed-tree
}

type eventState struct {
	typ              string
	bubbles          bool
	cancelable       bool
	composed         bool
	defaultPrevented bool
	stopProp         bool
	stopImmediate    bool
	target           goja.Value
	currentTarget    goja.Value
	relatedTarget    goja.Value // retargeted relatedTarget while dispatching
	phase            int
	trusted          bool
	timeStamp        float64
	dispatching      bool
	initialized      bool
	passiveListener  bool
	path             []evPathEntry
	fields           map[string]goja.Value
	class            string
	targetRanges     []goja.Value // InputEvent
}

// eventRealm is the per-realm state of the event bindings.
type eventRealm struct {
	isTrusted goja.Value // the shared [LegacyUnforgeable] isTrusted getter
	// windowAttr is the body/frameset element whose on* content attribute
	// last set a Window event handler (Window-reflecting body handlers).
	windowAttr map[string]*html.Node
	touch      *touchRealm // events_ui.go
	// outstanding holds the rejected promises reported unhandled (HTML
	// "outstanding rejected promises weak set").
	outstanding map[*goja.Promise]bool
	requireNew  goja.Callable
	stackHelper goja.Callable
	// pointerCapture is the mouse pointer's pending capture target override.
	pointerCapture *html.Node
}

// eventField describes an attribute of an event interface. conv is the
// WebIDL type of the matching init dictionary member (0: the attribute has
// no init member): b boolean, d double, u unrestricted double, f float,
// l long, L unsigned long, Q unsigned long long, s short, S unsigned short,
// t DOMString, T DOMString?, a any, o object/interface (nullable).
type eventField struct {
	name   string
	conv   byte
	def    any
	hidden bool // an init member without an attribute
}

type eventClassDef struct {
	name, parent string
	fields       []eventField
}

// undefinedDefault marks a field whose default is undefined.
type undefinedDefault struct{}

var modifierFields = []eventField{{"ctrlKey", 'b', false, false}, {"shiftKey", 'b', false, false},
	{"altKey", 'b', false, false}, {"metaKey", 'b', false, false},
	{"modifierAltGraph", 'b', false, true}, {"modifierCapsLock", 'b', false, true}, {"modifierFn", 'b', false, true},
	{"modifierFnLock", 'b', false, true}, {"modifierHyper", 'b', false, true}, {"modifierNumLock", 'b', false, true},
	{"modifierScrollLock", 'b', false, true}, {"modifierSuper", 'b', false, true}, {"modifierSymbol", 'b', false, true},
	{"modifierSymbolLock", 'b', false, true}}

func fld(name string, conv byte, def any) eventField {
	return eventField{name: name, conv: conv, def: def}
}

var mouseCoordFields = []string{"screenX", "screenY", "clientX", "clientY", "pageX", "pageY", "x", "y",
	"offsetX", "offsetY", "layerX", "layerY"}

var eventClassDefs = []eventClassDef{
	{"CustomEvent", "Event", []eventField{fld("detail", 'a', nil)}},
	{"UIEvent", "Event", []eventField{fld("view", 'o', nil), fld("detail", 'l', 0), fld("which", 'L', 0)}},
	{"MouseEvent", "UIEvent", append([]eventField{fld("screenX", 'd', 0), fld("screenY", 'd', 0),
		fld("clientX", 'd', 0), fld("clientY", 'd', 0), fld("button", 's', 0), fld("buttons", 'S', 0),
		fld("relatedTarget", 'o', nil), fld("movementX", 'd', 0), fld("movementY", 'd', 0),
		fld("pageX", 0, 0), fld("pageY", 0, 0), fld("x", 0, 0), fld("y", 0, 0), fld("offsetX", 0, 0), fld("offsetY", 0, 0),
		fld("layerX", 0, 0), fld("layerY", 0, 0)}, modifierFields...)},
	{"PointerEvent", "MouseEvent", []eventField{fld("pointerId", 'l', 0), fld("width", 'd', 1), fld("height", 'd', 1),
		fld("pressure", 'f', 0), fld("tangentialPressure", 'f', 0), fld("tiltX", 'l', 0), fld("tiltY", 'l', 0),
		fld("twist", 'l', 0), fld("altitudeAngle", 'd', math.Pi/2), fld("azimuthAngle", 'd', 0),
		fld("pointerType", 't', ""), fld("isPrimary", 'b', false), fld("persistentDeviceId", 'l', 0)}},
	{"WheelEvent", "MouseEvent", []eventField{fld("deltaX", 'd', 0), fld("deltaY", 'd', 0), fld("deltaZ", 'd', 0),
		fld("deltaMode", 'L', 0)}},
	{"DragEvent", "MouseEvent", []eventField{fld("dataTransfer", 'o', nil)}},
	{"KeyboardEvent", "UIEvent", append([]eventField{fld("key", 't', ""), fld("code", 't', ""), fld("location", 'L', 0),
		fld("repeat", 'b', false), fld("isComposing", 'b', false), fld("charCode", 'L', 0), fld("keyCode", 'L', 0)},
		modifierFields...)},
	{"FocusEvent", "UIEvent", []eventField{fld("relatedTarget", 'o', nil)}},
	{"InputEvent", "UIEvent", []eventField{fld("data", 'T', nil), fld("inputType", 't', ""), fld("isComposing", 'b', false),
		fld("dataTransfer", 'o', nil)}},
	{"CompositionEvent", "UIEvent", []eventField{fld("data", 't', "")}},
	{"TextEvent", "UIEvent", []eventField{fld("data", 0, "")}},
	{"TouchEvent", "UIEvent", modifierFields},
	{"ErrorEvent", "Event", []eventField{fld("message", 't', ""), fld("filename", 't', ""), fld("lineno", 'L', 0),
		fld("colno", 'L', 0), fld("error", 'a', nil)}},
	{"PopStateEvent", "Event", []eventField{fld("state", 'a', nil), fld("hasUAVisualTransition", 'b', false)}},
	{"HashChangeEvent", "Event", []eventField{fld("oldURL", 't', ""), fld("newURL", 't', "")}},
	{"MessageEvent", "Event", []eventField{fld("data", 'a', nil), fld("origin", 't', ""), fld("lastEventId", 't', ""),
		fld("source", 'o', nil), fld("ports", 0, nil)}},
	{"ProgressEvent", "Event", []eventField{fld("lengthComputable", 'b', false), fld("loaded", 'Q', 0), fld("total", 'Q', 0)}},
	{"PageTransitionEvent", "Event", []eventField{fld("persisted", 'b', false)}},
	{"PromiseRejectionEvent", "Event", []eventField{fld("promise", 'o', nil), fld("reason", 'a', undefinedDefault{})}},
	{"SubmitEvent", "Event", []eventField{fld("submitter", 'o', nil)}},
	{"StorageEvent", "Event", []eventField{fld("key", 'T', nil), fld("oldValue", 'T', nil), fld("newValue", 'T', nil),
		fld("url", 't', ""), fld("storageArea", 'o', nil)}},
	{"CloseEvent", "Event", []eventField{fld("wasClean", 'b', false), fld("code", 'S', 0), fld("reason", 't', "")}},
	{"ToggleEvent", "Event", []eventField{fld("oldState", 't', ""), fld("newState", 't', "")}},
	{"AnimationEvent", "Event", []eventField{fld("animationName", 't', ""), fld("elapsedTime", 'd', 0), fld("pseudoElement", 't', "")}},
	{"TransitionEvent", "Event", []eventField{fld("propertyName", 't', ""), fld("elapsedTime", 'd', 0), fld("pseudoElement", 't', "")}},
	{"ClipboardEvent", "Event", []eventField{fld("clipboardData", 'o', nil)}},
	{"BeforeUnloadEvent", "Event", nil},
	{"SecurityPolicyViolationEvent", "Event", []eventField{fld("documentURI", 't', ""), fld("referrer", 't', ""),
		fld("blockedURI", 't', ""), fld("violatedDirective", 't', ""), fld("effectiveDirective", 't', ""),
		fld("originalPolicy", 't', ""), fld("sourceFile", 't', ""), fld("sample", 't', ""), fld("disposition", 't', "enforce"),
		fld("statusCode", 'S', 0), fld("lineNumber", 'L', 0), fld("columnNumber", 'L', 0)}},
}

var eventFieldsByClass = map[string][]eventField{}
var eventClassParent = map[string]string{}

func init() {
	for _, d := range eventClassDefs {
		eventFieldsByClass[d.name] = d.fields
		eventClassParent[d.name] = d.parent
	}
}

// eventIsA reports whether event class cl is ancestor or inherits from it.
func eventIsA(cl, ancestor string) bool {
	for ; cl != ""; cl = eventClassParent[cl] {
		if cl == ancestor {
			return true
		}
	}
	return false
}

// eventInterfaces is document.createEvent's table (DOM §4.5).
var eventInterfaces = map[string]string{
	"beforeunloadevent": "BeforeUnloadEvent", "compositionevent": "CompositionEvent", "customevent": "CustomEvent",
	"dragevent": "DragEvent", "event": "Event", "events": "Event", "focusevent": "FocusEvent",
	"hashchangeevent": "HashChangeEvent", "htmlevents": "Event", "keyboardevent": "KeyboardEvent",
	"messageevent": "MessageEvent", "mouseevent": "MouseEvent", "mouseevents": "MouseEvent",
	"storageevent": "StorageEvent", "svgevents": "Event", "textevent": "TextEvent", "touchevent": "TouchEvent",
	"uievent": "UIEvent", "uievents": "UIEvent",
}

// createEvent implements document.createEvent(interface).
func (c *Context) createEvent(iface string) goja.Value {
	class := eventInterfaces[strings.ToLower(iface)]
	if class == "" || c.classes[class] == nil {
		c.throwDOM("NotSupportedError", "The provided event type ('"+iface+"') is invalid.")
	}
	ev := c.newEventObject(class, "", false, false)
	es := c.events[ev]
	es.initialized = false
	es.trusted = false
	return ev
}

func (c *Context) eventState(this goja.Value) *eventState {
	if o, ok := this.(*goja.Object); ok {
		if es := c.events[o]; es != nil {
			return es
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) installEventClasses() {
	vm := c.vm
	c.evr = &eventRealm{windowAttr: map[string]*html.Node{}}
	et := c.defineClass("EventTarget", nil, func(call goja.ConstructorCall) *goja.Object { return nil })
	c.requireNew(et)
	et.method("addEventListener", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			c.throwType("Failed to execute 'addEventListener' on 'EventTarget': 2 arguments required, but only %d present.", len(call.Arguments))
		}
		c.addEventListener(c.targetOf(call.This), call.Argument(0), call.Argument(1), call.Argument(2))
		return goja.Undefined()
	})
	et.method("removeEventListener", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			c.throwType("Failed to execute 'removeEventListener' on 'EventTarget': 2 arguments required, but only %d present.", len(call.Arguments))
		}
		c.removeEventListener(c.targetOf(call.This), argString(call, 0), call.Argument(1), call.Argument(2))
		return goja.Undefined()
	})
	et.method("dispatchEvent", func(call goja.FunctionCall) goja.Value {
		ev, ok := call.Argument(0).(*goja.Object)
		if ok && c.events[ev] == nil {
			if v, handled := c.dispatchForeignEvent(c.targetOf(call.This), ev); handled { // frames.go
				return v
			}
		}
		if !ok || c.events[ev] == nil {
			c.throwType("Failed to execute 'dispatchEvent' on 'EventTarget': parameter 1 is not of type 'Event'.")
		}
		es := c.events[ev]
		if es.dispatching || !es.initialized {
			c.throwDOM("InvalidStateError", "The event is already being dispatched or not initialized.")
		}
		es.trusted = false
		return vm.ToValue(c.dispatch(c.targetOf(call.This), ev))
	})

	evc := c.defineClass("Event", nil, func(call goja.ConstructorCall) *goja.Object {
		c.constructEvent(call, "Event")
		return nil
	})
	c.requireNew(evc)
	for i, name := range []string{"NONE", "CAPTURING_PHASE", "AT_TARGET", "BUBBLING_PHASE"} {
		evc.constant(name, i)
	}
	st := c.eventState
	c.evr.isTrusted = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if v, ok := c.forwardGet(call.This, "isTrusted"); ok {
			return v
		}
		return vm.ToValue(st(call.This).trusted)
	})
	_ = c.evr.isTrusted.(*goja.Object).DefineDataProperty("name", vm.ToValue("get isTrusted"), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	evc.getter("type", func(this goja.Value) goja.Value { return vm.ToValue(st(this).typ) })
	evc.getter("target", func(this goja.Value) goja.Value { return nilToNull(st(this).target) })
	evc.getter("srcElement", func(this goja.Value) goja.Value { return nilToNull(st(this).target) })
	evc.getter("currentTarget", func(this goja.Value) goja.Value { return nilToNull(st(this).currentTarget) })
	evc.getter("eventPhase", func(this goja.Value) goja.Value { return vm.ToValue(st(this).phase) })
	evc.getter("bubbles", func(this goja.Value) goja.Value { return vm.ToValue(st(this).bubbles) })
	evc.getter("cancelable", func(this goja.Value) goja.Value { return vm.ToValue(st(this).cancelable) })
	evc.getter("composed", func(this goja.Value) goja.Value { return vm.ToValue(st(this).composed) })
	evc.getter("timeStamp", func(this goja.Value) goja.Value { return vm.ToValue(st(this).timeStamp) })
	evc.getter("defaultPrevented", func(this goja.Value) goja.Value { return vm.ToValue(st(this).defaultPrevented) })
	evc.accessor("returnValue", func(this goja.Value) goja.Value { return vm.ToValue(!st(this).defaultPrevented) },
		func(this goja.Value, v goja.Value) {
			if es := st(this); !v.ToBoolean() && es.cancelable && !es.passiveListener {
				es.defaultPrevented = true
			}
		})
	evc.accessor("cancelBubble", func(this goja.Value) goja.Value { return vm.ToValue(st(this).stopProp) },
		func(this goja.Value, v goja.Value) {
			if v.ToBoolean() {
				st(this).stopProp = true
			}
		})
	evc.method("preventDefault", func(call goja.FunctionCall) goja.Value {
		if es := st(call.This); es.cancelable && !es.passiveListener {
			es.defaultPrevented = true
		}
		return goja.Undefined()
	})
	evc.method("stopPropagation", func(call goja.FunctionCall) goja.Value {
		st(call.This).stopProp = true
		return goja.Undefined()
	})
	evc.method("stopImmediatePropagation", func(call goja.FunctionCall) goja.Value {
		es := st(call.This)
		es.stopProp = true
		es.stopImmediate = true
		return goja.Undefined()
	})
	evc.method("composedPath", func(call goja.FunctionCall) goja.Value {
		return c.array(c.composedPath(st(call.This)))
	})
	evc.method("initEvent", func(call goja.FunctionCall) goja.Value {
		c.initEventArgs(call, "initEvent", "Event")
		return goja.Undefined()
	})

	for _, d := range eventClassDefs {
		d := d
		parent := c.classes[d.parent]
		ctor := func(call goja.ConstructorCall) *goja.Object {
			c.constructEvent(call, d.name)
			return nil
		}
		if d.name == "TextEvent" {
			ctor = nil // no constructor
		}
		cl := c.defineClass(d.name, parent, ctor)
		if ctor != nil {
			c.requireNew(cl)
		}
		for _, f := range d.fields {
			if f.hidden || f.name == "which" {
				continue
			}
			name := f.name
			floor := d.name == "MouseEvent" && isMouseCoord(name)
			isRelated := name == "relatedTarget"
			cl.getter(name, func(this goja.Value) goja.Value {
				es := st(this)
				if isRelated && es.dispatching && es.relatedTarget != nil {
					return es.relatedTarget
				}
				v, ok := es.fields[name]
				if !ok || v == nil {
					return goja.Null()
				}
				if floor && es.class != "PointerEvent" {
					// Chrome floors MouseEvent coordinates (PointerEvent
					// keeps the fractions).
					return vm.ToValue(math.Floor(v.ToFloat()))
				}
				return v
			})
		}
		switch d.name {
		case "UIEvent":
			cl.getter("which", func(this goja.Value) goja.Value {
				es := st(this)
				switch {
				case eventIsA(es.class, "MouseEvent"):
					return vm.ToValue(toInt32(nilToNull(es.fields["button"])) + 1)
				case eventIsA(es.class, "KeyboardEvent"):
					return nilToNull(es.fields["keyCode"])
				}
				return nilToNull(es.fields["which"])
			})
		case "MouseEvent", "KeyboardEvent", "TouchEvent":
			cl.method("getModifierState", func(call goja.FunctionCall) goja.Value {
				return vm.ToValue(c.modifierState(st(call.This), argString(call, 0)))
			})
			if d.name == "KeyboardEvent" {
				for i, n := range []string{"DOM_KEY_LOCATION_STANDARD", "DOM_KEY_LOCATION_LEFT", "DOM_KEY_LOCATION_RIGHT", "DOM_KEY_LOCATION_NUMPAD"} {
					cl.constant(n, i)
				}
			}
		case "CustomEvent":
			cl.method("initCustomEvent", func(call goja.FunctionCall) goja.Value {
				if es := c.initEventArgs(call, "initCustomEvent", "CustomEvent"); es != nil {
					es.fields["detail"] = nilToNull(call.Argument(3))
				}
				return goja.Undefined()
			})
		case "WheelEvent":
			for i, n := range []string{"DOM_DELTA_PIXEL", "DOM_DELTA_LINE", "DOM_DELTA_PAGE"} {
				cl.constant(n, i)
			}
		case "BeforeUnloadEvent":
			cl.accessor("returnValue", func(this goja.Value) goja.Value {
				v := st(this).fields["returnValue"]
				if v == nil {
					return vm.ToValue("")
				}
				return v
			}, func(this goja.Value, v goja.Value) {
				es := st(this)
				es.fields["returnValue"] = vm.ToValue(v.String())
			})
		}
	}
	c.installLegacyEventInits()
	c.installEventExtras() // events_ui.go
}

func isMouseCoord(name string) bool {
	for _, n := range mouseCoordFields {
		if n == name {
			return true
		}
	}
	return false
}

// modifierState implements getModifierState(keyArg).
func (c *Context) modifierState(es *eventState, key string) bool {
	b := func(k string) bool { v := es.fields[k]; return v != nil && v.ToBoolean() }
	switch key {
	case "Control":
		return b("ctrlKey")
	case "Shift":
		return b("shiftKey")
	case "Alt":
		return b("altKey")
	case "Meta":
		return b("metaKey")
	case "Accel":
		return b("ctrlKey") || b("metaKey")
	case "AltGraph", "CapsLock", "Fn", "FnLock", "Hyper", "NumLock", "ScrollLock", "Super", "Symbol", "SymbolLock":
		return b("modifier" + key)
	}
	return false
}

// initEventArgs runs the common part of the legacy init*Event methods: it
// requires the type argument and (unless dispatching) re-initializes the
// event. It returns nil when the call must not change anything.
func (c *Context) initEventArgs(call goja.FunctionCall, method, iface string) *eventState {
	es := c.eventState(call.This)
	if len(call.Arguments) < 1 {
		c.throwType("Failed to execute '%s' on '%s': 1 argument required, but only 0 present.", method, iface)
	}
	if es.dispatching {
		return nil
	}
	es.typ = argString(call, 0)
	es.bubbles = call.Argument(1).ToBoolean()
	es.cancelable = call.Argument(2).ToBoolean()
	es.initialized = true
	es.defaultPrevented, es.stopProp, es.stopImmediate = false, false, false
	es.trusted = false
	es.target = nil
	return es
}

// installLegacyEventInits defines the init*Event methods of the UI Events
// legacy interfaces; omitted optional arguments take their IDL defaults.
func (c *Context) installLegacyEventInits() {
	vm := c.vm
	opt := func(call goja.FunctionCall, i int, def goja.Value) goja.Value {
		if v := call.Argument(i); !goja.IsUndefined(v) {
			return v
		}
		return def
	}
	boolArg := func(call goja.FunctionCall, i int) goja.Value { return vm.ToValue(call.Argument(i).ToBoolean()) }
	strArg := func(call goja.FunctionCall, i int, def string) goja.Value {
		if v := call.Argument(i); !goja.IsUndefined(v) {
			return vm.ToValue(v.String())
		}
		return vm.ToValue(def)
	}
	view := func(call goja.FunctionCall, i int) goja.Value { return nilToNull(opt(call, i, goja.Null())) }
	c.classes["UIEvent"].method("initUIEvent", func(call goja.FunctionCall) goja.Value {
		if es := c.initEventArgs(call, "initUIEvent", "UIEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["detail"] = vm.ToValue(toInt32(call.Argument(4)))
		}
		return goja.Undefined()
	})
	c.classes["MouseEvent"].method("initMouseEvent", func(call goja.FunctionCall) goja.Value {
		es := c.initEventArgs(call, "initMouseEvent", "MouseEvent")
		if es == nil {
			return goja.Undefined()
		}
		es.fields["view"] = view(call, 3)
		es.fields["detail"] = vm.ToValue(toInt32(call.Argument(4)))
		for i, n := range []string{"screenX", "screenY", "clientX", "clientY"} {
			es.fields[n] = vm.ToValue(toInt32(call.Argument(5 + i)))
		}
		for i, n := range []string{"ctrlKey", "altKey", "shiftKey", "metaKey"} {
			es.fields[n] = boolArg(call, 9+i)
		}
		es.fields["button"] = vm.ToValue(int16(toInt32(call.Argument(13))))
		es.fields["relatedTarget"] = nilToNull(opt(call, 14, goja.Null()))
		c.deriveMouseCoords(es)
		return goja.Undefined()
	})
	c.classes["KeyboardEvent"].method("initKeyboardEvent", func(call goja.FunctionCall) goja.Value {
		es := c.initEventArgs(call, "initKeyboardEvent", "KeyboardEvent")
		if es == nil {
			return goja.Undefined()
		}
		es.fields["view"] = view(call, 3)
		es.fields["key"] = strArg(call, 4, "")
		es.fields["location"] = vm.ToValue(toUint32(call.Argument(5)))
		for i, n := range []string{"ctrlKey", "altKey", "shiftKey", "metaKey"} {
			es.fields[n] = boolArg(call, 6+i)
		}
		return goja.Undefined()
	})
	c.classes["CompositionEvent"].method("initCompositionEvent", func(call goja.FunctionCall) goja.Value {
		if es := c.initEventArgs(call, "initCompositionEvent", "CompositionEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["data"] = strArg(call, 4, "")
		}
		return goja.Undefined()
	})
	c.classes["TextEvent"].method("initTextEvent", func(call goja.FunctionCall) goja.Value {
		if es := c.initEventArgs(call, "initTextEvent", "TextEvent"); es != nil {
			es.fields["view"] = view(call, 3)
			es.fields["data"] = strArg(call, 4, "undefined")
		}
		return goja.Undefined()
	})
	c.classes["MessageEvent"].method("initMessageEvent", func(call goja.FunctionCall) goja.Value {
		es := c.initEventArgs(call, "initMessageEvent", "MessageEvent")
		if es == nil {
			return goja.Undefined()
		}
		es.fields["data"] = nilToNull(opt(call, 3, goja.Null()))
		es.fields["origin"] = strArg(call, 4, "")
		es.fields["lastEventId"] = strArg(call, 5, "")
		es.fields["source"] = nilToNull(opt(call, 6, goja.Null()))
		es.fields["ports"] = c.frozenArray(c.sequenceArg(opt(call, 7, goja.Undefined()), "initMessageEvent", "MessageEvent"))
		return goja.Undefined()
	})
	c.classes["StorageEvent"].method("initStorageEvent", func(call goja.FunctionCall) goja.Value {
		es := c.initEventArgs(call, "initStorageEvent", "StorageEvent")
		if es == nil {
			return goja.Undefined()
		}
		nstr := func(i int) goja.Value {
			v := call.Argument(i)
			if isNullish(v) {
				return goja.Null()
			}
			return vm.ToValue(v.String())
		}
		es.fields["key"] = nstr(3)
		es.fields["oldValue"] = nstr(4)
		es.fields["newValue"] = nstr(5)
		es.fields["url"] = strArg(call, 6, "")
		es.fields["storageArea"] = nilToNull(opt(call, 7, goja.Null()))
		return goja.Undefined()
	})
}

func nilToNull(v goja.Value) goja.Value {
	if v == nil {
		return goja.Null()
	}
	return v
}

func (c *Context) eventDefaults(class string) map[string]goja.Value {
	fields := map[string]goja.Value{}
	var chain []string
	for cl := class; cl != "" && cl != "Event"; cl = eventClassParent[cl] {
		chain = append(chain, cl)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, f := range eventFieldsByClass[chain[i]] {
			switch d := f.def.(type) {
			case nil:
				fields[f.name] = goja.Null()
			case undefinedDefault:
				fields[f.name] = goja.Undefined()
			default:
				fields[f.name] = c.vm.ToValue(d)
			}
		}
	}
	if eventIsA(class, "MessageEvent") {
		fields["ports"] = c.frozenArray(nil)
	}
	return fields
}

// convertEventMember converts an init dictionary member to its IDL type.
func (c *Context) convertEventMember(class string, f eventField, v goja.Value) goja.Value {
	vm := c.vm
	finite := func() float64 {
		x := v.ToFloat()
		if math.IsNaN(x) || math.IsInf(x, 0) {
			c.throwType("Failed to construct '%s': The provided double value is non-finite.", class)
		}
		return x
	}
	switch f.conv {
	case 'b':
		return vm.ToValue(v.ToBoolean())
	case 'd':
		return vm.ToValue(finite())
	case 'u':
		return vm.ToValue(v.ToFloat())
	case 'f':
		return vm.ToValue(float64(float32(finite())))
	case 'l':
		return vm.ToValue(toInt32(v))
	case 'L':
		return vm.ToValue(toUint32(v))
	case 'Q':
		x := v.ToFloat()
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return vm.ToValue(0)
		}
		x = math.Trunc(x)
		if x < 0 {
			x = math.Mod(x, 18446744073709551616) + 18446744073709551616
		}
		return vm.ToValue(x)
	case 's':
		return vm.ToValue(int16(toInt32(v)))
	case 'S':
		return vm.ToValue(uint16(toUint32(v)))
	case 't':
		return vm.ToValue(v.String())
	case 'T':
		if goja.IsNull(v) {
			return goja.Null()
		}
		return vm.ToValue(v.String())
	case 'o':
		if goja.IsNull(v) {
			return goja.Null()
		}
		if _, ok := v.(*goja.Object); !ok {
			c.throwType("Failed to construct '%s': member %s is not of the expected type.", class, f.name)
		}
	}
	return v
}

func (c *Context) constructEvent(call goja.ConstructorCall, class string) {
	if len(call.Arguments) == 0 {
		c.throwType("Failed to construct '%s': 1 argument required, but only 0 present.", class)
	}
	es := &eventState{typ: argString(goja.FunctionCall{Arguments: call.Arguments}, 0), initialized: true, class: class}
	es.timeStamp = c.now()
	es.fields = c.eventDefaults(class)
	var init *goja.Object
	if iv := call.Argument(1); !isNullish(iv) {
		o, ok := iv.(*goja.Object)
		if !ok {
			c.throwType("Failed to construct '%s': The provided value is not of type '%sInit'.", class, class)
		}
		init = o
	}
	get := func(k string) goja.Value {
		if init == nil {
			return nil
		}
		v := init.Get(k)
		if v == nil || goja.IsUndefined(v) {
			return nil
		}
		return v
	}
	if v := get("bubbles"); v != nil {
		es.bubbles = v.ToBoolean()
	}
	if v := get("cancelable"); v != nil {
		es.cancelable = v.ToBoolean()
	}
	if v := get("composed"); v != nil {
		es.composed = v.ToBoolean()
	}
	// Dictionary members are read base dictionary first, each in
	// lexicographic order.
	var chain []string
	for cl := class; cl != "" && cl != "Event"; cl = eventClassParent[cl] {
		chain = append(chain, cl)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		fs := append([]eventField(nil), eventFieldsByClass[chain[i]]...)
		sort.SliceStable(fs, func(a, b int) bool { return fs[a].name < fs[b].name })
		for _, f := range fs {
			if f.conv == 0 {
				continue
			}
			if v := get(f.name); v != nil {
				es.fields[f.name] = c.convertEventMember(class, f, v)
			}
		}
	}
	c.constructEventExtras(class, es, init, get) // events_ui.go
	c.events[call.This] = es
	c.defineIsTrusted(call.This)
}

// defineIsTrusted gives an event object its [LegacyUnforgeable] isTrusted.
func (c *Context) defineIsTrusted(o *goja.Object) {
	if c.evr != nil && c.evr.isTrusted != nil {
		_ = o.DefineAccessorProperty("isTrusted", c.evr.isTrusted, nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
}

// deriveMouseCoords sets the MouseEvent attributes computed from the client
// coordinates (no scrolling, no target box yet).
func (c *Context) deriveMouseCoords(es *eventState) {
	x, y := nilToNull(es.fields["clientX"]), nilToNull(es.fields["clientY"])
	for _, k := range []string{"x", "pageX", "offsetX", "layerX"} {
		es.fields[k] = x
	}
	for _, k := range []string{"y", "pageY", "offsetY", "layerY"} {
		es.fields[k] = y
	}
}

func (c *Context) now() float64 {
	return float64(time.Since(c.timeOrigin).Microseconds()) / 1000
}

// newEventObject creates a trusted event instance of the given class.
func (c *Context) newEventObject(class, typ string, bubbles, cancelable bool) *goja.Object {
	cl := c.classes[class]
	if cl == nil {
		cl = c.classes["Event"]
		class = "Event"
	}
	ev := cl.instance()
	c.events[ev] = &eventState{typ: typ, bubbles: bubbles, cancelable: cancelable, initialized: true, trusted: true,
		timeStamp: c.now(), fields: c.eventDefaults(class), class: class}
	c.defineIsTrusted(ev)
	return ev
}

func (c *Context) setEventField(ev *goja.Object, name string, v any) {
	if es := c.events[ev]; es != nil {
		es.fields[name] = c.vm.ToValue(v)
	}
}

// EventState exposes whether an event was canceled (for automation).
func (c *Context) eventCanceled(ev *goja.Object) bool {
	es := c.events[ev]
	return es != nil && es.defaultPrevented
}

func (c *Context) targetOf(this goja.Value) *goja.Object {
	if isNullish(this) {
		return c.window
	}
	o, ok := this.(*goja.Object)
	if !ok {
		c.throwType("Illegal invocation")
	}
	return o
}

func (c *Context) addEventListener(target *goja.Object, typv, fn, options goja.Value) {
	typ := typv.String()
	l := &listener{typ: typ, fn: fn}
	var signal *goja.Object
	switch o := options.(type) {
	case *goja.Object:
		get := func(k string) bool { v := o.Get(k); return v != nil && v.ToBoolean() }
		l.capture = get("capture")
		l.once = get("once")
		l.passive = get("passive")
		if sv := o.Get("signal"); sv != nil && !goja.IsUndefined(sv) {
			s, ok := sv.(*goja.Object)
			if !ok || s.Get("aborted") == nil {
				c.throwType("Failed to execute 'addEventListener' on 'EventTarget': Failed to read the 'signal' property from 'AddEventListenerOptions': Failed to convert value to 'AbortSignal'.")
			}
			signal = s
		}
	default:
		if options != nil && !goja.IsUndefined(options) {
			l.capture = options.ToBoolean()
		}
	}
	if isNullish(fn) {
		return
	}
	if _, ok := fn.(*goja.Object); !ok {
		c.throwType("Failed to execute 'addEventListener' on 'EventTarget': The callback provided as parameter 2 is not an object.")
	}
	if signal != nil {
		if ab := signal.Get("aborted"); ab != nil && ab.ToBoolean() {
			return
		}
	}
	for _, ex := range c.listeners[target] {
		if !ex.removed && !ex.handler && ex.typ == typ && ex.capture == l.capture && ex.fn.SameAs(fn) {
			return
		}
	}
	c.listeners[target] = append(c.listeners[target], l)
	if signal != nil {
		remove := c.vm.ToValue(func(goja.FunctionCall) goja.Value {
			c.removeListener(target, l)
			return goja.Undefined()
		})
		c.addEventListener(signal, c.vm.ToValue("abort"), remove, goja.Undefined())
	}
}

func (c *Context) removeEventListener(target *goja.Object, typ string, fn, options goja.Value) {
	capture := false
	if o, ok := options.(*goja.Object); ok {
		if v := o.Get("capture"); v != nil {
			capture = v.ToBoolean()
		}
	} else if options != nil && !goja.IsUndefined(options) {
		capture = options.ToBoolean()
	}
	if isNullish(fn) {
		return
	}
	for _, l := range c.listeners[target] {
		if !l.removed && !l.handler && l.typ == typ && l.capture == capture && l.fn.SameAs(fn) {
			c.removeListener(target, l)
			return
		}
	}
}

func (c *Context) removeListener(target *goja.Object, l *listener) {
	l.removed = true
	ls := c.listeners[target]
	for i, x := range ls {
		if x == l {
			c.listeners[target] = append(ls[:i:i], ls[i+1:]...)
			return
		}
	}
}

// HasListeners reports whether a target has listeners for typ.
func (c *Context) hasListeners(target *goja.Object, typ string) bool {
	for _, l := range c.listeners[target] {
		if l.typ == typ {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Dispatch (DOM §2.9)

// eventParentOf implements "get the parent" of an event target.
func (c *Context) eventParentOf(t *goja.Object, es *eventState, first *html.Node) *goja.Object {
	if t == c.window {
		return nil
	}
	n := c.nodes[t]
	if n == nil {
		return c.eventParents[t] // script-implemented targets (idb.go)
	}
	if slot := c.assignedSlot(n); slot != nil {
		return c.wrap(slot).(*goja.Object)
	}
	if n.Parent != nil {
		return c.wrap(n.Parent).(*goja.Object)
	}
	if host := c.shadowHosts[n]; host != nil {
		if !es.composed && first != nil && rootOf(first) == n {
			return nil
		}
		return c.wrap(host).(*goja.Object)
	}
	if n == c.doc && es.typ != "load" {
		return c.window
	}
	return nil
}

// shadowIncludingInclusiveAncestor reports whether a is b or one of its
// shadow-including ancestors.
func (c *Context) shadowIncludingInclusiveAncestor(a, b *html.Node) bool {
	for x := b; x != nil; {
		if x == a {
			return true
		}
		if x.Parent != nil {
			x = x.Parent
		} else {
			x = c.shadowHosts[x]
		}
	}
	return false
}

// retarget implements "retarget A against B".
func (c *Context) retarget(a goja.Value, b *goja.Object) goja.Value {
	for {
		ao, ok := a.(*goja.Object)
		if !ok {
			return a
		}
		an := c.nodes[ao]
		if an == nil {
			return a
		}
		root := rootOf(an)
		host := c.shadowHosts[root]
		if host == nil {
			return a
		}
		if bn := c.nodes[b]; bn != nil && c.shadowIncludingInclusiveAncestor(root, bn) {
			return a
		}
		a = c.wrap(host)
	}
}

func (c *Context) appendEventPath(es *eventState, item, shadowTarget *goja.Object, related goja.Value, slotInClosed bool) {
	e := evPathEntry{item: item, shadowTarget: shadowTarget, relatedTarget: related, slotInClosed: slotInClosed}
	if n := c.nodes[item]; n != nil {
		root := rootOf(n)
		e.inShadow = c.shadowHosts[root] != nil
		e.rootOfClosed = n == root && c.shadowHosts[n] != nil && c.shadowModes[n] == "closed"
	}
	es.path = append(es.path, e)
}

// dispatch dispatches ev at target and returns false if it was canceled.
func (c *Context) dispatch(target *goja.Object, ev *goja.Object) bool {
	return c.dispatchOverride(target, ev, nil)
}

// dispatchWithTargetOverride dispatches ev at the window with the legacy
// target override flag: listeners see the document as the event's target
// (HTML fires the window's load event this way).
func (c *Context) dispatchWithTargetOverride(ev *goja.Object) bool {
	return c.dispatchOverride(c.window, ev, c.wrap(c.doc).(*goja.Object))
}

func (c *Context) dispatchOverride(target *goja.Object, ev *goja.Object, override *goja.Object) bool {
	es := c.events[ev]
	if es == nil || c.disposed {
		return true
	}
	es.dispatching = true
	if es.timeStamp == 0 {
		es.timeStamp = c.now()
	}
	origTarget := target
	targetNode := c.nodes[target]
	origRelated := es.fields["relatedTarget"]
	hasRelated := origRelated != nil && !goja.IsNull(origRelated) && !goja.IsUndefined(origRelated)
	var activationTarget *html.Node
	es.path = es.path[:0]
	related := goja.Value(nil)
	if hasRelated {
		related = c.retarget(origRelated, target)
	}
	clearTargets := false
	if !hasRelated || !related.SameAs(target) || origRelated.SameAs(target) {
		if override == nil {
			override = target
		}
		c.appendEventPath(es, target, override, related, false)
		isActivation := es.typ == "click" && eventIsA(es.class, "MouseEvent")
		if isActivation && targetNode != nil && c.hasActivationBehavior(targetNode) {
			activationTarget = targetNode
		}
		var slottable *html.Node
		if targetNode != nil && c.assignedSlot(targetNode) != nil {
			slottable = targetNode
		}
		slotInClosed := false
		parent := c.eventParentOf(target, es, targetNode)
		for hops := 0; parent != nil && hops < 4096; hops++ {
			pn := c.nodes[parent]
			if slottable != nil {
				slottable = nil
				if pn != nil && c.shadowModes[rootOf(pn)] == "closed" && c.shadowHosts[rootOf(pn)] != nil {
					slotInClosed = true
				}
			}
			if pn != nil && c.assignedSlot(pn) != nil {
				slottable = pn
			}
			if hasRelated {
				related = c.retarget(origRelated, parent)
			}
			tn := c.nodes[target]
			switch {
			case parent == c.window || pn == nil ||
				(tn != nil && c.shadowIncludingInclusiveAncestor(rootOf(tn), pn)):
				if isActivation && es.bubbles && activationTarget == nil && pn != nil && c.hasActivationBehavior(pn) {
					activationTarget = pn
				}
				c.appendEventPath(es, parent, nil, related, slotInClosed)
			case hasRelated && parent.SameAs(related):
				parent = nil
			default:
				target = parent
				if isActivation && activationTarget == nil && c.hasActivationBehavior(pn) {
					activationTarget = pn
				}
				c.appendEventPath(es, parent, target, related, slotInClosed)
			}
			if parent != nil {
				parent = c.eventParentOf(parent, es, targetNode)
			}
			slotInClosed = false
		}
		// clearTargets: the last struct with a shadow-adjusted target.
		for i := len(es.path) - 1; i >= 0; i-- {
			if st := es.path[i].shadowTarget; st != nil {
				inShadow := func(v goja.Value) bool {
					o, ok := v.(*goja.Object)
					if !ok {
						return false
					}
					n := c.nodes[o]
					return n != nil && c.shadowHosts[rootOf(n)] != nil
				}
				clearTargets = inShadow(st) || inShadow(es.path[i].relatedTarget)
				break
			}
		}
		var restore func()
		checkedChanged := false
		if activationTarget != nil {
			restore, checkedChanged = c.legacyPreActivation(activationTarget)
		}
		for i := len(es.path) - 1; i >= 0; i-- {
			if es.path[i].shadowTarget != nil {
				es.phase = 2
			} else {
				es.phase = 1
			}
			c.invokePath(i, ev, es, true)
		}
		for i := 0; i < len(es.path); i++ {
			if es.path[i].shadowTarget != nil {
				es.phase = 2
			} else {
				if !es.bubbles {
					continue
				}
				es.phase = 3
			}
			c.invokePath(i, ev, es, false)
		}
		defer func() {
			if activationTarget == nil || c.disposed {
				return
			}
			if !es.defaultPrevented {
				c.runActivation(activationTarget, c.nodes[origTarget], checkedChanged)
			} else if restore != nil {
				restore()
			}
		}()
	}
	es.phase = 0
	es.currentTarget = nil
	if hasRelated && es.relatedTarget != nil {
		// relatedTarget stays retargeted as the last invoked struct saw it.
		es.fields["relatedTarget"] = es.relatedTarget
	}
	es.relatedTarget = nil
	es.path = nil
	es.dispatching = false
	es.stopProp = false
	es.stopImmediate = false
	if es.class == "InputEvent" {
		es.targetRanges = nil
	}
	if clearTargets {
		es.target = nil
		if _, ok := es.fields["relatedTarget"]; ok {
			es.fields["relatedTarget"] = goja.Null()
		}
	}
	return !es.defaultPrevented
}

// invokePath runs "invoke" for the i-th struct of the event's path.
func (c *Context) invokePath(i int, ev *goja.Object, es *eventState, capture bool) {
	for j := i; j >= 0; j-- {
		if st := es.path[j].shadowTarget; st != nil {
			es.target = st
			break
		}
	}
	es.relatedTarget = es.path[i].relatedTarget
	if es.stopProp {
		return
	}
	c.invokeListeners(es.path[i].item, ev, es, capture)
}

// composedPath implements Event.composedPath().
func (c *Context) composedPath(es *eventState) []goja.Value {
	path := es.path
	if !es.dispatching || len(path) == 0 || es.currentTarget == nil {
		return nil
	}
	cur := es.currentTarget
	out := []goja.Value{cur}
	curIdx, curLevel := 0, 0
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].rootOfClosed {
			curLevel++
		}
		if path[i].item.SameAs(cur) {
			curIdx = i
			break
		}
		if path[i].slotInClosed {
			curLevel--
		}
	}
	level, maxLevel := curLevel, curLevel
	var before []goja.Value
	for i := curIdx - 1; i >= 0; i-- {
		if path[i].rootOfClosed {
			level++
		}
		if level <= maxLevel {
			before = append(before, path[i].item)
		}
		if path[i].slotInClosed {
			level--
			if level < maxLevel {
				maxLevel = level
			}
		}
	}
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}
	out = append(before, out...)
	level, maxLevel = curLevel, curLevel
	for i := curIdx + 1; i < len(path); i++ {
		if path[i].slotInClosed {
			level++
		}
		if level <= maxLevel {
			out = append(out, path[i].item)
		}
		if path[i].rootOfClosed {
			level--
			if level < maxLevel {
				maxLevel = level
			}
		}
	}
	return out
}

// invokeListeners is "inner invoke": the listeners of t for the phase, in
// registration order (the event handler runs at its registration slot).
func (c *Context) invokeListeners(t *goja.Object, ev *goja.Object, es *eventState, capture bool) {
	es.currentTarget = t
	if !capture {
		c.ensureHandlerSlot(t, es.typ)
	}
	ls := append([]*listener(nil), c.listeners[t]...)
	for _, l := range ls {
		if l.removed || l.typ != es.typ || l.capture != capture {
			continue
		}
		if l.handler {
			c.callEventHandler(t, ev, es)
		} else {
			if l.once {
				c.removeListener(t, l)
			}
			es.passiveListener = l.passive
			c.callListener(t, ev, l.fn)
			es.passiveListener = false
		}
		if es.stopImmediate || c.disposed {
			return
		}
	}
}

func (c *Context) callListener(t *goja.Object, ev *goja.Object, fnv goja.Value) {
	defer c.enterListener(fnv, ev)() // window.event (frames.go)
	var err error
	if fn, ok := goja.AssertFunction(fnv); ok {
		_, err = c.guard(func() (goja.Value, error) { return fn(t, ev) })
	} else if o, ok := fnv.(*goja.Object); ok {
		_, err = c.guard(func() (goja.Value, error) {
			h := o.Get("handleEvent")
			fn, ok := goja.AssertFunction(h)
			if !ok {
				panic(c.vm.NewTypeError("The 'handleEvent' property of the event listener is not callable."))
			}
			return fn(o, ev)
		})
	}
	if err != nil {
		c.reportListenerError(err)
	}
}

// callEventHandler runs t's event handler for the event (HTML "the event
// handler processing algorithm").
func (c *Context) callEventHandler(t *goja.Object, ev *goja.Object, es *eventState) {
	h := c.eventHandler(t, es.typ)
	if h == nil {
		return
	}
	fn, ok := goja.AssertFunction(h)
	if !ok {
		return
	}
	defer c.enterListener(h, ev)()
	var ret goja.Value
	var err error
	if es.typ == "error" && t == c.window && es.class == "ErrorEvent" {
		f := func(k string) goja.Value { return nilToNull(es.fields[k]) }
		ret, err = c.guard(func() (goja.Value, error) {
			return fn(t, f("message"), f("filename"), f("lineno"), f("colno"), f("error"))
		})
		if err == nil && ret != nil && ret.StrictEquals(c.vm.ToValue(true)) && es.cancelable {
			es.defaultPrevented = true
		}
	} else {
		ret, err = c.guard(func() (goja.Value, error) { return fn(t, ev) })
		if err == nil && ret != nil {
			// onbeforeunload's callback returns DOMString?: false becomes
			// "false", which cancels only a BeforeUnloadEvent.
			isBeforeUnload := es.typ == "beforeunload"
			if isBeforeUnload && es.class != "BeforeUnloadEvent" {
				// the coerced value is never false: nothing to do
			} else if isBeforeUnload {
				if !goja.IsNull(ret) && !goja.IsUndefined(ret) {
					if es.cancelable {
						es.defaultPrevented = true
					}
					if v := es.fields["returnValue"]; v == nil || v.String() == "" {
						es.fields["returnValue"] = c.vm.ToValue(ret.String())
					}
				}
			} else if ret.StrictEquals(c.vm.ToValue(false)) && es.cancelable {
				es.defaultPrevented = true
			}
		}
	}
	if err != nil {
		c.reportListenerError(err)
	}
}

func (c *Context) reportListenerError(err error) {
	if _, ok := err.(*goja.InterruptedError); ok {
		// Propagate interrupts by re-panicking so the outer script stops too.
		panic(err)
	}
	c.reportException(err)
}

// dispatchSimple fires a trusted, plain Event.
func (c *Context) dispatchSimple(target goja.Value, typ string, bubbles, cancelable bool) bool {
	t, ok := target.(*goja.Object)
	if !ok || c.vm == nil {
		return true
	}
	return c.dispatch(t, c.newEventObject("Event", typ, bubbles, cancelable))
}

func (c *Context) dispatchErrorEvent(msg string, errVal goja.Value) {
	file, line, col := "", 0, 0
	if o, ok := errVal.(*goja.Object); ok {
		if st := o.Get("stack"); st != nil && !goja.IsUndefined(st) {
			file, line, col = errorPosition(st.String())
		}
	}
	c.dispatchErrorEventAt(msg, errVal, file, line, col)
}

// dispatchErrorEventAt fires an ErrorEvent at the window for an uncaught
// exception at file:line:col. It reports whether the event was not canceled
// (the error then goes to the console).
func (c *Context) dispatchErrorEventAt(msg string, errVal goja.Value, file string, line, col int) bool {
	if c.vm == nil || c.window == nil || c.inErrorDispatch {
		return true
	}
	c.inErrorDispatch = true
	defer func() { c.inErrorDispatch = false }()
	if file == "" {
		file = c.url.String()
	}
	ev := c.newEventObject("ErrorEvent", "error", false, true)
	c.setEventField(ev, "message", "Uncaught "+msg)
	c.setEventField(ev, "error", errVal)
	c.setEventField(ev, "filename", file)
	c.setEventField(ev, "lineno", line)
	c.setEventField(ev, "colno", col)
	if !c.dispatch(c.window, ev) {
		return false
	}
	if c.worker != nil {
		// Not handled in a worker: it reaches the Worker object (worker.go).
		c.worker.uncaughtError("Uncaught "+msg, file, line, col)
	}
	return true
}

var errorPosRe = regexp.MustCompile(`(?m)(?:at |^)(?:[^\s(]* \()?((?:https?|file|data|blob|about):[^\s()]*?|[^\s():]+):(\d+):(\d+)`)

// errorPosition extracts the first file:line:col of an exception's stack
// or a compile error's message.
func errorPosition(s string) (string, int, int) {
	m := errorPosRe.FindStringSubmatch(s)
	if m == nil {
		return "", 0, 0
	}
	line, _ := strconv.Atoi(m[2])
	col, _ := strconv.Atoi(m[3])
	return m[1], line, col
}

var gojaPropRe = regexp.MustCompile(`^Cannot read property '(.*)' of (undefined|null)(?: or null)?$`)

// v8Message rewrites goja's wording of common TypeErrors the way V8 puts
// them (pages and tests match on these).
func v8Message(m string) string {
	if g := gojaPropRe.FindStringSubmatch(m); g != nil {
		return "Cannot read properties of " + g[2] + " (reading '" + g[1] + "')"
	}
	return m
}

// ---------------------------------------------------------------------------
// Event handler IDL attributes (onclick, onload, ...)

var globalEventHandlers = strings.Fields(`abort auxclick beforeinput beforematch beforetoggle blur cancel canplay
canplaythrough change click close contextlost contextmenu contextrestored copy cuechange cut dblclick drag dragend
dragenter dragleave dragover dragstart drop durationchange emptied ended error focus formdata input invalid keydown
keypress keyup load loadeddata loadedmetadata loadstart mousedown mouseenter mouseleave mousemove mouseout mouseover
mouseup paste pause play playing progress ratechange reset resize scroll scrollend securitypolicyviolation seeked
seeking select slotchange stalled submit suspend timeupdate toggle volumechange waiting wheel animationstart
animationiteration animationend animationcancel transitionrun transitionstart transitionend transitioncancel
pointerover pointerenter pointerdown pointermove pointerup pointercancel pointerout pointerleave gotpointercapture
lostpointercapture selectstart selectionchange focusin focusout`)

// windowEventHandlers are the WindowEventHandlers of Window, <body> and
// <frameset>.
var windowEventHandlers = strings.Fields(`afterprint beforeprint beforeunload hashchange languagechange message
messageerror offline online pagehide pageshow popstate rejectionhandled storage unhandledrejection unload`)

// windowHandlerNames lists the onX attributes of Window: GlobalEventHandlers
// except the DocumentAndElementEventHandlers (copy, cut, paste), the
// WindowEventHandlers, and Chrome's window-only pagereveal and pageswap.
func windowHandlerNames() []string {
	var out []string
	for _, n := range globalEventHandlers {
		if n != "copy" && n != "cut" && n != "paste" {
			out = append(out, n)
		}
	}
	return append(append(out, windowEventHandlers...), "pagereveal", "pageswap")
}

// body/frameset event handler attributes that map to the window.
var bodyForwarded = map[string]bool{"blur": true, "error": true, "focus": true, "load": true, "resize": true, "scroll": true}

func (c *Context) defineHandlerProps(obj *goja.Object, names []string) {
	for _, name := range names {
		typ := name
		defineAccessor(c.vm, obj, "on"+typ,
			func(this goja.Value) goja.Value {
				if v, ok := c.forwardGet(this, "on"+typ); ok { // another realm's object (membrane.go)
					return v
				}
				t, ok := this.(*goja.Object)
				if !ok {
					t = c.window
				}
				if w, ok := c.reflectingWindow(t, typ); ok { // <body>'s window-reflecting handlers
					if w == nil {
						return goja.Null()
					}
					t = w
				}
				if h := c.eventHandler(t, typ); h != nil {
					return h
				}
				return goja.Null()
			},
			func(this goja.Value, v goja.Value) {
				if c.forwardSet(this, "on"+typ, v) {
					return
				}
				t, ok := this.(*goja.Object)
				if !ok {
					t = c.window
				}
				if w, ok := c.reflectingWindow(t, typ); ok {
					if w == nil {
						return
					}
					t = w
				}
				c.setEventHandler(t, typ, v)
			})
	}
}

// handlerSlot returns t's event handler listener entry for typ, if any.
func (c *Context) handlerSlot(t *goja.Object, typ string) *listener {
	for _, l := range c.listeners[t] {
		if l.handler && !l.removed && l.typ == typ {
			return l
		}
	}
	return nil
}

// activateHandler registers t's event handler listener for typ (once: it
// keeps its place when the handler changes).
func (c *Context) activateHandler(t *goja.Object, typ string, front bool) {
	if c.handlerSlot(t, typ) != nil {
		return
	}
	l := &listener{typ: typ, handler: true}
	if front {
		c.listeners[t] = append([]*listener{l}, c.listeners[t]...)
	} else {
		c.listeners[t] = append(c.listeners[t], l)
	}
}

func (c *Context) deactivateHandler(t *goja.Object, typ string) {
	if l := c.handlerSlot(t, typ); l != nil {
		c.removeListener(t, l)
	}
}

// ensureHandlerSlot registers the listener of a handler set by a content
// attribute the parser created (it precedes any script-added listener).
func (c *Context) ensureHandlerSlot(t *goja.Object, typ string) {
	if c.handlerSlot(t, typ) != nil {
		return
	}
	if m := c.handlerProps[t]; m != nil {
		if _, ok := m[typ]; ok {
			return
		}
	}
	if c.eventHandler(t, typ) != nil {
		c.activateHandler(t, typ, true)
	}
}

func (c *Context) setEventHandler(t *goja.Object, typ string, v goja.Value) {
	if c.handlerProps == nil {
		c.handlerProps = map[*goja.Object]map[string]goja.Value{}
	}
	m := c.handlerProps[t]
	if m == nil {
		m = map[string]goja.Value{}
		c.handlerProps[t] = m
	}
	if _, ok := goja.AssertFunction(v); !ok {
		v = nil // non-callable values (objects too) are dropped
	}
	if v == nil {
		c.deactivateHandler(t, typ)
	} else {
		c.activateHandler(t, typ, false)
	}
	m[typ] = v
	if t == c.window {
		return
	}
	// Setting the property hides the content attribute's handler.
	if n := c.nodes[t]; n != nil {
		if hc := c.handlerCache[n]; hc != nil {
			delete(hc, typ)
		}
	}
}

// eventAttrChanged is the attribute change steps for event handler content
// attributes (called by setAttribute/removeAttribute).
func (c *Context) eventAttrChanged(n *html.Node, name string) {
	if c.evr == nil || len(name) < 3 || !strings.HasPrefix(name, "on") || n.Type != html.ElementNode {
		return
	}
	typ := name[2:]
	_, present := getAttr(n, name)
	var t *goja.Object
	if isTag(n, "body", "frameset") && (bodyForwarded[typ] || isWindowHandler(typ)) {
		if c.ownerDocument(n) != c.doc {
			return
		}
		t = c.window
		if present {
			c.evr.windowAttr[typ] = n
		} else if c.evr.windowAttr[typ] == n {
			delete(c.evr.windowAttr, typ)
		}
	} else {
		w, ok := c.wrappers[n]
		if !ok {
			return // no listeners yet: ensureHandlerSlot places it first
		}
		t = w
	}
	if m := c.handlerProps[t]; m != nil {
		delete(m, typ)
	}
	if present {
		c.activateHandler(t, typ, false)
	} else {
		c.deactivateHandler(t, typ)
	}
}

// eventHandler returns the effective handler function for target and type.
func (c *Context) eventHandler(t *goja.Object, typ string) goja.Value {
	if m := c.handlerProps[t]; m != nil {
		if v, ok := m[typ]; ok {
			return v
		}
	}
	n := c.nodes[t]
	if t == c.window {
		// <body onload=...> sets the window's handler.
		if !bodyForwarded[typ] && !isWindowHandler(typ) {
			return nil
		}
		if e := c.evr.windowAttr[typ]; e != nil && hasAttr(e, "on"+typ) {
			n = e
		} else if body := docBody(c.doc); body != nil {
			n = body
		} else {
			return nil
		}
	} else if n != nil && isTag(n, "body", "frameset") && (bodyForwarded[typ] || isWindowHandler(typ)) {
		return nil
	}
	if n == nil || n.Type != html.ElementNode {
		return nil
	}
	code, ok := getAttr(n, "on"+typ)
	if !ok {
		return nil
	}
	hc := c.handlerCache[n]
	if hc == nil {
		hc = map[string]goja.Value{}
		c.handlerCache[n] = hc
	}
	key := typ + "\x00" + code
	if v, ok := hc[key]; ok {
		return v
	}
	params := "event"
	if t == c.window && typ == "error" {
		params = "event, source, lineno, colno, error"
	}
	fn, err := c.vm.RunString("(function on" + typ + "(" + params + ") {\n" + code + "\n})")
	if err != nil {
		c.reportException(err)
		hc[key] = nil
		return nil
	}
	hc[key] = fn
	return fn
}

func isWindowHandler(typ string) bool {
	for _, w := range windowEventHandlers {
		if w == typ {
			return true
		}
	}
	return false
}

// fireHistoryEvents fires popstate at the window (synchronously) and, when
// the fragment changed, queues a task firing hashchange (HTML "update
// document for history step application").
func (c *Context) fireHistoryEvents(state goja.Value, oldURL, newURL string, fragmentChanged bool) {
	if state == nil {
		state = goja.Null()
	}
	ev := c.newEventObject("PopStateEvent", "popstate", false, false)
	c.setEventField(ev, "state", state)
	c.dispatch(c.window, ev)
	if !fragmentChanged || c.disposed {
		return
	}
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		hc := c.newEventObject("HashChangeEvent", "hashchange", false, false)
		c.setEventField(hc, "oldURL", oldURL)
		c.setEventField(hc, "newURL", newURL)
		c.dispatch(c.window, hc)
		return goja.Undefined()
	}), 0, false, nil)
}

// markRejectionOutstanding records a promise reported by unhandledrejection.
func (c *Context) markRejectionOutstanding(p *goja.Promise) {
	if c.evr.outstanding == nil {
		c.evr.outstanding = map[*goja.Promise]bool{}
	}
	c.evr.outstanding[p] = true
}

// rejectionHandled queues rejectionhandled for a promise that got a handler
// after it was reported unhandled.
func (c *Context) rejectionHandled(p *goja.Promise) {
	if c.evr == nil || !c.evr.outstanding[p] {
		return
	}
	delete(c.evr.outstanding, p)
	reason := p.Result()
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		ev := c.newEventObject("PromiseRejectionEvent", "rejectionhandled", false, false)
		c.setEventField(ev, "promise", p)
		c.setEventField(ev, "reason", reason)
		c.dispatch(c.window, ev)
		return goja.Undefined()
	}), 0, false, nil)
}

// requireNew replaces a class's native constructor by one that throws when
// called without new (goja's native constructors can't tell a call from a
// construct: both get a nil NewTarget).
func (c *Context) requireNew(cl *class) {
	if c.evr.requireNew == nil {
		f, err := c.vm.RunString(`(function (native, name, parent) {
  'use strict';
  const f = ({ [name]: function () {
    if (new.target === undefined) throw new TypeError("Failed to construct '" + name + "': Please use the 'new' operator, this DOM object constructor cannot be called as a function.");
    return Reflect.construct(native, arguments, new.target);
  } })[name];
  Object.defineProperty(f, 'length', { value: native.length, configurable: true });
  f.prototype = native.prototype;
  Object.defineProperty(f, 'prototype', { writable: false });
  Object.defineProperty(native.prototype, 'constructor', { value: f, writable: true, configurable: true, enumerable: false });
  if (parent) Object.setPrototypeOf(f, parent);
  return f;
})`)
		if err != nil {
			panic(err)
		}
		c.evr.requireNew, _ = goja.AssertFunction(f)
	}
	var parent goja.Value = goja.Null()
	if cl.parent != nil {
		parent = cl.parent.ctor
	}
	v, err := c.evr.requireNew(goja.Undefined(), cl.ctor, c.vm.ToValue(cl.name), parent)
	if err != nil {
		panic(err)
	}
	cl.ctor = v.(*goja.Object)
	_ = c.window.DefineDataProperty(cl.name, cl.ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

// callerPosition returns the script position of the innermost page script
// on the JS call stack (e.g. the caller of a native function).
func (c *Context) callerPosition() (string, int, int) {
	if c.evr.stackHelper == nil {
		f, err := c.vm.RunString(`(function () { return new Error().stack; })`)
		if err != nil {
			return "", 0, 0
		}
		c.evr.stackHelper, _ = goja.AssertFunction(f)
	}
	v, err := c.evr.stackHelper(goja.Undefined())
	if err != nil || v == nil {
		return "", 0, 0
	}
	for _, line := range strings.Split(v.String(), "\n") {
		file, l, col := errorPosition(line)
		if l == 0 || !strings.Contains(file, ":") || strings.HasPrefix(file, "panda:") {
			continue
		}
		return file, l, col
	}
	return "", 0, 0
}

// reportErrorValue implements self.reportError(e): report the exception at
// the global object, located where the error was created (an Error's
// stack) or else at the call.
func (c *Context) reportErrorValue(v goja.Value) {
	msg := v.String()
	text := msg
	file, line, col := "", 0, 0
	if o, ok := v.(*goja.Object); ok {
		if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
			msg = m.String()
			name := "Error"
			if n := o.Get("name"); n != nil && !goja.IsUndefined(n) {
				name = n.String()
			}
			text = name + ": " + msg
		}
		if st := o.Get("stack"); st != nil && !goja.IsUndefined(st) {
			file, line, col = errorPosition(st.String())
		}
	}
	if line == 0 {
		file, line, col = c.callerPosition()
	}
	if c.dispatchErrorEventAt(text, v, file, line, col) {
		c.page.emit(ExceptionEvent{Context: c, Message: msg, Value: v})
	}
}
