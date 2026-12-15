package oldre_tmp

import "unicode"

// Regexp is a compiled ECMAScript regular expression.
type Regexp struct {
	prog    matchFn
	ngroups int
	names   []string
	flags   Flags
	first   int // literal first code unit, or -1
}

// NumGroups returns the number of capturing groups.
func (re *Regexp) NumGroups() int { return re.ngroups }

// GroupNames returns the group names indexed by group number (index 0 and
// unnamed groups are "").
func (re *Regexp) GroupNames() []string { return re.names }

// HasNamedGroups reports whether any group is named.
func (re *Regexp) HasNamedGroups() bool {
	for _, n := range re.names {
		if n != "" {
			return true
		}
	}
	return false
}

type state struct {
	in      []uint16
	caps    []int
	steps   int
	check   func()
	unicode bool
}

func (s *state) tick() {
	s.steps++
	if s.steps&0x3fff == 0 && s.check != nil {
		s.check()
	}
}

type cont func(pos int) bool
type matchFn func(s *state, pos int, k cont) bool

// Compile compiles a pattern (UTF-16 code units) with the given flags.
func Compile(pattern []uint16, flags string) (*Regexp, error) {
	f, err := ParseFlags(flags)
	if err != nil {
		return nil, err
	}
	n, p, err := parse(pattern, f)
	if err != nil {
		return nil, err
	}
	c := &compiler{unicode: f.Unicode || f.UnicodeSets}
	re := &Regexp{ngroups: p.ngroups, names: p.names[:p.ngroups+1], flags: f, first: -1}
	re.prog = c.compile(n, f, false)
	if !f.IgnoreCase {
		re.first = literalFirst(n)
	}
	return re, nil
}

func literalFirst(n *node) int {
	switch n.kind {
	case nChar:
		if n.c < 0xd800 || (n.c >= 0xe000 && n.c <= 0xffff) {
			return int(n.c)
		}
	case nSeq:
		if len(n.subs) > 0 {
			return literalFirst(n.subs[0])
		}
	case nGroup:
		return literalFirst(n.subs[0])
	case nRepeat:
		if n.min > 0 {
			return literalFirst(n.subs[0])
		}
	}
	return -1
}

// Match runs the matcher starting at index start (trying successive
// positions unless sticky). It returns the capture array (2*(n+1) ints,
// -1 for unmatched) or nil. check, if non-nil, is called periodically
// during matching (used for interrupts); it may panic to abort.
//
// A compiled Regexp is immutable and may be used concurrently.
func (re *Regexp) Match(input []uint16, start int, sticky bool, check func()) []int {
	s := &state{in: input, caps: make([]int, 2*(re.ngroups+1)), check: check, unicode: re.flags.Unicode || re.flags.UnicodeSets}
	for i := start; i <= len(input); {
		if re.first >= 0 && !sticky {
			// skip to the next occurrence of the literal first unit
			j := i
			for j < len(input) && input[j] != uint16(re.first) {
				j++
			}
			if j >= len(input) {
				return nil
			}
			i = j
		}
		for k := range s.caps {
			s.caps[k] = -1
		}
		end := -1
		if re.prog(s, i, func(e int) bool { end = e; return true }) {
			s.caps[0] = i
			s.caps[1] = end
			return s.caps
		}
		if sticky {
			return nil
		}
		if s.unicode && i+1 < len(input) && isHigh(input[i]) && isLow(input[i+1]) {
			i += 2
		} else {
			i++
		}
	}
	return nil
}

func isHigh(c uint16) bool { return c >= 0xd800 && c <= 0xdbff }
func isLow(c uint16) bool  { return c >= 0xdc00 && c <= 0xdfff }

func (s *state) readFwd(pos int) (rune, int) {
	if pos >= len(s.in) {
		return -1, 0
	}
	c := s.in[pos]
	if s.unicode && isHigh(c) && pos+1 < len(s.in) && isLow(s.in[pos+1]) {
		return 0x10000 + (rune(c)-0xd800)<<10 + rune(s.in[pos+1]-0xdc00), 2
	}
	return rune(c), 1
}

