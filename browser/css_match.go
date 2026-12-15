package browser

// Fast rejection of style rules: the compounds a rule needs among an
// element's ancestors (the ones joined by descendant or child combinators)
// are hashed at compile time; an element's ancestors' tags, ids and classes
// form a Bloom filter, and a rule whose hashes are not all in it can't
// match. Names are ASCII-lowercased on both sides, so quirks mode (which
// matches classes and ids case-insensitively) needs nothing special.

import (
	"golang.org/x/net/html"
)

// cssBloom is a 256-bit Bloom filter with two bits per feature.
type cssBloom [4]uint64

func (b *cssBloom) add(h uint64) {
	b[h&3] |= 1 << (h >> 2 & 63)
	h >>= 8
	b[h&3] |= 1 << (h >> 2 & 63)
}

func (b *cssBloom) has(h uint64) bool {
	if b[h&3]&(1<<(h>>2&63)) == 0 {
		return false
	}
	h >>= 8
	return b[h&3]&(1<<(h>>2&63)) != 0
}

func (b *cssBloom) hasAll(hs []uint64) bool {
	for _, h := range hs {
		if !b.has(h) {
			return false
		}
	}
	return true
}

// cssFeatureHash hashes a tag ('t'), id ('#') or class ('.') name,
// ASCII-lowercased.
func cssFeatureHash(kind byte, name string) uint64 {
	h := uint64(14695981039346656037)
	h = (h ^ uint64(kind)) * 1099511628211
	for i := 0; i < len(name); i++ {
		c := name[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		h = (h ^ uint64(c)) * 1099511628211
	}
	h ^= h >> 29
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 32
	return h
}

// cssAncestorHashes returns the hashes of the features a selector list
// needs among the ancestors, or nil when there is nothing to check (or
// several selectors).
func cssAncestorHashes(l *selectorList) []uint64 {
	if l == nil || len(l.sels) != 1 {
		return nil
	}
	cs := l.sels[0]
	if cs.rel != 0 {
		return nil
	}
	var out []uint64
	for i, comb := range cs.combs {
		if comb != ' ' && comb != '>' {
			continue
		}
		// comps[i] matches an ancestor of the subject
		for j := range cs.comps[i].simples {
			s := &cs.comps[i].simples[j]
			switch s.kind {
			case skType:
				if s.lname != "" && s.lname != "*" {
					out = append(out, cssFeatureHash('t', s.lname))
				}
			case skID:
				out = append(out, cssFeatureHash('#', s.name))
			case skClass:
				out = append(out, cssFeatureHash('.', s.name))
			}
		}
	}
	return out
}

// cssElemFeatures adds an element's tag, id and classes to a filter.
func cssElemFeatures(b *cssBloom, n *html.Node) {
	b.add(cssFeatureHash('t', selLocalName(n)))
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		switch a.Key {
		case "id":
			if a.Val != "" {
				b.add(cssFeatureHash('#', a.Val))
			}
		case "class":
			v := a.Val
			for i := 0; i < len(v); {
				for i < len(v) && selIsSpace(v[i]) {
					i++
				}
				j := i
				for j < len(v) && !selIsSpace(v[j]) {
					j++
				}
				if j > i {
					b.add(cssFeatureHash('.', v[i:j]))
				}
				i = j
			}
		}
	}
}

// cssAncestorBloom returns the filter of n's ancestor elements in its tree
// (a shadow tree stops at its root: the host is featureless there). The
// filters of ancestors are cached with the styles (css_invalidate.go drops
// them together).
func (c *Context) cssAncestorBloom(st *cssState, n *html.Node) *cssBloom {
	p := n.Parent
	if p == nil || p.Type != html.ElementNode {
		return &cssBloom{}
	}
	return c.cssInclusiveBloom(st, p)
}

// cssInclusiveBloom is the filter of n and its ancestor elements.
func (c *Context) cssInclusiveBloom(st *cssState, n *html.Node) *cssBloom {
	if b := st.blooms[n]; b != nil {
		return b
	}
	b := new(cssBloom)
	if p := n.Parent; p != nil && p.Type == html.ElementNode {
		*b = *c.cssInclusiveBloom(st, p)
	}
	cssElemFeatures(b, n)
	if st.blooms == nil {
		st.blooms = map[*html.Node]*cssBloom{}
	}
	st.blooms[n] = b
	return b
}
