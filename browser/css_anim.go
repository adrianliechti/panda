package browser

// CSS animation events: animationstart, animationend and animationcancel
// follow the animations the cascade gives elements (no interpolation: only
// the timeline of each animation is kept).

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

type cssAnimation struct {
	name     string
	nth      int // occurrence of the name in the element's list
	created  time.Time
	delay    float64 // seconds
	duration float64 // seconds
	iters    float64 // +Inf when infinite
	started  bool
	ended    bool
	timer    int
}

type cssAnimState struct {
	anims     map[*html.Node][]*cssAnimation
	scheduled bool
}

func (c *Context) cssAnims() *cssAnimState {
	st := c.cssState()
	if st.anim == nil {
		st.anim = &cssAnimState{anims: map[*html.Node][]*cssAnimation{}}
	}
	return st.anim
}

// cssAnimSchedule queues an update of the running animations after a
// change that may affect styles.
func (c *Context) cssAnimSchedule() {
	if c.page == nil || c.disposed {
		return
	}
	st := c.cssState()
	if !st.animRules && (st.anim == nil || len(st.anim.anims) == 0) {
		return
	}
	a := c.cssAnims()
	if a.scheduled {
		return
	}
	a.scheduled = true
	c.page.post(func() {
		a.scheduled = false
		if !c.disposed {
			c.cssAnimUpdate()
		}
	})
}

// cssAnimCandidate reports whether a rule that sets animations may apply
// to n (a cheap filter before the cascade).
func (c *Context) cssAnimCandidate(n *html.Node, sc *cssScope, m *selMatcher) bool {
	if b := c.cssInlineBlock(n); b != nil {
		for _, d := range b.decls {
			if strings.HasPrefix(d.name, "animation") {
				return true
			}
		}
	}
	for _, i := range sc.animIdx {
		e := sc.entries[i]
		if e.pseudo == "" && c.cssEntryMatches(m, e, n) {
			return true
		}
	}
	return false
}

// cssAnimUpdate starts the animations elements gained and cancels the ones
// they lost.
func (c *Context) cssAnimUpdate() {
	a := c.cssAnims()
	found := map[*html.Node]bool{}
	var visit func(root *html.Node)
	visit = func(root *html.Node) {
		sc := c.cssScopeFor(root)
		var m *selMatcher
		for n := root.FirstChild; n != nil; {
			if n.Type == html.ElementNode {
				if sr := c.shadowRoots[n]; sr != nil {
					visit(sr)
				}
				if a.anims[n] != nil || len(sc.animIdx) > 0 || c.cssInlineBlock(n) != nil {
					if m == nil || len(a.anims[n]) == 0 {
						m = c.newSelMatcher(n, c.doc)
						if h := c.shadowHosts[root]; h != nil {
							m.host, m.hostRoot = h, root
						}
					}
					if a.anims[n] != nil || c.cssAnimCandidate(n, sc, m) {
						found[n] = true
						c.cssAnimElement(n, root)
					}
				}
			}
			// tree order, skipping template contents
			if n.FirstChild != nil && !isTag(n, "template") {
				n = n.FirstChild
				continue
			}
			for n != nil && n.NextSibling == nil {
				n = n.Parent
				if n == root || n == nil {
					n = nil
					break
				}
			}
			if n != nil {
				n = n.NextSibling
			}
		}
	}
	if c.doc != nil {
		visit(c.doc)
	}
	for n, list := range a.anims {
		if !found[n] {
			c.cssAnimSet(n, nil, list, c.isConnected(n))
		}
	}
}

