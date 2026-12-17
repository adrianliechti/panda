package browser

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"panda/js"
	"panda/layout"
)

// MouseInit carries pointer details for synthesized mouse events.
type MouseInit struct {
	X, Y       float64
	Button     int // 0 left, 1 middle, 2 right
	Buttons    int
	ClickCount int
	Modifiers  int // CDP bit field: Alt=1, Ctrl=2, Meta=4, Shift=8

	// synthetic: a click without a pointing device (click(), keyboard
	// activation), whose pointerId is -1
	synthetic bool
}

func (c *Context) mouseEvent(class, typ string, n *html.Node, m MouseInit, trusted bool) *js.Object {
	bubbles := typ != "mouseenter" && typ != "mouseleave" && typ != "pointerenter" && typ != "pointerleave"
	cancelable := typ != "mouseenter" && typ != "mouseleave" && typ != "pointerenter" && typ != "pointerleave"
	ev := c.newEventObject(class, typ, bubbles, cancelable)
	es := c.events[ev]
	es.composed = true
	es.trusted = trusted
	x, y := m.X, m.Y
	// A synthetic pointer event (click(), keyboard activation) has no
	// position: its coordinates stay 0.
	if x == 0 && y == 0 && n != nil && trusted {
		b := c.box(n)
		x, y = b.x+b.w/2, b.y+b.h/2
	}
	set := func(k string, v any) { es.fields[k] = toValue(c.realm, v) }
	for _, k := range []string{"clientX", "x", "pageX", "screenX"} {
		set(k, x)
	}
	for _, k := range []string{"clientY", "y", "pageY", "screenY"} {
		set(k, y)
	}
	if n != nil {
		b := c.box(n)
		set("offsetX", x-b.x)
		set("offsetY", y-b.y)
	}
	set("button", m.Button)
	set("buttons", m.Buttons)
	detail := m.ClickCount
	if detail == 0 && (typ == "click" || typ == "mousedown" || typ == "mouseup") {
		detail = 1
	}
	set("detail", detail)
	set("view", c.window)
	set("altKey", m.Modifiers&1 != 0)
	set("ctrlKey", m.Modifiers&2 != 0)
	set("metaKey", m.Modifiers&4 != 0)
	set("shiftKey", m.Modifiers&8 != 0)
	if class == "PointerEvent" && m.synthetic {
		set("pointerId", -1)
		set("pointerType", "")
	} else if class == "PointerEvent" {
		set("pointerId", 1)
		set("pointerType", "mouse")
		set("isPrimary", true)
		if typ == "pointerdown" {
			set("pressure", 0.5)
		}
	}
	return ev
}

// clickFromScript implements HTMLElement.click().
func (c *Context) clickFromScript(n *html.Node) {
	// A disabled fieldset is not itself a disabled form control.
	if isFormControl(n) && !isTag(n, "fieldset") && c.isDisabled(n) {
		return
	}
	if c.clicking[n] {
		return
	}
	c.clicking[n] = true
	defer delete(c.clicking, n)
	c.dispatchClick(n, MouseInit{synthetic: true}, false)
}

// keyboardClick fires the trusted click of a keyboard activation.
func (c *Context) keyboardClick(n *html.Node) {
	if isFormControl(n) && c.isDisabled(n) || c.clicking[n] {
		return
	}
	c.clicking[n] = true
	defer delete(c.clicking, n)
	c.dispatchClick(n, MouseInit{synthetic: true}, true)
}

// dispatchClick fires a click event; dispatch runs the activation behavior
// (legacy-pre-activation, activation and canceled-activation steps) of the
// activation target on the event's path (js_events.go, events_activation.go).
func (c *Context) dispatchClick(n *html.Node, m MouseInit, trusted bool) {
	ev := c.mouseEvent("PointerEvent", "click", n, m, trusted)
	c.dispatch(c.wrap(n).Object(), ev)
}

