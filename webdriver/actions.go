package webdriver

import (
	"encoding/json"
	"math"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"panda/browser"
	"panda/js"
)

// inputState holds the session's input sources (Perform Actions).
type inputState struct {
	mu      sync.Mutex
	sources map[string]*source
	order   []string
}

type source struct {
	typ         string // key, pointer, wheel, none
	pointerType string
	kb          keyboard
	x, y        float64
	pressed     []int // pointer buttons held
	lastDown    time.Time
	lastX       float64
	lastY       float64
	lastButton  int
	clicks      int
}

func newInputState() *inputState { return &inputState{sources: map[string]*source{}} }

func (in *inputState) modifiers() int {
	m := 0
	for _, s := range in.sources {
		m |= s.kb.mods
	}
	return m
}

type action struct {
	typ            string
	duration       int64
	value          string
	button         int
	x, y           float64
	deltaX, deltaY float64
	origin         string // "viewport", "pointer" or an element id
}

type actionSeq struct {
	typ, id, pointerType string
	actions              []action
}

// parseActions validates an actions payload ("extract an action sequence").
func parseActions(raw json.RawMessage) ([]actionSeq, error) {
	bad := func(format string, args ...any) error {
		return errorf(errInvalidArgument, "invalid argument: "+format, args...)
	}
	var seqs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &seqs); err != nil {
		return nil, bad("actions must be an array of objects")
	}
	var out []actionSeq
	for _, s := range seqs {
		var seq actionSeq
		_ = json.Unmarshal(s["type"], &seq.typ)
		_ = json.Unmarshal(s["id"], &seq.id)
		switch seq.typ {
		case "none", "key", "pointer", "wheel":
		default:
			return nil, bad("unknown input source type %q", seq.typ)
		}
		if seq.id == "" {
			return nil, bad("an input source needs an id")
		}
		if seq.typ == "pointer" {
			seq.pointerType = "mouse"
			var params struct {
				PointerType string `json:"pointerType"`
			}
			if p, ok := s["parameters"]; ok && string(p) != "null" {
				if err := json.Unmarshal(p, &params); err != nil {
					return nil, bad("pointer parameters must be an object")
				}
				if params.PointerType != "" {
					seq.pointerType = params.PointerType
				}
			}
			if seq.pointerType != "mouse" && seq.pointerType != "pen" && seq.pointerType != "touch" {
				return nil, bad("unknown pointer type %q", seq.pointerType)
			}
		}
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(s["actions"], &items); err != nil {
			return nil, bad("the actions of %s must be an array of objects", seq.id)
		}
		for _, it := range items {
			a, err := parseAction(seq.typ, it)
			if err != nil {
				return nil, err
			}
			seq.actions = append(seq.actions, a)
		}
		out = append(out, seq)
	}
	return out, nil
}

