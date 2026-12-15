package js

// iterRecord is an Iterator Record (§7.4.1). For plain arrays iterated with
// the unmodified built-in iterator, arr is set and the iterator object is
// only materialized on demand.
type iterRecord struct {
	iter  *Object
	next  Value
	done  bool
	arr   *Object
	index int
}

// isPlainArrayIteration reports whether iterating o with the iteration
// protocol is unobservable (array with intact %Array.prototype.values% and
// %ArrayIteratorPrototype%.next).
func (r *Runtime) isPlainArrayIteration(o *Object) bool {
	if o.class != classArray || o.exotic != nil || o.proto != r.arrayProto {
		return false
	}
	if o.shape.find(symIterator) >= 0 {
		return false
	}
	ap := r.arrayProto
	i := ap.shape.find(symIterator)
	if i < 0 || ap.slots[i].k != KindObject || ap.slots[i].obj() != r.arrayProtoValues {
		return false
	}
	aip := r.arrayIteratorProto
	j := aip.shape.find(atomNext)
	if j < 0 || aip.slots[j].k != KindObject || aip.slots[j].obj() != r.arrayIterNext {
		return false
	}
	return true
}

// getIterator implements §7.4.4 GetIterator.
func (r *Runtime) getIterator(v Value, async bool) *iterRecord {
	if async {
		m := r.getMethod(v, symAsyncIterator)
		if m.k == KindUndefined {
			sync := r.getIterator(v, false)
			r.materializeIter(sync)
			return r.createAsyncFromSyncIterator(sync)
		}
		it := r.call(m, v)
		if it.k != KindObject {
			panic(r.newTypeError("iterator must be an object"))
		}
		return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
	}
	if v.k == KindObject && r.isPlainArrayIteration(v.obj()) {
		return &iterRecord{arr: v.obj()}
	}
	m := r.getMethod(v, symIterator)
	if m.k == KindUndefined {
		panic(r.newTypeError("%s is not iterable", r.valueDescIter(v)))
	}
	it := r.call(m, v)
	if it.k != KindObject {
		panic(r.newTypeError("iterator must be an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}

func (r *Runtime) valueDescIter(v Value) string {
	switch v.k {
	case KindObject:
		return "object"
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "null"
	}
	return r.typeofString(v)
}

// getIteratorFromMethod implements §7.4.3.
func (r *Runtime) getIteratorFromMethod(v Value, m Value) *iterRecord {
	it := r.call(m, v)
	if it.k != KindObject {
		panic(r.newTypeError("iterator must be an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}

// materializeIter creates the real iterator object for a fast array record.
func (r *Runtime) materializeIter(it *iterRecord) {
	if it.arr == nil {
		return
	}
	o := r.newArrayIterator(objVal(it.arr), iterKindValues)
	ai := o.internal.(*arrayIterState)
	ai.index = it.index
	if it.done {
		ai.done = true
	}
	it.iter = o
	it.next = objVal(r.arrayIterNext)
	it.arr = nil
}

// iterStep implements IteratorStepValue (§7.4.8).
func (r *Runtime) iterStep(it *iterRecord) (Value, bool) {
	if it.arr != nil {
		if it.done {
			return Undefined, false
		}
		a := it.arr
		var n int
		if a.flags&objFastArray != 0 {
			n = len(a.arr)
		} else {
			n = int(arrayLen(a))
		}
		if it.index >= n {
			it.done = true
			return Undefined, false
		}
		i := it.index
		it.index++
		if a.flags&objFastArray != 0 {
			if v := a.arr[i]; v.k != kindEmpty {
				return v, true
			}
		}
		return r.get(a, r.indexKey(uint32(i)), objVal(a)), true
	}
	if it.next.k != KindObject || it.next.obj().flags&objCallable == 0 {
		it.done = true
		panic(r.newTypeError("iterator next is not a function"))
	}
	res := r.callObj(it.next.obj(), objVal(it.iter), nil)
	if res.k != KindObject {
		it.done = true
		panic(r.newTypeError("iterator result is not an object"))
	}
	ro := res.obj()
	if toBoolean(r.get(ro, atomDone, res)) {
		it.done = true
		return Undefined, false
	}
	return r.get(ro, atomValue, res), true
}

// iterStepDestructure steps an iterator during destructuring: errors mark
// the record done (so it is not closed), exhaustion yields undefined.
func (r *Runtime) iterStepDestructure(it *iterRecord) (v Value, ok bool) {
	if it.done {
		return Undefined, false
	}
	defer func() {
		if rec := recover(); rec != nil {
			it.done = true
			panic(rec)
		}
	}()
	v, ok = r.iterStep(it)
	if !ok {
		return Undefined, false
	}
	return v, true
}

func (r *Runtime) iterRest(it *iterRecord) *Object {
	var vals []Value
	for !it.done {
		v, ok := r.iterStepDestructure(it)
		if !ok {
			break
		}
		vals = append(vals, v)
	}
	if vals == nil {
		vals = []Value{}
	}
	return r.newArrayFrom(vals)
}

// iteratorClose implements §7.4.10 IteratorClose for a normal completion.
func (r *Runtime) iteratorClose(it *iterRecord) {
	if it.done || it.arr != nil {
		it.done = true
		return
	}
	it.done = true
	m := r.getMethod(objVal(it.iter), atomReturn)
	if m.k == KindUndefined {
		return
	}
	res := r.call(m, objVal(it.iter))
	if res.k != KindObject {
		panic(r.newTypeError("iterator result is not an object"))
	}
}

// iteratorCloseQuiet implements IteratorClose for a throw completion: errors
// from the return method are ignored.
func (r *Runtime) iteratorCloseQuiet(it *iterRecord) {
	if it.done || it.arr != nil {
		it.done = true
		return
	}
	it.done = true
	r.tryCall(func() {
		m := r.getMethod(objVal(it.iter), atomReturn)
		if m.k != KindUndefined {
			r.call(m, objVal(it.iter))
		}
	})
}

// iterateToSlice collects all values of an iterable.
func (r *Runtime) iterateToSlice(v Value) []Value {
	it := r.getIterator(v, false)
	var out []Value
	for {
		x, ok := r.iterStep(it)
		if !ok {
			return out
		}
		out = append(out, x)
	}
}

// forEachIter calls fn for each value; when fn panics the iterator is
// closed (IfAbruptCloseIterator).
func (r *Runtime) forEachIter(it *iterRecord, fn func(v Value)) {
	for {
		v, ok := r.iterStep(it)
		if !ok {
			return
		}
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					if _, ok := rec.(*Exception); ok {
						r.iteratorCloseQuiet(it)
					}
					panic(rec)
				}
			}()
			fn(v)
		}()
	}
}

// yieldStarStep performs one delegation step of yield* (§15.5.5): it calls
// next/throw/return on the inner iterator. jump reports that the generator
// must return the received value (return mode without a return method).
func (r *Runtime) yieldStarStep(it *iterRecord, mode int, received Value, async bool) (Value, bool) {
	r.materializeIter(it)
	iter := objVal(it.iter)
	switch mode {
	case resumeThrow:
		m := r.getMethod(iter, atomThrow)
		if m.k == KindUndefined {
			if async {
				r.tryCall(func() {
					rm := r.getMethod(iter, atomReturn)
					if rm.k != KindUndefined {
						r.call(rm, iter)
					}
				})
			} else {
				r.iteratorClose(it)
			}
			panic(r.newTypeError("iterator does not have a throw method"))
		}
		return r.call(m, iter, received), false
	case resumeReturn:
		m := r.getMethod(iter, atomReturn)
		if m.k == KindUndefined {
			return received, true
		}
		return r.call(m, iter, received), false
	}
	return r.call(it.next, iter, received), false
}

// ---------------------------------------------------------------------------
// for-in (§14.7.5.9 EnumerateObjectProperties)

type forInIterator struct {
	obj     *Object
	keys    []Atom
	pos     int
	visited map[Atom]bool
	started bool
}

func (r *Runtime) forInStart(v Value) Value {
	it := &forInIterator{}
	if !v.IsNullish() {
		it.obj = r.toObject(v)
	}
	return ptrVal(it)
}

func (r *Runtime) forInNext(it *forInIterator) (Value, bool) {
	for it.obj != nil {
		if !it.started {
			it.started = true
			it.keys = r.ownPropertyKeys(it.obj)
			it.pos = 0
		}
		for it.pos < len(it.keys) {
			k := it.keys[it.pos]
			it.pos++
			if r.atoms.isSymbol(k) {
				continue
			}
			if it.visited[k] {
				continue
			}
			d, ok := r.getOwnProperty(it.obj, k)
			if !ok {
				continue
			}
			if it.visited == nil {
				it.visited = map[Atom]bool{}
			}
			it.visited[k] = true
			if !d.Enumerable {
				continue
			}
			return r.atoms.toValue(k), true
		}
		// mark remaining shadowing keys and move to the prototype
		it.obj = r.getPrototypeOf(it.obj)
		it.started = false
	}
	return Undefined, false
}