func (c *Context) activationTarget(n *html.Node) *html.Node {
	for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
		switch {
		case isTag(p, "a", "area") && hasAttr(p, "href"):
			return p
		case isTag(p, "button"):
			if c.isDisabled(p) {
				return nil
			}
			return p
		case isTag(p, "input"):
			if c.isDisabled(p) {
				return nil
			}
			return p
		case isTag(p, "label"):
			return p
		case isTag(p, "summary"):
			if d := p.Parent; d != nil && isTag(d, "details") && firstChildTag(d, "summary") == p {
				return p
			}
		}
	}
	return nil
}

func (c *Context) activate(act, target *html.Node, checkedChanged bool) {
	c.popoverTargetActivation(act, target) // popovertarget invokers (popover.go)
	switch {
	case isTag(act, "input"):
		switch inputType(act) {
		case "checkbox", "radio":
			if checkedChanged && c.isConnected(act) {
				c.fireInputEvent(act, "input", "", "")
				c.dispatchSimple(c.wrap(act), "change", true, false)
			}
		case "submit", "image":
			if f := c.formOwner(act); f != nil {
				c.requestSubmit(f, act)
			}
		case "reset":
			if f := c.formOwner(act); f != nil {
				c.resetForm(f)
			}
		}
	case isTag(act, "button"):
		switch strings.ToLower(attr(act, "type")) {
		case "reset":
			if f := c.formOwner(act); f != nil {
				c.resetForm(f)
			}
		case "button":
		default:
			if f := c.formOwner(act); f != nil {
				c.requestSubmit(f, act)
			}
		}
	case isTag(act, "a", "area"):
		c.followLink(act)
	case isTag(act, "label"):
		ctl := c.labelControl(act)
		if ctl != nil && !containsNode(ctl, target) && target != ctl {
			c.clickFromScript(ctl)
			c.focus(ctl)
		}
	case isTag(act, "summary"):
		d := act.Parent
		if hasAttr(d, "open") {
			c.removeAttribute(d, "open")
		} else {
			c.setAttribute(d, "open", "")
		}
		dn := d
		c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
			c.dispatchSimple(c.wrap(dn), "toggle", false, false)
			return js.Undefined, nil
		}), 0, false, nil)
	}
}

func (c *Context) followLink(a *html.Node) {
	href, ok := getAttr(a, "href")
	if !ok {
		return
	}
	u, err := c.resolve(href)
	if err != nil {
		return
	}
	if hasAttr(a, "download") && u.Scheme != "javascript" {
		return // downloads aren't navigations (javascript: URLs still run)
	}
	// target=_blank and unknown names open a popup (frames.go), which
	// emits WindowOpenEvent.
	c.navigateTarget(c.hyperlinkTarget(a, "target"), &navRequest{url: u, method: http.MethodGet, referrer: c.url.String(), histIndex: -1,
		initiator: c, source: a, emptyFragment: u.Fragment == "" && strings.HasSuffix(strings.TrimSpace(attr(a, "href")), "#")})
}

func (c *Context) fireInputEvent(n *html.Node, typ, inputType, data string) bool {
	ev := c.newEventObject("InputEvent", typ, true, typ == "beforeinput")
	c.events[ev].composed = true
	c.setEventField(ev, "inputType", inputType)
	if data != "" {
		c.setEventField(ev, "data", data)
	}
	return c.dispatch(c.wrap(n).Object(), ev)
}

// ---------------------------------------------------------------------------
// Automation entry points (call on the event loop, e.g. from Page.Do)

// Click performs a trusted mouse click on n, as a user would.
func (c *Context) Click(n *html.Node) {
	if n == nil || n.Type != html.ElementNode {
		return
	}
	b := c.box(n)
	m := MouseInit{X: b.x + b.w/2, Y: b.y + b.h/2, ClickCount: 1}
	c.MouseEvent("mouseMoved", m)
	c.mouseAt(n, "pressed", m, inputRoute{root: c})
	c.mouseAt(n, "released", m, inputRoute{root: c})
}

// MouseEvent handles a CDP-style mouse event (mouseMoved, mousePressed,
// mouseReleased, mouseWheel) at a point of the synthetic layout.
func (c *Context) MouseEvent(kind string, m MouseInit) {
	if c.dragInput(kind, m) {
		return
	}
	c.mouseInput(kind, m, inputRoute{root: c})
	if kind == "mouseMoved" {
		c.dragMoved(m)
	}
}

