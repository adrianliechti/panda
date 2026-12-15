package browser

import (
	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Event interface details beyond the plain attribute tables of
// js_events.go: Touch/TouchList/TouchEvent, InputEvent target ranges,
// MessageEvent ports and the required/fixed members of some init
// dictionaries.

type touchRealm struct {
	touches map[*goja.Object]map[string]goja.Value
	lists   map[*goja.Object][]goja.Value
	// eventLists holds a TouchEvent's touches/targetTouches/changedTouches.
	eventLists map[*eventState]map[string]*goja.Object
	iterate    goja.Callable // JS: iterable -> array, or null
}

var touchFields = []eventField{fld("altitudeAngle", 'd', 0), fld("azimuthAngle", 'd', 0), fld("clientX", 'd', 0),
	fld("clientY", 'd', 0), fld("force", 'f', 0), fld("pageX", 'd', 0), fld("pageY", 'd', 0), fld("radiusX", 'f', 0),
	fld("radiusY", 'f', 0), fld("rotationAngle", 'f', 0), fld("screenX", 'd', 0), fld("screenY", 'd', 0),
	fld("touchType", 't', "direct")}

func (c *Context) touchState() *touchRealm {
	if c.evr.touch == nil {
		c.evr.touch = &touchRealm{touches: map[*goja.Object]map[string]goja.Value{},
			lists: map[*goja.Object][]goja.Value{}, eventLists: map[*eventState]map[string]*goja.Object{}}
	}
	return c.evr.touch
}

// iterableToArray converts a WebIDL sequence argument; ok is false when v
// is not an iterable object.
func (c *Context) iterableToArray(v goja.Value) ([]goja.Value, bool) {
	ts := c.touchState()
	if ts.iterate == nil {
		f, err := c.vm.RunString(`(function (v) {
  if (v === null || (typeof v !== 'object' && typeof v !== 'function') || typeof v[Symbol.iterator] !== 'function') return null;
  return Array.from(v);
})`)
		if err != nil {
			panic(err)
		}
		ts.iterate, _ = goja.AssertFunction(f)
	}
	r, err := ts.iterate(goja.Undefined(), v)
	if err != nil {
		panic(err)
	}
	o, ok := r.(*goja.Object)
	if !ok {
		return nil, false
	}
	n := int(o.Get("length").ToInteger())
	out := make([]goja.Value, n)
	for i := range out {
		out[i] = o.Get(itoaPos(i))
	}
	return out, true
}

// sequenceArg converts an optional sequence argument (undefined: empty).
func (c *Context) sequenceArg(v goja.Value, method, iface string) []goja.Value {
	if v == nil || goja.IsUndefined(v) {
		return nil
	}
	items, ok := c.iterableToArray(v)
	if !ok {
		c.throwType("Failed to execute '%s' on '%s': The provided value cannot be converted to a sequence.", method, iface)
	}
	return items
}

func (c *Context) frozenArray(items []goja.Value) goja.Value {
	arr := c.array(items)
	if freeze, ok := goja.AssertFunction(c.vm.Get("Object").(*goja.Object).Get("freeze")); ok {
		_, _ = freeze(goja.Undefined(), arr)
	}
	return arr
}

func (c *Context) isEventTarget(v goja.Value) bool {
	o, ok := v.(*goja.Object)
	if !ok {
		return false
	}
	if o == c.window || c.nodes[o] != nil {
		return true
	}
	return c.instanceOf(o, c.classes["EventTarget"].ctor)
}

func (c *Context) installEventExtras() {
	vm := c.vm
	// Touch
	touch := c.defineClass("Touch", nil, func(call goja.ConstructorCall) *goja.Object {
		if len(call.Arguments) == 0 {
			c.throwType("Failed to construct 'Touch': 1 argument required, but only 0 present.")
		}
		init, ok := call.Argument(0).(*goja.Object)
		if !ok {
			c.throwType("Failed to construct 'Touch': The provided value is not of type 'TouchInit'.")
		}
		vals := map[string]goja.Value{}
		for _, f := range touchFields {
			vals[f.name] = vm.ToValue(f.def)
		}
		member := func(k string) goja.Value {
			v := init.Get(k)
			if v == nil || goja.IsUndefined(v) {
				return nil
			}
			return v
		}
		for _, f := range touchFields {
			if v := member(f.name); v != nil {
				vals[f.name] = c.convertEventMember("Touch", f, v)
			}
			if f.name == "force" {
				id := member("identifier")
				if id == nil {
					c.throwType("Failed to construct 'Touch': Failed to read the 'identifier' property from 'TouchInit': Required member is undefined.")
				}
				vals["identifier"] = vm.ToValue(toInt32(id))
			}
			if f.name == "screenY" {
				t := member("target")
				if t == nil {
					c.throwType("Failed to construct 'Touch': Failed to read the 'target' property from 'TouchInit': Required member is undefined.")
				}
				if !c.isEventTarget(t) {
					c.throwType("Failed to construct 'Touch': Failed to read the 'target' property from 'TouchInit': Failed to convert value to 'EventTarget'.")
				}
				vals["target"] = t
			}
		}
		c.touchState().touches[call.This] = vals
		return nil
	})
	c.requireNew(touch)
	tv := func(this goja.Value) map[string]goja.Value {
		if o, ok := this.(*goja.Object); ok {
			if m := c.touchState().touches[o]; m != nil {
				return m
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	names := []string{"identifier", "target"}
	for _, f := range touchFields {
		names = append(names, f.name)
	}
	for _, name := range names {
		name := name
		touch.getter(name, func(this goja.Value) goja.Value { return nilToNull(tv(this)[name]) })
	}

	// TouchList
	tl := c.defineClass("TouchList", nil, nil)
	items := func(this goja.Value) []goja.Value {
		if o, ok := this.(*goja.Object); ok {
			if l, ok := c.touchState().lists[o]; ok {
				return l
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	tl.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(items(this))) })
	tl.method("item", func(call goja.FunctionCall) goja.Value {
		l := items(call.This)
		i := toUint32(call.Argument(0))
		if int64(i) < int64(len(l)) {
			return l[i]
		}
		return goja.Null()
	})
	if vals, ok := c.vm.Get("Array").(*goja.Object).Get("prototype").(*goja.Object).Get("values").(*goja.Object); ok {
		_ = tl.proto.DefineDataPropertySymbol(goja.SymIterator, vals, goja.FLAG_TRUE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}

	// TouchEvent lists
	te := c.classes["TouchEvent"]
	for _, name := range []string{"touches", "targetTouches", "changedTouches"} {
		name := name
		te.getter(name, func(this goja.Value) goja.Value {
			es := c.eventState(this)
			return c.touchList(es, name, nil)
		})
	}

	// InputEvent.getTargetRanges()
	c.classes["InputEvent"].method("getTargetRanges", func(call goja.FunctionCall) goja.Value {
		es := c.eventState(call.This)
		var cur *html.Node
		if o, ok := es.currentTarget.(*goja.Object); ok && es.dispatching {
			cur = c.nodes[o]
		}
		var out []goja.Value
		for _, r := range es.targetRanges {
			ro, ok := r.(*goja.Object)
			if !ok {
				continue
			}
			if c.rangeVisibleFrom(ro.Get("startContainer"), cur) && c.rangeVisibleFrom(ro.Get("endContainer"), cur) {
				out = append(out, r)
			}
		}
		return c.array(out)
	})
}

// rangeVisibleFrom reports whether a range boundary node is not hidden in a
// shadow tree from the listener's current target.
func (c *Context) rangeVisibleFrom(v goja.Value, cur *html.Node) bool {
	o, ok := v.(*goja.Object)
	if !ok {
		return true
	}
	n := c.nodes[o]
	if n == nil {
		return true
	}
	root := rootOf(n)
	if c.shadowHosts[root] == nil {
		return true
	}
	return cur != nil && c.shadowIncludingInclusiveAncestor(root, cur)
}

// touchList returns (creating it once) the TouchList named name of a
// TouchEvent; items initializes it.
func (c *Context) touchList(es *eventState, name string, items []goja.Value) goja.Value {
	ts := c.touchState()
	m := ts.eventLists[es]
	if m == nil {
		m = map[string]*goja.Object{}
		ts.eventLists[es] = m
	}
	if l := m[name]; l != nil {
		return l
	}
	l := c.classes["TouchList"].instance()
	for i, t := range items {
		_ = l.DefineDataProperty(itoaPos(i), t, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	ts.lists[l] = items
	m[name] = l
	return l
}

// constructEventExtras handles the init members of event constructors that
// need more than a plain conversion.
func (c *Context) constructEventExtras(class string, es *eventState, init *goja.Object, get func(string) goja.Value) {
	switch {
	case eventIsA(class, "MouseEvent"):
		c.deriveMouseCoords(es)
	case class == "PromiseRejectionEvent":
		p := get("promise")
		if p == nil {
			c.throwType("Failed to construct 'PromiseRejectionEvent': Failed to read the 'promise' property from 'PromiseRejectionEventInit': Required member is undefined.")
		}
		if _, ok := p.(*goja.Object); !ok {
			c.throwType("Failed to construct 'PromiseRejectionEvent': Failed to read the 'promise' property from 'PromiseRejectionEventInit': The provided value is not of type 'object'.")
		}
		es.fields["promise"] = p
	case class == "SecurityPolicyViolationEvent":
		es.bubbles, es.cancelable, es.composed = true, false, true
		if d := es.fields["disposition"].String(); d != "enforce" && d != "report" {
			c.throwType("Failed to construct 'SecurityPolicyViolationEvent': Failed to read the 'disposition' property from 'SecurityPolicyViolationEventInit': The provided value '%s' is not a valid enum value of type SecurityPolicyViolationEventDisposition.", d)
		}
	case class == "MessageEvent":
		ports := c.sequenceArg(get("ports"), "MessageEvent", "MessageEvent")
		if mp := c.vm.Get("MessagePort"); mp != nil {
			for _, p := range ports {
				if o, ok := p.(*goja.Object); !ok || !c.instanceOf(o, mp) {
					c.throwType("Failed to construct 'MessageEvent': Failed to read the 'ports' property from 'MessageEventInit': Failed to convert value to 'MessagePort'.")
				}
			}
		}
		es.fields["ports"] = c.frozenArray(ports)
	case class == "InputEvent":
		if v := get("targetRanges"); v != nil {
			items, ok := c.iterableToArray(v)
			if !ok {
				c.throwType("Failed to construct 'InputEvent': Failed to read the 'targetRanges' property from 'InputEventInit': The provided value cannot be converted to a sequence.")
			}
			sr := c.vm.Get("StaticRange")
			for _, r := range items {
				if o, ok := r.(*goja.Object); !ok || sr == nil || !c.instanceOf(o, sr) {
					c.throwType("Failed to construct 'InputEvent': Failed to read the 'targetRanges' property from 'InputEventInit': Failed to convert value to 'StaticRange'.")
				}
			}
			es.targetRanges = items
		}
	case class == "TouchEvent":
		tc := c.classes["Touch"].ctor
		for _, name := range []string{"changedTouches", "targetTouches", "touches"} {
			items := c.sequenceArg(get(name), "TouchEvent", "TouchEvent")
			for _, t := range items {
				if o, ok := t.(*goja.Object); !ok || !c.instanceOf(o, tc) {
					c.throwType("Failed to construct 'TouchEvent': Failed to read the '%s' property from 'TouchEventInit': Failed to convert value to 'Touch'.", name)
				}
			}
			c.touchList(es, name, items)
		}
	}
}

// installPointerCapture defines Element's pointer capture methods (Pointer
// Events §10.1). The only pointer is the mouse (pointerId 1, always active);
// capture can be set only while one of its buttons is down, and is released
// implicitly when it goes up.
func (c *Context) installPointerCapture(elem *class) {
	const mousePointer = 1
	pointerID := func(call goja.FunctionCall, method string) int64 {
		if len(call.Arguments) < 1 {
			panic(c.vm.NewTypeError("Failed to execute '" + method + "' on 'Element': 1 argument required, but only 0 present."))
		}
		id := int64(int32(call.Argument(0).ToInteger()))
		if id != mousePointer {
			c.throwDOM("NotFoundError", "Failed to execute '"+method+"' on 'Element': No active pointer with the given id is found.")
		}
		return id
	}
	captured := func(n *html.Node) bool {
		return c.pressed != nil && c.evr.pointerCapture == n
	}
	elem.method("setPointerCapture", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		pointerID(call, "setPointerCapture")
		if !c.isConnected(n) {
			c.throwDOM("InvalidStateError", "Failed to execute 'setPointerCapture' on 'Element': InvalidStateError")
		}
		if c.pressed != nil { // the pointer is in the active buttons state
			c.evr.pointerCapture = n
		}
		return goja.Undefined()
	})
	elem.method("releasePointerCapture", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		pointerID(call, "releasePointerCapture")
		if captured(n) {
			c.evr.pointerCapture = nil
		}
		return goja.Undefined()
	})
	elem.method("hasPointerCapture", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		if len(call.Arguments) < 1 {
			panic(c.vm.NewTypeError("Failed to execute 'hasPointerCapture' on 'Element': 1 argument required, but only 0 present."))
		}
		return c.vm.ToValue(call.Argument(0).ToInteger() == mousePointer && captured(n))
	})
}
