package js

// NameBuiltins gives the anonymous built-in functions reachable from the
// realm's global object the names V8 gives its own: a method is named after
// its property, an accessor's getter "get x" and its setter "set x". A
// method or accessor function of the embedder's JavaScript that is an
// ordinary function expression also loses its "prototype" property and
// [[Construct]], as built-in methods have neither (new fetch() throws).
//
// The embedder installs many members with anonymous functions: natives
// created without a name, and functions of its JavaScript (CompileBuiltin)
// that are function expressions or object literal accessors, which
// ECMAScript names "" or "get". Pages see those names through fn.name and
// Function.prototype.toString. Call this once the realm's platform objects
// are installed. It visits the global object, the interface objects and
// namespaces it holds, and their prototypes; only built-in functions are
// renamed, and a method that already has a name keeps it.
func (re *Realm) NameBuiltins() {
	r := re.rt
	g := re.in().global
	// The walk is two levels deep, so it needs no record of visited
	// objects; renaming is idempotent, and a function reachable under two
	// keys keeps the first name it gets.
	var visit func(o *Object, depth int)
	visit = func(o *Object, depth int) {
		for i := 0; i < len(o.shape.entries); i++ {
			e := o.shape.entries[i]
			if e.key.isIndex() || r.atoms.isSymbol(e.key) {
				continue
			}
			v := o.slots[i]
			if e.flags&propAccessor != 0 {
				if a := v.accessor(); a != nil {
					if a.get != nil {
						r.nameBuiltin(a.get, "get ", e.key)
						r.unmakeConstructor(a.get)
					}
					if a.set != nil {
						r.nameBuiltin(a.set, "set ", e.key)
						r.unmakeConstructor(a.set)
					}
				}
				continue
			}
			if v.k != KindObject || e.key == atomConstructor || e.key == atomPrototype {
				continue
			}
			fo := v.obj()
			if fo == g {
				continue
			}
			if isBuiltinFunc(fo) {
				r.nameBuiltin(fo, "", e.key)
				if !r.atoms.startsUpper(e.key) { // a method, not an interface object
					r.unmakeConstructor(fo)
				}
			}
			if depth == 0 {
				continue
			}
			// an interface object's static members and prototype, or a
			// namespace's members
			visit(fo, depth-1)
			if j := fo.shape.find(atomPrototype); j >= 0 && fo.shape.entries[j].flags&propAccessor == 0 {
				if p := fo.slots[j]; p.k == KindObject && p.obj() != g {
					visit(p.obj(), 0)
				}
			}
		}
	}
	visit(g, 1)
}

// isBuiltinFunc reports whether f is a native function or a function of
// the embedder's JavaScript.
func isBuiltinFunc(f *Object) bool {
	switch fi := f.internal.(type) {
	case *nativeFunc:
		return true
	case *closure:
		return fi.code.source != nil && fi.code.source.builtin
	}
	return false
}

// nameBuiltin names the built-in function f held by the property key:
// prefix+key for an accessor function ("get "/"set ") unless its name
// already has that form, key for a method that has no name.
func (r *Runtime) nameBuiltin(f *Object, prefix string, key Atom) {
	if !isBuiltinFunc(f) {
		return
	}
	i := f.shape.find(atomName)
	if i >= 0 && f.shape.entries[i].flags&propAccessor != 0 {
		return
	}
	var cur *String
	if i >= 0 && f.slots[i].k == KindString {
		cur = f.slots[i].str()
	} else if nf, ok := f.internal.(*nativeFunc); ok && nf.name != "" {
		cur = asciiString(nf.name)
	}
	if prefix == "" {
		if cur != nil && cur.Len() > 0 {
			return
		}
	} else if cur != nil && cur.Len() > 4 && cur.At(3) == ' ' && (cur.At(0) == 'g' || cur.At(0) == 's') && cur.At(1) == 'e' && cur.At(2) == 't' {
		return
	}
	name := prefix + r.atoms.goString(key)
	if nf, ok := f.internal.(*nativeFunc); ok {
		nf.name = name
	}
	if i >= 0 {
		f.slots[i] = strVal(NewString(name))
		return
	}
	r.addProp(f, atomName, strVal(NewString(name)), propConfigurable)
}

// unmakeConstructor turns a function expression of the embedder's
// JavaScript that serves as a method into a non-constructor, the way a
// method definition is: it drops [[Construct]] and the "prototype"
// property, provided the prototype object is still the one the function
// was created with (only its "constructor" property).
func (r *Runtime) unmakeConstructor(f *Object) {
	c, ok := f.internal.(*closure)
	if !ok || c.code.source == nil || !c.code.source.builtin || c.code.isClassCtor || f.flags&objConstructor == 0 {
		return
	}
	i := f.shape.find(atomPrototype)
	if i < 0 || f.shape.entries[i].flags&propAccessor != 0 {
		return
	}
	if p := f.slots[i]; p.k == KindObject {
		po := p.obj()
		if len(po.shape.entries) != 1 || po.shape.entries[0].key != atomConstructor || po.slots[0].k != KindObject || po.slots[0].obj() != f {
			return
		}
	} else if p.k != kindLazy {
		return
	}
	f.flags &^= objConstructor
	r.removeSlot(f, i)
}