// inputRoute is the document pointer input entered (root) and the origin
// of the document it was routed to in root's viewport.
type inputRoute struct {
	root   *Context
	ox, oy float64
}

// frameDoc returns the document of a frame element whose content is under
// the pointer, and the origin of its viewport in c's.
func (c *Context) frameDoc(n *html.Node) (*Context, float64, float64) {
	if n == nil || !isFrameElement(n) {
		return nil, 0, 0
	}
	f := c.frameOf(n)
	if f == nil || f.ctx == nil || f.ctx.disposed || f.ctx.realm == nil || f.ctx.doc == nil {
		return nil, 0, 0
	}
	b := c.box(n)
	ox, oy := b.x, b.y
	if lb := c.lyBox(n); lb != nil {
		ox += lb.Border[layout.Left] + lb.Padding[layout.Left]
		oy += lb.Border[layout.Top] + lb.Padding[layout.Top]
	}
	return f.ctx, ox, oy
}

// mouseInput delivers pointer input at a point of c's viewport to the
// innermost document under it: over a frame, the frame's document gets the
// input (and the frame element only the boundary events). A release goes
// to the document that got the press.
func (c *Context) mouseInput(kind string, m MouseInit, in inputRoute) {
	if kind == "mouseReleased" && c.pressFrame != nil {
		fe := c.pressFrame
		c.pressFrame = nil
		if ch, ox, oy := c.frameDoc(fe); ch != nil && ch == c.pressDoc {
			m.X, m.Y = m.X-ox, m.Y-oy
			ch.mouseInput(kind, m, inputRoute{in.root, in.ox + ox, in.oy + oy})
			return
		}
	}
	target := c.hitTest(m.X, m.Y)
	if target == nil {
		if kind == "mouseMoved" && c.hoverDoc != nil {
			c.hoverDoc.pointerLeft(m)
			c.hoverDoc = nil
		}
		return
	}
	child, ox, oy := c.frameDoc(target)
	cm := m
	cm.X, cm.Y = m.X-ox, m.Y-oy
	cin := inputRoute{in.root, in.ox + ox, in.oy + oy}
	switch kind {
	case "mouseMoved":
		if c.hoverDoc != nil && c.hoverDoc != child {
			c.hoverDoc.pointerLeft(m)
			c.hoverDoc = nil
		}
		if target != c.hovered {
			if c.hovered != nil && c.isConnected(c.hovered) {
				c.dispatch(c.wrap(c.hovered).Object(), c.mouseEvent("PointerEvent", "pointerout", c.hovered, m, true))
				c.dispatch(c.wrap(c.hovered).Object(), c.mouseEvent("MouseEvent", "mouseout", c.hovered, m, true))
				c.dispatch(c.wrap(c.hovered).Object(), c.mouseEvent("MouseEvent", "mouseleave", c.hovered, m, true))
			}
			c.hovered = target
			c.dispatch(c.wrap(target).Object(), c.mouseEvent("PointerEvent", "pointerover", target, m, true))
			c.dispatch(c.wrap(target).Object(), c.mouseEvent("MouseEvent", "mouseover", target, m, true))
			c.dispatch(c.wrap(target).Object(), c.mouseEvent("MouseEvent", "mouseenter", target, m, true))
		}
		if child != nil {
			c.hoverDoc = child
			child.mouseInput(kind, cm, cin)
			return
		}
		c.dispatch(c.wrap(target).Object(), c.mouseEvent("PointerEvent", "pointermove", target, m, true))
		c.dispatch(c.wrap(target).Object(), c.mouseEvent("MouseEvent", "mousemove", target, m, true))
	case "mousePressed":
		if child != nil {
			c.pressFrame, c.pressDoc = target, child
			child.mouseInput(kind, cm, cin)
			// The frame's browsing context got the focus: its container is
			// this document's focused area.
			if m.Button == 0 && !c.disposed && c.focused != target && c.isFocusable(target) {
				c.focus(target)
			}
			return
		}
		c.mouseAt(target, "pressed", m, in)
	case "mouseReleased":
		c.mouseAt(target, "released", m, in)
	case "mouseWheel":
		if child != nil {
			child.mouseInput(kind, cm, cin)
			return
		}
		c.dispatch(c.wrap(target).Object(), c.mouseEvent("WheelEvent", "wheel", target, m, true))
	}
}