// cssAnimElement reconciles one element's animations with its computed
// style.
func (c *Context) cssAnimElement(n, root *html.Node) {
	a := c.cssAnims()
	old := a.anims[n]
	if !c.isRendered(n) {
		c.cssAnimSet(n, nil, old, true)
		return
	}
	names := cssAnimList(c.cssProp(n, "animation-name"))
	if len(names) == 1 && names[0] == "none" {
		c.cssAnimSet(n, nil, old, true)
		return
	}
	durations := cssAnimList(c.cssProp(n, "animation-duration"))
	delays := cssAnimList(c.cssProp(n, "animation-delay"))
	counts := cssAnimList(c.cssProp(n, "animation-iteration-count"))
	pick := func(list []string, i int) string {
		if len(list) == 0 {
			return ""
		}
		return list[i%len(list)]
	}
	known := c.cssKeyframeNames(root)
	var next []*cssAnimation
	seen := map[string]int{}
	for i, name := range names {
		name = cssAnimName(name)
		if name == "" || name == "none" || !known[name] {
			continue
		}
		nth := seen[name]
		seen[name]++
		var cur *cssAnimation
		for _, o := range old {
			if o.name == name && o.nth == nth {
				cur = o
				break
			}
		}
		if cur == nil {
			cur = &cssAnimation{name: name, nth: nth, created: time.Now(),
				duration: cssSeconds(pick(durations, i)), delay: cssSeconds(pick(delays, i)), iters: 1}
			if s := pick(counts, i); s == "infinite" {
				cur.iters = math.Inf(1)
			} else if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
				cur.iters = f
			}
			c.cssAnimStart(n, cur)
		}
		next = append(next, cur)
	}
	c.cssAnimSet(n, next, old, true)
}

// cssAnimSet replaces an element's animations, cancelling the dropped
// ones.
func (c *Context) cssAnimSet(n *html.Node, next, old []*cssAnimation, events bool) {
	a := c.cssAnims()
	for _, o := range old {
		kept := false
		for _, x := range next {
			if x == o {
				kept = true
			}
		}
		if kept {
			continue
		}
		if o.timer != 0 {
			c.clearTimer(o.timer)
			o.timer = 0
		}
		if events && !o.ended && o.started {
			elapsed := math.Max(0, time.Since(o.created).Seconds()-o.delay)
			c.cssAnimEvent(n, "animationcancel", o.name, math.Round(elapsed*1e6)/1e6)
		}
	}
	if len(next) == 0 {
		delete(a.anims, n)
	} else {
		a.anims[n] = next
	}
}

// cssAnimStart schedules an animation's start and end events.
func (c *Context) cssAnimStart(n *html.Node, an *cssAnimation) {
	startIn := math.Max(an.delay, 0)
	elapsedStart := math.Max(-an.delay, 0)
	c.cssAnimTimer(an, startIn, func() {
		an.started = true
		c.cssAnimEvent(n, "animationstart", an.name, elapsedStart)
		if math.IsInf(an.iters, 1) {
			return
		}
		total := an.duration * an.iters
		c.cssAnimTimer(an, math.Max(0, total-elapsedStart), func() {
			an.ended = true
			c.cssAnimEvent(n, "animationend", an.name, total)
		})
	})
}

func (c *Context) cssAnimTimer(an *cssAnimation, secs float64, fn func()) {
	f := c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		an.timer = 0
		fn()
		return goja.Undefined()
	})
	an.timer = c.addTimer(f, time.Duration(secs*float64(time.Second)), false, nil)
}

func (c *Context) cssAnimEvent(n *html.Node, typ, name string, elapsed float64) {
	if !c.isConnected(n) {
		return
	}
	ev := c.newEventObject("AnimationEvent", typ, true, true)
	c.setEventField(ev, "animationName", name)
	c.setEventField(ev, "elapsedTime", elapsed)
	c.setEventField(ev, "pseudoElement", "")
	if t, ok := c.wrap(n).(*goja.Object); ok {
		c.dispatch(t, ev)
	}
}

// cssKeyframeNames lists the @keyframes names usable in a tree.
func (c *Context) cssKeyframeNames(root *html.Node) map[string]bool {
	out := map[string]bool{}
	for r := root; r != nil; {
		for _, k := range c.cssScopeFor(r).keyframes {
			out[cssAnimName(k.name)] = true
		}
		h := c.shadowHosts[r]
		if h == nil {
			break
		}
		r = rootOf(h)
	}
	return out
}

func cssAnimList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// cssAnimName unquotes a keyframes name.
func cssAnimName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// cssSeconds parses a <time>.
func cssSeconds(s string) float64 {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasSuffix(s, "ms"):
		f, _ := strconv.ParseFloat(strings.TrimSuffix(s, "ms"), 64)
		return f / 1000
	case strings.HasSuffix(s, "s"):
		f, _ := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64)
		return f
	}
	return 0
}