func (s *state) readBack(pos int) (rune, int) {
	if pos <= 0 || pos > len(s.in) {
		return -1, 0
	}
	c := s.in[pos-1]
	if s.unicode && isLow(c) && pos-2 >= 0 && isHigh(s.in[pos-2]) {
		return 0x10000 + (rune(s.in[pos-2])-0xd800)<<10 + rune(c-0xdc00), 2
	}
	return rune(c), 1
}

type compiler struct {
	unicode bool
}

// canonicalize implements §22.2.2.7.3 Canonicalize.
func canonicalize(c rune, unicodeMode bool) rune {
	if c < 128 {
		if c >= 'a' && c <= 'z' {
			return c - 32
		}
		if !unicodeMode {
			return c
		}
	}
	if unicodeMode {
		// simple case folding: use the smallest member of the case orbit
		// as the canonical representative
		m := c
		for f := unicode.SimpleFold(c); f != c; f = unicode.SimpleFold(f) {
			if f < m {
				m = f
			}
		}
		if m >= 'a' && m <= 'z' {
			m -= 32
		}
		return m
	}
	if c >= 0xd800 && c <= 0xdfff {
		return c
	}
	u := unicode.ToUpper(c)
	if special, ok := upperSpecial[c]; ok {
		_ = special
		return c
	}
	if c >= 128 && u < 128 {
		return c
	}
	return u
}

// characters whose full uppercase mapping is not a single code point
var upperSpecial = map[rune]bool{
	0xdf: true, 0x149: true, 0x1f0: true, 0x390: true, 0x3b0: true, 0x587: true, 0x1e96: true, 0x1e97: true,
	0x1e98: true, 0x1e99: true, 0x1e9a: true, 0xfb00: true, 0xfb01: true, 0xfb02: true, 0xfb03: true, 0xfb04: true,
	0xfb05: true, 0xfb06: true, 0xfb13: true, 0xfb14: true, 0xfb15: true, 0xfb16: true, 0xfb17: true,
}

func isLineTerm(c uint16) bool { return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029 }

func (c *compiler) compile(n *node, f Flags, back bool) matchFn {
	switch n.kind {
	case nEmpty:
		return func(s *state, pos int, k cont) bool { return k(pos) }
	case nChar, nSet, nAny:
		if n.kind == nSet && len(n.set.strs) > 0 {
			return c.compileStringSet(n.set, f, back)
		}
		test := c.charTest(n, f)
		if back {
			return func(s *state, pos int, k cont) bool {
				s.tick()
				ch, w := s.readBack(pos)
				if w == 0 || !test(ch) {
					return false
				}
				return k(pos - w)
			}
		}
		return func(s *state, pos int, k cont) bool {
			s.tick()
			ch, w := s.readFwd(pos)
			if w == 0 || !test(ch) {
				return false
			}
			return k(pos + w)
		}
	case nSeq:
		ms := make([]matchFn, len(n.subs))
		for i, sub := range n.subs {
			ms[i] = c.compile(sub, f, back)
		}
		if back {
			for i, j := 0, len(ms)-1; i < j; i, j = i+1, j-1 {
				ms[i], ms[j] = ms[j], ms[i]
			}
		}
		return seqOf(ms)
	case nAlt:
		ms := make([]matchFn, len(n.subs))
		for i, sub := range n.subs {
			ms[i] = c.compile(sub, f, back)
		}
		return func(s *state, pos int, k cont) bool {
			for _, m := range ms {
				if m(s, pos, k) {
					return true
				}
			}
			return false
		}
	case nGroup:
		inner := c.compile(n.subs[0], f, back)
		i := n.idx
		return func(s *state, pos int, k cont) bool {
			return inner(s, pos, func(e int) bool {
				os, oe := s.caps[2*i], s.caps[2*i+1]
				if back {
					s.caps[2*i], s.caps[2*i+1] = e, pos
				} else {
					s.caps[2*i], s.caps[2*i+1] = pos, e
				}
				if k(e) {
					return true
				}
				s.caps[2*i], s.caps[2*i+1] = os, oe
				return false
			})
		}
	case nBackref:
		return c.compileBackref(n, f, back)
	case nBOL:
		multi := f.Multiline
		return func(s *state, pos int, k cont) bool {
			if pos == 0 || (multi && isLineTerm(s.in[pos-1])) {
				return k(pos)
			}
			return false
		}
	case nEOL:
		multi := f.Multiline
		return func(s *state, pos int, k cont) bool {
			if pos == len(s.in) || (multi && isLineTerm(s.in[pos])) {
				return k(pos)
			}
			return false
		}
	case nWordB, nNotWordB:
		want := n.kind == nWordB
		extra := c.unicode && f.IgnoreCase
		isWord := func(s *state, i int) bool {
			if i < 0 || i >= len(s.in) {
				return false
			}
			ch := s.in[i]
			if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' {
				return true
			}
			return extra && (ch == 0x17f || ch == 0x212a)
		}
		return func(s *state, pos int, k cont) bool {
			a := isWord(s, pos-1)
			b := isWord(s, pos)
			if (a != b) == want {
				return k(pos)
			}
			return false
		}
	case nLook:
		inner := c.compile(n.subs[0], f, n.behind)
		neg := n.neg
		return func(s *state, pos int, k cont) bool {
			saved := append([]int(nil), s.caps...)
			ok := inner(s, pos, func(int) bool { return true })
			if neg {
				copy(s.caps, saved)
				if ok {
					return false
				}
				return k(pos)
			}
			if !ok {
				return false
			}
			if k(pos) {
				return true
			}
			copy(s.caps, saved)
			return false
		}
	case nRepeat:
		return c.compileRepeat(n, f, back)
	case nMods:
		nf := f
		if n.addMods.IgnoreCase {
			nf.IgnoreCase = true
		}
		if n.addMods.Multiline {
			nf.Multiline = true
		}
		if n.addMods.DotAll {
			nf.DotAll = true
		}
		if n.remMods.IgnoreCase {
			nf.IgnoreCase = false
		}
		if n.remMods.Multiline {
			nf.Multiline = false
		}
		if n.remMods.DotAll {
			nf.DotAll = false
		}
		return c.compile(n.subs[0], nf, back)
	}
	panic("regexp: unknown node")
}

func seqOf(ms []matchFn) matchFn {
	switch len(ms) {
	case 0:
		return func(s *state, pos int, k cont) bool { return k(pos) }
	case 1:
		return ms[0]
	}
	first := ms[0]
	rest := seqOf(ms[1:])
	return func(s *state, pos int, k cont) bool {
		return first(s, pos, func(p int) bool { return rest(s, p, k) })
	}
}

// charTest returns a predicate for single-character atoms.
func (c *compiler) charTest(n *node, f Flags) func(rune) bool {
	icase := f.IgnoreCase
	um := c.unicode
	switch n.kind {
	case nAny:
		if f.DotAll {
			return func(rune) bool { return true }
		}
		return func(ch rune) bool { return !(ch == '\n' || ch == '\r' || ch == 0x2028 || ch == 0x2029) }
	case nChar:
		want := n.c
		if !icase {
			return func(ch rune) bool { return ch == want }
		}
		cw := canonicalize(want, um)
		return func(ch rune) bool { return ch == want || canonicalize(ch, um) == cw }
	}
	set := n.set
	if !icase {
		return set.contains
	}
	return func(ch rune) bool {
		if set.contains(ch) {
			return true
		}
		cc := canonicalize(ch, um)
		for f := unicode.SimpleFold(ch); f != ch; f = unicode.SimpleFold(f) {
			if canonicalize(f, um) == cc && set.contains(f) {
				return true
			}
		}
		if !um {
			// characters whose uppercase is ch
			if u := unicode.ToUpper(ch); u != ch && canonicalize(u, um) == cc && set.contains(u) {
				return true
			}
		}
		return false
	}
}

func (c *compiler) compileStringSet(set *charSet, f Flags, back bool) matchFn {
	single := &node{kind: nSet, set: &charSet{ranges: set.ranges}}
	sm := c.compile(single, f, back)
	strs := set.strs
	icase := f.IgnoreCase
	um := c.unicode
	return func(s *state, pos int, k cont) bool {
		for _, str := range strs {
			p := pos
			ok := true
			if back {
				for i := len(str) - 1; i >= 0; i-- {
					ch, w := s.readBack(p)
					if w == 0 || !(ch == str[i] || icase && canonicalize(ch, um) == canonicalize(str[i], um)) {
						ok = false
						break
					}
					p -= w
				}
			} else {
				for _, want := range str {
					ch, w := s.readFwd(p)
					if w == 0 || !(ch == want || icase && canonicalize(ch, um) == canonicalize(want, um)) {
						ok = false
						break
					}
					p += w
				}
			}
			if ok && k(p) {
				return true
			}
		}
		if len(set.ranges) == 0 {
			return false
		}
		return sm(s, pos, k)
	}
}