// pointerLeft fires the boundary events of the pointer leaving c's
// document (into its parent's).
func (c *Context) pointerLeft(m MouseInit) {
	if c.disposed || c.realm == nil {
		return
	}
	if c.hoverDoc != nil {
		c.hoverDoc.pointerLeft(m)
		c.hoverDoc = nil
	}
	if h := c.hovered; h != nil && c.isConnected(h) {
		c.dispatch(c.wrap(h).Object(), c.mouseEvent("PointerEvent", "pointerout", h, m, true))
		c.dispatch(c.wrap(h).Object(), c.mouseEvent("MouseEvent", "mouseout", h, m, true))
		c.dispatch(c.wrap(h).Object(), c.mouseEvent("MouseEvent", "mouseleave", h, m, true))
	}
	c.hovered = nil
}

func (c *Context) mouseAt(target *html.Node, phase string, m MouseInit, in inputRoute) {
	if phase == "pressed" {
		m.Buttons = 1
		if m.Button == 2 {
			m.Buttons = 2
		}
		c.pressed = target
		ok := c.dispatch(c.wrap(target).Object(), c.mouseEvent("PointerEvent", "pointerdown", target, m, true))
		ok = c.dispatch(c.wrap(target).Object(), c.mouseEvent("MouseEvent", "mousedown", target, m, true)) && ok
		*in.root.dragSlot() = nil
		if ok {
			c.dragPress(target, m, in)
			// Focus the nearest focusable ancestor, or blur.
			focused := false
			for p := target; p != nil && p.Type == html.ElementNode; p = p.Parent {
				if c.isFocusable(p) {
					c.focus(p)
					focused = true
					break
				}
			}
			if !focused && c.focused != nil {
				c.blur()
			}
		}
		return
	}
	*in.root.dragSlot() = nil
	c.dispatch(c.wrap(target).Object(), c.mouseEvent("PointerEvent", "pointerup", target, m, true))
	c.dispatch(c.wrap(target).Object(), c.mouseEvent("MouseEvent", "mouseup", target, m, true))
	pressed := c.pressed
	c.pressed = nil
	if pressed == nil {
		return
	}
	// The click goes to the common ancestor of press and release targets.
	clickTarget := target
	for clickTarget != nil && !containsNode(clickTarget, pressed) {
		clickTarget = clickTarget.Parent
	}
	if clickTarget == nil || clickTarget.Type != html.ElementNode {
		return
	}
	if isFormControl(clickTarget) && c.isDisabled(clickTarget) {
		return
	}
	if m.Button == 2 {
		c.dispatch(c.wrap(clickTarget).Object(), c.mouseEvent("PointerEvent", "contextmenu", clickTarget, m, true))
		return
	}
	if m.Button != 0 {
		c.dispatch(c.wrap(clickTarget).Object(), c.mouseEvent("PointerEvent", "auxclick", clickTarget, m, true))
		return
	}
	c.dispatchClick(clickTarget, m, true)
	if m.ClickCount == 2 {
		c.dispatch(c.wrap(clickTarget).Object(), c.mouseEvent("MouseEvent", "dblclick", clickTarget, m, true))
	}
}

// KeyInit describes a keyboard event.
type KeyInit struct {
	Key, Code string
	KeyCode   int
	Text      string
	Modifiers int
	Location  int
	Repeat    bool
}