func parseAction(srcType string, it map[string]json.RawMessage) (action, error) {
	bad := func(format string, args ...any) (action, error) {
		return action{}, errorf(errInvalidArgument, "invalid argument: "+format, args...)
	}
	var a action
	_ = json.Unmarshal(it["type"], &a.typ)
	num := func(k string, integer bool) (float64, bool, error) {
		raw, ok := it[k]
		if !ok || string(raw) == "null" {
			return 0, false, nil
		}
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil || (integer && v != math.Trunc(v)) {
			return 0, false, errorf(errInvalidArgument, "invalid argument: %s must be a number", k)
		}
		return v, true, nil
	}
	if d, ok, err := num("duration", true); err != nil {
		return a, err
	} else if ok {
		if d < 0 {
			return bad("duration must not be negative")
		}
		a.duration = int64(d)
	}
	valid := map[string][]string{
		"none":    {"pause"},
		"key":     {"pause", "keyDown", "keyUp"},
		"pointer": {"pause", "pointerDown", "pointerUp", "pointerMove", "pointerCancel"},
		"wheel":   {"pause", "scroll"},
	}
	ok := false
	for _, t := range valid[srcType] {
		ok = ok || t == a.typ
	}
	if !ok {
		return bad("unknown %s action %q", srcType, a.typ)
	}
	switch a.typ {
	case "keyDown", "keyUp":
		if err := json.Unmarshal(it["value"], &a.value); err != nil || !singleGrapheme(a.value) {
			return bad("the value of a %s action must be a single key", a.typ)
		}
	case "pointerDown", "pointerUp":
		b, has, err := num("button", true)
		if err != nil || !has || b < 0 {
			return bad("the button of a %s action must be a non-negative integer", a.typ)
		}
		a.button = int(b)
	case "pointerMove", "scroll":
		var err error
		if a.x, _, err = num("x", false); err != nil {
			return a, err
		}
		if a.y, _, err = num("y", false); err != nil {
			return a, err
		}
		if a.typ == "scroll" {
			if a.deltaX, _, err = num("deltaX", false); err != nil {
				return a, err
			}
			if a.deltaY, _, err = num("deltaY", false); err != nil {
				return a, err
			}
		}
		a.origin = "viewport"
		if raw, ok := it["origin"]; ok && string(raw) != "null" {
			var s string
			var ref map[string]any
			if json.Unmarshal(raw, &s) == nil {
				if s != "viewport" && s != "pointer" {
					return bad("unknown origin %q", s)
				}
				if s == "pointer" && a.typ == "scroll" {
					return bad("a scroll cannot have the pointer as origin")
				}
				a.origin = s
			} else if json.Unmarshal(raw, &ref) == nil {
				id, _ := ref[elementKey].(string)
				if ref["type"] == "element" { // BiDi: {type: "element", element: {sharedId}}
					el, _ := ref["element"].(map[string]any)
					id, _ = el["sharedId"].(string)
				}
				if id == "" {
					return bad("origin must be \"viewport\", \"pointer\" or an element reference")
				}
				a.origin = id
			}
		}
	}
	return a, nil
}

func performActions(_ *Server, ss *Session, r *request) (any, error) {
	raw, ok := r.body["actions"]
	if !ok {
		return nil, errorf(errInvalidArgument, "missing 'actions'")
	}
	seqs, err := parseActions(raw)
	if err != nil {
		return nil, err
	}
	if err := ss.runActions(ss.input, seqs, ss.inContext); err != nil {
		if err == errPromptOpened {
			return nil, nil
		}
		return nil, err
	}
	ss.settleAfterInput()
	return nil, nil
}