func (c *compiler) compileBackref(n *node, f Flags, back bool) matchFn {
	idxs := n.names
	if idxs == nil {
		idxs = []int{n.idx}
	}
	icase := f.IgnoreCase
	um := c.unicode
	return func(s *state, pos int, k cont) bool {
		st, en := -1, -1
		for _, i := range idxs {
			if s.caps[2*i] >= 0 && s.caps[2*i+1] >= 0 {
				st, en = s.caps[2*i], s.caps[2*i+1]
				break
			}
		}
		if st < 0 {
			return k(pos)
		}
		l := en - st
		var from int
		if back {
			if pos-l < 0 {
				return false
			}
			from = pos - l
		} else {
			if pos+l > len(s.in) {
				return false
			}
			from = pos
		}
		for i := 0; i < l; i++ {
			a, b := s.in[st+i], s.in[from+i]
			if a == b {
				continue
			}
			if !icase || canonicalize(rune(a), um) != canonicalize(rune(b), um) {
				return false
			}
		}
		if back {
			return k(pos - l)
		}
		return k(pos + l)
	}
}

func (c *compiler) compileRepeat(n *node, f Flags, back bool) matchFn {
	atomNode := n.subs[0]
	min, max, greedy := n.min, n.max, n.greedy
	gf, gl := n.gfirst, n.glast
	// fast path for single-character atoms
	if (atomNode.kind == nChar || atomNode.kind == nAny || (atomNode.kind == nSet && len(atomNode.set.strs) == 0)) && gl <= gf {
		test := c.charTest(atomNode, f)
		return func(s *state, pos int, k cont) bool {
			// collect positions after 0..n matches
			var stackBuf [64]int
			positions := stackBuf[:0]
			positions = append(positions, pos)
			p := pos
			for max < 0 || len(positions)-1 < max {
				s.tick()
				var ch rune
				var w int
				if back {
					ch, w = s.readBack(p)
				} else {
					ch, w = s.readFwd(p)
				}
				if w == 0 || !test(ch) {
					break
				}
				if back {
					p -= w
				} else {
					p += w
				}
				positions = append(positions, p)
				if !greedy && len(positions)-1 >= min {
					// lazy: try continuation as soon as min reached
					break
				}
			}
			if len(positions)-1 < min {
				return false
			}
			if greedy {
				for i := len(positions) - 1; i >= min; i-- {
					if k(positions[i]) {
						return true
					}
				}
				return false
			}
			// lazy: try k at min, then extend one at a time
			i := min
			p = positions[i]
			for {
				if k(p) {
					return true
				}
				if max >= 0 && i >= max {
					return false
				}
				s.tick()
				var ch rune
				var w int
				if back {
					ch, w = s.readBack(p)
				} else {
					ch, w = s.readFwd(p)
				}
				if w == 0 || !test(ch) {
					return false
				}
				if back {
					p -= w
				} else {
					p += w
				}
				i++
			}
		}
	}
	atom := c.compile(atomNode, f, back)
	var rec func(s *state, pos, count int, k cont) bool
	rec = func(s *state, pos, count int, k cont) bool {
		if max >= 0 && count >= max {
			return k(pos)
		}
		tryAtom := func() bool {
			var saved []int
			if gl > gf {
				saved = append(saved, s.caps[2*gf:2*gl]...)
				for i := 2 * gf; i < 2*gl; i++ {
					s.caps[i] = -1
				}
			}
			ok := atom(s, pos, func(e int) bool {
				if e == pos && count >= min {
					return false
				}
				return rec(s, e, count+1, k)
			})
			if !ok && saved != nil {
				copy(s.caps[2*gf:2*gl], saved)
			}
			return ok
		}
		if count < min {
			return tryAtom()
		}
		if greedy {
			if tryAtom() {
				return true
			}
			return k(pos)
		}
		if k(pos) {
			return true
		}
		return tryAtom()
	}
	return func(s *state, pos int, k cont) bool { return rec(s, pos, 0, k) }
}