func (c *Context) keyboardEvent(typ string, k KeyInit) *js.Object {
	ev := c.newEventObject("KeyboardEvent", typ, true, true)
	es := c.events[ev]
	es.composed = true
	set := func(name string, v any) { es.fields[name] = toValue(c.realm, v) }
	set("key", k.Key)
	set("code", k.Code)
	set("keyCode", k.KeyCode)
	set("which", k.KeyCode)
	set("location", k.Location)
	set("repeat", k.Repeat)
	set("view", c.window)
	if typ == "keypress" && len([]rune(k.Text)) > 0 {
		set("charCode", int([]rune(k.Text)[0]))
		set("keyCode", int([]rune(k.Text)[0]))
		set("which", int([]rune(k.Text)[0]))
	}
	set("altKey", k.Modifiers&1 != 0)
	set("ctrlKey", k.Modifiers&2 != 0)
	set("metaKey", k.Modifiers&4 != 0)
	set("shiftKey", k.Modifiers&8 != 0)
	return ev
}

func (c *Context) keyTarget() *html.Node {
	if c.focused != nil && c.isConnected(c.focused) {
		return c.focused
	}
	if b := docBody(c.doc); b != nil {
		return b
	}
	return documentElement(c.doc)
}

// KeyDown dispatches keydown (and keypress plus text insertion when the key
// produces text) to the focused element.
func (c *Context) KeyDown(k KeyInit) {
	// Escape cancels a drag, which has the input until it ends.
	if k.Key == "Escape" && c.cancelDrag() {
		return
	}
	t := c.keyTarget()
	if t == nil {
		return
	}
	ok := c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keydown", k))
	if !ok || c.disposed {
		return
	}
	if k.Text != "" && k.Modifiers&(2|4) == 0 {
		if !c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keypress", k)) {
			return
		}
		if k.Text == "\r" || k.Text == "\n" {
			c.enterKey(t)
			return
		}
		c.InsertText(k.Text)
		return
	}
	switch k.Key {
	case "Backspace":
		c.deleteText(t, true)
	case "Delete":
		c.deleteText(t, false)
	case "Enter":
		c.enterKey(t)
	case "Tab":
		c.moveFocus(k.Modifiers&8 != 0)
	case "ArrowLeft", "ArrowRight", "Home", "End":
		c.moveCaret(t, k.Key)
	case " ":
		if isTag(t, "button") || isCheckable(t) || isTag(t, "input") && slices.Contains([]string{"submit", "reset", "button", "image"}, inputType(t)) {
			c.keyboardClick(t)
		}
	}
}

// KeyUp dispatches keyup to the focused element.
func (c *Context) KeyUp(k KeyInit) {
	if t := c.keyTarget(); t != nil {
		c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keyup", k))
	}
}

// InsertText inserts text at the caret of the focused editable element,
// firing beforeinput and input.
func (c *Context) InsertText(text string) {
	t := c.keyTarget()
	if t == nil {
		return
	}
	if isTextLike(t) && !hasAttr(t, "readonly") && !c.isDisabled(t) {
		if !c.fireInputEvent(t, "beforeinput", "insertText", text) {
			return
		}
		val := toUTF16(c.controlValue(t))
		sel, ok := c.selection[t]
		if !ok {
			sel = [2]int{len(val), len(val)}
		}
		start, end := min(sel[0], len(val)), min(sel[1], len(val))
		ins := text
		if isTag(t, "input") {
			ins = strings.NewReplacer("\r", "", "\n", "").Replace(ins)
			if ml, ok := parseHTMLInt(attr(t, "maxlength")); ok && ml >= 0 {
				room := int(ml) - (len(val) - (end - start))
				if room <= 0 {
					return
				}
				if u := toUTF16(ins); len(u) > room {
					ins = fromUTF16(u[:room])
				}
			}
		}
		nv := fromUTF16(val[:start]) + ins + fromUTF16(val[end:])
		c.values[t] = nv
		pos := start + utf16Len(ins)
		c.selection[t] = [2]int{pos, pos}
		c.userValidity[t] = true
		c.mutationVersion++
		c.fireInputEvent(t, "input", "insertText", text)
		c.dirty[t] = true
		return
	}
	if c.isEditable(t) {
		if !c.fireInputEvent(t, "beforeinput", "insertText", text) {
			return
		}
		if last := t.LastChild; last != nil && last.Type == html.TextNode {
			c.setData(last, last.Data+text)
		} else {
			c.appendChild(t, newText(text))
		}
		c.fireInputEvent(t, "input", "insertText", text)
	}
}

func (c *Context) deleteText(t *html.Node, backward bool) {
	if !isTextLike(t) || hasAttr(t, "readonly") {
		return
	}
	val := toUTF16(c.controlValue(t))
	sel, ok := c.selection[t]
	if !ok {
		sel = [2]int{len(val), len(val)}
	}
	start, end := min(sel[0], len(val)), min(sel[1], len(val))
	if start == end {
		if backward && start > 0 {
			start--
		} else if !backward && end < len(val) {
			end++
		} else {
			return
		}
	}
	it := "deleteContentBackward"
	if !backward {
		it = "deleteContentForward"
	}
	if !c.fireInputEvent(t, "beforeinput", it, "") {
		return
	}
	c.values[t] = fromUTF16(val[:start]) + fromUTF16(val[end:])
	c.selection[t] = [2]int{start, start}
	c.dirty[t] = true
	c.mutationVersion++
	c.fireInputEvent(t, "input", it, "")
}

func (c *Context) moveCaret(t *html.Node, key string) {
	if !isTextLike(t) {
		return
	}
	l := utf16Len(c.controlValue(t))
	sel, ok := c.selection[t]
	if !ok {
		sel = [2]int{l, l}
	}
	p := sel[1]
	switch key {
	case "ArrowLeft":
		if p > 0 {
			p--
		}
	case "ArrowRight":
		if p < l {
			p++
		}
	case "Home":
		p = 0
	case "End":
		p = l
	}
	c.selection[t] = [2]int{p, p}
}

func (c *Context) enterKey(t *html.Node) {
	if isTag(t, "textarea") || (c.isEditable(t) && !isTag(t, "input")) {
		c.InsertText("\n")
		return
	}
	if isTag(t, "a") && hasAttr(t, "href") || isTag(t, "button") || isTag(t, "input") && slices.Contains([]string{"submit", "reset", "button", "image"}, inputType(t)) {
		c.keyboardClick(t)
		return
	}
	if isTag(t, "input") {
		c.commitChange(t)
		form := c.formOwner(t)
		if form == nil {
			return
		}
		// Implicit submission: click the default button, or submit.
		for _, n := range c.listedElements(form) {
			if c.isSubmitButton(n) {
				if !c.isDisabled(n) {
					c.clickFromScript(n)
				}
				return
			}
		}
		c.requestSubmit(form, nil)
	}
}

// commitChange fires change if the value was edited since focus.
func (c *Context) commitChange(n *html.Node) {
	if c.dirty[n] {
		delete(c.dirty, n)
		c.dispatchSimple(c.wrap(n), "change", true, false)
	}
}

func (c *Context) moveFocus(backward bool) {
	var focusables []*html.Node
	walkDescendants(c.doc, func(n *html.Node) bool {
		if n.Type == html.ElementNode && c.isFocusable(n) && c.isRendered(n) {
			if ti, ok := parseHTMLInt(attr(n, "tabindex")); !ok || ti >= 0 {
				focusables = append(focusables, n)
			}
		}
		return true
	})
	if len(focusables) == 0 {
		return
	}
	idx := -1
	for i, n := range focusables {
		if n == c.focused {
			idx = i
		}
	}
	if c.focused != nil {
		c.commitChange(c.focused)
	}
	if backward {
		idx--
		if idx < 0 {
			idx = len(focusables) - 1
		}
	} else {
		idx = (idx + 1) % len(focusables)
	}
	c.focus(focusables[idx])
}

// ---------------------------------------------------------------------------
// Same-document navigation

// fragmentNavigate navigates c's document to the fragment of u (a URL
// equal to the document's but for the fragment); see navigateFragment.
func (c *Context) fragmentNavigate(u *url.URL) {
	c.navigateFragment(&navRequest{url: u, method: http.MethodGet, histIndex: -1})
}

// Focus moves focus to n (if it is focusable), firing focus events.
func (c *Context) Focus(n *html.Node) { c.focus(n) }

// href is the document's URL as Location.href shows it (an empty fragment
// keeps its "#").
func (c *Context) href() string {
	if c.emptyFragment && c.url.Fragment == "" {
		return c.url.String() + "#"
	}
	return c.url.String()
}
