package js

// propFlags are property attributes stored in shapes.
type propFlags uint8

const (
	propWritable propFlags = 1 << iota
	propEnumerable
	propConfigurable
	propAccessor // slot holds an *accessor (kindAccessor value)

	propDefault = propWritable | propEnumerable | propConfigurable
	// propHidden: writable+configurable, not enumerable (builtin methods)
	propHidden = propWritable | propConfigurable
)

type shapeEntry struct {
	key   Atom
	flags propFlags
}

type transKey struct {
	key   Atom
	flags propFlags
}

// Shape describes the layout (keys, attributes and slot order) of an
// object's own properties. Shapes are shared between objects that were built
// by the same sequence of property additions ("hidden classes"). An object
// in dictionary mode owns an unshared shape that is mutated in place.
type Shape struct {
	rt      *Runtime
	entries []shapeEntry
	index   map[Atom]int32
	trans   map[transKey]*Shape
	dict    bool
	// hasIndex is set when some key is an array index.
	hasIndex bool
}

const (
	shapeLinearMax = 8
	shapeMaxShared = 64 // switch to dictionary mode beyond this
)

func (s *Shape) find(key Atom) int {
	if s.index != nil {
		if i, ok := s.index[key]; ok {
			return int(i)
		}
		return -1
	}
	e := s.entries
	if len(e) <= shapeLinearMax {
		for i := range e {
			if e[i].key == key {
				return i
			}
		}
		return -1
	}
	s.buildIndex()
	if i, ok := s.index[key]; ok {
		return int(i)
	}
	return -1
}

func (s *Shape) buildIndex() {
	s.index = make(map[Atom]int32, len(s.entries))
	for i, e := range s.entries {
		s.index[e.key] = int32(i)
	}
}

// withProp returns the shape obtained by appending key (shared transition).
func (s *Shape) withProp(key Atom, flags propFlags) *Shape {
	tk := transKey{key, flags}
	if s.trans != nil {
		if c, ok := s.trans[tk]; ok {
			return c
		}
	} else {
		s.trans = make(map[transKey]*Shape, 2)
	}
	n := &Shape{rt: s.rt, entries: make([]shapeEntry, len(s.entries)+1), hasIndex: s.hasIndex || key.isIndex()}
	copy(n.entries, s.entries)
	n.entries[len(s.entries)] = shapeEntry{key, flags}
	s.trans[tk] = n
	return n
}

// cloneDict returns an unshared dictionary copy of s.
func (s *Shape) cloneDict() *Shape {
	n := &Shape{rt: s.rt, entries: make([]shapeEntry, len(s.entries), len(s.entries)+4), dict: true, hasIndex: s.hasIndex}
	copy(n.entries, s.entries)
	if len(n.entries) > shapeLinearMax {
		n.buildIndex()
	}
	return n
}