// runActions performs action sequences tick by tick, each tick in exec.
func (ss *Session) runActions(in *inputState, seqs []actionSeq, exec func(func(c *browser.Context) error) error) error {
	in.mu.Lock()
	for _, seq := range seqs {
		if s, ok := in.sources[seq.id]; ok {
			if s.typ != seq.typ || (seq.typ == "pointer" && s.pointerType != seq.pointerType) {
				in.mu.Unlock()
				return errorf(errInvalidArgument, "invalid argument: input source %s changed its type", seq.id)
			}
			continue
		}
		in.sources[seq.id] = &source{typ: seq.typ, pointerType: seq.pointerType}
		in.order = append(in.order, seq.id)
	}
	in.mu.Unlock()

	ticks := 0
	for _, seq := range seqs {
		ticks = max(ticks, len(seq.actions))
	}
	for i := 0; i < ticks; i++ {
		start := time.Now()
		var wait int64
		for _, seq := range seqs {
			if i < len(seq.actions) {
				a := seq.actions[i]
				if a.typ == "pause" || a.typ == "pointerMove" || a.typ == "scroll" {
					wait = max(wait, a.duration)
				}
			}
		}
		err := exec(func(c *browser.Context) error {
			in.mu.Lock()
			defer in.mu.Unlock()
			for _, seq := range seqs {
				if i >= len(seq.actions) || c.Disposed() {
					continue
				}
				if err := ss.dispatch(c, in, in.sources[seq.id], seq.actions[i]); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if d := ms(wait) - time.Since(start); d > 0 {
			time.Sleep(d)
		}
	}
	return nil
}

// buttonsMask is MouseEvent.buttons for the pressed buttons.
func (s *source) buttonsMask() int {
	m := 0
	for _, b := range s.pressed {
		switch b {
		case 0:
			m |= 1
		case 1:
			m |= 4
		case 2:
			m |= 2
		default:
			m |= 1 << b
		}
	}
	return m
}

func (s *source) isPressed(b int) bool {
	for _, x := range s.pressed {
		if x == b {
			return true
		}
	}
	return false
}

func (ss *Session) dispatch(c *browser.Context, in *inputState, src *source, a action) error {
	switch a.typ {
	case "pause":
	case "keyDown":
		ss.keyDown(c, &src.kb, a.value)
	case "keyUp":
		ss.keyUp(c, &src.kb, a.value)
	case "pointerMove":
		x, y, err := ss.origin(c, src, a)
		if err != nil {
			return err
		}
		c.MouseEvent("mouseMoved", browser.MouseInit{X: x, Y: y, Buttons: src.buttonsMask(), Modifiers: in.modifiers()})
		src.x, src.y = x, y
	case "pointerDown":
		if src.isPressed(a.button) {
			return nil
		}
		src.pressed = append(src.pressed, a.button)
		now := time.Now()
		if now.Sub(src.lastDown) < 500*time.Millisecond && math.Abs(src.x-src.lastX) <= 4 && math.Abs(src.y-src.lastY) <= 4 && a.button == src.lastButton {
			src.clicks++
		} else {
			src.clicks = 1
		}
		src.lastDown, src.lastX, src.lastY, src.lastButton = now, src.x, src.y, a.button
		c.MouseEvent("mousePressed", browser.MouseInit{X: src.x, Y: src.y, Button: a.button, Buttons: src.buttonsMask(),
			ClickCount: src.clicks, Modifiers: in.modifiers()})
	case "pointerUp":
		if !src.isPressed(a.button) {
			return nil
		}
		for i, b := range src.pressed {
			if b == a.button {
				src.pressed = append(src.pressed[:i], src.pressed[i+1:]...)
				break
			}
		}
		c.MouseEvent("mouseReleased", browser.MouseInit{X: src.x, Y: src.y, Button: a.button, Buttons: src.buttonsMask(),
			ClickCount: max(src.clicks, 1), Modifiers: in.modifiers()})
	case "pointerCancel":
		src.pressed = nil
	case "scroll":
		x, y, err := ss.origin(c, src, a)
		if err != nil {
			return err
		}
		target := c.HitTest(x, y)
		this := js.Undefined
		if target != nil {
			this = c.Wrap(target)
		}
		if _, err := c.CallFunction(wheelJS, this, js.Number(x), js.Number(y), js.Number(a.deltaX), js.Number(a.deltaY),
			js.Number(float64(in.modifiers()))); err != nil {
			return asError(err)
		}
	}
	return nil
}

// origin computes the target point of a pointerMove or scroll action.
func (ss *Session) origin(c *browser.Context, src *source, a action) (float64, float64, error) {
	x, y := a.x, a.y
	switch a.origin {
	case "viewport":
	case "pointer":
		x, y = src.x+a.x, src.y+a.y
	default:
		n, err := ss.element(c, a.origin)
		if err != nil {
			return 0, 0, err
		}
		cx, cy, _, err := inViewCenter(c, n)
		if err != nil {
			return 0, 0, err
		}
		x, y = cx+a.x, cy+a.y
	}
	vw, vh := viewportSize(c)
	if x < 0 || y < 0 || x >= vw || y >= vh {
		return 0, 0, errorf(errMoveTargetOutOfBounds, "move target out of bounds: (%v, %v) is outside the viewport (%vx%v)", x, y, vw, vh)
	}
	return x, y, nil
}

func viewportSize(c *browser.Context) (float64, float64) {
	v, err := c.Evaluate("[window.innerWidth, window.innerHeight]")
	if err == nil {
		if f := numbers(v); len(f) == 2 && f[0] > 0 && f[1] > 0 {
			return f[0], f[1]
		}
	}
	o := c.Page().Browser().Options()
	return float64(o.ViewportWidth), float64(o.ViewportHeight)
}

// wheelJS dispatches a wheel event at this (the element at the point) and,
// unless canceled, scrolls the nearest scrollable ancestor or the window.
const wheelJS = `function (x, y, dx, dy, mods) {
	const t = this || document.scrollingElement || document.documentElement;
	const init = {bubbles: true, cancelable: true, composed: true, view: window, clientX: x, clientY: y,
		screenX: x, screenY: y, deltaX: dx, deltaY: dy, deltaZ: 0, deltaMode: 0,
		altKey: !!(mods & 1), ctrlKey: !!(mods & 2), metaKey: !!(mods & 4), shiftKey: !!(mods & 8)};
	let ev;
	try { ev = new WheelEvent('wheel', init); } catch (e) { ev = new Event('wheel', init); }
	if (t && !t.dispatchEvent(ev)) return;
	for (let el = t; el && el.nodeType === 1; el = el.parentElement) {
		if (el === document.scrollingElement || el === document.body || el === document.documentElement) break;
		const cs = getComputedStyle(el);
		const sy = dy && el.scrollHeight > el.clientHeight && /(auto|scroll|overlay)/.test(cs.overflowY);
		const sx = dx && el.scrollWidth > el.clientWidth && /(auto|scroll|overlay)/.test(cs.overflowX);
		if (sx || sy) { el.scrollBy(dx, dy); return; }
	}
	window.scrollBy(dx, dy);
}`

func releaseActions(_ *Server, ss *Session, _ *request) (any, error) {
	err := ss.release(ss.input, ss.inContext)
	if err == errPromptOpened {
		return nil, nil
	}
	return nil, err
}

// release releases the pressed keys and buttons of an input state.
func (ss *Session) release(in *inputState, exec func(func(c *browser.Context) error) error) error {
	return exec(func(c *browser.Context) error {
		in.mu.Lock()
		defer in.mu.Unlock()
		for i := len(in.order) - 1; i >= 0; i-- {
			src := in.sources[in.order[i]]
			if src == nil || c.Disposed() {
				continue
			}
			switch src.typ {
			case "key":
				ss.releaseAll(c, &src.kb)
			case "pointer":
				for len(src.pressed) > 0 {
					b := src.pressed[len(src.pressed)-1]
					src.pressed = src.pressed[:len(src.pressed)-1]
					c.MouseEvent("mouseReleased", browser.MouseInit{X: src.x, Y: src.y, Button: b, Buttons: src.buttonsMask()})
				}
			}
		}
		in.sources = map[string]*source{}
		in.order = nil
		return nil
	})
}

// singleGrapheme reports whether s is one grapheme cluster (approximately:
// a base character followed by combining marks, joiners, variation
// selectors and emoji modifiers, or a regional indicator pair).
func singleGrapheme(s string) bool {
	if s == "" {
		return false
	}
	first, n := utf8.DecodeRuneInString(s)
	rest := s[n:]
	if rest == "" {
		return true
	}
	if isRegional(first) {
		r, m := utf8.DecodeRuneInString(rest)
		if isRegional(r) && len(rest) == m {
			return true
		}
	}
	join := false
	for _, r := range rest {
		switch {
		case join: // the character after a zero width joiner
			join = false
		case r == 0x200D:
			join = true
		case unicode.Is(unicode.M, r), r >= 0xFE00 && r <= 0xFE0F, r >= 0x1F3FB && r <= 0x1F3FF, r >= 0xE0020 && r <= 0xE007F:
		default:
			return false
		}
	}
	return !join
}

func isRegional(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }
